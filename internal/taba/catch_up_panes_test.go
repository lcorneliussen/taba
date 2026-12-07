package taba

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeCatchUpPanes struct {
	busy       map[string]string
	foreground []string
	interrupts []string
	runs       []string
}

func (f *fakeCatchUpPanes) AgentBusy(collection string) (string, error) {
	if collection == "broken" {
		return "", errors.New("synthetic lookup failure")
	}
	return f.busy[collection], nil
}

func (f *fakeCatchUpPanes) StatusPane(context.Context, string) (string, bool, error) {
	return "block:status", false, nil
}

func (f *fakeCatchUpPanes) Foreground(context.Context, string) ([]string, error) {
	return f.foreground, nil
}

func (f *fakeCatchUpPanes) Interrupt(_ context.Context, pane string) error {
	f.interrupts = append(f.interrupts, pane)
	f.foreground = []string{"-zsh"}
	return nil
}

func (f *fakeCatchUpPanes) Run(_ context.Context, pane, command string) error {
	f.runs = append(f.runs, pane+" "+command)
	f.foreground = []string{"wtc", "status", "--tui"}
	return nil
}

func TestCatchUpIdleOnlyAsksTheCollectionsPanes(t *testing.T) {
	c := newWorkspaceFixture(t)
	for _, slug := range []string{"busy", "silent", "quiet", "broken"} {
		if _, err := c.NewCollection(NewOptions{Slug: slug}); err != nil {
			t.Fatal(err)
		}
	}
	panes := &fakeCatchUpPanes{busy: map[string]string{"busy": "working", "silent": "unknown"}}
	opt := CatchUpOptions{Collections: []string{"busy", "silent", "quiet", "broken"}, Repos: []string{"harness"}, IdleOnly: true, DryRun: true, NoSkills: true, NoMCP: true, NoSecrets: true, NoEnv: true, Panes: panes}
	report, _ := c.CatchUp(opt)
	outcomes := map[string]string{}
	for _, row := range report.Outcomes {
		if row.Kind == "repo" {
			outcomes[row.Collection] = row.Outcome + ": " + row.Reason
		}
	}
	for name, want := range map[string]string{"busy": "needs-owner: agent working", "silent": "needs-owner: agent unknown", "broken": "needs-owner: agent unknown: synthetic lookup failure"} {
		if !strings.HasPrefix(outcomes[name], want) {
			t.Fatalf("%s: got %q, want %q", name, outcomes[name], want)
		}
	}
	if strings.HasPrefix(outcomes["quiet"], "needs-owner") || outcomes["quiet"] == "" {
		t.Fatalf("idle collection was left alone: %v", outcomes)
	}
}

func TestCatchUpReloadsTheStatusPaneThroughTheCollectionsPanes(t *testing.T) {
	c := newWorkspaceFixture(t)
	panes := &fakeCatchUpPanes{foreground: []string{"wtc", "status", "--tui"}}
	start := time.Unix(1700000000, 0)
	now := start
	ctx := reloadLogicalContext{Context: context.Background(), deadline: start.Add(catchUpStatusReloadTimeout)}
	ops := catchUpReloadOps{ctx: ctx, now: func() time.Time { return now }, wait: func(context.Context) error { now = now.Add(time.Second); return nil }}
	ops.run = func(_ context.Context, name, _ string, args ...string) ([]byte, error) {
		t.Fatalf("reload ran %s %v instead of using the collection's panes", name, args)
		return nil, nil
	}
	report := CatchUpReport{Initiator: c.Collection}
	c.catchUpReloadStatusWithOps(&report, reloadTarget(c), CatchUpOptions{ReloadStatus: true, Panes: panes}, ops)
	reloadAssert(t, report, "restarted", "observed status process in block:status")
	if len(panes.interrupts) != 1 || len(panes.runs) != 1 || !strings.HasSuffix(panes.runs[0], "&& wtc status --tui") {
		t.Fatalf("status pane was not interrupted and restarted once: %q %q", panes.interrupts, panes.runs)
	}
}

