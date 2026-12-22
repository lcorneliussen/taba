package ci

import (
	"maps"
	"os"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWorkClaimJobPermissions(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/work-claim.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			Permissions map[string]string `yaml:"permissions"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	job, ok := workflow.Jobs["update"]
	if !ok {
		t.Fatal("missing work claim update job")
	}
	got := job.Permissions
	if got == nil {
		got = workflow.Permissions
	}
	want := map[string]string{"contents": "read", "issues": "write", "pull-requests": "write"}
	if !maps.Equal(got, want) {
		t.Fatalf("work claim update job permissions = %v, want %v", got, want)
	}
}
