package main

import (
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

func TestOpenRecordsTheRuntimeAndRefusesAMoveWhileOpen(t *testing.T) {
	c, _, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "herdr") // taba:allow-wtc: existing setting name
	quiet := []string{"--no-agent", "--no-status", "--no-browse"}
	recorded := func() string {
		t.Helper()
		kind, err := taba.CollectionRuntime(collection)
		if err != nil {
			t.Fatal(err)
		}
		return kind
	}

	for _, preview := range []string{"--dry-run", "--list"} {
		if _, stderr, err := initCLI(t, collection, append([]string{"open", "--runtime", "rex", preview}, quiet...)...); err != nil {
			t.Fatalf("open %s: %v\n%s", preview, err, stderr)
		}
		if kind := recorded(); kind != "" {
			t.Fatalf("open %s recorded %q", preview, kind)
		}
	}

	if _, stderr, err := initCLI(t, collection, append([]string{"open", "--runtime", "rex"}, quiet...)...); err != nil {
		t.Fatalf("open --runtime rex: %v\n%s", err, stderr)
	}
	if kind := recorded(); kind != "rex" {
		t.Fatalf("open --runtime rex recorded %q", kind)
	}

	// Without the flag, open finds it in Rex and keeps the record.
	if _, stderr, err := initCLI(t, collection, append([]string{"open"}, quiet...)...); err != nil {
		t.Fatalf("reopen: %v\n%s", err, stderr)
	}
	if kind := recorded(); kind != "rex" {
		t.Fatalf("a plain reopen changed the record to %q", kind)
	}

	_, stderr, err := initCLI(t, collection, append([]string{"open", "--runtime", "herdr"}, quiet...)...)
	if err == nil || !strings.Contains(stderr, "close that workspace first") {
		t.Fatalf("a move to herdr while open in Rex was not refused: %v\n%s", err, stderr)
	}
	if kind := recorded(); kind != "rex" {
		t.Fatalf("a refused move changed the record to %q", kind)
	}
	if workspaces, err := newTerminalHost("herdr", openSession(c, "")).Workspaces(); err == nil {
		for _, w := range workspaces {
			if w.Label == "sample" {
				t.Fatal("a refused move opened a herdr workspace")
			}
		}
	}
}

// taba new opens the new collection where its source runs; the record keeps
// later commands from looking for it in the machine default.
func TestNewRecordsTheRuntimeItOpenedIn(t *testing.T) {
	c, _, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "rex") // taba:allow-wtc: existing setting name
	if err := openAfterNew(c, collection, true, false); err != nil {
		t.Fatal(err)
	}
	if kind, err := taba.CollectionRuntime(collection); kind != "rex" || err != nil {
		t.Fatalf("new did not record the runtime it opened in: %q %v", kind, err)
	}
}

func TestRoutedCatchUpPanesHandHerdrBackAndKeepRexPanes(t *testing.T) {
	c, _, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "herdr") // taba:allow-wtc: existing setting name
	routed := &routedCatchUpPanes{c: c, panes: map[string]taba.CatchUpPanes{}}
	if !routed.InHerdr("sample") {
		t.Fatal("a herdr collection is not handed back to catch-up's herdr path")
	}
	if err := taba.RecordCollectionRuntime(collection, "rex"); err != nil {
		t.Fatal(err)
	}
	if routed.InHerdr("sample") {
		t.Fatal("a Rex collection is handed to herdr")
	}
	if _, err := routed.forPane("block:unknown"); err == nil {
		t.Fatal("a pane no runtime reported was accepted")
	}
	panes, err := routed.forCollection("sample")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := panes.(rexCatchUpPanes); !ok {
		t.Fatalf("a Rex collection is not routed to Rex: %T", panes)
	}
}
