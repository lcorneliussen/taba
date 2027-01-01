package main

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type wfStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	If   string            `yaml:"if"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
	Env  map[string]string `yaml:"env"`
}

type wfJob struct {
	Needs       any               `yaml:"needs"`
	If          string            `yaml:"if"`
	Uses        string            `yaml:"uses"`
	With        map[string]string `yaml:"with"`
	Secrets     any               `yaml:"secrets"`
	Permissions map[string]string `yaml:"permissions"`
	Outputs     map[string]string `yaml:"outputs"`
	Steps       []wfStep          `yaml:"steps"`
}

type wfInput struct {
	Type     string `yaml:"type"`
	Required bool   `yaml:"required"`
	Default  any    `yaml:"default"`
}

type workflow struct {
	On struct {
		Push struct {
			Tags []string `yaml:"tags"`
		} `yaml:"push"`
		WorkflowDispatch struct {
			Inputs map[string]wfInput `yaml:"inputs"`
		} `yaml:"workflow_dispatch"`
		WorkflowCall struct {
			Inputs  map[string]wfInput `yaml:"inputs"`
			Outputs map[string]any     `yaml:"outputs"`
			Secrets map[string]any     `yaml:"secrets"`
		} `yaml:"workflow_call"`
	} `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Jobs        map[string]wfJob  `yaml:"jobs"`
}

