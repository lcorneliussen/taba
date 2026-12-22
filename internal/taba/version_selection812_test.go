package taba

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const marker812 = "synthetic-content-marker"

func miseAccepts812(t *testing.T, dir, trusted string) (accepts, checked bool) {
	t.Helper()
	mise, err := exec.LookPath("mise")
	if err != nil {
		return false, false
	}
	state := t.TempDir()
	cmd := exec.Command(mise, "ls", "--current", "--json")
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "HOME=" + filepath.Join(state, "home"),
		"MISE_DATA_DIR=" + filepath.Join(state, "data"), "MISE_CONFIG_DIR=" + filepath.Join(state, "config"),
		"MISE_STATE_DIR=" + filepath.Join(state, "state"), "MISE_CACHE_DIR=" + filepath.Join(state, "cache"),
		"MISE_GLOBAL_CONFIG_FILE=" + filepath.Join(state, "none.toml"),
		"MISE_OFFLINE=1", "MISE_TRUSTED_CONFIG_PATHS=" + trusted,
	}
	return cmd.Run() == nil, true
}

func assertUnreadable812(t *testing.T, s VersionSelection, shown string) {
	t.Helper()
	if s.Selected != "" || s.SelectedBy != "" || s.Inherited != nil || len(s.Overrides) != 0 {
		t.Fatalf("a version is reported as selected beside unreadable %s: %+v", shown, s)
	}
	if len(s.Drift()) == 0 || s.Notices[0].Kind != VersionConfigUnreadable || s.Notices[0].Text != "mise cannot read "+shown+", so it selects no CLI release" {
		t.Fatalf("the first notice does not name %s: %+v", shown, s.Notices)
	}
	for _, n := range s.Notices {
		if strings.Contains(n.Text+n.Next, marker812) {
			t.Fatalf("a notice shows file contents: %+v", n)
		}
	}
}

