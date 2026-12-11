package rex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/pablomarelli/coda/internal/workspace"
)

type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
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

type Client struct {
	Binary string
	Run    Runner
}

func NewClient() *Client {
	return &Client{
		Binary: "rex",
		Run:    defaultRunner,
	}
}

func (c *Client) run(ctx context.Context, args ...string) ([]byte, error) {
	bin := c.Binary
	if bin == "" {
		bin = "rex"
	}
	if c.Run == nil {
		return defaultRunner(ctx, bin, args...)
	}
	return c.Run(ctx, bin, args...)
}

type AgentState string

const (
	StateWorking AgentState = "working"
	StateDone    AgentState = "done"
	StateIdle    AgentState = "idle"
	StateOpen    AgentState = "open"
)

type Pane struct {
	SessionID    string     `json:"session_id"`
	SessionLabel string     `json:"session_label"`
	WindowID     string     `json:"window_id"`
	WindowLabel  string     `json:"window_label,omitempty"`
	BlockID      string     `json:"block_id"`
	BlockLabel   string     `json:"block_label,omitempty"`
	Title        string     `json:"title,omitempty"`
	CWD          string     `json:"cwd,omitempty"`
	App          string     `json:"app,omitempty"`
	State        AgentState `json:"state"`
	ProcessName  string     `json:"process_name,omitempty"`
	Branch       string     `json:"branch,omitempty"`
	RepoRoot     string     `json:"-"`
	IssueKey     string     `json:"issue_key,omitempty"`
	IsSelf       bool       `json:"is_self,omitempty"`
}

func (p Pane) IsAgent() bool {
	app := strings.ToLower(p.App)
	if app == "opencode" || app == "claude" || strings.Contains(app, "codex") || strings.Contains(app, "aider") {
		return true
	}
	proc := strings.ToLower(p.ProcessName)
	return strings.Contains(proc, "opencode") || strings.Contains(proc, "claude")
}

func (p Pane) DisplayName() string {
	if t := strings.TrimSpace(p.Title); t != "" {
		return t
	}
	if l := strings.TrimSpace(p.WindowLabel); l != "" && !strings.HasPrefix(l, "Window ") {
		return l
	}
	if l := strings.TrimSpace(p.BlockLabel); l != "" && l != "shell" {
		return l
	}
	if p.ProcessName != "" {
		return p.ProcessName
	}
	return p.BlockID
}

const listPanesLua = `
local sessions = rex.call("session.list").sessions or {}
local out = {}
for _, s in ipairs(sessions) do
  local ok_det, det = pcall(rex.call, "session.attach", {session_id = s.session_id})
  local view = ok_det and det and det.view or nil
  if view and view.windows then
    for _, w in ipairs(view.windows) do
      for _, l in ipairs(w.layers or {}) do
        for _, b in ipairs(l.blocks or {}) do
          local ok_st, st = pcall(rex.call, "block.method", {session_id = s.session_id, block_id = b.block_id, method = "program_status"})
          local ok_pr, pr = pcall(rex.call, "block.method", {session_id = s.session_id, block_id = b.block_id, method = "process"})
          local ok_ti, ti = pcall(rex.call, "block.method", {session_id = s.session_id, block_id = b.block_id, method = "title"})
          table.insert(out, {
            session_id = s.session_id,
            session_label = s.label,
            window_id = w.window_id,
            window_label = w.label,
            block_id = b.block_id,
            block_label = b.label,
            status = ok_st and st or nil,
            process = ok_pr and pr or nil,
            title = ok_ti and ti and ti.title or nil,
          })
        end
      end
    end
  end
end
return out
`

func (c *Client) ListPanes(ctx context.Context) ([]Pane, error) {
	raw, err := c.run(ctx, "do", "-e", listPanesLua, "--json")
	if err != nil {
		return nil, err
	}
	panes, err := ParsePanesJSON(raw, os.Getenv("REX_BLOCK"))
	if err != nil {
		return nil, err
	}
	EnrichPanesGit(panes)
	return panes, nil
}

// EnrichPanesGit reads .git/HEAD for each pane's CWD to populate Branch and
// RepoRoot and detect an issue key from the git branch or enclosing worktree root.
func EnrichPanesGit(panes []Pane) {
	type gitInfo struct {
		wtRoot   string
		repoRoot string
		branch   string
	}
	cache := make(map[string]gitInfo, len(panes))
	for i := range panes {
		p := &panes[i]
		if strings.TrimSpace(p.CWD) == "" {
			continue
		}
		cwd := filepath.Clean(p.CWD)
		info, ok := cache[cwd]
		if !ok {
			wtRoot, repoRoot, branch := workspace.GitHead(cwd)
			info = gitInfo{wtRoot: wtRoot, repoRoot: repoRoot, branch: branch}
			cache[cwd] = info
		}
		if p.Branch == "" {
			p.Branch = info.branch
		}
		if p.RepoRoot == "" {
			p.RepoRoot = info.repoRoot
		}
		if p.IssueKey == "" {
			if k := workspace.ExtractKeyFromSlug(info.branch); k != "" {
				p.IssueKey = k
			} else if info.wtRoot != "" {
				p.IssueKey = workspace.ExtractKeyFromPath(info.wtRoot)
			}
		}
	}
}

