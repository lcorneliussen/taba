package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/taba"
)

func runPrompts(t *testing.T, harness string, asJSON bool, args ...string) (string, error) {
	t.Helper()
	cwd := func() (*taba.Context, error) { return nil, errors.New("not in a collection") }
	if harness != "" {
		cwd = func() (*taba.Context, error) { return &taba.Context{Harness: harness}, nil }
	}
	cmd := promptsCommand(&asJSON, cwd)
	cmd.SetArgs(args)
	out, err := recoveryOutput(t, cmd.Execute)
	return string(out), err
}

func TestPromptsCommandsReportEffectiveSource(t *testing.T) {
	out, err := runPrompts(t, "", false, "list")
	if err != nil || !strings.Contains(out, "launch.handoff") || !strings.Contains(out, "embedded") {
		t.Fatalf("list outside a collection = %q (%v)", out, err)
	}
	harness := t.TempDir()
	override := filepath.Join(harness, "prompts", "next", "step.md")
	if err := os.MkdirAll(filepath.Dir(override), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(override, []byte("Project step for {{dir}}.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err = runPrompts(t, harness, false, "show", "next.step")
	if err != nil || out != "Project step for {{dir}}.\n" {
		t.Fatalf("show = %q (%v)", out, err)
	}
	out, err = runPrompts(t, harness, true, "explain", "next.step")
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		OK   bool               `json:"ok"`
		Data prompts.Provenance `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &reply); err != nil || !reply.OK || reply.Data.Source != prompts.SourceProject || reply.Data.File != override || reply.Data.BaseFile != "" {
		t.Fatalf("explain --json = %q (%v)", out, err)
	}
	if _, err := runPrompts(t, harness, false, "explain", "no.such"); err == nil {
		t.Fatal("explained an unknown prompt")
	}
}

func TestPromptsRenderSingleAndBatch(t *testing.T) {
	const promptID = "openclaw.separate"
	check := func(out, want string, batch bool) {
		t.Helper()
		var result struct {
			OK   bool            `json:"ok"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &result); err != nil || !result.OK {
			t.Fatalf("render: %q (%v)", out, err)
		}
		var item promptRenderResult
		if batch {
			var items []promptRenderResult
			if err := json.Unmarshal(result.Data, &items); err != nil || len(items) != 2 {
				t.Fatalf("batch data: %s (%v)", result.Data, err)
			}
			if items[1].Provenance.ID != "openclaw.classifier-repo" || items[1].Text != "Work on app (taba project sample)" {
				t.Fatalf("second render result: %+v", items[1])
			}
			item = items[0]
		} else if err := json.Unmarshal(result.Data, &item); err != nil {
			t.Fatal(err)
		}
		if item.Text != want || item.Provenance.ID != promptID {
			t.Fatalf("render result: %+v", item)
		}
	}
	const want = "Work on app=v2 for sample. Wait for instructions from the collection's session."
	out, err := runPrompts(t, "", true, "render", promptID, "--input", "repo=app=v2", "--input", "collection=sample")
	if err != nil {
		t.Fatal(err)
	}
	check(out, want, false)

	asJSON := true
	cmd := promptsCommand(&asJSON, func() (*taba.Context, error) { return nil, errors.New("not in a collection") })
	cmd.SetArgs([]string{"render", "--requests", "-"})
	cmd.SetIn(strings.NewReader(`[{"id":"openclaw.separate","inputs":{"repo":"app=v2","collection":"sample"}},{"id":"openclaw.classifier-repo","inputs":{"repo":"app","project":"sample"}}]`))
	data, err := recoveryOutput(t, cmd.Execute)
	if err != nil {
		t.Fatal(err)
	}
	check(string(data), want, true)
	if _, err := runPrompts(t, "", true, "render", promptID, "--input", "repo=app"); err == nil {
		t.Fatal("render accepted a missing required input")
	}
}

func TestOpenClawPromptSources(t *testing.T) {
	state, git := harnessGateway(t)
	const remote = "https://github.com/example-org/platform-harness.git"
	clone := filepath.Join(state, "repos", "platform-harness")
	data := map[string]string{"repo": "api", "collection": "sample"}
	writePrompt := func(dir, body string) {
		t.Helper()
		path := filepath.Join(dir, "prompts", "openclaw", "separate.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(ctx prompts.Context, want string) {
		t.Helper()
		text, err := prompts.Render(ctx, "openclaw.separate", data)
		if err != nil || text.String() != want || text.Provenance().Source != prompts.SourceProject {
			t.Fatalf("render: %q, %+v (%v)", text.String(), text.Provenance(), err)
		}
	}
	writePrompt(clone, "Fetched override for {{repo}}.")
	git(clone, "add", "prompts")
	git(clone, "commit", "-m", "add prompt override")
	git(clone, "update-ref", "refs/remotes/origin/develop", "HEAD")
	writePrompt(clone, "Uncommitted clone override for {{repo}}.")
	harness := &openclaw.Harness{Name: "platform", Remote: remote, Ref: "develop"}
	check(openclaw.Prompts(state, "", harness), "Fetched override for api.")
	out, err := runPrompts(t, "", true, "explain", "openclaw.separate", "--harness-remote", remote, "--harness-ref", "develop")
	if err != nil || !strings.Contains(out, "@refs/remotes/origin/develop:prompts/openclaw/separate.md") {
		t.Fatalf("explain gateway prompt: %q (%v)", out, err)
	}

	folder := openclaw.NewCollectionFolder(state, "sample", "platform")
	if err := taba.RecordGatewayHarness(folder, "platform", remote); err != nil {
		t.Fatal(err)
	}
	if err := taba.RecordGatewayHarnessAt(folder, "platform", remote, "develop"); err != nil {
		t.Fatal(err)
	}
	check(gatewayPromptContext("sample", nil), "Fetched override for api.")
	worktree := filepath.Join(state, "worktrees", "platform-harness", "sample")
	git(clone, "worktree", "add", "--detach", worktree)
	writePrompt(worktree, "Collection override for {{repo}}.")
	check(gatewayPromptContext("sample", nil), "Collection override for api.")
	check(gatewayPromptContext("sample--worker", nil), "Collection override for api.")
}
