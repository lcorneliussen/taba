package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"taba.sh/taba/internal/taba"
)

// status570Terminal answers the queries written to it, each after delay and
// in order, as a terminal does. It counts the answer bytes the program read
// before it returned; the rest would be left for the shell.
type status570Terminal struct {
	delay    time.Duration
	mu       sync.Mutex
	ready    *sync.Cond
	input    []byte
	output   strings.Builder
	scanned  int
	answers  chan string
	answered int // answer bytes queued for the program
	read     int // answer bytes read before the program returned
	returned bool
	closed   bool
	queries  []string
}

var status570Answers = map[string]string{
	ansi.RequestModeSynchronizedOutput:    "\x1b[?2026;2$y",
	ansi.RequestModeUnicodeCore:           "\x1b[?2027;1$y",
	ansi.RequestMode(statusAltScrollMode): "\x1b[?1007;2$y",
	ansi.RequestPrimaryDeviceAttributes:   "\x1b[?62;22c",
}

func newStatus570Terminal(t *testing.T, delay time.Duration, answer bool) *status570Terminal {
	term := &status570Terminal{delay: delay, answers: make(chan string, 16)}
	term.ready = sync.NewCond(&term.mu)
	if answer {
		go func() {
			for reply := range term.answers {
				time.Sleep(term.delay)
				term.mu.Lock()
				term.input = append(term.input, reply...)
				term.answered += len(reply)
				term.ready.Broadcast()
				term.mu.Unlock()
			}
		}()
	}
	t.Cleanup(func() {
		term.mu.Lock()
		term.closed = true
		term.ready.Broadcast()
		term.mu.Unlock()
	})
	return term
}

func (term *status570Terminal) Read(p []byte) (int, error) {
	term.mu.Lock()
	defer term.mu.Unlock()
	for len(term.input) == 0 && !term.closed {
		term.ready.Wait()
	}
	if term.closed {
		return 0, io.EOF
	}
	n := copy(p, term.input)
	term.input = term.input[n:]
	if !term.returned {
		term.read += n
	}
	return n, nil
}

func (term *status570Terminal) Write(p []byte) (int, error) {
	term.mu.Lock()
	defer term.mu.Unlock()
	term.output.Write(p)
	text := term.output.String()
	for {
		at, query := -1, ""
		for candidate := range status570Answers {
			if i := strings.Index(text[term.scanned:], candidate); i >= 0 && (at < 0 || i < at) {
				at, query = i, candidate
			}
		}
		if at < 0 {
			break
		}
		term.scanned += at + len(query)
		term.queries = append(term.queries, query)
		select {
		case term.answers <- status570Answers[query]:
		default:
		}
	}
	return len(p), nil
}

// run returns how long the program ran and how many answer bytes it left
// unread, once every answer that was coming has arrived.
func (term *status570Terminal) run(t *testing.T, model tea.Model) (time.Duration, int) {
	t.Helper()
	statusProgramOptions = []tea.ProgramOption{tea.WithInput(term), tea.WithOutput(term), tea.WithWindowSize(80, 24)}
	statusTerminalOutput = term
	ctx, cancel := context.WithCancel(context.Background())
	started := time.Now()
	_, _ = runStatusProgram(model, ctx, cancel)
	elapsed := time.Since(started)
	term.mu.Lock()
	term.returned = true
	term.mu.Unlock()
	time.Sleep(4*term.delay + 50*time.Millisecond)
	term.mu.Lock()
	defer term.mu.Unlock()
	return elapsed, term.answered - term.read
}

func status570Environment(t *testing.T) {
	t.Helper()
	status473ResetAltScroll(t)
	// Bubble Tea queries modes 2026 and 2027 in this environment.
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TERM_PROGRAM", "synthetic")
	if value, ok := os.LookupEnv("SSH_TTY"); ok {
		os.Unsetenv("SSH_TTY")
		t.Cleanup(func() { os.Setenv("SSH_TTY", value) })
	}
	timeout := statusReplyDrainTimeout
	t.Cleanup(func() { statusReplyDrainTimeout = timeout })
}

type status570QuitModel struct{ init tea.Cmd }

