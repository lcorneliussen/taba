package main

import (
	"fmt"
	"io"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

// setupCheck is doctor's row for drift between this collection's setup and
// what add-repo, new or catch-up would produce. It is not a required check.
func setupCheck(c *taba.Context) (map[string]any, taba.SetupDrift) {
	drift := c.SetupDrift()
	detail := "matches what add-repo and new produce"
	if n := len(drift.Findings); n > 0 {
		detail = fmt.Sprintf("%d setup findings; see below", n)
	}
	if len(drift.Unchecked) > 0 {
		detail += fmt.Sprintf(" (%d parts not checked)", len(drift.Unchecked))
	}
	return map[string]any{"name": "setup", "ok": len(drift.Findings) == 0, "detail": detail, "drift": drift}, drift
}

func printSetupSection(w io.Writer, drift taba.SetupDrift) {
	if len(drift.Findings) == 0 && len(drift.Unchecked) == 0 {
		return
	}
	fmt.Fprintln(w, "\nSetup drift")
	for _, finding := range drift.Findings {
		fmt.Fprintln(w, "  "+finding)
	}
	for _, part := range drift.Unchecked {
		fmt.Fprintln(w, "  not checked: "+part)
	}
	if len(drift.Findings) > 0 {
		fmt.Fprintln(w, branding.Text("  fix: {{command}} secrets link; {{command}} skills render (also refreshes .env.toolchain); {{command}} mcp render; rerun an init hook that did not complete in its worktree (mise run harness:init or .harness/init.sh)"))
	}
}