func TestCatchUpProgressNamesStepsWithoutChangingTheReport(t *testing.T) {
	c := newWorkspaceFixture(t)
	for _, slug := range []string{"busy", "quiet"} {
		if _, err := c.NewCollection(NewOptions{Slug: slug}); err != nil {
			t.Fatal(err)
		}
	}
	options := func() CatchUpOptions {
		panes := &fakeCatchUpPanes{busy: map[string]string{"busy": "working"}}
		return CatchUpOptions{Collections: []string{"busy", "quiet"}, Repos: []string{"harness"}, IdleOnly: true, DryRun: true, NoSkills: true, NoMCP: true, NoSecrets: true, NoEnv: true, Panes: panes}
	}
	plain, plainErr := c.CatchUp(options())
	var steps []string
	opt := options()
	opt.Progress = func(step string) { steps = append(steps, step) }
	reported, err := c.CatchUp(opt)
	if (err == nil) != (plainErr == nil) || !reflect.DeepEqual(reported.Outcomes, plain.Outcomes) {
		t.Fatalf("progress changed the result:\n%v %+v\n%v %+v", plainErr, plain.Outcomes, err, reported.Outcomes)
	}
	if !slices.Contains(steps, "checking the agent in busy") {
		t.Fatalf("missing the agent check in %q", steps)
	}
	for _, collection := range []string{"busy", "quiet"} {
		if !slices.ContainsFunc(steps, func(step string) bool { return strings.HasPrefix(step, "catching up "+collection+"/") }) {
			t.Fatalf("missing the catch-up of %s in %q", collection, steps)
		}
	}
}

func TestCatchUpProgressHidesTheLineBeforeHooksWrite(t *testing.T) {
	c := newWorkspaceFixture(t)
	owner := filepath.Join(c.Workspace, ".bare", "widget.git")
	fixtureGit(t, "--git-dir="+owner, "worktree", "add", "--detach", filepath.Join(c.Collection, "widget"), "origin/main")
	// The hook and the progress callback write one shared log, so its order
	// is the order in which they ran.
	events := filepath.Join(c.Workspace, "events")
	fixtureFile(t, filepath.Join(c.Harness, "hooks", "wtc", "secrets.link.pre.sh"), "#!/bin/sh\necho hook >> '"+events+"'\necho 'hook output on the terminal' >&2\n", 0755) // taba:allow-wtc: harness hooks live in hooks/wtc
	record := func(line string) {
		f, err := os.OpenFile(events, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(line + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	report, err := c.CatchUp(CatchUpOptions{Repos: []string{"widget"}, NoSkills: true, NoMCP: true, NoEnv: true,
		Progress: func(step string) { record("step:" + step) }})
	if err != nil || report.ExitStatus != 0 {
		t.Fatalf("catch-up failed: %+v %v", report, err)
	}
	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	hook := slices.Index(lines, "hook")
	if hook < 1 || lines[hook-1] != "step:" {
		t.Fatalf("the line was not hidden right before the hook wrote: %q", lines)
	}
	fetch := slices.Index(lines, "step:fetching widget")
	target := slices.Index(lines, "step:catching up "+filepath.Base(c.Collection)+"/widget")
	if fetch < 0 || target < fetch || hook < target {
		t.Fatalf("want fetch, then the target, then the hook: %q", lines)
	}
}

type herdrRoutingPanes struct {
	*fakeCatchUpPanes
	inHerdr bool
}

func (r herdrRoutingPanes) InHerdr(string) bool { return r.inHerdr }

// A router hands herdr collections back to catch-up's own herdr path, so the
// reload keeps its skip when herdr is missing; other collections use its panes.
func TestCatchUpReloadHandsHerdrCollectionsBackFromARouter(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("PATH", t.TempDir()) // no herdr
	reload := func(inHerdr bool) (CatchUpReport, *fakeCatchUpPanes) {
		panes := &fakeCatchUpPanes{foreground: []string{"taba", "status", "--tui"}}
		start := time.Unix(1700000000, 0)
		now := start
		ctx := reloadLogicalContext{Context: context.Background(), deadline: start.Add(catchUpStatusReloadTimeout)}
		ops := catchUpReloadOps{ctx: ctx, now: func() time.Time { return now }, wait: func(context.Context) error { now = now.Add(time.Second); return nil }}
		ops.run = func(_ context.Context, name, _ string, args ...string) ([]byte, error) {
			t.Fatalf("reload ran %s %v without herdr installed", name, args)
			return nil, nil
		}
		report := CatchUpReport{Initiator: c.Collection}
		c.catchUpReloadStatusWithOps(&report, reloadTarget(c), CatchUpOptions{ReloadStatus: true, Panes: herdrRoutingPanes{panes, inHerdr}}, ops)
		return report, panes
	}
	report, panes := reload(true)
	reloadAssert(t, report, "skipped", "herdr unavailable; no pane control attempted")
	if len(panes.interrupts)+len(panes.runs) != 0 {
		t.Fatalf("a herdr collection was reloaded through the router's panes: %q %q", panes.interrupts, panes.runs)
	}
	report, panes = reload(false)
	reloadAssert(t, report, "restarted", "observed status process in block:status")
	if len(panes.runs) != 1 {
		t.Fatalf("another runtime's collection was not reloaded through the router: %q", panes.runs)
	}
}
