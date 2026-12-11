package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/pablomarelli/coda/internal/activity"
	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/rex"
	"github.com/pablomarelli/coda/internal/tracker"
	"github.com/pablomarelli/coda/internal/workflow"
	"github.com/pablomarelli/coda/internal/workspace"
)

type viewTab int

const (
	tabIssues viewTab = iota
	tabSessions
	tabActivity
)

type inputMode int

const (
	modeNormal inputMode = iota
	modeSearch
	modeNewIssue
	modeSetProject
	modeMapRepo
	modeTransition
	modeConfirmCleanup
	modeConfirmClosePane
	modeConfirmDeleteLocal
	modeIssueDetail
)

type Options struct {
	Config     config.Config
	ConfigPath string
	Tracker    tracker.Tracker
	Local      *tracker.LocalStore
	Rex        *rex.Client
	Workspace  *workspace.Manager
	Activity   *activity.Log
	CWDGitRoot string
}

type Model struct {
	cfg        config.Config
	cfgPath    string
	tracker    tracker.Tracker
	local      *tracker.LocalStore
	rexClient  *rex.Client
	wsMgr      *workspace.Manager
	activity   *activity.Log
	cwdGitRoot string

	width  int
	height int

	activeTab viewTab
	mode      inputMode

	issues        []tracker.Issue
	panes         []rex.Pane
	events        []activity.Event
	worktrees     map[string]workspace.Worktree
	prs           map[string]workspace.PR
	loadingIssues bool
	loadingPanes  bool
	issuesErr     error
	panesErr      error

	projectIdx  int
	issueCursor int
	issueScroll int
	showDone    bool
	expanded    map[string]bool

	sessionFilterIdx int
	sessionCursor    int
	sessionScroll    int
	sessionGroupBy   sessionGroupMode
	agentsOnly       bool

	activityCursor int
	activityScroll int

	detailIssue    tracker.Issue
	detailLoading  bool
	detailScroll   int
	returnToDetail bool

	searchInput textinput.Model
	searchQuery string

	newIssueInput   textinput.Model
	newIssueProj    string
	projectInput    textinput.Model
	projectTarget   tracker.Issue
	pendingSelect   string
	repoInput       textinput.Model
	discoveredRepos []string
	repoCursor      int
	repoSaveMapping bool
	pendingLaunch   tracker.Issue
	pendingMode     rex.LaunchMode
	transitionKey   string
	transitionTitle string
	transitionProj  string
	transitions     []tracker.Transition
	cleanupIssue    tracker.Issue
	deleteIssue     tracker.Issue
	closePaneTarget rex.Pane

	statusText  string
	statusLevel string // "", "ok", "warn", "err"
}

func NewModel(opts Options) Model {
	si := textinput.New()
	si.Placeholder = "filter by key, title, project..."
	si.CharLimit = 120

	ni := textinput.New()
	ni.Placeholder = "Title (or PROJECT: Title)"
	ni.CharLimit = 200

	pi := textinput.New()
	pi.Placeholder = "PROJECT key (e.g. ENG, APP, LOCAL)"
	pi.CharLimit = 24

	ri := textinput.New()
	ri.Placeholder = "fuzzy-find repo (or type path / PROJECT key)"
	ri.CharLimit = 256

	return Model{
		cfg:           opts.Config,
		cfgPath:       opts.ConfigPath,
		tracker:       opts.Tracker,
		local:         opts.Local,
		rexClient:     opts.Rex,
		wsMgr:         opts.Workspace,
		activity:      opts.Activity,
		cwdGitRoot:    opts.CWDGitRoot,
		width:         120,
		height:        36,
		worktrees:     map[string]workspace.Worktree{},
		prs:           map[string]workspace.PR{},
		expanded:      map[string]bool{},
		loadingIssues: true,
		loadingPanes:  true,
		searchInput:   si,
		newIssueInput: ni,
		projectInput:  pi,
		repoInput:     ri,
	}
}

type issuesLoadedMsg struct {
	issues []tracker.Issue
	err    error
}

type panesLoadedMsg struct {
	panes []rex.Pane
	err   error
}

type workspaceLoadedMsg struct {
	worktrees map[string]workspace.Worktree
	prs       map[string]workspace.PR
}

type actionDoneMsg struct {
	text           string
	level          string
	refreshIssues  bool
	refreshPanes   bool
	refreshWorkspc bool
}

type transitionsLoadedMsg struct {
	key         string
	title       string
	project     string
	transitions []tracker.Transition
	err         error
}

type issueDetailLoadedMsg struct {
	issue tracker.Issue
	err   error
}

type activityLoadedMsg struct {
	events []activity.Event
}

type reposLoadedMsg struct {
	repos []string
}

const issuesRefreshInterval = 60 * time.Second

type panesTickMsg struct{}
type issuesTickMsg struct{}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.loadIssuesCmd(),
		m.loadPanesCmd(),
		m.loadWorkspaceCmd(),
		m.loadActivityCmd(),
		m.loadReposCmd(),
		tickPanesCmd(),
		tickIssuesCmd(),
	)
}

func tickPanesCmd() tea.Cmd {
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg {
		return panesTickMsg{}
	})
}

func tickIssuesCmd() tea.Cmd {
	return tea.Tick(issuesRefreshInterval, func(time.Time) tea.Msg {
		return issuesTickMsg{}
	})
}

func (m Model) loadIssuesCmd() tea.Cmd {
	tr := m.tracker
	filter := tracker.ListFilter{
		Query:       m.cfg.Jira.JQL,
		IncludeDone: m.showDone,
		DoneQuery:   m.cfg.Jira.DoneJQL,
		Limit:       m.cfg.Jira.Limit,
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		issues, err := tr.ListIssues(ctx, filter)
		return issuesLoadedMsg{issues: issues, err: err}
	}
}

func (m Model) loadPanesCmd() tea.Cmd {
	rc := m.rexClient
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		panes, err := rc.ListPanes(ctx)
		return panesLoadedMsg{panes: panes, err: err}
	}
}

func (m Model) loadWorkspaceCmd() tea.Cmd {
	ws := m.wsMgr
	repos := workflow.CollectRepos(m.cfg, m.local, m.cwdGitRoot)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		wts, prs := workflow.ScanWorkspace(ctx, ws, repos)
		return workspaceLoadedMsg{worktrees: wts, prs: prs}
	}
}

func (m Model) loadActivityCmd() tea.Cmd {
	log := m.activity
	return func() tea.Msg {
		events, _ := log.ReadRecent(200)
		return activityLoadedMsg{events: events}
	}
}

func (m Model) loadReposCmd() tea.Cmd {
	root := m.cfg.ReposRoot()
	return func() tea.Msg {
		return reposLoadedMsg{repos: workspace.DiscoverRepos(root)}
	}
}

