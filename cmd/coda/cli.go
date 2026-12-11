package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pablomarelli/coda/internal/activity"
	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/rex"
	"github.com/pablomarelli/coda/internal/tracker"
	"github.com/pablomarelli/coda/internal/workflow"
	"github.com/pablomarelli/coda/internal/workspace"
)

func runCLI(cfgPath, cmd string, args []string, stdout, stderr io.Writer, stdin io.Reader) error {
	switch cmd {
	case "ls", "list":
		return cmdList(cfgPath, args, stdout, stderr)
	case "show", "view":
		return cmdShow(cfgPath, args, stdout, stderr)
	case "add", "new":
		return cmdAdd(cfgPath, args, stdout, stderr, stdin)
	case "edit":
		return cmdEdit(cfgPath, args, stdout, stderr, stdin)
	case "status", "move":
		return cmdStatus(cfgPath, args, stdout, stderr)
	case "rm", "delete":
		return cmdRemove(cfgPath, args, stdout, stderr)
	case "launch", "start":
		return cmdLaunch(cfgPath, args, stdout, stderr)
	case "cleanup", "clean":
		return cmdCleanup(cfgPath, args, stdout, stderr)
	case "sessions", "panes":
		return cmdSessions(args, stdout, stderr)
	case "log", "activity":
		return cmdLog(cfgPath, args, stdout, stderr)
	case "config":
		return cmdConfig(cfgPath, args, stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q (run 'coda help')", cmd)
	}
}

func newSubFlags(name, defaultCfg string, stderr io.Writer) (*flag.FlagSet, *string, *bool) {
	fs := flag.NewFlagSet("coda "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgFlag := fs.String("config", defaultCfg, "path to coda config JSON")
	jsonOut := fs.Bool("json", false, "output JSON")
	return fs, cfgFlag, jsonOut
}

// parseInterspersed lets flags appear before or after positional args
// (e.g. "coda show LOCAL-1 --json" and "coda show --json LOCAL-1").
func parseInterspersed(fs *flag.FlagSet, args []string) error {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if strings.Contains(name, "=") {
				continue
			}
			f := fs.Lookup(name)
			if f != nil {
				if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
					continue
				}
				if i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	return fs.Parse(append(flags, pos...))
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func readDescFlag(desc, descFile string, stdin io.Reader) (string, bool, error) {
	if descFile != "" {
		var raw []byte
		var err error
		if descFile == "-" {
			raw, err = io.ReadAll(stdin)
		} else {
			raw, err = os.ReadFile(config.ExpandPath(descFile))
		}
		if err != nil {
			return "", false, err
		}
		return strings.TrimSpace(string(raw)), true, nil
	}
	return desc, false, nil
}

func cmdList(cfgPath string, args []string, stdout, stderr io.Writer) error {
	fs, cfgFlag, jsonOut := newSubFlags("ls", cfgPath, stderr)
	project := fs.String("project", "", "filter by project key")
	fs.StringVar(project, "p", "", "filter by project key")
	localOnly := fs.Bool("local", false, "only list local tickets")
	includeDone := fs.Bool("done", false, "include Done tickets")
	query := fs.String("q", "", "substring search across key/title/project/status")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	tr, localStore, _, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	filter := tracker.ListFilter{
		Query:       cfg.Jira.JQL,
		DoneQuery:   cfg.Jira.DoneJQL,
		IncludeDone: *includeDone,
		Limit:       cfg.Jira.Limit,
	}
	var issues []tracker.Issue
	var listErr error
	if *localOnly {
		issues, listErr = localStore.ListIssues(ctx, filter)
	} else {
		issues, listErr = tr.ListIssues(ctx, filter)
	}
	if listErr != nil && len(issues) == 0 {
		return listErr
	}
	if listErr != nil {
		fmt.Fprintf(stderr, "coda: warning: remote tracker failed (%v), showing local tickets\n", listErr)
	}

	projFilter := strings.ToUpper(strings.TrimSpace(*project))
	q := strings.ToLower(strings.TrimSpace(*query))
	var out []tracker.Issue
	for _, iss := range issues {
		if !*includeDone && iss.StatusCategory == tracker.StatusDone {
			continue
		}
		if projFilter != "" && !strings.EqualFold(iss.ProjectKey, projFilter) {
			continue
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(iss.Key), q) &&
			!strings.Contains(strings.ToLower(iss.Title), q) &&
			!strings.Contains(strings.ToLower(iss.ProjectKey), q) &&
			!strings.Contains(strings.ToLower(iss.Status), q) {
			continue
		}
		out = append(out, iss)
	}

	if *jsonOut {
		if out == nil {
			out = []tracker.Issue{}
		}
		return writeJSON(stdout, out)
	}
	if len(out) == 0 {
		fmt.Fprintln(stdout, "No matching issues.")
		return nil
	}
	for _, iss := range out {
		fmt.Fprintf(stdout, "%-10s %-14s %-8s %s\n", iss.Key, iss.Status, iss.ProjectKey, iss.Title)
	}
	return nil
}

func cmdShow(cfgPath string, args []string, stdout, stderr io.Writer) error {
	fs, cfgFlag, jsonOut := newSubFlags("show", cfgPath, stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: coda show <KEY>")
	}
	key := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	tr, localStore, _, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	iss, err := tr.GetIssue(ctx, key)
	if err != nil {
		return err
	}

	ws := workspace.NewManager()
	repos := workflow.CollectRepos(cfg, localStore)
	wts, prs := workflow.ScanWorkspace(ctx, ws, repos)
	panes, _ := rex.NewClient().ListPanes(ctx)
	workflow.EnrichPanesFromWorkspace(panes, wts, prs)

	var matchedPane *rex.Pane
	for i := range panes {
		if !panes[i].IsSelf && strings.EqualFold(panes[i].IssueKey, iss.Key) {
			matchedPane = &panes[i]
			break
		}
	}
	var wtPtr *workspace.Worktree
	if wt, ok := wts[iss.Key]; ok {
		wtPtr = &wt
	}
	var prPtr *workspace.PR
	if pr, ok := prs[iss.Key]; ok {
		prPtr = &pr
	}
	repoCfg, _ := workflow.ResolveProject(cfg, localStore, iss)

	if *jsonOut {
		return writeJSON(stdout, map[string]any{
			"issue":    iss,
			"repo":     repoCfg.Repo,
			"worktree": wtPtr,
			"pr":       prPtr,
			"pane":     matchedPane,
		})
	}

	fmt.Fprintf(stdout, "%s  %s\n", iss.Key, iss.Title)
	fmt.Fprintf(stdout, "Status:  %s (%s)\n", iss.Status, iss.StatusCategory)
	fmt.Fprintf(stdout, "Project: %s\n", iss.ProjectKey)
	if iss.URL != "" {
		fmt.Fprintf(stdout, "URL:     %s\n", iss.URL)
	}
	if repoCfg.Repo != "" {
		fmt.Fprintf(stdout, "Repo:    %s\n", repoCfg.Repo)
	}
	if wtPtr != nil {
		fmt.Fprintf(stdout, "Worktree: %s (%s)\n", wtPtr.Path, wtPtr.Branch)
	}
	if prPtr != nil {
		fmt.Fprintf(stdout, "PR:      #%d %s %s\n", prPtr.Number, prPtr.State, prPtr.URL)
	}
	if matchedPane != nil {
		fmt.Fprintf(stdout, "Pane:    %s [%s] (%s)\n", matchedPane.DisplayName(), matchedPane.State, matchedPane.SessionLabel)
	}
	if strings.TrimSpace(iss.Description) != "" {
		fmt.Fprintf(stdout, "\n%s\n", iss.Description)
	}
	if len(iss.Subtasks) > 0 {
		fmt.Fprintln(stdout, "\nSubtasks:")
		for _, st := range iss.Subtasks {
			fmt.Fprintf(stdout, "  %-10s %-14s %s\n", st.Key, st.Status, st.Title)
		}
	}
	return nil
}

func cmdAdd(cfgPath string, args []string, stdout, stderr io.Writer, stdin io.Reader) error {
	fs, cfgFlag, jsonOut := newSubFlags("add", cfgPath, stderr)
	project := fs.String("project", "", "project key tag (e.g. ENG)")
	fs.StringVar(project, "p", "", "project key tag")
	desc := fs.String("desc", "", "description text")
	fs.StringVar(desc, "d", "", "description text")
	descFile := fs.String("desc-file", "", "read description from file (or - for stdin)")
	repo := fs.String("repo", "", "per-ticket git repository path")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	rawTitle := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if rawTitle == "" {
		return errors.New("usage: coda add [-p PROJECT] [-d DESC] <TITLE>")
	}

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	_, localStore, actLog, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}

	proj, title := tracker.ParseNewIssueInput(rawTitle, *project)
	descText, _, err := readDescFlag(*desc, *descFile, stdin)
	if err != nil {
		return fmt.Errorf("read description: %w", err)
	}
	iss, err := localStore.CreateIssue(title, descText, proj)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*repo) != "" {
		ws := workspace.NewManager()
		gitRoot := ws.DetectGitRoot(context.Background(), config.ExpandPath(*repo))
		if gitRoot == "" {
			gitRoot = config.ExpandPath(*repo)
		}
		if err := localStore.SetRepo(iss.Key, gitRoot); err != nil {
			return err
		}
	}

	_ = actLog.Append(activity.Event{
		Action:  activity.ActionCreated,
		Key:     iss.Key,
		Project: iss.ProjectKey,
		Title:   iss.Title,
	})

	if *jsonOut {
		return writeJSON(stdout, iss)
	}
	fmt.Fprintf(stdout, "%s (%s) %s\n", iss.Key, iss.ProjectKey, iss.Title)
	return nil
}

func cmdEdit(cfgPath string, args []string, stdout, stderr io.Writer, stdin io.Reader) error {
	fs, cfgFlag, jsonOut := newSubFlags("edit", cfgPath, stderr)
	titleFlag := fs.String("title", "", "new title")
	descFlag := fs.String("desc", "", "new description")
	fs.StringVar(descFlag, "d", "", "new description")
	descFile := fs.String("desc-file", "", "read description from file (or - for stdin)")
	projectFlag := fs.String("project", "", "new project key tag")
	fs.StringVar(projectFlag, "p", "", "new project key tag")
	repoFlag := fs.String("repo", "", "per-ticket git repository path")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: coda edit <KEY> [--title ...] [--desc ...] [-p PROJECT] [--repo PATH]")
	}
	key := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))

	// Track which flags were explicitly set so --desc "" can clear a description.
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	_, localStore, actLog, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}
	if !localStore.Owns(key) {
		return fmt.Errorf("%s is not a local ticket", key)
	}

	cur, err := localStore.GetIssue(context.Background(), key)
	if err != nil {
		return err
	}

	newTitle := cur.Title
	if setFlags["title"] {
		newTitle = *titleFlag
	}
	newDesc := cur.Description
	if setFlags["desc"] || setFlags["d"] || setFlags["desc-file"] {
		d, _, err := readDescFlag(*descFlag, *descFile, stdin)
		if err != nil {
			return fmt.Errorf("read description: %w", err)
		}
		newDesc = d
	}

	updated := cur
	if setFlags["title"] || setFlags["desc"] || setFlags["d"] || setFlags["desc-file"] {
		updated, err = localStore.UpdateIssue(key, newTitle, newDesc)
		if err != nil {
			return err
		}
	}
	if setFlags["project"] || setFlags["p"] {
		updated, err = localStore.SetProject(key, *projectFlag)
		if err != nil {
			return err
		}
	}
	if setFlags["repo"] {
		r := strings.TrimSpace(*repoFlag)
		if r != "" {
			if root := workspace.NewManager().DetectGitRoot(context.Background(), config.ExpandPath(r)); root != "" {
				r = root
			} else {
				r = config.ExpandPath(r)
			}
		}
		if err := localStore.SetRepo(key, r); err != nil {
			return err
		}
	}

	_ = actLog.Append(activity.Event{
		Action:  activity.ActionEdited,
		Key:     updated.Key,
		Project: updated.ProjectKey,
		Title:   updated.Title,
	})

	if *jsonOut {
		return writeJSON(stdout, updated)
	}
	fmt.Fprintf(stdout, "Updated %s (%s) %s\n", updated.Key, updated.ProjectKey, updated.Title)
	return nil
}

