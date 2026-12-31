package taba

import (
	"bytes"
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

const ProjectCLIFloor = "0.2.12-rc.8"

const projectCLIFloorEdge = "20261212145537"

var rootPinFiles = []string{
	".mise.local.toml", "mise.local.toml", "mise/config.local.toml", ".mise/config.local.toml", ".config/mise.local.toml", ".config/mise/mise.local.toml", ".config/mise/config.local.toml",
	".mise.toml", "mise.toml", "mise/config.toml", ".mise/config.toml", ".config/mise.toml", ".config/mise/mise.toml", ".config/mise/config.toml",
	".tool-versions",
}

const rootPinConfD = ".config/mise/conf.d"

type RootPin struct {
	File     string   `json:"file"`
	Version  string   `json:"version"`
	Shadowed []string `json:"shadowed,omitempty"`
	Minimum  string   `json:"minimum,omitempty"`
	Update   string   `json:"update,omitempty"`
}

func (p *RootPin) Outdated() string {
	if p == nil || p.Minimum == "" {
		return ""
	}
	return fmt.Sprintf("%s selects %s %s, older than %s, the first release that can run a local project", p.File, branding.Name(), p.Version, p.Minimum)
}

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
	generated         bool
}

func pinFilesIn(dir string) ([]string, error) {
	confD, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(rootPinConfD)))
	if os.IsNotExist(err) {
		err = nil
	}
	var extra []string
	for _, e := range slices.Backward(confD) {
		if strings.HasSuffix(e.Name(), ".toml") {
			extra = append(extra, rootPinConfD+"/"+e.Name())
		}
	}
	return slices.Insert(slices.Clone(rootPinFiles), len(rootPinFiles)-1, extra...), err
}

func readRootPin(dir string) (*rootPinChoice, error) {
	files, err := pinFilesIn(dir)
	if err != nil {
		return nil, rootPinUnreadable{err}
	}
	_, generated, err := readRootSelection(dir)
	if err != nil {
		return nil, rootPinUnreadable{err}
	}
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
			choice = &rootPinChoice{file: name, tool: tool, value: value, generated: name == RootSelectionFile && generated != RootSelectionMissing && generated != RootSelectionConflict}
			continue
		}
		if tool != choice.tool && value != choice.value && choice.generated {
			return nil, rootPinBesideGenerated{fmt.Errorf("%s, which %s generates, selects %s %s as %s and %s selects %s as %s, and mise puts both on PATH", choice.file, branding.Name(), branding.Name(), choice.value, choice.tool, name, value, tool), name, tool}
		}
		if tool != choice.tool && value != choice.value {
			return nil, fmt.Errorf("%s selects %s %s as %s and %s selects %s as %s, and mise puts both on PATH", choice.file, branding.Name(), choice.value, choice.tool, name, value, tool)
		}
		choice.shadowed = append(choice.shadowed, name)
	}
	if choice != nil && choice.generated {
		return nil, nil
	}
	return choice, nil
}

func rootPinTools(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, rootPinUnreadable{err}
	}
	return parseRootPinTools(path, data)
}

func parseRootPinTools(path string, data []byte) (map[string]string, error) {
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
		return nil, rootPinUnreadable{fmt.Errorf("cannot read %s: %w", path, err)}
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
			return "", "", fmt.Errorf("%s names %s as %s (%s) and as %s (%s), and mise puts both on PATH", file, branding.Name(), tool, value, other, tools[other])
		}
	}
	return tool, value, nil
}

func pinRelease(value string) string {
	v := strings.TrimPrefix(value, "v")
	if cliVersionPattern.MatchString(v) {
		return v
	}
	return ""
}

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

type rootPinUnreadable struct{ error }

func (e rootPinUnreadable) Unwrap() error { return e.error }

type rootPinBesideGenerated struct {
	error
	file, tool string
}

type rootPinError struct {
	reason     string
	unreadable bool
	beside     *rootPinBesideGenerated
}

