package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"taba.sh/taba/internal/next"
	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/taba"
)

// rexTestAgents opens a Rex session per collection under "test" whose only
// pane runs fg and reports status.
func rexTestAgents(t *testing.T, panes map[string]rexTestBlock) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for collection, block := range panes {
		_, pane, err := newTerminalHost("rex", "test").CreateWorkspace(collection, t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		state := rexTestRead(t)
		current := state.Blocks[pane]
		current.Label, current.Fg, current.Status, current.ChildPID, current.Interruptible = block.Label, block.Fg, block.Status, block.ChildPID, block.Interruptible
		state.Blocks[pane] = current
		rexTestWrite(t, state)
		ids[collection] = pane
	}
	return ids
}

func TestRexIdleOnlyLeavesWorkingAndUnreportedAgentsAlone(t *testing.T) {
	rexTestSetup(t, t.TempDir())
	rexTestAgents(t, map[string]rexTestBlock{
		"busy":     {Label: "agent", Fg: "claude", Status: "working"},
		"stuck":    {Label: "agent", Fg: "codex", Status: "blocked"},
		"silent":   {Label: "agent", Fg: "agy"},
		"quiet":    {Label: "agent", Fg: "claude", Status: "idle"},
		"finished": {Label: "agent", Fg: "claude", Status: "done"},
		"shell":    {Label: "agent", Fg: "-zsh"},
	})
	panes := rexCatchUpPanes{session: "test"}
	for collection, want := range map[string]string{"busy": "working", "stuck": "blocked", "silent": "unknown", "quiet": "", "finished": "", "shell": "", "missing": ""} {
		if got, err := panes.AgentBusy(collection); err != nil || got != want {
			t.Fatalf("%s: got %q, %v; want %q", collection, got, err, want)
		}
	}
	if got, err := (rexCatchUpPanes{session: "other"}).AgentBusy("busy"); err != nil || got != "" {
		t.Fatalf("another project's session counted: %q, %v", got, err)
	}
	t.Setenv("WTC_TEST_REX_BROKEN", "1")
	if got, err := panes.AgentBusy("busy"); err == nil {
		t.Fatalf("a failed agent lookup was not an error: %q", got)
	}
	t.Setenv("WTC_TEST_REX_BROKEN", "")
	t.Setenv("WTC_TEST_REX_DOWN", "1")
	if got, err := panes.AgentBusy("busy"); err != nil || got != "" {
		t.Fatalf("without a Rex server no agent can be busy: %q, %v", got, err)
	}
}

