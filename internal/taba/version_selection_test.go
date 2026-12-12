package taba

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type versionFixture struct {
	in versionSelectionInputs
}

func newVersionFixture(t *testing.T, pin string) *versionFixture {
	t.Helper()
	root := t.TempDir()
	f := &versionFixture{in: versionSelectionInputs{
		collection:  root,
		harness:     filepath.Join(root, "harness"),
		requires:    ">=0.2.12,<0.3",
		running:     pin,
		installsDir: filepath.Join(root, "installs"),
		globalFile:  filepath.Join(root, "global.toml"),
	}}
	if pin != "" {
		fixtureFile(t, filepath.Join(f.in.harness, ".taba-version"), pin+"\n", 0644)
		f.mise(t, "mise.toml", pin)
	} else if err := os.MkdirAll(f.in.harness, 0755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *versionFixture) mise(t *testing.T, name, version string) {
	t.Helper()
	fixtureFile(t, filepath.Join(f.in.collection, name), "[tools]\n\""+cliMiseTool+"\" = \""+version+"\"\n", 0644)
}

func (f *versionFixture) install(t *testing.T, versions ...string) {
	t.Helper()
	for _, v := range versions {
		if err := os.MkdirAll(filepath.Join(f.in.installsDir, v), 0755); err != nil {
			t.Fatal(err)
		}
	}
}

func noticeKinds(s VersionSelection) []string {
	var kinds []string
	for _, n := range s.Notices {
		kinds = append(kinds, n.Kind)
	}
	return kinds
}

func notice(t *testing.T, s VersionSelection, kind string) VersionNotice {
	t.Helper()
	for _, n := range s.Notices {
		if n.Kind == kind {
			return n
		}
	}
	t.Fatalf("no %s notice in %+v", kind, s.Notices)
	return VersionNotice{}
}

func TestVersionSelectionConverged(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	f.install(t, "0.2.12")
	s := observeVersionSelection(f.in)
	if len(s.Notices) != 0 || s.Selected != "0.2.12" || s.SelectedBy != "mise.toml" || s.Authority.File != filepath.Join("harness", ".taba-version") || s.Generated.State != "current" {
		t.Fatalf("converged selection: %+v", s)
	}
}

func TestVersionSelectionDriftNamesEachLayer(t *testing.T) {
	f := newVersionFixture(t, "0.2.14")
	f.in.running = "0.2.12"
	f.mise(t, "mise.toml", "0.2.12")
	f.install(t, "0.2.12", "0.2.14")
	s := observeVersionSelection(f.in)
	if s.Authority.Version != "0.2.14" || s.Generated.Version != "0.2.12" || s.Generated.State != "stale" || s.Running != "0.2.12" {
		t.Fatalf("layers: %+v", s)
	}
	if got := notice(t, s, VersionGeneratedStale); !strings.Contains(got.Text, "selects 0.2.12, the harness pins 0.2.14") || !strings.HasSuffix(got.Next, "env setup") {
		t.Fatalf("stale: %+v", got)
	}
	if got := notice(t, s, VersionInstalledInactive); !strings.Contains(got.Text, "0.2.14 is installed") {
		t.Fatalf("inactive: %+v", got)
	}

	f.mise(t, "mise.toml", "0.2.14")
	s = observeVersionSelection(f.in)
	if got := notice(t, s, VersionRunningDiffers); !strings.Contains(got.Text, "running 0.2.12; mise.toml selects 0.2.14") {
		t.Fatalf("running behind after env setup: %+v", got)
	}
	if slices.Contains(noticeKinds(s), VersionGeneratedStale) || slices.Contains(noticeKinds(s), VersionInstalledInactive) {
		t.Fatalf("recovered layers still reported: %v", noticeKinds(s))
	}

	f.in.running = "0.2.14"
	if s = observeVersionSelection(f.in); len(s.Notices) != 0 {
		t.Fatalf("drift recovery left notices: %+v", s.Notices)
	}
}

func TestVersionSelectionGlobalFallback(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	f.in.running = "0.1.39"
	fixtureFile(t, f.in.globalFile, "[tools]\n\""+cliMiseTool+"\" = \"0.1.39\"\nnode = \"22\"\n", 0644)
	s := observeVersionSelection(f.in)
	if s.Global == nil || s.Global.Version != "0.1.39" || s.SelectedBy != "mise.toml" {
		t.Fatalf("global: %+v", s)
	}
	got := notice(t, s, VersionGlobalFallback)
	if !strings.Contains(got.Text, "global default") || !strings.Contains(got.Next, "mise activate") {
		t.Fatalf("fallback: %+v", got)
	}
	if slices.Contains(noticeKinds(s), VersionRunningDiffers) {
		t.Fatal("global fallback also reported as generic drift")
	}
	notice(t, s, VersionRunningOutsideRange)

	if err := os.Remove(filepath.Join(f.in.collection, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	s = observeVersionSelection(f.in)
	if s.SelectedBy != f.in.globalFile || s.Generated.State != "missing" {
		t.Fatalf("older collection without mise.toml: %+v", s)
	}
	notice(t, s, VersionGeneratedMissing)
}

func TestVersionSelectionLegacyPinConflict(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	fixtureFile(t, filepath.Join(f.in.harness, ".wtc-cli-version"), "0.1.61\n", 0644) // taba:allow-wtc: legacy pin and config fixtures
	f.in.running = "0.1.61"
	f.mise(t, "mise.toml", "0.1.61")
	f.in.requires = ""
	s := observeVersionSelection(f.in)
	if s.Authority.File != filepath.Join("harness", ".wtc-cli-version") || s.Authority.Version != "0.1.61" { // taba:allow-wtc: legacy pin and config fixtures
		t.Fatalf("legacy pin must stay authoritative during the rename window: %+v", s.Authority)
	}
	if len(s.Legacy) != 1 || s.Legacy[0].Version != "0.2.12" || s.Legacy[0].State != "ignored" {
		t.Fatalf("legacy: %+v", s.Legacy)
	}
	if got := notice(t, s, VersionLegacyPinConflict); !strings.Contains(got.Text, ".taba-version (0.2.12) is ignored") {
		t.Fatalf("conflict: %+v", got)
	}

	fixtureFile(t, filepath.Join(f.in.harness, ".wtc-cli-version"), "0.2.12\n", 0644) // taba:allow-wtc: legacy pin and config fixtures
	f.mise(t, "mise.toml", "0.2.12")
	f.in.running = "0.2.12"
	if s = observeVersionSelection(f.in); slices.Contains(noticeKinds(s), VersionLegacyPinConflict) {
		t.Fatalf("agreeing pins reported as conflict: %+v", s.Notices)
	}
}

func TestVersionSelectionLocalOverrideIsVisible(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	f.mise(t, "mise.local.toml", "0.2.13-rc.1")
	f.in.running = "0.2.13-rc.1"
	s := observeVersionSelection(f.in)
	if s.Selected != "0.2.13-rc.1" || s.SelectedBy != "mise.local.toml" || len(s.Overrides) != 1 {
		t.Fatalf("override: %+v", s)
	}
	if got := notice(t, s, VersionLocalOverride); !strings.Contains(got.Next, "remove the entry") {
		t.Fatalf("override notice: %+v", got)
	}
	if kinds := noticeKinds(s); slices.Contains(kinds, VersionRunningDiffers) || slices.Contains(kinds, VersionGeneratedStale) {
		t.Fatalf("intentional override reported as drift: %v", kinds)
	}
	if drift := s.Drift(); len(drift) != 0 {
		t.Fatalf("override counted as drift: %+v", drift)
	}

	f.mise(t, "mise.local.toml", "0.2.13-edge.20261201.gabc1234")
	f.in.running = "0.2.13-edge.20261201.gabc1234"
	f.install(t, "0.2.12", "0.2.13", "0.2.13-edge.20261201.gabc1234")
	if drift := observeVersionSelection(f.in).Drift(); len(drift) != 0 {
		t.Fatalf("edge override with a newer installed release counted as drift: %+v", drift)
	}

	f.mise(t, "mise.local.toml", "0.2.12")
	f.in.running = "0.2.12"
	s = observeVersionSelection(f.in)
	if got := notice(t, s, VersionInstalledInactive); !strings.Contains(got.Text, "0.2.13 is installed but mise.local.toml selects 0.2.12") {
		t.Fatalf("release override hid a newer installed release: %+v", got)
	}
}

func TestVersionSelectionCustomToolConfigKeepsPin(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	fixtureFile(t, filepath.Join(f.in.collection, "mise.toml"), "[tools]\nnode = \"22\"\n\""+legacyCLIMiseTool+"\" = \"0.2.12\"\n", 0644)
	if s := observeVersionSelection(f.in); len(s.Notices) != 0 || s.Generated.Version != "0.2.12" {
		t.Fatalf("legacy tool key must still count as the selection: %+v", s)
	}
	fixtureFile(t, filepath.Join(f.in.collection, "mise.toml"), "[tools]\nnode = \"22\"\n", 0644)
	s := observeVersionSelection(f.in)
	if s.Generated.State != "unselected" || s.Selected != "" {
		t.Fatalf("custom mise.toml without the CLI: %+v", s)
	}
	notice(t, s, VersionGeneratedStale)
}

func TestVersionSelectionInterruptedUpgrade(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	fixtureFile(t, filepath.Join(f.in.harness, ".taba-version"), "0.3.0\n", 0644)
	s := observeVersionSelection(f.in)
	if got := notice(t, s, VersionRangeExcludesPin); !strings.Contains(got.Text, "outside [compatibility] requires") {
		t.Fatalf("half-written upgrade: %+v", got)
	}
	notice(t, s, VersionGeneratedStale)
}

func TestVersionSelectionNotInstalledAndDevBuild(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	f.install(t, "0.2.11", "0.2.13-edge.1.gabc")
	s := observeVersionSelection(f.in)
	notice(t, s, VersionNotInstalled)
	if slices.Contains(noticeKinds(s), VersionInstalledInactive) {
		t.Fatal("edge build suggested as a pin")
	}

	f.install(t, "0.2.12")
	f.in.running = "0.2.13-dev.4"
	f.in.devBuild = &DevBuild{Version: "0.2.13-dev.4"}
	s = observeVersionSelection(f.in)
	if kinds := noticeKinds(s); !slices.Equal(kinds, []string{VersionDevBuild}) {
		t.Fatalf("dev build: %v", kinds)
	}
}

func TestVersionSelectionMissingPin(t *testing.T) {
	f := newVersionFixture(t, "")
	f.in.running = "0.2.12"
	s := observeVersionSelection(f.in)
	if s.Authority.State != "missing" || s.Selected != "" {
		t.Fatalf("missing pin: %+v", s)
	}
	notice(t, s, VersionPinMissing)
}

func TestCompatibilityRequiresReadsOnlyItsTable(t *testing.T) {
	config := "[other]\nrequires = \"no\"\n[compatibility] # range\nrequires = \">=0.2.12,<0.3\"\r\n[harness]\nname = 3\n"
	if got := compatibilityRequires(config); got != ">=0.2.12,<0.3" {
		t.Fatalf("requires: %q", got)
	}
	if got := compatibilityRequires("[other]\nrequires = \"no\"\n"); got != "" {
		t.Fatalf("requires outside its table: %q", got)
	}
	for version, want := range map[string]bool{"0.2.12": true, "0.2.13-dev.1": true, "0.2.11": false, "0.3.0": false} {
		if got, known := rangeAdmits(">=0.2.12,<0.3", version); !known || got != want {
			t.Fatalf("%s: %v %v", version, got, known)
		}
	}
	if _, known := rangeAdmits(">=0.2.12", "dev"); known {
		t.Fatal("an unversioned build was judged against the range")
	}
}

func TestLoadReportsRangeExclusionBeforeConfigErrors(t *testing.T) {
	c := newWorkspaceFixture(t)
	old := CLIVersion
	t.Cleanup(func() { CLIVersion = old })
	fixtureFile(t, filepath.Join(c.Harness, "wtc.toml"), "[compatibility]\nrequires = \">=0.2.12,<0.3\"\n\n[harness]\nname = [\"a-list-in-a-newer-release\"]\n", 0644) // taba:allow-wtc: legacy pin and config fixtures
	fixtureFile(t, filepath.Join(c.Harness, ".wtc-cli-version"), "0.2.12\n", 0644)                                                                                     // taba:allow-wtc: legacy pin and config fixtures

	CLIVersion = "0.1.54"
	_, err := OpenCollection(c.Collection)
	var exclusion *RangeExclusionError
	if !errors.As(err, &exclusion) {
		t.Fatalf("expected range exclusion, got %v", err)
	}
	for _, want := range []string{"0.1.54 is too old for this project", "requires >=0.2.12,<0.3", "pin 0.2.12", "mise install", "config:"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("%q missing from %q", want, err)
		}
	}

	CLIVersion = "0.3.1"
	if _, err = OpenCollection(c.Collection); !errors.As(err, &exclusion) || !strings.Contains(err.Error(), "outside this project's range") {
		t.Fatalf("newer binary: %v", err)
	}

	CLIVersion = "0.2.12"
	if _, err = OpenCollection(c.Collection); err == nil || errors.As(err, &exclusion) {
		t.Fatalf("an admitted binary must keep the plain config error: %v", err)
	}

	fixtureFile(t, filepath.Join(c.Harness, "wtc.toml"), "[compatibility]\nrequires = \">=0.2.12,<0.3\"\n", 0644) // taba:allow-wtc: legacy pin and config fixtures
	CLIVersion = "0.1.54"
	if _, err = OpenCollection(c.Collection); err != nil {
		t.Fatalf("a readable config must still load for an excluded binary (doctor reports it): %v", err)
	}
}

func TestLoadReportsRangeExclusionFromProjectSnapshot(t *testing.T) {
	for _, name := range []string{"TABA_CONFIG_ROOT", "WTC_CONFIG_ROOT"} { // taba:allow-wtc: clears the legacy config root
		t.Setenv(name, "")
	}
	old := CLIVersion
	t.Cleanup(func() { CLIVersion = old })
	root := realPath(t, t.TempDir())
	source := filepath.Join(root, "source")
	fixtureFile(t, filepath.Join(source, "taba.toml"), "[compatibility]\nrequires = \">=0.2.12,<0.3\"\n\n[harness]\nname = [\"newer\"]\n", 0644)
	fixtureFile(t, filepath.Join(source, ".taba-version"), "0.2.12\n", 0644)
	fixtureFile(t, filepath.Join(source, ".harness-repos.yml"), "repos: []\n", 0644)
	fixtureGit(t, "-C", source, "init", "-q", "-b", "main")
	fixtureGit(t, "-C", source, "add", "-A")
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
	fixtureGit(t, "clone", "-q", "--bare", source, filepath.Join(root, ".bare/harness.git"))
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version=1\nmode='harness'\n[harness]\nowner='.bare/harness.git'\nref='main'\n", 0644)
	member := filepath.Join(root, "task")
	fixtureFile(t, filepath.Join(member, CollectionDescriptorFile), "schema_version=1\nproject='..'\n", 0644)

	CLIVersion = "0.1.54"
	_, err := OpenCollection(member)
	var exclusion *RangeExclusionError
	if !errors.As(err, &exclusion) || exclusion.Pin != "0.2.12" || exclusion.Requires != ">=0.2.12,<0.3" {
		t.Fatalf("snapshot source: %#v %v", exclusion, err)
	}
	CLIVersion = "0.2.12"
	if _, err := OpenCollection(member); err == nil || errors.As(err, &exclusion) {
		t.Fatalf("an admitted binary must keep the plain error: %v", err)
	}
}

func TestVersionSelectionNearestAncestorConfigWins(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "parent")
	collection := filepath.Join(parent, "task")
	edge := "0.2.12-edge.20261210091853.gabc1234"
	tools := func(version string) string { return "[tools]\n\"" + cliMiseTool + "\" = \"" + version + "\"\n" }
	in := versionSelectionInputs{collection: collection, running: edge, globalFile: filepath.Join(root, "global.toml")}
	fixtureFile(t, in.globalFile, tools("0.2.12-rc.7"), 0644)
	fixtureFile(t, filepath.Join(parent, "mise.toml"), tools(edge), 0644)
	if err := os.MkdirAll(collection, 0755); err != nil {
		t.Fatal(err)
	}
	s := observeVersionSelection(in)
	if drift := s.Drift(); len(drift) != 0 || s.Selected != edge || s.SelectedBy != filepath.Join(parent, "mise.toml") || s.Inherited == nil {
		t.Fatalf("an ancestor pin matching the running binary: %+v", s)
	}

	in.running = "0.2.11"
	s = observeVersionSelection(in)
	if got := notice(t, s, VersionRunningDiffers); !strings.Contains(got.Text, filepath.Join(parent, "mise.toml")+" selects "+edge) {
		t.Fatalf("drift does not name the selecting ancestor: %+v", got)
	}

	fixtureFile(t, filepath.Join(collection, ".tool-versions"), cliMiseTool+" 0.2.11\n", 0644)
	if s = observeVersionSelection(in); len(s.Drift()) != 0 || s.SelectedBy != filepath.Join(collection, ".tool-versions") {
		t.Fatalf("the nearer config did not win: %+v", s)
	}
}

func TestVersionSelectionAncestorWalkSkipsTheGlobalConfig(t *testing.T) {
	home := t.TempDir()
	collection := filepath.Join(home, "work", "task")
	tools := func(version string) string { return "[tools]\n\"" + cliMiseTool + "\" = \"" + version + "\"\n" }
	in := versionSelectionInputs{collection: collection, running: "0.2.11", globalFile: filepath.Join(home, ".config", "mise", "config.toml")}
	fixtureFile(t, in.globalFile, tools("0.2.11"), 0644)
	if err := os.MkdirAll(collection, 0755); err != nil {
		t.Fatal(err)
	}
	if s := observeVersionSelection(in); s.Inherited != nil || s.Global == nil || s.SelectedBy != in.globalFile {
		t.Fatalf("the global config was taken as an inherited selection: %+v", s)
	}
}

func TestRolloutRowReportsAnInheritedSelection(t *testing.T) {
	root := t.TempDir()
	collection := filepath.Join(root, "parent", "task")
	tools := func(version string) string { return "[tools]\n\"" + cliMiseTool + "\" = \"" + version + "\"\n" }
	in := versionSelectionInputs{collection: collection, globalFile: filepath.Join(root, "global.toml")}
	fixtureFile(t, in.globalFile, tools("0.2.11"), 0644)
	fixtureFile(t, filepath.Join(root, "parent", "mise.toml"), tools("0.2.12"), 0644)
	if err := os.MkdirAll(collection, 0755); err != nil {
		t.Fatal(err)
	}
	outcome, reason, _ := resolvedCLIRow(observeVersionSelection(in), nil, false)
	if outcome != "current" || !strings.Contains(reason, "selects 0.2.12 via "+filepath.Join(root, "parent", "mise.toml")) {
		t.Fatalf("inherited selection row: %s %s", outcome, reason)
	}
}

func TestVersionSelectionReadsMiseToolForms(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "parent")
	collection := filepath.Join(parent, "task")
	in := versionSelectionInputs{collection: collection, running: "0.2.12", globalFile: filepath.Join(root, "global.toml")}
	fixtureFile(t, in.globalFile, "[tools]\n\""+cliMiseTool+"\" = \"0.2.11\"\n", 0644)
	fixtureFile(t, filepath.Join(parent, "mise.toml"), "[tools]\n\""+cliMiseTool+"\" = { version = \"0.2.12\", os = [\"macos\"] }\n", 0644)
	fixtureFile(t, filepath.Join(collection, "mise.toml"), "[tools]\n\""+cliMiseTool+"\" = \"\"\n", 0644)
	if s := observeVersionSelection(in); len(s.Drift()) != 0 || s.Selected != "0.2.12" || s.SelectedBy != filepath.Join(parent, "mise.toml") {
		t.Fatalf("an empty nearer entry or a table value: %+v", s)
	}
	fixtureFile(t, filepath.Join(collection, "mise.toml"), "[tools]\n\""+cliMiseTool+"\" = [\"0.2.12\", \"0.2.11\"]\n", 0644)
	if s := observeVersionSelection(in); len(s.Drift()) != 0 || s.SelectedBy != filepath.Join(collection, "mise.toml") {
		t.Fatalf("an array value: %+v", s)
	}
	if err := os.Remove(filepath.Join(collection, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, filepath.Join(collection, ".tool-versions"), cliMiseTool+"\n", 0644)
	if s := observeVersionSelection(in); s.SelectedBy != filepath.Join(parent, "mise.toml") {
		t.Fatalf("a bare .tool-versions entry stopped the walk: %+v", s)
	}
	fixtureFile(t, filepath.Join(collection, ".tool-versions"), cliMiseTool+" 0.2.12 0.2.11\n", 0644)
	if s := observeVersionSelection(in); len(s.Drift()) != 0 || s.Selected != "0.2.12" || s.SelectedBy != filepath.Join(collection, ".tool-versions") {
		t.Fatalf("a .tool-versions entry with several versions: %+v", s)
	}
}

const legacyPinFile = ".wtc-cli-version" // taba:allow-wtc: the legacy pin file next to the current one

func TestVersionSelectionLocalMemberInheritsTheRootPin755(t *testing.T) {
	root := t.TempDir()
	tools := func(version string) string { return "[tools]\n\"" + cliMiseTool + "\" = \"" + version + "\"\n" }
	in := versionSelectionInputs{collection: filepath.Join(root, "one"), harness: filepath.Join(root, ".taba", "config"), projectRoot: root, running: "0.2.13", globalFile: filepath.Join(root, "global.toml")}
	fixtureFile(t, filepath.Join(in.collection, "mise.toml"), "[env]\n_.file = [\".env.collection\"]\n", 0644)
	if err := os.MkdirAll(in.harness, 0755); err != nil {
		t.Fatal(err)
	}
	s := observeVersionSelection(in)
	if s.Authority.State != "missing" || !strings.Contains(notice(t, s, VersionPinMissing).Text, "the project pins no CLI release") {
		t.Fatalf("a local project without any pin: %+v", s)
	}

	pin := filepath.Join(root, "mise.toml")
	fixtureFile(t, pin, tools("0.2.13"), 0644)
	s = observeVersionSelection(in)
	if len(s.Notices) != 0 || s.Authority.State != "inherited" || s.Authority.File != pin || s.Selected != "0.2.13" || s.SelectedBy != pin || s.Generated.State != "inherits" {
		t.Fatalf("a member inheriting the root pin: %+v", s)
	}

	in.running = "0.2.12"
	if got := notice(t, observeVersionSelection(in), VersionRunningDiffers); !strings.Contains(got.Text, pin+" selects 0.2.13") {
		t.Fatalf("drift does not name the root pin: %+v", got)
	}

	fixtureFile(t, pin, tools("latest"), 0644)
	s = observeVersionSelection(in)
	if got := notice(t, s, VersionPinInvalid); !strings.Contains(got.Text, `selects "latest", not a release version`) || s.Authority.State != "invalid" || s.Generated.State == "inherits" {
		t.Fatalf("a root selection that is not a release: %+v", s)
	}

	fixtureFile(t, pin, tools("0.2.13"), 0644)
	in.requires = ">=0.2.14,<0.3"
	if got := notice(t, observeVersionSelection(in), VersionRangeExcludesPin); !strings.Contains(got.Text, pin+" selects 0.2.13") || strings.Contains(got.Next, "harness") {
		t.Fatalf("a root pin outside the project's range: %+v", got)
	}

	fixtureFile(t, filepath.Join(in.harness, ".taba-version"), "0.2.13\n", 0644)
	if got := notice(t, observeVersionSelection(in), VersionRangeExcludesPin); !strings.Contains(got.Text, "0.2.13, outside") || strings.Contains(got.Next, "upgrade") {
		t.Fatalf("a project pin file outside the project's range: %+v", got)
	}
	in.requires = ""
	fixtureFile(t, filepath.Join(in.harness, legacyPinFile), "0.2.12\n", 0644)
	if got := notice(t, observeVersionSelection(in), VersionLegacyPinConflict); !strings.HasSuffix(got.Next, " from the project configuration") {
		t.Fatalf("two pin files in a local project: %+v", got)
	}

	in.projectRoot = ""
	for _, name := range []string{".taba-version", legacyPinFile} {
		if err := os.Remove(filepath.Join(in.harness, name)); err != nil {
			t.Fatal(err)
		}
	}
	notice(t, observeVersionSelection(in), VersionPinMissing)
}
