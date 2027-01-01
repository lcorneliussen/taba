package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const stubPullGo = `#!/bin/bash
echo "go $*" >> "$CALLS"
case "$*" in
  "run ./tools/forge-triage snapshot "*) ;;
  *" -json") [ -z "$PLAN_FAILS" ] || exit 1; echo "{\"changes\":[$CHANGES],\"findings\":[$CHANGES]}" ;;
  "run ./tools/forge-triage pr-sync "*) echo report; exit "${SYNC_EXIT:-0}" ;;
  *) exit 2 ;;
esac
`

func runPullStep(t *testing.T, script string, env map[string]string) (calls, summary, output, log string, err error) {
	t.Helper()
	temp := t.TempDir()
	write(t, filepath.Join(temp, "bin", "go"), stubPullGo)
	if err := os.Chmod(filepath.Join(temp, "bin", "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	log, err = runScript(t, script, merged(env, map[string]string{"RUNNER_TEMP": temp, "CALLS": filepath.Join(temp, "calls"), "GITHUB_REPOSITORY": repo,
		"GITHUB_STEP_SUMMARY": filepath.Join(temp, "summary"), "GITHUB_OUTPUT": filepath.Join(temp, "output")}), filepath.Join(temp, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(temp, name))
		return string(data)
	}
	return read("calls"), read("summary"), read("output"), log, err
}

func TestPullSyncWritesOnlyTheReviewedDigest(t *testing.T) {
	t.Parallel()
	const name, plan, apply = "release-pulls.yml", "Plan the pull request milestones and labels", "Apply the reviewed plan"
	w := loadWorkflow(t, name)
	if in := w.On.WorkflowDispatch.Inputs["digest"]; in.Type != "string" || in.Required || in.Default != "" {
		t.Errorf("digest input %+v, want an optional string without a default", in)
	}
	if in := w.On.WorkflowDispatch.Inputs["scope"]; in.Type != "string" || !in.Required || in.Default != nil {
		t.Errorf("scope input %+v, want a required string without a default", in)
	}
	job := w.Jobs["apply"]
	if !slices.Equal(needs(job), []string{"plan"}) || job.If != "${{ !inputs.dry_run && needs.plan.outputs.changes != '0' }}" {
		t.Errorf("apply needs %v if %q", job.Needs, job.If)
	}
	var order []string
	for _, s := range job.Steps {
		order = append(order, s.Name+strings.Split(s.Uses, "@")[0])
		if strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["ref"] != "${{ github.sha }}" {
			t.Errorf("apply runs the code of %q, not the main commit of this run", s.With["ref"])
		}
	}
	if !slices.Equal(order, []string{ownerRecheck, "actions/checkout", "actions/setup-go", apply}) {
		t.Errorf("apply steps %q", order)
	}
	digest := strings.Repeat("d", 64)
	env := map[string]string{"SCOPE": "v0.2.12-rc.9", "DIGEST": digest, "LIVE": "true", "CHANGES": "{},{}"}
	for what, tc := range map[string]struct {
		job, step string
		change    map[string]string
		ok        bool
		call      string
		output    string
	}{
		"plan":            {"plan", plan, nil, true, "-main HEAD -scope v0.2.12-rc.9 -expect " + digest + " -json\n", "changes=2\n"},
		"plan, no digest": {"plan", plan, map[string]string{"DIGEST": ""}, true, "-scope v0.2.12-rc.9 -expect  -json\n", "changes=2\n"},
		"nothing to do":   {"plan", plan, map[string]string{"CHANGES": ""}, true, "", "changes=0\n"},
		"digest differs":  {"plan", plan, map[string]string{"PLAN_FAILS": "1"}, false, "-expect " + digest, ""},
		"apply":           {"apply", apply, nil, true, "pr-sync -apply -expect " + digest + " -repo " + repo + " -main HEAD -scope v0.2.12-rc.9\n", ""},
		"incomplete":      {"apply", apply, map[string]string{"SYNC_EXIT": "1"}, false, "-apply", ""},
		"apply, no proof": {"apply", apply, map[string]string{"DIGEST": ""}, false, "", ""},
	} {
		step := stepScript(t, name, tc.job, tc.step)
		for key, expr := range map[string]string{"SCOPE": "inputs.scope", "DIGEST": "inputs.digest", "GH_TOKEN": "github.token"} {
			if step.Env[key] != "${{ "+expr+" }}" {
				t.Errorf("%s: %s is %q, want %s", what, key, step.Env[key], expr)
			}
		}
		calls, summary, output, log, err := runPullStep(t, step.Run, merged(env, tc.change))
		if (err == nil) != tc.ok || !strings.Contains(calls, tc.call) || output != tc.output {
			t.Errorf("%s: %v\n%s\n%s\noutput %q", what, err, calls, log, output)
		}
		if tc.job == "plan" && strings.Contains(calls, "-apply") {
			t.Errorf("%s: the plan job applies:\n%s", what, calls)
		}
		if what == "apply, no proof" && calls != "" || what != "apply, no proof" && summary != "report\n" {
			t.Errorf("%s: calls %q, summary %q", what, calls, summary)
		}
	}
	guard := w.Jobs["plan"].Steps[0]
	env["REF"] = "refs/heads/main"
	for what, tc := range map[string]struct {
		change map[string]string
		ok     bool
	}{
		"live":                  {nil, true},
		"dry run":               {map[string]string{"LIVE": "false", "DIGEST": ""}, true},
		"numbers":               {map[string]string{"SCOPE": "12,34"}, true},
		"stable tag":            {map[string]string{"SCOPE": "v0.2.12"}, true},
		"merged":                {map[string]string{"SCOPE": "merged"}, true},
		"live without a digest": {map[string]string{"DIGEST": ""}, false},
		"short digest":          {map[string]string{"DIGEST": "abc123"}, false},
		"script as scope":       {map[string]string{"SCOPE": "$(id)"}, false},
		"flag as scope":         {map[string]string{"SCOPE": "-apply"}, false},
		"no scope":              {map[string]string{"SCOPE": ""}, false},
		"branch":                {map[string]string{"REF": "refs/heads/topic"}, false},
	} {
		if out, err := runScript(t, guard.Run, merged(env, tc.change), os.Getenv("PATH")); (err == nil) != tc.ok {
			t.Errorf("%s: %v %s", what, err, out)
		}
	}
}