func TestEveryMalformedMiseFileStopsTheSelection812(t *testing.T) {
	for _, name := range pinOrder789 {
		content := "[tools\n# " + marker812 + "\n"
		if name == ".tool-versions" {
			content = "node \xff" + marker812 + "\n"
		}
		root, atRoot, member := localProject789(t, "0.2.12")
		pin := "mise.toml"
		if name == pin {
			pin = ".mise.toml"
		}
		writePinFile(t, root, pin, "0.2.12")
		file := filepath.Join(root, filepath.FromSlash(name))
		fixtureFile(t, file, content, 0o644)
		if accepts, checked := miseAccepts812(t, member.collection, root); checked && accepts {
			t.Fatalf("mise accepts malformed %s", name)
		}
		for _, in := range []versionSelectionInputs{atRoot, member} {
			s := observeVersionSelection(in)
			assertUnreadable812(t, s, file)
			if s.Authority != (VersionSource{File: file, State: "unreadable"}) {
				t.Fatalf("%s: authority %+v", name, s.Authority)
			}
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != content {
			t.Fatalf("%s changed: %v", name, err)
		}

		removePin789(t, root, name)
		for _, in := range []versionSelectionInputs{atRoot, member} {
			if s := observeVersionSelection(in); len(s.Notices) != 0 || s.Selected != "0.2.12" || s.SelectedBy != filepath.Join(root, pin) {
				t.Fatalf("%s removed: %+v", name, s)
			}
		}
	}
}

func TestMemberFileStopsOnlyTheMember812(t *testing.T) {
	for _, name := range []string{"mise.local.toml", "mise.toml", ".config/mise/conf.d/a.toml"} {
		root, atRoot, member := localProject789(t, "0.2.12")
		pin := filepath.Join(root, "mise.toml")
		writePinFile(t, root, "mise.toml", "0.2.12")
		writePinFile(t, member.collection, ".mise.local.toml", "0.2.11")
		fixtureFile(t, filepath.Join(member.collection, filepath.FromSlash(name)), "[tools\n# "+marker812+"\n", 0o644)
		s := observeVersionSelection(member)
		assertUnreadable812(t, s, filepath.FromSlash(name))
		if s.Authority.File != pin || s.Authority.Version != "0.2.12" {
			t.Fatalf("%s: the project pin is lost: %+v", name, s.Authority)
		}
		if s := observeVersionSelection(atRoot); len(s.Notices) != 0 || s.SelectedBy != pin {
			t.Fatalf("%s: a member file reached the root: %+v", name, s)
		}
	}
}

func TestEnclosingAndGlobalFilesStopTheSelection812(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "project")
	member := filepath.Join(root, "one")
	config := filepath.Join(root, ".taba", "config")
	writePinFile(t, root, "mise.toml", "0.2.12")
	for _, dir := range []string{member, config} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	global := filepath.Join(outer, "global", "config.toml")
	inputs := []versionSelectionInputs{
		{harness: config, projectRoot: root, running: "0.2.12", globalFile: global},
		{harness: config, projectRoot: root, running: "0.2.12", globalFile: global, collection: member},
		{running: "0.2.12", globalFile: global, collection: member},
	}
	for _, file := range []string{filepath.Join(outer, "mise.toml"), global} {
		fixtureFile(t, file, "[tools\n# "+marker812+"\n", 0o644)
		for _, in := range inputs {
			assertUnreadable812(t, observeVersionSelection(in), file)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}

	shared := filepath.Join(outer, ".config", "mise", "config.toml")
	fixtureFile(t, shared, "[tools\n", 0o644)
	in := inputs[1]
	in.globalFile = shared
	s := observeVersionSelection(in)
	assertUnreadable812(t, s, shared)
	if len(s.Notices) != 1 {
		t.Fatalf("the global file is reported twice: %+v", s.Notices)
	}
}

func TestHarnessCollectionReportsAnUnreadableFile812(t *testing.T) {
	for _, name := range []string{"mise.toml", "mise.local.toml"} {
		f := newVersionFixture(t, "0.2.12")
		f.install(t, "0.2.12", "0.2.13")
		fixtureFile(t, filepath.Join(f.in.collection, name), "[tools\n# "+marker812+"\n", 0o644)
		s := observeVersionSelection(f.in)
		assertUnreadable812(t, s, name)
		if len(s.Notices) != 1 || s.Authority.Version != "0.2.12" {
			t.Fatalf("%s: %+v", name, s)
		}
		outcome, reason, next := resolvedCLIRow(s, nil, false)
		if outcome != "needs-owner" || !strings.Contains(reason, "mise cannot read "+name) || !strings.HasSuffix(next, "repair or remove that file") {
			t.Fatalf("%s: rollout row %s %q %q", name, outcome, reason, next)
		}
	}
}

func TestUnreadableFollowsWhatMiseAccepts812(t *testing.T) {
	for content, accepted := range map[string]bool{
		"":                           true,
		"[env]\nEXAMPLE = \"yes\"\n": true,
		"unknown = 1\n":              true,
		"\xef\xbb\xbf[env]\r\nEXAMPLE = \"yes\"\r\n":     true,
		"[tools]\nnode = [\"20\", {version = \"22\"}]\n": true,
		"[[tools.node]]\nversion = \"22\"\n":             true,
		"[tools]\nnode = {\n  version = \"22\",\n}\n":    true,
		"[tools\n":                      false,
		"tools = \"x\"\n":               false,
		"[tools]\nnode = 5\n":           false,
		"[tools]\nnode = true\n":        false,
		"[tools]\nnode = [5]\n":         false,
		"[env]\nA = \"1\"\nA = \"2\"\n": false,
		"[env]\nEXAMPLE = \"\xff\"\n":   false,
	} {
		root, atRoot, member := localProject789(t, "0.2.12")
		writePinFile(t, root, "mise.toml", "0.2.12")
		fixtureFile(t, filepath.Join(root, "mise.local.toml"), content, 0o644)
		if got, checked := miseAccepts812(t, root, root); checked && got != accepted {
			t.Fatalf("%q: mise accepts %v, want %v", content, got, accepted)
		}
		for _, in := range []versionSelectionInputs{atRoot, member} {
			s := observeVersionSelection(in)
			if rejected := slices.Contains(noticeKinds(s), VersionConfigUnreadable); rejected == accepted || (s.Selected == "0.2.12") != accepted {
				t.Fatalf("%q: %+v", content, s)
			}
		}
	}
}

func TestPathsMiseSkipsAreNotUnreadable812(t *testing.T) {
	root, atRoot, _ := localProject789(t, "0.2.12")
	writePinFile(t, root, "mise.toml", "0.2.12")
	fixtureFile(t, filepath.Join(root, "mise"), "[tools\n", 0o644)
	fixtureFile(t, filepath.Join(root, ".config", "mise", "conf.d", "a.tml"), "[tools\n", 0o644)
	if err := os.Mkdir(filepath.Join(root, "mise.local.toml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "absent"), filepath.Join(root, ".mise.local.toml")); err != nil {
		t.Fatal(err)
	}
	if accepts, checked := miseAccepts812(t, root, root); checked && !accepts {
		t.Fatal("mise rejects the fixture")
	}
	if s := observeVersionSelection(atRoot); len(s.Notices) != 0 || s.Selected != "0.2.12" {
		t.Fatalf("%+v", s)
	}
}

func TestFileWithoutReadPermissionIsUnreadable812(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	root, atRoot, member := localProject789(t, "0.2.12")
	writePinFile(t, root, "mise.toml", "0.2.12")
	for _, name := range []string{"mise.local.toml", ".tool-versions"} {
		file := filepath.Join(root, name)
		fixtureFile(t, file, "", 0o000)
		if accepts, checked := miseAccepts812(t, root, root); checked && accepts {
			t.Fatalf("mise accepts %s without read permission", name)
		}
		for _, in := range []versionSelectionInputs{atRoot, member} {
			assertUnreadable812(t, observeVersionSelection(in), file)
		}
		removePin789(t, root, name)
	}
}
