package main

import (
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// A terminal answers a query whenever it gets to it. Bubble Tea queries
// synchronized output (mode 2026) and grapheme clustering (mode 2027) as it
// starts, and the live view queries alternate scroll (mode 1007). A program
// that quits before those answers arrive stops reading the terminal, and the
// answers (`CSI ? 2026 ; 2 $ y` ...) are left in its input for the shell to
// read as typed text. So when a status program quits (tea.Quit) with a query
// still unanswered, it first asks for the primary device attributes (DA1),
// which terminals answer in order after the answers before it, and keeps
// reading until that answer or statusReplyDrainTimeout. An exit through the
// program's context (q or ctrl+c while loading, signals) ends the event loop
// without this filter; by then a person has had time to press a key, and the
// answers have normally arrived.

// statusReplyDrainTimeout bounds the wait for a terminal that does not answer.
var statusReplyDrainTimeout = 300 * time.Millisecond

type statusReplyDrain struct {
	program  *tea.Program
	pending  map[ansi.Mode]bool
	draining bool
	timer    *time.Timer
}

type statusReplyDrainTimeoutMsg struct{}

func newStatusReplyDrain(environ []string) *statusReplyDrain {
	d := &statusReplyDrain{pending: map[ansi.Mode]bool{}}
	if statusStartupQueriesModes(environ) {
		d.pending[ansi.ModeSynchronizedOutput] = true
		d.pending[ansi.ModeUnicodeCore] = true
	}
	return d
}

// filter runs on the program's event loop before each message is handled.
func (d *statusReplyDrain) filter(_ tea.Model, message tea.Msg) tea.Msg {
	switch msg := message.(type) {
	case tea.RawMsg:
		if query, ok := msg.Msg.(string); ok && query == ansi.RequestMode(statusAltScrollMode) {
			d.pending[statusAltScrollMode] = true
		}
	case tea.ModeReportMsg:
		delete(d.pending, msg.Mode)
	case uv.PrimaryDeviceAttributesEvent:
		if d.draining {
			// Every earlier answer has been read: quit now.
			d.timer.Stop()
			d.pending = map[ansi.Mode]bool{}
			return tea.QuitMsg{}
		}
	case statusReplyDrainTimeoutMsg:
		if d.draining {
			d.pending = map[ansi.Mode]bool{}
			return tea.QuitMsg{}
		}
		return nil
	case tea.QuitMsg:
		if len(d.pending) == 0 {
			return message
		}
		if !d.draining {
			d.draining = true
			program := d.program
			go program.Send(tea.RawMsg{Msg: ansi.RequestPrimaryDeviceAttributes})
			d.timer = time.AfterFunc(statusReplyDrainTimeout, func() { program.Send(statusReplyDrainTimeoutMsg{}) }) //nolint:forbidigo // One bound on waiting for terminal answers; repeats nothing.
		}
		return nil
	}
	return message
}

// statusStartupQueriesModes mirrors Bubble Tea's decision to query modes
// 2026 and 2027 at startup (shouldQuerySynchronizedOutput), which it does not
// expose. A mismatch costs at most one bounded wait, or the leak this guards.
func statusStartupQueriesModes(environ []string) bool {
	env := map[string]string{}
	for _, entry := range environ {
		if name, value, ok := strings.Cut(entry, "="); ok {
			env[name] = value
		}
	}
	termType := env["TERM"]
	termProgram, hasTermProgram := env["TERM_PROGRAM"]
	_, ssh := env["SSH_TTY"]
	_, windowsTerminal := env["WT_SESSION"]
	return (!hasTermProgram && !ssh) || windowsTerminal ||
		(hasTermProgram && !strings.Contains(termProgram, "Apple") && !ssh) ||
		strings.Contains(termType, "ghostty") || strings.Contains(termType, "wezterm") ||
		strings.Contains(termType, "alacritty") || strings.Contains(termType, "kitty") ||
		strings.Contains(termType, "rio")
}

// newStatusProgram is a status Bubble Tea program that reads outstanding
// terminal answers before it quits.
func newStatusProgram(model tea.Model, options ...tea.ProgramOption) *tea.Program {
	drain := newStatusReplyDrain(os.Environ())
	program := tea.NewProgram(model, append(options, tea.WithFilter(drain.filter))...)
	drain.program = program
	return program
}