type luaSlice[T any] []T

func (s *luaSlice[T]) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		*s = nil
		return nil
	}
	var out []T
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return err
	}
	*s = out
	return nil
}

type statusRecord struct {
	State        string `json:"state"`
	App          string `json:"app"`
	EffectiveApp string `json:"effective_app"`
	Title        string `json:"title"`
}

type processInfo struct {
	Name string `json:"name"`
	CWD  string `json:"cwd"`
}

type rawPane struct {
	SessionID    string `json:"session_id"`
	SessionLabel string `json:"session_label"`
	WindowID     string `json:"window_id"`
	WindowLabel  string `json:"window_label"`
	BlockID      string `json:"block_id"`
	BlockLabel   string `json:"block_label"`
	Title        string `json:"title"`
	Status       *struct {
		Records luaSlice[statusRecord] `json:"records"`
	} `json:"status"`
	Process *struct {
		Foreground *processInfo          `json:"foreground"`
		Ancestors  luaSlice[processInfo] `json:"ancestors"`
	} `json:"process"`
}

func ParsePanesJSON(raw []byte, selfBlockID string) ([]Pane, error) {
	var items luaSlice[rawPane]
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("parse rex panes: %w", err)
	}
	panes := make([]Pane, 0, len(items))
	for _, item := range items {
		p := Pane{
			SessionID:    item.SessionID,
			SessionLabel: item.SessionLabel,
			WindowID:     item.WindowID,
			WindowLabel:  item.WindowLabel,
			BlockID:      item.BlockID,
			BlockLabel:   item.BlockLabel,
			Title:        strings.TrimSpace(item.Title),
			State:        StateOpen,
			IsSelf:       selfBlockID != "" && item.BlockID == selfBlockID,
		}
		if item.Process != nil {
			if item.Process.Foreground != nil {
				p.ProcessName = item.Process.Foreground.Name
				p.CWD = item.Process.Foreground.CWD
			}
			if p.CWD == "" {
				for _, anc := range item.Process.Ancestors {
					if anc.CWD != "" {
						p.CWD = anc.CWD
						break
					}
				}
			}
		}
		if item.Status != nil && len(item.Status.Records) > 0 {
			bestRank := -1
			for _, rec := range item.Status.Records {
				st := normalizeAgentState(rec.State)
				rank := stateRank(st)
				if rank >= bestRank {
					bestRank = rank
					p.State = st
					if rec.EffectiveApp != "" {
						p.App = rec.EffectiveApp
					} else if rec.App != "" {
						p.App = rec.App
					}
					if p.Title == "" && rec.Title != "" {
						p.Title = strings.TrimSpace(rec.Title)
					}
				}
			}
		}
		if p.App == "" {
			lowerProc := strings.ToLower(p.ProcessName)
			switch {
			case strings.Contains(lowerProc, "opencode"):
				p.App = "opencode"
			case strings.Contains(lowerProc, "claude"):
				p.App = "claude"
			}
		}
		p.IssueKey = detectPaneIssueKey(p)
		panes = append(panes, p)
	}
	return panes, nil
}

func normalizeAgentState(s string) AgentState {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "working", "running", "busy", "blocked", "needs_input":
		return StateWorking
	case "done", "completed", "finished":
		return StateDone
	case "idle", "waiting":
		return StateIdle
	default:
		return StateOpen
	}
}

func stateRank(s AgentState) int {
	switch s {
	case StateWorking:
		return 3
	case StateDone:
		return 2
	case StateIdle:
		return 1
	default:
		return 0
	}
}

func detectPaneIssueKey(p Pane) string {
	for _, candidate := range []string{p.WindowLabel, p.BlockLabel} {
		if k := workspace.ExtractKeyFromSlug(candidate); k != "" {
			return k
		}
	}
	if p.CWD != "" {
		if k := workspace.ExtractKeyFromPath(p.CWD); k != "" {
			return k
		}
	}
	if keys := workspace.ExtractStrictKeys(p.Title); len(keys) > 0 {
		return keys[0]
	}
	return ""
}

type LaunchMode int

const (
	ModeTab LaunchMode = iota
	ModeSplit
	ModeBackground
)

type LaunchOptions struct {
	SessionLabel string
	WindowLabel  string
	BlockLabel   string
	CWD          string
	Command      []string
	Mode         LaunchMode
}

type LaunchResult struct {
	SessionID string `json:"session_id"`
	WindowID  string `json:"window_id"`
	BlockID   string `json:"block_id"`
}

