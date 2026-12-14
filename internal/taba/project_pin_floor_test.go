package taba

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const pinTool = "github:lcorneliussen/taba"

func writePinFile(t *testing.T, dir, name, version string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "[tools]\n\"" + pinTool + "\" = \"" + version + "\"\n"
	if name == ".tool-versions" {
		content = pinTool + " " + version + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func offlineMise(t *testing.T, dir, trusted string) string {
	t.Helper()
	mise, err := exec.LookPath("mise")
	if err != nil {
		t.Log("mise is not on PATH: the order is checked as recorded, not against mise")
		return ""
	}
	state := t.TempDir()
	cmd := exec.Command(mise, "ls", "--current", "--json", pinTool)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "HOME=" + filepath.Join(state, "home"),
		"MISE_DATA_DIR=" + filepath.Join(state, "data"), "MISE_CONFIG_DIR=" + filepath.Join(state, "config"),
		"MISE_STATE_DIR=" + filepath.Join(state, "state"), "MISE_CACHE_DIR=" + filepath.Join(state, "cache"),
		"MISE_GLOBAL_CONFIG_FILE=" + filepath.Join(state, "none.toml"),
		"MISE_OFFLINE=1", "MISE_TRUSTED_CONFIG_PATHS=" + trusted,
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("mise ls in %s: %v", dir, err)
	}
	var current []struct {
		Requested string `json:"requested_version"`
	}
	if err := json.Unmarshal(out, &current); err != nil || len(current) != 1 {
		t.Fatalf("mise ls in %s: %v\n%s", dir, err, out)
	}
	return current[0].Requested
}

func TestReadRootPinFollowsMisePrecedence(t *testing.T) {
	dir := t.TempDir()
	order := slices.Insert(slices.Clone(rootPinFiles), len(rootPinFiles)-1, rootPinConfD+"/b.toml", rootPinConfD+"/a.toml")
	for i, name := range order {
		writePinFile(t, dir, name, "0.0."+strings.Repeat("1", i+1))
	}
	for i, want := range order {
		sel, err := readRootPin(dir)
		if err != nil || sel == nil || sel.file != want {
			t.Fatalf("step %d: want %s, got %+v %v", i, want, sel, err)
		}
		if len(sel.shadowed) != len(order)-i-1 {
			t.Fatalf("step %d: shadowed %v", i, sel.shadowed)
		}
		if got := offlineMise(t, dir, dir); got != "" && got != sel.value {
			t.Fatalf("step %d: mise selects %s, the plan reads %s from %s", i, got, sel.value, sel.file)
		}
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(want))); err != nil {
			t.Fatal(err)
		}
	}
	if sel, err := readRootPin(dir); sel != nil || err != nil {
		t.Fatalf("an empty folder selects %+v %v", sel, err)
	}
}

