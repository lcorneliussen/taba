package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"taba.sh/taba/internal/taba"
)

func status543Capture() *statusStderrCapture {
	return &statusStderrCapture{notify: make(chan struct{}, 1)}
}

func TestStatus543KeptStderrIsBounded(t *testing.T) {
	c := status543Capture()
	// Lines arrive in arbitrary pieces, with CRLF endings.
	c.add([]byte("first par"))
	c.add([]byte("tial\r\nsecond\n"))
	if got := c.snapshot(); got.total != 2 || got.lines[0] != "first partial" || got.lines[1] != "second" {
		t.Fatalf("pieces: %+v", got)
	}
	// An over-long line keeps its head once, even without a newline yet.
	long := strings.Repeat("é", statusStderrMaxLineBytes)
	c.add([]byte(long))
	c.add([]byte(long + "\nafter\n"))
	got := c.snapshot()
	if got.total != 4 || !strings.HasSuffix(got.lines[2], " …") || len(got.lines[2]) > statusStderrMaxLineBytes+len(" …") || got.lines[3] != "after" {
		t.Fatalf("over-long line: total=%d lines=%q", got.total, got.lines[2:])
	}
	if !strings.HasPrefix(got.lines[2], "éé") || strings.ContainsRune(got.lines[2], '\uFFFD') {
		t.Fatal("over-long line cut inside a character")
	}
	// Invalid UTF-8 is replaced, not passed on.
	c.add([]byte("bad \xff byte\n"))
	if line := c.snapshot().lines[4]; line != "bad \uFFFD byte" {
		t.Fatalf("invalid UTF-8 kept as %q", line)
	}
	// Past the line bound, the oldest lines go and the count goes on.
	for i := 0; i < statusStderrMaxLines+10; i++ {
		c.add([]byte(fmt.Sprintf("line %d\n", i)))
	}
	got = c.snapshot()
	if got.total != 5+statusStderrMaxLines+10 || len(got.lines) != statusStderrMaxLines || got.lines[0] != "line 10" || got.lines[len(got.lines)-1] != fmt.Sprintf("line %d", statusStderrMaxLines+9) {
		t.Fatalf("bounded ring: total=%d kept=%d first=%q", got.total, len(got.lines), got.lines[0])
	}
}

func TestStatus543RefreshLogShowsKeptLinesSafely(t *testing.T) {
	kept := statusStderrMsg{lines: []string{"\x1b[2J\x1b[Hsynthetic clear", "plain line"}, total: 12}
	m := statusTUIModel{width: 80, height: 24, showLog: true, stderr: kept}
	content := strings.Join(m.contentLayout().lines, "\n")
	for _, want := range []string{"Captured stderr", "12 line(s) written to stderr", "last 2 of 12 lines", "synthetic clear", "plain line"} {
		if !strings.Contains(content, want) {
			t.Fatalf("refresh log lacks %q:\n%s", want, content)
		}
	}
	if strings.Contains(content, "\x1b[2J") || strings.Contains(content, "\x1b[H") {
		t.Fatal("kept line's control sequences reached the view")
	}
	m.showLog = false
	main := strings.Join(m.contentLayout().lines, "\n")
	if !strings.Contains(main, "stderr: 12 line(s) kept out of this view · l log") || strings.Contains(main, "synthetic clear") {
		t.Fatalf("main view should point to the log, not show the lines:\n%s", main)
	}
	if strings.Contains(strings.Join(statusTUIModel{width: 80, height: 24}.contentLayout().lines, "\n"), "stderr:") {
		t.Fatal("pointer shown with nothing kept")
	}
}

