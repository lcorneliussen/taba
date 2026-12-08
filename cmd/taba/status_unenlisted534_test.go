package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"taba.sh/taba/internal/taba"
)

const statusDenseLongHold = "branch topic-with-a-long-name is also checked out in collection another-collection-with-a-long-name"

func statusDenseUnenlistedFixture() taba.StatusSnapshot {
	snapshot := taba.StatusSnapshot{Collection: "fixture"}
	checks, merge, review := "SUCCESS", "MERGEABLE", "approved"
	for i := range 10 {
		repo := fmt.Sprintf("repo-%02d", i)
		url := fmt.Sprintf("https://example.invalid/acme/%s/pull/%d", repo, 100+i)
		row := taba.StatusPRRow{Repo: repo, Number: fmt.Sprint(100 + i), State: "OPEN", Checks: &checks, Merge: &merge, Review: &review,
			Title: fmt.Sprintf("Synthetic change %02d", i), Slug: "acme/" + repo, URL: &url, Draft: i%4 == 1}
		row.DisplayTitle = row.Title
		if i%2 == 0 {
			row.NotEnlisted = true
			row.EnlistCommand = fmt.Sprintf("taba pr enlist '%s' %d --branch 'topic-with-a-long-name'", repo, 100+i)
			if i%4 == 0 {
				row.EnlistHold = statusDenseLongHold
			}
		}
		snapshot.PRs = append(snapshot.PRs, row)
	}
	return snapshot
}

func statusDenseEnlisted(snapshot taba.StatusSnapshot) taba.StatusSnapshot {
	snapshot.PRs = slices.Clone(snapshot.PRs)
	for i := range snapshot.PRs {
		snapshot.PRs[i].NotEnlisted, snapshot.PRs[i].EnlistCommand, snapshot.PRs[i].EnlistHold = false, "", ""
	}
	return snapshot
}

// An unenlisted PR keeps its title and one line; the marker replaces the
// enlist command and reason, which never reach the table.
func TestStatusDensePRRowsUnenlisted534(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	snapshot := statusDenseUnenlistedFixture()
	enlisted := statusDenseEnlisted(snapshot)
	render := func(s taba.StatusSnapshot, width int, styled bool) ([]string, []int) {
		var starts []int
		lines := statusTUIPRLines(s, width, false, styled, func(i int, _ taba.StatusPRRow) { starts = append(starts, i-2) })
		return lines[2:], starts
	}
	for _, width := range statusDenseWidths {
		for _, styled := range []bool{false, true} {
			label := fmt.Sprintf("width %d styled %v", width, styled)
			lines, starts := render(snapshot, width, styled)
			assertStatusDenseSection(t, label, lines, starts, 10, width)
			without, plainStarts := render(enlisted, width, styled)
			if !slices.Equal(starts, plainStarts) || len(lines) != len(without) {
				t.Fatalf("%s: enlist metadata changed row geometry", label)
			}
			if got, want := statusDenseLinkTargets(lines), statusDenseLinkTargets(without); !slices.Equal(got, want) {
				t.Fatalf("%s: enlist metadata changed link targets: %v vs %v", label, got, want)
			}
			text := ansi.Strip(strings.Join(lines, "\n"))
			for _, leak := range []string{"pr enlist", "--branch", "checked out in", "not enlisted"} {
				if strings.Contains(text, leak) {
					t.Fatalf("%s: row carries enlist prose %q:\n%s", label, leak, text)
				}
			}
			if width < 100 {
				continue
			}
			for _, line := range lines[1:] {
				plain := ansi.Strip(line)
				if !strings.Contains(plain, "Synthetic change") {
					t.Fatalf("%s: PR title not visible: %q", label, plain)
				}
				repo := regexp.MustCompile(`repo-\d\d`).FindString(plain)
				var row taba.StatusPRRow
				for _, candidate := range snapshot.PRs {
					if candidate.Repo == repo {
						row = candidate
					}
				}
				if marked := strings.Contains(plain, statusTUIUnenlistedMarker+" · Synthetic change"); marked != row.NotEnlisted {
					t.Fatalf("%s: %s marker %v, not enlisted %v: %q", label, repo, marked, row.NotEnlisted, plain)
				}
			}
		}
	}
}

