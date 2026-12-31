package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

type openOptions struct {
	All, List, DryRun, Focus, Full, Trim                        bool
	NoAgent, NoBrowse, NoStatus, NoFirstPrompt, NoRemoteControl bool
	Session, Agent, AgentArgs                                   string
	Multiplexer                                                 string // "" is herdr
	Runtime                                                     string
	AgentArgsSet                                                bool
	Layout                                                      string
	LayoutSet                                                   bool
	Add                                                         []string
	Tools                                                       []string // tool panes this open adds when missing
	Progress                                                    func(string)
	Bootstrap                                                   string
}

var openStartProgress = func(step string, machine bool) (func(string), func()) {
	p := startProgress(step, machine)
	return p.Step, p.Stop
}

func (opt openOptions) step(step string) {
	if opt.Progress != nil {
		opt.Progress(step)
	}
}

type openItem struct {
	Collection string   `json:"collection"`
	Workspace  string   `json:"workspace,omitempty"`
	Layout     string   `json:"layout,omitempty"`
	Actions    []string `json:"actions"`
	Error      string   `json:"error,omitempty"`
	Bootstrap  string   `json:"-"`
}

func addOpenCommand(root *cobra.Command, asJSON *bool) {
	var opt openOptions
	cmd := &cobra.Command{Use: "open [collection ...]", Short: "Open or repair collection workspaces in herdr or Rex", Args: cobra.ArbitraryArgs,
		Long: branding.Text(`Open or repair the workspace of this collection, or of the named ones. At a
project root, which is no collection, name a member:

  {{command}} open one --dry-run

In a project, only its members can be named. A name that is not one stops the
command before anything is opened.`)}
	cmd.Flags().BoolVar(&opt.All, "all", false, "Open every collection in this workspace")
	cmd.Flags().BoolVar(&opt.List, "list", false, "Report workspace and pane state without changing it")
	cmd.Flags().BoolVar(&opt.DryRun, "dry-run", false, "Show needed changes without making them")
	cmd.Flags().StringVar(&opt.Session, "session", "", "Herdr session (in Rex: the label prefix of the collection sessions)")
	cmd.Flags().StringVar(&opt.Agent, "agent", "", "Agent kind to start (default: claude)")
	cmd.Flags().StringVar(&opt.AgentArgs, "agent-args", "", "Arguments passed to the agent, replacing defaults")
	cmd.Flags().BoolVar(&opt.NoRemoteControl, "no-remote-control", false, "Do not enable Claude Remote Control")
	cmd.Flags().BoolVar(&opt.NoAgent, "no-agent", false, "Leave the agent pane at a shell prompt")
	cmd.Flags().BoolVar(&opt.NoFirstPrompt, "no-first-prompt", false, "Do not submit the first prompt for a fresh collection")
	cmd.Flags().BoolVar(&opt.NoBrowse, "no-browse", false, "Leave the browse pane at a shell prompt")
	cmd.Flags().BoolVar(&opt.NoStatus, "no-status", false, "Leave the status pane at a shell prompt")
	cmd.Flags().BoolVar(&opt.Focus, "focus", false, "Focus the last opened workspace")
	cmd.Flags().Bool("narrow", false, "Use two stacked tabs")
	cmd.Flags().Bool("wide", false, "Use two stacked columns")
	cmd.Flags().BoolVar(&opt.Full, "full", false, "Also open the browse and shell panes (default: WTC_PANES)")
	cmd.Flags().StringSliceVar(&opt.Add, "add", nil, "Add a tool pane to the workspace: browse, shell or review (repeatable)")
	cmd.Flags().BoolVar(&opt.Trim, "trim", false, "Close idle browse, shell and review panes; never agent or status")
	cmd.Flags().StringVar(&opt.Runtime, "runtime", "", "Open in this runtime (herdr or rex) and record it for the collection")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if opt.All && len(args) != 0 {
			return errors.New("--all cannot be combined with collection names")
		}
		for _, kind := range opt.Add {
			switch kind {
			case "browse", "shell", "review":
			default:
				return fmt.Errorf("--add %q: expected browse, shell or review", kind)
			}
		}
		if opt.Trim {
			for _, name := range []string{"add", "full", "list", "narrow", "wide", "focus"} {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--trim cannot be combined with --%s", name)
				}
			}
		}
		narrow, _ := cmd.Flags().GetBool("narrow")
		wide, _ := cmd.Flags().GetBool("wide")
		if narrow && wide {
			return errors.New("choose --narrow or --wide")
		}
		if narrow {
			opt.Layout, opt.LayoutSet = "narrow", true
		}
		if wide {
			opt.Layout, opt.LayoutSet = "wide", true
		}
		opt.AgentArgsSet = cmd.Flags().Changed("agent-args")
		opt.Tools = openWantedTools(opt.Full, opt.Add)
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		c, err := taba.DiscoverSelection(context.Background(), cwd, taba.SelectionRequest{Command: "open", Names: args, All: opt.All, NamesOnly: true, Example: "--dry-run"})
		if err != nil {
			return err
		}
		if !cmd.Flags().Changed("full") && statusSetting(c, "WTC_PANES") == "full" {
			opt.Tools = openWantedTools(true, opt.Add)
		}
		if opt.Trim && opt.Runtime != "" {
			return errors.New("--trim works where each collection is open; drop --runtime")
		}
		names, err := openSelectedCollections(c, opt.All, args)
		if err != nil {
			return err
		}
		doing := "opening "
		switch {
		case opt.List, opt.DryRun:
			doing = "reading "
		case opt.Trim:
			doing = "trimming "
		}
		progress, stopProgress := openStartProgress(doing+strings.Join(names, ", "), *asJSON)
		defer stopProgress()
		opt.Progress = progress
		groups, refused, err := openRuntimeGroups(c, names, opt.Runtime, opt.Session)
		if err != nil {
			return err
		}
		focus := ""
		if len(names) > 0 {
			focus = names[len(names)-1]
		}
		items := refused
		failures := len(refused)
		var attach []string
		var notes []string
		for _, group := range groups {
			run := opt
			run.Multiplexer = group.kind
			got, failed, hint, note, err := openRunGroup(c, group.names, focus, run, cmd, asJSON)
			if err != nil {
				for _, name := range group.names {
					items = append(items, openItem{Collection: name, Actions: []string{}, Error: err.Error()})
				}
				failures += len(group.names)
				continue
			}
			if !opt.List && !opt.DryRun && !opt.Trim {
				for i := range got {
					if recordOpenedItem(filepath.Join(c.Workspace, got[i].Collection), group.kind, &got[i]) {
						failures++
					}
				}
			}
			items = append(items, got...)
			failures += failed
			if hint != "" {
				attach = append(attach, hint)
			}
			notes = append(notes, note...)
		}
		stopProgress()
		verb, failed := "", "could not be opened"
		if opt.Trim {
			verb, failed = " trimmed", "could not be trimmed"
		}
		if *asJSON {
			summary := fmt.Sprintf("%d collection(s)%s, %d failed", len(items), verb, failures)
			for _, note := range notes {
				summary += "; " + note
			}
			if err := emit(envelope{OK: failures == 0, Data: items, Summary: summary}, true); err != nil {
				return err
			}
		} else {
			for _, note := range notes {
				fmt.Println(note)
			}
			for _, item := range items {
				fmt.Printf("==> %s: %s — %s\n", item.Collection, item.Workspace, strings.Join(item.Actions, ", "))
				if item.Error != "" {
					fmt.Fprintln(os.Stderr, "error:", item.Error)
				}
			}
			for _, hint := range attach {
				fmt.Printf("attach: %s\n", hint)
			}
		}
		if failures != 0 {
			return fmt.Errorf("%d collection(s) %s", failures, failed)
		}
		return nil
	}
	root.AddCommand(cmd)
}

