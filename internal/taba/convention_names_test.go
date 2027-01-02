package taba

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/envcompat"
)

func TestPreferTabaPath(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		current, legacy, compat  bool
		wantCurrent, wantIgnored bool
	}{
		{"neither", false, false, true, true, false},
		{"only taba", true, false, true, true, false},
		{"only old, old names on", false, true, true, false, false},
		{"only old, old names off", false, true, false, true, true},
		{"both", true, true, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			current, legacy := filepath.Join(dir, "taba"), filepath.Join(dir, "wtc") // taba:allow-wtc: the old name under test
			if tc.current {
				fixtureFile(t, current, "", 0644)
			}
			if tc.legacy {
				fixtureFile(t, legacy, "", 0644)
			}
			use, ignored := preferTabaPath(current, legacy, tc.compat)
			if (use == current) != tc.wantCurrent || (use != current && use != legacy) {
				t.Fatalf("use = %q", use)
			}
			if (ignored == legacy) != tc.wantIgnored || (ignored != "" && ignored != legacy) {
				t.Fatalf("ignored = %q", ignored)
			}
		})
	}
}

func TestNormalizeTaskMetadata(t *testing.T) {
	old := map[string]any{"mark": "W"}
	current := map[string]any{"mark": "T"}
	task := map[string]any{legacyTaskMetadataKey: old}
	if err := normalizeTaskMetadata(task, true); err != nil || task[taskMetadataKey] == nil || task[legacyTaskMetadataKey] != nil {
		t.Fatalf("old name with the old names on: %v %v", task, err)
	}
	task = map[string]any{legacyTaskMetadataKey: old, taskMetadataKey: current}
	if err := normalizeTaskMetadata(task, true); err != nil || task[taskMetadataKey].(map[string]any)["mark"] != "T" || task[legacyTaskMetadataKey] != nil {
		t.Fatalf("both names: %v %v", task, err)
	}
	task = map[string]any{legacyTaskMetadataKey: old}
	if err := normalizeTaskMetadata(task, false); err == nil || !strings.Contains(err.Error(), "x-taba") {
		t.Fatalf("old name with the old names off: %v", err)
	}
	task = map[string]any{legacyTaskMetadataKey: old, taskMetadataKey: current}
	if err := normalizeTaskMetadata(task, false); err != nil || task[legacyTaskMetadataKey] != nil {
		t.Fatalf("both names with the old names off: %v %v", task, err)
	}
}

func TestRuntimeSourcesReadTaskMetadataUnderEitherName(t *testing.T) {
	t.Setenv(envcompat.SwitchName, "")
	c := runtimeFixture(t)
	fragment := filepath.Join(c.Collection, "widget/.harness/dekit.tasks.yaml")
	mark := func() string {
		t.Helper()
		sources, err := c.runtimeRepoSources(filepath.Join(c.Collection, "widget"), "widget", false)
		if err != nil {
			t.Fatal(err)
		}
		meta, _ := sources.tasks["web/main"].spec[taskMetadataKey].(map[string]any)
		got, _ := meta["mark"].(string)
		return got
	}
	fixtureFile(t, fragment, "tasks:\n web/main:\n  cmd: 'true'\n  x-taba: {mark: T}\n", 0644)
	if got := mark(); got != "T" {
		t.Fatalf("x-taba: mark %q", got)
	}
	fixtureFile(t, fragment, "tasks:\n web/main:\n  cmd: 'true'\n  x-wtc: {mark: W}\n", 0644) // taba:allow-wtc: the old name under test
	if got := mark(); got != "W" {
		t.Fatalf("old name: mark %q", got)
	}
	fixtureFile(t, fragment, "tasks:\n web/main:\n  cmd: 'true'\n  x-wtc: {mark: W}\n  x-taba: {mark: T}\n", 0644) // taba:allow-wtc: the old name under test
	if got := mark(); got != "T" {
		t.Fatalf("both: mark %q", got)
	}
	t.Setenv(envcompat.SwitchName, "off")
	fixtureFile(t, fragment, "tasks:\n web/main:\n  cmd: 'true'\n  x-wtc: {mark: W}\n", 0644) // taba:allow-wtc: the old name under test
	if _, err := c.runtimeRepoSources(filepath.Join(c.Collection, "widget"), "widget", false); err == nil || !strings.Contains(err.Error(), "rename it to x-taba") {
		t.Fatalf("old name with the old names off: %v", err)
	}
}

func TestHarnessHooksPreferTheTabaFolder(t *testing.T) {
	t.Setenv(envcompat.SwitchName, "")
	c := fixture(t)
	legacy := filepath.Join(c.Harness, "hooks", "wtc") // taba:allow-wtc: the old name under test
	fixtureFile(t, filepath.Join(legacy, "env.pre.sh"), "#!/bin/sh\nexit 7\n", 0755)
	if err := c.RunHook("env.pre", nil); err == nil {
		t.Fatal("old hooks folder not used while the old names are on")
	}
	fixtureFile(t, filepath.Join(c.Harness, "hooks", "taba", "env.pre.sh"), "#!/bin/sh\nexit 0\n", 0755)
	stderr := captureStderr(t, func() {
		if err := c.RunHook("env.pre", nil); err != nil {
			t.Fatalf("hooks/taba/ not preferred: %v", err)
		}
	})
	if !strings.Contains(stderr, "not run") {
		t.Fatalf("skipped old hook not reported: %q", stderr)
	}
	if err := os.RemoveAll(filepath.Join(c.Harness, "hooks", "taba")); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envcompat.SwitchName, "off")
	captureStderr(t, func() {
		if err := c.RunHook("env.pre", nil); err != nil {
			t.Fatalf("old hooks folder used with the old names off: %v", err)
		}
	})
}

