package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/tracker"
)

type Runner func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

func defaultRunner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
		}
		return nil, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

type Manager struct {
	Run Runner
}

func NewManager() *Manager {
	return &Manager{Run: defaultRunner}
}

func (m *Manager) run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if m.Run == nil {
		return defaultRunner(ctx, dir, name, args...)
	}
	return m.Run(ctx, dir, name, args...)
}

type Worktree struct {
	Path     string `json:"path"`
	Branch   string `json:"branch"`
	Head     string `json:"head,omitempty"`
	IssueKey string `json:"issue_key,omitempty"`
	RepoRoot string `json:"repo_root,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
}

type PR struct {
	Number         int      `json:"number"`
	Title          string   `json:"title"`
	State          string   `json:"state"` // OPEN, MERGED, CLOSED
	URL            string   `json:"url"`
	HeadRefName    string   `json:"headRefName"`
	IsDraft        bool     `json:"isDraft"`
	ReviewDecision string   `json:"reviewDecision"`
	RepoPath       string   `json:"-"`
	IssueKeys      []string `json:"-"`
}

var (
	strictKeyRe = regexp.MustCompile(`\b([A-Z][A-Z0-9]{1,9}-\d{1,6})\b`)
	slugKeyRe   = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{1,9}-\d{1,6})(?:[-_.]|$)`)
	nonSlugRe   = regexp.MustCompile(`[^a-z0-9]+`)
)

var ignoredKeys = map[string]struct{}{
	"UTF-8":    {},
	"UTF-16":   {},
	"UTF-32":   {},
	"SHA-1":    {},
	"SHA-256":  {},
	"SHA-512":  {},
	"HTTP-1":   {},
	"HTTP-2":   {},
	"HTTP-3":   {},
	"ISO-8601": {},
	"RFC-3339": {},
	"EC-2":     {},
	"S3-1":     {},
}

func isValidIssueKey(k string) bool {
	if k == "" {
		return false
	}
	_, bad := ignoredKeys[strings.ToUpper(k)]
	return !bad
}