func (m Model) loadIssueDetailCmd(key string) tea.Cmd {
	tr := m.tracker
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		iss, err := tr.GetIssue(ctx, key)
		return issueDetailLoadedMsg{issue: iss, err: err}
	}
}

func (m Model) configuredProjectKeys() []string {
	keys := make([]string, 0, len(m.cfg.Projects))
	for k := range m.cfg.Projects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (m Model) workflowDeps() workflow.Deps {
	return workflow.Deps{
		Config:    m.cfg,
		Tracker:   m.tracker,
		Local:     m.local,
		Rex:       m.rexClient,
		Workspace: m.wsMgr,
		Activity:  m.activity,
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case panesTickMsg:
		return m, tea.Batch(m.loadPanesCmd(), tickPanesCmd())

	case issuesTickMsg:
		if m.loadingIssues {
			return m, tickIssuesCmd()
		}
		m.loadingIssues = true
		return m, tea.Batch(m.loadIssuesCmd(), m.loadWorkspaceCmd(), m.loadActivityCmd(), tickIssuesCmd())

	case issuesLoadedMsg:
		prevProj := m.activeProjectFilter()
		prevKey := ""
		if sel, ok := m.selectedIssue(); ok {
			prevKey = sel.Key
		}
		m.loadingIssues = false
		m.issuesErr = msg.err
		if msg.err == nil || len(msg.issues) > 0 {
			m.issues = msg.issues
		}
		if prevProj != "All" {
			m.projectIdx = 0
			for i, p := range m.projectList() {
				if p == prevProj {
					m.projectIdx = i
					break
				}
			}
		}
		if m.pendingSelect != "" {
			m.selectIssueByKey(m.pendingSelect)
			m.pendingSelect = ""
		} else if prevKey != "" {
			m.selectIssueByKey(prevKey)
		}
		if m.mode == modeIssueDetail {
			for _, iss := range m.issues {
				if strings.EqualFold(iss.Key, m.detailIssue.Key) {
					if iss.Description != "" || m.detailIssue.Description == "" {
						m.detailIssue = iss
					} else {
						m.detailIssue.Title = iss.Title
						m.detailIssue.Status = iss.Status
						m.detailIssue.StatusCategory = iss.StatusCategory
						m.detailIssue.ProjectKey = iss.ProjectKey
					}
					break
				}
			}
		}
		if msg.err != nil {
			m.setStatus("err", "Refresh failed: "+msg.err.Error())
		} else if m.statusLevel == "err" && strings.HasPrefix(m.statusText, "Refresh failed:") {
			m.setStatus("", "")
		}
		return m, nil

	case panesLoadedMsg:
		m.loadingPanes = false
		m.panesErr = msg.err
		if msg.err == nil {
			m.panes = msg.panes
			workflow.EnrichPanesFromWorkspace(m.panes, m.worktrees, m.prs)
		}
		return m, nil

	case workspaceLoadedMsg:
		m.worktrees = msg.worktrees
		m.prs = msg.prs
		workflow.EnrichPanesFromWorkspace(m.panes, m.worktrees, m.prs)
		return m, nil

	case activityLoadedMsg:
		m.events = msg.events
		return m, nil

	case reposLoadedMsg:
		m.discoveredRepos = msg.repos
		return m, nil

	case issueDetailLoadedMsg:
		m.detailLoading = false
		if msg.err != nil {
			m.setStatus("warn", "Detail fetch failed: "+msg.err.Error())
			return m, nil
		}
		if m.mode == modeIssueDetail && strings.EqualFold(msg.issue.Key, m.detailIssue.Key) {
			m.detailIssue = msg.issue
		}
		return m, nil

	case transitionsLoadedMsg:
		if msg.err != nil {
			m.setStatus("err", "Transitions failed: "+msg.err.Error())
			return m, nil
		}
		if len(msg.transitions) == 0 {
			m.setStatus("warn", fmt.Sprintf("No transitions available for %s", msg.key))
			return m, nil
		}
		m.transitionKey = msg.key
		m.transitionTitle = msg.title
		m.transitionProj = msg.project
		m.transitions = msg.transitions
		m.mode = modeTransition
		return m, nil

	case actionDoneMsg:
		if msg.text != "" {
			m.setStatus(msg.level, msg.text)
		}
		var cmds []tea.Cmd
		if msg.refreshIssues {
			m.loadingIssues = true
			cmds = append(cmds, m.loadIssuesCmd())
		}
		if msg.refreshPanes {
			cmds = append(cmds, m.loadPanesCmd())
		}
		if msg.refreshWorkspc {
			cmds = append(cmds, m.loadWorkspaceCmd())
		}
		if m.activity != nil {
			cmds = append(cmds, m.loadActivityCmd())
		}
		return m, tea.Batch(cmds...)

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func (m *Model) setStatus(level, text string) {
	m.statusLevel = level
	m.statusText = text
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}

	switch m.mode {
	case modeSearch:
		return m.handleSearchKey(msg)
	case modeNewIssue:
		return m.handleNewIssueKey(msg)
	case modeSetProject:
		return m.handleSetProjectKey(msg)
	case modeMapRepo:
		return m.handleMapRepoKey(msg)
	case modeTransition:
		return m.handleTransitionKey(msg)
	case modeConfirmCleanup:
		return m.handleConfirmCleanupKey(msg)
	case modeConfirmClosePane:
		return m.handleConfirmClosePaneKey(msg)
	case modeConfirmDeleteLocal:
		return m.handleConfirmDeleteLocalKey(msg)
	case modeIssueDetail:
		return m.handleIssueDetailKey(key)
	}

	// Global normal-mode keys.
	switch key {
	case "q":
		return m, tea.Quit
	case "1":
		m.activeTab = tabIssues
		return m, nil
	case "2":
		m.activeTab = tabSessions
		return m, nil
	case "3":
		m.activeTab = tabActivity
		return m, m.loadActivityCmd()
	case "tab":
		m.activeTab = (m.activeTab + 1) % 3
		if m.activeTab == tabActivity {
			return m, m.loadActivityCmd()
		}
		return m, nil
	case "/":
		m.mode = modeSearch
		m.searchInput.SetValue(m.searchQuery)
		m.searchInput.CursorEnd()
		m.searchInput.Focus()
		return m, textinput.Blink
	case "esc":
		if m.searchQuery != "" {
			m.searchQuery = ""
			m.issueCursor = 0
			m.sessionCursor = 0
			m.activityCursor = 0
		}
		return m, nil
	case "r":
		m.loadingIssues = true
		m.loadingPanes = true
		m.setStatus("", "Refreshing issues, Rex, and GitHub...")
		return m, tea.Batch(m.loadIssuesCmd(), m.loadPanesCmd(), m.loadWorkspaceCmd(), m.loadActivityCmd(), m.loadReposCmd())
	}

	switch m.activeTab {
	case tabIssues:
		return m.handleIssuesKey(key)
	case tabSessions:
		return m.handleSessionsKey(key)
	default:
		return m.handleActivityKey(key)
	}
}

func (m Model) handleSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.searchQuery = strings.TrimSpace(m.searchInput.Value())
		m.mode = modeNormal
		m.searchInput.Blur()
		m.issueCursor = 0
		m.sessionCursor = 0
		m.activityCursor = 0
		return m, nil
	case "esc":
		m.mode = modeNormal
		m.searchInput.Blur()
		return m, nil
	}
	var cmd tea.Cmd
	m.searchInput, cmd = m.searchInput.Update(msg)
	m.searchQuery = strings.TrimSpace(m.searchInput.Value())
	m.issueCursor = 0
	m.sessionCursor = 0
	m.activityCursor = 0
	return m, cmd
}

