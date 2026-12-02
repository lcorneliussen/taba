package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"taba.sh/taba/internal/branding"
)

// The live view and raw stderr (issue 543).
//
// Bubble Tea paints the live view on stdout. Anything written to file
// descriptor 2 while it runs reaches the same terminal between its frames and
// lands wherever the cursor is: the status process's own writes, a child that
// inherits descriptor 2, a descendant of such a child, and a diagnostic that
// a forked child writes before exec has replaced its descriptors. A pipe on an
// exec.Cmd's Stderr covers none of these. So while a live view runs with
// stderr on a terminal, descriptor 2 itself is a pipe. What arrives there is
// kept and shown in the refresh log (l). Nothing is filtered by content; past
// the bounds below, older lines are counted but not kept, and the tail of an
// over-long line is dropped. Go's fatal
// crash output still goes to the terminal. Descriptor 2 is restored as soon as
// the program returns. Then, and before a dev handover replaces the process,
// the kept lines are reported on the restored stderr: replayed when the run
// failed or ended before a live view could show them (the loading frame of a
// configured one-shot status), otherwise counted in one line.

const (
	// statusStderrMaxLines bounds the lines kept; older lines are counted
	// but dropped.
	statusStderrMaxLines = 200
	// statusStderrMaxLineBytes bounds one kept line; the rest of it is dropped.
	statusStderrMaxLineBytes = 512
)

// statusStderrDrainTimeout bounds the wait, after descriptor 2 is restored,
// for lines a child is still holding the pipe open to finish.
var statusStderrDrainTimeout = 100 * time.Millisecond

// statusStderrIsolated reports whether the live view should own descriptor 2:
// only stderr on a terminal can write into the view.
var statusStderrIsolated = func() bool { return term.IsTerminal(os.Stderr.Fd()) }

// statusStderrMsg carries the kept lines and the count of every line that
// arrived, kept or not.
type statusStderrMsg struct {
	lines []string
	total int
}

type statusStderrCapture struct {
	mu         sync.Mutex
	lines      []string
	partial    []byte
	dropping   bool // the rest of an over-long line
	total      int
	shown      int // total of the last snapshot handed to the view
	notify     chan struct{}
	reader     *os.File
	forward    io.Writer // where lines go once the view has stopped capturing
	restore    func()
	drained    chan struct{}
	stopOnce   sync.Once
	reportOnce sync.Once
}

// statusStderrViewer is a model whose refresh log shows the kept lines.
type statusStderrViewer interface{ showsKeptStderr() bool }

func (statusTUIModel) showsKeptStderr() bool { return true }

// statusStderrShown reports whether the final model of a program showed the
// kept lines; the loading frame does not.
func statusStderrShown(final tea.Model) bool {
	viewer, ok := final.(statusStderrViewer)
	return ok && viewer.showsKeptStderr()
}

// startStatusStderr redirects descriptor 2 for a live view, or returns nil
// when stderr is not a terminal or the platform cannot redirect it. Status
// then runs as before.
func startStatusStderr() *statusStderrCapture {
	if !statusStderrIsolated() {
		return nil
	}
	reader, restore, err := statusStderrRedirect()
	if err != nil || reader == nil {
		return nil
	}
	c := &statusStderrCapture{notify: make(chan struct{}, 1), reader: reader, forward: os.Stderr, restore: restore, drained: make(chan struct{})}
	go c.read()
	return c
}

func (c *statusStderrCapture) read() {
	buffer := make([]byte, 4096)
	for {
		n, err := c.reader.Read(buffer)
		if n > 0 {
			c.add(buffer[:n])
		}
		if err == nil {
			continue
		}
		c.mu.Lock()
		if len(c.partial) > 0 && !c.dropping {
			c.keep(c.partial)
		}
		c.mu.Unlock()
		close(c.drained)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			// A child still holds the pipe. The view is gone and stderr is
			// the terminal again: what it writes now goes there.
			if c.reader.SetReadDeadline(time.Time{}) == nil {
				_, _ = io.Copy(c.forward, c.reader)
			}
		}
		_ = c.reader.Close()
		return
	}
}

