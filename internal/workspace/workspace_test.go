package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/tracker"
)

func TestBranchName(t *testing.T) {
	got := BranchName("ENG-155", "Spike: store and rank cached items in search service")
	if !strings.HasPrefix(got, "eng-155-spike-store-and-rank") {
		t.Errorf("unexpected branch name: %q", got)
	}
	if len(got) > 56 {
		t.Errorf("branch too long (%d): %q", len(got), got)
	}
	if strings.HasSuffix(got, "-") {
		t.Errorf("branch should not end with dash: %q", got)
	}
}

func TestExtractKeys(t *testing.T) {
	keys := ExtractStrictKeys("Sign session URLs (ENG-129 / ENG-160) with UTF-8 and SHA-256")
	want := []string{"ENG-129", "ENG-160"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("got %v, want %v", keys, want)
	}

	if k := ExtractKeyFromSlug("eng-166-session-request-id"); k != "ENG-166" {
		t.Errorf("slug got %q, want ENG-166", k)
	}
	if k := ExtractKeyFromSlug("feat/eng-155-cache-spike"); k != "ENG-155" {
		t.Errorf("slash branch got %q, want ENG-155", k)
	}
	if k := ExtractKeyFromSlug("alice/fix/OPS-419_pool"); k != "OPS-419" {
		t.Errorf("nested branch got %q, want OPS-419", k)
	}
	if k := ExtractKeyFromSlug("staging/cache-refresh-20261111"); k != "" {
		t.Errorf("date branch should not match, got %q", k)
	}
	if k := ExtractKeyFromSlug("staging-20261111"); k != "" {
		t.Errorf("8-digit date should not match, got %q", k)
	}
	if k := ExtractKeyFromPath("/Users/me/repo/.coda/worktrees/ops-3268"); k != "OPS-3268" {
		t.Errorf("path got %q, want OPS-3268", k)
	}
	if k := ExtractKeyFromPath("/Users/me/api-server.eng-155"); k != "ENG-155" {
		t.Errorf("dotted path got %q, want ENG-155", k)
	}
}

func TestParseWorktrees(t *testing.T) {
	porcelain := `worktree /repo
HEAD abc123
branch refs/heads/main

worktree /repo/.coda/worktrees/eng-155
HEAD def456
branch refs/heads/eng-155-cache
`
	wts := ParseWorktrees(porcelain, "/repo")
	if len(wts) != 2 {
		t.Fatalf("got %d worktrees, want 2", len(wts))
	}
	if wts[1].IssueKey != "ENG-155" || wts[1].Branch != "eng-155-cache" {
		t.Errorf("unexpected worktree: %+v", wts[1])
	}
}

func TestParseAndIndexPRs(t *testing.T) {
	raw := []byte(`[
		{"number": 55, "title": "old attempt ENG-129", "state": "CLOSED", "url": "https://gh/55", "headRefName": "eng-129-old"},
		{"number": 60, "title": "Sign URLs (ENG-129 / ENG-160)", "state": "OPEN", "url": "https://gh/60", "headRefName": "signed-session-token"},
		{"number": 61, "title": "request id", "state": "MERGED", "url": "https://gh/61", "headRefName": "eng-166-request-id"}
	]`)
	prs, err := ParsePRs(raw, "/repo")
	if err != nil {
		t.Fatalf("ParsePRs error: %v", err)
	}
	idx := IndexPRs(prs)
	if idx["ENG-129"].Number != 60 {
		t.Errorf("expected OPEN PR #60 to beat CLOSED #55 for ENG-129, got #%d", idx["ENG-129"].Number)
	}
	if idx["ENG-160"].Number != 60 {
		t.Errorf("expected PR #60 indexed for ENG-160, got #%d", idx["ENG-160"].Number)
	}
	if idx["ENG-166"].State != "MERGED" {
		t.Errorf("expected MERGED PR for ENG-166, got %+v", idx["ENG-166"])
	}
}

func TestBuildAgentCommand(t *testing.T) {
	cmd := BuildAgentCommand(
		config.AgentConfig{Command: "opencode", Args: []string{"--prompt", "{{prompt}}"}},
		tracker.Issue{Key: "ENG-155", Title: "Spike"},
		"/cache/ENG-155.md",
	)
	if len(cmd) != 3 || cmd[0] != "opencode" || !strings.Contains(cmd[2], "/cache/ENG-155.md") {
		t.Fatalf("unexpected agent cmd: %v", cmd)
	}
}

