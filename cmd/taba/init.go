package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

// initInteractive reports whether init may ask: a terminal on both ends.
// Tests replace it, and initInput, to answer the questions.
var initInteractive = func() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stderr.Fd())
}

var initInput io.Reader = os.Stdin

type initFlags struct {
	local, adopt, promote bool
	remote                string
	collection, ref       string
	yes, dryRun           bool
}

func addInitCommand(root *cobra.Command, asJSON *bool) {
	root.AddCommand(initCommand("init [directory]", asJSON))
}

// initCommand is the guided setup that both init and project init run: the
// same detection, options, plan and confirmation.
func initCommand(use string, asJSON *bool) *cobra.Command {
	var f initFlags
	cmd := &cobra.Command{
		Use:   use,
		Short: "Set up a project here: detect the folder and offer what fits",
		Long: branding.Text(`Work out where this runs, explain what was found and offer what fits there:

  empty folder               --local: an ad-hoc project in this folder, with its
                             own registry, .bare/ owners and any number of
                             collections; no project repository, remote or
                             publishing needed (the default)
                             --remote <url>: set up from an existing project
                             repository, with a first collection
  Git checkout               --adopt: adopt it in place, keeping local work (#569)
  ad-hoc collection          --promote: promote it to a project (#152)
  project root or collection nothing to initialize; shows the next commands
  anything else              explains and refuses; nothing is guessed or moved

A folder holding only a version-manager file such as the mise.toml that
mise use writes, or Finder's .DS_Store, counts as empty. The file is kept, and the {{command}} release
it selects is reused rather than pinned a second time. Any other file is
named in the refusal.

Every choice shows its plan, what gets created, moved or cloned, and asks
before writing. Without a terminal, give the choice as a flag and --yes to
apply, or --dry-run to only show the plan; with no choice flag init lists
the options and exits non-zero. It never prompts or picks for you there.

{{command}} init and {{command}} project init are the same command. One
standalone collection, what {{command}} init used to make, is
{{command}} new --standalone.`),
		Example: branding.Text(`  {{command}} init
  {{command}} init --local --yes
  {{command}} init --remote git@example.com:example-org/project.git --dry-run
  {{command}} project init ~/Code/example --remote https://example.com/example-org/project.git --yes`),
		Args: cobra.MaximumNArgs(1),
	}
	cmd.Flags().BoolVar(&f.local, "local", false, "Empty folder: make an ad-hoc project here, without a project repository")
	cmd.Flags().StringVar(&f.remote, "remote", "", "Empty folder: set up from this existing project repository")
	cmd.Flags().BoolVar(&f.adopt, "adopt", false, "Git checkout: adopt it in place, keeping local work (plan only in this version, #569)")
	cmd.Flags().BoolVar(&f.promote, "promote", false, "Ad-hoc collection: promote it to a project (plan only in this version, #152)")
	cmd.Flags().StringVar(&f.collection, "collection", "", "With --remote or --adopt: name of the first collection (default main)")
	cmd.Flags().StringVar(&f.ref, "ref", "", "With --remote: start the first collection's project repository at this ref, such as origin/main (default: the ref its registry declares)")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "Apply the plan without asking")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "Show the plan and change nothing")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := refuseUnderGateway("init"); err != nil {
			return err
		}
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		if len(args) == 1 {
			dir = args[0]
		}
		return runInit(dir, f, *asJSON)
	}
	return cmd
}

func (f initFlags) choice() (taba.InitChoice, error) {
	var chosen []taba.InitChoice
	if f.local {
		chosen = append(chosen, taba.InitLocal)
	}
	if f.remote != "" {
		chosen = append(chosen, taba.InitRemote)
	}
	if f.adopt {
		chosen = append(chosen, taba.InitAdopt)
	}
	if f.promote {
		chosen = append(chosen, taba.InitPromote)
	}
	if len(chosen) > 1 {
		return "", errors.New("choose one of --local, --remote, --adopt and --promote")
	}
	choice := taba.InitChoice("")
	if len(chosen) == 1 {
		choice = chosen[0]
	}
	if f.collection != "" && choice != taba.InitRemote && choice != taba.InitAdopt {
		return "", errors.New("--collection applies to --remote and --adopt")
	}
	if f.ref != "" && choice != taba.InitRemote {
		return "", errors.New("--ref applies to --remote")
	}
	if f.yes && f.dryRun {
		return "", errors.New("--yes and --dry-run cannot be combined")
	}
	return choice, nil
}

func runInit(dir string, f initFlags, asJSON bool) error {
	choice, err := f.choice()
	if err != nil {
		return err
	}
	opt := taba.InitOptions{Dir: dir, Choice: choice, Remote: f.remote, Collection: f.collection, Ref: f.ref, DryRun: f.dryRun}
	interactive := !asJSON && initInteractive()
	in := bufio.NewReader(initInput)
	plan, err := taba.PlanInit(opt)
	if err != nil {
		return emitInit(plan, err, asJSON)
	}
	if choice == "" {
		switch {
		case plan.Initialized():
			return emitInit(plan, nil, asJSON)
		case plan.Refused():
			return emitInit(plan, errors.New(refusal(plan)), asJSON)
		case !interactive:
			return emitInit(plan, fmt.Errorf("no choice given and no terminal to ask on: rerun with one of %s", optionFlags(plan)), asJSON)
		}
		fmt.Fprint(os.Stderr, initText(plan))
		opt.Choice, opt.Remote, err = askInitChoice(plan, in)
		if err != nil {
			return err
		}
		if plan, err = taba.PlanInit(opt); err != nil {
			return emitInit(plan, err, asJSON)
		}
	}
	if f.dryRun {
		return emitInit(plan, nil, asJSON)
	}
	if !f.yes {
		if !interactive {
			return emitInit(plan, errors.New("nothing was changed: add --yes to apply this plan, or --dry-run to only show it"), asJSON)
		}
		fmt.Fprint(os.Stderr, initText(plan))
		if !askYes(in, "Apply this plan?") {
			return errors.New("nothing was changed")
		}
	}
	plan, err = taba.ApplyInit(plan)
	return emitInit(plan, err, asJSON)
}

