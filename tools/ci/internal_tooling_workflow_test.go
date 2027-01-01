package ci

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestInternalToolingWorkflow(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/internal-tooling.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		On map[string]struct {
			Types []string `yaml:"types"`
		} `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				Uses string            `yaml:"uses"`
				Run  string            `yaml:"run"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	event, ok := workflow.On["pull_request"]
	if !ok || len(workflow.On) != 1 {
		t.Fatalf("events = %v, want only pull_request", workflow.On)
	}
	for _, want := range []string{"opened", "reopened", "synchronize", "edited", "labeled", "unlabeled"} {
		if !slices.Contains(event.Types, want) {
			t.Errorf("the check does not run on %s", want)
		}
	}
	want := map[string]string{"contents": "read", "issues": "read", "pull-requests": "read"}
	if !maps.Equal(workflow.Permissions, want) {
		t.Errorf("permissions = %v, want %v", workflow.Permissions, want)
	}
	if strings.Contains(string(data), "secrets.") {
		t.Error("the check must not use secrets")
	}
	checkouts, scripts := 0, []string{}
	for name, job := range workflow.Jobs {
		if job.Permissions != nil {
			t.Errorf("job %s overrides the read-only permissions", name)
		}
		for _, step := range job.Steps {
			if step.Run != "" {
				scripts = append(scripts, step.Run)
			}
			if step.Uses == "" {
				continue
			}
			checkouts++
			if !strings.HasPrefix(step.Uses, "actions/checkout@") ||
				step.With["ref"] != "${{ github.event.repository.default_branch }}" ||
				step.With["fetch-depth"] != "0" ||
				step.With["persist-credentials"] != "false" {
				t.Errorf("job %s: %s with %v; want only a full-history default-branch checkout without credentials", name, step.Uses, step.With)
			}
		}
	}
	if checkouts != 1 {
		t.Errorf("checkouts = %d, want 1", checkouts)
	}
	if len(scripts) != 1 {
		t.Fatalf("run steps = %d, want 1", len(scripts))
	}
	for _, c := range []struct {
		name, report string
		code         int
		warns        bool
	}{
		{"pass", "ok", 0, false},
		{"warning", "warning: synthetic", 0, true},
		{"failure", "error: synthetic", 1, false},
		{"unverifiable", "error: cannot verify: synthetic", 2, false},
	} {
		t.Run(c.name, func(t *testing.T) { runInternalToolingStep(t, scripts[0], c.report, c.code, c.warns) })
	}
}

func runInternalToolingStep(t *testing.T, script, report string, code int, warns bool) {
	dir := t.TempDir()
	calls, summary := filepath.Join(dir, "calls"), filepath.Join(dir, "summary")
	for name, body := range map[string]string{
		"git":     "echo \"git $*\" >> \"$CALLS\"\n",
		"python3": "echo \"python3 $*\" >> \"$CALLS\"\necho \"$REPORT\"\nexit \"$CODE\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-e", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CALLS="+calls, "REPORT="+report, "CODE="+strconv.Itoa(code), "RUNNER_TEMP="+dir,
		"GITHUB_STEP_SUMMARY="+summary, "PR=7", "HEAD_SHA=abc123")
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	if got := cmd.ProcessState.ExitCode(); got != code {
		t.Errorf("exit status = %d, want %d", got, code)
	}
	if !strings.Contains(string(out), report) || strings.Contains(string(out), "::warning ") != warns {
		t.Errorf("output = %q, want the report and a warning annotation: %v", out, warns)
	}
	wantCalls := "git fetch --quiet --no-tags --filter=blob:none origin abc123\n" +
		"python3 -I -B tools/ci/internal_tooling.py --pr 7 --head abc123\n"
	if got, err := os.ReadFile(calls); err != nil || string(got) != wantCalls {
		t.Errorf("calls = %q (%v), want %q", got, err, wantCalls)
	}
	if got, err := os.ReadFile(summary); err != nil || string(got) != "```\n"+report+"\n```\n" {
		t.Errorf("summary = %q (%v)", got, err)
	}
}
