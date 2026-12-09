package taba

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
	"taba.sh/taba/internal/branding"
)

const (
	GlobalPinOK        = "ok"
	GlobalPinWarning   = "warning"
	GlobalPinUnchecked = "unchecked"

	GlobalPinOutdated      = "outdated"
	GlobalPinOldName       = "old_name"
	GlobalPinBothNames     = "both_names"
	GlobalPinLocalMissing  = "local_selection_missing"
	GlobalPinLatestUnknown = "latest_unknown"

	legacyCLICommand = "wtc" // taba:allow-wtc: the only command the old tool installs
)

type GlobalPinEntry struct {
	Tool        string `json:"tool"`
	Requested   string `json:"requested"`
	Source      string `json:"source,omitempty"`
	InstallPath string `json:"install_path,omitempty"`
}

type GlobalPinFinding struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Fix  string `json:"fix,omitempty"`
}

type GlobalPinReport struct {
	State    string             `json:"state"`
	Detail   string             `json:"detail"`
	Entries  []GlobalPinEntry   `json:"entries,omitempty"`
	Latest   string             `json:"latest,omitempty"`
	Findings []GlobalPinFinding `json:"findings,omitempty"`
}

type GlobalPinInputs struct {
	MiseMissing     bool
	ListErr         error
	Entries         []GlobalPinEntry
	Latest          string
	LatestErr       error
	InCollection    bool
	Resolved        []GlobalPinEntry
	ResolvedErr     error
	LegacyOnPath    string
	CollectionSetup string
}

func GlobalPinUseLatest() string {
	return "mise use -g " + cliMiseTool + "@latest"
}

func ParseMiseToolList(data []byte) ([]GlobalPinEntry, error) {
	var tools map[string][]struct {
		Requested   string `json:"requested_version"`
		InstallPath string `json:"install_path"`
		Source      struct {
			Path string `json:"path"`
		} `json:"source"`
	}
	if trimmed := strings.TrimSpace(string(data)); trimmed == "" || trimmed == "[]" {
		return nil, nil
	}
	if err := json.Unmarshal(data, &tools); err != nil {
		return nil, fmt.Errorf("cannot parse mise ls output: %w", err)
	}
	var entries []GlobalPinEntry
	for _, tool := range []string{cliMiseTool, legacyCLIMiseTool} {
		for _, e := range tools[tool] {
			entries = append(entries, GlobalPinEntry{Tool: tool, Requested: e.Requested, Source: e.Source.Path, InstallPath: e.InstallPath})
		}
	}
	return entries, nil
}

func ObserveGlobalPin(in GlobalPinInputs) GlobalPinReport {
	r := GlobalPinReport{State: GlobalPinOK, Entries: in.Entries}
	if in.MiseMissing {
		r.State, r.Detail = GlobalPinUnchecked, "mise not found; the global taba selection was not checked"
		return r
	}
	if in.ListErr != nil {
		r.State, r.Detail = GlobalPinUnchecked, "could not read the global mise configuration: "+in.ListErr.Error()
		return r
	}
	add := func(kind, text, fix string) {
		r.Findings = append(r.Findings, GlobalPinFinding{Kind: kind, Text: text, Fix: fix})
	}
	var current, legacy []GlobalPinEntry
	for _, e := range in.Entries {
		if e.Tool == legacyCLIMiseTool {
			legacy = append(legacy, e)
		} else {
			current = append(current, e)
		}
	}
	unuseLegacy := "mise unuse -g " + legacyCLIMiseTool
	switch {
	case len(legacy) > 0 && len(current) > 0:
		add(GlobalPinBothNames, fmt.Sprintf("both %s and %s are set globally; %s", describeEntries(current), describeEntries(legacy), legacyWinner(legacy, in.LegacyOnPath)), unuseLegacy)
	case len(legacy) > 0:
		add(GlobalPinOldName, fmt.Sprintf("the global default uses the old tool name %s", describeEntries(legacy)), unuseLegacy+", then "+GlobalPinUseLatest())
	}
	for _, e := range current {
		exact, err := semver.StrictNewVersion(strings.TrimPrefix(e.Requested, "v"))
		if err != nil {
			continue
		}
		if in.LatestErr != nil || in.Latest == "" {
			add(GlobalPinLatestUnknown, fmt.Sprintf("the global default pins %s; could not check the latest release", exact), "")
			continue
		}
		latest, err := semver.StrictNewVersion(strings.TrimPrefix(in.Latest, "v"))
		if err != nil {
			add(GlobalPinLatestUnknown, fmt.Sprintf("the global default pins %s; the latest release %q is not a version", exact, in.Latest), "")
			continue
		}
		r.Latest = latest.String()
		if exact.LessThan(latest) {
			add(GlobalPinOutdated, fmt.Sprintf("the global default pins %s; the latest release is %s", exact, latest), GlobalPinUseLatest())
		}
	}
	if in.InCollection && in.ResolvedErr == nil {
		if from := globalResolution(in.Entries, in.Resolved); from != "" {
			add(GlobalPinLocalMissing, fmt.Sprintf("this collection selects no taba release, so the global default %s runs here", from), in.CollectionSetup)
		}
	}
	for _, f := range r.Findings {
		if f.Kind == GlobalPinLatestUnknown {
			r.State = GlobalPinUnchecked
		}
	}
	for _, f := range r.Findings {
		if f.Kind != GlobalPinLatestUnknown {
			r.State = GlobalPinWarning
		}
	}
	switch {
	case len(r.Findings) > 0:
		r.Detail = r.Findings[0].Text
		if len(r.Findings) > 1 {
			r.Detail += fmt.Sprintf(" (+%d more)", len(r.Findings)-1)
		}
	case len(in.Entries) == 0:
		r.Detail = "no global taba entry"
	default:
		r.Detail = "global default " + describeEntries(in.Entries)
	}
	return r
}