func TestKeptCLIVersionPrefersMiseTomlOverToolVersions(t *testing.T) {
	for _, tc := range []struct{ toml, tools, want string }{
		{"0.2.12-rc.7", "0.2.12-rc.8", "0.2.12-rc.7"},
		{"0.2.12-rc.8", "0.2.12-rc.7", "0.2.12-rc.8"},
	} {
		dir := t.TempDir()
		writePinFile(t, dir, "mise.toml", tc.toml)
		writePinFile(t, dir, ".tool-versions", tc.tools)
		kept, _, err := folderContents(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := keptCLIVersion(dir, kept); got != tc.want {
			t.Fatalf("mise.toml %s, .tool-versions %s: kept version %s, want %s", tc.toml, tc.tools, got, tc.want)
		}
		if got := offlineMise(t, dir, dir); got != "" && got != tc.want {
			t.Fatalf("mise selects %s, want %s", got, tc.want)
		}
	}
}

func TestRunsLocalProject(t *testing.T) {
	for version, want := range map[string]bool{
		"0.1.39":      false,
		"0.2.10":      false,
		"0.2.11":      false,
		"0.2.12-rc.1": false,
		"0.2.12-rc.4": false,
		"0.2.12-rc.7": false,
		"0.2.12-rc.8": true,
		"0.2.12-rc.9": true,
		"0.2.12":      true,
		"0.2.13-rc.1": true,
		"0.3.0":       true,
		"0.2.11-edge.20261212150000.g0123456789ab":      false,
		"0.2.12-edge.20261211141329.g727462b0c188":      false,
		"0.2.12-edge.20261212145537.gee50219f8f4a":      true,
		"0.2.12-edge.20261213090000.g0123456789ab":      true,
		"0.2.13-edge.20261101000000.g0123456789ab":      true,
		"0.2.12-0.edge.20261101000000.g0123456789ab":    false,
		"0.2.12-rc.7.edge.20261210000000.g0123456789ab": false,
		"0.2.12-rc.8.edge.20261212170827.ge1a06e34772d": true,
		"0.2.13-0.edge.20261220000000.g0123456789ab":    true,
		"0.2.13-rc.1.edge.20261230000000.g0123456789ab": true,
	} {
		got, err := runsLocalProject(version)
		if err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", version, got, err, want)
		}
	}
	for _, bad := range []string{"0.2.12-edge.2026.g0", "0.2.12-edge.x", "latest"} {
		if _, err := runsLocalProject(bad); err == nil {
			t.Errorf("%s was compared", bad)
		}
	}
}

func TestCheckRootPin(t *testing.T) {
	saved := CLIVersion
	t.Cleanup(func() { CLIVersion = saved })
	for _, tc := range []struct {
		running, toml, tools string
		file, version        string
		update               string
	}{
		{"dev", "0.2.12-rc.7", "0.2.12-rc.8", "mise.toml", "0.2.12-rc.7", ProjectCLIFloor},
		{"0.2.12-rc.9", "0.2.12-rc.7", "0.2.12-rc.8", "mise.toml", "0.2.12-rc.7", "0.2.12-rc.9"},
		{"0.2.12-edge.20261213090000.g0123456789ab", "0.2.12-rc.4", "", "mise.toml", "0.2.12-rc.4", ProjectCLIFloor},
		{"0.2.12-rc.9.edge.20261214090000.g0123456789ab", "0.2.12-rc.4", "", "mise.toml", "0.2.12-rc.4", ProjectCLIFloor},
		{"0.2.12-rc.9", "0.2.12-rc.7.edge.20261210000000.g0123456789ab", "", "mise.toml", "0.2.12-rc.7.edge.20261210000000.g0123456789ab", "0.2.12-rc.9"},
		{"0.2.12-rc.9", "0.2.12-rc.8.edge.20261212170827.ge1a06e34772d", "", "mise.toml", "0.2.12-rc.8.edge.20261212170827.ge1a06e34772d", ""},
		{"0.2.12", "", "0.2.11", ".tool-versions", "0.2.11", "0.2.12"},
		{"0.2.12-rc.9", "0.2.12-rc.8", "0.2.12-rc.7", "mise.toml", "0.2.12-rc.8", ""},
		{"0.2.12-rc.9", "v0.2.12", "", "mise.toml", "v0.2.12", ""},
	} {
		CLIVersion = tc.running
		dir := t.TempDir()
		if tc.toml != "" {
			writePinFile(t, dir, "mise.toml", tc.toml)
		}
		if tc.tools != "" {
			writePinFile(t, dir, ".tool-versions", tc.tools)
		}
		pin, err := checkRootPin(dir)
		if err != nil || pin == nil || pin.File != tc.file || pin.Version != tc.version || pin.Update != tc.update {
			t.Fatalf("%+v: %+v %v", tc, pin, err)
		}
		if outdated := pin.Outdated(); (tc.update != "") != (outdated != "") || tc.update != "" && (!strings.Contains(outdated, tc.version) || !strings.Contains(outdated, ProjectCLIFloor) || !strings.Contains(outdated, tc.file)) {
			t.Fatalf("%+v: %q", tc, outdated)
		}
	}
	if pin, err := checkRootPin(t.TempDir()); pin != nil || err != nil {
		t.Fatalf("no pin: %+v %v", pin, err)
	}
}

