package orchestrator

import (
	"slices"
	"testing"
	"time"

	v1 "github.com/garethgeorge/backrest/gen/go/v1"
	"github.com/garethgeorge/backrest/internal/config"
	"github.com/garethgeorge/backrest/internal/orchestrator/tasks"
	"google.golang.org/protobuf/proto"
)

// queuedBackupRepos returns the repos with a scheduled backup of planID, sorted.
func queuedBackupRepos(o *Orchestrator, planID string) []string {
	var ids []string
	for _, c := range o.taskQueue.GetAll() {
		if c.Task.Type() == tasks.TaskTypeBackup && c.Task.PlanID() == planID {
			ids = append(ids, c.Task.RepoID())
		}
	}
	slices.Sort(ids)
	return ids
}

func TestPlanWithSeveralReposSchedulesOneBackupPerRepo(t *testing.T) {
	t.Parallel()

	plan := makeTestPlan("plan", "main")
	plan.AdditionalRepos = []string{"nas", "offsite"}
	cfg := &v1.Config{
		Instance: "test",
		Repos:    []*v1.Repo{makeTestRepo(t, "main"), makeTestRepo(t, "nas"), makeTestRepo(t, "offsite")},
		Plans:    []*v1.Plan{plan, makeTestPlan("single", "nas")},
	}
	orch, cfgMgr, _ := newTestOrchestratorWithOpLog(t, cfg)

	if got, want := queuedBackupRepos(orch, "plan"), []string{"main", "nas", "offsite"}; !slices.Equal(got, want) {
		t.Fatalf("scheduled repos = %q, want %q", got, want)
	}
	if got, want := queuedBackupRepos(orch, "single"), []string{"nas"}; !slices.Equal(got, want) {
		t.Fatalf("scheduled repos of the other plan = %q, want %q", got, want)
	}

	// Pausing and resuming reschedules every repo, without duplicates.
	for _, d := range []time.Duration{time.Hour, 0} {
		if _, err := orch.PausePlan("plan", d); err != nil {
			t.Fatalf("PausePlan(%v): %v", d, err)
		}
		if got, want := queuedBackupRepos(orch, "plan"), []string{"main", "nas", "offsite"}; !slices.Equal(got, want) {
			t.Fatalf("scheduled repos after PausePlan(%v) = %q, want %q", d, got, want)
		}
	}

	// Dropping a repo from the plan drops its backup and refuses new ones.
	updated, err := cfgMgr.Get()
	if err != nil {
		t.Fatal(err)
	}
	updated = proto.Clone(updated).(*v1.Config)
	updated.Plans[0].AdditionalRepos = []string{"offsite"}
	updated.Modno++
	if err := cfgMgr.Update(updated); err != nil {
		t.Fatalf("update config: %v", err)
	}
	if err := orch.RefreshConfig(); err != nil {
		t.Fatalf("RefreshConfig: %v", err)
	}
	if got, want := queuedBackupRepos(orch, "plan"), []string{"main", "offsite"}; !slices.Equal(got, want) {
		t.Fatalf("scheduled repos after removing one = %q, want %q", got, want)
	}
	stale := tasks.NewOneoffBackupTask(config.FindRepo(updated, "nas"), updated.Plans[0], time.Now(), false)
	if err := validateTaskForConfig(stale, updated); err == nil {
		t.Error("a backup to a repo the plan no longer uses was accepted")
	}
	ok := tasks.NewOneoffBackupTask(config.FindRepo(updated, "offsite"), updated.Plans[0], time.Now(), false)
	if err := validateTaskForConfig(ok, updated); err != nil {
		t.Errorf("a backup to an additional repo was refused: %v", err)
	}
}

func TestWithoutPendingReposKeepsReadyReposOfPlan(t *testing.T) {
	t.Parallel()

	pending := func(id string) *v1.Repo { return &v1.Repo{Id: id, AutoInitialize: true} }
	both := &v1.Plan{Id: "both", Repo: "new", AdditionalRepos: []string{"ready"}}
	cfg := &v1.Config{
		Repos: []*v1.Repo{makeTestRepo(t, "ready"), pending("new")},
		Plans: []*v1.Plan{both, {Id: "new-only", Repo: "new"}, {Id: "ready-only", Repo: "ready"}},
	}

	got := withoutPendingRepos(cfg)
	if len(got.Plans) != 2 || got.Plans[0].Id != "both" || got.Plans[1].Id != "ready-only" {
		t.Fatalf("plans = %v, want both and ready-only", got.Plans)
	}
	if ids := config.PlanRepoIDs(got.Plans[0]); !slices.Equal(ids, []string{"ready"}) {
		t.Errorf("repos of the partly ready plan = %q, want only ready", ids)
	}
	if ids := config.PlanRepoIDs(both); !slices.Equal(ids, []string{"new", "ready"}) {
		t.Errorf("the caller's config was modified: %q", ids)
	}
}