func cmdStatus(cfgPath string, args []string, stdout, stderr io.Writer) error {
	fs, cfgFlag, jsonOut := newSubFlags("status", cfgPath, stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: coda status <KEY> [STATUS|todo|in_progress|in_review|done]")
	}
	key := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	tr, _, actLog, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	transitions, err := tr.ListTransitions(ctx, key)
	if err != nil {
		return err
	}
	if fs.NArg() == 1 {
		if *jsonOut {
			return writeJSON(stdout, transitions)
		}
		for _, t := range transitions {
			fmt.Fprintf(stdout, "%-16s (%s) [id=%s]\n", t.ToName, t.Category, t.ID)
		}
		return nil
	}

	target := strings.TrimSpace(strings.Join(fs.Args()[1:], " "))
	chosen, ok := matchTransition(transitions, target, cfg)
	if !ok {
		var avail []string
		for _, t := range transitions {
			avail = append(avail, t.ToName)
		}
		return fmt.Errorf("no transition matching %q for %s (available: %s)", target, key, strings.Join(avail, ", "))
	}

	if err := tr.TransitionIssue(ctx, key, chosen.ID); err != nil {
		return err
	}

	iss, _ := tr.GetIssue(ctx, key)
	_ = actLog.Append(activity.Event{
		Action:  activity.ActionTransitioned,
		Key:     key,
		Project: iss.ProjectKey,
		Title:   iss.Title,
		Detail:  chosen.ToName,
	})

	if *jsonOut {
		return writeJSON(stdout, map[string]any{
			"key":      key,
			"status":   chosen.ToName,
			"category": chosen.Category,
		})
	}
	fmt.Fprintf(stdout, "%s -> %s\n", key, chosen.ToName)
	return nil
}

