//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/sys/unix"
	"taba.sh/taba/internal/taba"
)

// Issue 455: the live status view paints before slow startup work and keeps
// answering while that work is pending. Each test holds one step open on a
// gate the test controls, rather than racing a wall-clock threshold: the
// frame must arrive, and help and quit must work, while the step is still
// blocked. The generous waits in status543Terminal.waitFor and
// status543Wait only bound a failure.

// status455Gate is a step the test holds open: entered closes when the step
// starts; the step then waits for its context or for release.
type status455Gate struct {
	entered, release chan struct{}
	canceled         chan error
}

func newStatus455Gate(t *testing.T) *status455Gate {
	gate := &status455Gate{entered: make(chan struct{}), release: make(chan struct{}), canceled: make(chan error, 1)}
	t.Cleanup(func() {
		select {
		case <-gate.release:
		default:
			close(gate.release)
		}
	})
	return gate
}

func (gate *status455Gate) hold(ctx context.Context) error {
	close(gate.entered)
	select {
	case <-ctx.Done():
		gate.canceled <- ctx.Err()
		return ctx.Err()
	case <-gate.release:
		return errors.New("held step released")
	}
}

func (gate *status455Gate) waitEntered(t *testing.T, terminal *status543Terminal) {
	t.Helper()
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatalf("the held step never started; terminal:\n%q", terminal.String())
	}
}

