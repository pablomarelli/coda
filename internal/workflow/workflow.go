package workflow

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/pablomarelli/coda/internal/activity"
	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/rex"
	"github.com/pablomarelli/coda/internal/tracker"
	"github.com/pablomarelli/coda/internal/workspace"
)

type Deps struct {
	Config    config.Config
	Tracker   tracker.Tracker
	Local     *tracker.LocalStore
	Rex       *rex.Client
	Workspace *workspace.Manager
	Activity  *activity.Log
}

// ResolveProject finds the repository and Rex session config for an issue,
// checking per-ticket local repo overrides before config.Projects.
func ResolveProject(cfg config.Config, local *tracker.LocalStore, iss tracker.Issue) (config.ProjectConfig, bool) {
	if local != nil && local.Owns(iss.Key) {
		if repo := strings.TrimSpace(local.RepoFor(iss.Key)); repo != "" {
			if projKey, ok := cfg.ProjectKeyForRepo(repo); ok {
				if pc, ok := cfg.ProjectFor(projKey); ok && strings.TrimSpace(pc.Repo) != "" {
					return pc, true
				}
			}
			return config.ProjectConfig{
				Repo:       repo,
				RexSession: filepath.Base(config.ExpandPath(repo)),
			}, true
		}
	}
	if pc, ok := cfg.ProjectFor(iss.ProjectKey); ok && strings.TrimSpace(pc.Repo) != "" {
		return pc, true
	}
	return config.ProjectConfig{}, false
}

// CollectRepos deduplicates all repositories configured in projects, local
// ticket overrides, and an optional current git root.
func CollectRepos(cfg config.Config, local *tracker.LocalStore, extra ...string) []string {
	seen := map[string]struct{}{}
	var repos []string
	add := func(p string) {
		p = config.ExpandPath(strings.TrimSpace(p))
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			repos = append(repos, p)
		}
	}
	for _, pc := range cfg.Projects {
		add(pc.Repo)
	}
	if local != nil {
		for _, r := range local.Repos() {
			add(r)
		}
	}
	for _, p := range extra {
		add(p)
	}
	return repos
}

// ScanWorkspace lists worktrees and GitHub PRs concurrently across repos.
func ScanWorkspace(ctx context.Context, ws *workspace.Manager, repos []string) (map[string]workspace.Worktree, map[string]workspace.PR) {
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		wts = map[string]workspace.Worktree{}
		prs []workspace.PR
	)
	for _, repo := range repos {
		wg.Add(1)
		go func(r string) {
			defer wg.Done()
			if list, err := ws.ListWorktrees(ctx, r); err == nil {
				mu.Lock()
				for _, wt := range list {
					if wt.IssueKey != "" && !wt.Bare && wt.Path != r {
						wts[wt.IssueKey] = wt
					}
				}
				mu.Unlock()
			}
			if list, err := ws.ListPRs(ctx, r); err == nil {
				mu.Lock()
				prs = append(prs, list...)
				mu.Unlock()
			}
		}(repo)
	}
	wg.Wait()
	return wts, workspace.IndexPRs(prs)
}

// EnrichPanesFromWorkspace fills missing pane issue keys by matching pane CWDs
// against known git worktrees (exact or subdirectory, longest prefix wins) and
// matching pane git branches against known GitHub PR head branches.
func EnrichPanesFromWorkspace(panes []rex.Pane, wts map[string]workspace.Worktree, prs map[string]workspace.PR) {
	if len(panes) == 0 {
		return
	}
	type prEntry struct {
		key      string
		repoPath string
	}
	prByBranch := make(map[string][]prEntry, len(prs))
	for key, pr := range prs {
		if pr.HeadRefName == "" || pr.HeadRefName == "main" || pr.HeadRefName == "master" {
			continue
		}
		repoPath := ""
		if pr.RepoPath != "" {
			repoPath = filepath.Clean(config.ExpandPath(pr.RepoPath))
		}
		prByBranch[pr.HeadRefName] = append(prByBranch[pr.HeadRefName], prEntry{key: key, repoPath: repoPath})
	}

	for b := range prByBranch {
		sort.Slice(prByBranch[b], func(i, j int) bool {
			return prByBranch[b][i].key < prByBranch[b][j].key
		})
	}

	for i := range panes {
		p := &panes[i]
		if p.IssueKey != "" {
			continue
		}
		if p.CWD != "" && len(wts) > 0 {
			cwd := filepath.Clean(config.ExpandPath(p.CWD))
			bestLen := 0
			bestKey := ""
			for key, wt := range wts {
				wtPath := filepath.Clean(config.ExpandPath(wt.Path))
				if wtPath == "" {
					continue
				}
				if cwd == wtPath || strings.HasPrefix(cwd, wtPath+string(filepath.Separator)) {
					if len(wtPath) > bestLen {
						bestLen = len(wtPath)
						bestKey = key
					}
				}
			}
			if bestKey != "" {
				p.IssueKey = bestKey
				continue
			}
		}
		if p.Branch != "" && p.Branch != "main" && p.Branch != "master" {
			candidates := prByBranch[p.Branch]
			if len(candidates) == 0 {
				continue
			}
			paneRepo := ""
			if p.RepoRoot != "" {
				paneRepo = filepath.Clean(config.ExpandPath(p.RepoRoot))
			}
			for _, c := range candidates {
				if paneRepo == "" || c.repoPath == "" || paneRepo == c.repoPath {
					p.IssueKey = c.key
					break
				}
			}
		}
	}
}