func TestDoctorSaysWhichHooksFolderIsUnused(t *testing.T) {
	harness := t.TempDir()
	fixtureFile(t, filepath.Join(harness, "hooks", "wtc", "env.pre.sh"), "", 0755) // taba:allow-wtc: the old name under test
	fixtureFile(t, filepath.Join(harness, "hooks", "taba", "env.pre.sh"), "", 0755)
	if got := ignoredBeside(filepath.Join(harness, "hooks", "taba"), "hooks/taba/"); got != "ignored because hooks/taba/ exists" {
		t.Fatalf("detail %q", got)
	}
	if got := ignoredBeside(filepath.Join(harness, "missing"), "x"); got != "" {
		t.Fatalf("detail without a taba name: %q", got)
	}
}

func captureStderr(t *testing.T, run func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = saved }()
	run()
	w.Close()
	var b bytes.Buffer
	_, _ = io.Copy(&b, r)
	return b.String()
}

func TestAddServiceWritesTheTaskMetadataKeyTheSettingAllows(t *testing.T) {
	for _, tc := range []struct {
		setting, want, not string
	}{
		{"on", "x-wtc:", "x-taba:"},  // taba:allow-wtc: the old name under test
		{"off", "x-taba:", "x-wtc:"}, // taba:allow-wtc: the old name under test
	} {
		t.Run(tc.setting, func(t *testing.T) {
			t.Setenv(envcompat.SwitchName, tc.setting)
			c := runtimeFixture(t)
			fixtureFile(t, filepath.Join(c.Collection, ".env.collection.local"), "ECHO_PORT=43001\n", 0600)
			if _, err := c.AddService(ServiceOptions{Service: "echo", PortEnv: "ECHO_PORT", Cmd: []string{"python3", "-m", "http.server"}, NoStart: true}); err != nil {
				t.Fatal(err)
			}
			var written []string
			_ = filepath.WalkDir(c.Collection, func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() && (strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml")) {
					if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), "port_env: ECHO_PORT") {
						written = append(written, string(data))
					}
				}
				return nil
			})
			if len(written) != 1 || !strings.Contains(written[0], tc.want) || strings.Contains(written[0], tc.not) {
				t.Fatalf("task file with the old names %s: %q", tc.setting, written)
			}
		})
	}
}

func TestStatusBuildHookPrefersTheTabaFolder(t *testing.T) {
	t.Setenv(envcompat.SwitchName, "")
	c := fixture(t)
	legacy := filepath.Join(c.Harness, "hooks", "wtc", "status.build.sh") // taba:allow-wtc: the old name under test
	fixtureFile(t, legacy, "#!/bin/sh\n", 0755)
	if got, err := c.statusBuildHookPath(); err != nil || got != legacy {
		t.Fatalf("old folder alone: %q %v", got, err)
	}
	current := filepath.Join(c.Harness, "hooks", "taba", "status.build.sh")
	fixtureFile(t, current, "#!/bin/sh\n", 0755)
	if got, err := c.statusBuildHookPath(); err != nil || got != current {
		t.Fatalf("both folders: %q %v", got, err)
	}
}

func TestDekitLoaderRefusesEitherTaskMetadataKey(t *testing.T) {
	for _, key := range []string{taskMetadataKey, legacyTaskMetadataKey} {
		l := &runtimeDekitLoader{}
		err := l.addTasks("/repo/dekit.yaml", "", map[string]any{"web/main": map[string]any{"cmd": "true", key: map[string]any{}}})
		if err == nil || !strings.Contains(err.Error(), key+" is not a dekit task field") {
			t.Fatalf("%s accepted in dekit.yaml: %v", key, err)
		}
	}
}

func TestDoctorNamesTheUnusedOldFolder(t *testing.T) {
	t.Setenv(envcompat.SwitchName, "")
	harness := t.TempDir()
	fixtureFile(t, filepath.Join(harness, "hooks", "wtc", "env.pre.sh"), "", 0755) // taba:allow-wtc: the old name under test
	fixtureFile(t, filepath.Join(harness, "hooks", "taba", "env.pre.sh"), "", 0755)
	fixtureFile(t, filepath.Join(harness, "overlays", "browse", "wtc-browse.lua"), "", 0644) // taba:allow-wtc: the old name under test
	fixtureFile(t, filepath.Join(harness, "overlays", "browse", "taba-browse.lua"), "", 0644)
	findings, err := harnessConventionFindings(harness)
	if err != nil {
		t.Fatal(err)
	}
	details := map[string]string{}
	for _, f := range findings {
		details[f.ID] = f.Detail
	}
	if details["harness-hooks"] != "ignored because hooks/taba/ exists" || details["browse-overlay"] != "ignored because taba-browse.lua exists" {
		t.Fatalf("details: %v", details)
	}
}
