package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/branding"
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
	harness := catchUpTarget{collection: "other", repo: "agent-harness", harness: true}
	report.add("repo", "other", "agent-harness", "needs-owner", "PR state unavailable; branch left untouched; github.com/o/r branch \"b\": gh pr list failed: transport failure; check network connectivity and retry", "", "", "")
	catchUpHarnessRetry(&report.Outcomes[0], harness)
	report.add("repo", "other", "api", "needs-owner", "PR state unavailable; branch left untouched; bitbucket.org/o/r branch \"b\": branch PR lookup unsupported", "", "", "")
	catchUpHarnessRetry(&report.Outcomes[1], catchUpTarget{collection: "other", repo: "api"})
	report.add("repo", "dirty", "agent-harness", "needs-owner", "local edits conflict with the tip; paths: a.md", "", "", "")
	catchUpHarnessRetry(&report.Outcomes[2], catchUpTarget{collection: "dirty", repo: "agent-harness", harness: true})
	report.add("repo", "plain", "api", "needs-owner", "closed PR branch; owner must decide continuation", "", "", "")
	catchUpHarnessRetry(&report.Outcomes[3], catchUpTarget{collection: "plain", repo: "api"})
	want := []string{
		"pr enlist agent-harness <number>` in that collection, then run `" + catchUpRetryCommand("other", "agent-harness", true) + "`.",
		"pr enlist api <number>` in that collection, then run `" + catchUpRetryCommand("other", "api", false) + "`.",
		"Once the harness is settled, `" + catchUpRetryCommand("dirty", "agent-harness", true) + "` refreshes the environment and restarts the status pane.",
	}
	for i, w := range want {
		if !strings.HasSuffix(report.Outcomes[i].NextAction, w) {
			t.Fatalf("row %d next action %q, want suffix %q", i, report.Outcomes[i].NextAction, w)
		}
	}
	if strings.Contains(report.Outcomes[3].NextAction, "catch-up") {
		t.Fatalf("non-harness row got a retry command: %q", report.Outcomes[3].NextAction)
	}
	if strings.Count(report.Outcomes[0].NextAction, "catch-up") != 1 {
		t.Fatalf("harness row repeats the retry: %q", report.Outcomes[0].NextAction)
	}
	if !strings.Contains(catchUpRetryCommand("x", "h", true), "catch-up x --harness-only --simulate --install-tools --reload-status") {
		t.Fatalf("retry command: %q", catchUpRetryCommand("x", "h", true))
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
	for _, row := range report.Outcomes {
		if row.Collection == "busy" && row.Kind == "repo" && !strings.Contains(row.NextAction, "--harness-only --simulate --install-tools --reload-status") {
			t.Fatalf("busy harness row has no retry: %+v", row)
		}
	}
	if len(panes.interrupts) != 0 || len(panes.runs) != 0 {
		t.Fatalf("busy collection's panes were touched: %q %q", panes.interrupts, panes.runs)
	}
}

func TestRolloutReportsTheResolvedCLIWithItsFix(t *testing.T) {
	if !RolloutOptions(false).ReportCLI || !RolloutOptions(true).ReportCLI {
		t.Fatal("the rollout does not report the resolved CLI")
	}
	if (CatchUpOptions{All: true}).ReportCLI {
		t.Fatal("a plain catch-up reports the resolved CLI")
	}
	c := newWorkspaceFixture(t)
	if _, err := c.NewCollection(NewOptions{Slug: "stale"}); err != nil {
		t.Fatal(err)
	}
	collection := filepath.Join(c.Workspace, "stale")
	fixtureFile(t, filepath.Join(collection, "mise.toml"), "[tools]\n\""+cliMiseTool+"\" = \"0.1.8\"\n", 0644)
	t.Setenv("MISE_GLOBAL_CONFIG_FILE", filepath.Join(t.TempDir(), "none.toml"))
	report := CatchUpReport{Initiator: c.Collection}
	c.catchUpResolvedCLI(&report, catchUpTarget{collection: "stale", harness: true}, CatchUpOptions{})
	row := report.Outcomes[len(report.Outcomes)-1]
	if row.Kind != "version" || row.Outcome != "needs-owner" || !strings.Contains(row.Reason, "selects 0.1.8 via mise.toml; harness pins 0.1.9") {
		t.Fatalf("stale collection's CLI row: %+v", row)
	}
	if row.NextAction != "In target collection "+row.CollectionPath+": "+branding.Text("{{command}} env setup")+"; then restart its shells and status pane." || report.ExitStatus != 1 {
		t.Fatalf("stale collection's next action: %q exit %d", row.NextAction, report.ExitStatus)
	}
}