type LaunchResult struct {
	Issue           tracker.Issue      `json:"issue"`
	Worktree        workspace.Worktree `json:"worktree"`
	WorktreeCreated bool               `json:"worktree_created"`
	BriefPath       string             `json:"brief_path"`
	SessionLabel    string             `json:"session_label"`
	Rex             rex.LaunchResult   `json:"rex"`
	Warnings        []string           `json:"warnings,omitempty"`
}

func Launch(ctx context.Context, deps Deps, iss tracker.Issue, projCfg config.ProjectConfig, mode rex.LaunchMode) (LaunchResult, error) {
	fullIssue := iss
	if fetched, err := deps.Tracker.GetIssue(ctx, iss.Key); err == nil {
		fullIssue = fetched
	}

	briefPath, briefErr := workspace.WriteBrief(fullIssue)
	wt, created, err := deps.Workspace.EnsureWorktree(ctx, projCfg.Repo, deps.Config.WorktreesDir, projCfg.BaseBranch, fullIssue.Key, fullIssue.Title)
	if err != nil {
		return LaunchResult{}, fmt.Errorf("worktree failed: %w", err)
	}

	var warnings []string
	if briefErr != nil {
		warnings = append(warnings, "brief write failed: "+briefErr.Error())
	}
	if created && strings.TrimSpace(projCfg.SetupCmd) != "" {
		if setupErr := deps.Workspace.RunSetupCmd(ctx, wt.Path, projCfg.SetupCmd); setupErr != nil {
			warnings = append(warnings, "setup_cmd failed: "+setupErr.Error())
		}
	}
	if fullIssue.StatusCategory == tracker.StatusTodo {
		if toName, trErr := deps.Tracker.TransitionToCategory(ctx, fullIssue.Key, tracker.StatusInProgress, deps.Config.StatusNamesFor("in_progress")); trErr != nil {
			warnings = append(warnings, "status not moved: "+trErr.Error())
		} else {
			fullIssue.Status = toName
			fullIssue.StatusCategory = tracker.StatusInProgress
		}
	}

	sessionLabel := strings.TrimSpace(projCfg.RexSession)
	if sessionLabel == "" {
		sessionLabel = filepath.Base(config.ExpandPath(projCfg.Repo))
	}
	agentCmd := workspace.BuildAgentCommand(deps.Config.Agent, fullIssue, briefPath)

	rexRes, err := deps.Rex.Launch(ctx, rex.LaunchOptions{
		SessionLabel: sessionLabel,
		WindowLabel:  fullIssue.Key,
		BlockLabel:   fullIssue.Key,
		CWD:          wt.Path,
		Command:      agentCmd,
		Mode:         mode,
	})
	if err != nil {
		return LaunchResult{Worktree: wt, WorktreeCreated: created, BriefPath: briefPath}, fmt.Errorf("rex launch failed: %w", err)
	}

	_ = deps.Activity.Append(activity.Event{
		Action:  activity.ActionLaunched,
		Key:     fullIssue.Key,
		Project: fullIssue.ProjectKey,
		Title:   fullIssue.Title,
		Detail:  fmt.Sprintf("%s (%s)", sessionLabel, wt.Branch),
	})

	return LaunchResult{
		Issue:           fullIssue,
		Worktree:        wt,
		WorktreeCreated: created,
		BriefPath:       briefPath,
		SessionLabel:    sessionLabel,
		Rex:             rexRes,
		Warnings:        warnings,
	}, nil
}

type CleanupResult struct {
	Key    string   `json:"key"`
	Done   []string `json:"done,omitempty"`
	Errors []string `json:"errors,omitempty"`
}

func Cleanup(ctx context.Context, deps Deps, iss tracker.Issue, panes []rex.Pane, wt workspace.Worktree, hasWT bool) CleanupResult {
	res := CleanupResult{Key: iss.Key}

	for _, p := range panes {
		if p.IsSelf || !strings.EqualFold(p.IssueKey, iss.Key) {
			continue
		}
		if err := deps.Rex.Close(ctx, p.SessionID, p.BlockID); err != nil {
			res.Errors = append(res.Errors, "close pane: "+err.Error())
		} else {
			res.Done = append(res.Done, "pane closed")
		}
	}

	if hasWT {
		if err := deps.Workspace.RemoveWorktree(ctx, wt.RepoRoot, wt.Path, wt.Branch); err != nil {
			res.Errors = append(res.Errors, "remove worktree: "+err.Error())
		} else {
			res.Done = append(res.Done, "worktree removed")
		}
	}

	if iss.StatusCategory != tracker.StatusDone {
		if toName, err := deps.Tracker.TransitionToCategory(ctx, iss.Key, tracker.StatusDone, deps.Config.StatusNamesFor("done")); err != nil {
			res.Errors = append(res.Errors, "transition: "+err.Error())
		} else {
			res.Done = append(res.Done, "marked "+toName)
		}
	}

	_ = deps.Activity.Append(activity.Event{
		Action:  activity.ActionCleanedUp,
		Key:     iss.Key,
		Project: iss.ProjectKey,
		Title:   iss.Title,
		Detail:  strings.Join(res.Done, ", "),
	})
	return res
}