func TestCheckRootPinRefusesWhatItCannotTell(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"latest":       {"mise.toml": "[tools]\n\"" + pinTool + "\" = \"latest\"\n"},
		"fuzzy":        {"mise.toml": "[tools]\n\"" + pinTool + "\" = \"0.2\"\n"},
		"prefix":       {"mise.toml": "[tools]\n\"" + pinTool + "\" = \"prefix:0.2.12\"\n"},
		"no version":   {"mise.toml": "[tools]\n\"" + pinTool + "\" = { os = [\"linux\"] }\n"},
		"broken":       {"mise.toml": "[tools\n"},
		"two names":    {"mise.toml": "[tools]\n\"" + pinTool + "\" = \"0.2.12-rc.8\"\n\"" + legacyCLIMiseTool + "\" = \"0.2.12-rc.7\"\n"},
		"two files":    {"mise.toml": "[tools]\n\"" + pinTool + "\" = \"0.2.12-rc.8\"\n", ".tool-versions": legacyCLIMiseTool + " 0.2.11\n"},
		"repeated":     {".tool-versions": pinTool + " 0.2.12-rc.8\n" + pinTool + " 0.2.12-rc.7\n"},
		"edge garbled": {"mise.toml": "[tools]\n\"" + pinTool + "\" = \"0.2.12-edge.x\"\n"},
	} {
		dir := t.TempDir()
		for file, content := range files {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_, err := checkRootPin(dir)
		if name == "broken" {
			if err == nil || !strings.Contains(err.Error(), "fix that file so mise can read it") || strings.Contains(err.Error(), "or later") {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), ProjectCLIFloor) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUpdateRootPinChangesOnlyTheVersion(t *testing.T) {
	for name, tc := range map[string]struct{ file, before, after string }{
		"string": {"mise.toml",
			"# the team's tools\n[tools]\nnode = \"22\"   # LTS\n\"" + pinTool + "\" = \"0.2.12-rc.4\" # pinned for the demo\n\n[env]\nMODE = \"0.2.12-rc.4\"\n\n[settings]\nexperimental = true\n",
			"# the team's tools\n[tools]\nnode = \"22\"   # LTS\n\"" + pinTool + "\" = \"0.2.12-rc.9\" # pinned for the demo\n\n[env]\nMODE = \"0.2.12-rc.4\"\n\n[settings]\nexperimental = true\n"},
		"comments quoting it": {"mise.toml",
			"# was \"0.2.12-rc.4\" before\n[tools]\n\"" + pinTool + "\" = \"0.2.12-rc.4\" # \"0.2.12-rc.4\" until the floor\n",
			"# was \"0.2.12-rc.4\" before\n[tools]\n\"" + pinTool + "\" = \"0.2.12-rc.9\" # \"0.2.12-rc.4\" until the floor\n"},
		"env first": {".mise.toml",
			"[env]\nMODE = \"0.2.12-rc.4\"\n[tools]\n'" + pinTool + "' = '0.2.12-rc.4'\n",
			"[env]\nMODE = \"0.2.12-rc.4\"\n[tools]\n'" + pinTool + "' = '0.2.12-rc.9'\n"},
		"table": {"mise.toml",
			"[tools]\n\"" + pinTool + "\" = { version = \"0.2.12-rc.4\", os = [\"macos\"] }\n",
			"[tools]\n\"" + pinTool + "\" = { version = \"0.2.12-rc.9\", os = [\"macos\"] }\n"},
		"list": {"mise.toml",
			"[tools]\n\"" + pinTool + "\" = [\"0.2.12-rc.4\", \"0.2.11\"]\n",
			"[tools]\n\"" + pinTool + "\" = [\"0.2.12-rc.9\", \"0.2.11\"]\n"},
		"tool-versions": {".tool-versions",
			"# shared\nnode 22\n" + pinTool + "   0.2.12-rc.4 # old\n",
			"# shared\nnode 22\n" + pinTool + "   0.2.12-rc.9 # old\n"},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, tc.file)
		if err := os.WriteFile(path, []byte(tc.before), 0o600); err != nil {
			t.Fatal(err)
		}
		pin := &RootPin{File: tc.file, Version: "0.2.12-rc.4", Minimum: ProjectCLIFloor, Update: "0.2.12-rc.9"}
		if err := updateRootPin(dir, pin); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != tc.after {
			t.Fatalf("%s: %v\n%s", name, err, data)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: mode %v %v", name, info.Mode(), err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 1 {
			t.Fatalf("%s: left %v", name, entries)
		}
	}
}

func TestUpdateRootPinKeepsALinkAndRechecks(t *testing.T) {
	dir, shared := t.TempDir(), t.TempDir()
	target := filepath.Join(shared, "mise.toml")
	writePinFile(t, shared, "mise.toml", "0.2.12-rc.7")
	if err := os.Symlink(target, filepath.Join(dir, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	writePinFile(t, dir, ".tool-versions", "0.2.12-rc.8")
	pin, err := checkRootPin(dir)
	if err != nil || pin.Update == "" || pin.File != "mise.toml" {
		t.Fatalf("%+v %v", pin, err)
	}

	writePinFile(t, shared, "mise.toml", "0.2.12-rc.6")
	if err := updateRootPin(dir, pin); err == nil || !strings.Contains(err.Error(), "changed since the plan") {
		t.Fatalf("a changed pin was updated: %v", err)
	}
	if sel, _ := readRootPin(dir); sel.value != "0.2.12-rc.6" {
		t.Fatalf("the refusal wrote %s", sel.value)
	}

	writePinFile(t, shared, "mise.toml", "0.2.12-rc.7")
	if err := updateRootPin(dir, pin); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(dir, "mise.toml")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v", err)
	}
	if sel, _ := readRootPin(dir); sel.value != pin.Update {
		t.Fatalf("selects %s after the update", sel.value)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, ".tool-versions")); string(data) != pinTool+" 0.2.12-rc.8\n" {
		t.Fatalf(".tool-versions changed: %s", data)
	}
	if got := offlineMise(t, dir, dir+":"+shared); got != "" && got != pin.Update {
		t.Fatalf("mise selects %s after the update", got)
	}
}

func TestPromotionChecksTheRootPinBeforeItStarts(t *testing.T) {
	saved := CLIVersion
	t.Cleanup(func() { CLIVersion = saved })
	CLIVersion = "0.2.12-rc.9"
	f := newPromoteFixture(t, false)
	misePin := filepath.Join(f.workspace, "mise.toml")
	staging := filepath.Join(f.workspace, promoteStaging)

	writePinFile(t, f.workspace, "mise.toml", "0.2.12-rc.7")
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil || plan.RootPin.Update != "0.2.12-rc.9" {
		t.Fatalf("%v %+v", err, plan.RootPin)
	}
	writePinFile(t, f.workspace, "mise.toml", "0.2.12-rc.6")
	if _, err := ApplyInit(plan); err == nil || !strings.Contains(err.Error(), "changed since the plan") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("a pin changed after the plan: %v", err)
	}
	if _, err := os.Lstat(staging); !os.IsNotExist(err) {
		t.Fatalf("the promotion started: %v", err)
	}

	writePinFile(t, f.workspace, "mise.toml", "0.2.12-rc.7")
	before := string(mustRead(t, misePin))
	if plan, err = PlanInit(InitOptions{Dir: f.source, Choice: InitPromote}); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(f.workspace, "notes.txt"), "not a collection\n", 0o644)
	if _, err := ApplyInit(plan); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("the parent folder changed after the plan: %v", err)
	}
	if got := string(mustRead(t, misePin)); got != before {
		t.Fatalf("a refused promotion updated the pin:\n%s", got)
	}
}