func TestPullRequestReportOnlyReads(t *testing.T) {
	t.Parallel()
	const name = "pr-milestones.yml"
	on := triggers(t, name)
	if got := slices.Collect(maps.Keys(on)); !slices.Equal(got, []string{"pull_request"}) {
		t.Errorf("triggers %v, want only pull_request, whose token cannot write for a fork", got)
	}
	types, _ := on["pull_request"].(map[string]any)["types"].([]any)
	for _, want := range []string{"opened", "edited", "reopened", "labeled", "unlabeled", "ready_for_review"} {
		if !slices.Contains(types, any(want)) {
			t.Errorf("does not run when a pull request is %s", want)
		}
	}
	w := loadWorkflow(t, name)
	if !maps.Equal(w.Permissions, map[string]string{"contents": "read", "issues": "read", "pull-requests": "read"}) || len(w.Jobs) != 1 {
		t.Errorf("permissions %v, %d jobs", w.Permissions, len(w.Jobs))
	}
	job := w.Jobs["report"]
	if job.Permissions != nil || job.Secrets != nil {
		t.Errorf("the job changes its permissions or takes secrets: %+v", job)
	}
	for _, s := range job.Steps {
		if s.Uses != "" && !pinned.MatchString(s.Uses) || strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["persist-credentials"] != "false" {
			t.Errorf("step %+v is unpinned or keeps credentials", s)
		}
	}
	step := stepScript(t, name, "report", "Compare this pull request with its issues")
	for changes, warns := range map[string]bool{"{}": true, "": false} {
		calls, summary, _, log, err := runPullStep(t, step.Run, map[string]string{"NUMBER": "12", "CHANGES": changes})
		if err != nil || strings.Contains(calls, "-apply") || !strings.Contains(calls, "-scope 12 -json\n") || summary != "report\n" || strings.Contains(log, "::warning::") != warns {
			t.Errorf("findings %q: %v\n%s\n%s\nsummary %q", changes, err, calls, log, summary)
		}
	}
}
