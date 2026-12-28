package api

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	v1 "github.com/garethgeorge/backrest/gen/go/v1"
	"github.com/garethgeorge/backrest/internal/config"
	"github.com/garethgeorge/backrest/internal/config/migrations"
	"github.com/garethgeorge/backrest/internal/cryptoutil"
	"github.com/garethgeorge/backrest/internal/testutil"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestBackupPlanToSeveralRepos(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "file.txt"), []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := func(id string) *v1.Repo {
		return &v1.Repo{
			Id: id, Guid: cryptoutil.MustRandomID(cryptoutil.DefaultIDBits),
			Uri: filepath.Join(t.TempDir(), id), Password: "test", Flags: []string{"--no-cache"},
		}
	}
	cfg := &v1.Config{
		Version:  migrations.CurrentVersion,
		Modno:    1,
		Instance: "test",
		Repos:    []*v1.Repo{repo("main"), repo("nas"), repo("offsite")},
		Plans: []*v1.Plan{{
			Id: "plan", Repo: "main", AdditionalRepos: []string{"nas", "offsite"},
			Paths:    []string{dataDir},
			Schedule: &v1.Schedule{Schedule: &v1.Schedule_Disabled{Disabled: true}},
		}},
	}
	sut := createSystemUnderTest(t, createConfigManager(cfg))
	ctx, cancel := testutil.WithDeadlineFromTest(t, context.Background())
	defer cancel()
	go sut.orch.Run(ctx)

	backup := func() error {
		_, err := sut.handler.Backup(ctx, connect.NewRequest(&v1.BackupRequest{Value: "plan"}))
		return err
	}
	// backupStatuses lists the outcomes per repo, oldest first.
	backupStatuses := func() map[string][]v1.OperationStatus {
		got := map[string][]v1.OperationStatus{}
		for _, op := range getOperations(t, sut.oplog) {
			if _, ok := op.Op.(*v1.Operation_OperationBackup); ok {
				got[op.RepoId] = append(got[op.RepoId], op.Status)
			}
		}
		return got
	}
	planSummary := func() *v1.SummaryDashboardResponse_Summary {
		resp, err := sut.handler.GetSummaryDashboard(ctx, connect.NewRequest(&emptypb.Empty{}))
		if err != nil {
			t.Fatalf("GetSummaryDashboard: %v", err)
		}
		return resp.Msg.PlanSummaries[0]
	}

	if err := backup(); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	got := backupStatuses()
	for _, id := range config.PlanRepoIDs(cfg.Plans[0]) {
		if s := got[id]; len(s) != 1 || s[0] != v1.OperationStatus_STATUS_SUCCESS {
			t.Errorf("repo %q: statuses = %v, want one success", id, s)
		}
	}

	// Lose the repo in the middle: the ones around it are still backed up, and
	// the failure is both returned and shown on the dashboard.
	nas := cfg.Repos[1].Uri
	if err := os.Rename(nas, nas+".away"); err != nil {
		t.Fatal(err)
	}
	err := backup()
	if err == nil || !strings.Contains(err.Error(), `repo "nas"`) {
		t.Fatalf("Backup with a missing repo: error = %v, want one naming nas", err)
	}
	if strings.Contains(err.Error(), `repo "main"`) || strings.Contains(err.Error(), `repo "offsite"`) {
		t.Errorf("error blames a repo that works: %v", err)
	}
	got = backupStatuses()
	for id, want := range map[string]v1.OperationStatus{
		"main": v1.OperationStatus_STATUS_SUCCESS, "nas": v1.OperationStatus_STATUS_ERROR, "offsite": v1.OperationStatus_STATUS_SUCCESS,
	} {
		if s := got[id]; len(s) != 2 || s[1] != want {
			t.Errorf("repo %q: statuses = %v, want the second to be %v", id, s, want)
		}
	}
	summary := planSummary()
	if len(summary.RepoStatuses) != 3 {
		t.Fatalf("RepoStatuses = %v, want 3", summary.RepoStatuses)
	}
	for _, s := range summary.RepoStatuses {
		want := v1.OperationStatus_STATUS_SUCCESS
		if s.RepoId == "nas" {
			want = v1.OperationStatus_STATUS_ERROR
		}
		if s.LastStatus != want || s.LastOkBackupTimeMs == 0 {
			t.Errorf("repo %q: status %v (last good %d), want %v and a last good backup", s.RepoId, s.LastStatus, s.LastOkBackupTimeMs, want)
		}
		if s.RepoId == "nas" && s.LastOkBackupTimeMs >= s.LastBackupTimeMs {
			t.Errorf("nas: last good backup %d is not older than the failed one %d", s.LastOkBackupTimeMs, s.LastBackupTimeMs)
		}
	}

	// Every run in the activity list says which repo it went to, newest first.
	if got, want := summary.RecentBackups.RepoId, []string{"offsite", "nas", "main", "offsite", "nas", "main"}; !slices.Equal(got, want) {
		t.Errorf("RecentBackups.RepoId = %v, want %v", got, want)
	}

	// It catches up on its own once it is back.
	if err := os.Rename(nas+".away", nas); err != nil {
		t.Fatal(err)
	}
	if err := backup(); err != nil {
		t.Fatalf("Backup after the repo came back: %v", err)
	}
	if s := backupStatuses()["nas"]; len(s) != 3 || s[2] != v1.OperationStatus_STATUS_SUCCESS {
		t.Errorf("nas statuses = %v, want the third to succeed", s)
	}
}