// ExtractStrictKeys extracts uppercase tracker keys like ENG-155 from free text.
func ExtractStrictKeys(text string) []string {
	matches := strictKeyRe.FindAllStringSubmatch(text, -1)
	seen := map[string]struct{}{}
	var out []string
	for _, m := range matches {
		k := m[1]
		if !isValidIssueKey(k) {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	return out
}

// ExtractKeyFromSlug extracts an issue key from a branch name, label, or
// directory segment (e.g. "eng-166-fix-cache" or "feat/eng-166-fix-cache").
func ExtractKeyFromSlug(slug string) string {
	slug = strings.TrimSpace(slug)
	for _, seg := range strings.Split(slug, "/") {
		if m := slugKeyRe.FindStringSubmatch(seg); len(m) == 2 {
			k := strings.ToUpper(m[1])
			if isValidIssueKey(k) {
				return k
			}
		}
	}
	if keys := ExtractStrictKeys(slug); len(keys) > 0 {
		return keys[0]
	}
	return ""
}

// ExtractKeyFromPath looks at the last path segments of a directory (such as a
// worktree path) for an issue key.
func ExtractKeyFromPath(p string) string {
	cleaned := filepath.Clean(p)
	base := filepath.Base(cleaned)
	if k := ExtractKeyFromSlug(base); k != "" {
		return k
	}
	// Support worktrees named like "repo.eng-155" or "repo-ENG-155".
	for _, part := range strings.FieldsFunc(base, func(r rune) bool { return r == '.' || r == '_' }) {
		if k := ExtractKeyFromSlug(part); k != "" {
			return k
		}
	}
	return ""
}

func BranchName(key, title string) string {
	prefix := strings.ToLower(strings.TrimSpace(key))
	slug := nonSlugRe.ReplaceAllString(strings.ToLower(title), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return prefix
	}
	full := prefix + "-" + slug
	const maxLen = 56
	if len(full) > maxLen {
		full = strings.TrimRight(full[:maxLen], "-")
	}
	return full
}

func (m *Manager) DetectGitRoot(ctx context.Context, dir string) string {
	out, err := m.run(ctx, dir, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// GitHead walks up from dir to the enclosing git repo or linked worktree and
// reads HEAD directly without spawning git. It returns the worktree root,
// primary repository root, and current branch (empty if detached).
func GitHead(dir string) (wtRoot, repoRoot, branch string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", "", ""
	}
	cur := filepath.Clean(config.ExpandPath(dir))
	for {
		dotGit := filepath.Join(cur, ".git")
		fi, err := os.Stat(dotGit)
		if err == nil {
			wtRoot = cur
			repoRoot = cur
			gitDir := dotGit
			if !fi.IsDir() {
				raw, readErr := os.ReadFile(dotGit)
				if readErr != nil {
					return wtRoot, repoRoot, ""
				}
				line := strings.TrimSpace(string(raw))
				if !strings.HasPrefix(line, "gitdir:") {
					return wtRoot, repoRoot, ""
				}
				gitDir = strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
				if !filepath.IsAbs(gitDir) {
					gitDir = filepath.Clean(filepath.Join(cur, gitDir))
				}
				if cd, cdErr := os.ReadFile(filepath.Join(gitDir, "commondir")); cdErr == nil {
					common := strings.TrimSpace(string(cd))
					if common != "" {
						if !filepath.IsAbs(common) {
							common = filepath.Clean(filepath.Join(gitDir, common))
						}
						repoRoot = filepath.Dir(common)
					}
				}
			}
			if headRaw, headErr := os.ReadFile(filepath.Join(gitDir, "HEAD")); headErr == nil {
				head := strings.TrimSpace(string(headRaw))
				if strings.HasPrefix(head, "ref: refs/heads/") {
					branch = strings.TrimPrefix(head, "ref: refs/heads/")
				} else if strings.HasPrefix(head, "ref: ") {
					branch = strings.TrimPrefix(head, "ref: ")
				}
			}
			return wtRoot, repoRoot, branch
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", "", ""
		}
		cur = parent
	}
}

// DiscoverRepos walks root for primary git repositories (.git directory),
// stopping immediately at every git root (including linked worktrees) so
// subfolders under a project are never descended or returned.
func DiscoverRepos(root string) []string {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	root = filepath.Clean(config.ExpandPath(root))
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil
	}
	const maxDepth = 4
	var repos []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || !d.IsDir() {
			return nil
		}
		if path != root {
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "__pycache__" {
				return filepath.SkipDir
			}
		}
		if fi, statErr := os.Stat(filepath.Join(path, ".git")); statErr == nil {
			if fi.IsDir() {
				repos = append(repos, path)
			}
			return filepath.SkipDir
		}
		if path != root {
			rel, relErr := filepath.Rel(root, path)
			if relErr == nil && strings.Count(rel, string(filepath.Separator))+1 >= maxDepth {
				return filepath.SkipDir
			}
		}
		return nil
	})
	sort.Strings(repos)
	return repos
}

func (m *Manager) ListWorktrees(ctx context.Context, repoPath string) ([]Worktree, error) {
	repoPath = config.ExpandPath(repoPath)
	out, err := m.run(ctx, repoPath, "git", "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return ParseWorktrees(string(out), repoPath), nil
}

func ParseWorktrees(porcelain, repoRoot string) []Worktree {
	var list []Worktree
	var cur *Worktree

	flush := func() {
		if cur == nil || cur.Path == "" {
			return
		}
		if cur.IssueKey == "" {
			if cur.Branch != "" {
				cur.IssueKey = ExtractKeyFromSlug(cur.Branch)
			}
			if cur.IssueKey == "" {
				cur.IssueKey = ExtractKeyFromPath(cur.Path)
			}
		}
		list = append(list, *cur)
		cur = nil
	}

	for _, line := range strings.Split(porcelain, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &Worktree{
				Path:     strings.TrimSpace(strings.TrimPrefix(line, "worktree ")),
				RepoRoot: repoRoot,
			}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "bare":
			cur.Bare = true
		}
	}
	flush()
	return list
}

