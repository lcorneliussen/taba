package main

import (
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"taba.sh/taba/internal/envcompat"
)

// Progress for slow commands (issue 655).
//
// A person at a terminal sees a spinner and one line naming the current
// step; it is cleared when the step ends, so the command's own output is
// unchanged. Everyone else — an agent, a pipe, CI, --json, a quiet run, or
// TABA_OUTPUT=plain — gets no spinner, no cursor movement and no OSC
// sequence: only the plain output the command always printed.
//
// In a terminal known to draw it, the same run also reports indeterminate
// progress with OSC 9;4 (ConEmu's progress sequence, ESC ] 9 ; 4 ; st ; pct
// BEL), which Ghostty 1.2+, Windows Terminal and ConEmu show as a native bar
// or tab indicator. It is cleared on every exit, including errors and
// SIGINT/SIGTERM. iTerm2 reads OSC 9 as a notification, and multiplexers
// (herdr, Rex, tmux, screen, Zellij) are left out until their passthrough is
// known.

// progressCaller is what decides the output mode: the environment and
// whether stdout and stderr are terminals. machine is set when the command
// emits a result for a program (--json) or was asked to stay quiet.
type progressCaller struct {
	lookup    func(string) (string, bool)
	stdoutTTY bool
	stderrTTY bool
	machine   bool
}

// progressMode is what a progress reporter may draw.
type progressMode struct {
	spinner bool // a spinner line on stderr
	osc94   bool // OSC 9;4 progress as well
}

// progressAgentEnv names variables that agent CLIs and the collection's
// agent-env hook set in the shells they run. Any of them set and nonempty
// makes the caller an agent, even on a terminal.
var progressAgentEnv = []string{
	"WTC_AGENT_ENV", // the collection's agent-env hook // taba:allow-wtc: the agent-env hook exports this name
	"CLAUDECODE",    // Claude Code
	"CODEX_SANDBOX", // Codex
	"CODEX_THREAD_ID",
	"GEMINI_CLI",   // Gemini CLI
	"CURSOR_AGENT", // Cursor's agent
	"OPENCODE",     // opencode
	"AGENT",        // shared conventions several agent CLIs follow
	"AI_AGENT",
}

// progressMultiplexerEnv names variables a terminal multiplexer sets in its
// panes. OSC 9;4 stays off under one until its passthrough is known.
var progressMultiplexerEnv = []string{"HERDR_ENV", "HERDR_PANE_ID", "REX_BLOCK", "TMUX", "STY", "ZELLIJ"}

func osProgressCaller(machine bool) progressCaller {
	return progressCaller{
		lookup:    os.LookupEnv,
		stdoutTTY: term.IsTerminal(os.Stdout.Fd()),
		stderrTTY: term.IsTerminal(os.Stderr.Fd()),
		machine:   machine,
	}
}

// progressMachineArgs reports whether command-line arguments ask for machine
// or quiet output, for progress drawn before the command line is parsed (the
// dev-mode rebuild).
func progressMachineArgs(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--json", "--quiet", "--silent":
			if !hasValue {
				return true
			}
			if on, err := strconv.ParseBool(value); err != nil || on {
				return true
			}
		}
	}
	return false
}

// detectProgressMode chooses the output mode for a caller.
func detectProgressMode(caller progressCaller) progressMode {
	if !progressInteractive(caller) {
		return progressMode{}
	}
	return progressMode{spinner: true, osc94: progressOSC94(caller.lookup)}
}

// progressInteractive reports whether a person is watching a terminal: both
// streams are terminals, nothing asked for machine or quiet output, and the
// caller is not CI or an agent.
func progressInteractive(caller progressCaller) bool {
	if caller.machine || !caller.stdoutTTY || !caller.stderrTTY {
		return false
	}
	get := func(name string) string {
		value, _ := caller.lookup(name)
		return value
	}
	if output, _ := envcompat.Lookup("TABA_OUTPUT", caller.lookup); strings.EqualFold(strings.TrimSpace(output), "plain") {
		return false
	}
	if get("CI") != "" || get("TERM") == "dumb" {
		return false
	}
	for _, name := range progressAgentEnv {
		if get(name) != "" {
			return false
		}
	}
	return true
}

