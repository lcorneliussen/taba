package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

const bootstrapText = "--fix it's \"quoted\" & $HOME `x`\n-second line\n\n  indented"

type newBootstrapOutput struct {
	OK   bool `json:"ok"`
	Data struct {
		Collection   string   `json:"collection"`
		Repositories []string `json:"repositories"`
		Delivered    string   `json:"delivered"`
	} `json:"data"`
}

func runNewBootstrap(t *testing.T, open, noOpen bool) (out newBootstrapOutput, prompted, sibling string, err error) {
	t.Helper()
	source, sibling := newSiblingFixture(t)
	loadGeneratedEnv(t, source.Collection)
	promptLog := filepath.Join(t.TempDir(), "prompts")
	t.Setenv("OPEN_TEST_PROMPT", promptLog)
	stdout, err := captureStdout(t, func() error {
		return newFromDirectory(source.Collection, taba.NewOptions{Slug: "sibling", Bootstrap: bootstrapText}, open, noOpen, true)
	})
	if stdout != "" {
		if jsonErr := json.Unmarshal([]byte(stdout), &out); jsonErr != nil {
			t.Fatalf("new --json printed %q: %v", stdout, jsonErr)
		}
	}
	data, _ := os.ReadFile(promptLog)
	return out, string(data), sibling, err
}

