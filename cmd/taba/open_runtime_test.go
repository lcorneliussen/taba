package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func TestNewRecordsTheRuntimeItOpenedIn(t *testing.T) {
	c, _, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "rex") // taba:allow-wtc: existing setting name
	if err := openAfterNew(c, collection, true, false, true); err != nil {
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

func TestOpenRefusesAMoveWhileOpenInAnotherSession(t *testing.T) {
	_, _, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "herdr") // taba:allow-wtc: existing setting name
	quiet := []string{"--no-agent", "--no-status", "--no-browse", "--session", "elsewhere"}
	if _, stderr, err := initCLI(t, collection, append([]string{"open", "--runtime", "rex"}, quiet...)...); err != nil {
		t.Fatalf("open in Rex session elsewhere: %v\n%s", err, stderr)
	}
	_, stderr, err := initCLI(t, collection, append([]string{"open", "--runtime", "herdr"}, quiet...)...)
	if err == nil || !strings.Contains(stderr, "close that workspace first") {
		t.Fatalf("a move while open in session elsewhere was not refused: %v\n%s", err, stderr)
	}
}

func openTestSecondCollection(t *testing.T, root string) string {
	t.Helper()
	another := filepath.Join(root, "another")
	for path, data := range map[string]string{
		"harness/.harness-repos.yml": "repos:\n  - name: example\n    remote: https://github.com/example/example.git\n    default_ref: origin/main\n",
		".env.collection":            "# generated\nTABA_COLLECTION='another'\n",
	} {
		fixtureWrite(t, filepath.Join(another, path), data)
	}
	return another
}

func fixtureWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOpenAcrossRuntimesKeepsEachGroupsResult(t *testing.T) {
	_, root, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "herdr") // taba:allow-wtc: existing setting name
	another := openTestSecondCollection(t, root)
	if err := taba.RecordCollectionRuntime(another, "rex"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WTC_TEST_REX_DOWN", "1") // taba:allow-wtc: the Rex fake's existing switch
	decode := func(stdout string) envelope {
		t.Helper()
		var result envelope
		decoder := json.NewDecoder(strings.NewReader(stdout))
		if err := decoder.Decode(&result); err != nil {
			t.Fatalf("no JSON result: %v\n%s", err, stdout)
		}
		if decoder.More() {
			t.Fatalf("more than one JSON result:\n%s", stdout)
		}
		return result
	}
	errors := func(result envelope) map[string]string {
		t.Helper()
		data, _ := json.Marshal(result.Data)
		var items []openItem
		if err := json.Unmarshal(data, &items); err != nil {
			t.Fatal(err)
		}
		byName := map[string]string{}
		for _, item := range items {
			byName[item.Collection] = item.Error
		}
		return byName
	}

	stdout, _, err := initCLI(t, collection, "open", "--all", "--json", "--no-agent", "--no-status", "--no-browse")
	if err == nil {
		t.Fatal("a failed runtime was not reported as a failure")
	}
	got := errors(decode(stdout))
	if got["sample"] != "" || got["another"] == "" || len(got) != 2 {
		t.Fatalf("herdr's result was lost or Rex's failure hidden: %+v", got)
	}

	stdout, _, err = initCLI(t, collection, "open", "--trim", "--all", "--json")
	if err == nil {
		t.Fatal("trimming a stopped runtime was not reported as a failure")
	}
	got = errors(decode(stdout))
	if _, ok := got["sample"]; !ok || !strings.Contains(got["another"], "not running") {
		t.Fatalf("trim did not report both runtimes in one result: %+v", got)
	}
}

func TestOpenRecordsTheRuntimeWhenALaterStepFails(t *testing.T) {
	_, _, _, _, collection := openTestFixture(t)
	t.Setenv("WTC_MULTIPLEXER", "rex") // taba:allow-wtc: existing setting name
	t.Setenv("OPEN_TEST_FAIL_PANE_RUN", "1")
	if _, _, err := initCLI(t, collection, "open", "--runtime", "herdr", "--no-browse"); err == nil {
		t.Fatal("the synthetic pane failure was not reported")
	}
	if kind, err := taba.CollectionRuntime(collection); kind != "herdr" || err != nil {
		t.Fatalf("a workspace left open by a failed step is not recorded: %q %v", kind, err)
	}
}

func TestOpenRefusesTrimWithARuntime(t *testing.T) {
	_, _, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	if _, _, err := initCLI(t, collection, "open", "--trim", "--runtime", "rex"); err == nil || !strings.Contains(err.Error(), "drop --runtime") {
		t.Fatalf("--trim --runtime was not refused by its own guard: %v", err)
	}
}

