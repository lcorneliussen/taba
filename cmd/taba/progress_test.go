package main

import (
	"bytes"
	"errors"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// progressEnv is a fixed environment for a caller.
func progressEnv(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

func progressTerminal(values map[string]string) progressCaller {
	return progressCaller{lookup: progressEnv(values), stdoutTTY: true, stderrTTY: true}
}

func TestProgressModeFollowsTheCaller(t *testing.T) {
	ghostty := map[string]string{"TERM": "xterm-ghostty", "TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.3"}
	with := func(name, value string) map[string]string {
		env := map[string]string{}
		for k, v := range ghostty {
			env[k] = v
		}
		env[name] = value
		return env
	}
	for _, tc := range []struct {
		name   string
		caller progressCaller
		want   progressMode
	}{
		{"a person at a terminal", progressTerminal(ghostty), progressMode{spinner: true, osc94: true}},
		{"stdout piped", progressCaller{lookup: progressEnv(ghostty), stderrTTY: true}, progressMode{}},
		{"stderr piped", progressCaller{lookup: progressEnv(ghostty), stdoutTTY: true}, progressMode{}},
		{"--json or quiet", progressCaller{lookup: progressEnv(ghostty), stdoutTTY: true, stderrTTY: true, machine: true}, progressMode{}},
		{"CI", progressTerminal(with("CI", "1")), progressMode{}},
		{"CI=true", progressTerminal(with("CI", "true")), progressMode{}},
		{"TABA_OUTPUT=plain", progressTerminal(with("TABA_OUTPUT", "plain")), progressMode{}},
		{"TABA_OUTPUT=PLAIN", progressTerminal(with("TABA_OUTPUT", " PLAIN ")), progressMode{}},
		{"legacy WTC_OUTPUT=plain", progressTerminal(with("WTC_OUTPUT", "plain")), progressMode{}}, // taba:allow-wtc: the legacy spelling still has to work
		{"TABA_OUTPUT=auto", progressTerminal(with("TABA_OUTPUT", "auto")), progressMode{spinner: true, osc94: true}},
		{"dumb terminal", progressTerminal(with("TERM", "dumb")), progressMode{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectProgressMode(tc.caller); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	// An agent pane is a terminal too; the agent environment decides.
	for _, name := range progressAgentEnv {
		t.Run("agent "+name, func(t *testing.T) {
			if got := detectProgressMode(progressTerminal(with(name, "1"))); got != (progressMode{}) {
				t.Fatalf("%s=1 on a terminal: got %+v, want plain", name, got)
			}
			if got := detectProgressMode(progressTerminal(with(name, ""))); !got.spinner {
				t.Fatalf("%s set but empty should not count as an agent: got %+v", name, got)
			}
		})
	}
}

func TestProgressOSC94Allowlist(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"Ghostty 1.2", map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.0"}, true},
		{"Ghostty 2.0", map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "2.0.1"}, true},
		{"Ghostty tip build", map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.3.0-main+abc"}, true},
		{"Ghostty 1.1 reads OSC 9 as a notification", map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.1.3"}, false},
		{"Ghostty without a version", map[string]string{"TERM_PROGRAM": "ghostty"}, false},
		{"Windows Terminal", map[string]string{"WT_SESSION": "c0ffee"}, true},
		{"ConEmu", map[string]string{"ConEmuANSI": "ON"}, true},
		{"iTerm2", map[string]string{"TERM_PROGRAM": "iTerm.app"}, false},
		{"iTerm2 by LC_TERMINAL", map[string]string{"LC_TERMINAL": "iTerm2", "WT_SESSION": "c0ffee"}, false},
		{"iTerm2 with an inherited WT_SESSION", map[string]string{"TERM_PROGRAM": "iTerm.app", "WT_SESSION": "c0ffee"}, false},
		{"Apple Terminal", map[string]string{"TERM_PROGRAM": "Apple_Terminal"}, false},
		{"unknown", map[string]string{"TERM": "xterm-256color"}, false},
		{"Ghostty under herdr", map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.0", "HERDR_ENV": "1"}, false},
		{"Ghostty under a herdr pane", map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.0", "HERDR_PANE_ID": "p1"}, false},
		{"Ghostty under Rex", map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.0", "REX_BLOCK": "b1"}, false},
		{"Windows Terminal under tmux", map[string]string{"WT_SESSION": "c0ffee", "TMUX": "/tmp/tmux"}, false},
		{"Ghostty under Zellij", map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.0", "ZELLIJ": "0"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := progressOSC94(progressEnv(tc.env)); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			// The whole stream: an allowed terminal gets set and clear, any
			// other none at all.
			var out bytes.Buffer
			clock := newProgressClock()
			p := newProgress(&out, detectProgressMode(progressTerminal(tc.env)), "fetching repositories", clock.now)
			clock.advance(progressShowAfter)
			p.tick()
			p.Stop()
			got := out.String()
			if tc.want {
				if !strings.Contains(got, progressOSC94Busy) || !strings.HasSuffix(got, progressOSC94Clear) {
					t.Fatalf("want OSC 9;4 set then clear, got %q", got)
				}
			} else if strings.Contains(got, "\x1b]9") {
				t.Fatalf("OSC 9 sent to a terminal not known to draw OSC 9;4: %q", got)
			}
		})
	}
}

type progressClock struct{ at time.Time }

func newProgressClock() *progressClock { return &progressClock{at: time.Unix(1700000000, 0)} }

func (c *progressClock) now() time.Time { return c.at }

func (c *progressClock) advance(d time.Duration) { c.at = c.at.Add(d) }

func TestProgressSpinnerLifecycle(t *testing.T) {
	var out bytes.Buffer
	clock := newProgressClock()
	p := newProgress(&out, progressMode{spinner: true}, "fetching repositories", clock.now)

	// A fast step draws nothing and leaves nothing behind.
	p.tick()
	if out.Len() != 0 {
		t.Fatalf("drew before %s: %q", progressShowAfter, out.String())
	}
	clock.advance(progressShowAfter)
	p.tick()
	if got := out.String(); got != progressClearLine+progressFrames[1]+" fetching repositories" {
		t.Fatalf("first frame: %q", got)
	}
	out.Reset()
	p.Step("catching up demo/harness")
	if got := out.String(); got != progressClearLine+progressFrames[1]+" catching up demo/harness" {
		t.Fatalf("step redraw: %q", got)
	}
	out.Reset()
	p.tick()
	if got := out.String(); got != progressClearLine+progressFrames[2]+" catching up demo/harness" {
		t.Fatalf("next frame: %q", got)
	}

	// A hook writes to the terminal: the line goes, and stays gone until
	// the next named step.
	out.Reset()
	p.Step("")
	p.tick()
	if got := out.String(); got != progressClearLine {
		t.Fatalf("hidden step: %q", got)
	}
	out.Reset()
	p.Step("catching up demo/taba")
	p.tick()
	if got := out.String(); got != progressClearLine+progressFrames[3]+" catching up demo/taba" {
		t.Fatalf("resumed step: %q", got)
	}

	// Stop clears the line once; nothing is drawn afterwards.
	out.Reset()
	p.Stop()
	p.Stop()
	p.tick()
	p.Step("too late")
	if got := out.String(); got != progressClearLine {
		t.Fatalf("stop: %q", got)
	}
	if strings.Contains(out.String(), "\x1b]9") {
		t.Fatalf("OSC 9 sent without osc94 mode: %q", out.String())
	}
}

func TestProgressStopsCleanlyWhenNothingWasDrawn(t *testing.T) {
	var out bytes.Buffer
	clock := newProgressClock()
	p := newProgress(&out, progressMode{spinner: true, osc94: true}, "upgrading", clock.now)
	p.tick()
	p.Stop()
	if out.Len() != 0 {
		t.Fatalf("a step shorter than %s wrote %q", progressShowAfter, out.String())
	}
}

func TestProgressClearsOnError(t *testing.T) {
	var out bytes.Buffer
	clock := newProgressClock()
	failing := func() error {
		p := newProgress(&out, progressMode{spinner: true, osc94: true}, "upgrading taba", clock.now)
		defer p.Stop()
		clock.advance(time.Second)
		p.tick()
		return errors.New("synthetic failure")
	}
	if err := failing(); err == nil {
		t.Fatal("want the error")
	}
	got := out.String()
	if !strings.HasSuffix(got, progressClearLine+progressOSC94Clear) {
		t.Fatalf("error path left the terminal drawn: %q", got)
	}
}

func TestProgressNeverWidensPastTheTerminal(t *testing.T) {
	var out bytes.Buffer
	clock := newProgressClock()
	p := newProgress(&out, progressMode{spinner: true}, "catching up a-very-long-collection-name/with-a-long-repository\nand a second line", clock.now)
	p.width = 24
	clock.advance(progressShowAfter)
	p.tick()
	line := strings.TrimPrefix(out.String(), progressClearLine)
	if strings.ContainsAny(line, "\r\n") || ansi.StringWidth(line) > 23 {
		t.Fatalf("line wraps or breaks a %d-column terminal: %q (%d cells)", p.width, line, ansi.StringWidth(line))
	}
}

func TestProgressPlainModeWritesNothing(t *testing.T) {
	var out bytes.Buffer
	clock := newProgressClock()
	env := map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.0", "WT_SESSION": "x"}
	for _, caller := range []progressCaller{
		{lookup: progressEnv(env), stdoutTTY: true, stderrTTY: true, machine: true}, // --json
		{lookup: progressEnv(env), stderrTTY: true},                                 // piped
		progressTerminal(map[string]string{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.2.0", "CLAUDECODE": "1"}),
	} {
		p := newProgress(&out, detectProgressMode(caller), "refreshing status", clock.now)
		p.run()
		clock.advance(time.Minute)
		p.tick()
		p.Step("refreshing status: Checking remote refs")
		p.Step("")
		p.Stop()
	}
	var none *progress
	none.Step("x")
	none.Stop()
	if out.Len() != 0 {
		t.Fatalf("plain output got progress bytes: %q", out.String())
	}
}

func TestProgressMachineArgs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"status"}, false},
		{[]string{"catch-up", "--json"}, true},
		{[]string{"--json", "status"}, true},
		{[]string{"status", "--json=true"}, true},
		{[]string{"status", "--json=false"}, false},
		{[]string{"status", "--silent"}, true},
		{[]string{"upgrade", "--quiet"}, true},
		{[]string{"review", "run", "--", "--json"}, false},
		{[]string{"status", "--jsonish"}, false},
	} {
		if got := progressMachineArgs(tc.args); got != tc.want {
			t.Errorf("%q: got %v, want %v", tc.args, got, tc.want)
		}
	}
}

// progressSyncWriter is a buffer the frame goroutine and the test share.
type progressSyncWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *progressSyncWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(b)
}

func (w *progressSyncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestProgressClearsOnInterrupt(t *testing.T) {
	// The test's own handler receives the signal the reporter delivers
	// again, as a command's handler would; without one the default action
	// would end the test binary.
	caught := make(chan os.Signal, 4)
	signal.Notify(caught, os.Interrupt)
	defer signal.Stop(caught)

	out := &progressSyncWriter{}
	clock := newProgressClock()
	p := newProgress(out, progressMode{spinner: true, osc94: true}, "fetching repositories", clock.now)
	p.redeliver = true
	clock.advance(progressShowAfter)
	p.tick()
	p.run()
	defer p.Stop()

	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-caught:
	case <-time.After(5 * time.Second):
		t.Fatal("interrupt not delivered")
	}
	deadline := time.Now().Add(5 * time.Second)
	want := progressClearLine + progressOSC94Clear
	for !strings.HasSuffix(out.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("Ctrl-C left the terminal drawn: %q", out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The reporter delivers the signal again once it has cleared.
	select {
	case <-caught:
	case <-time.After(5 * time.Second):
		t.Fatal("interrupt not delivered again after clearing")
	}
	before := out.String()
	p.tick()
	p.Step("after interrupt")
	if out.String() != before {
		t.Fatalf("drew after the interrupt: %q", strings.TrimPrefix(out.String(), before))
	}
}

func TestProgressBesideACommandsOwnHandlerOnlyClears(t *testing.T) {
	// status --profile handles the signal itself; delivering it a second
	// time would read as a second Ctrl-C and skip its graceful unwind.
	caught := make(chan os.Signal, 4)
	signal.Notify(caught, syscall.SIGTERM)
	defer signal.Stop(caught)

	out := &progressSyncWriter{}
	clock := newProgressClock()
	p := newProgress(out, progressMode{spinner: true, osc94: true}, "refreshing status", clock.now)
	clock.advance(progressShowAfter)
	p.tick()
	p.run()
	defer p.Stop()

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-caught:
	case <-time.After(5 * time.Second):
		t.Fatal("SIGTERM not delivered to the command's handler")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.HasSuffix(out.String(), progressClearLine+progressOSC94Clear) {
		if time.Now().After(deadline) {
			t.Fatalf("SIGTERM left the terminal drawn: %q", out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case again := <-caught:
		t.Fatalf("the reporter delivered %v a second time", again)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestProgressLeavesAnIgnoredSignalIgnored(t *testing.T) {
	// A command started under nohup or as a background job ignores the
	// signal; the reporter must not start catching it.
	signal.Ignore(syscall.SIGTERM)
	defer signal.Reset(syscall.SIGTERM)

	out := &progressSyncWriter{}
	clock := newProgressClock()
	p := newProgress(out, progressMode{spinner: true}, "fetching repositories", clock.now)
	p.redeliver = true
	clock.advance(progressShowAfter)
	p.tick()
	p.run()
	defer p.Stop()
	if !signal.Ignored(syscall.SIGTERM) {
		t.Fatal("starting the reporter un-ignored SIGTERM")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	p.mu.Lock()
	stopped := p.stopped
	p.mu.Unlock()
	if stopped || strings.HasSuffix(out.String(), progressClearLine) {
		t.Fatalf("an ignored SIGTERM stopped the spinner: %q", out.String())
	}
}