// status455OpenTerminal is a pseudo-terminal with a window size, as a
// terminal emulator gives it: Bubble Tea reads the size from the terminal,
// and a 0x0 terminal would show no frame at all until a resize.
func status455OpenTerminal(t *testing.T) *status543Terminal {
	t.Helper()
	terminal := status543OpenTerminal(t)
	if err := unix.IoctlSetWinsize(int(terminal.slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Skipf("pseudo-terminal size: %v", err)
	}
	return terminal
}

// status455Restore puts back the discovery steps a test replaced.
func status455Restore(t *testing.T) {
	discover, standalone := statusDiscover, statusOpenStandalone
	t.Cleanup(func() { statusDiscover, statusOpenStandalone = discover, standalone })
}

// status455Program is a running status program and its keyboard.
type status455Program struct {
	keys   io.Writer
	done   <-chan status543Run
	result *status543Run
}

// status455Track makes the test's teardown end program before its terminal
// closes: stop releases whatever the test still holds, then the program has
// time to return. Without it a failed assertion would leave the program, or
// a held child on the terminal, running until the package timeout.
func status455Track(t *testing.T, keys io.Writer, done <-chan status543Run, stop func()) *status455Program {
	program := &status455Program{keys: keys, done: done}
	t.Cleanup(func() {
		stop()
		if program.result != nil {
			return
		}
		select {
		case <-done:
			return
		default:
		}
		// The program's own context is not the model's: q ends it.
		go func() { _, _ = keys.Write([]byte("q")) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("status program outlived its test")
		}
	})
	return program
}

func (program *status455Program) wait(t *testing.T) status543Run {
	t.Helper()
	if program.result == nil {
		run := status543Wait(t, program.done)
		program.result = &run
	}
	return *program.result
}

// respond presses ? and q while startup work is held: help must paint and
// quit must return the program.
func (program *status455Program) respond(t *testing.T, terminal *status543Terminal, help string) status543Run {
	t.Helper()
	_, _ = program.keys.Write([]byte("?"))
	terminal.waitFor(t, help)
	_, _ = program.keys.Write([]byte("q"))
	return program.wait(t)
}

// Collection discovery held open: the loading frame paints, discloses no
// collection facts, answers help, and quit cancels discovery.
func TestStatus455BlockedDiscoveryPaintsLoadingAndQuits(t *testing.T) {
	status543Environment(t)
	status455Restore(t)
	terminal := status455OpenTerminal(t)
	status543StderrOnto(t, terminal.slave)
	gate := newStatus455Gate(t)
	statusDiscover = func(ctx context.Context, _ string, _ taba.SelectionRequest) (*taba.Context, error) {
		return nil, gate.hold(ctx)
	}
	statusOpenStandalone = func(context.Context, string) (*taba.Context, bool, error) {
		t.Error("a collection's discovery opened a standalone checkout")
		return nil, false, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	model := statusStartupModel{ctx: ctx, cancel: cancel, cwd: t.TempDir(), options: statusStartupOptions{watchSeconds: 3600}}
	keys, done := status543Start(t, terminal, model)
	program := status455Track(t, keys, done, cancel)

	gate.waitEntered(t, terminal)
	loading := terminal.waitFor(t, "Validating collection scope")
	if strings.Contains(loading, "widget") {
		t.Fatalf("loading disclosed facts before validation:\n%q", loading)
	}
	run := program.respond(t, terminal, "Waiting for scope validation")
	if run.err != nil {
		t.Fatalf("quit during discovery returned %v", run.err)
	}
	if _, ok := run.final.(statusStartupModel); !ok {
		t.Fatalf("quit during discovery left %T", run.final)
	}
	select {
	case err := <-gate.canceled:
		if err == nil {
			t.Fatal("discovery was not canceled")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("quit did not cancel the held discovery")
	}
}

// Outside every collection, a Git checkout is opened behind the loading
// frame: Git held open must not delay the first paint, as it did when the
// command opened the checkout before starting the view. This drives the real
// command with a Git that blocks until released.
func TestStatus455StandaloneGitDoesNotHoldFirstPaint(t *testing.T) {
	status543Environment(t)
	terminal := status455OpenTerminal(t)
	status543StderrOnto(t, terminal.slave)
	interactive, args := statusInteractiveTerminal, os.Args
	statusInteractiveTerminal = func() bool { return true }
	t.Cleanup(func() { statusInteractiveTerminal, os.Args = interactive, args })
	root := t.TempDir()
	t.Setenv("WTC_CONFIG_ROOT", "") // taba:allow-wtc: the legacy root alias is read too, so it is cleared
	t.Setenv("TABA_CONFIG_ROOT", "")
	t.Setenv("WTC_DATA_HOME", filepath.Join(root, "data")) // taba:allow-wtc: the data-home name this test process reads
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("TABA_DEV_BUILD", "off")
	checkout := filepath.Join(root, "app")
	for _, args := range [][]string{{"init", "-q", "-b", "main", checkout}, {"-C", checkout, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	entered, release := filepath.Join(root, "git-entered"), filepath.Join(root, "git-release")
	pane562Write(t, filepath.Join(bin, "git"), "#!/bin/sh\n: > '"+entered+"'\nwhile [ ! -e '"+release+"' ]; do sleep 0.02; done\nexec '"+real+"' \"$@\"\n", 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(checkout)

	keys, done := status455StartCommand(t, terminal, "status", "--tui", "--watch=3600")
	program := status455Track(t, keys, done, func() { _ = os.WriteFile(release, nil, 0600) })
	// Git is asked and held; the frame must arrive while it is.
	status455WaitFile(t, terminal, entered)
	loading := terminal.waitFor(t, "Validating collection scope")
	if strings.Contains(loading, "standalone repository") {
		t.Fatalf("the checkout was shown before it was opened:\n%q", loading)
	}
	run := program.respond(t, terminal, "Waiting for scope validation")
	if run.err != nil {
		t.Fatalf("quit while Git was held returned %v", run.err)
	}
}

// The standalone open behind the loading frame is the command's: quit
// cancels it like collection discovery, and a marker that is not a work tree
// ends in discovery's own error.
func TestStatus455StandaloneOpenCancelsAndFallsBack(t *testing.T) {
	status543Environment(t)
	status455Restore(t)
	interactive, args := statusInteractiveTerminal, os.Args
	statusInteractiveTerminal = func() bool { return true }
	t.Cleanup(func() { statusInteractiveTerminal, os.Args = interactive, args })
	root := t.TempDir()
	t.Setenv("WTC_CONFIG_ROOT", "") // taba:allow-wtc: the legacy root alias is read too, so it is cleared
	t.Setenv("TABA_CONFIG_ROOT", "")
	t.Setenv("WTC_DATA_HOME", filepath.Join(root, "data")) // taba:allow-wtc: the data-home name this test process reads
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("TABA_DEV_BUILD", "off")
	if taba.StatusGitCheckoutLikely(root) {
		t.Skip("the test's temporary folder lies inside a Git checkout")
	}
	// A stray .git file: a Git marker, not a work tree.
	stray := filepath.Join(root, "stray")
	pane562Write(t, filepath.Join(stray, ".git"), "gitdir: "+filepath.Join(root, "missing")+"\n", 0644)
	t.Chdir(stray)

	t.Run("quit cancels the open", func(t *testing.T) {
		terminal := status455OpenTerminal(t)
		status543StderrOnto(t, terminal.slave)
		gate := newStatus455Gate(t)
		statusOpenStandalone = func(ctx context.Context, _ string) (*taba.Context, bool, error) {
			return nil, false, gate.hold(ctx)
		}
		statusDiscover = func(context.Context, string, taba.SelectionRequest) (*taba.Context, error) {
			t.Error("a canceled open fell through to discovery")
			return nil, context.Canceled
		}
		keys, done := status455StartCommand(t, terminal, "status", "--tui", "--watch=3600")
		program := status455Track(t, keys, done, func() {})
		gate.waitEntered(t, terminal)
		terminal.waitFor(t, "Validating collection scope")
		if run := program.respond(t, terminal, "Waiting for scope validation"); run.err != nil {
			t.Fatalf("quit while the open was held returned %v", run.err)
		}
		select {
		case err := <-gate.canceled:
			if err == nil {
				t.Fatal("the open was not canceled")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("quit did not cancel the held open")
		}
	})

	t.Run("not a work tree", func(t *testing.T) {
		statusOpenStandalone, statusDiscover = taba.OpenStandaloneContext, taba.DiscoverSelection
		terminal := status455OpenTerminal(t)
		status543StderrOnto(t, terminal.slave)
		keys, done := status455StartCommand(t, terminal, "status", "--tui", "--watch=3600")
		program := status455Track(t, keys, done, func() {})
		run := program.wait(t)
		if run.err == nil || !strings.Contains(run.err.Error(), "not inside a worktree collection") {
			t.Fatalf("a stray .git ended with %v, not discovery's error", run.err)
		}
	})
}

// status455StartCommand runs the root command on terminal, as an
// interactive invocation would.
func status455StartCommand(t *testing.T, terminal *status543Terminal, args ...string) (io.Writer, <-chan status543Run) {
	t.Helper()
	input, keys := io.Pipe()
	t.Cleanup(func() { keys.Close() })
	options, output := statusProgramOptions, statusTerminalOutput
	t.Cleanup(func() { statusProgramOptions, statusTerminalOutput = options, output })
	statusProgramOptions = []tea.ProgramOption{tea.WithInput(input), tea.WithOutput(terminal.slave), tea.WithWindowSize(80, 24)}
	statusTerminalOutput = terminal.slave
	done := make(chan status543Run, 1)
	os.Args = append([]string{"taba"}, args...)
	go func() { done <- status543Run{err: run()} }()
	return keys, done
}

// A saved view of the same credential context paints while the forge
// provider of the first refresh is held open, and help and quit still answer.
// Under another credential context, the same saved file is not painted.
func TestStatus455SavedViewPaintsWhileProviderBlocked(t *testing.T) {
	status543Environment(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	for _, name := range []string{"WTC_CONFIG_ROOT", "TABA_CONFIG_ROOT", "WTC_FORGE_MIN_INTERVAL", "TABA_FORGE_MIN_INTERVAL", // taba:allow-wtc: both spellings are read, so both are cleared
		"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST", "GH_REPO", "XDG_CONFIG_HOME", "GH_CONFIG_DIR"} {
		t.Setenv(name, "")
	}
	t.Setenv("GH_CONFIG_DIR", filepath.Join(home, "gh"))
	t.Setenv("TABA_DEV_BUILD", "off")
	t.Setenv("GH_TOKEN", "synthetic-A")

	root := filepath.Join(t.TempDir(), "task455")
	pane562Write(t, filepath.Join(root, taba.AdHocConfigDir, "repos.yml"), "repos:\n  - name: widget\n    remote: https://github.com/example/widget.git\n    default_ref: origin/main\n", 0600)
	c, err := taba.OpenCollection(root)
	if err != nil {
		t.Fatal(err)
	}
	pane562Write(t, c.PRFile(), "widget 7 - https://github.com/example/widget/pull/7 Saved change seven\n", 0600)

	bin := t.TempDir()
	mode, entered, release := filepath.Join(bin, "mode"), filepath.Join(bin, "entered"), filepath.Join(bin, "release")
	pane562Write(t, mode, "live", 0600)
	pane562Write(t, filepath.Join(bin, "gh"), `#!/bin/sh
if [ "$(cat '`+mode+`')" = block ]; then
  : > '`+entered+`'
  while [ ! -e '`+release+`' ]; do sleep 0.02; done
fi
case "$1 $2" in
"pr list") printf '%s' '[{"number":7,"title":"Saved change seven","state":"OPEN","isDraft":false,"headRefName":"change-7","baseRefName":"main"}]' ;;
"pr view") printf '{"number":7,"state":"OPEN","title":"Saved change seven","isDraft":false,"baseRefName":"main"}' ;;
*) printf '{}' ;;
esac
`, 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// One completed pass publishes the saved view for context A.
	if _, _, err := c.StatusLiveSnapshotWithFetchAge(false, true, 0); err != nil {
		t.Fatal(err)
	}
	saved, err := c.ReadScopedStatusSnapshot()
	if err != nil || len(saved.PRs) != 1 || saved.PRs[0].Title != "Saved change seven" {
		t.Fatalf("fixture did not save a scoped view: %v %+v", err, saved.PRs)
	}
	// Forget the forge observations, keeping only the saved view and the
	// key that scopes it, so the next refresh has to ask the provider.
	cache := filepath.Join(os.TempDir(), "wtc-status-"+strconv.Itoa(os.Getuid())) // taba:allow-wtc: the forge cache folder's on-disk name
	entries, err := os.ReadDir(cache)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if name := entry.Name(); !strings.HasPrefix(name, "snapshot-") && name != ".auth-context-key-v1" {
			if err := os.RemoveAll(filepath.Join(cache, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := c.ReadScopedStatusSnapshot(); err != nil {
		t.Fatalf("saved view lost with the observations: %v", err)
	}
	pane562Write(t, mode, "block", 0600)
	status455Restore(t)
	discover := statusDiscover
	statusDiscover = func(ctx context.Context, _ string, req taba.SelectionRequest) (*taba.Context, error) {
		return discover(ctx, root, req)
	}
	// start runs the live view with the provider held until the subtest ends.
	start := func(t *testing.T, terminal *status543Terminal) *status455Program {
		_ = os.Remove(entered)
		_ = os.Remove(release)
		ctx, cancel := context.WithCancel(context.Background())
		model := statusStartupModel{ctx: ctx, cancel: cancel, cwd: root, options: statusStartupOptions{watchSeconds: 3600, noFetch: true}}
		keys, done := status543Start(t, terminal, model)
		return status455Track(t, keys, done, func() {
			cancel()
			_ = os.WriteFile(release, nil, 0600)
		})
	}

	t.Run("same context", func(t *testing.T) {
		terminal := status455OpenTerminal(t)
		status543StderrOnto(t, terminal.slave)
		program := start(t, terminal)
		painted := terminal.waitFor(t, "Saved change seven")
		status455WaitFile(t, terminal, entered)
		if !strings.Contains(painted, "task455") {
			t.Fatalf("saved view lacks its collection:\n%q", painted)
		}
		run := program.respond(t, terminal, "n next actions")
		if run.err != nil {
			t.Fatalf("quit while the provider was held returned %v", run.err)
		}
		final, ok := run.final.(statusTUIModel)
		if !ok || !final.snapshotLoaded || !final.refreshing {
			t.Fatalf("quit did not come from the saved view during its refresh: %T", run.final)
		}
		// The saved view keeps its own age; startup does not make it current.
		if want := statusSnapshotTime(saved); want.IsZero() || !final.lastRefresh.Equal(want) {
			t.Fatalf("saved view observed at %v, shown as %v", want, final.lastRefresh)
		}
	})

	t.Run("other context", func(t *testing.T) {
		t.Setenv("GH_TOKEN", "synthetic-B")
		if _, err := c.ReadScopedStatusSnapshot(); err == nil {
			t.Fatal("context B read context A's saved view")
		}
		terminal := status455OpenTerminal(t)
		status543StderrOnto(t, terminal.slave)
		program := start(t, terminal)
		status455WaitFile(t, terminal, entered)
		// The provider is held, so nothing fresh can have arrived: whatever
		// is on the terminal now is all startup painted.
		painted := terminal.waitFor(t, "task455")
		run := program.respond(t, terminal, "n next actions")
		if run.err != nil {
			t.Fatalf("quit while the provider was held returned %v", run.err)
		}
		if strings.Contains(painted+terminal.String(), "Saved change seven") {
			t.Fatalf("context B painted context A's saved view:\n%q", painted)
		}
		if final, ok := run.final.(statusTUIModel); !ok || final.snapshotLoaded {
			t.Fatalf("context B loaded a saved view: %T", run.final)
		}
	})
}

func status455WaitFile(t *testing.T, terminal *status543Terminal, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared; terminal:\n%q", filepath.Base(path), terminal.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStatus455CleanupAfterResult(t *testing.T) {
	for _, mode := range []string{"collected", "queued"} {
		var keys strings.Builder
		stops := 0
		t.Run(mode, func(t *testing.T) {
			done := make(chan status543Run, 1)
			done <- status543Run{}
			program := status455Track(t, &keys, done, func() { stops++ })
			if mode == "collected" {
				program.wait(t)
			}
		})
		if stops != 1 || keys.Len() != 0 {
			t.Errorf("%s cleanup called stop %d times and wrote %q", mode, stops, keys.String())
		}
	}
}

type status455ExitWriter struct {
	done     chan<- status543Run
	release  <-chan struct{}
	finished chan<- bool
}

func (w status455ExitWriter) Write(b []byte) (int, error) {
	w.done <- status543Run{}
	select {
	case <-w.release:
		w.finished <- string(b) == "q"
	case <-time.After(5 * time.Second):
		w.finished <- false
	}
	return len(b), nil
}

func TestStatus455ExitDuringCleanup(t *testing.T) {
	done := make(chan status543Run, 1)
	release := make(chan struct{})
	finished := make(chan bool, 1)
	stops := 0
	t.Run("exits before reading quit", func(t *testing.T) {
		t.Cleanup(func() { close(release) })
		keys := status455ExitWriter{done: done, release: release, finished: finished}
		status455Track(t, keys, done, func() { stops++ })
	})
	if stops != 1 {
		t.Errorf("cleanup called stop %d times", stops)
	}
	select {
	case ok := <-finished:
		if !ok {
			t.Error("quit did not reach the writer or the write blocked cleanup")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("quit writer did not finish")
	}
}