func TestStatus543FinishReportsKeptLines(t *testing.T) {
	stopped := func(lines ...string) *statusStderrCapture {
		c := status543Capture()
		for _, line := range lines {
			c.add([]byte(line + "\n"))
		}
		c.stopOnce.Do(func() {}) // already restored
		return c
	}
	var clean bytes.Buffer
	shown := stopped("synthetic one", "synthetic two")
	shown.shown = 2
	shown.finish(false, &clean)
	shown.finish(true, &clean) // reported once
	if clean.String() != "wtc status: 2 stderr line(s) were kept out of the live view and shown in its refresh log (l)\n" &&
		clean.String() != "taba status: 2 stderr line(s) were kept out of the live view and shown in its refresh log (l)\n" {
		t.Fatalf("clean exit: %q", clean.String())
	}
	// A line the final view never received, for example one sent as the
	// program stopped, is printed rather than claimed for the log.
	var late bytes.Buffer
	partly := stopped("synthetic one", "synthetic two")
	partly.report(statusTUIModel{stderr: statusStderrMsg{lines: []string{"synthetic one"}, total: 1}}, false, &late)
	if !strings.Contains(late.String(), "1 stderr line(s) were kept out of the live view") ||
		!strings.Contains(late.String(), "stderr written as the live view closed:\nsynthetic two\n") || strings.Contains(late.String(), "synthetic one") {
		t.Fatalf("unshown line: %q", late.String())
	}
	var failed bytes.Buffer
	stopped("synthetic one", "synthetic two").finish(true, &failed)
	if !strings.Contains(failed.String(), "stderr written while the status view was open:\nsynthetic one\nsynthetic two\n") {
		t.Fatalf("failed exit should replay the kept lines: %q", failed.String())
	}
	// A replay is printed on the normal screen: a kept screen clear or cursor
	// move must not reach it. Tabs in stack traces stay.
	var unsafe bytes.Buffer
	stopped("\x1b[2J\x1b[Hsynthetic clear", "\tsynthetic/frame.go:12 +0x1c", "bell\a here").finish(true, &unsafe)
	if strings.ContainsAny(unsafe.String(), "\x1b\a") || !strings.Contains(unsafe.String(), "synthetic clear\n\tsynthetic/frame.go:12 +0x1c\nbell  here\n") {
		t.Fatalf("replay carried control sequences: %q", unsafe.String())
	}
	var none bytes.Buffer
	stopped().finish(true, &none)
	var nothing *statusStderrCapture
	nothing.finish(true, &none)
	nothing.stop()
	if none.Len() != 0 {
		t.Fatalf("nothing kept, yet reported: %q", none.String())
	}
}

// Lines kept while the loading view validated the collection stay with the
// live view that replaces it.
func TestStatus543StartupHandsKeptLinesToTheLiveView(t *testing.T) {
	t.Setenv("WTC_STATUS_WATCH", "30")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WTC_CONFIG_ROOT", "")
	t.Setenv("TABA_CONFIG_ROOT", "")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, taba.AdHocConfigDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, taba.AdHocConfigDir, "repos.yml"), []byte("repos:\n  - name: widget\n    remote: https://example.com/widget.git\n    default_ref: origin/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := taba.OpenCollection(root)
	if err != nil {
		t.Fatal(err)
	}
	var model tea.Model = statusStartupModel{ctx: ctx, cancel: cancel, width: 80, height: 24}
	model, _ = model.Update(statusStderrMsg{lines: []string{"synthetic early line"}, total: 1})
	model, _ = model.Update(statusDiscoveredMsg{receiver: c})
	live, ok := model.(statusTUIModel)
	if !ok {
		t.Fatalf("startup did not hand over to the live view: %T", model)
	}
	if live.stderr.total != 1 || live.stderr.lines[0] != "synthetic early line" {
		t.Fatalf("kept lines lost at handover: %+v", live.stderr)
	}
}

func TestStatus543NewLinesDoNotPullAScrolledBackLog(t *testing.T) {
	var progress []string
	for i := 0; i < 40; i++ {
		progress = append(progress, fmt.Sprintf("synthetic step %d", i))
	}
	m := statusTUIModel{width: 80, height: 12, showLog: true, progressLog: progress}
	m.focusLogTail()
	updated, _ := m.Update(statusStderrMsg{lines: []string{"synthetic one"}, total: 1})
	m = updated.(statusTUIModel)
	if limit := m.viewport(m.contentLayout()).limit; m.scroll != limit {
		t.Fatalf("log at its end did not follow new lines: scroll %d of %d", m.scroll, limit)
	}
	m.scroll = 3
	updated, _ = m.Update(statusStderrMsg{lines: []string{"synthetic one", "synthetic two"}, total: 2})
	if m = updated.(statusTUIModel); m.scroll != 3 {
		t.Fatalf("scrolled-back log moved to %d", m.scroll)
	}
}
