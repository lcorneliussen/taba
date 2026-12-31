package taba

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var pinOrder789 = []string{
	".mise.local.toml", "mise.local.toml", "mise/config.local.toml", ".mise/config.local.toml",
	".config/mise.local.toml", ".config/mise/mise.local.toml", ".config/mise/config.local.toml",
	".mise.toml", "mise.toml", "mise/config.toml", ".mise/config.toml",
	".config/mise.toml", ".config/mise/mise.toml", ".config/mise/config.toml",
	".config/mise/conf.d/b.toml", ".config/mise/conf.d/a.toml", ".tool-versions",
}

func localProject789(t *testing.T, running string) (root string, atRoot, member versionSelectionInputs) {
	t.Helper()
	root = t.TempDir()
	config := filepath.Join(root, ".taba", "config")
	for _, dir := range []string{config, filepath.Join(root, "one")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	atRoot = versionSelectionInputs{harness: config, projectRoot: root, running: running}
	member = atRoot
	member.collection, member.globalFile = filepath.Join(root, "one"), filepath.Join(root, "none", "global.toml")
	return root, atRoot, member
}

func removePin789(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
		t.Fatal(err)
	}
}

func TestDiagnosticsNameTheRootPinMiseSelects789(t *testing.T) {
	root, atRoot, member := localProject789(t, "0.2.12")
	for i, name := range pinOrder789 {
		writePinFile(t, root, name, "0.2."+strings.Repeat("1", i+1))
	}
	for i, name := range pinOrder789 {
		want := "0.2." + strings.Repeat("1", i+1)
		file := filepath.Join(root, filepath.FromSlash(name))
		if got := offlineMise(t, member.collection, root); got != "" && got != want {
			t.Fatalf("mise selects %s, want %s from %s", got, want, name)
		}
		preview, err := readRootPin(root)
		if err != nil || preview == nil || preview.file != name || preview.value != want {
			t.Fatalf("preview: want %s, got %+v %v", name, preview, err)
		}
		if s := observeVersionSelection(atRoot); s.Authority.File != file || s.Authority.Version != want || s.Selected != want || s.SelectedBy != file {
			t.Fatalf("root: want %s from %s, got %+v", want, name, s)
		}
		s := observeVersionSelection(member)
		if s.Authority.File != file || s.Selected != want || s.SelectedBy != file || s.Inherited != nil || len(s.Overrides) != 0 {
			t.Fatalf("member: want %s from %s, got %+v", want, name, s)
		}
		removePin789(t, root, name)
	}
	if s := observeVersionSelection(member); s.Authority.State != "missing" || s.Selected != "" {
		t.Fatalf("no pin left: %+v", s)
	}
}

func TestDriftFollowsARootOverrideAndItsRemoval789(t *testing.T) {
	for _, override := range []string{"mise/config.local.toml", ".mise.toml", ".config/mise/config.local.toml"} {
		for _, pins := range [][2]string{{"0.2.12", "0.2.11"}, {"0.2.11", "0.2.12"}} {
			root, atRoot, member := localProject789(t, "0.2.12")
			check := func(stage, want, name string) {
				t.Helper()
				file := filepath.Join(root, filepath.FromSlash(name))
				if got := offlineMise(t, member.collection, root); got != "" && got != want {
					t.Fatalf("%s: mise selects %s, want %s", stage, got, want)
				}
				for _, in := range []versionSelectionInputs{atRoot, member} {
					s := observeVersionSelection(in)
					if s.Selected != want || s.SelectedBy != file {
						t.Fatalf("%s %v: %+v", stage, pins, s)
					}
					if drift := len(s.Drift()) != 0; drift != (want != in.running) {
						t.Fatalf("%s %v: running %s, selected %s, drift %+v", stage, pins, in.running, want, s.Drift())
					}
				}
			}
			writePinFile(t, root, "mise.toml", pins[0])
			check("original", pins[0], "mise.toml")
			writePinFile(t, root, override, pins[1])
			check("layered", pins[1], override)
			removePin789(t, root, override)
			check("restored", pins[0], "mise.toml")
		}
	}
}

