package taba

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"github.com/Masterminds/semver/v3"
	"taba.sh/taba/internal/branding"
)

const (
	VersionConfigUnreadable    = "config_unreadable"
	VersionPinMissing          = "pin_missing"
	VersionPinInvalid          = "pin_invalid"
	VersionLegacyPinConflict   = "legacy_pin_conflict"
	VersionRangeExcludesPin    = "range_excludes_pin"
	VersionGeneratedMissing    = "generated_missing"
	VersionGeneratedStale      = "generated_stale"
	VersionLocalOverride       = "local_override"
	VersionDevBuild            = "dev_build"
	VersionNotInstalled        = "not_installed"
	VersionInstalledInactive   = "installed_inactive"
	VersionRunningDiffers      = "running_differs"
	VersionGlobalFallback      = "global_fallback"
	VersionRunningOutsideRange = "running_outside_range"
)

type VersionSource struct {
	File    string `json:"file"`
	Version string `json:"version,omitempty"`
	State   string `json:"state,omitempty"`
}

type VersionNotice struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Next string `json:"next,omitempty"`
}

type VersionSelection struct {
	Authority   VersionSource   `json:"authority"`
	Legacy      []VersionSource `json:"legacy,omitempty"`
	Requires    string          `json:"requires,omitempty"`
	Generated   VersionSource   `json:"generated"`
	Overrides   []VersionSource `json:"overrides,omitempty"`
	Inherited   *VersionSource  `json:"inherited,omitempty"`
	Global      *VersionSource  `json:"global,omitempty"`
	Selected    string          `json:"selected,omitempty"`
	SelectedBy  string          `json:"selected_by,omitempty"`
	Installed   []string        `json:"installed,omitempty"`
	Running     string          `json:"running"`
	RunningPath string          `json:"running_path,omitempty"`
	DevBuild    string          `json:"dev_build,omitempty"`
	Notices     []VersionNotice `json:"notices,omitempty"`
}

type versionSelectionInputs struct {
	collection  string
	harness     string
	requires    string
	running     string
	runningPath string
	devBuild    *DevBuild
	globalFile  string
	installsDir string
	projectRoot string
}

var requiresValue = regexp.MustCompile(`^\s*requires\s*=\s*"([^"]*)"`)

func compatibilityRequires(config string) string {
	inTable := false
	for _, line := range strings.Split(config, "\n") {
		body := strings.TrimRight(line, "\r")
		if tomlHeader.MatchString(body) {
			inTable = compatibilityHeader.MatchString(body)
			continue
		}
		if m := requiresValue.FindStringSubmatch(body); inTable && m != nil {
			return m[1]
		}
	}
	return ""
}

func rangeAdmits(requirement, version string) (admits, known bool) {
	constraint, err := semver.NewConstraint(requirement)
	if err != nil {
		return false, false
	}
	constraint.IncludePrerelease = true
	v, err := semver.StrictNewVersion(strings.TrimPrefix(version, "v"))
	if err != nil {
		return false, false
	}
	return constraint.Check(v), true
}

func cliToolSelection(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	if filepath.Base(path) == ".tool-versions" {
		tools := map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			line, _, _ = strings.Cut(line, "#")
			if fields := strings.Fields(line); len(fields) > 1 {
				tools[fields[0]] = fields[1]
			}
		}
		for _, tool := range []string{cliMiseTool, legacyCLIMiseTool} {
			if version, ok := tools[tool]; ok {
				return version, true
			}
		}
		return "", false
	}
	var doc struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return "", false
	}
	for _, tool := range []string{cliMiseTool, legacyCLIMiseTool} {
		if version := toolVersion(doc.Tools[tool]); version != "" {
			return version, true
		}
	}
	return "", false
}

func miseRejects(path string) bool {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return !os.IsNotExist(err)
	}
	if filepath.Base(path) == ".tool-versions" {
		return !utf8.Valid(data)
	}
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return true
	}
	tools, isTable := doc["tools"].(map[string]any)
	if _, set := doc["tools"]; set && !isTable {
		return true
	}
	for _, value := range tools {
		if !miseToolValue(value) {
			return true
		}
	}
	return false
}

