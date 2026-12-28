import type { Plan, Repo } from "../../gen/ts/v1/config_pb";

/** IDs of every repo the plan backs up to, primary first. */
export const planRepoIds = (plan: Plan | undefined): string[] =>
  plan
    ? [plan.repo, ...plan.additionalRepos].filter((id) => id.length > 0)
    : [];

/** GUIDs of the plan's repos, leaving out those not initialized yet. */
export const planRepoGuids = (
  plan: Plan,
  reposById: Record<string, Repo>,
): string[] =>
  planRepoIds(plan)
    .map((id) => reposById[id]?.guid)
    .filter((guid): guid is string => !!guid);