// WorktreeTargetDir resolves the directory for a ticket's worktree. Absolute
// (and ~/...) paths isolate worktrees per repo under <dir>/<repo>/<key> so
// repositories stay untracked-file free; relative paths remain repo-relative.
func WorktreeTargetDir(repoPath, worktreesDir, key string) string {
	repoPath = config.ExpandPath(repoPath)
	if strings.TrimSpace(worktreesDir) == "" {
		worktreesDir = config.DefaultWorktreesDir()
	}
	expanded := config.ExpandPath(strings.TrimSpace(worktreesDir))
	lowerKey := strings.ToLower(strings.TrimSpace(key))
	if filepath.IsAbs(expanded) {
		return filepath.Join(expanded, filepath.Base(repoPath), lowerKey)
	}
	return filepath.Join(repoPath, expanded, lowerKey)
}

func (m *Manager) EnsureWorktree(ctx context.Context, repoPath, worktreesDir, baseBranch, key, title string) (Worktree, bool, error) {
	repoPath = config.ExpandPath(repoPath)
	targetDir := WorktreeTargetDir(repoPath, worktreesDir, key)
	upperKey := strings.ToUpper(strings.TrimSpace(key))

	existing, err := m.ListWorktrees(ctx, repoPath)
	if err != nil {
		return Worktree{}, false, err
	}
	for _, wt := range existing {
		if wt.Bare {
			continue
		}
		if wt.Path == targetDir || (wt.IssueKey == upperKey && wt.Path != repoPath) {
			return wt, false, nil
		}
	}

	if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
		return Worktree{}, false, fmt.Errorf("create worktrees dir: %w", err)
	}

	branch := BranchName(key, title)
	if _, err := m.run(ctx, repoPath, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		if _, err := m.run(ctx, repoPath, "git", "worktree", "add", targetDir, branch); err != nil {
			return Worktree{}, false, err
		}
	} else {
		startPoint := strings.TrimSpace(baseBranch)
		if startPoint == "" {
			if out, err := m.run(ctx, repoPath, "git", "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
				startPoint = strings.TrimSpace(string(out))
			} else {
				startPoint = "HEAD"
			}
		}
		m.fetchBaseRef(ctx, repoPath, startPoint)
		if _, err := m.run(ctx, repoPath, "git", "worktree", "add", "-b", branch, targetDir, startPoint); err != nil {
			return Worktree{}, false, err
		}
	}

	return Worktree{
		Path:     targetDir,
		Branch:   branch,
		IssueKey: upperKey,
		RepoRoot: repoPath,
	}, true, nil
}

