package main

import (
	"fmt"
	"strings"

	"github.com/mattn/go-runewidth"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

func statusTable(snapshot taba.StatusSnapshot, reposOnly bool, width int) string {
	name := snapshot.Collection
	if name == "" {
		name = "(all)"
	}
	if snapshot.Standalone {
		name += " · " + taba.StatusStandaloneLabel
	} else if snapshot.AdHoc {
		name += " · " + taba.StatusAdHocLabel
	}
	header := fmt.Sprintf("%s status · %s · %s", branding.Product, name, snapshot.GeneratedAt)
	if remaining := width - runewidth.StringWidth(header); remaining > 0 {
		header += statusTUIFit(" · "+taba.StatusVersionLabel(snapshot.CLIVersion), remaining)
	}
	lines := []string{statusTUIFit(header, width)}
	lines = append(lines, statusVersionNoticeLines(snapshot, width, false)...)
	lines = append(lines, "")
	lines = append(lines, statusTUIRepoLines(snapshot, width, false)...)
	lines = append(lines, statusTUIBaseOverrideNote(snapshot, width)...)
	lines = append(lines, statusTUIRuntimeLines(snapshot, width, false)...)
	lines = append(lines, statusRuntimeProblemNote(snapshot.Runtime, width)...)
	if !reposOnly {
		lines = append(lines, statusTUIPRLines(snapshot, width, false, false)...)
		lines = append(lines, statusTUIUnenlistedNote(snapshot, width)...)
	}
	lines = append(lines, statusTUIRetiredLines(snapshot, width, false)...)
	lines = append(lines, statusUnreadableLines(snapshot, width)...)
	lines = append(lines, statusNextLines(snapshot, width, false, -1)...)
	if snapshot.StaleCount > 0 {
		lines = append(lines, "", statusTUIFit(fmt.Sprintf("%d worktree(s) behind the development tip", snapshot.StaleCount), width))
	}
	lines = append(lines, statusRetirementLines(snapshot, width)...)
	lines = append(lines, statusSyncNotes(snapshot, width)...)
	return strings.Join(lines, "\n") + "\n"
}

func statusVersionNoticeLines(snapshot taba.StatusSnapshot, width int, styled bool) []string {
	var lines []string
	for _, text := range snapshot.VersionNotices() {
		line := statusTUIFit(statusTUISafe("⚠ "+text), width)
		if styled {
			line = statusTUIStyle(line, statusToneWarning)
		}
		lines = append(lines, line)
	}
	return lines
}

// statusUnreadableLines names the collections a workspace sweep could not
// read, with their sanitized reasons.
func statusUnreadableLines(snapshot taba.StatusSnapshot, width int) []string {
	var lines []string
	for _, row := range snapshot.Unreadable {
		lines = append(lines, statusTUIFit(statusTUISafe(fmt.Sprintf("unreadable %s: %s", row.Collection, row.Reason)), width))
	}
	if len(lines) > 0 {
		lines = append([]string{""}, lines...)
	}
	return lines
}

func statusRetirementLines(snapshot taba.StatusSnapshot, width int) []string {
	var lines []string
	for _, a := range snapshot.Retirement {
		lines = append(lines, statusTUIFit(fmt.Sprintf("Retirement %s: %s (%d blockers, %d unknown) · retire --dry-run", statusTUISafe(a.Collection), a.State, len(a.Blockers), len(a.Unknowns)), width))
	}
	if len(lines) > 0 {
		lines = append([]string{""}, lines...)
	}
	return lines
}