func matchTransition(transitions []tracker.Transition, target string, cfg config.Config) (tracker.Transition, bool) {
	norm := strings.ToLower(strings.TrimSpace(target))
	for _, t := range transitions {
		if strings.EqualFold(t.ToName, target) || strings.EqualFold(t.Name, target) || t.ID == target {
			return t, true
		}
	}
	var cat tracker.StatusCategory
	switch strings.ReplaceAll(norm, "-", "_") {
	case "todo", "to_do", "backlog":
		cat = tracker.StatusTodo
	case "in_progress", "in progress", "progress", "doing":
		cat = tracker.StatusInProgress
	case "in_review", "in review", "review":
		cat = tracker.StatusInReview
	case "done", "closed", "resolved":
		cat = tracker.StatusDone
	}
	if cat != "" {
		return tracker.PickTransition(transitions, cat, cfg.StatusNamesFor(string(cat)))
	}
	// Substring fallback (e.g. "progress" -> "In Progress").
	for _, t := range transitions {
		if strings.Contains(strings.ToLower(t.ToName), norm) {
			return t, true
		}
	}
	return tracker.Transition{}, false
}

func cmdRemove(cfgPath string, args []string, stdout, stderr io.Writer) error {
	fs, cfgFlag, jsonOut := newSubFlags("rm", cfgPath, stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: coda rm <LOCAL-KEY>")
	}
	key := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	_, localStore, actLog, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}
	if !localStore.Owns(key) {
		return fmt.Errorf("cannot delete remote issue %s (only LOCAL-* tickets can be deleted)", key)
	}
	cur, _ := localStore.GetIssue(context.Background(), key)
	if err := localStore.DeleteIssue(key); err != nil {
		return err
	}
	_ = actLog.Append(activity.Event{
		Action:  activity.ActionDeleted,
		Key:     key,
		Project: cur.ProjectKey,
		Title:   cur.Title,
	})
	if *jsonOut {
		return writeJSON(stdout, map[string]any{"deleted": key})
	}
	fmt.Fprintf(stdout, "Deleted %s\n", key)
	return nil
}

