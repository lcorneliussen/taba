package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolvedCLIRowJudgesTheSelectionNotThisProcess(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(t *testing.T, f *versionFixture)
		dryRun  bool
		outcome string
		reason  string
		next    string
	}{
		{name: "converged", outcome: "current", reason: "selects 0.2.12 via mise.toml; harness pins 0.2.12"},
		{name: "another process runs", setup: func(t *testing.T, f *versionFixture) { f.in.running = "0.1.39" }, outcome: "current", reason: "selects 0.2.12 via mise.toml"},
		{name: "stale generated", setup: func(t *testing.T, f *versionFixture) { f.mise(t, "mise.toml", "0.2.11") }, outcome: "needs-owner", reason: "mise.toml selects 0.2.11, the harness pins 0.2.12", next: "env setup"},
		{name: "global fallback", setup: func(t *testing.T, f *versionFixture) {
			fixtureFile(t, f.in.globalFile, "[tools]\n\""+cliMiseTool+"\" = \"0.1.39\"\n", 0644)
			if err := os.Remove(filepath.Join(f.in.collection, "mise.toml")); err != nil {
				t.Fatal(err)
			}
		}, outcome: "needs-owner", reason: "falls back to the global default", next: "env setup"},
		{name: "nothing selects", setup: func(t *testing.T, f *versionFixture) {
			if err := os.Remove(filepath.Join(f.in.collection, "mise.toml")); err != nil {
				t.Fatal(err)
			}
		}, outcome: "needs-owner", reason: "nothing selects a CLI release", next: "env setup"},
		{name: "local override", setup: func(t *testing.T, f *versionFixture) { f.mise(t, "mise.local.toml", "0.2.13") }, outcome: "overridden", reason: "selects 0.2.13 via mise.local.toml"},
		{name: "dry run", setup: func(t *testing.T, f *versionFixture) { f.mise(t, "mise.toml", "0.2.11") }, dryRun: true, outcome: "planned", reason: "before rollout: selects 0.2.11"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVersionFixture(t, "0.2.12")
			f.install(t, "0.2.11", "0.2.12", "0.2.13")
			if tc.setup != nil {
				tc.setup(t, f)
			}
			outcome, reason, next := resolvedCLIRow(observeVersionSelection(f.in), nil, tc.dryRun)
			if outcome != tc.outcome || !strings.Contains(reason, tc.reason) || !strings.HasSuffix(next, tc.next) || tc.next == "" && next != "" {
				t.Fatalf("got %s %q next %q", outcome, reason, next)
			}
		})
	}
}

func TestCatchUpReportNamesTheNextStepForLeftBehindRows(t *testing.T) {
	report := CatchUpReport{Initiator: "/w/self"}
	report.add("repo", "other", "harness", "needs-owner", "PR state unavailable; branch left untouched; github.com/o/r branch \"b\": gh pr list failed: transport failure; check network connectivity and retry", "", "", "")
	report.add("repo", "other", "api", "needs-owner", "PR state unavailable; branch left untouched; bitbucket.org/o/r branch \"b\": branch PR lookup unsupported", "", "", "")
	report.add("repo", "dirty", "harness", "needs-owner", "local edits conflict with the tip; paths: a.md", "", "", "")
	report.add("repo", "plain", "api", "needs-owner", "closed PR branch; owner must decide continuation", "", "", "")
	want := []string{
		"pr enlist harness <number>` in that collection, then run `" + catchUpRetryCommand("other", "harness") + "`.",
		"pr enlist api <number>` in that collection, then run `" + catchUpRetryCommand("other", "api") + "`.",
		"Once the harness is settled, `" + catchUpRetryCommand("dirty", "harness") + "` refreshes the environment and restarts the status pane.",
	}
	for i, w := range want {
		if !strings.HasSuffix(report.Outcomes[i].NextAction, w) {
			t.Fatalf("row %d next action %q, want suffix %q", i, report.Outcomes[i].NextAction, w)
		}
	}
	if strings.Contains(report.Outcomes[3].NextAction, "catch-up") {
		t.Fatalf("non-harness row got a retry command: %q", report.Outcomes[3].NextAction)
	}
	if !strings.Contains(catchUpRetryCommand("x", "harness"), "catch-up x --harness-only --simulate --install-tools --reload-status") {
		t.Fatalf("retry command: %q", catchUpRetryCommand("x", "harness"))
	}
}

func TestCatchUpMarksTheStatusPaneOfABusyCollection(t *testing.T) {
	c := newWorkspaceFixture(t)
	if _, err := c.NewCollection(NewOptions{Slug: "busy"}); err != nil {
		t.Fatal(err)
	}
	panes := &fakeCatchUpPanes{busy: map[string]string{"busy": "blocked"}}
	opt := CatchUpOptions{Collections: []string{"busy"}, Repos: []string{"harness"}, IdleOnly: true, ReloadStatus: true, ReportCLI: true, DryRun: true,
		NoSkills: true, NoMCP: true, NoSecrets: true, NoEnv: true, Panes: panes}
	report, _ := c.CatchUp(opt)
	var pane, cli *CatchUpRow
	for i, row := range report.Outcomes {
		switch {
		case row.Collection == "busy" && row.Kind == "pane":
			pane = &report.Outcomes[i]
		case row.Collection == "busy" && row.Kind == "version":
			cli = &report.Outcomes[i]
		}
	}
	if pane == nil || pane.Outcome != "skipped" || pane.Reason != "agent blocked; status pane left running on its current binary" {
		t.Fatalf("busy collection's status pane: %+v", pane)
	}
	if cli == nil || cli.Outcome != "planned" || !strings.HasPrefix(cli.Reason, "before rollout: ") {
		t.Fatalf("busy collection's CLI row: %+v", cli)
	}
	if len(panes.interrupts) != 0 || len(panes.runs) != 0 {
		t.Fatalf("busy collection's panes were touched: %q %q", panes.interrupts, panes.runs)
	}
}
