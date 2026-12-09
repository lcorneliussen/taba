package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorReportsGlobalPinAsAdvisory697(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "taba")
	buildTestBinary(t, binary, "")
	workspace := filepath.Join(root, "workspace")
	collection := filepath.Join(workspace, "sample")
	fakes := filepath.Join(root, "fakes")
	global := filepath.Join(root, "xdg-config", "mise", "config.toml")
	entry := `{"github:lcorneliussen/taba": [{"version": "0.2.0", "requested_version": "0.2.0", "install_path": "/i/taba/0.2.0", "source": {"type": "mise.toml", "path": "` + global + `"}}]}`
	for path, body := range map[string]string{
		filepath.Join(collection, "harness", ".harness-repos.yml"): "repos:\n  - name: harness\n    remote: https://example.invalid/harness.git\n    default_ref: origin/main\n",
		filepath.Join(collection, "harness", "taba.toml"):          "",
		filepath.Join(collection, "SCOPE.md"):                      "task\n",
		filepath.Join(fakes, "mise"):                               "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + filepath.Join(root, "mise.log") + "'\ncase \"$*\" in\n  'ls --json --global'|'ls --json --current') echo '" + entry + "' ;;\n  *) exit 1 ;;\nesac\n",
		filepath.Join(fakes, "gh"):                                 "#!/bin/sh\ncase \"$*\" in\n  *releases/latest*) echo v0.2.11 ;;\n  *) exit 1 ;;\nesac\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		cmd := exec.Command(binary, args...)
		cmd.Dir = collection
		cmd.Env = append(os.Environ(), "PATH="+fakes+string(os.PathListSeparator)+os.Getenv("PATH"),
			"XDG_CONFIG_HOME="+filepath.Join(root, "xdg-config"), "XDG_DATA_HOME="+filepath.Join(root, "xdg-data"),
			"TABA_CONFIG_ROOT="+filepath.Join(workspace, ".config"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("doctor", "--json")
	var result struct {
		OK   bool             `json:"ok"`
		Data []map[string]any `json:"data"`
	}
	if jsonErr := json.Unmarshal([]byte(out), &result); jsonErr != nil {
		t.Fatalf("doctor --json: %v %v\n%s", err, jsonErr, out)
	}
	var row map[string]any
	for _, check := range result.Data {
		if check["name"] == "global-pin" {
			row = check
		}
	}
	if row == nil || row["ok"] != false || row["state"] != "warning" || !strings.Contains(row["detail"].(string), "pins 0.2.0; the latest release is 0.2.11") {
		t.Fatalf("global-pin row = %v\n%s", row, out)
	}
	report, _ := row["global_pin"].(map[string]any)
	findings, _ := report["findings"].([]any)
	if len(findings) != 2 || findings[0].(map[string]any)["kind"] != "outdated" || findings[1].(map[string]any)["kind"] != "local_selection_missing" {
		t.Fatalf("findings = %v", findings)
	}
	if !result.OK || err != nil {
		t.Fatalf("an advisory global-pin row failed doctor: ok=%v err=%v\n%s", result.OK, err, out)
	}
	text, err := run("doctor")
	if err != nil || !strings.Contains(text, "global-pin      warning") || !strings.Contains(text, "fix: mise use -g github:lcorneliussen/taba@latest") || !strings.Contains(text, "fix: taba env setup") {
		t.Fatalf("doctor text: %v\n%s", err, text)
	}
	calls, _ := os.ReadFile(filepath.Join(root, "mise.log"))
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if !strings.HasPrefix(line, "ls --json ") {
			t.Fatalf("doctor ran mise %q; it must only read", line)
		}
	}
}