func TestMemberFilesWinOverTheRootPin789(t *testing.T) {
	root, _, member := localProject789(t, "0.2.12")
	writePinFile(t, root, "mise.local.toml", "0.2.12")
	for i, name := range pinOrder789 {
		writePinFile(t, member.collection, name, "0.3."+strings.Repeat("1", i+1))
	}
	generated := slices.Index(pinOrder789, "mise.toml")
	for i, name := range pinOrder789 {
		want := "0.3." + strings.Repeat("1", i+1)
		if got := offlineMise(t, member.collection, root); got != "" && got != want {
			t.Fatalf("mise selects %s, want %s from %s", got, want, name)
		}
		s := observeVersionSelection(member)
		by := filepath.FromSlash(name)
		if i > generated {
			by = filepath.Join(member.collection, by)
		}
		if s.Selected != want || s.SelectedBy != by || len(s.Overrides) != max(generated-i, 0) || (s.Inherited != nil) != (i > generated) {
			t.Fatalf("%s: %+v", name, s)
		}
		if s.Authority.Version != "0.2.12" {
			t.Fatalf("%s: the project pin changed: %+v", name, s.Authority)
		}
		if i < generated {
			if first := notice(t, s, VersionLocalOverride); !strings.HasPrefix(first.Text, by+" selects "+want) {
				t.Fatalf("%s: the first override notice is %q", name, first.Text)
			}
		}
		if got := notice(t, s, VersionRunningDiffers); !strings.Contains(got.Text, by+" selects "+want) {
			t.Fatalf("%s: %q", name, got.Text)
		}
		removePin789(t, member.collection, name)
	}
	if s := observeVersionSelection(member); len(s.Notices) != 0 || s.SelectedBy != filepath.Join(root, "mise.local.toml") || s.Inherited != nil {
		t.Fatalf("the root pin was not restored: %+v", s)
	}
}

func TestCollectionOverridesOnlyAboveTheGeneratedFile789(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	for _, name := range []string{"mise/config.toml", ".config/mise/conf.d/a.toml", ".tool-versions"} {
		writePinFile(t, f.in.collection, name, "0.2.11")
	}
	if s := observeVersionSelection(f.in); len(s.Notices) != 0 || s.SelectedBy != "mise.toml" || len(s.Overrides) != 0 {
		t.Fatalf("files below mise.toml changed the selection: %+v", s)
	}
	writePinFile(t, f.in.collection, ".config/mise/config.local.toml", "0.2.11")
	writePinFile(t, f.in.collection, "mise/config.local.toml", "0.2.13")
	s := observeVersionSelection(f.in)
	winner := filepath.Join("mise", "config.local.toml")
	if s.Selected != "0.2.13" || s.SelectedBy != winner || len(s.Overrides) != 2 || s.Overrides[0].File != winner {
		t.Fatalf("two overrides: %+v", s)
	}
	if s.Notices[0].Text != winner+" selects 0.2.13 for this collection only" || !strings.HasSuffix(s.Notices[1].Text, "also selects 0.2.11, but mise prefers "+winner) {
		t.Fatalf("notices: %+v", s.Notices)
	}
	if want := "remove the entry from " + winner + " and " + filepath.Join(".config", "mise", "config.local.toml") + " to return to the pin"; s.Notices[0].Next != want || s.Notices[1].Next != "" {
		t.Fatalf("next step with two overrides: %+v", s.Notices)
	}
	removePin789(t, f.in.collection, ".config/mise/config.local.toml")
	if got := notice(t, observeVersionSelection(f.in), VersionLocalOverride); got.Next != "remove the entry from "+winner+" to return to the pin" {
		t.Fatalf("next step with one override: %+v", got)
	}
}

