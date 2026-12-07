package taba

import (
	"strings"
	"testing"
)

// A tunnel intended on counts as blocked in the repo summary when dekit
// reports it blocked, and keeps the diagnosis that names its dependency;
// one that is genuinely not running still counts as missing (#654).
func TestRuntimeSummaryStateBlockedIntendedTunnel(t *testing.T) {
	tunnel := func(state string) RuntimeItem {
		return RuntimeItem{Path: "widget/web/tunnel", Kind: "endpoint", State: state, TunnelIntent: "on"}
	}
	items := []RuntimeItem{tunnel("blocked"), tunnel("idle"), tunnel("exited"), tunnel("absent"), tunnel("missing"), tunnel("ready")}
	items[0].Reason = "blocked by deps: widget/web/auth"
	runtimeTunnelLifecycle(items)
	want := []string{"blocked", "tunnel missing", "tunnel missing", "tunnel missing", "tunnel missing", "ready"}
	for i, item := range items {
		if got := runtimeSummaryState(item); got != want[i] {
			t.Errorf("%s intended tunnel: summary %q, want %q", item.State, got, want[i])
		}
	}
	d := runtimeDiagnosis(items[0])
	if d == nil || d.Cause != DiagnosisBlocked || !strings.Contains(d.Detail, "blocked by deps: widget/web/auth") {
		t.Fatalf("blocked diagnosis: %+v", d)
	}
	// A stale choice still says so first, as in the services table.
	stale := []RuntimeItem{tunnel("blocked")}
	stale[0].TunnelIntent = "stale"
	runtimeTunnelLifecycle(stale)
	if got := runtimeSummaryState(stale[0]); got != "choice stale" {
		t.Errorf("stale blocked tunnel: summary %q", got)
	}
}
