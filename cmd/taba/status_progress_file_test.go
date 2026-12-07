package main

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusJSONWritesItsStepsToTheProgressFile(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "widget")
	for _, args := range [][]string{{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Chdir(repo)
	progress := filepath.Join(t.TempDir(), "progress.jsonl")
	t.Setenv(statusProgressFileEnv, progress)

	stdout, stderr, err := statusCapture(t, "status", "--json")
	if err != nil {
		t.Fatalf("status --json: %v\n%s", err, stderr)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(stdout), &document); err != nil {
		t.Fatalf("stdout is no longer one JSON document: %v\n%s", err, stdout)
	}
	f, err := os.Open(progress)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var messages []string
	for lines := bufio.NewScanner(f); lines.Scan(); {
		var step struct{ Message string }
		if err := json.Unmarshal(lines.Bytes(), &step); err != nil || step.Message == "" {
			t.Fatalf("progress line %q: %v", lines.Text(), err)
		}
		messages = append(messages, step.Message)
	}
	if !strings.Contains(strings.Join(messages, "\n"), "Reading worktrees 1/1") {
		t.Fatalf("collector steps missing from the progress file: %q", messages)
	}
	if strings.Contains(stderr, "Reading worktrees") {
		t.Fatalf("steps also went to stderr: %s", stderr)
	}
}
