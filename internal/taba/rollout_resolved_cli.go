package taba

import (
	"path/filepath"
	"strings"
)

func (c *Context) catchUpResolvedCLI(report *CatchUpReport, t catchUpTarget, opt CatchUpOptions) {
	target, err := OpenCollection(filepath.Join(c.Workspace, t.collection))
	if err != nil {
		report.add("version", t.collection, "cli", "failed", "target collection unavailable; resolved CLI unknown", "", "", "")
		return
	}
	in := versionSelectionInputs{collection: target.Collection, harness: target.Harness, requires: target.Config.Compatibility.Requires,
		globalFile: miseGlobalConfig(), installsDir: miseInstallsDir()}
	if target.AdHoc {
		in.harness = ""
	}
	outcome, reason, next := resolvedCLIRow(observeVersionSelection(in), ReadDevBuild(target.Collection), opt.DryRun)
	report.add("version", t.collection, "cli", outcome, reason, "", "", "")
	if next != "" {
		report.Outcomes[len(report.Outcomes)-1].NextAction = "In target collection " + report.Outcomes[len(report.Outcomes)-1].CollectionPath + ", run `" + next + "`, then restart its shells and status pane."
	}
}

func resolvedCLIRow(s VersionSelection, dev *DevBuild, dryRun bool) (outcome, reason, next string) {
	var problems []VersionNotice
	overridden := false
	for _, n := range s.Notices {
		switch n.Kind {
		case VersionRunningDiffers, VersionGlobalFallback, VersionRunningOutsideRange, VersionInstalledInactive, VersionDevBuild:
			continue
		case VersionLocalOverride:
			overridden = true
			continue
		}
		problems = append(problems, n)
	}
	parts := []string{}
	fallback := s.Global != nil && s.Selected != "" && s.SelectedBy == s.Global.File
	switch {
	case s.Selected == "":
		parts = append(parts, "nothing selects a CLI release; whatever is on PATH runs")
	case fallback:
		parts = append(parts, "falls back to the global default "+s.Global.File+" ("+s.Selected+")")
	default:
		parts = append(parts, "selects "+s.Selected+" via "+s.SelectedBy)
	}
	if s.Authority.Version != "" {
		parts = append(parts, "harness pins "+s.Authority.Version)
	}
	if dev != nil && DevBuildTakesOver(s.Selected, dev) {
		overridden = true
		parts = append(parts, "dev build "+dev.Version+" takes over where dev mode is on")
	}
	for _, n := range problems {
		parts = append(parts, n.Text)
	}
	reason = strings.Join(parts, "; ")
	switch {
	case dryRun:
		return "planned", "before rollout: " + reason, ""
	case len(problems) > 0 || fallback || s.Selected == "":
		for _, n := range problems {
			if n.Next != "" {
				return "needs-owner", reason, n.Next
			}
		}
		return "needs-owner", reason, ""
	case overridden:
		return "overridden", reason, ""
	}
	return "current", reason, ""
}