func cmdLaunch(cfgPath string, args []string, stdout, stderr io.Writer) error {
	fs, cfgFlag, jsonOut := newSubFlags("launch", cfgPath, stderr)
	modeFlag := fs.String("mode", "tab", "launch mode: tab, split, bg")
	repoFlag := fs.String("repo", "", "override git repo path")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: coda launch <KEY> [--mode tab|split|bg] [--repo PATH]")
	}
	key := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))

	var mode rex.LaunchMode
	switch strings.ToLower(*modeFlag) {
	case "tab", "":
		mode = rex.ModeTab
	case "split":
		mode = rex.ModeSplit
	case "bg", "background":
		mode = rex.ModeBackground
	default:
		return fmt.Errorf("invalid --mode %q (use tab, split, or bg)", *modeFlag)
	}

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	tr, localStore, actLog, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}
	ws := workspace.NewManager()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	iss, err := tr.GetIssue(ctx, key)
	if err != nil {
		return err
	}

	var projCfg config.ProjectConfig
	if strings.TrimSpace(*repoFlag) != "" {
		gitRoot := ws.DetectGitRoot(ctx, config.ExpandPath(*repoFlag))
		if gitRoot == "" {
			return fmt.Errorf("%s is not a git repository", *repoFlag)
		}
		if localStore.Owns(iss.Key) && iss.ProjectKey == "LOCAL" {
			_ = localStore.SetRepo(iss.Key, gitRoot)
		}
		if pk, ok := cfg.ProjectKeyForRepo(gitRoot); ok {
			projCfg, _ = cfg.ProjectFor(pk)
		} else {
			projCfg = config.ProjectConfig{Repo: gitRoot, RexSession: filepath.Base(gitRoot)}
		}
	} else {
		var ok bool
		projCfg, ok = workflow.ResolveProject(cfg, localStore, iss)
		if !ok {
			return fmt.Errorf("no repo configured for project %s (pass --repo or run 'coda config set-project %s --repo <path>')", iss.ProjectKey, iss.ProjectKey)
		}
	}

	res, err := workflow.Launch(ctx, workflow.Deps{
		Config:    cfg,
		Tracker:   tr,
		Local:     localStore,
		Rex:       rex.NewClient(),
		Workspace: ws,
		Activity:  actLog,
	}, iss, projCfg, mode)
	if err != nil {
		return err
	}

	if *jsonOut {
		return writeJSON(stdout, res)
	}
	fmt.Fprintf(stdout, "Launched %s in %s (%s)\nWorktree: %s\nBrief:    %s\n",
		res.Issue.Key, res.SessionLabel, res.Worktree.Branch, res.Worktree.Path, res.BriefPath)
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "coda: warning: %s\n", w)
	}
	return nil
}