func (e rootPinError) Error() string {
	if e.beside != nil {
		return fmt.Sprintf("%s; remove %s from %s and rerun", e.reason, e.beside.tool, e.beside.file)
	}
	if e.unreadable {
		return e.reason + "; fix that file so mise can read it, or remove it, and rerun"
	}
	return fmt.Sprintf("%s; make it select one exact release, %s or later, or remove the CLI pin there", e.reason, ProjectCLIFloor)
}

func checkRootPin(root string) (*RootPin, error) {
	sel, err := readRootPin(root)
	if err != nil {
		var unreadable rootPinUnreadable
		var beside rootPinBesideGenerated
		pinErr := rootPinError{reason: fmt.Sprintf("which %s release the project root selects is unclear: %v", branding.Name(), err), unreadable: errors.As(err, &unreadable)}
		if errors.As(err, &beside) {
			pinErr.beside = &beside
		}
		return nil, pinErr
	}
	if sel == nil {
		return nil, nil
	}
	pin := &RootPin{File: sel.file, Version: sel.value, Shadowed: sel.shadowed}
	release := pinRelease(sel.value)
	if release == "" {
		return pin, rootPinError{reason: fmt.Sprintf("%s at the project root selects %s %q, which names no exact release", sel.file, branding.Name(), sel.value)}
	}
	ok, err := runsLocalProject(release)
	if err != nil {
		return pin, rootPinError{reason: fmt.Sprintf("%s at the project root selects %s %s, which cannot be compared with %s: %v", sel.file, branding.Name(), sel.value, ProjectCLIFloor, err)}
	}
	if !ok {
		pin.Minimum, pin.Update = ProjectCLIFloor, pinUpdateTarget()
	}
	return pin, nil
}

type rootPinWrite struct {
	root, path string
	pin        *RootPin
	old, new   []byte
	mode       os.FileMode
}

func prepareRootPin(root string, pin *RootPin) (*rootPinWrite, error) {
	if pin == nil || pin.Update == "" {
		return nil, nil
	}
	sel, err := readRootPin(root)
	if err != nil || sel == nil || sel.file != pin.File || sel.value != pin.Version {
		return nil, fmt.Errorf("the %s pin at %s changed since the plan, which updates %s from %s; nothing was changed, so rerun to plan again", branding.Name(), root, pin.File, pin.Version)
	}
	path, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(pin.File)))
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	updated, err := replaceRootPinVersion(filepath.Base(pin.File), data, sel.value, pin.Update)
	if err == nil {
		err = checkReplacedPin(pin.File, data, updated, pin.Update)
	}
	if err != nil {
		return nil, fmt.Errorf("%s at %s cannot be updated safely (%w); nothing was changed: change %s %s to %s there and rerun", pin.File, root, err, branding.Name(), pin.Version, pin.Update)
	}
	return &rootPinWrite{root: root, path: path, pin: pin, old: data, new: updated, mode: info.Mode().Perm()}, nil
}