func (m Model) handleNewIssueKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeNormal
		m.newIssueInput.Blur()
		return m, nil
	case "enter":
		proj, title := tracker.ParseNewIssueInput(m.newIssueInput.Value(), m.newIssueProj)
		if title == "" {
			m.setStatus("warn", "Title cannot be empty")
			return m, nil
		}
		iss, err := m.local.CreateIssue(title, "", proj)
		if err != nil {
			m.setStatus("err", "Create local issue failed: "+err.Error())
			return m, nil
		}
		_ = m.activity.Append(activity.Event{
			Action:  activity.ActionCreated,
			Key:     iss.Key,
			Project: iss.ProjectKey,
			Title:   iss.Title,
		})
		m.mode = modeNormal
		m.newIssueInput.Blur()
		m.issues = append([]tracker.Issue{iss}, m.issues...)
		m.pendingSelect = iss.Key
		m.selectIssueByKey(iss.Key)
		m.setStatus("ok", fmt.Sprintf("Created %s (%s) - e edit · p project · d delete", iss.Key, iss.ProjectKey))
		return m, tea.Batch(m.loadIssuesCmd(), m.loadActivityCmd())
	}
	var cmd tea.Cmd
	m.newIssueInput, cmd = m.newIssueInput.Update(msg)
	return m, cmd
}

func (m Model) handleSetProjectKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.projectInput.Blur()
		if m.returnToDetail {
			m.mode = modeIssueDetail
		} else {
			m.mode = modeNormal
		}
		m.returnToDetail = false
		return m, nil
	case "enter":
		updated, err := m.local.SetProject(m.projectTarget.Key, m.projectInput.Value())
		if err != nil {
			m.setStatus("err", "Retag failed: "+err.Error())
			return m, nil
		}
		_ = m.activity.Append(activity.Event{
			Action:  activity.ActionEdited,
			Key:     updated.Key,
			Project: updated.ProjectKey,
			Title:   updated.Title,
			Detail:  "project -> " + updated.ProjectKey,
		})
		m.projectInput.Blur()
		if m.returnToDetail {
			m.detailIssue = updated
			m.mode = modeIssueDetail
		} else {
			m.mode = modeNormal
		}
		m.returnToDetail = false
		m.pendingSelect = updated.Key
		for i := range m.issues {
			if strings.EqualFold(m.issues[i].Key, updated.Key) {
				m.issues[i].ProjectKey = updated.ProjectKey
				m.issues[i].ProjectName = updated.ProjectName
				break
			}
		}
		m.setStatus("ok", fmt.Sprintf("Tagged %s -> %s", updated.Key, updated.ProjectKey))
		return m, tea.Batch(m.loadIssuesCmd(), m.loadWorkspaceCmd(), m.loadActivityCmd())
	}
	var cmd tea.Cmd
	m.projectInput, cmd = m.projectInput.Update(msg)
	return m, cmd
}

func (m Model) handleMapRepoKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	matches := m.repoCandidates()
	if m.repoCursor >= len(matches) && len(matches) > 0 {
		m.repoCursor = len(matches) - 1
	}
	if m.repoCursor < 0 {
		m.repoCursor = 0
	}

	switch msg.String() {
	case "esc":
		m.repoInput.Blur()
		if m.returnToDetail {
			m.mode = modeIssueDetail
		} else {
			m.mode = modeNormal
		}
		m.returnToDetail = false
		return m, nil
	case "down", "ctrl+n", "ctrl+j":
		if m.repoCursor < len(matches)-1 {
			m.repoCursor++
		}
		return m, nil
	case "up", "ctrl+p", "ctrl+k":
		if m.repoCursor > 0 {
			m.repoCursor--
		}
		return m, nil
	case "tab":
		if len(matches) > 0 {
			m.repoInput.SetValue(shortenHomePath(matches[m.repoCursor].absPath))
			m.repoInput.CursorEnd()
		}
		return m, nil
	case "enter":
		rawInput := strings.TrimSpace(m.repoInput.Value())
		isLocal := m.local != nil && m.local.Owns(m.pendingLaunch.Key)
		isUntaggedLocal := isLocal && m.pendingLaunch.ProjectKey == "LOCAL"

		// Allow typing an exact configured project key (e.g. ENG) for untagged LOCAL tickets.
		if isUntaggedLocal && rawInput != "" {
			if pc, ok := m.cfg.ProjectFor(rawInput); ok && strings.TrimSpace(pc.Repo) != "" {
				updated, err := m.local.SetProject(m.pendingLaunch.Key, strings.ToUpper(rawInput))
				if err != nil {
					m.setStatus("err", "Tag project failed: "+err.Error())
					return m, nil
				}
				m.pendingLaunch = updated
				m.mode = modeNormal
				m.returnToDetail = false
				m.repoInput.Blur()
				m.setStatus("", fmt.Sprintf("Tagged %s -> %s, launching...", updated.Key, updated.ProjectKey))
				return m, tea.Batch(
					m.launchIssueCmd(updated, m.pendingMode, pc),
					m.loadIssuesCmd(),
					m.loadWorkspaceCmd(),
				)
			}
		}

		// Pick the highlighted fuzzy match unless the user typed an explicit filesystem path.
		var chosenPath string
		explicitPath := strings.HasPrefix(rawInput, "/") || strings.HasPrefix(rawInput, "~") || strings.HasPrefix(rawInput, ".")
		if !explicitPath && len(matches) > 0 {
			chosenPath = matches[m.repoCursor].absPath
		} else if rawInput != "" {
			chosenPath = config.ExpandPath(rawInput)
		} else {
			m.setStatus("warn", "No matching repository")
			return m, nil
		}

		gitRoot := m.wsMgr.DetectGitRoot(context.Background(), chosenPath)
		if gitRoot == "" {
			m.setStatus("err", fmt.Sprintf("%s is not a git repository", chosenPath))
			return m, nil
		}

		projCfg := config.ProjectConfig{
			Repo:       gitRoot,
			RexSession: filepath.Base(gitRoot),
		}
		if pk, ok := m.cfg.ProjectKeyForRepo(gitRoot); ok {
			if pc, ok := m.cfg.ProjectFor(pk); ok && strings.TrimSpace(pc.Repo) != "" {
				projCfg = pc
			}
		}

		if isLocal {
			if err := m.local.SetRepo(m.pendingLaunch.Key, gitRoot); err != nil {
				m.setStatus("err", "Save ticket repo failed: "+err.Error())
				return m, nil
			}
		} else if m.repoSaveMapping {
			projKey := m.pendingLaunch.ProjectKey
			if projKey == "" {
				projKey = "DEFAULT"
			}
			if m.cfg.Projects == nil {
				m.cfg.Projects = map[string]config.ProjectConfig{}
			}
			m.cfg.Projects[projKey] = projCfg
			if err := config.Save(m.cfgPath, m.cfg); err != nil {
				m.setStatus("warn", "Mapped in memory, failed to save config: "+err.Error())
			}
		}

		m.mode = modeNormal
		m.returnToDetail = false
		m.repoInput.Blur()
		m.setStatus("", fmt.Sprintf("Launching %s in %s...", m.pendingLaunch.Key, filepath.Base(gitRoot)))
		return m, tea.Batch(
			m.launchIssueCmd(m.pendingLaunch, m.pendingMode, projCfg),
			m.loadWorkspaceCmd(),
		)
	}

	prev := m.repoInput.Value()
	var cmd tea.Cmd
	m.repoInput, cmd = m.repoInput.Update(msg)
	if m.repoInput.Value() != prev {
		m.repoCursor = 0
	}
	return m, cmd
}

