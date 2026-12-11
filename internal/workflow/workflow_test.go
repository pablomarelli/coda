package workflow

import (
	"path/filepath"
	"testing"

	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/rex"
	"github.com/pablomarelli/coda/internal/tracker"
	"github.com/pablomarelli/coda/internal/workspace"
)

func TestResolveProjectPerTicketRepo(t *testing.T) {
	dir := t.TempDir()
	local := tracker.NewLocalStore(filepath.Join(dir, "local.json"))
	iss, err := local.CreateIssue("Scratch task", "", "LOCAL")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Projects["ENG"] = config.ProjectConfig{Repo: "/repos/api", RexSession: "platform"}

	if _, ok := ResolveProject(cfg, local, iss); ok {
		t.Fatalf("expected unmapped LOCAL ticket to return false")
	}

	// Setting a per-ticket repo resolves without polluting cfg.Projects["LOCAL"].
	if err := local.SetRepo(iss.Key, "/repos/custom"); err != nil {
		t.Fatal(err)
	}
	pc, ok := ResolveProject(cfg, local, iss)
	if !ok || pc.Repo != "/repos/custom" || pc.RexSession != "custom" {
		t.Fatalf("ResolveProject = (%+v, %v)", pc, ok)
	}

	// If per-ticket repo matches a configured project, inherit its RexSession.
	if err := local.SetRepo(iss.Key, "/repos/api"); err != nil {
		t.Fatal(err)
	}
	pc, ok = ResolveProject(cfg, local, iss)
	if !ok || pc.RexSession != "platform" {
		t.Fatalf("expected inherited RexSession platform, got %+v", pc)
	}
}

func TestEnrichPanesFromWorkspace(t *testing.T) {
	wts := map[string]workspace.Worktree{
		"ENG-163": {Path: "/wts/api-server/webhook-token", Branch: "eng-163-webhook", IssueKey: "ENG-163"},
	}
	prs := map[string]workspace.PR{
		"ENG-129": {Number: 60, State: "OPEN", HeadRefName: "signed-session-token", RepoPath: "/repos/api-server"},
		"OPS-999": {Number: 12, State: "OPEN", HeadRefName: "shared-branch", RepoPath: "/repos/rate-limiter"},
		"ENG-888": {Number: 99, State: "OPEN", HeadRefName: "shared-branch", RepoPath: "/repos/api-server"},
	}
	panes := []rex.Pane{
		{BlockID: "b1", CWD: "/wts/api-server/webhook-token/cmd/api"},
		{BlockID: "b2", CWD: "/repos/api-server.signed", Branch: "signed-session-token", RepoRoot: "/repos/api-server"},
		{BlockID: "b3", CWD: "/repos/rate-limiter", Branch: "shared-branch", RepoRoot: "/repos/rate-limiter"},
		{BlockID: "b4", CWD: "/repos/api-server", Branch: "main", RepoRoot: "/repos/api-server"},
	}

	EnrichPanesFromWorkspace(panes, wts, prs)

	if panes[0].IssueKey != "ENG-163" {
		t.Errorf("worktree subdir pane got %q, want ENG-163", panes[0].IssueKey)
	}
	if panes[1].IssueKey != "ENG-129" {
		t.Errorf("PR branch pane got %q, want ENG-129", panes[1].IssueKey)
	}
	if panes[2].IssueKey != "OPS-999" {
		t.Errorf("repo-disambiguated PR branch pane got %q, want OPS-999", panes[2].IssueKey)
	}
	if panes[3].IssueKey != "" {
		t.Errorf("main branch pane should not match, got %q", panes[3].IssueKey)
	}
}
