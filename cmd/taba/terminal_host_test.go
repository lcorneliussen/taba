package main

import (
	"encoding/json"
	"testing"
)

// herdr reports a new tab's pane as root_pane; the other fields are fallbacks.
func TestHerdrCreateTabReadsTheNewTabsPane(t *testing.T) {
	for reply, want := range map[string]string{
		`{"root_pane":{"pane_id":"root"},"pane_id":"flat"}`: "root",
		`{"pane":{"pane_id":"nested"}}`:                     "nested",
		`{"pane_id":"flat"}`:                                "flat",
		`{"panes":[{"pane_id":"first"}]}`:                   "first",
	} {
		host := &herdrHost{session: "s", call: func(_ string, args ...string) (openHerdrResponse, error) {
			var result openHerdrResponse
			err := json.Unmarshal([]byte(`{"result":`+reply+`}`), &result)
			return result, err
		}}
		if got, err := host.CreateTab("ws", "/tmp", "tools", nil); err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", reply, got, err, want)
		}
	}
}