func (m Model) handleTransitionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "esc" || key == "q" {
		m.mode = modeNormal
		m.transitions = nil
		return m, nil
	}
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		idx := int(key[0] - '1')
		if idx < len(m.transitions) {
			chosen := m.transitions[idx]
			issueKey := m.transitionKey
			issueTitle := m.transitionTitle
			issueProj := m.transitionProj
			m.mode = modeNormal
			m.transitions = nil
			m.pendingSelect = issueKey
			m.setStatus("", fmt.Sprintf("Transitioning %s -> %s...", issueKey, chosen.ToName))
			return m, m.runTransitionCmd(issueKey, issueTitle, issueProj, chosen)
		}
	}
	return m, nil
}

func (m Model) handleConfirmCleanupKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch strings.ToLower(msg.String()) {
	case "y":
		iss := m.cleanupIssue
		m.mode = modeNormal
		m.setStatus("", fmt.Sprintf("Cleaning up %s...", iss.Key))
		return m, m.cleanupIssueCmd(iss)
	case "n", "esc", "enter":
		m.mode = modeNormal
		m.setStatus("", "Cleanup cancelled")
		return m, nil
	}
	return m, nil
}

func (m Model) handleConfirmClosePaneKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch strings.ToLower(msg.String()) {
	case "y":
		p := m.closePaneTarget
		m.mode = modeNormal
		m.setStatus("", fmt.Sprintf("Closing pane %s...", p.DisplayName()))
		return m, m.closePaneCmd(p)
	case "n", "esc", "enter":
		m.mode = modeNormal
		m.setStatus("", "Close cancelled")
		return m, nil
	}
	return m, nil
}

func (m Model) handleConfirmDeleteLocalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch strings.ToLower(msg.String()) {
	case "y":
		iss := m.deleteIssue
		m.mode = modeNormal
		m.returnToDetail = false
		if err := m.local.DeleteIssue(iss.Key); err != nil {
			m.setStatus("err", "Delete failed: "+err.Error())
			return m, nil
		}
		_ = m.activity.Append(activity.Event{
			Action:  activity.ActionDeleted,
			Key:     iss.Key,
			Project: iss.ProjectKey,
			Title:   iss.Title,
		})
		filtered := m.issues[:0]
		for _, item := range m.issues {
			if !strings.EqualFold(item.Key, iss.Key) {
				filtered = append(filtered, item)
			}
		}
		m.issues = filtered
		m.setStatus("ok", fmt.Sprintf("Deleted %s", iss.Key))
		return m, tea.Batch(m.loadIssuesCmd(), m.loadActivityCmd())
	case "n", "esc", "enter":
		if m.returnToDetail {
			m.mode = modeIssueDetail
		} else {
			m.mode = modeNormal
		}
		m.returnToDetail = false
		m.setStatus("", "Delete cancelled")
		return m, nil
	}
	return m, nil
}

func (m Model) openIssueDetail(iss tracker.Issue) (tea.Model, tea.Cmd) {
	m.detailIssue = iss
	m.detailScroll = 0
	m.mode = modeIssueDetail
	if m.local != nil && m.local.Owns(iss.Key) {
		m.detailLoading = false
		return m, nil
	}
	m.detailLoading = true
	return m, m.loadIssueDetailCmd(iss.Key)
}

func (m Model) handleIssueDetailKey(key string) (tea.Model, tea.Cmd) {
	iss := m.detailIssue
	switch key {
	case "esc", "q", "v", "backspace":
		m.mode = modeNormal
		m.detailScroll = 0
	case "down", "j":
		m.detailScroll++
	case "up", "k":
		if m.detailScroll > 0 {
			m.detailScroll--
		}
	case "pgdown", "ctrl+d":
		m.detailScroll += 10
	case "pgup", "ctrl+u":
		m.detailScroll = max(0, m.detailScroll-10)
	case "g":
		m.detailScroll = 0
	case "enter":
		return m.triggerLaunchForIssue(iss, rex.ModeTab)
	case "S":
		return m.triggerLaunchForIssue(iss, rex.ModeSplit)
	case "b":
		return m.triggerLaunchForIssue(iss, rex.ModeBackground)
	case "R":
		return m.openRepoPicker(iss, rex.ModeTab, false, true)
	case "t":
		m.setStatus("", fmt.Sprintf("Loading transitions for %s...", iss.Key))
		return m, m.loadTransitionsCmd(iss)
	case "c":
		m.cleanupIssue = iss
		m.mode = modeConfirmCleanup
	case "e":
		if m.local != nil && m.local.Owns(iss.Key) {
			m.pendingSelect = iss.Key
			return m, m.editLocalIssueCmd(iss)
		}
	case "p":
		if m.local != nil && m.local.Owns(iss.Key) {
			m.projectTarget = iss
			m.returnToDetail = true
			m.projectInput.SetValue(iss.ProjectKey)
			m.projectInput.CursorEnd()
			m.projectInput.Focus()
			m.mode = modeSetProject
			return m, textinput.Blink
		}
	case "d":
		if m.local != nil && m.local.Owns(iss.Key) {
			m.deleteIssue = iss
			m.returnToDetail = true
			m.mode = modeConfirmDeleteLocal
		}
	case "o":
		if iss.URL != "" {
			return m, openURLCmd(iss.URL, "Opened "+iss.Key)
		}
	case "O":
		if pr, ok := m.prs[iss.Key]; ok && pr.URL != "" {
			return m, openURLCmd(pr.URL, fmt.Sprintf("Opened PR #%d", pr.Number))
		}
		m.setStatus("warn", fmt.Sprintf("No PR linked to %s", iss.Key))
	}
	return m, nil
}

