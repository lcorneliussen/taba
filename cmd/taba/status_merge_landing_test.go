package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"taba.sh/taba/internal/taba"
)

// Canonical snapshots from synthetic forge responses preserve two separate
// observations: the PR merged, but full branch landing could not be established.
func TestStatusMergedUnknownCanonicalSnapshots(t *testing.T) {
	for _, forge := range []string{"github-com", "bitbucket-org"} {
		t.Run(forge, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "merge-landing", forge+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var snapshot taba.StatusSnapshot
			if err := json.Unmarshal(data, &snapshot); err != nil {
				t.Fatal(err)
			}
			row := snapshot.PRs[0]
			if row.State != "MERGED" || !row.OnBranch || row.Landing == nil || row.Landing.State != "unknown" {
				t.Fatalf("fixture lost independent merge/landing facts: %+v", row)
			}
			for _, width := range []int{32, 40, 52, 80, 140, 220} {
				for _, styled := range []bool{false, true} {
					lines := statusTUIPRLines(snapshot, width, false, styled)
					layout := statusTUIPRLayout(width, row)
					start := layout.number + 1 + layout.repo + 1
					cell := strings.TrimSpace(ansi.Cut(ansi.Strip(lines[3]), start, start+layout.state))
					if cell != "merged?" {
						t.Errorf("width=%d styled=%v: known merge with unknown landing rendered as %q", width, styled, cell)
					}
					if len(lines) != 4 {
						t.Errorf("width=%d styled=%v: PR row is not one line:\n%s", width, styled, ansi.Strip(strings.Join(lines, "\n")))
					}
					// The full explanation stays inline where it fits and in help.
					out := ansi.Strip(strings.Join(lines, "\n"))
					if width >= 140 && (!strings.Contains(out, "landing unknown") || !strings.Contains(out, "inspect branch")) {
						t.Errorf("width=%d styled=%v: missing full landing explanation:\n%s", width, styled, out)
					}
					help := statusTUIModel{snapshot: snapshot, width: width, height: 80, showHelp: true}
					if flat := strings.Join(strings.Fields(ansi.Strip(strings.Join(help.contentLayout().lines, " "))), " "); !strings.Contains(flat, row.LandingLabel()) {
						t.Errorf("width=%d styled=%v: help lost landing explanation", width, styled)
					}
					for _, line := range lines {
						if ansi.StringWidth(line) > width {
							t.Errorf("width=%d: wrapping row %q", width, line)
						}
					}
				}
				if out := statusTable(snapshot, false, width); !strings.Contains(out, "merged?") || width >= 140 && (!strings.Contains(out, "landing unknown") || !strings.Contains(out, "inspect branch")) {
					t.Errorf("width=%d: plain table lost independent facts:\n%s", width, out)
				}
			}
			if snapshot.PRs[0].State != "MERGED" || snapshot.PRs[0].Landing.State != "unknown" {
				t.Fatal("renderer mutated canonical facts")
			}
		})
	}
}

func TestStatusMergeLandingStateControls(t *testing.T) {
	merged := "MERGED"
	for _, tc := range []struct {
		name string
		row  taba.StatusPRRow
		want string
	}{
		{"provider-unknown", taba.StatusPRRow{State: "UNKNOWN"}, "unknown"},
		{"draft", taba.StatusPRRow{State: "DRAFT", Draft: true}, "◇ draft"},
		{"landed", taba.StatusPRRow{State: "MERGED", Merge: &merged, OnBranch: true, Landing: &taba.StatusLanding{State: "landed"}}, "⚠ catch-up"},
		{"follow-up", taba.StatusPRRow{State: "MERGED", Merge: &merged, OnBranch: true, Landing: &taba.StatusLanding{State: "follow-up"}}, "⚠ extra"},
		{"off-branch", taba.StatusPRRow{State: "MERGED", Merge: &merged}, "merged"},
		{"off-branch-build", taba.StatusPRRow{State: "MERGED", Merge: &merged, Follow: &taba.StatusFollow{Stage: "prod", Checks: "PENDING"}}, "● prod"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.row.Repo, tc.row.Number, tc.row.Title = "widget", "7", "Synthetic control"
			lines := statusTUIPRLines(taba.StatusSnapshot{PRs: []taba.StatusPRRow{tc.row}}, 140, false, false)
			layout := statusTUIPRLayout(140, tc.row)
			start := layout.number + 1 + layout.repo + 1
			if cell := strings.TrimSpace(ansi.Cut(lines[3], start, start+layout.state)); cell != tc.want {
				t.Fatalf("state=%q want=%q", cell, tc.want)
			}
		})
	}
}

func TestStatusMergedLandingDetailGeometry(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	firstURL, secondURL := "https://github.com/example/widget/pull/7", "https://github.com/example/widget/pull/8"
	first := taba.StatusPRRow{Repo: "widget", Number: "7", State: "MERGED", OnBranch: true, URL: &firstURL,
		Landing: &taba.StatusLanding{State: "unknown"}, DisplayTitle: "MERGED — landing unknown; inspect branch; still on topic"}
	second := taba.StatusPRRow{Repo: "widget", Number: "8", State: "MERGED", OnBranch: true, URL: &secondURL,
		Landing: &taba.StatusLanding{State: "landed"}, Title: "Synthetic next PR"}
	for _, width := range []int{32, 40, 52, 80, 100, 140, 220} {
		snapshot := taba.StatusSnapshot{PRs: []taba.StatusPRRow{first, second}}
		var positions []int
		lines := statusTUIPRLines(snapshot, width, false, false, func(line int, row taba.StatusPRRow) {
			positions = append(positions, line)
		})
		wantGap := 1 // no explanation lines between PR rows at any width
		if len(positions) != 2 || positions[0] != 3 || positions[1]-positions[0] != wantGap || len(lines) != positions[1]+1 {
			t.Fatalf("width=%d: positions=%v lines=%d; want row gap %d", width, positions, len(lines), wantGap)
		}
		model := statusTUIModel{snapshot: snapshot, width: width, height: 40}
		content := model.contentLayout()
		if len(content.rows) != 2 {
			t.Fatalf("width=%d: row locations=%+v", width, content.rows)
		}
		for i, target := range []string{firstURL, secondURL} {
			row := content.rows[i]
			if row.end != row.start+1 || !strings.Contains(ansi.Strip(content.lines[row.start]), "#"+row.pr.Number) {
				t.Fatalf("width=%d: PR hit geometry lost: %+v", width, row)
			}
			if got := model.buildClickTarget(1, row.start); got != target {
				t.Fatalf("width=%d: PR hit=%q want=%q", width, got, target)
			}
		}
		// Scrolling to the second PR must use its actual rendered position.
		model.height = 6
		model.scroll = content.rows[1].start - model.viewport(content).header
		secondY := content.rows[1].start - model.viewport(content).scroll
		if got := model.buildClickTarget(1, secondY); got != secondURL {
			t.Fatalf("width=%d: scrolled PR hit=%q want=%q", width, got, secondURL)
		}
	}
}
