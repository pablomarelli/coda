package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Tracker      string                   `json:"tracker"`
	Jira         JiraConfig               `json:"jira"`
	Linear       LinearConfig             `json:"linear,omitempty"`
	Agent        AgentConfig              `json:"agent"`
	WorktreesDir string                   `json:"worktrees_dir"`
	ReposDir     string                   `json:"repos_dir,omitempty"`
	Projects     map[string]ProjectConfig `json:"projects"`
}

func (c Config) ReposRoot() string {
	if strings.TrimSpace(c.ReposDir) != "" {
		return strings.TrimSpace(c.ReposDir)
	}
	return "~/projects"
}

type JiraConfig struct {
	JQL         string              `json:"jql"`
	DoneJQL     string              `json:"done_jql"`
	Limit       int                 `json:"limit"`
	StatusNames map[string][]string `json:"status_names"`
}

type LinearConfig struct {
	APIKeyEnv string `json:"api_key_env,omitempty"`
	APIKey    string `json:"api_key,omitempty"`
	Team      string `json:"team,omitempty"`
}

type AgentConfig struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type ProjectConfig struct {
	Repo       string `json:"repo"`
	RexSession string `json:"rex_session,omitempty"`
	BaseBranch string `json:"base_branch,omitempty"`
	SetupCmd   string `json:"setup_cmd,omitempty"`
}

func DataDir() string {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "coda")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "coda-data")
	}
	return filepath.Join(home, ".local", "share", "coda")
}

func DefaultWorktreesDir() string {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "coda", "worktrees")
	}
	return "~/.local/share/coda/worktrees"
}

func Default() Config {
	return Config{
		Tracker: "jira-twg",
		Jira: JiraConfig{
			JQL:     "assignee = currentUser() AND statusCategory != Done ORDER BY updated DESC",
			DoneJQL: "assignee = currentUser() AND statusCategory = Done AND updated >= -14d ORDER BY updated DESC",
			Limit:   50,
			StatusNames: map[string][]string{
				"in_progress": {"In Progress", "Doing"},
				"in_review":   {"Code Review", "In Review", "Review", "QA", "Deployment Ready"},
				"done":        {"Done", "Closed", "Resolved"},
			},
		},
		Linear: LinearConfig{
			APIKeyEnv: "LINEAR_API_KEY",
		},
		Agent: AgentConfig{
			Command: "opencode",
			Args:    []string{"--prompt", "{{prompt}}"},
		},
		WorktreesDir: DefaultWorktreesDir(),
		Projects:     map[string]ProjectConfig{},
	}
}

func DefaultPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "coda", "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "coda.json"
	}
	return filepath.Join(home, ".config", "coda", "config.json")
}

func Load(path string) (Config, error) {
	if path == "" {
		path = DefaultPath()
	}
	cfg := Default()

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if saveErr := Save(path, cfg); saveErr != nil {
			return cfg, saveErr
		}
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}

	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	applyDefaults(&cfg)
	return cfg, nil
}

func Save(path string, cfg Config) error {
	if path == "" {
		path = DefaultPath()
	}
	applyDefaults(&cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func applyDefaults(cfg *Config) {
	def := Default()
	if cfg.Tracker == "" {
		cfg.Tracker = def.Tracker
	}
	if cfg.Jira.JQL == "" {
		cfg.Jira.JQL = def.Jira.JQL
	}
	if cfg.Jira.DoneJQL == "" {
		cfg.Jira.DoneJQL = def.Jira.DoneJQL
	}
	if cfg.Jira.Limit <= 0 {
		cfg.Jira.Limit = def.Jira.Limit
	}
	if cfg.Jira.StatusNames == nil {
		cfg.Jira.StatusNames = def.Jira.StatusNames
	} else {
		for k, v := range def.Jira.StatusNames {
			if len(cfg.Jira.StatusNames[k]) == 0 {
				cfg.Jira.StatusNames[k] = v
			}
		}
	}
	if cfg.Agent.Command == "" {
		cfg.Agent.Command = def.Agent.Command
		if len(cfg.Agent.Args) == 0 {
			cfg.Agent.Args = def.Agent.Args
		}
	}
	if cfg.Linear.APIKeyEnv == "" {
		cfg.Linear.APIKeyEnv = def.Linear.APIKeyEnv
	}
	if cfg.WorktreesDir == "" {
		cfg.WorktreesDir = def.WorktreesDir
	}
	if cfg.Projects == nil {
		cfg.Projects = map[string]ProjectConfig{}
	}
}

func (c Config) ProjectKeyForRepo(repoPath string) (string, bool) {
	target := filepath.Clean(ExpandPath(strings.TrimSpace(repoPath)))
	if target == "" {
		return "", false
	}
	for k, pc := range c.Projects {
		if filepath.Clean(ExpandPath(strings.TrimSpace(pc.Repo))) == target {
			return k, true
		}
	}
	return "", false
}

func (c Config) ProjectFor(key string) (ProjectConfig, bool) {
	if pc, ok := c.Projects[key]; ok {
		return pc, true
	}
	upper := strings.ToUpper(key)
	for k, v := range c.Projects {
		if strings.ToUpper(k) == upper {
			return v, true
		}
	}
	return ProjectConfig{}, false
}

func (c Config) StatusNamesFor(category string) []string {
	if names := c.Jira.StatusNames[category]; len(names) > 0 {
		return names
	}
	return Default().Jira.StatusNames[category]
}

func ExpandPath(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
