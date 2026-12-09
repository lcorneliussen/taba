package main

import (
	"fmt"
	"io"

	"taba.sh/taba/internal/taba"
)

var observeGlobalPin = func(c *taba.Context) taba.GlobalPinReport { return c.GlobalPin() }

func globalPinCheck(r taba.GlobalPinReport) map[string]any {
	return map[string]any{"name": "global-pin", "ok": r.State == taba.GlobalPinOK, "state": r.State, "detail": r.Detail, "global_pin": r}
}

func printGlobalPinSection(w io.Writer, r taba.GlobalPinReport) {
	if len(r.Findings) == 0 {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Global taba selection (read-only; doctor never changes it):")
	for _, f := range r.Findings {
		fmt.Fprintf(w, "  %s\n", f.Text)
		if f.Fix != "" {
			fmt.Fprintf(w, "    fix: %s\n", f.Fix)
		}
	}
}