// A repo that stopped being backed up to must be reported even though the plan's
// other repo is backed up to daily.
func TestSummaryDashboardFlagsStaleRepoOfPlan(t *testing.T) {
	t.Parallel()

	repo := func(id string) *v1.Repo {
		return &v1.Repo{Id: id, Guid: cryptoutil.MustRandomID(cryptoutil.DefaultIDBits), Uri: t.TempDir(), Password: "test", Flags: []string{"--no-cache"}}
	}
	cfg := &v1.Config{
		Version: migrations.CurrentVersion, Modno: 1, Instance: "test",
		Repos: []*v1.Repo{repo("main"), repo("offsite")},
		Plans: []*v1.Plan{{
			Id: "plan", Repo: "main", AdditionalRepos: []string{"offsite"}, Paths: []string{t.TempDir()},
			Schedule: &v1.Schedule{Schedule: &v1.Schedule_MaxFrequencyDays{MaxFrequencyDays: 1}},
		}},
	}
	sut := createSystemUnderTest(t, createConfigManager(cfg))
	now := time.Now()
	add := func(r *v1.Repo, daysAgo int) {
		at := now.AddDate(0, 0, -daysAgo).Add(-time.Minute)
		if err := sut.oplog.Add(&v1.Operation{
			InstanceId: "test", RepoId: r.Id, RepoGuid: r.Guid, PlanId: "plan", Status: v1.OperationStatus_STATUS_SUCCESS,
			UnixTimeStartMs: at.UnixMilli(), UnixTimeEndMs: at.UnixMilli(),
			Op: &v1.Operation_OperationBackup{OperationBackup: &v1.OperationBackup{}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for day := 0; day < 10; day++ {
		add(cfg.Repos[0], day)
		if day >= 5 {
			add(cfg.Repos[1], day)
		}
	}

	resp, err := sut.handler.GetSummaryDashboard(context.Background(), connect.NewRequest(&emptypb.Empty{}))
	if err != nil {
		t.Fatal(err)
	}
	statuses := resp.Msg.PlanSummaries[0].RepoStatuses
	if len(statuses) != 2 || statuses[0].Overdue || !statuses[1].Overdue {
		t.Fatalf("RepoStatuses = %v, want only offsite overdue", statuses)
	}
	if got, want := statuses[1].LastOkBackupTimeMs, now.AddDate(0, 0, -5).Add(-time.Minute).UnixMilli(); got != want {
		t.Errorf("offsite: last good backup = %d, want %d", got, want)
	}
}