func TestRexCatchUpReachesTheStatusPane(t *testing.T) {
	rexTestSetup(t, t.TempDir())
	ids := rexTestAgents(t, map[string]rexTestBlock{
		"sample": {Label: "status", Fg: "wtc", Interruptible: true},
		"taken":  {Label: "status", Fg: "claude"},
		"plain":  {Label: "pane", Fg: "-zsh"},
	})
	panes, ctx := rexCatchUpPanes{session: "test"}, context.Background()
	pane, agent, err := panes.StatusPane(ctx, "sample")
	if err != nil || pane != ids["sample"] || agent {
		t.Fatalf("status pane: %q %v %v", pane, agent, err)
	}
	if _, agent, err := panes.StatusPane(ctx, "taken"); err != nil || !agent {
		t.Fatalf("an agent in the status pane was not reported: %v %v", agent, err)
	}
	for _, collection := range []string{"plain", "missing"} {
		if pane, _, err := panes.StatusPane(ctx, collection); err != nil || pane != "" {
			t.Fatalf("%s has no status pane: %q %v", collection, pane, err)
		}
	}
	if err := panes.Interrupt(ctx, pane); err != nil {
		t.Fatal(err)
	}
	if argv, err := panes.Foreground(ctx, pane); err != nil || !slices.Equal(argv, []string{"-zsh"}) {
		t.Fatalf("interrupted status pane is not back at its shell: %q %v", argv, err)
	}
	if err := panes.Run(ctx, pane, "cd '/x' && wtc status --tui"); err != nil {
		t.Fatal(err)
	}
	block := rexTestRead(t).Blocks[pane]
	if !slices.Equal(block.Keys, []string{"ctrl+c"}) || block.Ran != "cd '/x' && wtc status --tui" {
		t.Fatalf("status pane was not interrupted and restarted: %+v", block)
	}
	t.Setenv("WTC_TEST_REX_DOWN", "1")
	if _, _, err := panes.StatusPane(ctx, "sample"); err == nil || !strings.Contains(err.Error(), "no pane control attempted") {
		t.Fatalf("an unreachable server was not a failed lookup: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	t.Setenv("WTC_TEST_REX_DOWN", "")
	if _, err := panes.Foreground(cancelled, pane); err == nil {
		t.Fatal("a call outlived catch-up's deadline")
	}
}

func TestCatchUpAndProcsFollowTheMultiplexerSetting(t *testing.T) {
	c, _, bin, _, _ := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("HARNESS_HERDR_SESSION", "test")
	t.Setenv("REX_BLOCK", "")
	t.Setenv("WTC_MULTIPLEXER", "herdr")
	if panes, err := catchUpPanes(c); err != nil || panes != nil {
		t.Fatalf("herdr catch-up must keep its own panes: %#v %v", panes, err)
	}
	t.Setenv("WTC_MULTIPLEXER", "zellij")
	if _, err := catchUpPanes(c); err == nil {
		t.Fatal("an unknown multiplexer was accepted")
	}
	t.Setenv("WTC_MULTIPLEXER", "rex")
	if panes, err := catchUpPanes(c); err != nil || panes != (rexCatchUpPanes{session: "test"}) {
		t.Fatalf("rex catch-up: %#v %v", panes, err)
	}

	shell := exec.Command("sleep", "30")
	other := exec.Command("sleep", "31")
	for _, process := range []*exec.Cmd{shell, other} {
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = process.Process.Kill(); _ = process.Wait() })
	}
	rexTestAgents(t, map[string]rexTestBlock{"sample": {Label: "agent", Fg: "-zsh", ChildPID: shell.Process.Pid}})
	if _, pane, err := newTerminalHost("rex", "elsewhere").CreateWorkspace("sample", t.TempDir(), nil); err != nil {
		t.Fatal(err)
	} else {
		state := rexTestRead(t)
		block := state.Blocks[pane]
		block.ChildPID = other.Process.Pid
		state.Blocks[pane] = block
		rexTestWrite(t, state)
	}
	processes, err := statusProcesses(c)
	if err != nil {
		t.Fatal(err)
	}
	pids := []int{}
	for _, process := range processes {
		pids = append(pids, process.PID)
	}
	if !slices.Equal(pids, []int{shell.Process.Pid}) {
		t.Fatalf("procs did not list exactly the collection panes' processes: %+v", processes)
	}
	t.Setenv("WTC_TEST_REX_DOWN", "1")
	if processes, err := statusProcesses(c); err != nil || len(processes) != 0 {
		t.Fatalf("without a Rex server there are no pane processes: %+v %v", processes, err)
	}
}

