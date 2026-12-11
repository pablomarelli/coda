package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/pablomarelli/coda/internal/activity"
	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/rex"
	"github.com/pablomarelli/coda/internal/tracker"
	"github.com/pablomarelli/coda/internal/workspace"
)

type stubTracker struct{}

func (stubTracker) Name() string { return "jira" }
func (stubTracker) ListIssues(context.Context, tracker.ListFilter) ([]tracker.Issue, error) {
	return nil, nil
}
func (stubTracker) GetIssue(context.Context, string) (tracker.Issue, error) {
	return tracker.Issue{}, nil
}
func (stubTracker) ListTransitions(context.Context, string) ([]tracker.Transition, error) {
	return nil, nil
}
func (stubTracker) TransitionIssue(context.Context, string, string) error { return nil }
func (stubTracker) TransitionToCategory(context.Context, string, tracker.StatusCategory, []string) (string, error) {
	return "", nil
}

func newTestModel() Model {
	m := NewModel(Options{
		Config:    config.Default(),
		Tracker:   stubTracker{},
		Rex:       rex.NewClient(),
		Workspace: workspace.NewManager(),
	})
	m.loadingIssues = false
	m.loadingPanes = false
	m.width = 120
	m.height = 30
	m.issues = []tracker.Issue{
		{Key: "ENG-155", Title: "Spike caching", Status: "In Progress", StatusCategory: tracker.StatusInProgress, ProjectKey: "ENG", UpdatedAt: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)},
		{Key: "APP-1819", Title: "New dashboard", Status: "To Do", StatusCategory: tracker.StatusTodo, ProjectKey: "APP"},
		{Key: "ENG-99", Title: "Old done ticket", Status: "Done", StatusCategory: tracker.StatusDone, ProjectKey: "ENG"},
	}
	m.panes = []rex.Pane{
		{SessionID: "s1", SessionLabel: "platform", WindowID: "w1", BlockID: "b1", Title: "OC | Spike ENG-155", App: "opencode", State: rex.StateWorking, IssueKey: "ENG-155"},
		{SessionID: "s2", SessionLabel: "dotfiles", WindowID: "w2", BlockID: "b2", WindowLabel: "zsh", ProcessName: "zsh", State: rex.StateOpen},
	}
	m.prs = map[string]workspace.PR{
		"ENG-155": {Number: 61, State: "OPEN", ReviewDecision: "APPROVED", URL: "https://github.com/org/repo/pull/61"},
	}
	return m
}

func TestIssuesFilterAndRender(t *testing.T) {
	m := newTestModel()

	// Default hides Done issues -> 2 visible issues.
	_, count := m.buildIssueRows()
	if count != 2 {
		t.Fatalf("expected 2 non-done issues, got %d", count)
	}

	// Filter to APP via right arrow (All -> APP -> ENG).
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = next.(Model)
	if m.activeProjectFilter() != "APP" {
		t.Fatalf("expected APP filter, got %s", m.activeProjectFilter())
	}
	if iss, ok := m.selectedIssue(); !ok || iss.Key != "APP-1819" {
		t.Fatalf("expected APP-1819 selected, got %+v", iss)
	}

	// Render sanity check at wide and narrow widths.
	view := m.View()
	if !strings.Contains(view, "1 Issues") || !strings.Contains(view, "APP-1819") || !strings.Contains(view, "1 working") {
		t.Fatalf("unexpected rendered view:\n%s", view)
	}
	m.width = 64
	m.height = 18
	if narrow := m.View(); !strings.Contains(narrow, "APP-1819") {
		t.Fatalf("narrow view missing selected issue:\n%s", narrow)
	}
}

func TestSessionsTabAndGrouping(t *testing.T) {
	m := newTestModel()
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	m = next.(Model)
	if m.activeTab != tabSessions {
		t.Fatalf("expected Sessions tab")
	}

	_, count := m.buildSessionRows()
	if count != 2 {
		t.Fatalf("expected 2 panes, got %d", count)
	}

	// Toggle agents only -> hides plain zsh pane.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = next.(Model)
	_, count = m.buildSessionRows()
	if count != 1 {
		t.Fatalf("expected 1 agent pane, got %d", count)
	}

	// Cycle grouping to by tracker.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m = next.(Model)
	view := m.View()
	if !strings.Contains(view, "by tracker") || !strings.Contains(view, "In Progress") {
		t.Fatalf("expected tracker grouping in sessions view:\n%s", view)
	}
}

