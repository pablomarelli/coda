package tracker

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestLocalStoreLifecycle(t *testing.T) {
	store := NewLocalStore(filepath.Join(t.TempDir(), "local-issues.json"))
	ctx := context.Background()

	iss1, err := store.CreateIssue("Refactor worktree cleanup", "Handle bare repos cleanly", "ENG")
	if err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	if iss1.Key != "LOCAL-1" || iss1.ProjectKey != "ENG" || iss1.StatusCategory != StatusTodo {
		t.Fatalf("unexpected issue 1: %+v", iss1)
	}

	iss2, err := store.CreateIssue("Try new theme", "", "")
	if err != nil {
		t.Fatalf("CreateIssue 2: %v", err)
	}
	if iss2.Key != "LOCAL-2" || iss2.ProjectKey != "LOCAL" {
		t.Fatalf("unexpected issue 2: %+v", iss2)
	}

	if _, err := store.UpdateIssue("LOCAL-1", "Refactor cleanup v2", "Updated body"); err != nil {
		t.Fatalf("UpdateIssue: %v", err)
	}
	got, err := store.GetIssue(ctx, "LOCAL-1")
	if err != nil || got.Title != "Refactor cleanup v2" || got.Description != "Updated body" {
		t.Fatalf("GetIssue after update: (%+v, %v)", got, err)
	}

	// Transition LOCAL-1 to Done and verify ListIssues respects IncludeDone.
	toName, err := store.TransitionToCategory(ctx, "LOCAL-1", StatusDone, nil)
	if err != nil || toName != "Done" {
		t.Fatalf("TransitionToCategory: (%q, %v)", toName, err)
	}
	active, err := store.ListIssues(ctx, ListFilter{IncludeDone: false})
	if err != nil || len(active) != 1 || active[0].Key != "LOCAL-2" {
		t.Fatalf("expected only LOCAL-2 active, got (%+v, %v)", active, err)
	}
	all, err := store.ListIssues(ctx, ListFilter{IncludeDone: true})
	if err != nil || len(all) != 2 {
		t.Fatalf("expected 2 issues with IncludeDone, got (%+v, %v)", all, err)
	}

	// Transitions exclude current status.
	trs, err := store.ListTransitions(ctx, "LOCAL-2")
	if err != nil || len(trs) != 3 {
		t.Fatalf("expected 3 transitions from Todo, got (%+v, %v)", trs, err)
	}

	// Per-ticket repo, project retagging, and deletion.
	if err := store.SetRepo("LOCAL-2", "/tmp/myrepo"); err != nil {
		t.Fatalf("SetRepo: %v", err)
	}
	if got := store.RepoFor("LOCAL-2"); got != "/tmp/myrepo" {
		t.Fatalf("RepoFor = %q, want /tmp/myrepo", got)
	}
	retagged, err := store.SetProject("LOCAL-2", "CODA")
	if err != nil || retagged.ProjectKey != "CODA" {
		t.Fatalf("SetProject = (%+v, %v)", retagged, err)
	}
	if got := store.RepoFor("LOCAL-2"); got != "" {
		t.Fatalf("expected Repo cleared when tagged to project, got %q", got)
	}
	if err := store.DeleteIssue("LOCAL-2"); err != nil {
		t.Fatalf("DeleteIssue: %v", err)
	}
	if _, err := store.GetIssue(ctx, "LOCAL-2"); err == nil {
		t.Fatalf("expected LOCAL-2 to be deleted")
	}
}

func TestParseNewIssueInput(t *testing.T) {
	cases := []struct {
		raw, def, wantProj, wantTitle string
	}{
		{"Fix cache leak", "All", "LOCAL", "Fix cache leak"},
		{"Fix cache leak", "ENG", "ENG", "Fix cache leak"},
		{"ENG: Fix cache leak", "All", "ENG", "Fix cache leak"},
		{"Spike: caching test", "All", "LOCAL", "Spike: caching test"},
		{"CODA: add local tickets", "ENG", "CODA", "add local tickets"},
	}
	for _, tc := range cases {
		proj, title := ParseNewIssueInput(tc.raw, tc.def)
		if proj != tc.wantProj || title != tc.wantTitle {
			t.Errorf("ParseNewIssueInput(%q, %q) = (%q, %q), want (%q, %q)", tc.raw, tc.def, proj, title, tc.wantProj, tc.wantTitle)
		}
	}
}

type failingRemote struct{}

func (failingRemote) Name() string { return "jira" }
func (failingRemote) ListIssues(context.Context, ListFilter) ([]Issue, error) {
	return nil, errors.New("offline")
}
func (failingRemote) GetIssue(context.Context, string) (Issue, error) { return Issue{}, errors.New("offline") }
func (failingRemote) ListTransitions(context.Context, string) ([]Transition, error) {
	return nil, errors.New("offline")
}
func (failingRemote) TransitionIssue(context.Context, string, string) error { return errors.New("offline") }
func (failingRemote) TransitionToCategory(context.Context, string, StatusCategory, []string) (string, error) {
	return "", errors.New("offline")
}

func TestMultiTrackerRoutingAndOfflineLocal(t *testing.T) {
	local := NewLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if _, err := local.CreateIssue("Offline task", "", "LOCAL"); err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	mt := NewMultiTracker(failingRemote{}, local)

	issues, err := mt.ListIssues(context.Background(), ListFilter{})
	if err == nil {
		t.Fatalf("expected remote error to propagate")
	}
	if len(issues) != 1 || issues[0].Key != "LOCAL-1" {
		t.Fatalf("expected local issue even when remote fails, got %+v", issues)
	}
	got, err := mt.GetIssue(context.Background(), "LOCAL-1")
	if err != nil || got.Title != "Offline task" {
		t.Fatalf("expected local routing for LOCAL-1, got (%+v, %v)", got, err)
	}
	if _, err := mt.GetIssue(context.Background(), "ENG-155"); err == nil {
		t.Fatalf("expected ENG-155 to route to failing remote")
	}
}
