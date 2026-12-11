package rex

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParsePanesJSON(t *testing.T) {
	raw := []byte(`[
		{
			"session_id": "session:1",
			"session_label": "platform",
			"window_id": "window:1",
			"window_label": "Window 1234",
			"block_id": "block:self",
			"block_label": "shell",
			"title": "coda",
			"status": {"records": {}},
			"process": {"foreground": {"name": "coda", "cwd": "/Users/me"}, "ancestors": {}}
		},
		{
			"session_id": "session:2",
			"session_label": "backend-api",
			"window_id": "window:2",
			"window_label": "Window 7257",
			"block_id": "block:agent",
			"block_label": "shell",
			"title": "OC | Existing integration like OPS-3268",
			"status": {"records": [
				{"state": "idle", "app": "opencode", "effective_app": "opencode"},
				{"state": "working", "app": "opencode", "effective_app": "opencode"}
			]},
			"process": {"foreground": {"name": "opencode.exe", "cwd": "/Users/me/projects/backend/api"}}
		},
		{
			"session_id": "session:3",
			"session_label": "web-server",
			"window_id": "window:3",
			"window_label": "ENG-155",
			"block_id": "block:wt",
			"block_label": "ENG-155",
			"title": "",
			"status": {"records": [{"state": "done", "effective_app": "claude"}]},
			"process": {"ancestors": [{"name": "zsh", "cwd": "/repo/.coda/worktrees/eng-155"}]}
		}
	]`)

	panes, err := ParsePanesJSON(raw, "block:self")
	if err != nil {
		t.Fatalf("ParsePanesJSON error: %v", err)
	}
	if len(panes) != 3 {
		t.Fatalf("got %d panes, want 3", len(panes))
	}
	if !panes[0].IsSelf {
		t.Errorf("expected pane 0 to be marked IsSelf")
	}
	if panes[1].State != StateWorking || panes[1].IssueKey != "OPS-3268" || !panes[1].IsAgent() {
		t.Errorf("unexpected pane 1: %+v", panes[1])
	}
	if panes[2].State != StateDone || panes[2].IssueKey != "ENG-155" || panes[2].CWD != "/repo/.coda/worktrees/eng-155" {
		t.Errorf("unexpected pane 2: %+v", panes[2])
	}

	empty, err := ParsePanesJSON([]byte("{}"), "")
	if err != nil || len(empty) != 0 {
		t.Errorf("expected empty Lua object to decode cleanly, got (%v, %v)", empty, err)
	}
}

func TestParseLaunchResult(t *testing.T) {
	// rex run --json (new window)
	winRes := parseLaunchResult([]byte(`{"window_id":"window:1","block_ids":["block:1"],"revision":12}`))
	if winRes.WindowID != "window:1" || winRes.BlockID != "block:1" {
		t.Fatalf("new window parse = %+v", winRes)
	}

	// rex run --split=right --json
	splitRes := parseLaunchResult([]byte(`{"anchor_id":"block:0","block_ids":["block:2"],"split_ids":["split:1"],"revision":35}`))
	if splitRes.BlockID != "block:2" {
		t.Fatalf("split parse = %+v", splitRes)
	}

	// rex new --json
	newRes := parseLaunchResult([]byte(`{"session_id":"session:9","initial_windows":[{"window_id":"window:9","block_ids":["block:9"],"revision":1}]}`))
	if newRes.SessionID != "session:9" || newRes.WindowID != "window:9" || newRes.BlockID != "block:9" {
		t.Fatalf("rex new parse = %+v", newRes)
	}
}

func TestEnrichPanesGit(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "api-server")
	wtDir := filepath.Join(tmp, "api-server.custom-name")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "README.md")
	runGit(repo, "commit", "-m", "init")
	runGit(repo, "worktree", "add", "-b", "feat/eng-155-spike", wtDir, "main")
	nested := filepath.Join(wtDir, "pkg", "search")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	panes := []Pane{
		{BlockID: "b1", CWD: nested, Title: "OC | Spike caching", App: "opencode", State: StateWorking},
		{BlockID: "b2", CWD: repo, Title: "zsh", State: StateOpen},
	}
	EnrichPanesGit(panes)

	if panes[0].IssueKey != "ENG-155" || panes[0].Branch != "feat/eng-155-spike" || panes[0].RepoRoot != repo {
		t.Fatalf("pane 0 enrichment = %+v", panes[0])
	}
	if panes[1].IssueKey != "" || panes[1].Branch != "main" {
		t.Fatalf("pane 1 on main should stay unlinked, got %+v", panes[1])
	}
}
