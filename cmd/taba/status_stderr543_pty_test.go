//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/sys/unix"
	"taba.sh/taba/internal/taba"
)

// Issue 543: raw writes to descriptor 2 landed between live view frames.
// These tests run the real status program on a pseudo-terminal that is both
// its output and descriptor 2, as in an interactive terminal, and inject
// synthetic native- and child-style stderr while it refreshes and resizes.
// They do not reproduce the operating system's allocator diagnostic itself;
// they cover every route by which such a line reaches descriptor 2: the
// status process's own descriptor (which a forked child shares until its
// pre-exec setup moves its own stderr onto descriptor 2), a child that
// inherits it, and that child's descendant.

type status543Terminal struct {
	master, slave *os.File
	mu            sync.Mutex
	output        bytes.Buffer
	closed        chan struct{}
}

func status543OpenTerminal(t *testing.T) *status543Terminal {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	name, err := status543PTYName(fd)
	if err != nil {
		unix.Close(fd)
		t.Skipf("no pseudo-terminal: %v", err)
	}
	slave, err := os.OpenFile(name, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		unix.Close(fd)
		t.Skipf("no pseudo-terminal slave: %v", err)
	}
	// Raw output: the terminal receives bytes exactly as written.
	if termios, err := unix.IoctlGetTermios(int(slave.Fd()), status543GetTermios); err == nil {
		termios.Oflag &^= unix.OPOST
		termios.Lflag &^= unix.ECHO | unix.ICANON
		_ = unix.IoctlSetTermios(int(slave.Fd()), status543SetTermios, termios)
	}
	terminal := &status543Terminal{master: os.NewFile(uintptr(fd), "pty-master"), slave: slave, closed: make(chan struct{})}
	go func() {
		defer close(terminal.closed)
		buffer := make([]byte, 4096)
		for {
			n, err := terminal.master.Read(buffer)
			terminal.mu.Lock()
			terminal.output.Write(buffer[:n])
			terminal.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		slave.Close()
		terminal.master.Close()
		<-terminal.closed
	})
	return terminal
}

func (terminal *status543Terminal) String() string {
	terminal.mu.Lock()
	defer terminal.mu.Unlock()
	return terminal.output.String()
}

// waitFor polls the terminal's output until it contains text.
func (terminal *status543Terminal) waitFor(t *testing.T, text string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		out := terminal.String()
		if strings.Contains(out, text) {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal never showed %q; it received:\n%q", text, out)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// status543FD2 is descriptor 2. Under go test -json, the testing package
// sets os.Stderr to os.Stdout; status and its children use os.Stderr as
// descriptor 2, as they do outside tests. Package-level, so it is never
// finalized (which would close descriptor 2).
var status543FD2 = os.NewFile(2, "stderr")

// status543StderrOnto makes file this process's descriptor 2, and os.Stderr
// that descriptor, for the test.
func status543StderrOnto(t *testing.T, file *os.File) {
	t.Helper()
	stderr := os.Stderr
	os.Stderr = status543FD2
	t.Cleanup(func() { os.Stderr = stderr })
	saved, err := unix.Dup(2)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Dup2(int(file.Fd()), 2); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unix.Dup2(saved, 2)
		unix.Close(saved)
	})
}

func status543Environment(t *testing.T) {
	t.Helper()
	status473ResetAltScroll(t)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	timeout, drain := statusReplyDrainTimeout, statusStderrDrainTimeout
	statusReplyDrainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { statusReplyDrainTimeout, statusStderrDrainTimeout = timeout, drain })
}

// status543Inject writes one line to descriptor 2 by each route a native or
// child diagnostic can take.
func status543Inject(t *testing.T, tag string) {
	// The status process's own descriptor 2. A diagnostic that a forked
	// child writes before its pre-exec setup replaces its descriptors goes
	// here too.
	if _, err := unix.Write(2, []byte("status543-native "+tag+"\n")); err != nil {
		t.Error(err)
	}
	// A child that inherits descriptor 2.
	child := exec.Command("/bin/sh", "-c", `printf 'status543-child %s\n' "$1" >&2`, "sh", tag)
	child.Stderr = os.Stderr
	if err := child.Run(); err != nil {
		t.Error(err)
	}
	// That child's descendant, and a line that would clear the screen.
	descendant := exec.Command("/bin/sh", "-c", `(printf 'status543-descendant %s\n' "$1" >&2; printf '\033[2J\033[Hstatus543-escape %s\n' "$1" >&2) & wait`, "sh", tag)
	descendant.Stderr = os.Stderr
	if err := descendant.Run(); err != nil {
		t.Error(err)
	}
}