func TestRexSkipsAPaneThatClosedWhileListed(t *testing.T) {
	rexTestSetup(t, t.TempDir())
	host := newTerminalHost("rex", "test")
	ids := rexTestAgents(t, map[string]rexTestBlock{"sample": {Label: "agent", Fg: "claude", Status: "working", ChildPID: 4242}})
	for _, label := range []string{"status", "shell"} {
		pane, err := host.Split(ids["sample"], "right", "0.5", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		state := rexTestRead(t)
		block := state.Blocks[pane]
		block.Label, block.Gone = label, true
		state.Blocks[pane] = block
		rexTestWrite(t, state)
	}
	workspace, err := host.(*rexHost).workspace("sample")
	if err != nil {
		t.Fatal(err)
	}
	if panes, err := host.Panes(workspace); err != nil || len(panes) != 1 || panes[0].ID != ids["sample"] {
		t.Fatalf("panes: %+v %v", panes, err)
	}
	panes, ctx := rexCatchUpPanes{session: "test"}, context.Background()
	if busy, err := panes.AgentBusy("sample"); err != nil || busy != "working" {
		t.Fatalf("busy: %q %v", busy, err)
	}
	if pane, _, err := panes.StatusPane(ctx, "sample"); err != nil || pane != "" {
		t.Fatalf("a closed status pane: %q %v", pane, err)
	}
	if shells, err := host.(*rexHost).paneShells(); err != nil || len(shells) != 1 || !shells[4242] {
		t.Fatalf("shells: %v %v", shells, err)
	}
	t.Setenv("WTC_TEST_REX_BROKEN", "1")
	if _, err := panes.AgentBusy("sample"); err == nil {
		t.Fatal("a failed lookup was skipped like a closed pane")
	}
	if _, err := host.(*rexHost).paneShells(); err == nil {
		t.Fatal("a failed lookup was skipped like a closed pane")
	}
}

func TestStatusNextAsksTheCollectionsAgentInItsMultiplexer(t *testing.T) {
	c, _, bin, _, _ := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("HARNESS_HERDR_SESSION", "test")
	t.Setenv("REX_BLOCK", "")
	t.Setenv("WTC_MULTIPLEXER", "rex")
	busy := statusNextDefaultRunner().busy
	ids := rexTestAgents(t, map[string]rexTestBlock{"sample": {Label: "agent", Fg: "claude", Status: "working"}})
	for status, want := range map[string]string{"working": "working", "blocked": "blocked", "": "unknown", "idle": "", "done": ""} {
		state := rexTestRead(t)
		block := state.Blocks[ids["sample"]]
		block.Status = status
		state.Blocks[ids["sample"]] = block
		rexTestWrite(t, state)
		if got, err := busy(c); err != nil || got != want {
			t.Fatalf("agent %q: got %q, %v; want %q", status, got, err, want)
		}
	}
	t.Setenv("WTC_TEST_REX_BROKEN", "1")
	if got, err := busy(c); err == nil {
		t.Fatalf("a failed agent lookup let the next action run: %q", got)
	}
}

func TestStatusNextPastesThePromptIntoTheRexAgent(t *testing.T) {
	c, _, bin, _, _ := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("HARNESS_HERDR_SESSION", "test")
	t.Setenv("REX_BLOCK", "")
	t.Setenv("WTC_MULTIPLEXER", "rex")
	ids := rexTestAgents(t, map[string]rexTestBlock{"sample": {Label: "agent", Fg: "claude", Status: "idle"}})
	pane := ids["sample"]
	repo := taba.StatusRepo{Collection: "sample", Dir: "api", Next: &next.Step{Step: "address-review", By: next.ByAgent, Key: "k"}}
	prompt, err := prompts.Render(c.Prompts(), "launch.first-agent-review", map[string]string{"start": "Fix the build"})
	if err != nil {
		t.Fatal(err)
	}
	sent := statusNextPrompt(c, repo, prompt, statusNextDefaultRunner()).(statusNextDoneMsg)
	if sent.err != nil || !strings.HasPrefix(sent.text, "Sent to sample / claude ("+pane+")") {
		t.Fatalf("prompt was not sent: %+v", sent)
	}
	var paste, enter int
	for i, line := range strings.Split(strings.TrimSpace(rexTestCalls(t)), "\n") {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatal(err)
		}
		switch {
		case len(args) == 6 && args[0] == "api" && args[4] == "block.event":
			var request struct {
				BlockID string `json:"block_id"`
				Event   struct {
					Type    string            `json:"type"`
					Payload map[string]string `json:"payload"`
				} `json:"event"`
			}
			if err := json.Unmarshal([]byte(args[5]), &request); err != nil {
				t.Fatal(err)
			}
			if args[2] != "-s" || args[3] == "" || request.BlockID != pane || request.Event.Type != "paste" || request.Event.Payload["text"] != prompt.String() {
				t.Fatalf("wrong paste call: %q", args)
			}
			paste = i + 1
		case slices.Equal(args, []string{"send-key", "-b", pane, "enter"}):
			enter = i + 1
		}
	}
	if paste == 0 || enter <= paste {
		t.Fatalf("prompt was not pasted and then entered:\n%s", rexTestCalls(t))
	}
	t.Setenv("WTC_TEST_REX_BROKEN_EVENT", "1")
	failed := statusNextPrompt(c, repo, prompt, statusNextDefaultRunner()).(statusNextDoneMsg)
	if failed.err == nil || !strings.HasPrefix(failed.text, "Could not send to sample / claude") {
		t.Fatalf("a failed paste was reported as sent: %+v", failed)
	}
}