func miseToolValue(value any) bool {
	switch v := value.(type) {
	case string, map[string]any, []map[string]any:
		return true
	case []any:
		return !slices.ContainsFunc(v, func(item any) bool { return !miseToolValue(item) })
	}
	return false
}

func rejectedMiseFilesIn(dir string) []string {
	files, _ := pinFilesIn(dir)
	var rejected []string
	for _, name := range files {
		if path := filepath.Join(dir, filepath.FromSlash(name)); miseRejects(path) {
			rejected = append(rejected, path)
		}
	}
	return rejected
}

func rejectedMiseFiles(dir, global string) []string {
	var rejected []string
	for dir != "" {
		rejected = append(rejected, rejectedMiseFilesIn(dir)...)
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if global != "" && miseRejects(global) && !slices.ContainsFunc(rejected, func(path string) bool { return sameCanonicalPath(path, global) }) {
		rejected = append(rejected, global)
	}
	return rejected
}

func cliSelectionsIn(dir string) []VersionSource {
	files, _ := pinFilesIn(dir)
	var found []VersionSource
	for _, name := range files {
		name = filepath.FromSlash(name)
		if version, ok := cliToolSelection(filepath.Join(dir, name)); ok {
			found = append(found, VersionSource{File: name, Version: version})
		}
	}
	return found
}

func nearestCLISelection(dir, global string) (VersionSource, bool) {
	for {
		if source, ok := rootCLISelection(dir); ok {
			return source, !sameCanonicalPath(source.File, global)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return VersionSource{}, false
		}
		dir = parent
	}
}

func rootCLISelection(root string) (VersionSource, bool) {
	found := cliSelectionsIn(root)
	if len(found) == 0 {
		return VersionSource{}, false
	}
	return VersionSource{File: filepath.Join(root, found[0].File), Version: found[0].Version, State: "inherited"}, true
}

func toolVersion(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		if len(v) > 0 {
			return toolVersion(v[0])
		}
	case map[string]any:
		return toolVersion(v["version"])
	}
	return ""
}

func miseGlobalConfig() string {
	if path := os.Getenv("MISE_GLOBAL_CONFIG_FILE"); path != "" {
		return path
	}
	if dir := os.Getenv("MISE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "config.toml")
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "mise", "config.toml")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "mise", "config.toml")
	}
	return ""
}

func miseInstallsDir() string {
	data := os.Getenv("MISE_DATA_DIR")
	if data == "" {
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			data = filepath.Join(xdg, "mise")
		} else if home, err := os.UserHomeDir(); err == nil {
			data = filepath.Join(home, ".local", "share", "mise")
		}
	}
	if data == "" {
		return ""
	}
	return filepath.Join(data, "installs", strings.NewReplacer(":", "-", "/", "-").Replace(cliMiseTool))
}

func installedReleases(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var versions []*semver.Version
	for _, e := range entries {
		if v, err := semver.StrictNewVersion(e.Name()); err == nil && e.IsDir() {
			versions = append(versions, v)
		}
	}
	slices.SortFunc(versions, func(a, b *semver.Version) int { return a.Compare(b) })
	out := make([]string, 0, len(versions))
	for _, v := range versions {
		out = append(out, v.String())
	}
	return out
}

func (c *Context) VersionSelection() VersionSelection {
	in := versionSelectionInputs{collection: c.Collection, harness: c.Harness, requires: c.Config.Compatibility.Requires,
		running: CLIVersion, globalFile: miseGlobalConfig(), installsDir: miseInstallsDir()}
	if exe, err := os.Executable(); err == nil {
		in.runningPath = exe
	}
	if !DevBuildDisabled() {
		in.devBuild = ReadDevBuild(c.Collection)
	}
	if c.AdHoc {
		in.harness = ""
	}
	if c.LocalProject() {
		in.projectRoot = c.Project.Root
	}
	return observeVersionSelection(in)
}