// status543Collect fails as a collector's command does: its stderr is the
// error, not stray output.
func status543Collect() error {
	var stderr bytes.Buffer
	command := exec.Command("/bin/sh", "-c", `echo 'fatal: synthetic remote unavailable' >&2; exit 2`)
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("synthetic fetch: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return errors.New("synthetic fetch unexpectedly succeeded")
}

type status543Step struct{}
type status543Panic struct{}

// status543Model is the real live view driven by a script instead of a
// collection: refreshes, a resize and stderr noise in between.
type status543Model struct {
	view       statusTUIModel
	script     tea.Cmd
	checkpoint chan statusTUIModel // receives the view once the script ran
}

func (m status543Model) Init() tea.Cmd { return m.script }

func (m status543Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case status543Step:
		if m.checkpoint != nil {
			m.checkpoint <- m.view
			m.checkpoint = nil
		}
		return m, nil
	case status543Panic:
		panic("synthetic status panic")
	case tea.KeyPressMsg:
		if msg.String() == "p" {
			return m, func() tea.Msg { return status543Panic{} }
		}
	}
	next, command := m.view.Update(msg)
	m.view = next.(statusTUIModel)
	return m, command
}

func (m status543Model) View() tea.View { return m.view.View() }

// keptStderrReceived makes the harness a statusStderrViewer, as the live view
// it wraps is: without it, report would replay every kept line on exit as for
// the loading frame.
func (m status543Model) keptStderrReceived() int { return m.view.keptStderrReceived() }

var _ statusStderrViewer = status543Model{}

func status543Snapshot(branch string) taba.StatusSnapshot {
	return taba.StatusSnapshot{Collection: "synthetic", GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Repos: []taba.StatusRepo{{Dir: "widget", BranchDisplay: branch, Tree: "clean"}},
		PRs:   []taba.StatusPRRow{{Repo: "widget", Number: "7", Title: "Synthetic change"}}}
}

type status543Run struct {
	final tea.Model
	err   error
}

func status543Start(t *testing.T, terminal *status543Terminal, model tea.Model) (*io.PipeWriter, <-chan status543Run) {
	t.Helper()
	input, keys := io.Pipe()
	t.Cleanup(func() { keys.Close() })
	statusProgramOptions = []tea.ProgramOption{tea.WithInput(input), tea.WithOutput(terminal.slave), tea.WithWindowSize(80, 24)}
	statusTerminalOutput = terminal.slave
	done := make(chan status543Run, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		final, err := runStatusProgram(model, ctx, cancel)
		done <- status543Run{final, err}
	}()
	return keys, done
}

func status543Wait(t *testing.T, done <-chan status543Run) status543Run {
	t.Helper()
	select {
	case run := <-done:
		return run
	case <-time.After(15 * time.Second):
		t.Fatal("status program did not return")
	}
	return status543Run{}
}

