package main

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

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
	"release-merge.yml": {
		"merge": {"contents": "write", "pull-requests": "write"},
	},
	"release-publish.yml": {
		"tag":     {"contents": "write"},
		"publish": {"contents": "write", "issues": "read", "pull-requests": "read"},
	},
	"release-update.yml": {
		"apply": {"contents": "read", "issues": "write", "pull-requests": "read"},
	},
	"release-pulls.yml": {
		"apply": {"contents": "read", "issues": "read", "pull-requests": "write"},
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
	if name == "release-publish.yml" {
		return "facts"
	}
	return "plan"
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
			if job.Secrets != nil && (name != "release-publish.yml" || id != "ci" || !reflect.DeepEqual(job.Secrets, map[string]any{"OPENAI_API_KEY": "${{ secrets.OPENAI_API_KEY }}"})) {
				t.Errorf("%s: read-only job %s receives secrets %v", name, id, job.Secrets)
			}
		}
	}
}

func TestReleaseWorkflowScriptsTakeNoExpressions(t *testing.T) {
	for _, name := range []string{"release-prepare.yml", "release-merge.yml", "release-publish.yml", "release-update.yml", "release-pulls.yml", "pr-milestones.yml", "release.yml", "release-authorize.yml", "lifecycle-check.yml"} {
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

var runsTriage = map[string]bool{"release-update.yml": true, "release-pulls.yml": true}

func TestReleaseWriteJobsRunNoRepositoryCode(t *testing.T) {
	for name, writers := range releaseWriters {
		if runsTriage[name] {
			continue
		}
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
				case runsTriage[name] && creds != "false":
					t.Errorf("%s: job %s keeps checkout credentials", name, id)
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
	if !slices.Equal(needs(gate), []string{"facts", "lifecycle", "ci"}) || gate.If != "" {
		t.Errorf("gate needs %v if %q; it must run only after all three succeed", gate.Needs, gate.If)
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
	checkout := job.Steps[2]
	if !strings.HasPrefix(checkout.Uses, "actions/checkout@") || checkout.With["ref"] != "${{ inputs.tag && format('refs/tags/{0}', inputs.tag) || github.ref }}" {
		t.Errorf("release checks out %+v", checkout)
	}
	steps := map[string]wfStep{}
	for _, s := range job.Steps {
		steps[s.Name] = s
	}
	guard := steps["Require a release tag from a trusted caller"]
	if job.Steps[1].Name != guard.Name || !strings.Contains(guard.Run, `[ "$REF" != refs/heads/main ]`) {
		t.Errorf("release does not require main for a called run right after the owner: %+v", job.Steps[1])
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
		if strings.HasPrefix(s.Uses, "goreleaser/") && i < 5 {
			t.Errorf("GoReleaser runs before the guards")
		}
	}
	if got := steps["Release aftermath, dry run (#712)"].If; got != "${{ !inputs.tag && !contains(github.ref_name, '-') }}" {
		t.Errorf("aftermath runs if %q; a called release gets the issue plan of the publish workflow instead", got)
	}
	lc := loadWorkflow(t, "lifecycle-check.yml")
	for _, out := range []string{"result", "sha", "version"} {
		if _, ok := lc.On.WorkflowCall.Outputs[out]; !ok {
			t.Errorf("lifecycle check does not return %s to callers", out)
		}
	}
}

var ownerGated = map[string]map[string]string{
	"release-prepare.yml": {"dispatch": "release-prepare.yml"},
	"release-merge.yml":   {"dispatch": "release-merge.yml"},
	"release-publish.yml": {"dispatch": "release-publish.yml"},
	"release-update.yml":  {"dispatch": "release-update.yml"},
	"release-pulls.yml":   {"dispatch": "release-pulls.yml"},
	"release.yml":         {"dispatch": "release-publish.yml", "push": "release.yml"},
}

func TestReleaseWorkflowsRunNothingBeforeTheOwnerGate(t *testing.T) {
	for name, with := range ownerGated {
		w := loadWorkflow(t, name)
		if len(w.Permissions) != 0 {
			t.Errorf("%s: top-level permissions %v, want {}", name, w.Permissions)
		}
		gate, ok := w.Jobs["authorize"]
		if !ok || gate.Uses != "./.github/workflows/release-authorize.yml" || !maps.Equal(gate.With, with) ||
			gate.Permissions == nil || len(gate.Permissions) != 0 || gate.Needs != nil || gate.If != "" || gate.Secrets != nil {
			t.Errorf("%s: authorize job %+v, want the owner gate with %v and no permissions", name, gate, with)
		}
		for id := range w.Jobs {
			if id != "authorize" && !needsTransitively(w, id, "authorize", nil) {
				t.Errorf("%s: job %s can run without the owner gate", name, id)
			}
		}
	}
	a := loadWorkflow(t, "release-authorize.yml")
	owner := a.Jobs["owner"]
	if len(a.Permissions) != 0 || len(a.Jobs) != 1 || owner.Permissions == nil || len(owner.Permissions) != 0 || len(owner.Steps) != 1 || owner.Steps[0].Uses != "" {
		t.Errorf("the owner gate has permissions, more jobs or steps, or uses an action: %+v", a)
	}
}

func needsTransitively(w workflow, id, target string, seen map[string]bool) bool {
	if seen == nil {
		seen = map[string]bool{}
	}
	if seen[id] {
		return false
	}
	seen[id] = true
	for _, n := range needs(w.Jobs[id]) {
		if n == target || needsTransitively(w, n, target, seen) {
			return true
		}
	}
	return false
}

func triggers(t *testing.T, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile("../../.github/workflows/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return raw.On
}

func TestPrivilegedReleaseWorkflowsHaveNoForkPullRequestOrCommentTriggers(t *testing.T) {
	for name, want := range map[string][]string{
		"release-prepare.yml":   {"workflow_dispatch"},
		"release-merge.yml":     {"workflow_dispatch"},
		"release-publish.yml":   {"workflow_dispatch"},
		"release-update.yml":    {"workflow_dispatch"},
		"release-pulls.yml":     {"workflow_dispatch"},
		"release.yml":           {"push", "workflow_call"},
		"release-authorize.yml": {"workflow_call"},
	} {
		on := triggers(t, name)
		got := slices.Collect(maps.Keys(on))
		sort.Strings(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: triggers %v, want %v", name, got, want)
		}
	}
	push, _ := triggers(t, "release.yml")["push"].(map[string]any)
	if len(push) != 1 || !reflect.DeepEqual(push["tags"], []any{"v*"}) {
		t.Errorf("release.yml push trigger %v, want only v* tags", push)
	}
}

var ownerContext = map[string]string{
	"REPOSITORY": "lcorneliussen/taba", "REPOSITORY_ID": "1395108646", "OWNER": "lcorneliussen", "OWNER_ID": "124608",
	"ACTOR": "lcorneliussen", "ACTOR_ID": "124608", "TRIGGERING_ACTOR": "lcorneliussen",
	"EVENT": "workflow_dispatch", "REF": "refs/heads/main",
	"WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/release-publish.yml@refs/heads/main",
	"DISPATCH":     "release-publish.yml", "PUSH": "",
}

func stepScript(t *testing.T, name, job, step string) wfStep {
	t.Helper()
	for _, s := range loadWorkflow(t, name).Jobs[job].Steps {
		if s.Name == step {
			return s
		}
	}
	t.Fatalf("%s: job %s has no step %q", name, job, step)
	return wfStep{}
}

func runScript(t *testing.T, script string, env map[string]string, path string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", script)
	cmd.Env = []string{"PATH=" + path}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestOwnerGateAllowsOnlyTheOwnerOnCanonicalMainOrAnOwnerTagPush(t *testing.T) {
	step := stepScript(t, "release-authorize.yml", "owner", "Require the repository owner on the canonical repository")
	for key, expr := range map[string]string{
		"REPOSITORY": "github.repository", "REPOSITORY_ID": "github.repository_id", "OWNER": "github.repository_owner",
		"OWNER_ID": "github.repository_owner_id", "ACTOR": "github.actor", "ACTOR_ID": "github.actor_id",
		"TRIGGERING_ACTOR": "github.triggering_actor", "EVENT": "github.event_name", "REF": "github.ref",
		"WORKFLOW_REF": "github.workflow_ref", "DISPATCH": "inputs.dispatch", "PUSH": "inputs.push",
	} {
		if step.Env[key] != "${{ "+expr+" }}" {
			t.Errorf("%s is %q, want %s", key, step.Env[key], expr)
		}
	}
	tagPush := map[string]string{"EVENT": "push", "REF": "refs/tags/v0.2.12-rc.9", "PUSH": "release.yml",
		"WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/release.yml@refs/tags/v0.2.12-rc.9"}
	for name, tc := range map[string]struct {
		change  map[string]string
		wantErr string
	}{
		"owner dispatches on main":      {nil, ""},
		"owner reruns":                  {map[string]string{"TRIGGERING_ACTOR": "lcorneliussen"}, ""},
		"owner pushes a release tag":    {tagPush, ""},
		"another writer dispatches":     {map[string]string{"ACTOR": "writer", "ACTOR_ID": "77"}, "Only the repository owner may start"},
		"another id with the login":     {map[string]string{"ACTOR_ID": "77"}, "Only the repository owner may start"},
		"another writer reruns":         {map[string]string{"TRIGGERING_ACTOR": "writer"}, "may rerun"},
		"owner reruns another's run":    {map[string]string{"ACTOR": "writer", "ACTOR_ID": "77"}, "Only the repository owner may start"},
		"bot":                           {map[string]string{"ACTOR": "github-actions[bot]", "ACTOR_ID": "41898282", "TRIGGERING_ACTOR": "github-actions[bot]"}, "Only the repository owner may start"},
		"repository name only":          {map[string]string{"REPOSITORY": "lcorneliussen/other"}, "canonical repository"},
		"owner login only":              {map[string]string{"OWNER": "someone", "ACTOR": "someone", "TRIGGERING_ACTOR": "someone"}, "canonical repository"},
		"owner id only":                 {map[string]string{"OWNER_ID": "77", "ACTOR_ID": "77"}, "canonical repository"},
		"actor login only":              {map[string]string{"ACTOR": "writer"}, "Only the repository owner may start"},
		"fork":                          {map[string]string{"REPOSITORY": "someone/taba", "OWNER": "someone", "OWNER_ID": "9", "ACTOR": "someone", "ACTOR_ID": "9", "TRIGGERING_ACTOR": "someone"}, "canonical repository"},
		"recreated repository":          {map[string]string{"REPOSITORY_ID": "1"}, "canonical repository"},
		"branch":                        {map[string]string{"REF": "refs/heads/topic", "WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/release-publish.yml@refs/heads/topic"}, "by hand from main"},
		"main with another file":        {map[string]string{"WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/other.yml@refs/heads/main"}, "by hand from main"},
		"main ref from a branch file":   {map[string]string{"WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/release-publish.yml@refs/heads/topic"}, "by hand from main"},
		"pull request":                  {map[string]string{"EVENT": "pull_request", "REF": "refs/pull/1/merge"}, "do not run on pull_request"},
		"pull request target":           {map[string]string{"EVENT": "pull_request_target"}, "do not run on pull_request_target"},
		"comment":                       {map[string]string{"EVENT": "issue_comment"}, "do not run on issue_comment"},
		"workflow run":                  {map[string]string{"EVENT": "workflow_run"}, "do not run on workflow_run"},
		"tag push without a push input": {map[string]string{"EVENT": "push", "REF": "refs/tags/v0.2.12-rc.9", "WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/release.yml@refs/tags/v0.2.12-rc.9"}, "Only a pushed release tag"},
		"branch push":                   {merged(tagPush, map[string]string{"REF": "refs/heads/main", "WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/release.yml@refs/heads/main"}), "Only a pushed release tag"},
		"other tag":                     {merged(tagPush, map[string]string{"REF": "refs/tags/nightly", "WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/release.yml@refs/tags/nightly"}), "Only a pushed release tag"},
		"tag push of another workflow":  {merged(tagPush, map[string]string{"WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/other.yml@refs/tags/v0.2.12-rc.9"}), "Only a pushed release tag"},
		"tag pushed by another writer":  {merged(tagPush, map[string]string{"ACTOR": "writer", "ACTOR_ID": "77", "TRIGGERING_ACTOR": "writer"}), "Only the repository owner may start"},
		"tag push rerun by a writer":    {merged(tagPush, map[string]string{"TRIGGERING_ACTOR": "writer"}), "may rerun"},
		"unexpected dispatch input":     {map[string]string{"DISPATCH": "../x.yml", "WORKFLOW_REF": "lcorneliussen/taba/.github/workflows/../x.yml@refs/heads/main"}, "by hand from main"},
	} {
		out, err := runScript(t, step.Run, merged(ownerContext, tc.change), os.Getenv("PATH"))
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(out, "::error::") || !strings.Contains(out, tc.wantErr)) {
			t.Errorf("%s: %v %s, want %q", name, err, out, tc.wantErr)
		}
	}
}

func merged(base map[string]string, change map[string]string) map[string]string {
	out := maps.Clone(base)
	maps.Copy(out, change)
	return out
}

const stubMergeGH = `#!/usr/bin/env bash
echo "$*" >> "$GH_LOG"
case "$*" in
  "api repos/example-owner/example-repo/pulls/901 --jq if .merged"*) [ "$GH_PR_STATE" != fail ] || exit 1; echo "$GH_PR_STATE" ;;
  "api repos/example-owner/example-repo/pulls/901 "*) echo "$GH_PR" ;;
  "api repos/example-owner/example-repo/issues/comments/7001 "*) [ "$GH_CLAIM" != fail ] || exit 1; echo "$GH_CLAIM" ;;
  "api repos/example-owner/example-repo/git/ref/heads/main "*) echo "$GH_TIP" ;;
  "api --method PUT repos/example-owner/example-repo/pulls/901/merge "*) [ -z "$GH_PUT_FAILS" ] || exit 1; echo "$GH_MERGED" ;;
  "api repos/example-owner/example-repo/commits/"*" --jq .commit.message")
    echo x >> "$GH_LOG.message"
    if [ "$(wc -l < "$GH_LOG.message")" -le "${GH_MESSAGE_FAILS:-0}" ]; then echo "Release-merge-run: 4242"; exit 1; fi
    echo "$GH_MESSAGE" ;;
  "api repos/example-owner/example-repo/commits/"*)
    echo x >> "$GH_LOG.parents"
    [ "$(wc -l < "$GH_LOG.parents")" -gt "${GH_PARENTS_FAILS:-0}" ] || exit 1
    echo "$GH_PARENTS" ;;
  *) echo "unexpected gh $*" >&2; exit 2 ;;
esac
`

func TestMergeJobMergesOnlyThePlannedCommitWhileMainIsAtTheBase(t *testing.T) {
	step := stepScript(t, "release-merge.yml", "merge", "Merge the reviewed commit while main is at the planned base")
	for key, expr := range map[string]string{"VERSION": "inputs.version", "HEAD_SHA": "inputs.head", "NUMBER": "needs.plan.outputs.number", "BASE": "needs.plan.outputs.base",
		"UPDATED": "needs.plan.outputs.updated", "LEASE": "inputs.lease", "OWNER_ID": "github.repository_owner_id", "CLAIM_COMMENT": "needs.plan.outputs.claim_comment",
		"CLAIM_REVISION": "needs.plan.outputs.claim_revision", "CLAIM_EXPIRES": "needs.plan.outputs.claim_expires"} {
		if step.Env[key] != "${{ "+expr+" }}" {
			t.Errorf("%s is %q, want %s", key, step.Env[key], expr)
		}
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stubMergeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	head, base, merge := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	const updated, ready = "2026-12-01T11:00:00Z", "false 2026-12-01T11:00:00Z "
	expires := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
	soon := time.Now().UTC().Add(30 * time.Second).Format(time.RFC3339)
	record := func(format string, args ...any) string {
		return "https://api.github.com/repos/" + repo + "/issues/901 41898282 " + fmt.Sprintf(format, args...)
	}
	const claimText = "%s: session-%s. <!-- work-claim:v1 actor=%s revision=%s --> State: %s. Expires: %s"
	env := map[string]string{"VERSION": "0.2.12-rc.9", "HEAD_SHA": head, "NUMBER": "901", "BASE": base,
		"UPDATED": updated, "LEASE": leaseID, "OWNER_ID": ownerAccount, "CLAIM_COMMENT": "7001", "CLAIM_REVISION": "6002", "CLAIM_EXPIRES": expires,
		"GH_CLAIM":          record(claimText, "Edit", leaseID, ownerAccount, "6002", "claimed", expires),
		"GITHUB_REPOSITORY": repo, "GITHUB_REPOSITORY_OWNER": "example-owner", "GITHUB_RUN_ID": "4242",
		"GH_PR":  ready + "open release/0.2.12-rc.9 " + head + " " + repo + " main " + repo,
		"GH_TIP": base, "GH_MERGED": merge, "GH_PARENTS": base + " " + head}
	for name, tc := range map[string]struct {
		change  map[string]string
		wantErr string
		merges  bool
	}{
		"planned":               {nil, "", true},
		"head moved":            {map[string]string{"GH_PR": ready + "open release/0.2.12-rc.9 " + base + " " + repo + " main " + repo}, "no longer the planned", false},
		"closed":                {map[string]string{"GH_PR": ready + "closed release/0.2.12-rc.9 " + head + " " + repo + " main " + repo}, "no longer the planned", false},
		"other branch":          {map[string]string{"GH_PR": ready + "open topic " + head + " " + repo + " main " + repo}, "no longer the planned", false},
		"fork":                  {map[string]string{"GH_PR": ready + "open release/0.2.12-rc.9 " + head + " someone/fork main " + repo}, "no longer the planned", false},
		"became a draft":        {map[string]string{"GH_PR": "true " + updated + " open release/0.2.12-rc.9 " + head + " " + repo + " main " + repo}, "is a draft", false},
		"draft state unknown":   {map[string]string{"GH_PR": "null " + updated + " open release/0.2.12-rc.9 " + head + " " + repo + " main " + repo}, "is a draft", false},
		"changed after plan":    {map[string]string{"GH_PR": "false 2026-12-01T11:00:01Z open release/0.2.12-rc.9 " + head + " " + repo + " main " + repo}, "after the plan read it", false},
		"no lease":              {map[string]string{"LEASE": ""}, "needs the lease", false},
		"lease not an ID":       {map[string]string{"LEASE": "6001 x"}, "needs the lease", false},
		"no claim in the plan":  {map[string]string{"CLAIM_COMMENT": "", "CLAIM_REVISION": "", "CLAIM_EXPIRES": ""}, "needs the lease", false},
		"no expiry in the plan": {map[string]string{"CLAIM_EXPIRES": ""}, "Unexpected time", false},
		"no update time":        {map[string]string{"UPDATED": ""}, "Unexpected time", false},
		"claim released":        {map[string]string{"GH_CLAIM": record(claimText, "Edit", leaseID, ownerAccount, "6003", "released", expires)}, "changed after the plan", false},
		"claim renewed":         {map[string]string{"GH_CLAIM": record(claimText, "Edit", leaseID, ownerAccount, "6003", "claimed", expires)}, "changed after the plan", false},
		"claim taken over":      {map[string]string{"GH_CLAIM": record(claimText, "Edit", "6003", "78", "6003", "claimed", expires)}, "changed after the plan", false},
		"claim is no edit":      {map[string]string{"GH_CLAIM": record(claimText, "Claim", leaseID, ownerAccount, "6002", "claimed", expires)}, "changed after the plan", false},
		"claim by another user": {map[string]string{"GH_CLAIM": strings.Replace(record(claimText, "Edit", leaseID, ownerAccount, "6002", "claimed", expires), " 41898282 ", " 77 ", 1)}, "changed after the plan", false},
		"claim on another item": {map[string]string{"GH_CLAIM": strings.Replace(record(claimText, "Edit", leaseID, ownerAccount, "6002", "claimed", expires), "/901 ", "/902 ", 1)}, "changed after the plan", false},
		"claim unreadable":      {map[string]string{"GH_CLAIM": "fail"}, "", false},
		"claim expired":         {map[string]string{"CLAIM_EXPIRES": updated, "GH_CLAIM": record(claimText, "Edit", leaseID, ownerAccount, "6002", "claimed", updated)}, "reservation ends at", false},
		"claim ends too soon":   {map[string]string{"CLAIM_EXPIRES": soon, "GH_CLAIM": record(claimText, "Edit", leaseID, ownerAccount, "6002", "claimed", soon)}, "reservation ends at", false},
		"main moved":            {map[string]string{"GH_TIP": merge}, "main moved", false},
		"merged on another tip": {map[string]string{"GH_PARENTS": merge + " " + head}, "publish will refuse it", true},
		"no merge commit":       {map[string]string{"GH_MERGED": ""}, "returned no commit", true},
		"response lost":         {map[string]string{"GH_PUT_FAILS": "1", "GH_PR_STATE": "merged " + merge, "GH_MESSAGE": "Merge pull request #901\n\nRelease notes for 0.2.12-rc.9\n\nRelease-merge-run: 4242"}, "", true},
		"merged by another run": {map[string]string{"GH_PUT_FAILS": "1", "GH_PR_STATE": "merged " + merge, "GH_MESSAGE": "Merge\n\nRelease-merge-run: 7"}, "not by this run", true},
		"not merged":            {map[string]string{"GH_PUT_FAILS": "1", "GH_PR_STATE": "open"}, "Nothing was merged; start the release merge again", true},
		"message read retried":  {map[string]string{"GH_PUT_FAILS": "1", "GH_PR_STATE": "merged " + merge, "GH_MESSAGE_FAILS": "1", "GH_MESSAGE": "Merge\n\nRelease-merge-run: 4242"}, "", true},
		"message unreadable":    {map[string]string{"GH_PUT_FAILS": "1", "GH_PR_STATE": "merged " + merge, "GH_MESSAGE_FAILS": "3", "GH_MESSAGE": "Merge\n\nRelease-merge-run: 4242"}, "Could not tell whether", true},
		"state unreadable":      {map[string]string{"GH_PUT_FAILS": "1", "GH_PR_STATE": "fail"}, "Could not tell whether", true},
		"parents read retried":  {map[string]string{"GH_PARENTS_FAILS": "1"}, "", true},
		"parents unreadable":    {map[string]string{"GH_PARENTS_FAILS": "3"}, "publish will refuse it", true},
		"bad number":            {map[string]string{"NUMBER": "901;x"}, "Unexpected pull request number", false},
		"short base":            {map[string]string{"BASE": base[:12]}, "Unexpected object name", false},
		"bad version":           {map[string]string{"VERSION": "0.2.12-beta"}, "Unexpected version", false},
	} {
		log := filepath.Join(t.TempDir(), "gh.log")
		out, err := runScript(t, strings.ReplaceAll(step.Run, "sleep 5", "true"), merged(merged(env, tc.change), map[string]string{"GH_LOG": log, "GITHUB_STEP_SUMMARY": filepath.Join(t.TempDir(), "summary")}), bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		calls, _ := os.ReadFile(log)
		if refused := tc.wantErr != "" || !tc.merges; refused != (err != nil) || !strings.Contains(out, tc.wantErr) {
			t.Errorf("%s: %v %s, want %q", name, err, out, tc.wantErr)
		}
		put := strings.Contains(string(calls), "--method PUT")
		if put != tc.merges {
			t.Errorf("%s: merged %v, want %v:\n%s", name, put, tc.merges, calls)
		}
		if put && !strings.Contains(string(calls), "-f sha="+head+" ") || put && !strings.Contains(string(calls), "-f merge_method=merge") {
			t.Errorf("%s: merge call does not pin the head or use a merge commit:\n%s", name, calls)
		}
		if put && !strings.Contains(string(calls), "commit_message=Release notes for 0.2.12-rc.9\n\nRelease-merge-run: 4242 ") {
			t.Errorf("%s: merge message does not name this run:\n%s", name, calls)
		}
	}
	w := loadWorkflow(t, "release-merge.yml")
	if job := w.Jobs["merge"]; !slices.Equal(needs(job), []string{"plan"}) || job.If != "${{ !inputs.dry_run && needs.plan.outputs.action == 'merge' }}" {
		t.Errorf("merge job needs %v if %q", job.Needs, job.If)
	}
}

func TestReleaseMergePlansWithTheLeaseOfTheOwnerAndPassesItOn(t *testing.T) {
	w := loadWorkflow(t, "release-merge.yml")
	lease := w.On.WorkflowDispatch.Inputs["lease"]
	if lease.Type != "string" || lease.Required || lease.Default != "" {
		t.Errorf("lease input %+v, want an optional string without a default lease", lease)
	}
	plan := stepScript(t, "release-merge.yml", "plan", "Plan")
	for key, expr := range map[string]string{"LEASE": "inputs.lease", "OWNER_ID": "github.repository_owner_id", "LIVE": "!inputs.dry_run"} {
		if plan.Env[key] != "${{ "+expr+" }}" {
			t.Errorf("plan %s is %q, want %s", key, plan.Env[key], expr)
		}
	}
	if !strings.Contains(plan.Run, `-lease "$LEASE" -owner-id "$OWNER_ID" -live="$LIVE"`) {
		t.Errorf("the plan does not check the lease:\n%s", plan.Run)
	}
	for out, field := range map[string]string{"updated": ".pull_request_updated", "claim_comment": ".claim.comment", "claim_revision": ".claim.revision", "claim_expires": ".claim.expires"} {
		if w.Jobs["plan"].Outputs[out] != "${{ steps.plan.outputs."+out+" }}" || !strings.Contains(plan.Run, `echo "`+out+`=$(jq -r '`+field+` // ""'`) {
			t.Errorf("the plan does not pass %s on", out)
		}
	}
	guard := w.Jobs["plan"].Steps[0]
	env := map[string]string{"REF": "refs/heads/main", "VERSION": "0.2.12-rc.9", "HEAD_SHA": strings.Repeat("a", 40)}
	for lease, ok := range map[string]bool{"": true, leaseID: true, "0": false, "6001 6002": false, "$(id)": false, "12345678901234567890": false} {
		if out, err := runScript(t, guard.Run, merged(env, map[string]string{"LEASE": lease}), os.Getenv("PATH")); (err == nil) != ok {
			t.Errorf("lease %q: %v %s", lease, err, out)
		}
	}
}

func TestReleaseMergeRunNameTiesTheRunToTheReviewedCommit(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/release-merge.yml")
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		RunName string `yaml:"run-name"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil || raw.RunName != "Release merge ${{ inputs.version }} at ${{ inputs.head }}" {
		t.Errorf("run-name %q, %v; publish matches it as the display title", raw.RunName, err)
	}
}

func TestPublishRunsCIAtTheExactCommit(t *testing.T) {
	w := loadWorkflow(t, "release-publish.yml")
	ci := w.Jobs["ci"]
	if ci.Uses != "./.github/workflows/ci.yml" || !maps.Equal(ci.With, map[string]string{"ref": "${{ needs.facts.outputs.sha }}"}) ||
		!maps.Equal(ci.Permissions, map[string]string{"contents": "read"}) || !slices.Equal(needs(ci), []string{"facts"}) {
		t.Errorf("ci job %+v does not test the exact commit read-only", ci)
	}
	gate := w.Jobs["gate"]
	if !slices.Equal(needs(gate), []string{"facts", "lifecycle", "ci"}) {
		t.Errorf("gate needs %v", gate.Needs)
	}
	var passed bool
	for _, s := range gate.Steps {
		if s.Env["CI"] == "${{ needs.ci.result }}" && strings.Contains(s.Run, `-ci "$CI"`) {
			passed = true
		}
	}
	if !passed {
		t.Error("the gate does not pass the CI result to the check")
	}
	c := loadWorkflow(t, "ci.yml")
	if in := c.On.WorkflowCall.Inputs["ref"]; !in.Required || in.Type != "string" {
		t.Errorf("ci.yml workflow_call ref input %+v", in)
	}
	for id, job := range c.Jobs {
		for _, s := range job.Steps {
			if strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["ref"] != "${{ inputs.ref }}" {
				t.Errorf("ci.yml job %s checks out %q, not the called commit", id, s.With["ref"])
			}
		}
	}
}

const ownerRecheck = "Require the repository owner for this attempt"

func TestWriteJobsRecheckTheOwnerForTheirAttempt(t *testing.T) {
	jobs := map[string][]string{"release.yml": {"release"}}
	for name, writers := range releaseWriters {
		for id := range writers {
			if id != "publish" {
				jobs[name] = append(jobs[name], id)
			}
		}
	}
	var script string
	for name, ids := range jobs {
		w := loadWorkflow(t, name)
		for _, id := range ids {
			steps := w.Jobs[id].Steps
			if len(steps) == 0 || steps[0].Name != ownerRecheck {
				t.Errorf("%s: write job %s does not start with the owner check", name, id)
				continue
			}
			if script == "" {
				script = steps[0].Run
			}
			want := map[string]string{"OWNER": "${{ github.repository_owner }}", "OWNER_ID": "${{ github.repository_owner_id }}",
				"ACTOR": "${{ github.actor }}", "ACTOR_ID": "${{ github.actor_id }}", "TRIGGERING_ACTOR": "${{ github.triggering_actor }}"}
			if steps[0].Run != script || !maps.Equal(steps[0].Env, want) {
				t.Errorf("%s: job %s checks the owner differently: %+v", name, id, steps[0])
			}
		}
	}
	for name, tc := range map[string]struct {
		change map[string]string
		ok     bool
	}{
		"owner":                    {nil, true},
		"rerun by another account": {map[string]string{"TRIGGERING_ACTOR": "writer"}, false},
		"started by another":       {map[string]string{"ACTOR": "writer", "ACTOR_ID": "77"}, false},
		"another id":               {map[string]string{"ACTOR_ID": "77"}, false},
		"another login":            {map[string]string{"ACTOR": "writer"}, false},
	} {
		out, err := runScript(t, script, merged(ownerContext, tc.change), os.Getenv("PATH"))
		if (err == nil) != tc.ok || !tc.ok && !strings.Contains(out, "may run or rerun a release write") {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
}

const planIssues = "Plan the issue and milestone update"

func TestPublishPlansTheIssueUpdateReadOnlyAfterTheRelease(t *testing.T) {
	t.Parallel()
	job := loadWorkflow(t, "release-publish.yml").Jobs["issue-plan"]
	if !slices.Equal(needs(job), []string{"facts", "gate", "publish"}) ||
		!maps.Equal(job.Permissions, map[string]string{"contents": "read", "issues": "read", "pull-requests": "read"}) {
		t.Errorf("issue-plan needs %v with permissions %v", job.Needs, job.Permissions)
	}
	if want := "${{ !cancelled() && needs.gate.result == 'success' && (needs.publish.result == 'success' || " +
		"(needs.publish.result == 'skipped' && (inputs.dry_run || needs.gate.outputs.release == 'published'))) }}"; job.If != want {
		t.Errorf("issue-plan if %q; want a dry run, a published release or one that already was", job.If)
	}
	step := stepScript(t, "release-publish.yml", "issue-plan", planIssues)
	for key, expr := range map[string]string{"VERSION": "needs.facts.outputs.version", "SHA": "needs.facts.outputs.sha", "PLANNED": "inputs.dry_run && needs.gate.outputs.release == 'publish'"} {
		if step.Env[key] != "${{ "+expr+" }}" {
			t.Errorf("%s is %q, want %s", key, step.Env[key], expr)
		}
	}
	for planned, mode := range map[string]string{"true": "planned", "false": "published"} {
		calls, summary, _, err := runIssueStep(t, step.Run, map[string]string{"VERSION": "0.2.12-rc.9", "SHA": "abc", "PLANNED": planned})
		if err != nil || !strings.Contains(calls, "bash tools/release-workflow/issues.sh 0.2.12-rc.9 "+mode+" ") || !strings.Contains(calls, "-planned="+planned+" ") ||
			strings.Contains(calls, "-live") || strings.Contains(calls, "-apply") || summary != "decision\nreport\npulls\n" {
			t.Errorf("planned %s: %v\n%s\nsummary %q", planned, err, calls, summary)
		}
	}
}

const stubIssueTool = `#!/usr/bin/env bash
echo "$(basename "$0") $*" >> "$CALLS"
case "$(basename "$0") $*" in
  "bash tools/release-workflow/issues.sh "*) mkdir -p "$RUNNER_TEMP/issues"; echo report > "$RUNNER_TEMP/issues/report.md"; echo pulls > "$RUNNER_TEMP/issues/pulls.md" ;;
  "go run ./tools/release-workflow issues "*) echo '{"action":"apply"}' > "$RUNNER_TEMP/decision.json"; echo decision; exit "${DECISION_EXIT:-0}" ;;
  "forge-triage release-update "*) echo applied; exit "${APPLY_EXIT:-0}" ;;
  *) exit 2 ;;
esac
`

func runIssueStep(t *testing.T, script string, env map[string]string) (calls, summary, output string, err error) {
	t.Helper()
	temp := t.TempDir()
	for _, path := range []string{"bin/bash", "bin/go", "issues/forge-triage"} {
		write(t, filepath.Join(temp, path), strings.Replace(stubIssueTool, "/usr/bin/env bash", "/bin/bash", 1))
		if err := os.Chmod(filepath.Join(temp, path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env = merged(env, map[string]string{"RUNNER_TEMP": temp, "CALLS": filepath.Join(temp, "calls"), "GITHUB_REPOSITORY": repo,
		"GITHUB_STEP_SUMMARY": filepath.Join(temp, "summary"), "GITHUB_OUTPUT": filepath.Join(temp, "output")})
	cmd := exec.Command("/bin/bash", "-e", "-o", "pipefail", "-c", script)
	cmd.Env = []string{"PATH=" + filepath.Join(temp, "bin") + string(os.PathListSeparator) + os.Getenv("PATH")}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	_, err = cmd.CombinedOutput()
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(temp, name))
		return string(data)
	}
	return read("calls"), read("summary"), read("output"), err
}

func TestReleaseUpdateWritesOnlyTheReviewedDigest(t *testing.T) {
	t.Parallel()
	w := loadWorkflow(t, "release-update.yml")
	for _, name := range []string{"digest", "lease"} {
		if in := w.On.WorkflowDispatch.Inputs[name]; in.Type != "string" || in.Required || in.Default != "" {
			t.Errorf("%s input %+v, want an optional string without a default", name, in)
		}
	}
	job := w.Jobs["apply"]
	if !slices.Equal(needs(job), []string{"plan"}) || job.If != "${{ !inputs.dry_run && needs.plan.outputs.action == 'apply' }}" {
		t.Errorf("apply needs %v if %q", job.Needs, job.If)
	}
	var order []string
	for _, s := range job.Steps {
		order = append(order, s.Name+strings.Split(s.Uses, "@")[0])
		if s.Env["GH_TOKEN"] != "" && s.Env["DIGEST"] != "${{ inputs.digest }}" {
			t.Errorf("step %q has the token without the reviewed digest", s.Name)
		}
		if strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["ref"] != "${{ github.sha }}" {
			t.Errorf("apply runs the code of %q, not the main commit of this run", s.With["ref"])
		}
	}
	const check, apply = "Check the reviewed plan and the reservation again", "Apply the reviewed plan"
	if !slices.Equal(order, []string{ownerRecheck, "actions/checkout", "actions/setup-go", check, apply}) {
		t.Errorf("apply steps %q", order)
	}
	digest := strings.Repeat("d", 64)
	env := map[string]string{"VERSION": "0.2.12-rc.9", "DIGEST": digest, "LEASE": leaseID, "OWNER_ID": ownerAccount, "LIVE": "true"}
	for name, tc := range map[string]struct {
		job, step string
		change    map[string]string
		ok        bool
		call      string
		summary   string
	}{
		"plan":             {"plan", planIssues, nil, true, "-digest " + digest + " -live=true ", "decision\nreport\npulls\n"},
		"plan refused":     {"plan", planIssues, map[string]string{"DECISION_EXIT": "1"}, false, "-digest " + digest, "decision\nreport\npulls\n"},
		"check":            {"apply", check, nil, true, "-digest " + digest + " -live -plan ", ""},
		"check refused":    {"apply", check, map[string]string{"DECISION_EXIT": "1"}, false, "-lease 6001 -owner-id 77", ""},
		"apply":            {"apply", apply, nil, true, "forge-triage release-update -apply -expect " + digest + " -repo " + repo + " -lease 6001 v0.2.12-rc.9", "applied\n"},
		"apply, no lease":  {"apply", apply, map[string]string{"LEASE": ""}, true, "-repo " + repo + " v0.2.12-rc.9", "applied\n"},
		"apply incomplete": {"apply", apply, map[string]string{"APPLY_EXIT": "1"}, false, "-apply", "applied\n"},
		"apply, no digest": {"apply", apply, map[string]string{"DIGEST": ""}, false, "", ""},
	} {
		step := stepScript(t, "release-update.yml", tc.job, tc.step)
		for key, expr := range map[string]string{"VERSION": "inputs.version", "LEASE": "inputs.lease", "OWNER_ID": "github.repository_owner_id", "LIVE": "!inputs.dry_run"} {
			if got, ok := step.Env[key]; ok && got != "${{ "+expr+" }}" {
				t.Errorf("%s: %s is %q, want %s", name, key, got, expr)
			}
		}
		calls, summary, output, err := runIssueStep(t, step.Run, merged(env, tc.change))
		if (err == nil) != tc.ok || !strings.Contains(calls, tc.call) || tc.call == "" && calls != "" || summary != tc.summary {
			t.Errorf("%s: %v\n%s\nsummary %q", name, err, calls, summary)
		}
		if collect := "bash tools/release-workflow/issues.sh 0.2.12-rc.9 published "; tc.step != apply && (!strings.Contains(calls, collect) || !strings.Contains(calls, "/issues  "+leaseID+"\n")) {
			t.Errorf("%s: the facts are not those of the published release under the given lease:\n%s", name, calls)
		}
		if tc.job == "plan" && (output == "action=apply\n") != tc.ok {
			t.Errorf("%s: outputs %q", name, output)
		}
	}
	guard := w.Jobs["plan"].Steps[0]
	env["REF"] = "refs/heads/main"
	for name, tc := range map[string]struct {
		change map[string]string
		ok     bool
	}{
		"live":                  {nil, true},
		"dry run, nothing else": {map[string]string{"LIVE": "false", "DIGEST": "", "LEASE": ""}, true},
		"live without a digest": {map[string]string{"DIGEST": ""}, false},
		"short digest":          {map[string]string{"DIGEST": "abc123"}, false},
		"script as digest":      {map[string]string{"DIGEST": "$(id)"}, false},
		"script as lease":       {map[string]string{"LEASE": "1;id"}, false},
		"edge version":          {map[string]string{"VERSION": "0.2.12-edge.1"}, false},
		"branch":                {map[string]string{"REF": "refs/heads/topic"}, false},
	} {
		if out, err := runScript(t, guard.Run, merged(env, tc.change), os.Getenv("PATH")); (err == nil) != tc.ok {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
}

func TestReleaseUpdateReservationOutlastsTheWrites(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/release-update.yml")
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Jobs map[string]struct {
			Steps []struct {
				Name    string `yaml:"name"`
				Timeout int    `yaml:"timeout-minutes"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	steps := raw.Jobs["apply"].Steps
	last := steps[len(steps)-1]
	if limit := time.Duration(last.Timeout) * time.Minute; limit <= 0 || limit >= issueWriteWindow {
		t.Errorf("step %q may run %s, longer than the %s the lease must last", last.Name, limit, issueWriteWindow)
	}
}
