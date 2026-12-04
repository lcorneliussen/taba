package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"taba.sh/taba/internal/taba"
)

// statusProfileGrace is how long a signalled one-shot run may take to unwind
// before its partial profile is written and the process exits.
var statusProfileGrace = 2 * time.Second

// statusProfileExit ends the process after a signal; tests replace it.
var statusProfileExit = os.Exit

// statusProfileRun owns the profile of one one-shot status run. With --json
// the report goes into the JSON document, or for a run that did not finish,
// as one {"profile": ...} line on stderr; with --profile it is also printed as
// a table on stderr. Stdout keeps its format either way.
type statusProfileRun struct {
	profile *taba.StatusProfile
	asJSON  bool
	table   bool
	stderr  io.Writer
	once    sync.Once
	closed  sync.Once
	exited  sync.Once
	done    chan struct{}
	stop    func()
	// received is the signal that interrupted the run, once one has.
	mu       sync.Mutex
	received os.Signal
}

// startStatusProfile starts a profile and a context that a SIGINT or SIGTERM
// cancels. A signalled run writes its partial profile and exits with 128 plus
// the signal number: when it has unwound, or at the latest
// statusProfileGrace after the signal.
func startStatusProfile(parent context.Context, asJSON, table bool, stderr io.Writer) (*statusProfileRun, context.Context) {
	run := &statusProfileRun{profile: taba.NewStatusProfile(), asJSON: asJSON, table: table, stderr: stderr, done: make(chan struct{})}
	ctx, cancel := context.WithCancel(parent)
	ctx = taba.WithStatusProfile(ctx, run.profile)
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go run.watch(signals, cancel)
	run.stop = func() {
		signal.Stop(signals)
		cancel()
	}
	return run, ctx
}

func (r *statusProfileRun) watch(signals <-chan os.Signal, cancel context.CancelFunc) {
	select {
	case <-r.done:
		return
	case received := <-signals:
		r.mu.Lock()
		r.received = received
		r.mu.Unlock()
	}
	cancel()
	timer := time.NewTimer(statusProfileGrace) //nolint:forbidigo // One bound on unwinding after a signal; repeats nothing.
	defer timer.Stop()
	select {
	case <-r.done:
		return
	case <-timer.C:
	case <-signals:
	}
	r.exitSignalled()
}

// exitSignalled writes the partial profile of a signalled run and exits with
// 128 plus the signal number. Without a signal it does nothing.
func (r *statusProfileRun) exitSignalled() {
	r.mu.Lock()
	received := r.received
	r.mu.Unlock()
	if received == nil {
		return
	}
	r.exited.Do(func() {
		r.write(nil, context.Canceled)
		code := 1
		if number, ok := received.(syscall.Signal); ok {
			code = 128 + int(number)
		}
		statusProfileExit(code)
	})
}

// finish ends the run: with no error the report belongs to the output and is
// returned for it; otherwise the partial profile is written to stderr.
func (r *statusProfileRun) finish(err error) *taba.StatusProfileReport {
	r.close()
	report := r.profile.Report(err)
	if err != nil {
		r.write(&report, err)
		return nil
	}
	return &report
}

// close stops the signal watcher; it may be called more than once. A run
// that was signalled ends here, as the signal would have ended it.
func (r *statusProfileRun) close() {
	r.closed.Do(func() {
		close(r.done)
		r.stop()
	})
	r.exitSignalled()
}

// write writes a report to stderr at most once per run: the run's own end
// and the signal watcher may race.
func (r *statusProfileRun) write(report *taba.StatusProfileReport, err error) {
	r.once.Do(func() {
		if report == nil {
			partial := r.profile.Report(err)
			report = &partial
		}
		if r.asJSON {
			if line, encodeErr := json.Marshal(struct {
				Profile taba.StatusProfileReport `json:"profile"`
			}{*report}); encodeErr == nil {
				fmt.Fprintf(r.stderr, "%s\n", line)
			}
		}
		if r.table {
			fmt.Fprint(r.stderr, report.Table())
		}
	})
}

// printTable writes the table of a completed run.
func (r *statusProfileRun) printTable(report *taba.StatusProfileReport) {
	if r.table && report != nil {
		r.once.Do(func() { fmt.Fprint(r.stderr, report.Table()) })
	}
}

// statusProfileJSON is a status snapshot with the profile of the run that
// produced it.
type statusProfileJSON struct {
	taba.StatusSnapshot
	Profile *taba.StatusProfileReport `json:"profile,omitempty"`
}

// statusProfileFlagConflict refuses --profile where there is no one-shot run
// to profile: a cached read, the process list, or the live view.
func statusProfileFlagConflict(profile, cached, procs, live bool) error {
	switch {
	case !profile:
		return nil
	case cached || procs:
		return errors.New("--profile profiles a live status run and cannot be combined with --cached or --procs")
	case live:
		return errors.New("--profile is for one-shot runs and cannot be combined with --tui or --watch")
	}
	return nil
}