func TestStatus543LiveViewKeepsRawStderrOutOfTheTerminal(t *testing.T) {
	status543Environment(t)
	terminal := status543OpenTerminal(t)
	status543StderrOnto(t, terminal.slave)
	if !statusStderrIsolated() {
		t.Fatal("stderr on a terminal must be isolated during the live view")
	}
	script := tea.Sequence(
		func() tea.Msg { return statusLoadedMsg{snapshot: status543Snapshot("topic-one"), at: time.Now()} },
		func() tea.Msg {
			status543Inject(t, "first-refresh")
			return statusLoadedMsg{snapshot: status543Snapshot("topic-two"), at: time.Now()}
		},
		func() tea.Msg { return tea.WindowSizeMsg{Width: 100, Height: 30} },
		func() tea.Msg {
			status543Inject(t, "after-resize")
			return statusLoadedMsg{err: status543Collect(), at: time.Now()}
		},
		func() tea.Msg { return status543Step{} },
	)
	checkpoint := make(chan statusTUIModel, 1)
	model := status543Model{script: script, checkpoint: checkpoint,
		view: statusTUIModel{width: 80, height: 24, interval: time.Hour, background: time.Hour}}
	keys, done := status543Start(t, terminal, model)

	var view statusTUIModel
	select {
	case view = <-checkpoint:
	case <-time.After(15 * time.Second):
		t.Fatalf("the script never finished; terminal:\n%q", terminal.String())
	}
	if view.width != 100 || view.height != 30 {
		t.Fatalf("resize not applied: %dx%d", view.width, view.height)
	}
	if !strings.Contains(view.errorText, "fatal: synthetic remote unavailable") {
		t.Fatalf("the failing command's own error is not shown: %q", view.errorText)
	}
	// The terminal received the failed refresh's frame, painted after both
	// injections, and none of the raw lines.
	main := terminal.waitFor(t, "synthetic remote unavailable")
	if strings.Contains(main, "status543-") {
		t.Fatalf("raw stderr reached the live terminal:\n%q", main)
	}

	// The refresh log shows what was kept.
	_, _ = keys.Write([]byte("l"))
	logged := terminal.waitFor(t, "Captured stderr")
	_, _ = keys.Write([]byte("q"))
	run := status543Wait(t, done)
	if run.err != nil {
		t.Fatalf("live view returned %v", run.err)
	}
	final := run.final.(status543Model).view
	if final.stderr.total != 8 || len(final.stderr.lines) != 8 {
		t.Fatalf("kept stderr = %d of %d lines: %q", len(final.stderr.lines), final.stderr.total, final.stderr.lines)
	}
	content := strings.Join(final.contentLayout().lines, "\n")
	for _, tag := range []string{"first-refresh", "after-resize"} {
		for _, route := range []string{"native", "child", "descendant", "escape"} {
			if !strings.Contains(content, "status543-"+route+" "+tag) {
				t.Fatalf("refresh log lacks %s %s:\n%s", route, tag, content)
			}
		}
	}
	if strings.Contains(content, "\x1b[2J") || strings.Contains(logged, "\x1b[Hstatus543") {
		t.Fatal("a kept line's control sequence reached the terminal")
	}
	// Back on the main view: the table, the failure and a pointer to the
	// kept lines. (The renderer writes only changed cells, so frames are
	// checked on the model.)
	final.showLog = false
	painted := final.View().Content
	for _, want := range []string{"widget", "topic-two", "synthetic remote unavailable", "stderr: 8 line(s) kept out of this view · l log"} {
		if !strings.Contains(painted, want) {
			t.Fatalf("live view lost %q:\n%s", want, painted)
		}
	}

	// Descriptor 2 is the terminal again, and says what was kept.
	if _, err := unix.Write(2, []byte("status543-restored\n")); err != nil {
		t.Fatal(err)
	}
	after := terminal.waitFor(t, "status543-restored")
	if !strings.Contains(after, "8 stderr line(s) were kept out of the live view") {
		t.Fatalf("no note of the kept lines after the view closed:\n%q", after[len(logged):])
	}
}

