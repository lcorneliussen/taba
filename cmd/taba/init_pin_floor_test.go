package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

const pinTool = "github:lcorneliussen/taba"

var cli = branding.Name()

func pinToml(version string) string {
	return "# the team's tools\n[tools]\n\"" + pinTool + "\" = \"" + version + "\" # kept\n\n[settings]\nexperimental = true\n"
}

func runningCLI(t *testing.T, v string) {
	t.Helper()
	saved := version
	t.Cleanup(func() { version = saved })
	version = v
}

func offlineMiseIn(t *testing.T, mise, dir, trusted string) string {
	t.Helper()
	if mise == "" {
		t.Log("mise is not on PATH: members are not checked against mise")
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

func misePath() string {
	path, _ := exec.LookPath("mise")
	return path
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func hasStep(plan taba.InitPlan, action, path string) bool {
	return slices.ContainsFunc(plan.Steps, func(s taba.InitStep) bool { return s.Action == action && s.Path == path })
}

func TestPromoteUpdatesARootPinTooOldForTheProject(t *testing.T) {
	mise := misePath()
	workspace, source := newPromoteFixture(t, false)
	runningCLI(t, "0.2.12-rc.9")
	leaveCollectionEnv(t, source)
	if _, _, err := initCLI(t, workspace, "new", "--standalone", "other", "api", "--json"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(workspace, "other")
	misePin, toolVersions := filepath.Join(workspace, "mise.toml"), filepath.Join(workspace, ".tool-versions")
	writeFile(t, misePin, pinToml("0.2.12-rc.7"))
	writeFile(t, toolVersions, pinTool+" 0.2.12-rc.8\n")
	for _, member := range []string{source, other} {
		if got := offlineMiseIn(t, mise, member, workspace); got != "" && got != "0.2.12-rc.7" {
			t.Fatalf("mise selects %s in %s before the promotion", got, member)
		}
	}
	before := treeOf(t, workspace)

	out, _, err := initCLI(t, workspace, "init", "--promote", "--dry-run", "--json")
	plan := decodeInit(t, out).Data
	want := taba.RootPin{File: "mise.toml", Version: "0.2.12-rc.7", Shadowed: []string{".tool-versions"}, Minimum: taba.ProjectCLIFloor, Update: "0.2.12-rc.9"}
	if err != nil || plan.RootPin == nil || plan.RootPin.File != want.File || plan.RootPin.Version != want.Version || plan.RootPin.Minimum != want.Minimum || plan.RootPin.Update != want.Update || !slices.Equal(plan.RootPin.Shadowed, want.Shadowed) {
		t.Fatalf("root pin: %v %+v", err, plan.RootPin)
	}
	if plan.KeptVersion != "0.2.12-rc.7" || plan.Promote.KeptVersion != "0.2.12-rc.7" {
		t.Fatalf("kept versions %q and %q, but mise selects 0.2.12-rc.7", plan.KeptVersion, plan.Promote.KeptVersion)
	}
	if !hasStep(plan, "update", misePin) || hasStep(plan, "keep", misePin) || !slices.ContainsFunc(plan.Steps, func(s taba.InitStep) bool {
		return s.Action == "keep" && s.Path == toolVersions && strings.Contains(s.Detail, "mise prefers mise.toml") && !strings.Contains(s.Detail, "0.2.12")
	}) {
		t.Fatalf("steps: %+v", plan.Steps)
	}
	for _, args := range [][]string{{"--dry-run"}, {"--dry-run", "--verbose"}} {
		text, _, err := initCLI(t, workspace, append([]string{"init", "--promote"}, args...)...)
		for _, want := range []string{
			"(selects " + cli + " 0.2.12-rc.7)",
			"Pin: mise.toml selects " + cli + " 0.2.12-rc.7, older than 0.2.12-rc.8, the first release that can run a local project; the plan moves it to 0.2.12-rc.9",
		} {
			if err != nil || !strings.Contains(text, want) {
				t.Fatalf("%v lacks %q: %v\n%s", args, want, err, text)
			}
		}
	}
	if _, _, err := initCLI(t, workspace, "init", "--promote"); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("an unconfirmed promotion: %v", err)
	}
	if after := treeOf(t, workspace); !slices.Equal(before, after) || readText(t, misePin) != pinToml("0.2.12-rc.7") {
		t.Fatalf("the dry runs or the unconfirmed run changed files:\nbefore %v\nafter  %v", before, after)
	}

	if out, _, err := initCLI(t, workspace, "init", "--promote", "--yes"); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if got := readText(t, misePin); got != pinToml("0.2.12-rc.9") {
		t.Fatalf("mise.toml after the promotion:\n%s", got)
	}
	if got := readText(t, toolVersions); got != pinTool+" 0.2.12-rc.8\n" {
		t.Fatalf(".tool-versions changed:\n%s", got)
	}
	for _, member := range []string{source, other} {
		if root := memberOf(t, member); root != workspace {
			t.Fatalf("%s belongs to %s", member, root)
		}
		if got := offlineMiseIn(t, mise, member, workspace); got != "" && got != "0.2.12-rc.9" {
			t.Fatalf("mise selects %s in %s after the promotion", got, member)
		}
	}
}

func TestPromoteKeepsARootPinThatRunsTheProject(t *testing.T) {
	mise := misePath()
	workspace, source := newPromoteFixture(t, false)
	runningCLI(t, "0.2.12-rc.9")
	misePin, toolVersions := filepath.Join(workspace, "mise.toml"), filepath.Join(workspace, ".tool-versions")
	writeFile(t, toolVersions, pinTool+" 0.2.12-rc.7\n")
	for version, update := range map[string]string{
		"0.2.10":      "0.2.12-rc.9",
		"0.2.11":      "0.2.12-rc.9",
		"0.2.12-rc.4": "0.2.12-rc.9",
		"0.2.12-rc.7": "0.2.12-rc.9",
		"0.2.12-edge.20261211141329.g727462b0c188":      "0.2.12-rc.9",
		"0.2.12-edge.20261213090000.g0123456789ab":      "",
		"0.2.12-rc.7.edge.20261210000000.g0123456789ab": "0.2.12-rc.9",
		"0.2.12-rc.8.edge.20261212170827.ge1a06e34772d": "",
		"0.2.13-0.edge.20261220000000.g0123456789ab":    "",
		"0.2.12-rc.8": "",
		"0.2.12-rc.9": "",
		"0.2.12":      "",
		"0.2.13-rc.1": "",
	} {
		writeFile(t, misePin, pinToml(version))
		out, _, err := initCLI(t, source, "init", "--promote", "--dry-run", "--json")
		plan := decodeInit(t, out).Data
		if err != nil || plan.RootPin == nil || plan.RootPin.File != "mise.toml" || plan.RootPin.Version != version || plan.RootPin.Update != update || hasStep(plan, "update", misePin) != (update != "") {
			t.Fatalf("%s: %v %+v", version, err, plan.RootPin)
		}
		text, _, err := initCLI(t, source, "init", "--promote", "--dry-run")
		if err != nil || strings.Contains(text, "Pin:") != (update != "") {
			t.Fatalf("%s: %v\n%s", version, err, text)
		}
		if update == "" && !strings.Contains(text, "where mise.toml selects "+cli+" "+version) {
			t.Fatalf("%s: the summary does not name the pin\n%s", version, text)
		}
	}

	writeFile(t, misePin, pinToml("0.2.12-rc.8"))
	if out, _, err := initCLI(t, source, "init", "--promote", "--yes"); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if readText(t, misePin) != pinToml("0.2.12-rc.8") || readText(t, toolVersions) != pinTool+" 0.2.12-rc.7\n" {
		t.Fatal("a pin that runs the project was changed")
	}
	if got := offlineMiseIn(t, mise, source, workspace); got != "" && got != "0.2.12-rc.8" {
		t.Fatalf("mise selects %s in the member", got)
	}
}

func TestPromoteRefusesARootPinItCannotTell(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	for _, content := range []string{
		"[tools]\n\"" + pinTool + "\" = \"latest\"\n",
		"[tools]\n\"" + pinTool + "\" = \"0.2\"\n",
		"[tools\n",
	} {
		writeFile(t, filepath.Join(workspace, "mise.toml"), content)
		before := treeOf(t, workspace)
		out, _, err := initCLI(t, source, "init", "--promote", "--dry-run", "--json")
		plan := decodeInit(t, out).Data
		advice := taba.ProjectCLIFloor + " or later"
		if content == "[tools\n" {
			advice = "fix that file so mise can read it"
		}
		if err == nil || !strings.Contains(err.Error(), advice) || !slices.ContainsFunc(plan.Blocking, func(b string) bool { return strings.Contains(b, advice) }) {
			t.Fatalf("%q: %v %v", content, err, plan.Blocking)
		}
		if _, _, err := initCLI(t, source, "init", "--promote", "--yes"); err == nil {
			t.Fatalf("%q was promoted", content)
		}
		if after := treeOf(t, workspace); !slices.Equal(before, after) || readText(t, filepath.Join(workspace, "mise.toml")) != content {
			t.Fatalf("%q: the refusal changed files", content)
		}
	}
}

func TestJoinUpdatesAnOutdatedRootPin(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	runningCLI(t, "0.2.12-rc.9")
	if _, _, err := initCLI(t, source, "init", "--promote", "--yes"); err != nil {
		t.Fatal(err)
	}
	leaveCollectionEnv(t, source)
	if _, _, err := initCLI(t, workspace, "new", "--standalone", "late", "api", "--json"); err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(workspace, "late")
	misePin := filepath.Join(workspace, "mise.toml")
	writeFile(t, misePin, "[tools]\n\""+pinTool+"\" = \"latest\"\n")
	unclear := treeOf(t, workspace)
	if out, _, err := initCLI(t, late, "init", "--join", "--yes", "--json"); err == nil || !strings.Contains(err.Error(), "names no exact release") || len(decodeInit(t, out).Data.Blocking) == 0 {
		t.Fatalf("join with an unclear pin: %v\n%s", err, out)
	}
	if after := treeOf(t, workspace); !slices.Equal(unclear, after) {
		t.Fatal("a refused join changed files")
	}
	writeFile(t, misePin, pinToml("0.2.12-rc.4"))
	if err := os.Chmod(misePin, 0o664); err != nil {
		t.Fatal(err)
	}
	neighbour := misePin + ".taba-pin"
	writeFile(t, neighbour, "the user's own file\n")
	before := treeOf(t, workspace)

	out, _, err := initCLI(t, workspace, "init", "--join", "--dry-run", "--json")
	plan := decodeInit(t, out).Data
	if err != nil || plan.RootPin.Outdated() == "" || plan.RootPin.Update != "0.2.12-rc.9" || len(plan.Steps) == 0 || plan.Steps[0].Action != "update" || plan.Steps[0].Path != misePin {
		t.Fatalf("join plan: %v %+v %+v", err, plan.RootPin, plan.Steps)
	}
	text, _, err := initCLI(t, late, "init", "--join", "--dry-run")
	if err != nil || !strings.Contains(text, "Pin: mise.toml selects "+cli+" 0.2.12-rc.4, older than 0.2.12-rc.8") || !strings.Contains(text, "update   mise.toml — ") {
		t.Fatalf("join text: %v\n%s", err, text)
	}
	if after := treeOf(t, workspace); !slices.Equal(before, after) {
		t.Fatal("the dry run changed files")
	}
	if out, _, err := initCLI(t, late, "init", "--join", "--yes"); err != nil || !strings.Contains(out, "done: joined late") {
		t.Fatalf("join: %v\n%s", err, out)
	}
	if got := readText(t, misePin); got != pinToml("0.2.12-rc.9") {
		t.Fatalf("mise.toml after the join:\n%s", got)
	}
	if info, err := os.Stat(misePin); err != nil || info.Mode().Perm() != 0o664 {
		t.Fatalf("mise.toml mode after the join: %v %v", info.Mode(), err)
	}
	if got := readText(t, neighbour); got != "the user's own file\n" {
		t.Fatalf("the file beside the pin after the join: %q", got)
	}
}

func TestAttachNamesTheAgeOfARootOverride(t *testing.T) {
	base := initEnv(t)
	root, appRemote := adoptFixture(t, base)
	if _, _, err := initCLI(t, root, "init", "--adopt", "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	project := adoptProjectRepository(t, base, "example-project", appRemote)
	misePin, toolVersions := filepath.Join(root, "mise.toml"), filepath.Join(root, ".tool-versions")
	writeFile(t, misePin, pinToml("0.2.12-rc.7"))
	writeFile(t, toolVersions, pinTool+" 0.2.12-rc.8\n")
	before := treeOf(t, root)

	out, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json")
	plan := decodeInit(t, out).Data
	if err == nil || !strings.Contains(err.Error(), "pins "+cli+" in .tool-versions, mise.toml, which overrides .mise/config.toml; mise.toml selects "+cli+" 0.2.12-rc.7, older than 0.2.12-rc.8") ||
		!strings.Contains(err.Error(), "remove the CLI pin there before attaching") {
		t.Fatalf("attach with an old override: %v", err)
	}
	if plan.RootPin == nil || plan.RootPin.File != "mise.toml" || plan.RootPin.Version != "0.2.12-rc.7" || plan.RootPin.Minimum != taba.ProjectCLIFloor {
		t.Fatalf("root pin: %+v", plan.RootPin)
	}
	text, _, _ := initCLI(t, root, "init", "--remote", project, "--dry-run")
	if !strings.Contains(text, "Pin: mise.toml selects "+cli+" 0.2.12-rc.7, older than 0.2.12-rc.8, the first release that can run a local project; remove the CLI pin there before attaching") {
		t.Fatalf("attach text:\n%s", text)
	}

	writeFile(t, misePin, pinToml("0.2.12-rc.9"))
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err == nil || !strings.Contains(err.Error(), "mise selects "+cli+" 0.2.12-rc.9 from mise.toml there; remove the CLI pin there before attaching") {
		t.Fatalf("attach with a current override: %v", err)
	}
	writeFile(t, misePin, pinToml("0.2.12-rc.7"))
	if after := treeOf(t, root); !slices.Equal(before, after) {
		t.Fatalf("a refused attach changed files:\nbefore %v\nafter  %v", before, after)
	}
	for _, path := range []string{misePin, toolVersions} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if out, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json"); err != nil || decodeInit(t, out).Data.RootPin != nil {
		t.Fatalf("attach without an override: %v\n%s", err, out)
	}
}