func (m Model) handleIssuesKey(key string) (tea.Model, tea.Cmd) {
	rows, _ := m.buildIssueRows()
	sel := m.selectableIssueRows(rows)

	switch key {
	case "down", "j":
		if m.issueCursor < len(sel)-1 {
			m.issueCursor++
		}
	case "up", "k":
		if m.issueCursor > 0 {
			m.issueCursor--
		}
	case "g":
		m.issueCursor = 0
	case "G":
		if len(sel) > 0 {
			m.issueCursor = len(sel) - 1
		}
	case "right", "l":
		projects := m.projectList()
		if len(projects) > 0 {
			m.projectIdx = (m.projectIdx + 1) % len(projects)
			m.issueCursor = 0
			m.issueScroll = 0
		}
	case "left", "h":
		projects := m.projectList()
		if len(projects) > 0 {
			m.projectIdx = (m.projectIdx - 1 + len(projects)) % len(projects)
			m.issueCursor = 0
			m.issueScroll = 0
		}
	case " ":
		if iss, ok := m.selectedIssue(); ok && len(iss.Subtasks) > 0 {
			m.expanded[iss.Key] = !m.expanded[iss.Key]
		}
	case "v":
		if iss, ok := m.selectedIssue(); ok {
			return m.openIssueDetail(iss)
		}
	case "D":
		m.showDone = !m.showDone
		m.loadingIssues = true
		m.issueCursor = 0
		return m, m.loadIssuesCmd()
	case "enter":
		return m.triggerIssueLaunch(rex.ModeTab)
	case "S":
		return m.triggerIssueLaunch(rex.ModeSplit)
	case "b":
		return m.triggerIssueLaunch(rex.ModeBackground)
	case "R":
		if iss, ok := m.selectedIssue(); ok {
			return m.openRepoPicker(iss, rex.ModeTab, false, false)
		}
	case "t":
		if iss, ok := m.selectedIssue(); ok {
			m.setStatus("", fmt.Sprintf("Loading transitions for %s...", iss.Key))
			return m, m.loadTransitionsCmd(iss)
		}
	case "c":
		if iss, ok := m.selectedIssue(); ok {
			m.cleanupIssue = iss
			m.mode = modeConfirmCleanup
		}
	case "n":
		if m.local != nil {
			m.mode = modeNewIssue
			m.newIssueProj = m.activeProjectFilter()
			if m.newIssueProj == "All" {
				m.newIssueProj = "LOCAL"
			}
			m.newIssueInput.SetValue("")
			m.newIssueInput.Focus()
			return m, textinput.Blink
		}
	case "e":
		if iss, ok := m.selectedIssue(); ok && m.local != nil && m.local.Owns(iss.Key) {
			m.pendingSelect = iss.Key
			return m, m.editLocalIssueCmd(iss)
		}
	case "p":
		if iss, ok := m.selectedIssue(); ok && m.local != nil && m.local.Owns(iss.Key) {
			m.projectTarget = iss
			m.returnToDetail = false
			m.projectInput.SetValue(iss.ProjectKey)
			m.projectInput.CursorEnd()
			m.projectInput.Focus()
			m.mode = modeSetProject
			return m, textinput.Blink
		}
	case "d":
		if iss, ok := m.selectedIssue(); ok && m.local != nil && m.local.Owns(iss.Key) {
			m.deleteIssue = iss
			m.returnToDetail = false
			m.mode = modeConfirmDeleteLocal
		}
	case "o":
		if iss, ok := m.selectedIssue(); ok {
			if iss.URL != "" {
				return m, openURLCmd(iss.URL, "Opened "+iss.Key)
			}
			if m.local != nil && m.local.Owns(iss.Key) {
				m.setStatus("", fmt.Sprintf("%s is a local ticket (v view · e edit · p project · d delete)", iss.Key))
			}
		}
	case "O":
		if iss, ok := m.selectedIssue(); ok {
			if pr, hasPR := m.prs[iss.Key]; hasPR && pr.URL != "" {
				return m, openURLCmd(pr.URL, fmt.Sprintf("Opened PR #%d", pr.Number))
			}
			m.setStatus("warn", fmt.Sprintf("No PR linked to %s", iss.Key))
		}
	}
	return m, nil
}

func (m Model) handleActivityKey(key string) (tea.Model, tea.Cmd) {
	rows, _ := m.buildActivityRows()
	sel := m.selectableActivityRows(rows)

	switch key {
	case "down", "j":
		if m.activityCursor < len(sel)-1 {
			m.activityCursor++
		}
	case "up", "k":
		if m.activityCursor > 0 {
			m.activityCursor--
		}
	case "g":
		m.activityCursor = 0
	case "G":
		if len(sel) > 0 {
			m.activityCursor = len(sel) - 1
		}
	case "enter":
		if ev, ok := m.selectedActivity(); ok && ev.Key != "" {
			if pane, exists := m.paneForIssue(ev.Key); exists {
				m.setStatus("", fmt.Sprintf("Jumping to %s in %s...", ev.Key, pane.SessionLabel))
				return m, m.focusPaneCmd(pane)
			}
			if iss, exists := m.issueMap()[ev.Key]; exists {
				return m.openIssueDetail(iss)
			}
			m.setStatus("", fmt.Sprintf("No active pane or cached issue for %s", ev.Key))
		}
	case "v":
		if ev, ok := m.selectedActivity(); ok && ev.Key != "" {
			if iss, exists := m.issueMap()[ev.Key]; exists {
				return m.openIssueDetail(iss)
			}
		}
	}
	return m, nil
}

