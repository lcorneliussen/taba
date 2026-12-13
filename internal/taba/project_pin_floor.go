package taba

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/Masterminds/semver/v3"
	"taba.sh/taba/internal/branding"
)

// ProjectCLIFloor is the first release that runs a local project: status
// reads its collections (#754) and attaching a project repository takes the
// corrected path.
const ProjectCLIFloor = "0.2.12-rc.8"

// projectCLIFloorEdge is the commit time of ProjectCLIFloor on main. Edge
// builds of the same base sort below its candidates, so their commit time
// decides.
const projectCLIFloorEdge = "20261212145537"

// rootPinFiles are the files in one folder that can select a tool, in the
// order mise prefers them. Files in .config/mise/conf.d come after
// .config/mise/config.toml, the last by name first.
var rootPinFiles = []string{
	".mise.local.toml", "mise.local.toml", "mise/config.local.toml", ".mise/config.local.toml", ".config/mise.local.toml", ".config/mise/config.local.toml",
	".mise.toml", "mise.toml", "mise/config.toml", ".mise/config.toml", ".config/mise.toml", ".config/mise/config.toml",
	".tool-versions",
}

const rootPinConfD = ".config/mise/conf.d"

// RootPin is the CLI release a project root's own files select, the file
// that selects it as mise resolves them, and the update a plan makes when
// that release cannot run the project.
type RootPin struct {
	File     string   `json:"file"`
	Version  string   `json:"version"`
	Shadowed []string `json:"shadowed,omitempty"`
	Minimum  string   `json:"minimum,omitempty"`
	Update   string   `json:"update,omitempty"`
}

// Outdated describes a pin older than the minimum, or is empty.
func (p *RootPin) Outdated() string {
	if p == nil || p.Minimum == "" {
		return ""
	}
	return fmt.Sprintf("%s selects %s %s, older than %s, the first release that can run a local project", p.File, branding.Name(), p.Version, p.Minimum)
}

// UpdateDetail is the plan step that moves an outdated pin.
func (p *RootPin) UpdateDetail() string {
	detail := fmt.Sprintf("%s; the %s pin moves to %s, and the rest of the file stays as it is", p.Outdated(), branding.Name(), p.Update)
	if len(p.Shadowed) > 0 {
		detail += fmt.Sprintf(" (%s also names %s, but mise prefers %s)", strings.Join(p.Shadowed, ", "), branding.Name(), p.File)
	}
	return detail
}

type rootPinChoice struct {
	file, tool, value string
	shadowed          []string
}

// readRootPin reads which CLI release the files in dir select, as mise
// resolves them: the first file in mise's order that names the CLI wins.
// It is nil when none names it, and an error when that cannot be told.
func readRootPin(dir string) (*rootPinChoice, error) {
	confD, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(rootPinConfD)))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var extra []string
	for _, e := range slices.Backward(confD) {
		if strings.HasSuffix(e.Name(), ".toml") {
			extra = append(extra, rootPinConfD+"/"+e.Name())
		}
	}
	files := slices.Insert(slices.Clone(rootPinFiles), len(rootPinFiles)-1, extra...)
	var choice *rootPinChoice
	for _, name := range files {
		tools, err := rootPinTools(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return nil, err
		}
		if len(tools) == 0 {
			continue
		}
		tool, value, err := rootPinTool(name, tools)
		if err != nil {
			return nil, err
		}
		if choice == nil {
			choice = &rootPinChoice{file: name, tool: tool, value: value}
			continue
		}
		if tool != choice.tool && value != choice.value {
			return nil, fmt.Errorf("%s selects %s %s as %s and %s selects %s as %s; mise keeps both, so which one runs cannot be told", choice.file, branding.Name(), choice.value, choice.tool, name, value, tool)
		}
		choice.shadowed = append(choice.shadowed, name)
	}
	return choice, nil
}