func loadWorkflow(t *testing.T, name string) workflow {
	t.Helper()
	data, err := os.ReadFile("../../.github/workflows/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var w workflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return w
}

var (
	pinned     = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$`)
	runsRepo   = regexp.MustCompile(`(^|[\s;&|(])(go|make|npm|node|python3?|bash|sh)\s|\./|tools/`)
	expression = regexp.MustCompile(`\$\{\{`)
)

var releaseWriters = map[string]map[string]map[string]string{
	"release-prepare.yml": {
		"pull-request": {"contents": "write", "pull-requests": "write"},
	},
	"release-publish.yml": {
		"tag":     {"contents": "write"},
		"publish": {"contents": "write", "issues": "read", "pull-requests": "read"},
	},
}

func TestReleaseWorkflowsStartAsDryRunsFromMain(t *testing.T) {
	for name, writers := range releaseWriters {
		w := loadWorkflow(t, name)
		if w.Permissions == nil || len(w.Permissions) != 0 {
			t.Errorf("%s: top-level permissions %v, want {}", name, w.Permissions)
		}
		dry := w.On.WorkflowDispatch.Inputs["dry_run"]
		if dry.Type != "boolean" || dry.Default != true {
			t.Errorf("%s: dry_run input %+v, want a boolean defaulting to true", name, dry)
		}
		first := w.Jobs[firstJob(name)]
		if len(first.Steps) == 0 || !strings.Contains(first.Steps[0].Run, `[ "$REF" = refs/heads/main ]`) {
			t.Errorf("%s: the first job does not start by requiring main", name)
		}
		for job := range writers {
			if !strings.Contains(w.Jobs[job].If, "!inputs.dry_run") {
				t.Errorf("%s: write job %s runs in a dry run: if %q", name, job, w.Jobs[job].If)
			}
		}
	}
}

func firstJob(name string) string {
	if name == "release-prepare.yml" {
		return "plan"
	}
	return "facts"
}

func TestReleaseWorkflowPermissionsAreMinimal(t *testing.T) {
	for name, writers := range releaseWriters {
		w := loadWorkflow(t, name)
		for id, job := range w.Jobs {
			if job.Permissions == nil {
				t.Errorf("%s: job %s has no explicit permissions", name, id)
				continue
			}
			want, writer := writers[id]
			if writer {
				if !maps.Equal(job.Permissions, want) {
					t.Errorf("%s: job %s permissions %v, want %v", name, id, job.Permissions, want)
				}
				continue
			}
			for scope, level := range job.Permissions {
				if level != "read" {
					t.Errorf("%s: read-only job %s has %s: %s", name, id, scope, level)
				}
			}
			if job.Secrets != nil {
				t.Errorf("%s: read-only job %s receives secrets", name, id)
			}
		}
	}
}

func TestReleaseWorkflowScriptsTakeNoExpressions(t *testing.T) {
	for _, name := range []string{"release-prepare.yml", "release-publish.yml", "release.yml", "lifecycle-check.yml"} {
		w := loadWorkflow(t, name)
		for id, job := range w.Jobs {
			for _, s := range job.Steps {
				if expression.MatchString(s.Run) {
					t.Errorf("%s: job %s step %q interpolates an expression into its script; pass it through env", name, id, s.Name)
				}
			}
		}
	}
}

func TestReleaseWriteJobsRunNoRepositoryCode(t *testing.T) {
	for name, writers := range releaseWriters {
		w := loadWorkflow(t, name)
		for id := range writers {
			job := w.Jobs[id]
			if job.Uses != "" {
				if name != "release-publish.yml" || id != "publish" || job.Uses != "./.github/workflows/release.yml" {
					t.Errorf("%s: write job %s calls %s", name, id, job.Uses)
				}
				continue
			}
			for _, s := range job.Steps {
				if runsRepo.MatchString(s.Run) {
					t.Errorf("%s: write job %s step %q runs code: %q", name, id, s.Name, s.Run)
				}
				if s.Uses != "" && !pinned.MatchString(s.Uses) {
					t.Errorf("%s: write job %s uses unpinned %s", name, id, s.Uses)
				}
			}
		}
	}
}

func TestReleaseWorkflowActionsArePinnedAndCheckoutsKeepNoCredentials(t *testing.T) {
	for name, writers := range releaseWriters {
		w := loadWorkflow(t, name)
		for id, job := range w.Jobs {
			for _, s := range job.Steps {
				if s.Uses == "" {
					continue
				}
				if !pinned.MatchString(s.Uses) {
					t.Errorf("%s: job %s uses %s without a full commit pin", name, id, s.Uses)
				}
				if !strings.HasPrefix(s.Uses, "actions/checkout@") {
					continue
				}
				_, writer := writers[id]
				switch creds := s.With["persist-credentials"]; {
				case !writer && creds != "false":
					t.Errorf("%s: read-only job %s keeps checkout credentials", name, id)
				case writer && creds == "true" && s.With["ref"] != "${{ inputs.cutoff }}":
					t.Errorf("%s: write job %s keeps credentials for ref %q", name, id, s.With["ref"])
				}
			}
		}
	}
}

func TestPublishGatesTheTagOnTheLifecycleCheck(t *testing.T) {
	w := loadWorkflow(t, "release-publish.yml")
	lc := w.Jobs["lifecycle"]
	if lc.Uses != "./.github/workflows/lifecycle-check.yml" ||
		lc.With["ref"] != "${{ needs.facts.outputs.sha }}" || lc.With["version"] != "${{ needs.facts.outputs.version }}" {
		t.Errorf("lifecycle job %+v does not check the exact commit and version", lc)
	}
	gate := w.Jobs["gate"]
	if !slices.Equal(needs(gate), []string{"facts", "lifecycle"}) || gate.If != "" {
		t.Errorf("gate needs %v if %q; it must run only after both succeed", gate.Needs, gate.If)
	}
	var gated bool
	for _, s := range gate.Steps {
		if s.Env["LIFECYCLE"] == "${{ needs.lifecycle.outputs.result }}" && s.Env["LIFECYCLE_SHA"] == "${{ needs.lifecycle.outputs.sha }}" &&
			s.Env["LIFECYCLE_VERSION"] == "${{ needs.lifecycle.outputs.version }}" && strings.Contains(s.Run, "-stage gate") {
			gated = true
		}
	}
	if !gated {
		t.Error("the gate does not pass the lifecycle result, commit and version to the check")
	}
	if tag := w.Jobs["tag"]; !slices.Contains(needs(tag), "gate") || !strings.Contains(tag.If, "needs.gate.outputs.action == 'create'") {
		t.Errorf("tag job needs %v if %q", tag.Needs, tag.If)
	}
	pub := w.Jobs["publish"]
	for _, want := range []string{"needs.gate.result == 'success'", "needs.gate.outputs.release == 'publish'", "needs.tag.result == 'success'", "!cancelled()"} {
		if !strings.Contains(pub.If, want) {
			t.Errorf("publish if %q lacks %q", pub.If, want)
		}
	}
	if !strings.Contains(pub.If, "(needs.tag.result == 'skipped' && needs.gate.outputs.action == 'exists')") {
		t.Errorf("publish if %q does not finish a release whose tag already exists", pub.If)
	}
	if pub.With["tag"] != "${{ needs.gate.outputs.tag }}" || pub.With["sha"] != "${{ needs.facts.outputs.sha }}" {
		t.Errorf("publish passes %v, want the gated tag and commit", pub.With)
	}
	if strings.Contains(pub.If, "always()") {
		t.Errorf("publish if %q runs after a failed or cancelled gate", pub.If)
	}
	secrets, ok := pub.Secrets.(map[string]any)
	if !ok || len(secrets) != 1 || secrets["HOMEBREW_TAP_SSH_PRIVATE_KEY"] != "${{ secrets.HOMEBREW_TAP_SSH_PRIVATE_KEY }}" {
		t.Errorf("publish passes secrets %v, want only the tap key", pub.Secrets)
	}
}

func needs(j wfJob) []string {
	switch n := j.Needs.(type) {
	case string:
		return []string{n}
	case []any:
		var out []string
		for _, v := range n {
			out = append(out, v.(string))
		}
		return out
	}
	return nil
}

func TestReleaseWorkflowKeepsTagPushesAndCanBeCalled(t *testing.T) {
	w := loadWorkflow(t, "release.yml")
	if !slices.Equal(w.On.Push.Tags, []string{"v*"}) {
		t.Errorf("push tags %v, want the existing v* trigger", w.On.Push.Tags)
	}
	for _, name := range []string{"tag", "sha"} {
		if in := w.On.WorkflowCall.Inputs[name]; !in.Required || in.Type != "string" {
			t.Errorf("workflow_call %s input %+v", name, in)
		}
	}
	if _, ok := w.On.WorkflowCall.Secrets["HOMEBREW_TAP_SSH_PRIVATE_KEY"]; !ok || len(w.On.WorkflowCall.Secrets) != 1 {
		t.Errorf("workflow_call secrets %v", w.On.WorkflowCall.Secrets)
	}
	job := w.Jobs["release"]
	checkout := job.Steps[1]
	if !strings.HasPrefix(checkout.Uses, "actions/checkout@") || checkout.With["ref"] != "${{ inputs.tag && format('refs/tags/{0}', inputs.tag) || github.ref }}" {
		t.Errorf("release checks out %+v", checkout)
	}
	steps := map[string]wfStep{}
	for _, s := range job.Steps {
		steps[s.Name] = s
	}
	guard := steps["Require a release tag from a trusted caller"]
	if job.Steps[0].Name != guard.Name || !strings.Contains(guard.Run, `[ "$REF" != refs/heads/main ]`) {
		t.Errorf("release does not first require main for a called run: %+v", job.Steps[0])
	}
	head := steps["Check the checkout is the tagged commit"]
	if head.Env["EXPECTED"] != "${{ inputs.sha }}" || !strings.Contains(head.Run, `"$(git rev-parse HEAD)" != "$EXPECTED"`) {
		t.Errorf("release does not compare the checkout with the checked commit: %+v", head)
	}
	existing := steps["Refuse a release that already exists"]
	if existing.If != "${{ inputs.tag }}" || !strings.Contains(existing.Run, `gh release view "$RELEASE_TAG"`) {
		t.Errorf("a called release does not refuse an existing release: %+v", existing)
	}
	for i, s := range job.Steps {
		if strings.HasPrefix(s.Uses, "goreleaser/") && i < 4 {
			t.Errorf("GoReleaser runs before the guards")
		}
	}
	lc := loadWorkflow(t, "lifecycle-check.yml")
	for _, out := range []string{"result", "sha", "version"} {
		if _, ok := lc.On.WorkflowCall.Outputs[out]; !ok {
			t.Errorf("lifecycle check does not return %s to callers", out)
		}
	}
}
