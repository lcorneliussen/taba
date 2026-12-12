package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

const rootPin = "[tools]\n\"github:lcorneliussen/taba\" = \"0.2.13\"\n"

// legacySettings is the settings file name before taba.toml.
const legacySettings = "wtc.toml" // taba:allow-wtc: promotion and doctor handle the legacy settings file

type doctorRows struct {
	OK   bool             `json:"ok"`
	Data []map[string]any `json:"data"`
}

func doctorJSON(t *testing.T, dir string) (doctorRows, error) {
	t.Helper()
	out, _, err := initCLI(t, dir, "doctor", "--json")
	var rows doctorRows
	if jsonErr := json.Unmarshal([]byte(out), &rows); jsonErr != nil {
		t.Fatalf("doctor --json in %s: %v\n%s", dir, jsonErr, out)
	}
	return rows, err
}

func doctorRow(t *testing.T, rows doctorRows, name string) map[string]any {
	t.Helper()
	for _, row := range rows.Data {
		if row["name"] == name {
			return row
		}
	}
	t.Fatalf("no %s row in %+v", name, rows.Data)
	return nil
}

func envVersion(t *testing.T, dir string) taba.VersionSelection {
	t.Helper()
	out, _, err := initCLI(t, dir, "env", "version", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Data taba.VersionSelection `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("env version --json: %v\n%s", err, out)
	}
	return env.Data
}

// assertInheritedVersion checks that a member of the local project at root
// takes its CLI release from the root's mise.toml, in doctor and env version.
func assertInheritedVersion(t *testing.T, root, member string) {
	t.Helper()
	rows, _ := doctorJSON(t, member)
	if row := doctorRow(t, rows, "version"); row["ok"] != true {
		t.Fatalf("member version row: %+v", row)
	}
	s := envVersion(t, member)
	pin := filepath.Join(root, "mise.toml")
	if len(s.Drift()) != 0 || s.Authority.State != "inherited" || s.Authority.File != pin || s.Selected != "0.2.13" || s.SelectedBy != pin {
		t.Fatalf("env version in the member: %+v", s)
	}
}

// TestDoctorChecksALocalProjectFromItsRoot755: a root pin present before
// --local keeps init from writing .taba-version; doctor at the root then
// reports the project, and the member inherits the pin without drift, like a
// project whose pin file was written by init.
func TestDoctorChecksALocalProjectFromItsRoot755(t *testing.T) {
	base := initEnv(t)
	version = "0.2.13"
	root := filepath.Join(base, "project")
	writeFile(t, filepath.Join(root, "mise.toml"), rootPin)
	if _, _, err := initCLI(t, root, "init", "--local", "--yes"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".taba", "config", ".taba-version")); !os.IsNotExist(err) {
		t.Fatalf("init pinned the CLI a second time: %v", err)
	}

	out, _, err := initCLI(t, root, "doctor")
	if err != nil {
		t.Fatalf("doctor at the root of a fresh project: %v\n%s", err, out)
	}
	for _, want := range []string{"local project at " + root, "0 repositories in .taba/config/repos.yml", filepath.Join(root, "mise.toml") + " selects 0.2.13; the project's collections inherit it", "none yet"} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor at the root lacks %q:\n%s", want, out)
		}
	}

	if _, _, err := initCLI(t, root, "new", "one", "--json"); err != nil {
		t.Fatal(err)
	}
	member := filepath.Join(root, "one")
	rows, err := doctorJSON(t, root)
	if err != nil || !rows.OK {
		t.Fatalf("doctor --json at the root: %v %+v", err, rows)
	}
	if row := doctorRow(t, rows, "member one"); row["ok"] != true || row["collection"] != member {
		t.Fatalf("member row: %+v", row)
	}
	if row := doctorRow(t, rows, "version"); row["ok"] != true {
		t.Fatalf("project version row: %+v", row)
	}
	if rows, err := doctorJSON(t, member); err != nil || doctorRow(t, rows, "registry")["ok"] != true {
		t.Fatalf("doctor in a member of a project without repositories: %v %+v", err, rows)
	}
	assertInheritedVersion(t, root, member)
	for _, dir := range []string{root, member} {
		if out, _, err := initCLI(t, dir, "doctor", "--all"); err != nil || !strings.Contains(out, "\none\n") || !strings.Contains(out, "1 collection(s): 1 with nothing left to migrate by hand") {
			t.Fatalf("doctor --all from %s: %v\n%s", dir, err, out)
		}
	}

	// A pin added after init is what init writes without a root pin.
	writeFile(t, filepath.Join(root, ".taba", "config", ".taba-version"), "0.2.13\n")
	if _, _, err := initCLI(t, member, "env", "setup"); err != nil {
		t.Fatal(err)
	}
	if s := envVersion(t, member); len(s.Drift()) != 0 || s.Authority.State != "current" || s.SelectedBy != "mise.toml" {
		t.Fatalf("env version with a project pin file: %+v", s)
	}

	writeFile(t, filepath.Join(root, ".taba", "config", ".taba-version"), "0.2.12\n")
	rows, err = doctorJSON(t, root)
	if err != nil || doctorRow(t, rows, "version")["ok"] != true || doctorRow(t, rows, "member one")["state"] != "drift" {
		t.Fatalf("a member behind the project pin: %v %+v", err, rows)
	}
	// Once the member selects the pin, the release running at the root is not its drift.
	if _, _, err := initCLI(t, member, "env", "setup"); err != nil {
		t.Fatal(err)
	}
	if rows, err = doctorJSON(t, root); err != nil || doctorRow(t, rows, "member one")["ok"] != true {
		t.Fatalf("a member on another release than the root runs: %v %+v", err, rows)
	}
}

func TestDoctorAtALocalProjectRootWithoutAPin755(t *testing.T) {
	base := initEnv(t)
	version = "dev"
	root := filepath.Join(base, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "init", "--local", "--yes"); err != nil {
		t.Fatal(err)
	}
	rows, err := doctorJSON(t, root)
	if err != nil {
		t.Fatalf("a missing pin failed doctor at the root: %v", err)
	}
	if row := doctorRow(t, rows, "version"); row["ok"] != false || !strings.Contains(row["detail"].(string), "the project pins no CLI release") {
		t.Fatalf("version row without a pin: %+v", row)
	}
}

// TestPromotionAdoptsTheTabaConfigNameAndLeavesBackups755: promotion turns
// the collection's legacy settings file into the project's taba.toml, leaves a backup
// beside it in the collection, and the promoted member inherits the root pin.
func TestPromotionAdoptsTheTabaConfigNameAndLeavesBackups755(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	version = "0.2.13"
	writeFile(t, filepath.Join(workspace, "mise.toml"), rootPin)
	own := filepath.Join(source, taba.AdHocConfigDir)
	settings := "[status]\nreturn_merged = false\n"
	writeFile(t, filepath.Join(own, legacySettings), settings)
	writeFile(t, filepath.Join(own, legacySettings+".bak"), "# the user's copy\n")
	writeFile(t, filepath.Join(own, "hooks", "init.sh~"), "# an editor's copy\n")

	out, _, err := initCLI(t, source, "init", "--promote", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(workspace, ".taba", "config")
	planned := map[string]string{}
	for _, s := range decodeInit(t, out).Data.Steps {
		planned[s.Path] = s.Action
	}
	for path, action := range map[string]string{
		filepath.Join(config, "taba.toml"):        "rename",
		filepath.Join(own, legacySettings+".bak"): "keep",
		filepath.Join(own, "hooks", "init.sh~"):   "keep",
		filepath.Join(config, ".taba-version"):    "",
		filepath.Join(workspace, "mise.toml"):     "keep",
	} {
		if planned[path] != action {
			t.Errorf("plan step for %s: %q, want %q", path, planned[path], action)
		}
	}
	if _, _, err := initCLI(t, source, "init", "--promote", "--yes"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(config, "taba.toml")); err != nil || string(data) != settings {
		t.Fatalf("project settings: %v %q", err, data)
	}
	for _, name := range []string{legacySettings, legacySettings + ".bak", filepath.Join("hooks", "init.sh~")} {
		if _, err := os.Lstat(filepath.Join(config, name)); !os.IsNotExist(err) {
			t.Errorf("%s reached the project configuration: %v", name, err)
		}
	}
	for name, content := range map[string]string{legacySettings + ".bak": "# the user's copy\n", filepath.Join("hooks", "init.sh~"): "# an editor's copy\n"} {
		if data, err := os.ReadFile(filepath.Join(own, name)); err != nil || string(data) != content {
			t.Errorf("%s was not left with the collection: %v %q", name, err, data)
		}
	}
	if root := memberOf(t, source); root != workspace {
		t.Fatalf("source belongs to %s", root)
	}
	leaveCollectionEnv(t, source)
	rows, err := doctorJSON(t, workspace)
	if err != nil || !rows.OK || doctorRow(t, rows, "conventions")["ok"] != true || doctorRow(t, rows, "version")["ok"] != true {
		t.Fatalf("doctor at the promoted root: %v %+v", err, rows)
	}
	// The ad-hoc collection's old scope file name is its own to migrate; the CLI pin is fine.
	if row := doctorRow(t, rows, "member source"); row["state"] != "migrate" || strings.Contains(row["detail"].(string), "version") {
		t.Fatalf("promoted member row: %+v", row)
	}
	loadGeneratedEnv(t, source)
	assertInheritedVersion(t, workspace, source)

	// A settings file under the old name gets advice a plain folder can follow.
	writeFile(t, filepath.Join(config, legacySettings), settings)
	leaveCollectionEnv(t, source)
	out, _, _ = initCLI(t, workspace, "doctor")
	if !strings.Contains(out, "`mv "+legacySettings+" taba.toml` in the project's `.taba/config`") || !strings.Contains(out, ".taba/config/"+legacySettings) || strings.Contains(out, "git mv") {
		t.Fatalf("migration advice at the root:\n%s", out)
	}
	// With the old names turned off, that convention fails doctor at the root as in a member.
	t.Setenv("TABA_WTC_COMPAT", "off") // taba:allow-wtc: the compat switch
	if rows, err := doctorJSON(t, workspace); err == nil || rows.OK || doctorRow(t, rows, "conventions")["ok"] != false {
		t.Fatalf("doctor at the root with the old names off: %v %+v", err, rows)
	}
}

// TestJoinRefusesBackupFilesItWouldRemove755: joining removes a collection's
// configuration folder, so a backup in it blocks the join instead of being
// lost, even when the project has a copy of the same name.
func TestJoinRefusesBackupFilesItWouldRemove755(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	leaveCollectionEnv(t, source)
	if _, _, err := initCLI(t, workspace, "new", "--standalone", "other", "api", "--json"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(source, taba.AdHocConfigDir, "taba.toml"), "[status]\nreturn_merged = false\n")
	for _, dir := range []string{source, filepath.Join(workspace, "other")} {
		writeFile(t, filepath.Join(dir, taba.AdHocConfigDir, "notes.bak"), "kept\n")
	}
	_, _, err := initCLI(t, workspace, "init", "--promote", "--dry-run", "--json")
	if err == nil || !strings.Contains(err.Error(), "other: notes.bak in its configuration is a backup or editor file") {
		t.Fatalf("promotion with a joining collection's backup: %v", err)
	}
}