func TestStatus543PanicReplaysKeptStderrOnTheRestoredTerminal(t *testing.T) {
	status543Environment(t)
	terminal := status543OpenTerminal(t)
	status543StderrOnto(t, terminal.slave)
	script := func() tea.Msg {
		status543Inject(t, "before-panic")
		return status543Step{}
	}
	checkpoint := make(chan statusTUIModel, 1)
	model := status543Model{script: script, checkpoint: checkpoint, view: statusTUIModel{width: 80, height: 24, interval: time.Hour, background: time.Hour}}
	keys, done := status543Start(t, terminal, model)
	select {
	case <-checkpoint:
	case <-time.After(15 * time.Second):
		t.Fatal("the script never finished")
	}
	_, _ = keys.Write([]byte("p"))
	run := status543Wait(t, done)
	if !errors.Is(run.err, tea.ErrProgramPanic) {
		t.Fatalf("panic returned %v", run.err)
	}
	out := terminal.waitFor(t, "synthetic status panic")
	replay := out
	if exit := strings.LastIndex(out, "\x1b[?1049l"); exit >= 0 {
		replay = out[exit:]
	}
	if strings.Contains(replay, "\x1b[2J") || strings.Contains(replay, "\x1b[Hstatus543") {
		t.Fatalf("replay on the normal screen carried a kept screen clear:\n%q", replay)
	}
	for _, want := range []string{"stderr written while the status view was open", "status543-native before-panic", "status543-descendant before-panic", "status543-escape before-panic", "Caught panic"} {
		if !strings.Contains(replay, want) {
			t.Fatalf("replay after the view lacks %q:\n%q", want, replay)
		}
	}
	if _, err := unix.Write(2, []byte("status543-restored\n")); err != nil {
		t.Fatal(err)
	}
	terminal.waitFor(t, "status543-restored")
}

// Stderr that is not a terminal cannot write into the view: a redirected
// stderr keeps every line, written where it always went.
func TestStatus543RedirectedStderrIsLeftAlone(t *testing.T) {
	status543Environment(t)
	terminal := status543OpenTerminal(t)
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	status543StderrOnto(t, file)
	if statusStderrIsolated() {
		t.Fatal("a redirected stderr must not be captured")
	}
	script := func() tea.Msg {
		status543Inject(t, "redirected")
		return tea.QuitMsg{}
	}
	_, done := status543Start(t, terminal, status543Model{script: script, view: statusTUIModel{width: 80, height: 24, interval: time.Hour, background: time.Hour}})
	if run := status543Wait(t, done); run.err != nil {
		t.Fatal(run.err)
	}
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"native", "child", "descendant", "escape"} {
		if !strings.Contains(string(data), "status543-"+route+" redirected") {
			t.Fatalf("redirected stderr lost the %s line: %q", route, data)
		}
	}
	if strings.Contains(string(data), "kept out of the live view") {
		t.Fatalf("nothing was kept, so nothing should be reported: %q", data)
	}
}

// status543Loading stands for the loading frame of a configured one-shot
// status: it quits without a live view, so nothing showed the kept lines.
type status543Loading struct{ init tea.Cmd }