func TestNewRecordsTheRuntimeWhenALaterStepFails(t *testing.T) {
	c, _, _, _, collection := openTestFixture(t)
	t.Setenv("WTC_MULTIPLEXER", "herdr") // taba:allow-wtc: existing setting name
	t.Setenv("OPEN_TEST_FAIL_PANE_RUN", "1")
	if err := openAfterNew(c, collection, true, false, true); err == nil {
		t.Fatal("the synthetic pane failure was not reported")
	}
	if kind, err := taba.CollectionRuntime(collection); kind != "herdr" || err != nil {
		t.Fatalf("new left a live workspace unrecorded: %q %v", kind, err)
	}
}

func TestCatchUpRoutesPastAnUnreadableOwnRecord(t *testing.T) {
	c, _, _, _, collection := openTestFixture(t)
	t.Setenv("WTC_MULTIPLEXER", "herdr")                                            // taba:allow-wtc: existing setting name
	fixtureWrite(t, filepath.Join(collection, ".wtc", "agent-runtime"), "screen\n") // taba:allow-wtc: the collection state directory until 0.3
	panes, err := catchUpPanes(c)
	if err != nil {
		t.Fatalf("a bad record on this collection stops catch-up for every collection: %v", err)
	}
	if _, ok := panes.(*routedCatchUpPanes); !ok {
		t.Fatalf("a bad record is not routed per collection: %T", panes)
	}
}

func TestOpenRefusesAMoveWhileAnOldLayoutRexSessionHoldsIt(t *testing.T) {
	_, _, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "herdr") // taba:allow-wtc: existing setting name
	if err := taba.RecordCollectionRuntime(collection, "rex"); err != nil {
		t.Fatal(err)
	}
	if _, err := newTerminalHost("rex", "elsewhere").(*rexHost).rex("new", rexLegacySessionLabel("elsewhere", "sample"), "--window", "main"); err != nil {
		t.Fatal(err)
	}
	for _, preview := range [][]string{nil, {"--dry-run"}} {
		args := append([]string{"open", "--runtime", "herdr", "--session", "elsewhere", "--no-agent", "--no-status", "--no-browse"}, preview...)
		if _, stderr, err := initCLI(t, collection, args...); err == nil || !strings.Contains(stderr, "close that workspace first") {
			t.Fatalf("open %v: an old-layout Rex session did not stop the move: %v\n%s", preview, err, stderr)
		}
	}
	if kind, _ := taba.CollectionRuntime(collection); kind != "rex" {
		t.Fatalf("a refused move changed the record to %q", kind)
	}
}

func TestOpenRefusesAMoveWhenItCannotListTheCurrentRuntime(t *testing.T) {
	_, _, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "herdr") // taba:allow-wtc: existing setting name
	quiet := []string{"--no-agent", "--no-status", "--no-browse"}
	if _, stderr, err := initCLI(t, collection, append([]string{"open", "--runtime", "rex"}, quiet...)...); err != nil {
		t.Fatalf("open in Rex: %v\n%s", err, stderr)
	}
	t.Setenv("WTC_TEST_REX_FAIL_INSPECT", "1") // taba:allow-wtc: the Rex fake's existing switch prefix
	_, stderr, err := initCLI(t, collection, append([]string{"open", "--runtime", "herdr"}, quiet...)...)
	if err == nil || !strings.Contains(stderr, "cannot tell whether sample is still open in rex") {
		t.Fatalf("a failed listing allowed the move: %v\n%s", err, stderr)
	}
	if kind, _ := taba.CollectionRuntime(collection); kind != "rex" {
		t.Fatalf("a refused move changed the record to %q", kind)
	}
}

func TestOpenFocusesOnlyTheLastSelectedCollectionAcrossRuntimes(t *testing.T) {
	_, root, bin, log, collection := openTestFixture(t)
	rexCalls := rexTestSetup(t, bin)
	t.Setenv("WTC_MULTIPLEXER", "herdr") // taba:allow-wtc: existing setting name
	openTestSecondCollection(t, root)
	if err := taba.RecordCollectionRuntime(collection, "rex"); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := initCLI(t, collection, "open", "another", "sample", "--focus", "--no-agent", "--no-status", "--no-browse"); err != nil {
		t.Fatalf("open: %v\n%s", err, stderr)
	}
	herdrCalls, _ := os.ReadFile(log)
	if strings.Contains(string(herdrCalls), "workspace focus") {
		t.Fatalf("an earlier runtime group took the focus:\n%s", herdrCalls)
	}
	calls, _ := os.ReadFile(rexCalls)
	if !strings.Contains(string(calls), "session.select") {
		t.Fatalf("the last selected collection was not focused:\n%s", calls)
	}
}
