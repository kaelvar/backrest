import { useEffect, useState } from "react";
import { Operation, OperationStatus } from "../../gen/ts/v1/operations_pb";
import { OpSelector } from "../../gen/ts/v1/service_pb";
import { operationsStream } from "./oplog";
import { getStatusForSelector, matchSelector } from "./logState";
import { debounce } from "../lib/util";

// Module-level shared state: all registered selectors and their cached statuses.
const selectors = new Map<string, { selector: OpSelector; refCount: number }>();
const statuses = new Map<string, OperationStatus>();
const listeners = new Set<() => void>();
let unsubscribe: (() => void) | null = null;

const notify = () => {
  for (const l of listeners) l();
};

const fetchStatus = async (key: string, selector: OpSelector) => {
  try {
    const status = await getStatusForSelector(selector);
    statuses.set(key, status);
    notify();
  } catch (_) {}
};

// Track pending keys to refresh; the debounced function drains this set.
const pendingKeys = new Set<string>();

const flushPending = debounce(
  () => {
    for (const key of pendingKeys) {
      const entry = selectors.get(key);
      if (entry) {
        fetchStatus(key, entry.selector);
      }
    }
    pendingKeys.clear();
  },
  1000,
  { maxWait: 10000, trailing: true },
);

const refreshAll = () => {
  for (const key of selectors.keys()) {
    pendingKeys.add(key);
  }
  flushPending();
};

const refreshMatching = (ops: Operation[]) => {
  for (const [key, { selector }] of selectors) {
    if (ops.some((op) => matchSelector(selector, op))) {
      pendingKeys.add(key);
    }
  }
  if (pendingKeys.size > 0) {
    flushPending();
  }
};

const register = (selector: OpSelector): string => {
  const key = JSON.stringify(selector);
  const existing = selectors.get(key);
  if (existing) {
    existing.refCount++;
    return key;
  }
  selectors.set(key, { selector, refCount: 1 });
  fetchStatus(key, selector);
  if (!unsubscribe) {
    unsubscribe = operationsStream.subscribe({
      onMessage: (event) => {
        switch (event.event.case) {
          case "createdOperations":
          case "updatedOperations":
            refreshMatching(event.event.value.operations);
            break;
          case "deletedOperations":
            refreshAll();
            break;
        }
      },
      // May have missed events; re-fetch every tracked selector.
      onConnectOrResync: () => refreshAll(),
    });
  }
  return key;
};

const unregister = (key: string) => {
  const entry = selectors.get(key);
  if (!entry) return;
  entry.refCount--;
  if (entry.refCount <= 0) {
    selectors.delete(key);
    statuses.delete(key);
    notify();
    if (selectors.size === 0 && unsubscribe) {
      unsubscribe();
      unsubscribe = null;
      flushPending.cancel();
      pendingKeys.clear();
    }
  }
};

// Most to least worth showing when several resources share one status icon.
const STATUS_SEVERITY: OperationStatus[] = [
  OperationStatus.STATUS_INPROGRESS,
  OperationStatus.STATUS_ERROR,
  OperationStatus.STATUS_SYSTEM_CANCELLED,
  OperationStatus.STATUS_WARNING,
  OperationStatus.STATUS_USER_CANCELLED,
  OperationStatus.STATUS_UNKNOWN,
  OperationStatus.STATUS_PENDING,
  OperationStatus.STATUS_SUCCESS,
];

export const worstStatus = (all: OperationStatus[]): OperationStatus =>
  STATUS_SEVERITY.find((s) => all.includes(s)) ??
  OperationStatus.STATUS_UNKNOWN;

/**
 * Hook that returns the OperationStatus for a given selector.
 * Shares a single global operation event subscription across all consumers.
 */
export const useResourceStatus = (selector: OpSelector): OperationStatus =>
  useWorstResourceStatus([selector]);

/** Like useResourceStatus, for the worst status among several selectors. */
export const useWorstResourceStatus = (
  selectorList: OpSelector[],
): OperationStatus => {
  const keys = selectorList.map((s) => JSON.stringify(s));
  const current = (ks: string[]) =>
    worstStatus(
      ks.map((k) => statuses.get(k) ?? OperationStatus.STATUS_UNKNOWN),
    );
  const [status, setStatus] = useState<OperationStatus>(() => current(keys));

  useEffect(() => {
    const registered = selectorList.map(register);
    const listener = () => setStatus(current(registered));
    listeners.add(listener);
    // Sync in case a status was fetched between render and effect
    listener();
    return () => {
      listeners.delete(listener);
      registered.forEach(unregister);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keys.join("\n")]);

  return status;
};