func relativeTo(base, path string) string {
	if rel, err := filepath.Rel(base, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

func observeVersionSelection(in versionSelectionInputs) VersionSelection {
	s := VersionSelection{Requires: in.requires, Running: StatusVersionLabel(in.running), RunningPath: in.runningPath}
	command := branding.Text("{{command}}")
	notice := func(kind, text, next string) {
		s.Notices = append(s.Notices, VersionNotice{Kind: kind, Text: runtimeTextSafe(text), Next: runtimeTextSafe(next)})
	}
	start := in.collection
	if start == "" {
		start = in.projectRoot
	}
	rejected := rejectedMiseFiles(start, in.globalFile)
	for _, path := range rejected {
		notice(VersionConfigUnreadable, fmt.Sprintf("mise cannot read %s, so it selects no CLI release", relativeTo(in.collection, path)), "run `mise ls --current` to see why, then repair or remove that file")
	}
	resolves := len(rejected) == 0
	pin := ""
	if in.harness == "" {
		s.Authority = VersionSource{State: "none"}
	} else {
		file, err := pinInput(in.harness)
		s.Authority = VersionSource{File: relativeTo(in.collection, file)}
		data, readErr := os.ReadFile(file)
		switch {
		case err != nil || readErr != nil && !os.IsNotExist(readErr):
			s.Authority.State = "unreadable"
		case os.IsNotExist(readErr) && in.projectRoot != "":
			if atRoot := rejectedMiseFilesIn(in.projectRoot); len(atRoot) > 0 {
				s.Authority = VersionSource{File: atRoot[0], State: "unreadable"}
				break
			}
			root, ok := rootCLISelection(in.projectRoot)
			if !ok {
				s.Authority.State = "missing"
				notice(VersionPinMissing, "the project pins no CLI release; whatever is on PATH runs", "select one in "+filepath.Join(in.projectRoot, "mise.toml")+" or write it to "+s.Authority.File)
				break
			}
			s.Authority = VersionSource{File: root.File, Version: root.Version, State: root.State}
			if v, err := releaseVersion(root.Version); err != nil {
				s.Authority.State = "invalid"
				notice(VersionPinInvalid, fmt.Sprintf("%s selects %q, not a release version", root.File, root.Version), "select one release version such as 0.2.12 there")
			} else {
				pin = v.String()
			}
		case os.IsNotExist(readErr):
			s.Authority.State = "missing"
			notice(VersionPinMissing, "the harness pins no CLI release; whatever is on PATH runs", command+" upgrade --version <release>")
		default:
			value := strings.TrimSpace(string(data))
			s.Authority.Version = value
			if v, err := releaseVersion(value); err != nil {
				s.Authority.State = "invalid"
				notice(VersionPinInvalid, fmt.Sprintf("%s holds %q, not a release version", s.Authority.File, value), "write one release version such as 0.2.12 to "+s.Authority.File)
			} else {
				s.Authority.State = "current"
				pin = v.String()
			}
		}
		for _, name := range []string{".wtc-cli-version", ".taba-version"} { // taba:allow-wtc: reads the legacy and current pin names
			path := filepath.Join(in.harness, name)
			if path == file {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			other := VersionSource{File: relativeTo(in.collection, path), Version: strings.TrimSpace(string(data)), State: "ignored"}
			s.Legacy = append(s.Legacy, other)
			if other.Version != s.Authority.Version {
				where := " in a harness commit"
				if in.projectRoot != "" {
					where = " from the project configuration"
				}
				notice(VersionLegacyPinConflict, fmt.Sprintf("%s selects %s; %s (%s) is ignored", s.Authority.File, s.Authority.Version, other.File, other.Version),
					"keep one pin file: remove "+filepath.Base(file)+" or "+name+where)
			}
		}
		if pin != "" && in.requires != "" && in.projectRoot != "" {
			if admits, known := rangeAdmits(in.requires, pin); known && !admits {
				notice(VersionRangeExcludesPin, fmt.Sprintf("%s selects %s, outside [compatibility] requires %q in the project configuration", s.Authority.File, pin, in.requires),
					"select a release in that range there, or set requires to match it")
			}
		} else if pin != "" && in.requires != "" {
			if admits, known := rangeAdmits(in.requires, pin); known && !admits {
				notice(VersionRangeExcludesPin, fmt.Sprintf("pin %s is outside [compatibility] requires %q; the upgrade was interrupted or edited by hand", pin, in.requires),
					command+" upgrade --version "+pin+" after restoring the harness files, or set requires to match the pin")
			}
		}
	}
	if resolves && pin != "" {
		s.Selected, s.SelectedBy = pin, s.Authority.File
	}
	inherited := s.Authority.State == "inherited"
	if resolves && in.collection != "" && in.harness != "" {
		generated := filepath.Join(in.collection, "mise.toml")
		s.Generated = VersionSource{File: "mise.toml"}
		if version, ok := cliToolSelection(generated); ok {
			s.Generated.Version = version
			if pin == "" || version == pin {
				s.Generated.State = "current"
			} else {
				s.Generated.State = "stale"
				pinner := "the harness"
				if in.projectRoot != "" {
					pinner = "the project"
				}
				notice(VersionGeneratedStale, fmt.Sprintf("mise.toml selects %s, %s pins %s", version, pinner, pin), command+" env setup")
			}
			s.Selected, s.SelectedBy = version, "mise.toml"
		} else if _, err := os.Stat(generated); err != nil {
			s.Generated.State = "missing"
			if pin != "" && !inherited {
				notice(VersionGeneratedMissing, "this collection has no generated mise.toml, so nothing selects the pin here", command+" env setup")
				s.Selected, s.SelectedBy = "", ""
			}
		} else if inherited {
			s.Generated.State = "inherits"
		} else {
			s.Generated.State = "unselected"
			if pin != "" {
				notice(VersionGeneratedStale, "mise.toml does not select the pinned CLI", command+" env setup")
				s.Selected, s.SelectedBy = "", ""
			}
		}
		var beforePin []string
		for _, o := range cliSelectionsIn(in.collection) {
			overrides := slices.Contains(rootPinFiles[:slices.Index(rootPinFiles, "mise.toml")], filepath.ToSlash(o.File))
			if !overrides && (!inherited || o.File == "mise.toml") {
				break
			}
			beforePin = append(beforePin, o.File)
			if overrides {
				o.State = "override"
				s.Overrides = append(s.Overrides, o)
			}
		}
		for i, o := range s.Overrides {
			if i > 0 {
				notice(VersionLocalOverride, fmt.Sprintf("%s also selects %s, but mise prefers %s", o.File, o.Version, s.SelectedBy), "")
				continue
			}
			s.Selected, s.SelectedBy = o.Version, o.File
			notice(VersionLocalOverride, fmt.Sprintf("%s selects %s for this collection only", o.File, o.Version), "remove the entry from "+strings.Join(beforePin, " and ")+" to return to the pin")
		}
		if inherited && s.SelectedBy == s.Authority.File {
			if source, ok := nearestCLISelection(in.collection, in.globalFile); ok && !sameCanonicalPath(source.File, s.Authority.File) {
				s.Inherited = &source
				s.Selected, s.SelectedBy = source.Version, source.File
			}
		}
	}
	if resolves && s.Selected == "" && in.collection != "" {
		if source, ok := nearestCLISelection(in.collection, in.globalFile); ok {
			s.Inherited = &source
			s.Selected, s.SelectedBy = source.Version, source.File
		}
	}
	if resolves && in.collection != "" && in.globalFile != "" {
		if version, ok := cliToolSelection(in.globalFile); ok {
			s.Global = &VersionSource{File: in.globalFile, Version: version, State: "global"}
			if s.Selected == "" {
				s.Selected, s.SelectedBy = version, in.globalFile
			}
		}
	}
	s.Installed = installedReleases(in.installsDir)
	if selected, err := semver.StrictNewVersion(s.Selected); err == nil && in.installsDir != "" {
		if _, err := os.Stat(in.installsDir); err == nil && !slices.Contains(s.Installed, selected.String()) {
			notice(VersionNotInstalled, fmt.Sprintf("%s is selected but not installed", s.Selected), "mise install")
		}
		for i := len(s.Installed) - 1; i >= 0 && !edgeBuild(selected); i-- {
			newest, _ := semver.StrictNewVersion(s.Installed[i])
			if edgeBuild(newest) || newest.Prerelease() != "" && selected.Prerelease() == "" {
				continue
			}
			if newest.GreaterThan(selected) {
				notice(VersionInstalledInactive, fmt.Sprintf("%s is installed but %s selects %s", newest, s.SelectedBy, s.Selected),
					command+" upgrade --version "+newest.String()+" to pin it for the project")
			}
			break
		}
	}
	devRuns := in.devBuild != nil && in.devBuild.Version == in.running && DevBuildTakesOver(s.Selected, in.devBuild)
	if in.devBuild != nil {
		s.DevBuild = in.devBuild.Version
	}
	switch {
	case devRuns:
		notice(VersionDevBuild, fmt.Sprintf("dev build %s runs in place of %s", in.devBuild.Version, s.Selected), "set TABA_DEV_BUILD=off to run the selected release")
	case s.Selected != "" && in.running != s.Selected:
		if s.Global != nil && s.SelectedBy != s.Global.File && in.running == s.Global.Version {
			notice(VersionGlobalFallback, fmt.Sprintf("running %s from the global default %s; %s selects %s", in.running, s.Global.File, s.SelectedBy, s.Selected),
				"activate mise in this shell (`mise trust` and `mise activate`), then restart the pane")
		} else {
			notice(VersionRunningDiffers, fmt.Sprintf("running %s; %s selects %s", s.Running, s.SelectedBy, s.Selected), "restart the shell or pane in this collection")
		}
	}
	if in.requires != "" && !devRuns {
		if admits, known := rangeAdmits(in.requires, in.running); known && !admits {
			notice(VersionRunningOutsideRange, fmt.Sprintf("running %s is outside this harness's range %q", in.running, in.requires), "run the pinned release: mise install, then restart")
		}
	}
	return s
}

type RangeExclusionError struct {
	Running  string
	Requires string
	Pin      string
	Err      error
}

func (e *RangeExclusionError) Error() string {
	command := branding.Text("{{command}}")
	pin := ""
	if e.Pin != "" {
		pin = ", pin " + e.Pin
	}
	state := "is outside this project's range"
	if running, err := semver.NewVersion(e.Running); err == nil {
		if p, err := semver.NewVersion(e.Pin); err == nil && running.LessThan(p) {
			state = "is too old for this project"
		}
	}
	return fmt.Sprintf("%s %s %s (requires %s%s); run `mise install` in the collection and restart the shell or pane, then retry (%s env version explains the selection): %v",
		command, e.Running, state, e.Requires, pin, command, e.Err)
}

func (e *RangeExclusionError) Unwrap() error { return e.Err }

func (c *Context) rangeExclusion(err error) error {
	if err == nil || c.AdHoc {
		return err
	}
	var config []byte
	pin := ""
	if c.Project != nil && c.Project.Source.Owner != "" {
		config, _, _ = c.Project.configBytes()
		if data, _, readErr := c.Project.snapshotFile(".wtc-cli-version", ".taba-version"); readErr == nil { // taba:allow-wtc: reads the legacy or current pin name
			pin = strings.TrimSpace(string(data))
		}
	} else if c.Harness != "" {
		if file, readErr := configInput(c.Harness); readErr == nil {
			config, _ = os.ReadFile(file)
		}
		if file, readErr := pinInput(c.Harness); readErr == nil {
			if data, readErr := os.ReadFile(file); readErr == nil {
				pin = strings.TrimSpace(string(data))
			}
		}
	}
	requires := compatibilityRequires(string(config))
	if admits, known := rangeAdmits(requires, CLIVersion); !known || admits {
		return err
	}
	return &RangeExclusionError{Running: CLIVersion, Requires: requires, Pin: pin, Err: err}
}

func (s VersionSelection) Drift() []VersionNotice {
	var drift []VersionNotice
	for _, n := range s.Notices {
		if n.Kind != VersionLocalOverride && n.Kind != VersionDevBuild {
			drift = append(drift, n)
		}
	}
	return drift
}
