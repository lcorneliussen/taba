package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/taba"
)

func addEnvVersionCommand(envCmd *cobra.Command, asJSON *bool, cwd func() (*taba.Context, error)) {
	envCmd.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Explain which CLI release this collection selects and runs",
		Long: "Report the harness pin (the one selector you maintain), legacy pin files, the compatibility\n" +
			"range, the generated collection mise.toml, collection-local overrides, the global mise\n" +
			"default, installed releases, a dev build and the running CLI, with the next action for\n" +
			"each mismatch. Reads local files only; writes, fetches and installs nothing.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := cwd()
			if err != nil {
				return err
			}
			s := c.VersionSelection()
			if *asJSON {
				return emit(envelope{OK: true, Data: s, Summary: versionSelectionSummary(s)}, true)
			}
			printVersionSelection(os.Stdout, s)
			return nil
		},
	})
}

func versionSelectionSummary(s taba.VersionSelection) string {
	if drift := s.Drift(); len(drift) > 0 {
		return drift[0].Text
	}
	if len(s.Notices) > 0 {
		return s.Notices[0].Text
	}
	return fmt.Sprintf("running %s, selected by %s", s.Running, s.SelectedBy)
}

func collectionVersionCheck(s taba.VersionSelection) map[string]any {
	drift, detail := s.Drift(), versionSelectionSummary(s)
	if len(drift) > 0 && drift[0].Kind == taba.VersionConfigUnreadable {
		detail += " → " + drift[0].Next
	}
	return map[string]any{"name": "version", "ok": len(drift) == 0, "detail": detail}
}

func versionValue(src taba.VersionSource) string {
	switch {
	case src.Version != "" && src.State != "" && src.State != "current":
		return src.Version + " (" + src.State + ")"
	case src.Version != "":
		return src.Version
	case src.State != "":
		return src.State
	}
	return "-"
}

func printVersionSelection(w io.Writer, s taba.VersionSelection) {
	fmt.Fprintf(w, "pin:        %s %s\n", s.Authority.File, versionValue(s.Authority))
	for _, legacy := range s.Legacy {
		fmt.Fprintf(w, "legacy:     %s %s\n", legacy.File, versionValue(legacy))
	}
	if s.Requires != "" {
		fmt.Fprintf(w, "requires:   %s\n", s.Requires)
	}
	if s.Generated.File != "" {
		fmt.Fprintf(w, "collection: %s %s\n", s.Generated.File, versionValue(s.Generated))
	}
	for _, o := range s.Overrides {
		fmt.Fprintf(w, "override:   %s %s\n", o.File, o.Version)
	}
	if s.Inherited != nil {
		fmt.Fprintf(w, "inherited:  %s %s\n", s.Inherited.File, s.Inherited.Version)
	}
	if s.Global != nil {
		fmt.Fprintf(w, "global:     %s %s\n", s.Global.File, s.Global.Version)
	}
	if s.Selected != "" {
		fmt.Fprintf(w, "selected:   %s by %s\n", s.Selected, s.SelectedBy)
	} else {
		fmt.Fprintln(w, "selected:   nothing; PATH decides")
	}
	if installed := s.Installed; len(installed) > 0 {
		more := ""
		if len(installed) > 4 {
			more = fmt.Sprintf(" (and %d older)", len(installed)-4)
			installed = installed[len(installed)-4:]
		}
		fmt.Fprintf(w, "installed:  %s%s\n", strings.Join(installed, ", "), more)
	}
	if s.DevBuild != "" {
		fmt.Fprintf(w, "dev build:  %s\n", s.DevBuild)
	}
	running := s.Running
	if s.RunningPath != "" {
		running += " (" + s.RunningPath + ")"
	}
	fmt.Fprintf(w, "running:    %s\n", running)
	for _, n := range s.Notices {
		fmt.Fprintf(w, "\n%s: %s\n", n.Kind, n.Text)
		if n.Next != "" {
			fmt.Fprintf(w, "  next: %s\n", n.Next)
		}
	}
}