func TestNextStepReturnsToTheInheritedPin789(t *testing.T) {
	root, _, member := localProject789(t, "0.2.12")
	writePinFile(t, root, "mise.toml", "0.2.12")
	writePinFile(t, member.collection, "mise.local.toml", "0.2.11")
	next := func() string {
		t.Helper()
		return notice(t, observeVersionSelection(member), VersionLocalOverride).Next
	}
	if got := next(); got != "remove the entry from mise.local.toml to return to the pin" {
		t.Fatalf("one override: %q", got)
	}
	writePinFile(t, member.collection, ".tool-versions", "0.2.10")
	if got := next(); got != "remove the entry from mise.local.toml and .tool-versions to return to the pin" {
		t.Fatalf("a file below mise.toml: %q", got)
	}
	writePinFile(t, member.collection, "mise.toml", "0.2.12")
	if got := next(); got != "remove the entry from mise.local.toml to return to the pin" {
		t.Fatalf("mise.toml hides the file below it: %q", got)
	}
	for _, name := range []string{"mise.local.toml", "mise.toml", ".tool-versions"} {
		removePin789(t, member.collection, name)
	}
	if s := observeVersionSelection(member); len(s.Notices) != 0 || s.SelectedBy != filepath.Join(root, "mise.toml") {
		t.Fatalf("the root pin was not restored: %+v", s)
	}
	if got := offlineMise(t, member.collection, root); got != "" && got != "0.2.12" {
		t.Fatalf("mise selects %s", got)
	}
}

func TestFilesMiseDoesNotReadSelectNothing789(t *testing.T) {
	root, atRoot, _ := localProject789(t, "0.2.12")
	writePinFile(t, root, ".tool-versions", "0.2.12")
	for _, name := range []string{"mise/conf.d/a.toml", ".mise/conf.d/a.toml", ".config/mise/conf.d/a.tml", "mise/mise.toml"} {
		writePinFile(t, root, name, "0.2.11")
	}
	fixtureFile(t, filepath.Join(root, "mise.local.toml"), "[tools]\n\"github:example/other\" = \"0.2.11\"\n", 0o644)
	if got := offlineMise(t, root, root); got != "" && got != "0.2.12" {
		t.Fatalf("mise selects %s", got)
	}
	if s := observeVersionSelection(atRoot); s.Selected != "0.2.12" || s.SelectedBy != filepath.Join(root, ".tool-versions") {
		t.Fatalf("%+v", s)
	}
}

func TestToolVersionsCommentsAndRepeatedLines789(t *testing.T) {
	for content, want := range map[string]string{
		pinTool + " 0.2.12 # note\n":                  "0.2.12",
		pinTool + " 0.2.12#note\n":                    "0.2.12",
		pinTool + " 0.2.11\n" + pinTool + " 0.2.12\n": "0.2.12",
		pinTool + " # 0.2.12\n":                       "",
	} {
		dir := t.TempDir()
		fixtureFile(t, filepath.Join(dir, ".tool-versions"), content, 0o644)
		if want != "" {
			if got := offlineMise(t, dir, dir); got != "" && got != want {
				t.Fatalf("%q: mise selects %s", content, got)
			}
		}
		if got, ok := cliToolSelection(filepath.Join(dir, ".tool-versions")); got != want || ok != (want != "") {
			t.Fatalf("%q: %q %v", content, got, ok)
		}
	}
}

func TestGlobalConfigKeepsItsPlaceInTheHomeFolder789(t *testing.T) {
	home := t.TempDir()
	in := versionSelectionInputs{collection: filepath.Join(home, "work", "task"), running: "0.2.12", globalFile: filepath.Join(home, ".config", "mise", "config.toml")}
	if err := os.MkdirAll(in.collection, 0o755); err != nil {
		t.Fatal(err)
	}
	writePinFile(t, home, ".config/mise/config.toml", "0.2.12")
	writePinFile(t, home, ".config/mise/conf.d/a.toml", "0.2.11")
	writePinFile(t, home, ".tool-versions", "0.2.11")
	if s := observeVersionSelection(in); len(s.Drift()) != 0 || s.Inherited != nil || s.SelectedBy != in.globalFile {
		t.Fatalf("a file below the global config won: %+v", s)
	}
	writePinFile(t, home, "mise.toml", "0.2.11")
	if s := observeVersionSelection(in); s.Selected != "0.2.11" || s.SelectedBy != filepath.Join(home, "mise.toml") {
		t.Fatalf("a file above the global config lost: %+v", s)
	}
}