func (m Model) handleSessionsKey(key string) (tea.Model, tea.Cmd) {
	rows, _ := m.buildSessionRows()
	sel := m.selectableSessionRows(rows)

	switch key {
	case "down", "j":
		if m.sessionCursor < len(sel)-1 {
			m.sessionCursor++
		}
	case "up", "k":
		if m.sessionCursor > 0 {
			m.sessionCursor--
		}
	case "g":
		m.sessionCursor = 0
	case "G":
		if len(sel) > 0 {
			m.sessionCursor = len(sel) - 1
		}
	case "right", "l":
		list := m.rexSessionList()
		if len(list) > 0 {
			m.sessionFilterIdx = (m.sessionFilterIdx + 1) % len(list)
			m.sessionCursor = 0
			m.sessionScroll = 0
		}
	case "left", "h":
		list := m.rexSessionList()
		if len(list) > 0 {
			m.sessionFilterIdx = (m.sessionFilterIdx - 1 + len(list)) % len(list)
			m.sessionCursor = 0
			m.sessionScroll = 0
		}
	case "s":
		m.sessionGroupBy = (m.sessionGroupBy + 1) % 3
		m.sessionCursor = 0
		m.sessionScroll = 0
	case "a":
		m.agentsOnly = !m.agentsOnly
		m.sessionCursor = 0
		m.sessionScroll = 0
	case "enter":
		if p, ok := m.selectedPane(); ok {
			m.setStatus("", fmt.Sprintf("Focusing %s...", p.DisplayName()))
			return m, m.focusPaneCmd(p)
		}
	case "x":
		if p, ok := m.selectedPane(); ok {
			m.closePaneTarget = p
			m.mode = modeConfirmClosePane
		}
	case "o":
		if p, ok := m.selectedPane(); ok && p.IssueKey != "" {
			if iss, ok := m.issueMap()[p.IssueKey]; ok && iss.URL != "" {
				return m, openURLCmd(iss.URL, "Opened "+iss.Key)
			}
		}
	case "O":
		if p, ok := m.selectedPane(); ok && p.IssueKey != "" {
			if pr, ok := m.prs[p.IssueKey]; ok && pr.URL != "" {
				return m, openURLCmd(pr.URL, fmt.Sprintf("Opened PR #%d", pr.Number))
			}
		}
	}
	return m, nil
}

func (m Model) triggerIssueLaunch(mode rex.LaunchMode) (tea.Model, tea.Cmd) {
	iss, ok := m.selectedIssue()
	if !ok {
		return m, nil
	}
	return m.triggerLaunchForIssue(iss, mode)
}

func (m Model) triggerLaunchForIssue(iss tracker.Issue, mode rex.LaunchMode) (tea.Model, tea.Cmd) {
	if mode == rex.ModeTab {
		if pane, exists := m.paneForIssue(iss.Key); exists {
			m.setStatus("", fmt.Sprintf("Jumping to %s in %s...", iss.Key, pane.SessionLabel))
			return m, m.focusPaneCmd(pane)
		}
	}

	projCfg, ok := workflow.ResolveProject(m.cfg, m.local, iss)
	if !ok {
		return m.openRepoPicker(iss, mode, true, m.mode == modeIssueDetail)
	}

	m.setStatus("", fmt.Sprintf("Launching %s...", iss.Key))
	return m, m.launchIssueCmd(iss, mode, projCfg)
}

func (m Model) openRepoPicker(iss tracker.Issue, mode rex.LaunchMode, saveMapping, fromDetail bool) (tea.Model, tea.Cmd) {
	m.ensureDiscoveredRepos()
	m.pendingLaunch = iss
	m.pendingMode = mode
	m.repoSaveMapping = saveMapping
	m.returnToDetail = fromDetail
	m.repoCursor = 0
	m.repoInput.SetValue("")
	m.repoInput.CursorEnd()
	m.repoInput.Focus()
	m.mode = modeMapRepo
	return m, textinput.Blink
}

func (m Model) launchIssueCmd(iss tracker.Issue, mode rex.LaunchMode, projCfg config.ProjectConfig) tea.Cmd {
	deps := m.workflowDeps()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		res, err := workflow.Launch(ctx, deps, iss, projCfg, mode)
		if err != nil {
			return actionDoneMsg{level: "err", text: err.Error(), refreshWorkspc: res.WorktreeCreated}
		}

		verb := "Launched"
		if mode == rex.ModeSplit {
			verb = "Opened split for"
		} else if mode == rex.ModeBackground {
			verb = "Started in background:"
		}
		text := fmt.Sprintf("%s %s in %s (%s)", verb, iss.Key, res.SessionLabel, res.Worktree.Branch)
		level := "ok"
		if len(res.Warnings) > 0 {
			text += " - " + strings.Join(res.Warnings, "; ")
			level = "warn"
		}
		return actionDoneMsg{
			text:           text,
			level:          level,
			refreshIssues:  true,
			refreshPanes:   true,
			refreshWorkspc: true,
		}
	}
}

func (m Model) focusPaneCmd(p rex.Pane) tea.Cmd {
	rc := m.rexClient
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := rc.Focus(ctx, p.SessionID, p.WindowID, p.BlockID); err != nil {
			return actionDoneMsg{level: "err", text: "Focus failed: " + err.Error()}
		}
		return actionDoneMsg{level: "ok", text: fmt.Sprintf("Focused %s (%s)", p.DisplayName(), p.SessionLabel)}
	}
}

func (m Model) closePaneCmd(p rex.Pane) tea.Cmd {
	rc := m.rexClient
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := rc.Close(ctx, p.SessionID, p.BlockID); err != nil {
			return actionDoneMsg{level: "err", text: "Close failed: " + err.Error()}
		}
		return actionDoneMsg{
			level:        "ok",
			text:         fmt.Sprintf("Closed pane %s", p.DisplayName()),
			refreshPanes: true,
		}
	}
}

func (m Model) loadTransitionsCmd(iss tracker.Issue) tea.Cmd {
	tr := m.tracker
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		list, err := tr.ListTransitions(ctx, iss.Key)
		return transitionsLoadedMsg{
			key:         iss.Key,
			title:       iss.Title,
			project:     iss.ProjectKey,
			transitions: list,
			err:         err,
		}
	}
}

func (m Model) runTransitionCmd(key, title, project string, tr tracker.Transition) tea.Cmd {
	t := m.tracker
	act := m.activity
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := t.TransitionIssue(ctx, key, tr.ID); err != nil {
			return actionDoneMsg{level: "err", text: "Transition failed: " + err.Error()}
		}
		_ = act.Append(activity.Event{
			Action:  activity.ActionTransitioned,
			Key:     key,
			Project: project,
			Title:   title,
			Detail:  tr.ToName,
		})
		return actionDoneMsg{
			level:         "ok",
			text:          fmt.Sprintf("Moved %s -> %s", key, tr.ToName),
			refreshIssues: true,
		}
	}
}

