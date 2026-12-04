package taba

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// sweep531Folders adds the folders a workspace root holds beside its
// collections: a control root carrying a harness folder, another dot-folder,
// and a tools-only folder whose harness directory holds nothing but stubs.
func sweep531Folders(t *testing.T, workspace string) {
	t.Helper()
	fixtureFile(t, filepath.Join(workspace, ".config", "harness", "local.env"), "SYNTHETIC=1\n", 0600)
	fixtureFile(t, filepath.Join(workspace, ".config", "harness", ".harness-repos.yml"), "repos: []\n", 0644)
	fixtureFile(t, filepath.Join(workspace, ".cache", "harness", "README.md"), "cache\n", 0644)
	fixtureFile(t, filepath.Join(workspace, "tools", "harness", "bin", "taba"), "#!/bin/sh\nexit 0\n", 0755)
}

// sweep531Broken adds a claimed collection whose harness worktree is broken:
// its Git link names an administrative directory that no longer exists.
func sweep531Broken(t *testing.T, workspace string) string {
	t.Helper()
	dir := filepath.Join(workspace, "broken")
	fixtureFile(t, filepath.Join(dir, "harness", ".git"), "gitdir: "+filepath.Join(workspace, ".bare", "missing.git", "worktrees", "harness")+"\n", 0644)
	return dir
}

func sweep531Names(dirs []string) []string {
	names := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		names = append(names, filepath.Base(dir))
	}
	sort.Strings(names)
	return names
}