// progressOSC94 reports whether the terminal is known to draw OSC 9;4. It is
// an allowlist: an unknown terminal gets nothing.
func progressOSC94(lookup func(string) (string, bool)) bool {
	get := func(name string) string {
		value, _ := lookup(name)
		return value
	}
	for _, name := range progressMultiplexerEnv {
		if get(name) != "" {
			return false
		}
	}
	program := get("TERM_PROGRAM")
	if program == "iTerm.app" || get("LC_TERMINAL") == "iTerm2" {
		return false
	}
	switch {
	case strings.EqualFold(program, "ghostty"):
		return progressGhosttyDrawsOSC94(get("TERM_PROGRAM_VERSION"))
	case get("WT_SESSION") != "":
		return true
	case strings.EqualFold(get("ConEmuANSI"), "ON"):
		return true
	}
	return false
}

// progressGhosttyDrawsOSC94 reports whether a Ghostty version draws OSC 9;4;
// 1.2 added it, and earlier versions read OSC 9 as a notification.
func progressGhosttyDrawsOSC94(version string) bool {
	fields := strings.SplitN(version, ".", 3)
	if len(fields) < 2 {
		return false
	}
	major, err := strconv.Atoi(fields[0])
	if err != nil {
		return false
	}
	minor, err := strconv.Atoi(strings.TrimRightFunc(fields[1], func(r rune) bool { return r < '0' || r > '9' }))
	if err != nil {
		return false
	}
	return major > 1 || major == 1 && minor >= 2
}

const (
	// progressOSC94Busy is indeterminate progress; progressOSC94Clear
	// removes it.
	progressOSC94Busy  = "\x1b]9;4;3;0\a"
	progressOSC94Clear = "\x1b]9;4;0;0\a"
	// progressClearLine returns to the start of the line and erases it.
	progressClearLine = "\r\x1b[2K"
)

var progressFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// progressShowAfter is how long a step runs before anything is drawn, so a
// fast step leaves the terminal untouched.
var progressShowAfter = 250 * time.Millisecond

// progressFrameEvery is the spinner's frame interval.
var progressFrameEvery = 100 * time.Millisecond

// progress reports one slow command's current step. A zero mode draws
// nothing and every method is a no-op, so callers use it unconditionally.
// Methods are safe on a nil *progress.
type progress struct {
	mu      sync.Mutex
	w       io.Writer
	mode    progressMode
	width   int // terminal columns; the line stays shorter so it never wraps
	step    string
	started time.Time
	now     func() time.Time
	frame   int
	drawn   bool // a spinner line is on the screen
	hidden  bool // an empty step: someone else is writing to the terminal
	osc     bool // OSC 9;4 progress is set
	stopped bool
	// redeliver sends a caught SIGINT or SIGTERM again after clearing; off
	// when the command handles those signals itself.
	redeliver bool
	quit      chan struct{}
	signals   chan os.Signal
}

// startProgress starts reporting step on stderr in the mode the caller
// allows. machine is true for --json or quiet output. Stop must be called on
// every path, typically deferred; a SIGINT or SIGTERM stops it as well.
func startProgress(step string, machine bool) *progress {
	return startProgressSignals(step, machine, true)
}

// startProgressBeside is startProgress for a command that handles SIGINT and
// SIGTERM itself: a signal clears the line, and the command's own handler,
// which receives it too, decides what happens next.
func startProgressBeside(step string, machine bool) *progress {
	return startProgressSignals(step, machine, false)
}