// rootPinTools reads the CLI entries of one mise file, by tool name. A missing
// file has none.
func rootPinTools(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	tools := map[string]string{}
	if filepath.Base(path) == ".tool-versions" {
		for _, line := range strings.Split(string(data), "\n") {
			line, _, _ = strings.Cut(line, "#")
			fields := strings.Fields(line)
			if len(fields) < 2 || !cliToolName(fields[0]) {
				continue
			}
			if have, ok := tools[fields[0]]; ok && have != fields[1] {
				return nil, fmt.Errorf("%s names %s twice, as %s and %s", filepath.Base(path), fields[0], have, fields[1])
			}
			tools[fields[0]] = fields[1]
		}
		return tools, nil
	}
	var doc struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	for tool, value := range doc.Tools {
		if !cliToolName(tool) {
			continue
		}
		switch v := value.(type) {
		case string:
			tools[tool] = v
		case []any:
			if s, ok := rootPinFirst(v); ok {
				tools[tool] = s
				continue
			}
			tools[tool] = ""
		case map[string]any:
			s, _ := v["version"].(string)
			tools[tool] = s
		default:
			tools[tool] = ""
		}
	}
	return tools, nil
}

func rootPinFirst(v []any) (string, bool) {
	if len(v) == 0 {
		return "", false
	}
	s, ok := v[0].(string)
	return s, ok
}

func rootPinTool(file string, tools map[string]string) (tool, value string, err error) {
	names := slices.Sorted(maps.Keys(tools))
	tool, value = names[0], tools[names[0]]
	for _, other := range names[1:] {
		if tools[other] != value {
			return "", "", fmt.Errorf("%s names %s as %s (%s) and as %s (%s); mise keeps both, so which one runs cannot be told", file, branding.Name(), tool, value, other, tools[other])
		}
	}
	return tool, value, nil
}

// pinRelease is the release a selection names exactly, or empty for
// latest, a prefix, a reference or anything else mise resolves later.
func pinRelease(value string) string {
	v := strings.TrimPrefix(value, "v")
	if cliVersionPattern.MatchString(v) {
		return v
	}
	return ""
}

// runsLocalProject reports whether a release is ProjectCLIFloor or later.
// Edge builds named <patch>-edge.<time>.g<commit> sort below every candidate
// of their patch, so for the floor's patch their commit time decides; edge
// builds named after the release before them sort by SemVer.
func runsLocalProject(version string) (bool, error) {
	v, err := semver.StrictNewVersion(version)
	if err != nil {
		return false, err
	}
	floor := semver.MustParse(ProjectCLIFloor)
	if !strings.HasPrefix(v.Prerelease(), "edge.") {
		return !v.LessThan(floor), nil
	}
	parts := strings.Split(v.Prerelease(), ".")
	if len(parts) < 2 || len(parts[1]) != len(projectCLIFloorEdge) || strings.Trim(parts[1], "0123456789") != "" {
		return false, fmt.Errorf("%s is not an edge build name", version)
	}
	base, _ := v.SetPrerelease("")
	floorBase, _ := floor.SetPrerelease("")
	if !base.Equal(&floorBase) {
		return base.GreaterThan(&floorBase), nil
	}
	return parts[1] >= projectCLIFloorEdge, nil
}

// pinUpdateTarget is the release an outdated pin moves to: the running one
// when it is a release that runs a local project, otherwise the floor.
func pinUpdateTarget() string {
	running := pinRelease(CLIVersion)
	if running == "" {
		return ProjectCLIFloor
	}
	if v, err := semver.StrictNewVersion(running); err != nil || slices.Contains(strings.Split(v.Prerelease(), "."), "edge") {
		return ProjectCLIFloor
	}
	if ok, err := runsLocalProject(running); err != nil || !ok {
		return ProjectCLIFloor
	}
	return running
}

// checkRootPin diagnoses the CLI release a project root's own files select:
// nil without one, an error when which release runs cannot be told, and an
// update to plan when it is older than ProjectCLIFloor.
func checkRootPin(root string) (*RootPin, error) {
	sel, err := readRootPin(root)
	if err != nil {
		return nil, fmt.Errorf("which %s release the project root selects cannot be told: %w; pin one exact release, %s or later, or remove the CLI pin there", branding.Name(), err, ProjectCLIFloor)
	}
	if sel == nil {
		return nil, nil
	}
	pin := &RootPin{File: sel.file, Version: sel.value, Shadowed: sel.shadowed}
	release := pinRelease(sel.value)
	if release == "" {
		return pin, fmt.Errorf("%s at the project root selects %s %q, which names no exact release; pin %s or later there, or remove the CLI pin", sel.file, branding.Name(), sel.value, ProjectCLIFloor)
	}
	ok, err := runsLocalProject(release)
	if err != nil {
		return pin, fmt.Errorf("%s at the project root selects %s %s, which cannot be compared with %s: %w; pin %s or later there, or remove the CLI pin", sel.file, branding.Name(), sel.value, ProjectCLIFloor, err, ProjectCLIFloor)
	}
	if !ok {
		pin.Minimum, pin.Update = ProjectCLIFloor, pinUpdateTarget()
	}
	return pin, nil
}