// rexTestBusyCollection adds a collection "busy" beside the open-test
// fixture whose Rex agent is working, so that a sweep has one to leave alone.
func rexTestBusyCollection(t *testing.T) (initiator string) {
	t.Helper()
	_, root, bin, _, collection := openTestFixture(t)
	rexTestSetup(t, bin)
	busy := filepath.Join(root, "busy")
	if out, err := exec.Command("cp", "-R", collection, busy).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(busy, ".env.collection"), []byte("WTC_COLLECTION='busy'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture"}} {
		if out, err := exec.Command("git", append([]string{"-C", filepath.Join(busy, "harness")}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	t.Setenv("HARNESS_HERDR_SESSION", "test")
	t.Setenv("REX_BLOCK", "")
	t.Setenv("WTC_MULTIPLEXER", "rex")
	t.Setenv("WTC_HARNESS_REPO", "example")
	rexTestAgents(t, map[string]rexTestBlock{"busy": {Label: "agent", Fg: "claude", Status: "working"}})
	return collection
}

func TestCatchUpAndRolloutLeaveAWorkingRexAgentAlone(t *testing.T) {
	for name, args := range map[string][]string{
		"catch-up": {"catch-up", "busy", "--repos", "harness", "--idle-only", "--dry-run"},
		"rollout":  {"upgrade", "--rollout", "--dry-run"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(rexTestBusyCollection(t))
			asJSON := true
			root := &cobra.Command{Use: "wtc", SilenceUsage: true, SilenceErrors: true}
			addCatchUpCommand(root, &asJSON)
			addUpgradeCommand(root, &asJSON)
			root.SetArgs(args)
			out, err := os.CreateTemp(t.TempDir(), "report")
			if err != nil {
				t.Fatal(err)
			}
			stdout := os.Stdout
			os.Stdout = out
			runErr := root.Execute()
			os.Stdout = stdout
			data, err := os.ReadFile(out.Name())
			if err != nil {
				t.Fatal(err)
			}
			var report taba.CatchUpReport
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatalf("%v (%v): %s", err, runErr, data)
			}
			for _, row := range report.Outcomes {
				if row.Kind == "repo" && row.Collection == "busy" {
					if row.Outcome != "needs-owner" || !strings.HasPrefix(row.Reason, "agent working") {
						t.Fatalf("the working Rex agent's collection was not left alone: %+v", row)
					}
					return
				}
			}
			t.Fatalf("the sweep did not consider the busy collection (%v): %s", runErr, data)
		})
	}
}

func TestBrowseAsksRexWhetherItsPaneIsAnAgent(t *testing.T) {
	c, _, bin, _, _ := openTestFixture(t)
	rexTestSetup(t, bin)
	t.Setenv("HARNESS_HERDR_SESSION", "test")
	t.Setenv("WTC_MULTIPLEXER", "rex")
	ids := rexTestAgents(t, map[string]rexTestBlock{
		"agent": {Label: "agent", Fg: "claude"},
		"shell": {Label: "shell", Fg: "-zsh"},
	})
	for collection, want := range map[string]bool{"agent": true, "shell": false} {
		t.Setenv("REX_BLOCK", ids[collection])
		if got, err := browseCallerIsAgent(c); err != nil || got != want {
			t.Fatalf("%s pane: got %v, %v; want %v", collection, got, err, want)
		}
	}
	t.Setenv("WTC_TEST_REX_BROKEN", "1")
	if got, err := browseCallerIsAgent(c); err == nil {
		t.Fatalf("a failed process lookup was not an error: %v", got)
	}
}