func (c *Client) Launch(ctx context.Context, opts LaunchOptions) (LaunchResult, error) {
	if len(opts.Command) == 0 {
		return LaunchResult{}, fmt.Errorf("agent command is empty")
	}
	label := opts.BlockLabel
	if label == "" {
		label = opts.WindowLabel
	}

	if opts.Mode == ModeSplit {
		args := []string{"run", "--split=right", "-c", opts.CWD, "--interactive", "--json"}
		if anchor := os.Getenv("REX_BLOCK"); anchor != "" {
			args = append(args, "-b", anchor)
		}
		if label != "" {
			args = append(args, "--label", label)
		}
		args = append(args, "--")
		args = append(args, opts.Command...)
		raw, err := c.run(ctx, args...)
		if err != nil {
			return LaunchResult{}, err
		}
		return parseLaunchResult(raw), nil
	}

	sessionID, err := c.findSessionID(ctx, opts.SessionLabel)
	if err != nil {
		return LaunchResult{}, err
	}

	var res LaunchResult
	if sessionID == "" {
		sessionLabel := opts.SessionLabel
		if sessionLabel == "" {
			sessionLabel = "coda"
		}
		args := []string{"new", sessionLabel, "-c", opts.CWD, "--interactive", "--json"}
		if opts.WindowLabel != "" {
			args = append(args, "--window", opts.WindowLabel)
		}
		args = append(args, "--")
		args = append(args, opts.Command...)
		raw, err := c.run(ctx, args...)
		if err != nil {
			return LaunchResult{}, err
		}
		res = parseLaunchResult(raw)
	} else {
		args := []string{"run", "-s", sessionID, "-c", opts.CWD, "--interactive", "--json"}
		if label != "" {
			args = append(args, "--label", label)
		}
		if opts.Mode == ModeBackground {
			args = append(args, "--focus=false")
		}
		args = append(args, "--")
		args = append(args, opts.Command...)
		raw, err := c.run(ctx, args...)
		if err != nil {
			return LaunchResult{}, err
		}
		res = parseLaunchResult(raw)
		if res.SessionID == "" {
			res.SessionID = sessionID
		}
		if opts.WindowLabel != "" && res.WindowID != "" {
			_, _ = c.run(ctx, "window", "rename", "-s", res.SessionID, res.WindowID, opts.WindowLabel)
		}
	}

	if opts.Mode == ModeTab && res.SessionID != "" {
		_ = c.Focus(ctx, res.SessionID, res.WindowID, res.BlockID)
	}
	return res, nil
}

func (c *Client) findSessionID(ctx context.Context, label string) (string, error) {
	if strings.TrimSpace(label) == "" {
		return "", nil
	}
	raw, err := c.run(ctx, "ls", "--json")
	if err != nil {
		return "", err
	}
	var env struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Label     string `json:"label"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", fmt.Errorf("parse rex ls: %w", err)
	}
	for _, s := range env.Sessions {
		if strings.EqualFold(strings.TrimSpace(s.Label), strings.TrimSpace(label)) {
			return s.SessionID, nil
		}
	}
	return "", nil
}

func parseLaunchResult(raw []byte) LaunchResult {
	var env struct {
		SessionID      string   `json:"session_id"`
		WindowID       string   `json:"window_id"`
		BlockID        string   `json:"block_id"`
		BlockIDs       []string `json:"block_ids"`
		InitialWindows []struct {
			WindowID string   `json:"window_id"`
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return LaunchResult{}
	}
	res := LaunchResult{
		SessionID: env.SessionID,
		WindowID:  env.WindowID,
		BlockID:   env.BlockID,
	}
	if res.BlockID == "" && len(env.BlockIDs) > 0 {
		res.BlockID = env.BlockIDs[0]
	}
	if len(env.InitialWindows) > 0 {
		if res.WindowID == "" {
			res.WindowID = env.InitialWindows[0].WindowID
		}
		if res.BlockID == "" && len(env.InitialWindows[0].BlockIDs) > 0 {
			res.BlockID = env.InitialWindows[0].BlockIDs[0]
		}
	}
	return res
}

func (c *Client) Focus(ctx context.Context, sessionID, windowID, blockID string) error {
	if sessionID != "" && blockID != "" {
		_, _ = c.run(ctx, "focus", "-s", sessionID, blockID)
	}
	if sessionID != "" {
		args := []string{"do", "session.select", "session_id=" + sessionID}
		if windowID != "" {
			args = append(args, "window_id="+windowID)
		}
		if _, err := c.run(ctx, args...); err != nil {
			// Fallback to focus-only error check if no GUI client is attached.
			if blockID != "" {
				_, focusErr := c.run(ctx, "focus", "-s", sessionID, blockID)
				return focusErr
			}
			return err
		}
	}
	return nil
}

func (c *Client) Close(ctx context.Context, sessionID, blockID string) error {
	args := []string{"block", "close"}
	if sessionID != "" {
		args = append(args, "-s", sessionID)
	}
	args = append(args, blockID)
	_, err := c.run(ctx, args...)
	return err
}
