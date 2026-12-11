package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/tracker"
)

func TestCLILocalWorkflowAndJSON(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := config.Default()
	cfg.Tracker = "local"
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	execCLI := func(stdin string, args ...string) (string, string, error) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--config", cfgPath}, args...)
		err := run(full, &out, &errBuf, strings.NewReader(stdin))
		return out.String(), errBuf.String(), err
	}

	// 1. Add a local ticket with description from stdin.
	out, _, err := execCLI("Line one\nLine two\n", "add", "-p", "ENG", "--desc-file", "-", "--json", "Fix", "cache", "TTL")
	if err != nil {
		t.Fatalf("add failed: %v", err)
	}
	var created tracker.Issue
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("parse add json: %v\n%s", err, out)
	}
	if created.Key != "LOCAL-1" || created.ProjectKey != "ENG" || created.Title != "Fix cache TTL" || !strings.Contains(created.Description, "Line two") {
		t.Fatalf("unexpected created issue: %+v", created)
	}

	// 2. List with project filter and interspersed flags (positional + flags in either order).
	out, _, err = execCLI("", "ls", "--local", "-p", "ENG", "--json")
	if err != nil {
		t.Fatalf("ls failed: %v", err)
	}
	var listed []tracker.Issue
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed) != 1 || listed[0].Key != "LOCAL-1" {
		t.Fatalf("ls = (%+v, %v)\n%s", listed, err, out)
	}

	// 3. Edit title, desc, and project with positional key before flags.
	out, _, err = execCLI("", "edit", "LOCAL-1", "--title", "Fix cache TTL v2", "--desc", "Updated body", "-p", "CODA", "--json")
	if err != nil {
		t.Fatalf("edit failed: %v", err)
	}
	var edited tracker.Issue
	if err := json.Unmarshal([]byte(out), &edited); err != nil || edited.Title != "Fix cache TTL v2" || edited.ProjectKey != "CODA" || edited.Description != "Updated body" {
		t.Fatalf("edit = (%+v, %v)\n%s", edited, err, out)
	}

	// 4. Status transitions: list and move by category.
	out, _, err = execCLI("", "status", "LOCAL-1", "--json")
	if err != nil || !strings.Contains(out, "In Progress") {
		t.Fatalf("status list failed: %v\n%s", err, out)
	}
	out, _, err = execCLI("", "status", "LOCAL-1", "in_progress", "--json")
	if err != nil || !strings.Contains(out, "In Progress") {
		t.Fatalf("status move failed: %v\n%s", err, out)
	}

	// 5. Show returns issue details as JSON.
	out, _, err = execCLI("", "show", "LOCAL-1", "--json")
	if err != nil || !strings.Contains(out, "Updated body") || !strings.Contains(out, "In Progress") {
		t.Fatalf("show failed: %v\n%s", err, out)
	}

	// 6. Config set-project and rm-project.
	if _, _, err := execCLI("", "config", "set-project", "CODA", "--repo", "/tmp/coda", "--session", "coda", "--setup", "go mod download"); err != nil {
		t.Fatalf("config set-project failed: %v", err)
	}
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if pc, ok := reloaded.ProjectFor("CODA"); !ok || pc.SetupCmd != "go mod download" {
		t.Fatalf("project not saved: (%+v, %v)", pc, ok)
	}
	if _, _, err := execCLI("", "config", "rm-project", "CODA"); err != nil {
		t.Fatalf("config rm-project failed: %v", err)
	}

	// 7. Activity log recorded created, edited, transitioned.
	out, _, err = execCLI("", "log", "--json")
	if err != nil || !strings.Contains(out, `"created"`) || !strings.Contains(out, `"transitioned"`) {
		t.Fatalf("log failed: %v\n%s", err, out)
	}

	// 8. Delete local ticket.
	if _, _, err := execCLI("", "rm", "LOCAL-1", "--json"); err != nil {
		t.Fatalf("rm failed: %v", err)
	}
	out, _, err = execCLI("", "ls", "--local", "--json")
	if err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("expected empty list after rm, got (%q, %v)", out, err)
	}
}