func TestWorkspaceSweepCollectionsSkipsReservedAndUnclaimedFolders531(t *testing.T) {
	workspace := t.TempDir()
	fixtureFile(t, filepath.Join(workspace, ".bare", "harness.git", "HEAD"), "ref: refs/heads/main\n", 0644)
	fixtureFile(t, filepath.Join(workspace, "healthy", "harness", ".harness-repos.yml"), "repos: []\n", 0644)
	fixtureFile(t, filepath.Join(workspace, "described", ".taba", "collection.toml"), "schema_version = 1\n", 0644)
	// A config directory alone claims the folder.
	if err := os.MkdirAll(filepath.Join(workspace, "configured", ".wtc", "config"), 0755); err != nil {
		t.Fatal(err)
	}
	// A collection directory that cannot be read as one still claims it.
	fixtureFile(t, filepath.Join(workspace, "unreadable", ".wtc"), "not a directory\n", 0644)
	for _, name := range []string{"described", "configured", "unreadable"} {
		if err := os.MkdirAll(filepath.Join(workspace, name, "harness"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	fixtureFile(t, filepath.Join(workspace, "plain", "README.md"), "no harness\n", 0644)
	sweep531Folders(t, workspace)
	sweep531Broken(t, workspace)
	// A dot-folder is skipped even when it carries a collection marker.
	fixtureFile(t, filepath.Join(workspace, ".backup", "harness", ".harness-repos.yml"), "repos: []\n", 0644)
	c := &Context{Workspace: workspace, ConfigRoot: filepath.Join(workspace, ".config")}
	dirs, err := c.WorkspaceSweepCollections()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(sweep531Names(dirs), ","), "broken,configured,described,healthy,unreadable"; got != want {
		t.Fatalf("sweep candidates = %s, want %s", got, want)
	}
	// The unfiltered inventory behind tunnel reservation and doctor --all
	// still sees every folder with a harness directory.
	dirs, err = WorkspaceCollections(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(sweep531Names(dirs), ","), ".backup,.cache,.config,broken,configured,described,healthy,tools,unreadable"; got != want {
		t.Fatalf("workspace candidates = %s, want %s", got, want)
	}
}

func sweep531Outcomes(t *testing.T, report CatchUpReport, absent ...string) map[string][]CatchUpRow {
	t.Helper()
	rows := map[string][]CatchUpRow{}
	for _, row := range report.Outcomes {
		rows[row.Collection] = append(rows[row.Collection], row)
	}
	for _, name := range absent {
		if len(rows[name]) != 0 {
			t.Fatalf("sweep reported %s: %+v\n%s", name, rows[name], report.Markdown())
		}
		for _, line := range strings.Split(report.Markdown(), "\n") {
			if strings.HasPrefix(line, "| "+name+" |") {
				t.Fatalf("report has a %s row:\n%s", name, report.Markdown())
			}
		}
	}
	return rows
}

func sweep531Status(t *testing.T, c *Context, absent ...string) StatusSnapshot {
	t.Helper()
	live, _, err := c.StatusLiveSnapshot(true, true)
	if err != nil {
		t.Fatalf("status --all: %v", err)
	}
	local, err := c.StatusLocalSnapshot(true)
	if err != nil {
		t.Fatalf("status --local --all: %v", err)
	}
	for _, snapshot := range []StatusSnapshot{live, local} {
		seen := statusSweepCollections(snapshot)
		for _, row := range snapshot.Unreadable {
			seen[row.Collection] = true
		}
		for _, name := range absent {
			if seen[name] {
				t.Fatalf("status sweep reported %s: repos=%+v unreadable=%+v", name, snapshot.Repos, snapshot.Unreadable)
			}
		}
	}
	return live
}

// The control root, dot-folders and folders that do not claim to be a
// collection are not swept; a claimed collection that cannot be opened still is.
func TestWorkspaceSweepsSkipControlRootAndNonCollections531(t *testing.T) {
	t.Setenv("WTC_CONFIG_ROOT", "")
	t.Setenv("TABA_CONFIG_ROOT", "")
	c := newWorkspaceFixture(t)
	if _, err := c.NewCollection(NewOptions{Slug: "healthy"}); err != nil {
		t.Fatal(err)
	}
	if !sameCanonicalPath(c.ConfigRoot, filepath.Join(c.Workspace, ".config")) {
		t.Fatalf("fixture control root is %s", c.ConfigRoot)
	}
	sweep531Folders(t, c.Workspace)
	absent := []string{".config", ".cache", ".bare", "tools"}

	for _, opt := range []CatchUpOptions{RolloutOptions(true), {All: true, DryRun: true}} {
		report, err := c.CatchUp(opt)
		if err != nil || report.ExitStatus != 0 {
			t.Fatalf("sweep of current collections failed: %v\n%s", err, report.Markdown())
		}
		rows := sweep531Outcomes(t, report, absent...)
		if len(rows["main"]) == 0 || len(rows["healthy"]) == 0 {
			t.Fatalf("real collections missing: %+v", report.Outcomes)
		}
	}
	snapshot := sweep531Status(t, c, absent...)
	if len(snapshot.Unreadable) != 0 || !statusSweepCollections(snapshot)["healthy"] {
		t.Fatalf("status sweep: repos=%+v unreadable=%+v", snapshot.Repos, snapshot.Unreadable)
	}

	// A genuinely broken claimed collection still makes the sweep fail.
	sweep531Broken(t, c.Workspace)
	for _, opt := range []CatchUpOptions{RolloutOptions(true), {All: true, DryRun: true}} {
		report, err := c.CatchUp(opt)
		if err == nil || report.ExitStatus == 0 {
			t.Fatalf("broken collection was hidden: %v\n%s", err, report.Markdown())
		}
		rows := sweep531Outcomes(t, report, absent...)
		if len(rows["broken"]) == 0 || rows["broken"][0].Outcome != "failed" {
			t.Fatalf("broken collection not failed: %+v", rows["broken"])
		}
	}
	snapshot = sweep531Status(t, c, absent...)
	if len(snapshot.Unreadable) != 1 || snapshot.Unreadable[0].Collection != "broken" {
		t.Fatalf("broken collection not reported unreadable: %+v", snapshot.Unreadable)
	}
}

// An explicitly configured control root inside the workspace is not a
// collection, even without a dot and even with a registry in its harness folder.
func TestWorkspaceSweepsSkipExplicitControlRoot531(t *testing.T) {
	t.Setenv("WTC_CONFIG_ROOT", "")
	t.Setenv("TABA_CONFIG_ROOT", "")
	c := newWorkspaceFixture(t)
	if _, err := c.NewCollection(NewOptions{Slug: "healthy"}); err != nil {
		t.Fatal(err)
	}
	workspace := realPath(t, c.Workspace)
	control := filepath.Join(workspace, "control")
	fixtureFile(t, filepath.Join(control, "harness", ".harness-repos.yml"), "repos: []\n", 0644)
	// The policy file is local to each harness worktree and kept out of status.
	fixtureFile(t, filepath.Join(workspace, ".bare", "agent-harness.git", "info", "exclude"), "wtc.toml\n", 0644)
	for _, name := range []string{"main", "healthy"} {
		fixtureFile(t, filepath.Join(workspace, name, "harness", "wtc.toml"), "[secrets]\nroot = '"+control+"'\n", 0644)
		// Point the generated environment at the newly configured root.
		env := filepath.Join(workspace, name, ".env.collection")
		data, err := os.ReadFile(env)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		var lines []string
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if !strings.HasPrefix(line, "WTC_CONFIG_ROOT=") && !strings.HasPrefix(line, "TABA_CONFIG_ROOT=") {
				lines = append(lines, line)
			}
		}
		lines = append(lines, "WTC_CONFIG_ROOT='"+control+"'", "TABA_CONFIG_ROOT='"+control+"'", "")
		fixtureFile(t, env, strings.Join(lines, "\n"), 0644)
	}
	c, err := OpenCollection(filepath.Join(workspace, "main"))
	if err != nil {
		t.Fatal(err)
	}
	if !sameCanonicalPath(c.ConfigRoot, control) {
		t.Fatalf("control root is %s, want %s", c.ConfigRoot, control)
	}
	dirs, err := c.WorkspaceSweepCollections()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sweep531Names(dirs), ","); got != "healthy,main" {
		t.Fatalf("sweep candidates = %s", got)
	}
	for _, opt := range []CatchUpOptions{RolloutOptions(true), {All: true, DryRun: true}} {
		report, err := c.CatchUp(opt)
		if err != nil || report.ExitStatus != 0 {
			t.Fatalf("sweep failed: %v\n%s", err, report.Markdown())
		}
		sweep531Outcomes(t, report, "control")
	}
	sweep531Status(t, c, "control")
}