func cmdCleanup(cfgPath string, args []string, stdout, stderr io.Writer) error {
	fs, cfgFlag, jsonOut := newSubFlags("cleanup", cfgPath, stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: coda cleanup <KEY>")
	}
	key := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	tr, localStore, actLog, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	iss, err := tr.GetIssue(ctx, key)
	if err != nil {
		return err
	}

	ws := workspace.NewManager()
	rc := rex.NewClient()
	repos := workflow.CollectRepos(cfg, localStore)
	wts, prs := workflow.ScanWorkspace(ctx, ws, repos)
	panes, _ := rc.ListPanes(ctx)
	workflow.EnrichPanesFromWorkspace(panes, wts, prs)
	wt, hasWT := wts[iss.Key]

	res := workflow.Cleanup(ctx, workflow.Deps{
		Config:    cfg,
		Tracker:   tr,
		Local:     localStore,
		Rex:       rc,
		Workspace: ws,
		Activity:  actLog,
	}, iss, panes, wt, hasWT)

	if *jsonOut {
		return writeJSON(stdout, res)
	}
	fmt.Fprintf(stdout, "Cleaned up %s: %s\n", res.Key, strings.Join(res.Done, ", "))
	for _, e := range res.Errors {
		fmt.Fprintf(stderr, "coda: error: %s\n", e)
	}
	return nil
}