// updateRootPin moves an outdated root pin to pin.Update. It first checks
// that the root still selects what the plan found, changes only the version
// in that file, keeps a linked file linked and checks the result.
func updateRootPin(root string, pin *RootPin) error {
	if pin == nil || pin.Update == "" {
		return nil
	}
	sel, err := readRootPin(root)
	if err != nil || sel == nil || sel.file != pin.File || sel.value != pin.Version {
		return fmt.Errorf("the %s pin at %s changed since the plan, which updates %s from %s; nothing was changed, so rerun to plan again", branding.Name(), root, pin.File, pin.Version)
	}
	path, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(pin.File)))
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	updated, err := replaceRootPinVersion(filepath.Base(pin.File), data, sel.tool, sel.value, pin.Update)
	if err != nil {
		return fmt.Errorf("%s at %s cannot be updated safely (%w); change %s %s to %s there and rerun", pin.File, root, err, branding.Name(), pin.Version, pin.Update)
	}
	tmp := path + ".taba-pin"
	if err := os.WriteFile(tmp, updated, info.Mode().Perm()); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if sel, err := readRootPin(root); err != nil || sel == nil || sel.value != pin.Update {
		return fmt.Errorf("%s at %s was updated to %s %s, but mise would not select it there; check the file", pin.File, root, branding.Name(), pin.Update)
	}
	return nil
}

// replaceRootPinVersion replaces one occurrence of the CLI's version in a mise
// file and accepts the result only if nothing else in the file changed.
func replaceRootPinVersion(name string, data []byte, tool, from, to string) ([]byte, error) {
	lines := strings.SplitAfter(string(data), "\n")
	if name == ".tool-versions" {
		for i, line := range lines {
			body, _, _ := strings.Cut(line, "#")
			fields := strings.Fields(body)
			if len(fields) < 2 || fields[0] != tool || fields[1] != from {
				continue
			}
			at := strings.Index(line, tool) + len(tool)
			at += strings.Index(line[at:], from)
			lines[i] = line[:at] + to + line[at+len(from):]
			return []byte(strings.Join(lines, "")), nil
		}
		return nil, errors.New("the CLI line was not found")
	}
	var want map[string]any
	if _, err := toml.Decode(string(data), &want); err != nil {
		return nil, err
	}
	tools, _ := want["tools"].(map[string]any)
	switch v := tools[tool].(type) {
	case string:
		tools[tool] = to
	case []any:
		v[0] = to
	case map[string]any:
		v["version"] = to
	default:
		return nil, errors.New("the CLI entry was not found")
	}
	for i, line := range lines {
		for _, quote := range []string{`"`, `'`} {
			old := quote + from + quote
			if !strings.Contains(line, old) {
				continue
			}
			candidate := slices.Clone(lines)
			candidate[i] = strings.Replace(line, old, quote+to+quote, 1)
			result := strings.Join(candidate, "")
			var got map[string]any
			if _, err := toml.Decode(result, &got); err == nil && reflect.DeepEqual(got, want) {
				return []byte(result), nil
			}
		}
	}
	return nil, errors.New("the CLI version could not be changed without touching anything else")
}

// rootPinSteps is the plan step that updates an outdated root pin.
func rootPinSteps(plan *InitPlan) []InitStep {
	if plan.RootPin.Outdated() == "" {
		return nil
	}
	return []InitStep{{Action: "update", Path: filepath.Join(plan.Directory, filepath.FromSlash(plan.RootPin.File)), Detail: plan.RootPin.UpdateDetail()}}
}

// attachPinAge explains which release a root override selects, for the
// refusal that asks to remove it.
func attachPinAge(pin *RootPin, err error) string {
	switch {
	case err != nil:
		return "; " + err.Error()
	case pin.Outdated() != "":
		return "; " + pin.Outdated()
	case pin != nil:
		return fmt.Sprintf("; mise selects %s %s from %s there", branding.Name(), pin.Version, pin.File)
	}
	return ""
}