// ? help lists each unenlisted PR's command and reason; opening it does not
// move the PR rows.
func TestStatusDenseUnenlistedDetailsInHelp534(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	snapshot := statusDenseUnenlistedFixture()
	snapshot.PRs[2].EnlistHold = "cached\x1b]8;;https://bad.invalid\acontrol\x1b]8;;\a\nreason"
	details := statusTUIUnenlistedDetails(snapshot)
	if len(details) != 5 {
		t.Fatalf("details = %q", details)
	}
	if !strings.Contains(details[0], "#100 repo-00 not enlisted ("+statusDenseLongHold+"): taba pr enlist 'repo-00' 100") ||
		!strings.Contains(details[3], "#106 repo-06 not enlisted: taba pr enlist 'repo-06' 106") {
		t.Fatalf("details lost values: %q", details)
	}
	if joined := strings.Join(details, ""); strings.ContainsAny(joined, "\x1b\a\n") {
		t.Fatalf("details carry cached controls: %q", joined)
	}
	for _, width := range []int{40, 80, 120} {
		closed := statusTUIModel{snapshot: snapshot, width: width, height: 200}
		open := closed
		open.showHelp = true
		before, after := closed.contentLayout(), open.contentLayout()
		helpText := strings.ReplaceAll(ansi.Strip(strings.Join(after.lines, "")), " ", "")
		if strings.Count(helpText, "prenlist'repo-04'104") != 1 || !strings.Contains(helpText, strings.ReplaceAll(statusDenseLongHold, " ", "")) {
			t.Fatalf("width %d: help repeats or omits an enlist command", width)
		}
		prStarts := func(c statusTUIContent) []int {
			var starts []int
			for _, row := range c.rows {
				if row.pr != nil {
					if row.end-row.start != 1 {
						t.Fatalf("PR row spans %d lines", row.end-row.start)
					}
					starts = append(starts, row.start)
				}
			}
			return starts
		}
		a, b := prStarts(before), prStarts(after)
		if len(a) != 10 || len(b) != 10 {
			t.Fatalf("width %d: PR rows %d/%d", width, len(a), len(b))
		}
		for i := range a {
			if a[i]-a[0] != i || b[i]-b[0] != i {
				t.Fatalf("width %d: PR rows not consecutive: %v / %v", width, a, b)
			}
		}
	}
}

// Plain output gets one note line; Markdown and JSON keep the full command
// and reason; a standalone checkout shows no marker.
func TestStatusDenseUnenlistedPlainAndStructured534(t *testing.T) {
	snapshot := statusDenseUnenlistedFixture()
	for _, width := range statusDenseWidths {
		table := statusTable(snapshot, false, width)
		notes := 0
		for _, line := range strings.Split(table, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatalf("width %d: plain line too wide: %q", width, line)
			}
			if strings.HasPrefix(line, statusTUIUnenlistedMarker+" (") {
				notes++
			}
		}
		if notes != 1 || strings.Contains(table, "\x1b") || strings.Contains(table, statusDenseLongHold) {
			t.Fatalf("width %d: plain output notes=%d:\n%s", width, notes, table)
		}
	}
	if note := statusTUIUnenlistedNote(snapshot, 200); len(note) != 2 || !strings.Contains(note[1], "(5)") ||
		!strings.Contains(note[1], "pr enlist <repo> <n> --branch <branch>") || !strings.Contains(note[1], "repo-00#100, repo-02#102") {
		t.Fatalf("plain note = %q", note)
	}
	single := snapshot
	single.PRs = snapshot.PRs[:2]
	if note := statusTUIUnenlistedNote(single, 400); len(note) != 2 || strings.TrimSpace(note[1]) != statusTUIUnenlistedDetail(single.PRs[0]) {
		t.Fatalf("single plain note = %q", note)
	}
	if statusTUIUnenlistedNote(statusDenseEnlisted(snapshot), 80) != nil || statusTUIUnenlistedDetails(statusDenseEnlisted(snapshot)) != nil {
		t.Fatal("enlisted PRs gained enlist output")
	}
	if md := snapshot.Markdown(); strings.Count(md, "_not enlisted_") != 5 || strings.Count(md, statusDenseLongHold) != 3 {
		t.Fatalf("Markdown lost enlist details:\n%s", md)
	}
	data, err := json.Marshal(snapshot)
	if err != nil || strings.Count(string(data), `"enlist_command":`) != 5 || strings.Count(string(data), `"enlist_hold":`) != 3 {
		t.Fatalf("JSON lost enlist fields: %v", err)
	}
	standalone := snapshot
	standalone.Standalone = true
	standalone.PRs = slices.Clone(snapshot.PRs)
	for i := range standalone.PRs {
		standalone.PRs[i].EnlistCommand = ""
	}
	if text := ansi.Strip(strings.Join(statusTUIPRLines(standalone, 120, false, false), "\n")); strings.Contains(text, statusTUIUnenlistedMarker) {
		t.Fatalf("standalone shows the unenlisted marker:\n%s", text)
	}
}

// A cache written before this change kept the enlist command in
// display_title; the row still shows only the marker and the title.
func TestStatusDenseUnenlistedLegacyCachedTitle534(t *testing.T) {
	snapshot := statusDenseUnenlistedFixture()
	snapshot.PRs[0].DisplayTitle = "not enlisted (" + statusDenseLongHold + ") — " + snapshot.PRs[0].EnlistCommand + "  " + snapshot.PRs[0].Title
	text := ansi.Strip(strings.Join(statusTUIPRLines(snapshot, 200, false, false), "\n"))
	if strings.Contains(text, "pr enlist") || !strings.Contains(text, statusTUIUnenlistedMarker+" · Synthetic change 00") {
		t.Fatalf("legacy cached title leaked into the row:\n%s", text)
	}
}