func handoffBootstrap(t *testing.T, collection string) (string, bool) {
	t.Helper()
	note, err := os.ReadFile(filepath.Join(collection, "HANDOFF.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(note), "<!-- bootstrap:begin -->\n")
	if !ok {
		return "", false
	}
	text, _, ok := strings.Cut(rest, "\n<!-- bootstrap:end -->")
	return text, ok
}

func TestNewBootstrapIsTheStartedAgentsFirstPrompt(t *testing.T) {
	out, prompted, sibling, err := runNewBootstrap(t, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Data.Delivered != "prompt" {
		t.Fatalf("delivered = %q, want prompt: %+v", out.Data.Delivered, out)
	}
	start, text, ok := strings.Cut(prompted, " ")
	if !ok || !strings.HasPrefix(start, "/") || text != bootstrapText {
		t.Fatalf("first prompt is not the start skill followed by the text unchanged: %q", prompted)
	}
	if _, found := handoffBootstrap(t, sibling); found {
		t.Fatal("HANDOFF.md carries a bootstrap that was delivered as the prompt")
	}
	if note, _ := os.ReadFile(filepath.Join(sibling, "HANDOFF.md")); strings.Contains(string(note), "-second line") {
		t.Fatalf("HANDOFF.md contains the delivered text: %s", note)
	}
}

func TestNewBootstrapFallsBackToTheLaunchNote(t *testing.T) {
	for _, tc := range []struct {
		name         string
		open, noOpen bool
		setup        func(t *testing.T)
		wantErr      string
	}{
		{name: "no-open", noOpen: true},
		{name: "no multiplexer session", setup: func(t *testing.T) { t.Setenv("PATH", t.TempDir()) }},
		{name: "agent start failed", open: true, setup: func(t *testing.T) { t.Setenv("OPEN_TEST_FAIL_AGENT_START", "1") }, wantErr: "synthetic agent start failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, sibling := newSiblingFixture(t)
			loadGeneratedEnv(t, source.Collection)
			if tc.setup != nil {
				tc.setup(t)
			}
			t.Setenv("OPEN_TEST_PROMPT", filepath.Join(t.TempDir(), "prompts"))
			var out newBootstrapOutput
			stdout, err := captureStdout(t, func() error {
				return newFromDirectory(source.Collection, taba.NewOptions{Slug: "sibling", Bootstrap: bootstrapText}, tc.open, tc.noOpen, true)
			})
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if jsonErr := json.Unmarshal([]byte(stdout), &out); jsonErr != nil {
				t.Fatalf("new --json printed %q: %v", stdout, jsonErr)
			}
			if out.Data.Delivered != "handoff" || out.OK != (tc.wantErr == "") {
				t.Fatalf("unexpected result: %+v", out)
			}
			if text, ok := handoffBootstrap(t, sibling); !ok || text != bootstrapText {
				t.Fatalf("HANDOFF.md does not carry the text unchanged: %q", text)
			}
			if data, _ := os.ReadFile(os.Getenv("OPEN_TEST_PROMPT")); len(data) > 0 {
				t.Fatalf("an agent was prompted: %q", data)
			}
		})
	}
}

func TestNewWithoutBootstrapReportsNoDelivery(t *testing.T) {
	source, sibling := newSiblingFixture(t)
	loadGeneratedEnv(t, source.Collection)
	stdout, err := captureStdout(t, func() error {
		return newFromDirectory(source.Collection, taba.NewOptions{Slug: "sibling"}, false, true, true)
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, "delivered") {
		t.Fatalf("new without --bootstrap reports a delivery: %s", stdout)
	}
	if _, found := handoffBootstrap(t, sibling); found {
		t.Fatal("HANDOFF.md has a bootstrap section without --bootstrap")
	}
}

func TestNewBootstrapFlag(t *testing.T) {
	var asJSON bool
	root := commandRoot(&asJSON)
	addNewCommand(root, &asJSON)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"new", "x", "--bootstrap", "  \n"}, "--bootstrap needs a message"},
		{[]string{"new", "--standalone", "--bootstrap", "go"}, "--standalone takes a folder"},
	} {
		root.SetArgs(tc.args)
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
	cmd, _, err := root.Find([]string{"new"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Parse([]string{"x", "--bootstrap", bootstrapText}); err != nil {
		t.Fatal(err)
	}
	if got, _ := cmd.Flags().GetString("bootstrap"); got != bootstrapText {
		t.Fatalf("--bootstrap parsed as %q", got)
	}
	for _, want := range []string{"--bootstrap", "delivered", "HANDOFF.md"} {
		if !strings.Contains(cmd.Long+cmd.Example, want) {
			t.Fatalf("new --help does not mention %s", want)
		}
	}
}

func TestOpenBootstrapIsNotDeliveredToABusyOrUnconfirmedAgent(t *testing.T) {
	for _, tc := range []struct {
		name, running, failPrompt string
		starts                    int
	}{
		{name: "agent pane already live", running: `"running": {"p1": ["claude"]}, `},
		{name: "prompt not confirmed", failPrompt: "1", starts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, _, log, collection := openTestFixture(t)
			state := `{"created":true,` + tc.running + `"panes":[{"pane_id":"p1","tab_id":"t1","label":"agent"},{"pane_id":"p2","tab_id":"t1","label":"status","x":0,"y":1}],"tabs":[{"tab_id":"t1","label":"main"}]}`
			if err := os.WriteFile(os.Getenv("OPEN_TEST_STATE"), []byte(state), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(collection, "HANDOFF.md"), []byte("synthetic task"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("OPEN_TEST_FAIL_AGENT_PROMPT", tc.failPrompt)
			item := openCollection(c, "sample", openOptions{Session: "test", NoBrowse: true, NoStatus: true, Bootstrap: bootstrapText}, "narrow", true, true)
			if item.Bootstrap != "" {
				t.Fatalf("bootstrap reported as delivered: %+v", item)
			}
			calls, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(calls), "agent start "); n != tc.starts {
				t.Fatalf("started %d times, want %d: %s", n, tc.starts, calls)
			}
		})
	}
}

func TestRexStartsTheAgentWithATypeableBootstrapOnly(t *testing.T) {
	for _, tc := range []struct {
		name, text, want string
	}{
		{name: "one line", text: `--fix it's "quoted" & $HOME`, want: "prompt"},
		{name: "multi-line", text: bootstrapText, want: "handoff"},
		{name: "tab", text: "fix\tit", want: "handoff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, bin, _, collection := openTestFixture(t)
			rexTestSetup(t, bin)
			if err := os.WriteFile(filepath.Join(collection, "HANDOFF.md"), []byte("# Task\n"), 0644); err != nil {
				t.Fatal(err)
			}
			opt := openOptions{Session: "test", Multiplexer: "rex", Agent: "claude", NoBrowse: true, NoStatus: true, Bootstrap: tc.text}
			opened := openCollection(c, "sample", opt, "wide", true, true)
			if opened.Error != "" || opened.Bootstrap != tc.want {
				t.Fatalf("delivery %q, want %q: %+v", opened.Bootstrap, tc.want, opened)
			}
			var ran string
			for _, block := range rexTestRead(t).Blocks {
				if block.Label == "agent" {
					ran = block.Ran
				}
			}
			start, err := firstAgentPrompt(c.Prompts(), collection, "claude")
			if err != nil {
				t.Fatal(err)
			}
			wantArg := start.String()
			if tc.want == "prompt" {
				wantArg += " " + tc.text
			}
			if !strings.HasSuffix(ran, " "+shellQuote(wantArg)) {
				t.Fatalf("agent command %q does not end in %q", ran, shellQuote(wantArg))
			}
			text, found := handoffBootstrap(t, collection)
			if found != (tc.want == "handoff") || found && text != tc.text {
				t.Fatalf("HANDOFF.md bootstrap %q (found %v), want delivery %s", text, found, tc.want)
			}
		})
	}
}
