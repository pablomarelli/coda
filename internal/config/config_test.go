package config

import (
	"path/filepath"
	"testing"
)

func TestLoadSaveDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load default: %v", err)
	}
	if cfg.WorktreesDir != DefaultWorktreesDir() {
		t.Fatalf("WorktreesDir = %q, want %q", cfg.WorktreesDir, DefaultWorktreesDir())
	}
	if cfg.Linear.APIKeyEnv != "LINEAR_API_KEY" {
		t.Fatalf("Linear.APIKeyEnv = %q", cfg.Linear.APIKeyEnv)
	}

	cfg.Projects["ENG"] = ProjectConfig{
		Repo:       filepath.Join(dir, "repo-a"),
		RexSession: "backend",
		SetupCmd:   "echo ok",
	}
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	pc, ok := reloaded.ProjectFor("eng")
	if !ok || pc.SetupCmd != "echo ok" {
		t.Fatalf("ProjectFor(eng) = (%+v, %v)", pc, ok)
	}
	if key, ok := reloaded.ProjectKeyForRepo(filepath.Join(dir, "repo-a")); !ok || key != "ENG" {
		t.Fatalf("ProjectKeyForRepo = (%q, %v)", key, ok)
	}
}
