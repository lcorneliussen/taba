package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestOpenReportsAStuckAgentAsBlocked(t *testing.T) {
	stuck := map[string]any{"name": "test--sample", "agent": "claude", "pane_id": "p1", "agent_status": "blocked"}
	elsewhere := map[string]any{"name": "test--sample", "agent": "claude", "pane_id": "p9", "agent_status": "blocked"}
	working := map[string]any{"name": "test--sample", "agent": "claude", "pane_id": "p1", "agent_status": "working"}
	idle := map[string]any{"name": "test--sample", "agent": "claude", "pane_id": "p1", "agent_status": "idle"}
	for _, tc := range []struct {
		name   string
		agents map[string]any
		pane   map[string]any
		want   string
		action string
		starts int
	}{
		{name: "registered on the pane", agents: map[string]any{"p1": stuck, "test--sample": stuck}, want: "blocked (claude)", action: "agent blocked (claude); not started"},
		{name: "name held elsewhere", agents: map[string]any{"test--sample": elsewhere}, want: "blocked (claude) in pane p9", action: "agent blocked (claude) in pane p9; not started"},
		{name: "pane reports blocked", pane: map[string]any{"agent": "claude", "agent_status": "blocked"}, want: "blocked (claude)", action: "agent blocked (claude); not started"},
		{name: "registered and working", agents: map[string]any{"p1": working}, want: "claude working", action: "agent live (claude working)"},
		{name: "idle registration", agents: map[string]any{"p1": idle}, want: "empty", starts: 1},
		{name: "nothing registered", want: "empty", starts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, _, log, _ := openTestFixture(t)
			agent := map[string]any{"pane_id": "p1", "tab_id": "t1", "label": "agent"}
			for k, v := range tc.pane {
				agent[k] = v
			}
			state := map[string]any{
				"created": true,
				"panes":   []any{agent, map[string]any{"pane_id": "p2", "tab_id": "t1", "label": "status", "x": 0, "y": 1}},
				"tabs":    []any{map[string]any{"tab_id": "t1", "label": "main"}},
				"agents":  tc.agents,
			}
			raw, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(os.Getenv("OPEN_TEST_STATE"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			listed := openCollection(c, "sample", openOptions{Session: "test", List: true}, "narrow", true, true)
			if !strings.Contains(strings.Join(listed.Actions, "\n"), "agent: "+tc.want+"\n") {
				t.Fatalf("list = %+v, want agent: %s", listed, tc.want)
			}
			opened := openCollection(c, "sample", openOptions{Session: "test", NoBrowse: true, NoStatus: true, NoFirstPrompt: true}, "narrow", true, true)
			calls, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(calls), "agent start "); n != tc.starts {
				t.Fatalf("started %d times, want %d: %+v\n%s", n, tc.starts, opened, calls)
			}
			if tc.starts == 0 && (opened.Error != "" || !strings.Contains(strings.Join(opened.Actions, " "), tc.action)) {
				t.Fatalf("open did not leave the blocked agent: %+v", opened)
			}
		})
	}
}