func (m status570QuitModel) Init() tea.Cmd                       { return m.init }
func (m status570QuitModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (status570QuitModel) View() tea.View {
	view := tea.NewView("synthetic")
	view.AltScreen = true
	return view
}

// Startup that fails within milliseconds used to quit before the terminal
// answered Bubble Tea's mode queries, leaving `^[[?2026;2$y^[[?2027;1$y` in the
// shell's input line.
func TestStatusStartupFailureLeavesNoTerminalAnswers(t *testing.T) {
	status570Environment(t)
	// The DA1 answer, not the timeout, must end the wait.
	statusReplyDrainTimeout = 5 * time.Second
	term := newStatus570Terminal(t, 40*time.Millisecond, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	elapsed, unread := term.run(t, statusStartupModel{ctx: ctx, cancel: cancel, cwd: t.TempDir()})
	queries := strings.Join(term.queries, "")
	if !strings.Contains(queries, ansi.RequestModeSynchronizedOutput) || !strings.Contains(queries, ansi.RequestPrimaryDeviceAttributes) {
		t.Fatalf("expected Bubble Tea's mode queries and a DA1 query on quit: %q", term.queries)
	}
	if unread != 0 {
		t.Fatalf("%d answer byte(s) left for the shell after a failed startup", unread)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("waited %s: the DA1 answer did not end the wait", elapsed)
	}
}

func TestStatusProgramReadsAltScrollAnswerBeforeQuitting(t *testing.T) {
	status570Environment(t)
	statusReplyDrainTimeout = 5 * time.Second
	term := newStatus570Terminal(t, 40*time.Millisecond, true)
	elapsed, unread := term.run(t, status570QuitModel{init: tea.Sequence(tea.Raw(ansi.RequestMode(statusAltScrollMode)), tea.Quit)})
	if unread != 0 || !strings.Contains(strings.Join(term.queries, ""), ansi.RequestPrimaryDeviceAttributes) {
		t.Fatalf("%d answer byte(s) left for the shell after an early quit; queries %q", unread, term.queries)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("waited %s: the DA1 answer did not end the wait", elapsed)
	}
}

func TestStatusProgramQuitWaitIsBounded(t *testing.T) {
	status570Environment(t)
	statusReplyDrainTimeout = 100 * time.Millisecond
	term := newStatus570Terminal(t, 0, false)
	elapsed, _ := term.run(t, status570QuitModel{init: tea.Quit})
	if elapsed > 2*time.Second {
		t.Fatalf("a silent terminal held the program for %s", elapsed)
	}
}

func TestStatusProgramQuitsWithoutQueryOnceAnswered(t *testing.T) {
	status570Environment(t)
	term := newStatus570Terminal(t, 0, true)
	_, unread := term.run(t, status570QuitModel{init: tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return tea.QuitMsg{} })})
	if unread != 0 || strings.Contains(strings.Join(term.queries, ""), ansi.RequestPrimaryDeviceAttributes) {
		t.Fatalf("answered terminal queried again on quit (%d unread): %q", unread, term.queries)
	}
}