func (m Model) cleanupIssueCmd(iss tracker.Issue) tea.Cmd {
	deps := m.workflowDeps()
	panes := append([]rex.Pane(nil), m.panes...)
	wt, hasWT := m.worktrees[iss.Key]

	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		res := workflow.Cleanup(ctx, deps, iss, panes, wt, hasWT)
		level := "ok"
		text := fmt.Sprintf("Cleaned up %s", iss.Key)
		if len(res.Done) > 0 {
			text += " (" + strings.Join(res.Done, ", ") + ")"
		}
		if len(res.Errors) > 0 {
			level = "warn"
			text += " - errors: " + strings.Join(res.Errors, "; ")
		}
		return actionDoneMsg{
			level:          level,
			text:           text,
			refreshIssues:  true,
			refreshPanes:   true,
			refreshWorkspc: true,
		}
	}
}

func (m Model) editLocalIssueCmd(iss tracker.Issue) tea.Cmd {
	local := m.local
	act := m.activity
	tmpFile, err := os.CreateTemp("", "coda-"+iss.Key+"-*.md")
	if err != nil {
		return func() tea.Msg {
			return actionDoneMsg{level: "err", text: "Create temp file failed: " + err.Error()}
		}
	}
	tmpPath := tmpFile.Name()
	content := "# " + iss.Title + "\n\n" + iss.Description
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	_, writeErr := tmpFile.WriteString(content)
	closeErr := tmpFile.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		return func() tea.Msg {
			return actionDoneMsg{level: "err", text: "Write temp file failed"}
		}
	}

	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], tmpPath)...)
	return tea.ExecProcess(cmd, func(execErr error) tea.Msg {
		defer os.Remove(tmpPath)
		if execErr != nil {
			return actionDoneMsg{level: "err", text: "Editor failed: " + execErr.Error()}
		}
		raw, readErr := os.ReadFile(tmpPath)
		if readErr != nil {
			return actionDoneMsg{level: "err", text: "Read edited file failed: " + readErr.Error()}
		}
		title, desc := parseEditedIssue(string(raw))
		if title == "" {
			return actionDoneMsg{level: "warn", text: "Edit ignored (empty title)"}
		}
		updated, updErr := local.UpdateIssue(iss.Key, title, desc)
		if updErr != nil {
			return actionDoneMsg{level: "err", text: "Save local issue failed: " + updErr.Error()}
		}
		_ = act.Append(activity.Event{
			Action:  activity.ActionEdited,
			Key:     updated.Key,
			Project: updated.ProjectKey,
			Title:   updated.Title,
		})
		return actionDoneMsg{
			level:         "ok",
			text:          fmt.Sprintf("Updated %s", iss.Key),
			refreshIssues: true,
		}
	})
}

func parseEditedIssue(raw string) (title, desc string) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start >= len(lines) {
		return "", ""
	}
	title = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[start]), "#"))
	if start+1 < len(lines) {
		desc = strings.TrimSpace(strings.Join(lines[start+1:], "\n"))
	}
	return title, desc
}

func openURLCmd(url, okText string) tea.Cmd {
	return func() tea.Msg {
		cmdName := "open"
		if runtime.GOOS == "linux" {
			cmdName = "xdg-open"
		}
		if err := exec.Command(cmdName, url).Start(); err != nil {
			return actionDoneMsg{level: "err", text: "Open URL failed: " + err.Error()}
		}
		return actionDoneMsg{level: "ok", text: okText}
	}
}

func (m Model) issueMap() map[string]tracker.Issue {
	out := make(map[string]tracker.Issue, len(m.issues))
	for _, iss := range m.issues {
		out[iss.Key] = iss
	}
	return out
}

func (m Model) workingCount() int {
	n := 0
	for _, p := range m.panes {
		if !p.IsSelf && p.State == rex.StateWorking {
			n++
		}
	}
	return n
}

func (m Model) View() string {
	width := max(m.width, 60)
	height := max(m.height, 14)

	topBar := m.renderTopBar(width)
	footer := m.renderFooter(width)
	footerLines := strings.Count(footer, "\n") + 1

	// Top bar (1) + divider (1) + body + divider (1) + footer
	bodyHeight := height - 3 - footerLines
	if bodyHeight < 4 {
		bodyHeight = 4
	}

	var body string
	switch {
	case m.mode == modeIssueDetail:
		body = m.renderIssueDetailView(bodyHeight)
	case m.activeTab == tabIssues:
		body = m.renderIssuesView(bodyHeight)
	case m.activeTab == tabSessions:
		body = m.renderSessionsView(bodyHeight)
	default:
		body = m.renderActivityView(bodyHeight)
	}

	return strings.Join([]string{
		topBar,
		horizontalRule(width),
		body,
		horizontalRule(width),
		footer,
	}, "\n")
}

func (m Model) renderTopBar(width int) string {
	tabs := []struct {
		id    viewTab
		label string
	}{
		{tabIssues, "1 Issues"},
		{tabSessions, "2 Sessions"},
		{tabActivity, "3 Activity"},
	}
	var tabParts []string
	for _, tb := range tabs {
		if m.activeTab == tb.id {
			tabParts = append(tabParts, styleTabActive.Render(tb.label))
		} else {
			tabParts = append(tabParts, styleTabInactive.Render(tb.label))
		}
	}
	left := " " + strings.Join(tabParts, "   ")

	var rightParts []string
	if wc := m.workingCount(); wc > 0 {
		rightParts = append(rightParts, styleAgentWorking.Render(fmt.Sprintf("● %d working", wc)))
	}
	rightParts = append(rightParts, styleMuted.Render(m.tracker.Name()))
	rightParts = append(rightParts, styleBrand.Render("coda"))
	right := strings.Join(rightParts, "   ") + " "

	return joinHorizontalSpread(left, right, width)
}