func TestCreateLocalIssueInline(t *testing.T) {
	store := tracker.NewLocalStore(t.TempDir() + "/local-issues.json")
	m := newTestModel()
	m.local = store
	m.tracker = tracker.NewMultiTracker(stubTracker{}, store)

	// Press 'n' -> enter new issue mode.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = next.(Model)
	if m.mode != modeNewIssue {
		t.Fatalf("expected modeNewIssue, got %v", m.mode)
	}

	m.newIssueInput.SetValue("ENG: Clean up stale worktrees")
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeNormal {
		t.Fatalf("expected modeNormal after enter, got %v", m.mode)
	}
	if !strings.Contains(m.View(), "LOCAL-1") {
		t.Fatalf("expected LOCAL-1 in view:\n%s", m.View())
	}
	if sel, ok := m.selectedIssue(); !ok || sel.Key != "LOCAL-1" {
		t.Fatalf("expected newly created LOCAL-1 to be selected, got %+v", sel)
	}

	got, err := store.GetIssue(context.Background(), "LOCAL-1")
	if err != nil || got.ProjectKey != "ENG" || got.Title != "Clean up stale worktrees" {
		t.Fatalf("unexpected persisted local issue: (%+v, %v)", got, err)
	}

	title, desc := parseEditedIssue("# New title\n\nLine 1\nLine 2\n")
	if title != "New title" || desc != "Line 1\nLine 2" {
		t.Fatalf("parseEditedIssue got (%q, %q)", title, desc)
	}
}