func emitInit(plan taba.InitPlan, err error, asJSON bool) error {
	summary := initText(plan)
	if plan.Applied {
		summary = appliedText(plan)
	}
	if asJSON {
		if emitErr := emit(envelope{OK: err == nil, Data: plan, Summary: strings.TrimRight(summary, "\n")}, true); emitErr != nil {
			return emitErr
		}
		return err
	}
	fmt.Fprint(os.Stdout, summary)
	return err
}

func refusal(plan taba.InitPlan) string {
	return "nothing to set up here: " + plan.Reason
}

func optionFlags(plan taba.InitPlan) string {
	flags := make([]string, 0, len(plan.Options))
	for _, o := range plan.Options {
		flags = append(flags, o.Flag)
	}
	return strings.Join(flags, ", ")
}

func askInitChoice(plan taba.InitPlan, in *bufio.Reader) (taba.InitChoice, string, error) {
	def := 0
	for i, o := range plan.Options {
		if o.Default {
			def = i + 1
		}
	}
	prompt := fmt.Sprintf("Choose 1-%d", len(plan.Options))
	if def > 0 {
		prompt += fmt.Sprintf(" [%d]", def)
	}
	fmt.Fprint(os.Stderr, prompt+": ")
	answer, err := in.ReadString('\n')
	if err != nil && answer == "" {
		return "", "", errors.New("no choice made; nothing was changed")
	}
	answer = strings.TrimSpace(answer)
	n := def
	if answer != "" {
		if n, err = strconv.Atoi(answer); err != nil || n < 1 || n > len(plan.Options) {
			return "", "", fmt.Errorf("%q is not one of the options; nothing was changed", answer)
		}
	}
	if n == 0 {
		return "", "", errors.New("no choice made; nothing was changed")
	}
	choice := plan.Options[n-1].Choice
	if choice != taba.InitRemote {
		return choice, "", nil
	}
	fmt.Fprint(os.Stderr, "Clone URL of the project repository: ")
	remote, _ := in.ReadString('\n')
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return "", "", errors.New("no project repository given; nothing was changed")
	}
	return choice, remote, nil
}

func askYes(in *bufio.Reader, question string) bool {
	fmt.Fprint(os.Stderr, question+" [y/N]: ")
	answer, _ := in.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

// initText explains what init found, what it offers and, once chosen, the
// plan. Paths inside the folder are shown relative to it.
func initText(plan taba.InitPlan) string {
	var b strings.Builder
	where := plan.Directory
	if plan.Collection != "" {
		where = plan.Collection
	}
	fmt.Fprintf(&b, "Found: %s at %s\n", taba.PlacePhrase(plan.Place), where)
	if plan.Project != nil {
		fmt.Fprintf(&b, "Project: %s (%s) at %s\n", plan.Project.Name, plan.Project.Mode, plan.Project.Root)
	}
	if len(plan.Kept) > 0 {
		kept := strings.Join(plan.Kept, ", ")
		if plan.KeptVersion != "" {
			kept += fmt.Sprintf(" (selects %s %s)", branding.Name(), plan.KeptVersion)
		}
		fmt.Fprintf(&b, "Kept: %s\n", kept)
	}
	if plan.Reason != "" && (plan.Choice == "" || plan.Resumed) {
		fmt.Fprintf(&b, "%s%s\n", strings.ToUpper(plan.Reason[:1]), plan.Reason[1:])
	}
	if len(plan.Blocking) > 0 {
		fmt.Fprintf(&b, "In the way: %s\n", strings.Join(plan.Blocking, ", "))
	}
	if plan.Choice == "" && len(plan.Options) > 0 {
		b.WriteString("Options:\n")
		for i, o := range plan.Options {
			note := ""
			if o.Default {
				note = " (default)"
			}
			if o.Planned {
				note += fmt.Sprintf(" — plan only in this version, %s", o.Issue)
			}
			fmt.Fprintf(&b, "  %d. %-15s %s%s\n", i+1, o.Flag, o.Label, note)
		}
	}
	if plan.Choice != "" {
		mode := "Plan"
		if plan.DryRun {
			mode = "Plan (dry run, nothing is changed)"
		}
		fmt.Fprintf(&b, "%s for --%s:\n", mode, plan.Choice)
		for _, s := range plan.Steps {
			done := ""
			if s.Done {
				done = " (already done)"
			}
			fmt.Fprintf(&b, "  %-8s %s — %s%s\n", s.Action, displayPath(plan.Directory, s.Path), s.Detail, done)
		}
	}
	if len(plan.Next) > 0 && (plan.Choice == "" || plan.DryRun) {
		b.WriteString("Next:\n")
		for _, n := range plan.Next {
			fmt.Fprintf(&b, "  %s\n", n)
		}
	}
	return b.String()
}

func appliedText(plan taba.InitPlan) string {
	var b strings.Builder
	switch plan.Choice {
	case taba.InitLocal:
		fmt.Fprintf(&b, "done: ad-hoc project at %s\n", plan.Directory)
	case taba.InitRemote:
		fmt.Fprintf(&b, "done: project at %s from %s, first collection %s\n", plan.Directory, plan.Remote, plan.Target)
	}
	b.WriteString("next:\n")
	for _, n := range plan.Next {
		fmt.Fprintf(&b, "  %s\n", n)
	}
	return b.String()
}

func displayPath(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}