func TestResolvedCLIRowShowsADevBuildAsOverridden(t *testing.T) {
	f := newVersionFixture(t, "0.2.12")
	f.install(t, "0.2.12")
	outcome, reason, next := resolvedCLIRow(observeVersionSelection(f.in), &DevBuild{Version: "0.2.13-0.dev.gabc"}, false)
	if outcome != "overridden" || !strings.Contains(reason, "dev build 0.2.13-0.dev.gabc takes over") || next != "" {
		t.Fatalf("dev build: %s %q %q", outcome, reason, next)
	}
	if outcome, _, _ := resolvedCLIRow(observeVersionSelection(f.in), &DevBuild{Version: "0.2.11"}, false); outcome != "current" {
		t.Fatalf("an older dev build counted as taking over: %s", outcome)
	}
}

func TestCatchUpGivesEveryLeftHarnessItsRetryAndPaneRow(t *testing.T) {
	c := newWorkspaceFixture(t)
	for _, slug := range []string{"detached", "pr"} {
		if _, err := c.NewCollection(NewOptions{Slug: slug}); err != nil {
			t.Fatal(err)
		}
	}
	detached := filepath.Join(c.Workspace, "detached", "harness")
	fixtureFile(t, filepath.Join(detached, "in-flight.txt"), "work in progress\n", 0644)
	fixtureGit(t, "-C", detached, "add", "in-flight.txt")
	fixtureGit(t, "-C", detached, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "detached work")
	branched := filepath.Join(c.Workspace, "pr", "harness")
	fixtureGit(t, "-C", branched, "switch", "-q", "-c", "topic")
	fixtureGit(t, "-C", branched, "remote", "set-url", "origin", "git@github.com:example/agent-harness.git")
	bin := filepath.Join(c.Workspace, "bin")
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\nprintf '%s\\n' '[{\"state\":\"OPEN\",\"isDraft\":false,\"baseRefName\":\"\"}]'\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, _ := c.CatchUp(CatchUpOptions{Collections: []string{"detached", "pr"}, Repos: []string{"harness"}, ReloadStatus: true, DryRun: true,
		NoSkills: true, NoMCP: true, NoSecrets: true, NoEnv: true, Panes: &fakeCatchUpPanes{}})
	for collection, reason := range map[string]string{"detached": "detached commits not contained", "pr": "open PR merge target unavailable or invalid"} {
		var repo, pane *CatchUpRow
		for i, row := range report.Outcomes {
			if row.Collection == collection && row.Kind == "repo" {
				repo = &report.Outcomes[i]
			}
			if row.Collection == collection && row.Kind == "pane" {
				pane = &report.Outcomes[i]
			}
		}
		if repo == nil || repo.Outcome != "needs-owner" || !strings.Contains(repo.Reason, reason) {
			t.Fatalf("%s harness row: %+v", collection, repo)
		}
		if !strings.HasSuffix(repo.NextAction, "`"+catchUpRetryCommand(collection, repo.Repo, true)+"` refreshes the environment and restarts the status pane.") {
			t.Fatalf("%s harness row has no retry: %q", collection, repo.NextAction)
		}
		if pane == nil || pane.Outcome != "skipped" || pane.Reason != "harness update needs attention; pane left running" {
			t.Fatalf("%s status pane row: %+v", collection, pane)
		}
	}
}