func TestResumedPromotionPlansTheRootPin(t *testing.T) {
	saved := CLIVersion
	t.Cleanup(func() { CLIVersion = saved })
	CLIVersion = "0.2.12-rc.9"
	f := newPromoteFixture(t, false)
	misePin := filepath.Join(f.workspace, "mise.toml")
	writePinFile(t, f.workspace, "mise.toml", "0.2.12-rc.7")
	plan, err := PlanInit(InitOptions{Dir: f.source, Choice: InitPromote})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("interrupted")
	promoteCheckpoint = func(at string) error {
		if at == "baseline" {
			return stop
		}
		return nil
	}
	t.Cleanup(func() { promoteCheckpoint = func(string) error { return nil } })
	if _, err := ApplyInit(plan); !errors.Is(err, stop) {
		t.Fatalf("not interrupted: %v", err)
	}
	promoteCheckpoint = func(string) error { return nil }
	if sel, _ := readRootPin(f.workspace); sel.value != "0.2.12-rc.9" {
		t.Fatalf("the interrupted promotion left %s", sel.value)
	}

	fixtureFile(t, misePin, "[tools]\n\""+pinTool+"\" = \"latest\"\n", 0o644)
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err == nil || !plan.Resumed || len(plan.Blocking) != 1 || !strings.Contains(err.Error(), "names no exact release") {
		t.Fatalf("a resumed promotion with an unclear pin: %v %+v", err, plan.Blocking)
	}

	writePinFile(t, f.workspace, "mise.toml", "0.2.12-rc.4")
	plan, err = PlanInit(InitOptions{Dir: f.workspace, Choice: InitPromote})
	if err != nil || !plan.Resumed || plan.RootPin.Update != "0.2.12-rc.9" || !slices.ContainsFunc(plan.Steps, func(s InitStep) bool { return s.Action == "update" && s.Path == misePin }) {
		t.Fatalf("resumed plan: %v %+v", err, plan.RootPin)
	}
	if _, err := ApplyInit(plan); err != nil {
		t.Fatalf("completing: %v", err)
	}
	if sel, _ := readRootPin(f.workspace); sel.value != "0.2.12-rc.9" {
		t.Fatalf("the completed promotion left %s", sel.value)
	}
}