func (c *statusStderrCapture) add(data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(data) > 0 {
		end := bytes.IndexByte(data, '\n')
		chunk := data
		if end >= 0 {
			chunk = data[:end]
		}
		if !c.dropping {
			c.partial = append(c.partial, chunk...)
		}
		if end < 0 {
			if len(c.partial) > statusStderrMaxLineBytes && !c.dropping {
				c.keep(c.partial)
				c.dropping = true
			}
			break
		}
		if c.dropping {
			c.dropping, c.partial = false, c.partial[:0]
		} else {
			c.keep(c.partial)
		}
		data = data[end+1:]
	}
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

// keep records one line; the caller holds c.mu.
func (c *statusStderrCapture) keep(raw []byte) {
	line := strings.ToValidUTF8(strings.TrimSuffix(string(raw), "\r"), "\uFFFD")
	if len(line) > statusStderrMaxLineBytes {
		cut := statusStderrMaxLineBytes
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		line = line[:cut] + " …"
	}
	c.partial = c.partial[:0]
	c.total++
	if len(c.lines) == statusStderrMaxLines {
		copy(c.lines, c.lines[1:])
		c.lines = c.lines[:len(c.lines)-1]
	}
	c.lines = append(c.lines, line)
}

func (c *statusStderrCapture) snapshot() statusStderrMsg {
	if c == nil {
		return statusStderrMsg{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return statusStderrMsg{lines: append([]string(nil), c.lines...), total: c.total}
}

// deliver sends the kept lines to the running program whenever more arrive,
// until the returned stop is called. Stop waits for a send in progress, which
// ends once the program has returned.
func (c *statusStderrCapture) deliver(program *tea.Program) (stop func()) {
	if c == nil {
		return func() {}
	}
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		for {
			select {
			case <-done:
				return
			case <-c.notify:
				kept := c.snapshot()
				program.Send(kept)
				c.mu.Lock()
				c.shown = max(c.shown, kept.total)
				c.mu.Unlock()
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
		<-exited
	}
}

// stop restores descriptor 2 and reads what is already in the pipe.
func (c *statusStderrCapture) stop() {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() {
		c.restore()
		if c.reader.SetReadDeadline(time.Now().Add(statusStderrDrainTimeout)) != nil {
			return
		}
		<-c.drained
	})
}

// finish stops the capture and reports, once, what it kept on the restored
// stderr: every kept line when replay is set (the run failed, or no live view
// showed them); otherwise their count, followed by any line that arrived
// after the view last received them.
func (c *statusStderrCapture) finish(replay bool, w io.Writer) {
	if c == nil {
		return
	}
	c.stop()
	c.reportOnce.Do(func() {
		kept := c.snapshot()
		if kept.total == 0 {
			return
		}
		c.mu.Lock()
		unshown := kept.total - c.shown
		c.mu.Unlock()
		if !replay {
			if shown := kept.total - unshown; shown > 0 {
				fmt.Fprintf(w, branding.Text("{{command}} status: %d stderr line(s) were kept out of the live view and shown in its refresh log (l)\n"), shown)
			}
			if unshown == 0 {
				return
			}
			kept.lines = kept.lines[max(0, len(kept.lines)-unshown):]
			fmt.Fprint(w, branding.Text("{{command}} status: stderr written as the live view closed:\n"))
		} else {
			fmt.Fprintf(w, branding.Text("{{command}} status: stderr written while the status view was open%s:\n"), statusStderrKeptNote(kept))
		}
		for _, line := range kept.lines {
			fmt.Fprintln(w, line)
		}
	})
}

func statusStderrKeptNote(kept statusStderrMsg) string {
	if dropped := kept.total - len(kept.lines); dropped > 0 {
		return fmt.Sprintf(" (last %d of %d lines)", len(kept.lines), kept.total)
	}
	return ""
}

// statusStderrLogLines is the refresh log's section for kept stderr lines.
func statusStderrLogLines(kept statusStderrMsg, width int) []string {
	if kept.total == 0 {
		return nil
	}
	lines := []string{"", statusTUIStyle("Captured stderr", statusToneHeading)}
	note := fmt.Sprintf("%d line(s) written to stderr by status or its child processes, kept out of the live view%s.", kept.total, statusStderrKeptNote(kept))
	for _, line := range strings.Split(ansi.Wrap(note, width, ""), "\n") {
		lines = append(lines, statusTUIStyle(line, statusToneDim))
	}
	for _, entry := range kept.lines {
		lines = append(lines, strings.Split(ansi.Wrap(statusTUISafe(entry), width, ""), "\n")...)
	}
	return lines
}
