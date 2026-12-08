package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func indexAfter(steps []string, from int, want string) int {
	for i := from; i < len(steps); i++ {
		if steps[i] == want {
			return i
		}
	}
	return -1
}

func TestOpenNamesItsSlowStepsInOrder(t *testing.T) {
	c, _, _, _, _ := openTestFixture(t)
	countSettleSleeps(t)
	var steps []string
	opt := openOptions{Session: "test", Tools: []string{"browse"}, Progress: func(step string) { steps = append(steps, step) }}
	if item := openCollection(c, "sample", opt, "narrow", true, true); item.Error != "" {
		t.Fatalf("open failed: %+v", item)
	}
	at := 0
	for _, want := range []string{
		"sample: reading the workspace",
		"sample: creating the workspace",
		"sample: arranging the narrow layout",
		"sample: adding the browse pane",
		"sample: waiting for the panes to settle",
		"sample: starting the agent",
		"sample: starting the status pane",
	} {
		next := indexAfter(steps, at, want)
		if next < 0 {
			t.Fatalf("step %q missing or out of order in %q", want, steps)
		}
		at = next
	}

	steps = nil
	if item := openCollection(c, "sample", opt, "narrow", true, true); item.Error != "" {
		t.Fatalf("reopen failed: %+v", item)
	}
	for _, step := range steps {
		if strings.Contains(step, "creating") || strings.Contains(step, "adding") || strings.Contains(step, "arranging") || strings.Contains(step, "settle") || strings.Contains(step, "starting") {
			t.Fatalf("reopen named a step it did not run: %q in %q", step, steps)
		}
	}
}

func TestOpenWithoutProgressStillOpens(t *testing.T) {
	c, _, _, _, _ := openTestFixture(t)
	countSettleSleeps(t)
	if item := openCollection(c, "sample", openOptions{Session: "test", NoAgent: true}, "wide", true, true); item.Error != "" {
		t.Fatalf("open failed: %+v", item)
	}
}

func TestOpenPipedPrintsNoProgress(t *testing.T) {
	_, _, _, _, collection := openTestFixture(t)
	countSettleSleeps(t)
	for _, args := range [][]string{
		{"open", "--no-agent", "--no-status"},
		{"open", "--list"},
		{"open", "--json", "--no-agent", "--no-status"},
	} {
		stdout, stderr, err := initCLI(t, collection, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, stderr)
		}
		for _, out := range []string{stdout, stderr} {
			if strings.Contains(out, "\x1b") || strings.Contains(out, "\r") {
				t.Fatalf("%v wrote terminal control output when piped: %q", args, out)
			}
		}
	}
}

func TestOpenFailureLeavesNoProgressBehind(t *testing.T) {
	c, _, _, _, _ := openTestFixture(t)
	countSettleSleeps(t)
	t.Setenv("OPEN_TEST_FAIL_PANE_RUN", "1")
	var out bytes.Buffer
	clock := newProgressClock()
	p := newProgress(&out, progressMode{spinner: true, osc94: true}, "opening sample", clock.now)
	opt := openOptions{Session: "test", NoAgent: true, Progress: func(step string) {
		p.Step(step)
		clock.advance(progressShowAfter)
		p.tick()
	}}
	item := openCollection(c, "sample", opt, "narrow", true, true)
	if !strings.Contains(item.Error, "synthetic pane failure") {
		t.Fatalf("the pane failure did not surface: %+v", item)
	}
	if !strings.Contains(out.String(), "sample: starting the status pane") {
		t.Fatalf("the failing step was never drawn: %q", out.String())
	}
	p.Stop()
	if got := out.String(); !strings.HasSuffix(got, progressClearLine+progressOSC94Clear) {
		t.Fatalf("a failed open left the line or OSC 9;4 progress behind: %q", got)
	}
}

type recordedProgress struct {
	started []string
	steps   []string
	stops   int
}

func recordOpenProgress(t *testing.T) *recordedProgress {
	t.Helper()
	got := &recordedProgress{}
	previous := openStartProgress
	openStartProgress = func(step string, machine bool) (func(string), func()) {
		got.started = append(got.started, step)
		return func(step string) { got.steps = append(got.steps, step) }, func() {
			if got.stops == 0 {
				fmt.Print("<progress stopped>\n")
			}
			got.stops++
		}
	}
	t.Cleanup(func() { openStartProgress = previous })
	return got
}

func TestOpenCommandReportsStepsAndStopsTheLine(t *testing.T) {
	_, _, _, _, collection := openTestFixture(t)
	countSettleSleeps(t)
	got := recordOpenProgress(t)
	stdout, stderr, err := initCLI(t, collection, "open", "--no-agent", "--no-status")
	if err != nil {
		t.Fatalf("open: %v\n%s", err, stderr)
	}
	stopped, result := strings.Index(stdout, "<progress stopped>"), strings.Index(stdout, "==> sample:")
	if stopped < 0 || result < 0 || stopped > result {
		t.Fatalf("open printed its results before stopping the line:\n%s", stdout)
	}
	if len(got.started) != 1 || got.started[0] != "opening sample" {
		t.Fatalf("open started %q", got.started)
	}
	if indexAfter(got.steps, 0, "sample: creating the workspace") < 0 {
		t.Fatalf("open reported no steps to its line: %q", got.steps)
	}
	if got.stops == 0 {
		t.Fatal("open never stopped its line")
	}
}

func TestNewOpenReportsStepsAndStopsTheLine(t *testing.T) {
	c, _, _, _, collection := openTestFixture(t)
	countSettleSleeps(t)
	got := recordOpenProgress(t)
	if err := openAfterNew(c, collection, true, false, false); err != nil {
		t.Fatalf("new --open: %v", err)
	}
	if len(got.started) != 1 || got.started[0] != "opening sample" || indexAfter(got.steps, 0, "sample: creating the workspace") < 0 || got.stops == 0 {
		t.Fatalf("new --open progress: started %q, steps %q, stops %d", got.started, got.steps, got.stops)
	}
}

func TestOpenTrimDryRunDoesNotSayItIsClosing(t *testing.T) {
	_, _, _, _, collection := openTestFixture(t)
	countSettleSleeps(t)
	if _, stderr, err := initCLI(t, collection, "open", "--no-agent", "--no-status", "--add", "shell"); err != nil {
		t.Fatalf("open: %v\n%s", err, stderr)
	}
	got := recordOpenProgress(t)
	if _, stderr, err := initCLI(t, collection, "open", "--trim", "--dry-run"); err != nil {
		t.Fatalf("open --trim --dry-run: %v\n%s", err, stderr)
	}
	if len(got.started) != 1 || got.started[0] != "reading sample" || indexAfter(got.steps, 0, "sample: checking idle tool panes") < 0 {
		t.Fatalf("a trim dry run reported closing: started %q, steps %q", got.started, got.steps)
	}
	for _, step := range got.steps {
		if strings.Contains(step, "closing") {
			t.Fatalf("a trim dry run reported closing: %q", got.steps)
		}
	}
}