func TestAttachNamesAnUnclearPinWithoutPinAdvice(t *testing.T) {
	dir := t.TempDir()
	fixtureFile(t, filepath.Join(dir, "mise.toml"), "[tools]\n\""+pinTool+"\" = \"latest\"\n", 0o644)
	pin, err := checkRootPin(dir)
	got := attachPinAge(pin, err)
	if !strings.Contains(got, "names no exact release") || strings.Contains(got, "or later") {
		t.Fatalf("%q", got)
	}
}

func TestRootPinWriteKeepsAnEditMadeAfterItWasPrepared(t *testing.T) {
	dir := t.TempDir()
	writePinFile(t, dir, "mise.toml", "0.2.12-rc.7")
	pin, err := checkRootPin(dir)
	if err != nil || pin.Update == "" {
		t.Fatalf("%+v %v", pin, err)
	}
	w, err := prepareRootPin(dir, pin)
	if err != nil {
		t.Fatal(err)
	}
	edited := "# edited meanwhile\n[tools]\n\"" + pinTool + "\" = \"0.2.12-rc.7\"\n"
	fixtureFile(t, filepath.Join(dir, "mise.toml"), edited, 0o644)
	if err := w.write(); err == nil || !strings.Contains(err.Error(), "changed while it was being updated") {
		t.Fatalf("an edit after the preparation was overwritten: %v", err)
	}
	if got := string(mustRead(t, filepath.Join(dir, "mise.toml"))); got != edited {
		t.Fatalf("the edited file changed:\n%s", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("left %v", entries)
	}
}

func TestUpdateRootPinKeepsFilesBesideItAndItsMode(t *testing.T) {
	dir := t.TempDir()
	writePinFile(t, dir, "mise.toml", "0.2.12-rc.7")
	if err := os.Chmod(filepath.Join(dir, "mise.toml"), 0o664); err != nil {
		t.Fatal(err)
	}
	neighbour := filepath.Join(dir, "mise.toml.taba-pin")
	fixtureFile(t, neighbour, "the user's own file\n", 0o644)
	pin, err := checkRootPin(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateRootPin(dir, pin); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, neighbour)); got != "the user's own file\n" {
		t.Fatalf("the file beside the pin changed: %q", got)
	}
	if info, err := os.Stat(filepath.Join(dir, "mise.toml")); err != nil || info.Mode().Perm() != 0o664 {
		t.Fatalf("mode %v %v", info.Mode(), err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("left %v", entries)
	}
}

func TestReadRootPinLeavesTheGeneratedSelectionToItsGenerator(t *testing.T) {
	dir := t.TempDir()
	generated := "[_.taba]\ngenerated = \"" + rootSelectionMarker + "\"\nharness = \"example-project\"\n\n[tools]\n\"" + pinTool + "\" = \"0.2.12-rc.4\"\n"
	fixtureFile(t, filepath.Join(dir, ".mise", "config.toml"), generated, 0o644)
	writePinFile(t, dir, ".tool-versions", "0.2.12-rc.4")
	if pin, err := checkRootPin(dir); pin != nil || err != nil {
		t.Fatalf("the generated selection was taken for a pin: %+v %v", pin, err)
	}
	writePinFile(t, dir, "mise.toml", "0.2.12-rc.7")
	pin, err := checkRootPin(dir)
	if err != nil || pin.File != "mise.toml" || !slices.Equal(pin.Shadowed, []string{".mise/config.toml", ".tool-versions"}) {
		t.Fatalf("%+v %v", pin, err)
	}
	if err := updateRootPin(dir, pin); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, filepath.Join(dir, ".mise", "config.toml"))); got != generated {
		t.Fatalf("the generated selection changed:\n%s", got)
	}

	for name, files := range map[string]map[string]string{
		"another tool name": {".tool-versions": legacyCLIMiseTool + " 0.2.11\n"},
		"unreadable":        {".config/mise/conf.d/a.toml": "[tools\n"},
	} {
		dir := t.TempDir()
		fixtureFile(t, filepath.Join(dir, ".mise", "config.toml"), generated, 0o644)
		for file, content := range files {
			fixtureFile(t, filepath.Join(dir, filepath.FromSlash(file)), content, 0o644)
		}
		_, err := checkRootPin(dir)
		if err == nil {
			t.Errorf("%s below the generated selection was not refused", name)
			continue
		}
		if name == "another tool name" && !strings.HasSuffix(err.Error(), "; remove "+legacyCLIMiseTool+" from .tool-versions and rerun") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUpdateRootPinMovesEveryMatchingEntry(t *testing.T) {
	for name, tc := range map[string]struct{ file, before, after string }{
		"two names": {"mise.toml",
			"[tools]\n\"" + pinTool + "\" = \"0.2.12-rc.4\"\n\"" + legacyCLIMiseTool + "\" = \"0.2.12-rc.4\"\n",
			"[tools]\n\"" + pinTool + "\" = \"0.2.12-rc.9\"\n\"" + legacyCLIMiseTool + "\" = \"0.2.12-rc.9\"\n"},
		"same line twice": {".tool-versions",
			pinTool + " 0.2.12-rc.4\nnode 22\n" + pinTool + " 0.2.12-rc.4\n",
			pinTool + " 0.2.12-rc.9\nnode 22\n" + pinTool + " 0.2.12-rc.9\n"},
	} {
		dir := t.TempDir()
		fixtureFile(t, filepath.Join(dir, tc.file), tc.before, 0o644)
		pin, err := checkRootPin(dir)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		pin.Update = "0.2.12-rc.9"
		if err := updateRootPin(dir, pin); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := string(mustRead(t, filepath.Join(dir, tc.file))); got != tc.after {
			t.Fatalf("%s:\n%s", name, got)
		}
	}
}
