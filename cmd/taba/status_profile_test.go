package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"taba.sh/taba/internal/taba"
)

func TestStatusProfileRefusesRunsWithoutAProfile(t *testing.T) {
	for _, args := range [][]string{
		{"status", "--profile", "--cached"},
		{"status", "--profile", "--procs"},
		{"status", "--profile", "--tui"},
		{"status", "--profile", "--watch=5"},
	} {
		var asJSON bool
		root := newRootCommand(&asJSON)
		root.SetArgs(args)
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "--profile") {
			t.Fatalf("%v: err = %v", args, err)
		}
	}
	if err := statusProfileFlagConflict(false, true, true, true); err != nil {
		t.Fatalf("no --profile, no conflict: %v", err)
	}
	if err := statusProfileFlagConflict(true, false, false, false); err != nil {
		t.Fatalf("a one-shot --profile was refused: %v", err)
	}
}

func TestStatusJSONCarriesTheRunProfile(t *testing.T) {
	snapshot := taba.StatusSnapshot{Schema: 1, Collection: "demo", Repos: []taba.StatusRepo{}, PRs: []taba.StatusPRRow{}, Orphans: []taba.StatusOrphan{}}
	report := taba.NewStatusProfile().Report(nil)
	var out bytes.Buffer
	if err := writeStatusReportProfile(&out, snapshot, &report, true, false, false, 120); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema", "collection", "repos", "prs", "profile"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("status JSON lacks %q: %s", key, out.String())
		}
	}
	var profile taba.StatusProfileReport
	if err := json.Unmarshal(decoded["profile"], &profile); err != nil || profile.Outcome != "complete" || profile.ForgeCalls == nil {
		t.Fatalf("profile = %+v %v", profile, err)
	}
	// Without a profile the document is the snapshot as before.
	out.Reset()
	if err := writeStatusReport(&out, snapshot, true, false, false, 120); err != nil || strings.Contains(out.String(), "profile") {
		t.Fatalf("plain JSON: %v %s", err, out.String())
	}
	// Other formats keep stdout as it was; the table goes to stderr.
	out.Reset()
	if err := writeStatusReportProfile(&out, snapshot, &report, false, false, false, 120); err != nil || strings.Contains(out.String(), "profile") {
		t.Fatalf("Markdown: %v %s", err, out.String())
	}
}

func TestStatusProfileRunWritesThePartialProfileOfAFailedRun(t *testing.T) {
	var stderr bytes.Buffer
	run, ctx := startStatusProfile(context.Background(), true, true, &stderr)
	if run == nil || ctx.Err() != nil {
		t.Fatal("profile run did not start")
	}
	if report := run.finish(errors.New("gh: " + context.Canceled.Error())); report != nil {
		t.Fatalf("a failed run returned its report for the output: %+v", report)
	}
	if ctx.Err() == nil {
		t.Fatal("finishing did not release the run's context")
	}
	lines := strings.SplitN(stderr.String(), "\n", 2)
	var partial struct {
		Profile taba.StatusProfileReport `json:"profile"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &partial); err != nil || partial.Profile.Outcome != "failed" {
		t.Fatalf("partial profile line = %q: %v", lines[0], err)
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "status profile: failed in ") {
		t.Fatalf("partial profile table missing:\n%s", stderr.String())
	}
	run.close() // idempotent
	written := stderr.Len()
	run.printTable(nil)
	if stderr.Len() != written {
		t.Fatal("the profile was written twice")
	}
}

func TestStatusProfileRunReturnsTheReportOfACompletedRun(t *testing.T) {
	var stderr bytes.Buffer
	run, _ := startStatusProfile(context.Background(), true, false, &stderr)
	report := run.finish(nil)
	if report == nil || report.Outcome != "complete" || stderr.Len() != 0 {
		t.Fatalf("report = %+v, stderr = %q", report, stderr.String())
	}
	run.printTable(report) // no --profile: no table
	if stderr.Len() != 0 {
		t.Fatalf("a table was printed without --profile: %q", stderr.String())
	}

	run, _ = startStatusProfile(context.Background(), false, true, &stderr)
	report = run.finish(nil)
	run.printTable(report)
	run.printTable(report)
	if strings.Count(stderr.String(), "status profile: complete in ") != 1 {
		t.Fatalf("table:\n%s", stderr.String())
	}
}

func TestStatusProfileSignalCancelsTheRunAndWritesThePartialProfile(t *testing.T) {
	oldGrace, oldExit := statusProfileGrace, statusProfileExit
	t.Cleanup(func() { statusProfileGrace, statusProfileExit = oldGrace, oldExit })
	statusProfileGrace = 20 * time.Millisecond
	exited := make(chan int, 1)
	statusProfileExit = func(code int) { exited <- code }

	// A run that does not unwind within the grace period is ended for it.
	var stderr bytes.Buffer
	run := &statusProfileRun{profile: taba.NewStatusProfile(), asJSON: true, stderr: &stderr, done: make(chan struct{}), stop: func() {}}
	ctx, cancel := context.WithCancel(taba.WithStatusProfile(context.Background(), run.profile))
	signals := make(chan os.Signal, 2)
	go run.watch(signals, cancel)
	signals <- syscall.SIGTERM
	select {
	case code := <-exited:
		if code != 128+int(syscall.SIGTERM) {
			t.Fatalf("exit code = %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the signalled run did not exit")
	}
	if ctx.Err() == nil {
		t.Fatal("the signal did not cancel the run")
	}
	if !strings.Contains(stderr.String(), `{"profile":{"schema":1,"outcome":"canceled"`) {
		t.Fatalf("partial profile = %q", stderr.String())
	}

	// A run that unwinds in time writes its own partial profile and is not
	// ended by the watcher.
	statusProfileGrace = 5 * time.Second
	stderr.Reset()
	run = &statusProfileRun{profile: taba.NewStatusProfile(), table: true, stderr: &stderr, done: make(chan struct{}), stop: func() {}}
	ctx, cancel = context.WithCancel(context.Background())
	signals = make(chan os.Signal, 2)
	watched := make(chan struct{})
	go func() {
		run.watch(signals, cancel)
		close(watched)
	}()
	signals <- os.Interrupt
	<-ctx.Done()
	run.finish(ctx.Err())
	<-watched
	select {
	case code := <-exited:
		t.Fatalf("a run that unwound in time was ended with %d", code)
	default:
	}
	if strings.Count(stderr.String(), "status profile: canceled in ") != 1 {
		t.Fatalf("table:\n%s", stderr.String())
	}
}