// openWantedTools lists the tool panes an open adds: none by default, so a
// workspace holds only agent and status until a pane is asked for.
func openWantedTools(full bool, add []string) []string {
	var tools []string
	for _, kind := range []string{"browse", "shell", "review"} {
		wanted := full && kind != "review"
		for _, requested := range add {
			wanted = wanted || requested == kind
		}
		if wanted {
			tools = append(tools, kind)
		}
	}
	return tools
}

func openSelectedCollections(c *taba.Context, all bool, args []string) ([]string, error) {
	if !all && len(args) == 0 {
		return []string{filepath.Base(c.Collection)}, nil
	}
	if all || len(args) != 1 || args[0] != filepath.Base(c.Collection) {
		if err := c.RequireWorkspace("open of other collections"); err != nil {
			return nil, err
		}
	}
	if !all {
		for _, name := range args {
			if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
				return nil, fmt.Errorf("invalid collection name %q", name)
			}
		}
		if err := c.CheckSelection(context.Background(), args); err != nil {
			return nil, err
		}
		return args, nil
	}
	entries, err := os.ReadDir(c.Workspace)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if _, err := os.Stat(filepath.Join(c.Workspace, entry.Name(), "harness")); err == nil && !taba.RetiredFolder(filepath.Join(c.Workspace, entry.Name())) {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("no collections found under %s", c.Workspace)
	}
	return names, nil
}

func openSession(c *taba.Context, requested string) string {
	if requested != "" {
		return requested
	}
	if configured := statusSetting(c, "HARNESS_HERDR_SESSION"); configured != "" {
		return configured
	}
	if c.Config.Herdr.Session != "" {
		return c.Config.Herdr.Session
	}
	return strings.TrimSuffix(strings.TrimSuffix(filepath.Base(c.Workspace), "-harness"), "-wtc")
}

func openDesiredLayout(c *taba.Context, opt openOptions, running bool) string {
	if opt.LayoutSet {
		return opt.Layout
	}
	if preference := statusSetting(c, "WTC_LAYOUT"); preference == "wide" || preference == "narrow" {
		return preference
	}
	if running {
		if width := openHostFor(opt).SessionWidth(); width > 0 {
			at, err := strconv.Atoi(statusSetting(c, "WTC_LAYOUT_NARROW_AT"))
			if err != nil || at <= 0 {
				at = 140
			}
			if width < at {
				return "narrow"
			}
		}
	}
	return "wide"
}