// fetchBaseRef refreshes a remote-tracking base ref (e.g. origin/main) before
// branching so new worktrees start up to date without failing offline.
func (m *Manager) fetchBaseRef(ctx context.Context, repoPath, startPoint string) {
	remote, branch, ok := strings.Cut(startPoint, "/")
	if !ok || remote == "" || branch == "" || remote == "refs" {
		return
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	_, _ = m.run(fetchCtx, repoPath, "git", "fetch", "--quiet", remote, branch)
}

func (m *Manager) RunSetupCmd(ctx context.Context, wtPath, setupCmd string) error {
	setupCmd = strings.TrimSpace(setupCmd)
	if setupCmd == "" {
		return nil
	}
	_, err := m.run(ctx, wtPath, "sh", "-c", setupCmd)
	return err
}

func (m *Manager) RemoveWorktree(ctx context.Context, repoPath, wtPath, branch string) error {
	repoPath = config.ExpandPath(repoPath)
	if wtPath != "" && wtPath != repoPath {
		if _, err := m.run(ctx, repoPath, "git", "worktree", "remove", "--force", wtPath); err != nil {
			return err
		}
	}
	if branch != "" && branch != "main" && branch != "master" {
		// Best-effort local branch delete: safe -d first, ignore if unmerged.
		_, _ = m.run(ctx, repoPath, "git", "branch", "-d", branch)
	}
	return nil
}

func (m *Manager) ListPRs(ctx context.Context, repoPath string) ([]PR, error) {
	repoPath = config.ExpandPath(repoPath)
	out, err := m.run(ctx, repoPath, "gh", "pr", "list",
		"--state", "all",
		"--limit", "40",
		"--json", "number,title,state,url,headRefName,isDraft,reviewDecision",
	)
	if err != nil {
		return nil, err
	}
	return ParsePRs(out, repoPath)
}

func ParsePRs(raw []byte, repoPath string) ([]PR, error) {
	var prs []PR
	if err := json.Unmarshal(raw, &prs); err != nil {
		return nil, fmt.Errorf("parse gh pr list: %w", err)
	}
	for i := range prs {
		prs[i].RepoPath = repoPath
		seen := map[string]struct{}{}
		add := func(k string) {
			if k == "" {
				return
			}
			if _, ok := seen[k]; ok {
				return
			}
			seen[k] = struct{}{}
			prs[i].IssueKeys = append(prs[i].IssueKeys, k)
		}
		add(ExtractKeyFromSlug(prs[i].HeadRefName))
		for _, k := range ExtractStrictKeys(prs[i].HeadRefName) {
			add(k)
		}
		for _, k := range ExtractStrictKeys(prs[i].Title) {
			add(k)
		}
	}
	return prs, nil
}

func IndexPRs(prs []PR) map[string]PR {
	out := make(map[string]PR, len(prs))
	for _, pr := range prs {
		for _, key := range pr.IssueKeys {
			cur, exists := out[key]
			if !exists || prRank(pr) > prRank(cur) || (prRank(pr) == prRank(cur) && pr.Number > cur.Number) {
				out[key] = pr
			}
		}
	}
	return out
}

func prRank(pr PR) int {
	switch strings.ToUpper(pr.State) {
	case "OPEN":
		return 3
	case "MERGED":
		return 2
	case "CLOSED":
		return 1
	default:
		return 0
	}
}

func BriefDir() string {
	if xdg := os.Getenv("XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(xdg, "coda", "briefs")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "coda-briefs")
	}
	return filepath.Join(home, ".cache", "coda", "briefs")
}

func WriteBrief(issue tracker.Issue) (string, error) {
	dir := BriefDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, issue.Key+".md")

	var b strings.Builder
	fmt.Fprintf(&b, "# %s: %s\n\n", issue.Key, issue.Title)
	if issue.URL != "" {
		fmt.Fprintf(&b, "- URL: %s\n", issue.URL)
	}
	if issue.Status != "" {
		fmt.Fprintf(&b, "- Status: %s\n", issue.Status)
	}
	if issue.Priority != "" {
		fmt.Fprintf(&b, "- Priority: %s\n", issue.Priority)
	}
	if issue.Type != "" {
		fmt.Fprintf(&b, "- Type: %s\n", issue.Type)
	}
	if issue.ParentKey != "" {
		fmt.Fprintf(&b, "- Parent: %s %s\n", issue.ParentKey, issue.ParentTitle)
	}
	if len(issue.Labels) > 0 {
		fmt.Fprintf(&b, "- Labels: %s\n", strings.Join(issue.Labels, ", "))
	}
	if issue.Description != "" {
		fmt.Fprintf(&b, "\n## Description\n\n%s\n", issue.Description)
	}
	if len(issue.Subtasks) > 0 {
		b.WriteString("\n## Subtasks\n\n")
		for _, st := range issue.Subtasks {
			fmt.Fprintf(&b, "- [%s] %s: %s\n", st.Status, st.Key, st.Title)
		}
	}
	if len(issue.Comments) > 0 {
		b.WriteString("\n## Recent Comments\n\n")
		start := 0
		if len(issue.Comments) > 5 {
			start = len(issue.Comments) - 5
		}
		for _, c := range issue.Comments[start:] {
			fmt.Fprintf(&b, "### %s (%s)\n\n%s\n\n", c.Author, c.Created, c.Body)
		}
	}

	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func BuildAgentCommand(agentCfg config.AgentConfig, issue tracker.Issue, briefPath string) []string {
	prompt := fmt.Sprintf("Work on %s: %s.", issue.Key, issue.Title)
	if briefPath != "" {
		prompt = fmt.Sprintf("Work on %s: %s. Read the full issue brief at %s before starting.", issue.Key, issue.Title, briefPath)
	}
	replacer := strings.NewReplacer(
		"{{prompt}}", prompt,
		"{{brief_file}}", briefPath,
		"{{key}}", issue.Key,
		"{{title}}", issue.Title,
		"{{url}}", issue.URL,
	)
	cmd := []string{agentCfg.Command}
	for _, arg := range agentCfg.Args {
		cmd = append(cmd, replacer.Replace(arg))
	}
	return cmd
}
