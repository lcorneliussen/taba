package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillsRenderAllContinuesPastInvalidCollection(t *testing.T) {
	workspace := t.TempDir()
	good := filepath.Join(workspace, "good")
	bad := filepath.Join(workspace, "bad")
	for _, collection := range []string{good, bad} {
		if err := os.MkdirAll(filepath.Join(collection, "harness"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(good, "harness", ".harness-repos.yml"), []byte("repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "harness", ".harness-repos.yml"), []byte("repos: [invalid\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(testCLI(t), "skills", "render", "--collection", good, "--all", "--dry-run", "--json")
	out, err := cmd.Output()
	if err == nil {
		t.Fatal("--all hid a collection failure")
	}
	var result struct {
		OK   bool              `json:"ok"`
		Data []json.RawMessage `json:"data"`
		Meta struct {
			Failures []string `json:"failures"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if result.OK || len(result.Data) != 1 || len(result.Meta.Failures) != 1 {
		t.Fatalf("incomplete sweep result: %s", out)
	}
	if _, err := os.Lstat(filepath.Join(good, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("dry run mutated a valid collection")
	}
}

func TestSkillsRenderPreHookCanVetoWrites(t *testing.T) {
	collection := filepath.Join(t.TempDir(), "demo")
	harness := filepath.Join(collection, "harness")
	if err := os.MkdirAll(filepath.Join(harness, "hooks", "wtc"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(harness, ".harness-repos.yml"), []byte("repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(harness, "hooks", "wtc", "skills.render.pre.sh"), []byte("#!/bin/sh\nexit 7\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(testCLI(t), "skills", "render", "--collection", collection)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("pre-hook did not veto render: %s", out)
	}
	if _, err := os.Lstat(filepath.Join(collection, ".agents")); !os.IsNotExist(err) {
		t.Fatal("render wrote agent links after pre-hook veto")
	}
}

func TestSkillsDiffJSONIsReadOnly(t *testing.T) {
	collection := filepath.Join(t.TempDir(), "demo")
	harness := filepath.Join(collection, "harness")
	dir := filepath.Join(harness, "skills", "wtc-extra")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(harness, ".harness-repos.yml"), []byte("repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("local skill\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(testCLI(t), "skills", "diff", "--collection", collection, "--json")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("skills diff: %v", err)
	}
	var result struct {
		OK   bool `json:"ok"`
		Data []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &result); err != nil || !result.OK || len(result.Data) != 1 || result.Data[0].Name != "wtc-extra" || result.Data[0].Status != "custom" {
		t.Fatalf("skills diff JSON = %s, %v", out, err)
	}
	if _, err := os.Lstat(filepath.Join(collection, ".wtc")); !os.IsNotExist(err) {
		t.Fatal("skills diff wrote generated files")
	}
	override := filepath.Join(harness, "skills", "wtc-customize", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(override), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(override, []byte("---\nname: wtc-customize\ndescription: local\n---\n\n# Local guidance\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(testCLI(t), "skills", "diff", "--collection", collection, "--changes")
	out, err = cmd.Output()
	if err != nil || !strings.Contains(string(out), "+# Local guidance") || !strings.Contains(string(out), "-# Customize wtc behavior") {
		t.Fatalf("skills diff changes = %s, %v", out, err)
	}
}

func TestSkillsRenderRunsHooksInCollectionAndLinksCursorHookFile(t *testing.T) {
	collection := filepath.Join(t.TempDir(), "demo")
	harness := filepath.Join(collection, "harness")
	files := map[string]string{
		".harness-repos.yml":              "repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n",
		"hooks/agent-env.json":            "{\"hooks\":{}}\n",
		"hooks/cursor-hooks.json":         "{\"version\":1,\"hooks\":{}}\n",
		"hooks/wtc/skills.render.pre.sh":  "#!/bin/sh\nprintf '%s\\n' \"$(pwd -P)\" >> .skills-render-pre\n",
		"hooks/wtc/skills.render.post.sh": "#!/bin/sh\n[ -f .skills-render-pre ] || exit 41\nprintf '%s|%s\\n' \"$(pwd -P)\" \"$(readlink .cursor/hooks.json)\" >> .skills-render-post\n",
	}
	for path, body := range files {
		full := filepath.Join(harness, path)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	// The command runs in the test's working directory (the package
	// directory, as cmd.Dir is unset), not in the collection.
	if out, err := exec.Command(testCLI(t), "skills", "render", "--collection", collection, "--dry-run").CombinedOutput(); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	for _, path := range []string{".skills-render-pre", ".skills-render-post", ".cursor"} {
		if _, err := os.Lstat(filepath.Join(collection, path)); !os.IsNotExist(err) {
			t.Fatalf("dry run wrote %s: %v", path, err)
		}
	}
	if out, err := exec.Command(testCLI(t), "skills", "render", "--collection", collection).CombinedOutput(); err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	dir, err := filepath.EvalSymlinks(collection)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		".skills-render-pre":  dir + "\n",
		".skills-render-post": dir + "|../harness/hooks/cursor-hooks.json\n",
	} {
		if got, err := os.ReadFile(filepath.Join(collection, path)); err != nil || string(got) != want {
			t.Fatalf("%s = %q, want %q (%v)", path, got, want, err)
		}
	}
	if got, err := os.Readlink(filepath.Join(collection, ".claude", "settings.json")); err != nil || got != "../harness/hooks/agent-env.json" {
		t.Fatalf("Claude hook file = %q (%v)", got, err)
	}
}