// Outside every collection, forms that need a collection fail without
// starting the live view, so no terminal query is sent. A Git checkout gets the
// ordinary status of a standalone repository and exits 0.
func TestStatusOutsideCollection(t *testing.T) {
	status570Environment(t)
	term := newStatus570Terminal(t, 0, true)
	statusProgramOptions = []tea.ProgramOption{tea.WithInput(term), tea.WithOutput(term), tea.WithWindowSize(80, 24)}
	statusTerminalOutput = term
	interactive, args := statusInteractiveTerminal, os.Args
	statusInteractiveTerminal = func() bool { return true }
	t.Cleanup(func() { statusInteractiveTerminal, os.Args = interactive, args })
	root := t.TempDir()
	t.Setenv("WTC_CONFIG_ROOT", "")
	t.Setenv("WTC_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))

	plain := filepath.Join(root, "plain")
	checkout := filepath.Join(root, "app")
	for _, args := range [][]string{{"init", "-q", "-b", "main", checkout}, {"-C", checkout, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.Mkdir(plain, 0755); err != nil {
		t.Fatal(err)
	}

	t.Chdir(plain)
	for _, args := range [][]string{{"status"}, {"status", "--tui"}, {"status", "other"}} {
		os.Args = append([]string{"wtc"}, args...)
		if err := run(); err == nil || !strings.Contains(err.Error(), "not inside a worktree collection") {
			t.Fatalf("%v outside Git: %v", args, err)
		}
	}

	t.Chdir(checkout)
	// Inside a checkout, forms that need a collection keep the discovery error.
	for _, args := range [][]string{{"status", "other"}, {"status", "--all"}, {"status", "--cached"}, {"status", "--procs"}} {
		os.Args = append([]string{"wtc"}, args...)
		if err := run(); err == nil || !strings.Contains(err.Error(), "not inside a worktree collection") {
			t.Fatalf("%v in a Git checkout: %v", args, err)
		}
	}
	term.mu.Lock()
	if term.output.Len() != 0 {
		t.Fatalf("the live view started for a failing form: %q", term.output.String())
	}
	term.mu.Unlock()
	stdout := filepath.Join(root, "stdout")
	// A standalone checkout has no control root: a wtc.env in the working
	// directory is not its settings file, so --repos stays off.
	t.Setenv("WTC_STATUS_REPOS", "")
	settings := filepath.Join(checkout, "wtc.env")
	if err := os.WriteFile(settings, []byte("WTC_STATUS_REPOS=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// The checkout has no origin, so no form reads a forge.
	for _, args := range [][]string{{"status", "--no-watch"}, {"status", "--local"}, {"status", "--local", "--ansi"}, {"status", "--tui", "--local", "--ansi"}, {"status", "--tui", "--no-watch", "--local", "--md"}, {"--json", "status"}} {
		file, err := os.Create(stdout)
		if err != nil {
			t.Fatal(err)
		}
		saved := os.Stdout
		os.Stdout = file
		os.Args = append([]string{"wtc"}, args...)
		err = run()
		os.Stdout = saved
		file.Close()
		data, _ := os.ReadFile(stdout)
		// As inside a collection, the combination is refused only where the
		// live view would start; --no-watch prints one pass.
		if strings.Contains(strings.Join(args, " "), "--tui") && !strings.Contains(strings.Join(args, " "), "--no-watch") {
			if err == nil || !strings.Contains(err.Error(), "cannot be combined") {
				t.Fatalf("%v: %v", args, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%v in a Git checkout: %v", args, err)
		}
		if args[0] == "--json" {
			var status taba.StatusSnapshot
			if err := json.Unmarshal(data, &status); err != nil || !status.Standalone || status.Collection != "app" || len(status.Repos) != 1 || status.Repos[0].Branch != "main" {
				t.Fatalf("JSON report: %v %s", err, data)
			}
		} else if !strings.Contains(string(data), "app · "+taba.StatusStandaloneLabel) && !strings.Contains(string(data), taba.StatusStandaloneNote) || strings.Contains(string(data), "init") {
			t.Fatalf("report lacks the standalone note or suggests init:\n%s", data)
		} else if strings.Contains(string(data), "# app") && !strings.Contains(string(data), "## PRs") {
			t.Fatalf("a wtc.env in the checkout was read as settings:\n%s", data)
		}
	}
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}

	// Bare status opens the same live view as in a collection. A fresh
	// terminal: an earlier program's input reader may still be waiting on the
	// old one.
	term = newStatus570Terminal(t, 0, true)
	statusProgramOptions = []tea.ProgramOption{tea.WithInput(term), tea.WithOutput(term), tea.WithWindowSize(80, 24)}
	statusTerminalOutput = term
	os.Args = []string{"wtc", "status"}
	done := make(chan error, 1)
	go func() { done <- run() }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		term.mu.Lock()
		shown := strings.Contains(term.output.String(), "app · "+taba.StatusStandaloneLabel)
		term.mu.Unlock()
		if shown {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the live view did not show the standalone checkout: %q", term.output.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	term.mu.Lock()
	term.input = append(term.input, 'q')
	term.ready.Broadcast()
	term.mu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("live view: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the live view did not quit on q")
	}
	if entries, err := os.ReadDir(checkout); err != nil || len(entries) != 1 || entries[0].Name() != ".git" {
		t.Fatalf("status wrote into the checkout: %v %v", entries, err)
	}
}