func TestWorktreeTargetDirAndLifecycle(t *testing.T) {
	if got := WorktreeTargetDir("/repos/api", "/tmp/coda-wts", "ENG-42"); got != "/tmp/coda-wts/api/eng-42" {
		t.Fatalf("absolute worktree dir = %q", got)
	}
	if got := WorktreeTargetDir("/repos/api", ".coda/worktrees", "ENG-42"); got != "/repos/api/.coda/worktrees/eng-42" {
		t.Fatalf("relative worktree dir = %q", got)
	}

	// Real git worktree + setup_cmd + fetch test using a bare origin.
	tmp := t.TempDir()
	origin := filepath.Join(tmp, "origin.git")
	repo := filepath.Join(tmp, "myrepo")
	wtsDir := filepath.Join(tmp, "worktrees")

	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
		}
	}

	runGit(tmp, "init", "--bare", "-b", "main", origin)
	runGit(tmp, "clone", origin, repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "README.md")
	runGit(repo, "commit", "-m", "init")
	runGit(repo, "push", "-u", "origin", "main")
	runGit(repo, "remote", "set-head", "origin", "main")

	// Push a second commit to origin from a separate clone so repo's origin/main is stale.
	other := filepath.Join(tmp, "other")
	runGit(tmp, "clone", origin, other)
	if err := os.WriteFile(filepath.Join(other, "remote-only.txt"), []byte("fresh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(other, "add", "remote-only.txt")
	runGit(other, "commit", "-m", "remote update")
	runGit(other, "push", "origin", "main")

	mgr := NewManager()
	ctx := context.Background()
	wt, created, err := mgr.EnsureWorktree(ctx, repo, wtsDir, "", "LOCAL-7", "Fresh branch")
	if err != nil || !created {
		t.Fatalf("EnsureWorktree = (%+v, %v, %v)", wt, created, err)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "remote-only.txt")); err != nil {
		t.Fatalf("expected fetch to bring remote-only.txt into new worktree: %v", err)
	}

	// Repo itself must stay completely clean (no untracked .coda dir).
	statusCmd := exec.Command("git", "status", "--porcelain")
	statusCmd.Dir = repo
	if out, err := statusCmd.Output(); err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("expected clean repo, got (%q, %v)", string(out), err)
	}

	if err := mgr.RunSetupCmd(ctx, wt.Path, "touch .setup-ok"); err != nil {
		t.Fatalf("RunSetupCmd: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, ".setup-ok")); err != nil {
		t.Fatalf("setup file missing: %v", err)
	}

	if err := mgr.RemoveWorktree(ctx, repo, wt.Path, wt.Branch); err != nil {
		t.Fatalf("RemoveWorktree: %v", err)
	}
}

func TestGitHeadAndDiscoverRepos(t *testing.T) {
	root := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
		}
	}

	// Primary repos under root, including one with a nested subfolder and nested .git dir
	// plus a linked worktree sibling (.git file) that DiscoverRepos must not list or descend.
	repoA := filepath.Join(root, "backend", "rate-limiter")
	repoB := filepath.Join(root, "platform", "api-server")
	wtSibling := filepath.Join(root, "platform", "api-server.signed-token")
	nestedSub := filepath.Join(repoA, "services", "nested-repo")
	for _, d := range []string{repoA, repoB, nestedSub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runGit(repoA, "init", "-b", "feat/ops-419-conn-pool")
	if err := os.WriteFile(filepath.Join(repoA, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repoA, "add", "a.txt")
	runGit(repoA, "commit", "-m", "init a")
	// Fake nested .git inside repoA to verify DiscoverRepos stops at repoA root.
	if err := os.MkdirAll(filepath.Join(nestedSub, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	runGit(repoB, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoB, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repoB, "add", "b.txt")
	runGit(repoB, "commit", "-m", "init b")
	runGit(repoB, "worktree", "add", "-b", "eng-129-signed-token", wtSibling, "main")
	wtSub := filepath.Join(wtSibling, "cmd", "api")
	if err := os.MkdirAll(wtSub, 0o755); err != nil {
		t.Fatal(err)
	}

	// DiscoverRepos returns only primary repo roots, never subfolders or linked worktrees.
	got := DiscoverRepos(root)
	want := []string{repoA, repoB}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DiscoverRepos = %v, want %v", got, want)
	}

	// GitHead on nested subdir of primary repo.
	wtRoot, repoRoot, branch := GitHead(filepath.Join(repoA, "services"))
	if wtRoot != repoA || repoRoot != repoA || branch != "feat/ops-419-conn-pool" {
		t.Fatalf("GitHead(primary subdir) = (%q, %q, %q)", wtRoot, repoRoot, branch)
	}

	// GitHead on nested subdir of linked worktree resolves commondir back to repoB.
	wtRoot, repoRoot, branch = GitHead(wtSub)
	if wtRoot != wtSibling || repoRoot != repoB || branch != "eng-129-signed-token" {
		t.Fatalf("GitHead(worktree subdir) = (%q, %q, %q)", wtRoot, repoRoot, branch)
	}
}
