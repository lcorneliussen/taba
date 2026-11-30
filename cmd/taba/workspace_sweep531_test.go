package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func sweep531Git(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = append(sweep531Env(t.TempDir(), os.Getenv("PATH")), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func sweep531File(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

// sweep531Path holds Git and the system tools only, so no terminal
// multiplexer or tool manager of the caller takes part in the sweep.
func sweep531Path(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	return bin + ":/usr/bin:/bin"
}

// sweep531Env is the caller's environment without collection, control-root,
// Git or host variables, so the synthetic workspace alone decides the sweep.
func sweep531Env(home, path string) []string {
	var env []string
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		if strings.HasPrefix(name, "WTC_") || strings.HasPrefix(name, "TABA_") || strings.HasPrefix(name, "GIT_") ||
			strings.HasPrefix(name, "HERDR") || strings.HasPrefix(name, "OPENCLAW") || name == "HOME" || name == "XDG_CONFIG_HOME" ||
			name == "COLLECTION_PORT_BASE" || name == "PATH" {
			continue
		}
		env = append(env, value)
	}
	return append(env, "HOME="+home, "PATH="+path, "WTC_HARNESS_REPO=agent-harness")
}

// A synthetic workspace with two healthy legacy collections, the default
// control root holding a harness folder, another dot-folder and a tools-only
// folder. Returns the workspace root.
func sweep531Workspace(t *testing.T) string {
	t.Helper()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(workspace, "source-agent-harness")
	sweep531File(t, filepath.Join(source, ".harness-repos.yml"), "repos:\n  - name: agent-harness\n    remote: "+source+"\n    default_ref: origin/main\n", 0644)
	sweep531File(t, filepath.Join(source, "collection-AGENTS.md"), "# Fixture\n", 0644)
	sweep531Git(t, "-C", source, "init", "-q", "-b", "main")
	sweep531Git(t, "-C", source, "add", "-A")
	sweep531Git(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
	bare := filepath.Join(workspace, ".bare", "agent-harness.git")
	sweep531Git(t, "init", "-q", "--bare", bare)
	sweep531Git(t, "--git-dir="+bare, "remote", "add", "origin", source)
	sweep531Git(t, "--git-dir="+bare, "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
	for _, name := range []string{"main", "healthy"} {
		sweep531Git(t, "--git-dir="+bare, "worktree", "add", "-q", "--detach", filepath.Join(workspace, name, "harness"), "origin/main")
	}
	sweep531File(t, filepath.Join(workspace, ".config", "harness", "local.env"), "SYNTHETIC=1\n", 0600)
	sweep531File(t, filepath.Join(workspace, ".cache", "harness", "README.md"), "cache\n", 0644)
	sweep531File(t, filepath.Join(workspace, "tools", "harness", "bin", "taba"), "#!/bin/sh\nexit 0\n", 0755)
	return workspace
}

type sweep531Result struct {
	ok     bool
	stdout string
	stderr string
}

// sweep531Rows returns the names a sweep reported a row for.
func sweep531Rows(t *testing.T, command string, stdout string) map[string]bool {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("%s JSON: %v\n%s", command, err, stdout)
	}
	if data, ok := payload["data"].(map[string]any); ok {
		payload = data
	}
	names := map[string]bool{}
	for _, key := range []string{"outcomes", "results", "repos", "unreadable"} {
		rows, _ := payload[key].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			if name, ok := row["collection"].(string); ok {
				names[filepath.Base(name)] = true
			}
		}
	}
	return names
}

// sweep531ExplicitRoot configures a control root inside the workspace under
// an ordinary name, holding a harness folder with a registry of its own.
func sweep531ExplicitRoot(t *testing.T, workspace string) {
	t.Helper()
	control := filepath.Join(workspace, "control")
	sweep531File(t, filepath.Join(control, "harness", ".harness-repos.yml"), "repos: []\n", 0644)
	// The policy file is local to each harness worktree and kept out of status.
	sweep531File(t, filepath.Join(workspace, ".bare", "agent-harness.git", "info", "exclude"), "wtc.toml\n", 0644)
	for _, name := range []string{"main", "healthy"} {
		sweep531File(t, filepath.Join(workspace, name, "harness", "wtc.toml"), "[secrets]\nroot = '"+control+"'\n", 0644)
	}
}

func TestWorkspaceSweepCommandsSkipControlRoot531(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "taba")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, layout := range []string{"default", "explicit"} {
		t.Run(layout, func(t *testing.T) {
			workspace := sweep531Workspace(t)
			reserved := []string{".config", ".cache", ".bare", "tools"}
			if layout == "explicit" {
				sweep531ExplicitRoot(t, workspace)
				reserved = append(reserved, "control")
			}
			sweep531Commands(t, bin, workspace, reserved)
		})
	}
}

func sweep531Commands(t *testing.T, bin, workspace string, reserved []string) {
	t.Helper()
	home, path := t.TempDir(), sweep531Path(t)
	run := func(args ...string) sweep531Result {
		cmd := exec.Command(bin, args...)
		cmd.Dir = filepath.Join(workspace, "main")
		cmd.Env = sweep531Env(home, path)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return sweep531Result{ok: err == nil, stdout: stdout.String(), stderr: stderr.String()}
	}
	sweeps := [][]string{
		{"upgrade", "--rollout", "--dry-run", "--json"},
		{"catch-up", "--all", "--dry-run", "--json"},
		{"env", "setup", "--all", "--dry-run", "--json"},
		{"status", "--all", "--no-fetch", "--json"},
	}

	for _, args := range sweeps {
		command := strings.Join(args[:2], " ")
		result := run(args...)
		if !result.ok {
			t.Fatalf("%s failed on a workspace of current collections:\n%s\n%s", command, result.stdout, result.stderr)
		}
		rows := sweep531Rows(t, command, result.stdout)
		for _, name := range reserved {
			if rows[name] {
				t.Fatalf("%s reported %s:\n%s", command, name, result.stdout)
			}
		}
		if !rows["main"] || !rows["healthy"] {
			t.Fatalf("%s missed a collection %v:\n%s", command, rows, result.stdout)
		}
	}

	// A claimed collection whose harness worktree is broken still surfaces.
	sweep531File(t, filepath.Join(workspace, "broken", "harness", ".git"), "gitdir: "+filepath.Join(workspace, ".bare", "missing.git", "worktrees", "harness")+"\n", 0644)
	for _, args := range sweeps {
		command := strings.Join(args[:2], " ")
		result := run(args...)
		rows := sweep531Rows(t, command, result.stdout)
		if !rows["broken"] {
			t.Fatalf("%s hid the broken collection:\n%s\n%s", command, result.stdout, result.stderr)
		}
		if result.ok {
			t.Fatalf("%s succeeded with a broken collection:\n%s\n%s", command, result.stdout, result.stderr)
		}
		for _, name := range reserved {
			if rows[name] {
				t.Fatalf("%s reported %s:\n%s", command, name, result.stdout)
			}
		}
	}
}