func TestDetailViewRetagDeleteAndActivityTab(t *testing.T) {
	dir := t.TempDir()
	store := tracker.NewLocalStore(dir + "/local-issues.json")
	act := activity.NewLog(dir + "/activity.jsonl")
	iss, err := store.CreateIssue("Ship detail view", "Full description body here", "LOCAL")
	if err != nil {
		t.Fatal(err)
	}

	m := newTestModel()
	m.local = store
	m.activity = act
	m.tracker = tracker.NewMultiTracker(stubTracker{}, store)
	m.issues = append([]tracker.Issue{iss}, m.issues...)
	m.selectIssueByKey(iss.Key)

	// Open detail view with 'v'.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}})
	m = next.(Model)
	if m.mode != modeIssueDetail {
		t.Fatalf("expected modeIssueDetail, got %v", m.mode)
	}
	view := m.View()
	if !strings.Contains(view, "Full description body here") || !strings.Contains(view, "esc back") {
		t.Fatalf("detail view missing expected content:\n%s", view)
	}

	// Retag project from detail view with 'p'.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = next.(Model)
	if m.mode != modeSetProject {
		t.Fatalf("expected modeSetProject, got %v", m.mode)
	}
	m.projectInput.SetValue("ENG")
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeIssueDetail || m.detailIssue.ProjectKey != "ENG" {
		t.Fatalf("expected return to detail with project ENG, got mode=%v proj=%q", m.mode, m.detailIssue.ProjectKey)
	}

	// Delete local ticket from detail view with 'd' then 'y'.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	m = next.(Model)
	if m.mode != modeConfirmDeleteLocal {
		t.Fatalf("expected modeConfirmDeleteLocal, got %v", m.mode)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	m = next.(Model)
	if m.mode != modeNormal {
		t.Fatalf("expected modeNormal after delete, got %v", m.mode)
	}
	if _, err := store.GetIssue(context.Background(), iss.Key); err == nil {
		t.Fatalf("expected %s deleted from store", iss.Key)
	}

	// Switch to Activity tab with '3' and render logged events.
	events, _ := act.ReadRecent(10)
	m.events = events
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	m = next.(Model)
	if m.activeTab != tabActivity {
		t.Fatalf("expected tabActivity, got %v", m.activeTab)
	}
	actView := m.View()
	if !strings.Contains(actView, "3 Activity") || !strings.Contains(actView, "LOCAL-1") || !strings.Contains(actView, "Today") {
		t.Fatalf("unexpected activity view:\n%s", actView)
	}
}

func TestIssuesAutoRefreshPreservesSelectionAndRecovers(t *testing.T) {
	m := newTestModel()
	// Select APP-1819 (second visible issue) and simulate a prior refresh error.
	m.selectIssueByKey("APP-1819")
	m.setStatus("err", "Refresh failed: timeout")

	// Tick while idle starts refresh and marks loadingIssues=true.
	next, cmd := m.Update(issuesTickMsg{})
	m = next.(Model)
	if !m.loadingIssues || cmd == nil {
		t.Fatalf("expected issuesTickMsg to start background refresh, loading=%v cmd=%v", m.loadingIssues, cmd != nil)
	}

	// Second tick while already loading still reschedules without clearing loadingIssues.
	next, cmd = m.Update(issuesTickMsg{})
	m = next.(Model)
	if !m.loadingIssues || cmd == nil {
		t.Fatalf("expected overlapping issuesTickMsg to stay loading and reschedule")
	}

	// Filter to ENG before new project CODA appears, and check filter + status update.
	m.projectIdx = 2 // "ENG" in ["All", "APP", "ENG"]
	if m.activeProjectFilter() != "ENG" {
		t.Fatalf("setup expected ENG filter, got %s", m.activeProjectFilter())
	}
	updated := []tracker.Issue{
		{Key: "CODA-1", Title: "Brand new project", Status: "In Progress", StatusCategory: tracker.StatusInProgress, ProjectKey: "CODA"},
		{Key: "ENG-200", Title: "New top ENG issue", Status: "In Progress", StatusCategory: tracker.StatusInProgress, ProjectKey: "ENG"},
		{Key: "ENG-155", Title: "Spike caching", Status: "In Review", StatusCategory: tracker.StatusInReview, ProjectKey: "ENG"},
	}
	next, _ = m.Update(issuesLoadedMsg{issues: updated})
	m = next.(Model)
	if m.loadingIssues {
		t.Fatalf("expected loadingIssues=false after issuesLoadedMsg")
	}
	if m.activeProjectFilter() != "ENG" {
		t.Fatalf("expected ENG filter preserved after new project added, got %s", m.activeProjectFilter())
	}
	if sel, ok := m.selectedIssue(); !ok || sel.Key != "ENG-155" || sel.Status != "In Review" {
		t.Fatalf("expected selection pinned to ENG-155 (In Review), got %+v", sel)
	}
	if m.statusText != "" {
		t.Fatalf("expected stale refresh error cleared on recovery, got %q", m.statusText)
	}
}

func TestFuzzyRepoPickerUnderReposDir(t *testing.T) {
	root := t.TempDir()
	limiterRepo := filepath.Join(root, "backend", "rate-limiter")
	apiRepo := filepath.Join(root, "platform", "api-server")
	subDir := filepath.Join(limiterRepo, "internal", "subpkg")
	for _, d := range []string{limiterRepo, apiRepo, subDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []string{limiterRepo, apiRepo} {
		cmd := exec.Command("git", "init", "-b", "main")
		cmd.Dir = r
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init %s: %v\n%s", r, err, out)
		}
	}

	dir := t.TempDir()
	store := tracker.NewLocalStore(filepath.Join(dir, "local-issues.json"))
	localIss, err := store.CreateIssue("Limit connection pools", "", "LOCAL")
	if err != nil {
		t.Fatal(err)
	}

	m := newTestModel()
	m.cfg.ReposDir = root
	m.cfg.Projects["ENG"] = config.ProjectConfig{Repo: apiRepo, RexSession: "platform"}
	m.local = store
	m.tracker = tracker.NewMultiTracker(stubTracker{}, store)
	m.issues = append([]tracker.Issue{localIss}, m.issues...)
	m.selectIssueByKey(localIss.Key)

	// Launching unmapped LOCAL ticket opens fuzzy repo picker over ReposDir.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeMapRepo {
		t.Fatalf("expected modeMapRepo, got %v", m.mode)
	}
	view := m.View()
	if !strings.Contains(view, "backend/rate-limiter") || !strings.Contains(view, "platform/api-server") {
		t.Fatalf("picker missing discovered repos:\n%s", view)
	}
	if strings.Contains(view, "subpkg") {
		t.Fatalf("picker must stop at git repo root and not list subfolders:\n%s", view)
	}

	// Fuzzy query "limit" narrows to backend/rate-limiter at index 0.
	for _, r := range "limit" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(Model)
	}
	matches := m.repoCandidates()
	if len(matches) != 1 || matches[0].absPath != limiterRepo {
		t.Fatalf("expected fuzzy match [backend/rate-limiter], got %+v", matches)
	}

	// Pressing enter saves per-ticket repo on LOCAL-1 and starts launch.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeNormal || cmd == nil {
		t.Fatalf("expected picker to close and return launch cmd, mode=%v cmd=%v", m.mode, cmd != nil)
	}
	if gotRepo := store.RepoFor(localIss.Key); gotRepo != limiterRepo {
		t.Fatalf("expected saved per-ticket repo %q, got %q", limiterRepo, gotRepo)
	}

	// Pressing 'R' on already-mapped ENG-155 opens picker without overwriting ENG's config mapping.
	m.selectIssueByKey("ENG-155")
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	m = next.(Model)
	if m.mode != modeMapRepo || m.repoSaveMapping {
		t.Fatalf("expected R to open non-saving picker, mode=%v save=%v", m.mode, m.repoSaveMapping)
	}
	m.repoInput.SetValue("limit")
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.cfg.Projects["ENG"].Repo != apiRepo {
		t.Fatalf("expected ENG project mapping preserved, got %q", m.cfg.Projects["ENG"].Repo)
	}
}
