package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"taba.sh/taba/internal/taba"
)

func statusVersionFixture() taba.StatusSnapshot {
	return taba.StatusSnapshot{Collection: "fixture", GeneratedAt: "2026-12-08T00:00:00Z", Version: &taba.StatusVersion{
		Running: "0.2.12",
		Notices: []taba.StatusVersionNotice{
			{Kind: taba.StatusVersionDevBuildReplaced, Text: "newer build 0.2.13-dev.1 installed; restart status"},
			{Kind: taba.StatusVersionHarnessTipPin, Text: "origin/main pins 0.2.13-rc.1, collection 0.2.12; run taba catch-up --harness-only"},
		},
	}}
}

func TestStatusTableShowsVersionNoticesUnderHeader(t *testing.T) {
	lines := strings.Split(statusTable(statusVersionFixture(), false, 120), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	if lines[1] != "⚠ newer build 0.2.13-dev.1 installed; restart status" || !strings.HasPrefix(lines[2], "⚠ origin/main pins 0.2.13-rc.1") || lines[3] != "" {
		t.Fatalf("version notices not under header: %q", lines[:4])
	}
	for _, line := range strings.Split(statusTable(statusVersionFixture(), false, 20), "\n")[1:3] {
		if !strings.HasPrefix(line, "⚠") || ansi.StringWidth(line) > 20 {
			t.Fatalf("notice exceeds width: %q", line)
		}
	}
}

func TestStatusTUIShowsLoadedVersionNotices(t *testing.T) {
	model := statusTUIModel{width: 120, height: 24, focused: true, interval: time.Minute}
	updated, _ := model.Update(statusLoadedMsg{snapshot: statusVersionFixture(), at: time.Now()})
	model = updated.(statusTUIModel)
	view := ansi.Strip(model.View().Content)
	if !strings.Contains(view, "⚠ newer build 0.2.13-dev.1 installed; restart status") || !strings.Contains(view, "taba catch-up --harness-only") {
		t.Fatalf("TUI lost version notices:\n%s", view)
	}
}

func TestStatusTUIStartupDropsCachedProducerVersionNotices(t *testing.T) {
	c, snapshot := statusAuth441ModelFixture(t)
	snapshot.Version = statusVersionFixture().Version
	if err := c.WriteStatusSnapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	if cached, err := c.ReadScopedStatusSnapshot(); err != nil || cached.Version == nil {
		t.Fatalf("fixture cache lost its version observation: %+v (%v)", cached.Version, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	model := newStatusTUIModel(c, false, false, false, true, true, false, time.Minute, 5*time.Minute, time.Minute, ctx, cancel)
	if !model.snapshotLoaded || model.snapshot.Version != nil {
		t.Fatalf("startup showed the cached producer's version notices: loaded=%v %+v", model.snapshotLoaded, model.snapshot.Version)
	}
}
