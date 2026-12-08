package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/openclaw"
)

func readStatusProgressFile(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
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
	return messages
}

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
	messages := readStatusProgressFile(t, progress)
	if !strings.Contains(strings.Join(messages, "\n"), "Reading worktrees 1/1") {
		t.Fatalf("collector steps missing from the progress file: %q", messages)
	}
	if strings.Contains(stderr, "Reading worktrees") {
		t.Fatalf("steps also went to stderr: %s", stderr)
	}
}

func TestGatewayStatusJSONWritesItsStepsToTheProgressFile(t *testing.T) {
	state := profileGateway(t)
	old := openclaw.BitbucketPullRequest
	t.Cleanup(func() { openclaw.BitbucketPullRequest = old })
	openclaw.BitbucketPullRequest = func(_, _, _, _ string) (*openclaw.PullRequest, *openclaw.ReadRefusal, *openclaw.ReadFreshness) {
		return nil, nil, nil
	}
	progress := filepath.Join(t.TempDir(), "progress.jsonl")
	t.Setenv(statusProgressFileEnv, progress)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	err = gatewayStatus([]string{profileCollection}, nil, true)
	os.Stdout = stdout
	_ = w.Close()
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(out, &document); err != nil || document[profileCollection] == nil {
		t.Fatalf("stdout is no longer one JSON document: %v\n%s", err, out)
	}
	want := []string{"Checking remote refs", "Reading worktrees and pull requests 1/1", "Reading services", "Reading harness and workers"}
	if got := readStatusProgressFile(t, progress); !slices.Equal(got, want) {
		t.Fatalf("steps under %s = %q, want %q", state, got, want)
	}
}
