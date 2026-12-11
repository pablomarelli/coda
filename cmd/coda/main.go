package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/pablomarelli/coda/internal/activity"
	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/rex"
	"github.com/pablomarelli/coda/internal/tracker"
	"github.com/pablomarelli/coda/internal/tui"
	"github.com/pablomarelli/coda/internal/workspace"
)

const version = "0.2.0"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr, os.Stdin); err != nil {
		fmt.Fprintf(os.Stderr, "coda: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer, stdin io.Reader) error {
	// Parse global flags before any subcommand.
	fs := flag.NewFlagSet("coda", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", config.DefaultPath(), "path to coda config JSON")
	initConfig := fs.Bool("init-config", false, "create default config file if missing and print its path")
	showVersion := fs.Bool("version", false, "print coda version")
	fs.Usage = func() { printUsage(stderr) }

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	if *showVersion {
		fmt.Fprintln(stdout, "coda", version)
		return nil
	}

	rest := fs.Args()
	if len(rest) > 0 {
		switch rest[0] {
		case "help", "-h", "--help":
			printUsage(stdout)
			return nil
		case "version":
			fmt.Fprintln(stdout, "coda", version)
			return nil
		default:
			return runCLI(*cfgPath, rest[0], rest[1:], stdout, stderr, stdin)
		}
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return fmt.Errorf("load config %s: %w", *cfgPath, err)
	}
	if *initConfig {
		fmt.Fprintln(stdout, *cfgPath)
		return nil
	}

	tr, localStore, actLog, err := buildRuntime(*cfgPath, cfg)
	if err != nil {
		return err
	}

	ws := workspace.NewManager()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	cwd, _ := os.Getwd()
	gitRoot := ws.DetectGitRoot(ctx, cwd)
	cancel()

	model := tui.NewModel(tui.Options{
		Config:     cfg,
		ConfigPath: *cfgPath,
		Tracker:    tr,
		Local:      localStore,
		Rex:        rex.NewClient(),
		Workspace:  ws,
		Activity:   actLog,
		CWDGitRoot: gitRoot,
	})

	prog := tea.NewProgram(model, tea.WithAltScreen())
	_, err = prog.Run()
	return err
}

func buildRuntime(cfgPath string, cfg config.Config) (tracker.Tracker, *tracker.LocalStore, *activity.Log, error) {
	remoteTracker, err := newTracker(cfg)
	if err != nil {
		return nil, nil, nil, err
	}
	localStore := tracker.NewLocalStore(filepath.Join(filepath.Dir(cfgPath), "local-issues.json"))
	actPath := activity.DefaultPath()
	if filepath.Clean(cfgPath) != filepath.Clean(config.DefaultPath()) {
		actPath = filepath.Join(filepath.Dir(cfgPath), "activity.jsonl")
	}
	actLog := activity.NewLog(actPath)
	return tracker.NewMultiTracker(remoteTracker, localStore), localStore, actLog, nil
}

func newTracker(cfg config.Config) (tracker.Tracker, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Tracker)) {
	case "", "jira-twg", "jira":
		return tracker.NewJiraTWG(cfg.StatusNamesFor("in_review")), nil
	case "linear":
		apiKey := strings.TrimSpace(cfg.Linear.APIKey)
		if apiKey == "" {
			envName := cfg.Linear.APIKeyEnv
			if envName == "" {
				envName = "LINEAR_API_KEY"
			}
			apiKey = strings.TrimSpace(os.Getenv(envName))
		}
		return tracker.NewLinear(apiKey, cfg.Linear.Team, cfg.StatusNamesFor("in_review")), nil
	case "local", "none":
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported tracker %q (available: jira-twg, linear, local)", cfg.Tracker)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `coda - drive Rex coding agents from issue-tracker and local tickets

Usage:
  coda [--config PATH]                     Launch interactive TUI
  coda [--config PATH] <command> [args]    Run non-interactive CLI command

Commands:
  ls, list        List remote + local issues (--project, --local, --done, --q, --json)
  show <KEY>      Show full issue details, worktree, PR, and Rex pane (--json)
  add <TITLE>     Create a local ticket (-p PROJECT, -d DESC, --desc-file, --repo, --json)
  edit <KEY>      Update a local ticket (--title, --desc, --desc-file, -p, --repo, --json)
  status <KEY> [TO]  List transitions or move issue to status/category (--json)
  rm <KEY>        Delete a local ticket (--json)
  launch <KEY>    Ensure worktree, write brief, move In Progress, launch agent (--mode, --repo, --json)
  cleanup <KEY>   Close Rex pane(s), remove worktree, mark Done (--json)
  sessions        List live Rex panes (--agents, --session, --json)
  log             Show recent activity log and today's stats (--limit, --json)
  config          Show config or manage project mappings (set-project, rm-project)
  version         Print version
`)
}