func (m Model) renderFooter(width int) string {
	switch m.mode {
	case modeSearch:
		return strings.Join([]string{
			" " + styleFooterTitle.Render("Filter") + "  " + m.searchInput.View(),
			" " + styleFooterMeta.Render("enter apply · esc cancel"),
			" ",
		}, "\n")

	case modeNewIssue:
		return strings.Join([]string{
			" " + styleFooterTitle.Render(fmt.Sprintf("New local issue [%s]", m.newIssueProj)) + "  " + m.newIssueInput.View(),
			" " + styleFooterMeta.Render("prefix KEY: to set project (e.g. ENG: fix bug) · enter create · esc cancel"),
			" ",
		}, "\n")

	case modeSetProject:
		hint := "enter tag project · empty resets to LOCAL · esc cancel"
		if keys := m.configuredProjectKeys(); len(keys) > 0 {
			hint = fmt.Sprintf("configured: %s · %s", strings.Join(keys, ", "), hint)
		}
		return strings.Join([]string{
			" " + styleFooterTitle.Render(fmt.Sprintf("Tag project for %s", m.projectTarget.Key)) + "  " + m.projectInput.View(),
			" " + styleFooterMeta.Render(truncate(hint, width-2)),
			" ",
		}, "\n")

	case modeMapRepo:
		return m.renderRepoPickerFooter(width)

	case modeTransition:
		var opts []string
		for i, tr := range m.transitions {
			if i >= 9 {
				break
			}
			opts = append(opts, fmt.Sprintf("[%d] %s", i+1, tr.ToName))
		}
		return strings.Join([]string{
			" " + styleFooterTitle.Render("Transition "+m.transitionKey),
			" " + styleFooterMeta.Render(truncate(strings.Join(opts, "  "), width-2)),
			" " + styleMuted.Render("press 1-9 to move · esc cancel"),
		}, "\n")

	case modeConfirmCleanup:
		var actions []string
		if _, ok := m.paneForIssue(m.cleanupIssue.Key); ok {
			actions = append(actions, "close Rex pane")
		}
		if wt, ok := m.worktrees[m.cleanupIssue.Key]; ok {
			actions = append(actions, "remove worktree "+wt.Branch)
		}
		if m.cleanupIssue.StatusCategory != tracker.StatusDone {
			actions = append(actions, "mark Done")
		}
		detail := "no local pane or worktree found"
		if len(actions) > 0 {
			detail = strings.Join(actions, ", ")
		}
		return strings.Join([]string{
			" " + styleFooterWarn.Render(fmt.Sprintf("Clean up %s? [y/N]", m.cleanupIssue.Key)),
			" " + styleFooterMeta.Render(truncate("Will: "+detail, width-2)),
			" ",
		}, "\n")

	case modeConfirmDeleteLocal:
		return strings.Join([]string{
			" " + styleFooterWarn.Render(fmt.Sprintf("Delete local ticket %s? [y/N]", m.deleteIssue.Key)),
			" " + styleFooterMeta.Render(truncate(m.deleteIssue.Title, width-2)),
			" ",
		}, "\n")

	case modeConfirmClosePane:
		return strings.Join([]string{
			" " + styleFooterWarn.Render(fmt.Sprintf("Close Rex pane %q? [y/N]", m.closePaneTarget.DisplayName())),
			" " + styleFooterMeta.Render(truncate(m.closePaneTarget.SessionLabel+" · "+m.closePaneTarget.CWD, width-2)),
			" ",
		}, "\n")
	}

	// Normal footer: context details for selected item + last status message.
	var line1, line2, line3 string
	switch {
	case m.mode == modeIssueDetail:
		iss := m.detailIssue
		line1 = " " + styleFooterTitle.Render(truncate(iss.Key+" · "+iss.Title, width-2))
		metaParts := []string{iss.Status, iss.ProjectKey}
		if pc, ok := workflow.ResolveProject(m.cfg, m.local, iss); ok {
			metaParts = append(metaParts, filepath.Base(config.ExpandPath(pc.Repo)))
		}
		line2 = " " + styleFooterMeta.Render(truncate(strings.Join(metaParts, " · "), width-2))

	case m.activeTab == tabIssues:
		if iss, ok := m.selectedIssue(); ok {
			line1 = " " + styleFooterTitle.Render(truncate(iss.Title, width-2))
			metaParts := []string{iss.Key, iss.Status}
			if iss.ProjectName != "" {
				metaParts = append(metaParts, iss.ProjectName)
			} else if iss.ProjectKey != "" {
				metaParts = append(metaParts, iss.ProjectKey)
			}
			if wt, hasWT := m.worktrees[iss.Key]; hasWT {
				metaParts = append(metaParts, wt.Branch)
			} else if pc, mapped := workflow.ResolveProject(m.cfg, m.local, iss); mapped && pc.Repo != "" {
				metaParts = append(metaParts, filepath.Base(config.ExpandPath(pc.Repo)))
			}
			line2 = " " + styleFooterMeta.Render(truncate(strings.Join(metaParts, " · "), width-2))

			if pr, hasPR := m.prs[iss.Key]; hasPR {
				prInfo := fmt.Sprintf("PR #%d %s  %s  (O to open)", pr.Number, pr.State, pr.URL)
				line3 = " " + styleFooterMeta.Render(truncate(prInfo, width-2))
			} else if m.local != nil && m.local.Owns(iss.Key) {
				descHint := "local ticket · v view · e edit · p project · d delete"
				if firstLine := firstNonEmptyLine(iss.Description); firstLine != "" {
					descHint = firstLine + "  (v view · e edit · p project · d delete)"
				}
				line3 = " " + styleFooterMeta.Render(truncate(descHint, width-2))
			}
		}

	case m.activeTab == tabSessions:
		if p, ok := m.selectedPane(); ok {
			line1 = " " + styleFooterTitle.Render(truncate(fmt.Sprintf("%s > %s", p.SessionLabel, p.DisplayName()), width-2))
			metaParts := []string{p.CWD}
			if p.App != "" {
				metaParts = append(metaParts, p.App)
			} else if p.ProcessName != "" {
				metaParts = append(metaParts, p.ProcessName)
			}
			if p.IssueKey != "" {
				metaParts = append(metaParts, p.IssueKey)
			}
			line2 = " " + styleFooterMeta.Render(truncate(strings.Join(metaParts, " · "), width-2))
		}

	case m.activeTab == tabActivity:
		if ev, ok := m.selectedActivity(); ok {
			line1 = " " + styleFooterTitle.Render(truncate(fmt.Sprintf("%s · %s", ev.Key, ev.Title), width-2))
			metaParts := []string{ev.Action, ev.Time.Local().Format("Mon Jan 02 15:04")}
			if ev.Project != "" {
				metaParts = append(metaParts, ev.Project)
			}
			if ev.Detail != "" {
				metaParts = append(metaParts, ev.Detail)
			}
			line2 = " " + styleFooterMeta.Render(truncate(strings.Join(metaParts, " · "), width-2))
		}
	}

	if m.statusText != "" {
		st := styleFooterMeta.Render(truncate(m.statusText, width-2))
		switch m.statusLevel {
		case "ok":
			st = styleFooterOK.Render(truncate(m.statusText, width-2))
		case "warn":
			st = styleFooterWarn.Render(truncate(m.statusText, width-2))
		case "err":
			st = styleFooterErr.Render(truncate(m.statusText, width-2))
		}
		line3 = " " + st
	}
	if line1 == "" {
		line1 = " "
	}
	if line2 == "" {
		line2 = " "
	}
	if line3 == "" {
		line3 = " "
	}
	return strings.Join([]string{line1, line2, line3}, "\n")
}

func (m *Model) selectIssueByKey(key string) {
	rows, _ := m.buildIssueRows()
	sel := m.selectableIssueRows(rows)
	for i, rowIdx := range sel {
		if strings.EqualFold(rows[rowIdx].issue.Key, key) {
			m.issueCursor = i
			return
		}
	}
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
