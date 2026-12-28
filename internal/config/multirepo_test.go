package config

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/garethgeorge/backrest/gen/go/v1"
)

func TestRetainPlanRepos(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		drop   []string
		want   []string
		wantOK bool
	}{
		{name: "nothing dropped", want: []string{"a", "b", "c"}, wantOK: true},
		{name: "additional dropped", drop: []string{"b"}, want: []string{"a", "c"}, wantOK: true},
		{name: "primary dropped promotes the next", drop: []string{"a"}, want: []string{"b", "c"}, wantOK: true},
		{name: "one left", drop: []string{"a", "b"}, want: []string{"c"}, wantOK: true},
		{name: "none left leaves the plan alone", drop: []string{"a", "b", "c"}, want: []string{"a", "b", "c"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := &v1.Plan{Repo: "a", AdditionalRepos: []string{"b", "c"}}
			ok := RetainPlanRepos(plan, func(id string) bool { return !slices.Contains(tc.drop, id) })
			if ok != tc.wantOK {
				t.Errorf("RetainPlanRepos() = %v, want %v", ok, tc.wantOK)
			}
			if got := PlanRepoIDs(plan); !slices.Equal(got, tc.want) {
				t.Errorf("PlanRepoIDs() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateAdditionalRepos(t *testing.T) {
	t.Parallel()

	guidA, guidB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	repos := []*v1.Repo{
		{Id: "main", Uri: "/repo/main", Guid: guidA, Password: "x"},
		{Id: "offsite", Uri: "/repo/offsite", Guid: guidB, Password: "x"},
		{Id: "alias", Uri: "/repo/./main", Guid: guidA, Password: "x"},
		{Id: "new", Uri: "/repo/new", Password: "x", AutoInitialize: true},
		{Id: "new2", Uri: "/repo/new2", Password: "x", AutoInitialize: true},
	}
	tests := []struct {
		name       string
		additional []string
		wantErr    string
	}{
		{name: "none"},
		{name: "distinct repos", additional: []string{"offsite"}},
		{name: "repos without a GUID yet", additional: []string{"new", "new2"}},
		{name: "unknown", additional: []string{"nope"}, wantErr: `additional repo "nope" not found`},
		{name: "primary repeated", additional: []string{"main"}, wantErr: `additional repo "main" is listed more than once`},
		{name: "repeated", additional: []string{"offsite", "offsite"}, wantErr: `additional repo "offsite" is listed more than once`},
		{name: "same repository under two IDs", additional: []string{"alias"}, wantErr: `additional repo "alias" is the same repository as "main"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConfig(&v1.Config{
				Instance: "test",
				Repos:    repos,
				Plans:    []*v1.Plan{{Id: "plan", Repo: "main", AdditionalRepos: tc.additional, Paths: []string{"/data"}}},
			})
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateConfig() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateConfig() error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestCleanupOrphanedRemoteRepoKeepsPlanWithOtherRepos(t *testing.T) {
	t.Parallel()

	cfg := &v1.Config{
		Repos: []*v1.Repo{
			{Id: "local", Uri: "/repo/local"},
			{Id: "gone", Uri: "/repo/gone", OriginInstanceId: "removed-peer"},
		},
		Plans: []*v1.Plan{
			{Id: "gone-only", Repo: "gone"},
			{Id: "gone-primary", Repo: "gone", AdditionalRepos: []string{"local"}},
			{Id: "gone-additional", Repo: "local", AdditionalRepos: []string{"gone"}},
		},
	}
	cleanupOrphanedRemoteReposAndPlans(cfg)

	if len(cfg.Plans) != 2 {
		t.Fatalf("got %d plans, want 2: %v", len(cfg.Plans), cfg.Plans)
	}
	for _, plan := range cfg.Plans {
		if got := PlanRepoIDs(plan); !slices.Equal(got, []string{"local"}) {
			t.Errorf("plan %q repos = %q, want only local", plan.Id, got)
		}
	}
}
