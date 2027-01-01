package ci

import (
	"maps"
	"os"
	"slices"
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
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	event, ok := workflow.On["pull_request_target"]
	if !ok || len(workflow.On) != 1 {
		t.Fatalf("events = %v, want only pull_request_target", workflow.On)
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
	checkouts := 0
	for name, job := range workflow.Jobs {
		if job.Permissions != nil {
			t.Errorf("job %s overrides the read-only permissions", name)
		}
		for _, step := range job.Steps {
			if step.Uses == "" {
				continue
			}
			checkouts++
			if !strings.HasPrefix(step.Uses, "actions/checkout@") ||
				step.With["ref"] != "${{ github.event.repository.default_branch }}" ||
				step.With["persist-credentials"] != "false" {
				t.Errorf("job %s: %s with %v; want only a default-branch checkout without credentials", name, step.Uses, step.With)
			}
		}
	}
	if checkouts != 1 {
		t.Errorf("checkouts = %d, want 1", checkouts)
	}
}
