package main

import (
	"bytes"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

func TestPrintVersionSelectionNamesSourceAndNextAction(t *testing.T) {
	var out bytes.Buffer
	printVersionSelection(&out, taba.VersionSelection{
		Authority: taba.VersionSource{File: "harness/.taba-version", Version: "0.1.61", State: "current"},
		Requires:  ">=0.1.61,<0.2",
		Generated: taba.VersionSource{File: "mise.toml", Version: "0.1.54", State: "stale"},
		Selected:  "0.1.54", SelectedBy: "mise.toml",
		Installed: []string{"0.1.50", "0.1.52", "0.1.54", "0.1.60", "0.1.61"},
		Running:   "0.1.54",
		Notices:   []taba.VersionNotice{{Kind: taba.VersionGeneratedStale, Text: "mise.toml selects 0.1.54, the harness pins 0.1.61", Next: "taba env setup"}},
	})
	for _, want := range []string{
		"pin:        harness/.taba-version 0.1.61\n",
		"collection: mise.toml 0.1.54 (stale)\n",
		"selected:   0.1.54 by mise.toml\n",
		"installed:  0.1.52, 0.1.54, 0.1.60, 0.1.61 (and 1 older)\n",
		"running:    0.1.54\n",
		"generated_stale: mise.toml selects 0.1.54, the harness pins 0.1.61\n  next: taba env setup\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("%q missing from:\n%s", want, out.String())
		}
	}
}