func (m status543Loading) Init() tea.Cmd                       { return m.init }
func (m status543Loading) Update(tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (status543Loading) View() tea.View {
	view := tea.NewView("synthetic loading")
	view.AltScreen = true
	return view
}

func TestStatus543OneShotLoadingReplaysKeptStderr(t *testing.T) {
	if _, viewer := statusStderrShown(statusStartupModel{}); viewer {
		t.Fatal("the loading frame does not show kept lines")
	}
	if received, viewer := statusStderrShown(statusTUIModel{stderr: statusStderrMsg{total: 3}}); !viewer || received != 3 {
		t.Fatal("only the live view shows kept lines")
	}
	status543Environment(t)
	terminal := status543OpenTerminal(t)
	status543StderrOnto(t, terminal.slave)
	script := func() tea.Msg {
		status543Inject(t, "loading")
		return tea.QuitMsg{}
	}
	_, done := status543Start(t, terminal, status543Loading{init: script})
	if run := status543Wait(t, done); run.err != nil {
		t.Fatal(run.err)
	}
	out := terminal.waitFor(t, "status543-escape loading")
	exit := strings.LastIndex(out, "\x1b[?1049l")
	if exit < 0 || strings.Contains(out[:exit], "status543-") {
		t.Fatalf("raw stderr reached the loading frame:\n%q", out)
	}
	replay := out[exit:]
	for _, want := range []string{"stderr written while the status view was open:", "status543-native loading", "status543-child loading", "status543-descendant loading"} {
		if !strings.Contains(replay, want) {
			t.Fatalf("one-shot exit lacks %q:\n%q", want, replay)
		}
	}
	if strings.Contains(replay, "refresh log (l)") {
		t.Fatalf("one-shot exit points to a refresh log it never showed:\n%q", replay)
	}
}

// A child still holding the pipe when the view closes is not cut off: its
// later output reaches the restored stderr and it exits normally.
func TestStatus543LateWriterReachesRestoredStderr(t *testing.T) {
	status543Environment(t)
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	status543StderrOnto(t, file)
	isolated := statusStderrIsolated
	statusStderrIsolated = func() bool { return true }
	t.Cleanup(func() { statusStderrIsolated = isolated })
	statusStderrDrainTimeout = 50 * time.Millisecond

	capture := startStatusStderr()
	if capture == nil {
		t.Fatal("no capture")
	}
	late := exec.Command("/bin/sh", "-c", `printf 'status543-early\n' >&2; sleep 0.5; printf 'status543-late\n' >&2`)
	late.Stderr = os.Stderr
	if err := late.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for capture.snapshot().total == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	started := time.Now()
	capture.stop()
	if waited := time.Since(started); waited > time.Second {
		t.Fatalf("stop waited %v for a child holding the pipe", waited)
	}
	if err := late.Wait(); err != nil {
		t.Fatalf("late writer did not exit normally: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		data, _ := os.ReadFile(file.Name())
		if strings.Contains(string(data), "status543-late") {
			if strings.Contains(string(data), "status543-early") {
				t.Fatalf("a kept line also reached stderr: %q", data)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("late line never reached the restored stderr: %q", data)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if kept := capture.snapshot(); kept.total != 1 || kept.lines[0] != "status543-early" {
		t.Fatalf("kept %+v", kept)
	}
}

// Go's fatal crash output reaches the original stderr while descriptor 2 is
// the pipe: a crashing process cannot drain it.
func TestStatus543CrashOutputReachesTheTerminal(t *testing.T) {
	if os.Getenv("STATUS543_CRASH") == "1" {
		statusStderrIsolated = func() bool { return true }
		if startStatusStderr() == nil {
			os.Exit(3)
		}
		go func() { panic("status543 synthetic crash") }()
		select {}
	}
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	crash := exec.Command(os.Args[0], "-test.run=^TestStatus543CrashOutputReachesTheTerminal$")
	crash.Env = append(os.Environ(), "STATUS543_CRASH=1")
	crash.Stdout, crash.Stderr = io.Discard, file
	if err := crash.Run(); err == nil {
		t.Fatal("the crashing helper exited cleanly")
	}
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "panic: status543 synthetic crash") {
		t.Fatalf("crash output lost: %q", data)
	}
}

// A dev handover execs, skipping deferred calls: descriptor 2 is restored and
// the kept lines are reported before the replacement runs.
func TestStatus543DevHandoverReportsBeforeExec(t *testing.T) {
	status543Environment(t)
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	status543StderrOnto(t, file)
	isolated := statusStderrIsolated
	statusStderrIsolated = func() bool { return true }
	t.Cleanup(func() { statusStderrIsolated = isolated })
	statusTerminalOutput = io.Discard

	capture := startStatusStderr()
	if capture == nil {
		t.Fatal("no capture")
	}
	if _, err := unix.Write(2, []byte("status543-before-handover\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for capture.snapshot().total == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	restart := statusRestartDev
	t.Cleanup(func() { statusRestartDev = restart })
	called := false
	statusRestartDev = func(collection, binary, generation string, _ statusTUIPresentation) error {
		called = true
		if _, err := unix.Write(2, []byte("status543-replacement\n")); err != nil {
			t.Error(err)
		}
		data, _ := os.ReadFile(file.Name())
		if !strings.Contains(string(data), "stderr written as the live view closed:\nstatus543-before-handover\n") ||
			!strings.HasSuffix(string(data), "status543-replacement\n") {
			t.Errorf("before exec, stderr held %q", data)
		}
		return nil
	}
	m := statusTUIModel{devRestart: &statusDevRestart{collection: "synthetic", binary: "/synthetic/taba", generation: "g1"}}
	if err := statusStderrHandover(capture, m); err != nil || !called {
		t.Fatalf("handover did not reach the restart (called=%v err=%v)", called, err)
	}
}