func cmdSessions(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("coda sessions", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agentsOnly := fs.Bool("agents", false, "only show panes running coding agents")
	session := fs.String("session", "", "filter by Rex session label")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	panes, err := rex.NewClient().ListPanes(ctx)
	if err != nil {
		return err
	}
	var out []rex.Pane
	for _, p := range panes {
		if p.IsSelf {
			continue
		}
		if *agentsOnly && !p.IsAgent() {
			continue
		}
		if *session != "" && !strings.EqualFold(p.SessionLabel, *session) {
			continue
		}
		out = append(out, p)
	}
	if *jsonOut {
		if out == nil {
			out = []rex.Pane{}
		}
		return writeJSON(stdout, out)
	}
	for _, p := range out {
		fmt.Fprintf(stdout, "%-14s %-8s %-10s %s\n", p.SessionLabel, p.State, p.IssueKey, p.DisplayName())
	}
	return nil
}

func cmdLog(cfgPath string, args []string, stdout, stderr io.Writer) error {
	fs, cfgFlag, jsonOut := newSubFlags("log", cfgPath, stderr)
	limit := fs.Int("limit", 30, "maximum events to show")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}

	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	_, _, actLog, err := buildRuntime(*cfgFlag, cfg)
	if err != nil {
		return err
	}
	events, err := actLog.ReadRecent(*limit)
	if err != nil {
		return err
	}
	stats := activity.TodayStats(events, time.Now())

	if *jsonOut {
		if events == nil {
			events = []activity.Event{}
		}
		return writeJSON(stdout, map[string]any{
			"today":  stats,
			"events": events,
		})
	}
	fmt.Fprintf(stdout, "Today: %d launched · %d done · %d created\n", stats.Launched, stats.Done, stats.Created)
	for _, ev := range events {
		detail := ""
		if ev.Detail != "" {
			detail = " (" + ev.Detail + ")"
		}
		fmt.Fprintf(stdout, "%s  %-12s %-10s %s%s\n",
			ev.Time.Local().Format("2006-01-02 15:04"), ev.Action, ev.Key, ev.Title, detail)
	}
	return nil
}

func cmdConfig(cfgPath string, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "set-project" {
		fs, cfgFlag, jsonOut := newSubFlags("config set-project", cfgPath, stderr)
		repo := fs.String("repo", "", "git repository path")
		session := fs.String("session", "", "Rex session label")
		base := fs.String("base", "", "base branch (default: origin/HEAD)")
		setup := fs.String("setup", "", "command to run after creating a new worktree")
		if err := parseInterspersed(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 || strings.TrimSpace(*repo) == "" {
			return errors.New("usage: coda config set-project <KEY> --repo <PATH> [--session NAME] [--base BRANCH] [--setup CMD]")
		}
		key := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))
		cfg, err := config.Load(*cfgFlag)
		if err != nil {
			return err
		}
		if cfg.Projects == nil {
			cfg.Projects = map[string]config.ProjectConfig{}
		}
		sess := strings.TrimSpace(*session)
		if sess == "" {
			sess = filepath.Base(config.ExpandPath(*repo))
		}
		cfg.Projects[key] = config.ProjectConfig{
			Repo:       strings.TrimSpace(*repo),
			RexSession: sess,
			BaseBranch: strings.TrimSpace(*base),
			SetupCmd:   strings.TrimSpace(*setup),
		}
		if err := config.Save(*cfgFlag, cfg); err != nil {
			return err
		}
		if *jsonOut {
			return writeJSON(stdout, cfg.Projects[key])
		}
		fmt.Fprintf(stdout, "Mapped %s -> %s (session: %s)\n", key, cfg.Projects[key].Repo, cfg.Projects[key].RexSession)
		return nil
	}

	if len(args) > 0 && args[0] == "rm-project" {
		fs, cfgFlag, jsonOut := newSubFlags("config rm-project", cfgPath, stderr)
		if err := parseInterspersed(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: coda config rm-project <KEY>")
		}
		key := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))
		cfg, err := config.Load(*cfgFlag)
		if err != nil {
			return err
		}
		delete(cfg.Projects, key)
		if err := config.Save(*cfgFlag, cfg); err != nil {
			return err
		}
		if *jsonOut {
			return writeJSON(stdout, map[string]any{"removed": key})
		}
		fmt.Fprintf(stdout, "Removed project %s\n", key)
		return nil
	}

	fs, cfgFlag, _ := newSubFlags("config", cfgPath, stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	cfg, err := config.Load(*cfgFlag)
	if err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{
		"path":   *cfgFlag,
		"config": cfg,
	})
}