func describeEntries(entries []GlobalPinEntry) string {
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, e.Tool+"@"+e.Requested)
	}
	return strings.Join(parts, ", ")
}

func legacyWinner(legacy []GlobalPinEntry, onPath string) string {
	for _, e := range legacy {
		if onPath != "" && e.InstallPath != "" && strings.HasPrefix(onPath, e.InstallPath+string(filepath.Separator)) {
			return "the old one provides " + legacyCLICommand + " on PATH"
		}
	}
	return "whichever mise puts first on PATH provides " + legacyCLICommand
}

func globalResolution(global, resolved []GlobalPinEntry) string {
	sources := map[string]bool{}
	for _, e := range global {
		if e.Source != "" {
			sources[e.Source] = true
		}
	}
	var fromGlobal []GlobalPinEntry
	for _, e := range resolved {
		if e.Tool != cliMiseTool {
			continue
		}
		if !sources[e.Source] {
			return ""
		}
		fromGlobal = append(fromGlobal, e)
	}
	if len(fromGlobal) == 0 {
		for _, e := range resolved {
			if sources[e.Source] {
				fromGlobal = append(fromGlobal, e)
			}
		}
	}
	return describeEntries(fromGlobal)
}

var (
	globalPinMise   = func() (string, error) { return exec.LookPath("mise") }
	globalPinLatest = queryLatestCLIRelease
)

func miseToolList(mise, dir string, args ...string) ([]GlobalPinEntry, error) {
	cmd := exec.Command(mise, append([]string{"ls", "--json"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("mise ls %s: %w", strings.Join(args, " "), err)
	}
	return ParseMiseToolList(out)
}

func (c *Context) GlobalPin() GlobalPinReport {
	mise, err := globalPinMise()
	if err != nil {
		return ObserveGlobalPin(GlobalPinInputs{MiseMissing: true})
	}
	dir := c.Collection
	if dir == "" {
		dir, _ = os.Getwd()
	}
	in := GlobalPinInputs{InCollection: c.Collection != "" && !c.AdHoc, CollectionSetup: branding.Text("{{command}}") + " env setup"}
	in.Entries, in.ListErr = miseToolList(mise, dir, "--global")
	if in.ListErr != nil {
		return ObserveGlobalPin(in)
	}
	if slices.ContainsFunc(in.Entries, func(e GlobalPinEntry) bool {
		_, err := semver.StrictNewVersion(strings.TrimPrefix(e.Requested, "v"))
		return e.Tool == cliMiseTool && err == nil
	}) {
		in.Latest, in.LatestErr = globalPinLatest()
	}
	if in.InCollection {
		in.Resolved, in.ResolvedErr = miseToolList(mise, dir, "--current")
	}
	if path, err := exec.LookPath(legacyCLICommand); err == nil {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			in.LegacyOnPath = resolved
		}
	}
	return ObserveGlobalPin(in)
}