func startProgressSignals(step string, machine, redeliver bool) *progress {
	p := newProgress(os.Stderr, detectProgressMode(osProgressCaller(machine)), step, time.Now)
	p.redeliver = redeliver
	if width, _, err := term.GetSize(os.Stderr.Fd()); err == nil {
		p.width = width
	}
	p.run()
	return p
}

// newProgress returns a reporter that draws only when told to; run starts
// its frames and signal handling.
func newProgress(w io.Writer, mode progressMode, step string, now func() time.Time) *progress {
	return &progress{w: w, mode: mode, width: 80, step: step, started: now(), now: now}
}

func (p *progress) active() bool {
	return p != nil && p.mode.spinner
}

// run animates the spinner and stops it on SIGINT or SIGTERM. Unless the
// command handles them itself, the signal is then delivered again, so the
// command ends as it would have without a spinner. A signal the command
// started with ignored is left alone.
func (p *progress) run() {
	if !p.active() {
		return
	}
	// The goroutine keeps its own references: Stop clears the fields.
	quit, signals, redeliver := make(chan struct{}), make(chan os.Signal, 1), p.redeliver
	// A signal ignored when the command started, as under nohup or in a
	// background job, stays ignored: Notify would start delivering it.
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !signal.Ignored(sig) {
			signal.Notify(signals, sig)
		}
	}
	p.mu.Lock()
	p.quit, p.signals = quit, signals
	p.mu.Unlock()
	ticker := time.NewTicker(progressFrameEvery) //nolint:forbidigo // Spinner frames; draws only, repeats no work.
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case received := <-signals:
				p.Stop()
				if sig, ok := received.(syscall.Signal); ok && redeliver {
					_ = syscall.Kill(os.Getpid(), sig)
				}
				return
			case <-ticker.C:
				p.tick()
			}
		}
	}()
}

// Step names the step now running. An empty step erases the line until the
// next named one, while something else writes to the terminal (a hook).
func (p *progress) Step(step string) {
	if !p.active() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	p.hidden = step == ""
	if p.hidden {
		p.eraseLocked()
		return
	}
	p.step = step
	if p.drawn {
		p.drawLocked()
	}
}

func (p *progress) eraseLocked() {
	if p.drawn {
		_, _ = io.WriteString(p.w, progressClearLine)
		p.drawn = false
	}
}

// tick draws the next frame once the step has run for progressShowAfter.
func (p *progress) tick() {
	if !p.active() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped || p.hidden || p.now().Sub(p.started) < progressShowAfter {
		return
	}
	p.frame++
	p.drawLocked()
}

func (p *progress) drawLocked() {
	var out strings.Builder
	if p.mode.osc94 && !p.osc {
		out.WriteString(progressOSC94Busy)
		p.osc = true
	}
	out.WriteString(progressClearLine)
	line := progressFrames[p.frame%len(progressFrames)] + " " + strings.Join(strings.Fields(p.step), " ")
	if p.width > 1 {
		line = ansi.Truncate(line, p.width-1, "…")
	}
	out.WriteString(line)
	_, _ = io.WriteString(p.w, out.String())
	p.drawn = true
}

// Stop erases the spinner line and clears OSC 9;4 progress. It is idempotent
// and leaves nothing behind when nothing was drawn.
func (p *progress) Stop() {
	if !p.active() {
		return
	}
	p.mu.Lock()
	if !p.stopped {
		p.stopped = true
		var out strings.Builder
		if p.drawn {
			out.WriteString(progressClearLine)
			p.drawn = false
		}
		if p.osc {
			out.WriteString(progressOSC94Clear)
			p.osc = false
		}
		if out.Len() > 0 {
			_, _ = io.WriteString(p.w, out.String())
		}
	}
	quit, signals := p.quit, p.signals
	p.quit, p.signals = nil, nil
	p.mu.Unlock()
	if signals != nil {
		signal.Stop(signals)
	}
	if quit != nil {
		// Nothing is drawn after stopped is set, so there is no need to
		// wait for the frame goroutine, which may be the caller (a signal).
		close(quit)
	}
}