func (w *rootPinWrite) write() error {
	if w == nil {
		return nil
	}
	if data, err := os.ReadFile(w.path); err != nil || !bytes.Equal(data, w.old) {
		return fmt.Errorf("%s at %s changed while it was being updated and was left as it is; rerun to update it", w.pin.File, w.root)
	}
	f, err := os.CreateTemp(filepath.Dir(w.path), "."+filepath.Base(w.path)+".taba-pin-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(w.new)
	err = errors.Join(err, f.Chmod(w.mode), f.Close())
	if err == nil {
		err = os.Rename(tmp, w.path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if sel, err := readRootPin(w.root); err != nil || sel == nil || sel.value != w.pin.Update {
		return fmt.Errorf("%s at %s was updated to %s %s, but mise would not select it there; check the file", w.pin.File, w.root, branding.Name(), w.pin.Update)
	}
	return nil
}

func updateRootPin(root string, pin *RootPin) error {
	w, err := prepareRootPin(root, pin)
	if err != nil {
		return err
	}
	return w.write()
}

func checkReplacedPin(file string, before, after []byte, to string) error {
	old, err := parseRootPinTools(file, before)
	if err != nil {
		return err
	}
	tools, err := parseRootPinTools(file, after)
	if err != nil {
		return err
	}
	if len(tools) != len(old) {
		return errors.New("the CLI entries changed")
	}
	for tool, version := range tools {
		if version != to {
			return fmt.Errorf("%s still selects %s", tool, version)
		}
	}
	return nil
}

func replaceRootPinVersion(name string, data []byte, from, to string) ([]byte, error) {
	lines := strings.SplitAfter(string(data), "\n")
	if name == ".tool-versions" {
		replaced := false
		for i, line := range lines {
			body, _, _ := strings.Cut(line, "#")
			fields := strings.Fields(body)
			if len(fields) < 2 || !cliToolName(fields[0]) || fields[1] != from {
				continue
			}
			at := strings.Index(line, fields[0]) + len(fields[0])
			at += strings.Index(line[at:], from)
			lines[i] = line[:at] + to + line[at+len(from):]
			replaced = true
		}
		if !replaced {
			return nil, errors.New("the CLI line was not found")
		}
		return []byte(strings.Join(lines, "")), nil
	}
	pinned := func(text string) (map[string]any, error) {
		var doc map[string]any
		if _, err := toml.Decode(text, &doc); err != nil {
			return nil, err
		}
		tools, _ := doc["tools"].(map[string]any)
		for tool, value := range tools {
			if !cliToolName(tool) {
				continue
			}
			switch v := value.(type) {
			case string:
				tools[tool] = to
			case []any:
				if len(v) > 0 {
					v[0] = to
				}
			case map[string]any:
				v["version"] = to
			}
		}
		return doc, nil
	}
	want, err := pinned(string(data))
	if err != nil {
		return nil, err
	}
	var current map[string]any
	if _, err := toml.Decode(string(data), &current); err != nil {
		return nil, err
	}
	for i := range lines {
		for _, quote := range []string{`"`, `'`} {
			old, replacement := quote+from+quote, quote+to+quote
			for at := 0; ; {
				n := strings.Index(lines[i][at:], old)
				if n < 0 {
					break
				}
				n += at
				candidate := slices.Clone(lines)
				candidate[i] = lines[i][:n] + replacement + lines[i][n+len(old):]
				var raw map[string]any
				if _, err := toml.Decode(strings.Join(candidate, ""), &raw); err == nil && !reflect.DeepEqual(raw, current) {
					if got, err := pinned(strings.Join(candidate, "")); err == nil && reflect.DeepEqual(got, want) {
						lines, current, at = candidate, raw, n+len(replacement)
						continue
					}
				}
				at = n + len(old)
			}
		}
	}
	result := strings.Join(lines, "")
	var got map[string]any
	if _, err := toml.Decode(result, &got); err != nil || !reflect.DeepEqual(got, want) {
		return nil, errors.New("the CLI version could not be changed without touching anything else")
	}
	return []byte(result), nil
}

func rootPinSteps(plan *InitPlan) []InitStep {
	if plan.RootPin.Outdated() == "" {
		return nil
	}
	return []InitStep{{Action: "update", Path: filepath.Join(plan.Directory, filepath.FromSlash(plan.RootPin.File)), Detail: plan.RootPin.UpdateDetail()}}
}

func attachPinAge(pin *RootPin, err error) string {
	var unclear rootPinError
	switch {
	case errors.As(err, &unclear):
		return "; " + unclear.reason
	case err != nil:
		return "; " + err.Error()
	case pin.Outdated() != "":
		return "; " + pin.Outdated()
	case pin != nil:
		return fmt.Sprintf("; mise selects %s %s from %s there", branding.Name(), pin.Version, pin.File)
	}
	return ""
}
