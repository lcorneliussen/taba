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
	join                  bool
	remote                string
	collection, ref       string
	config                []string
	yes, dryRun, verbose  bool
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
  Git checkout               --adopt: adopt it in place into a local project,
                             keeping its history, branches, stashes and
                             uncommitted work; with --remote <url> also attach
                             an existing project repository
  ad-hoc collection          --promote: promote it to a local project, keeping
                             its checkouts, branches, stashes and uncommitted
                             work, together with the ad-hoc collections beside
                             it; --collection names it if it moves down
  folder of ad-hoc           --promote: promote them together into a local
  collections                project in this folder, each staying where it is
  ad-hoc collection in a     --join: make it a member collection of the
  local project root         project, keeping its checkouts and local work
  local project root         --remote <url>: attach an existing project
                             repository, keeping owners and checkouts;
                             --join: join the ad-hoc collections beside its
                             members
  project root or collection nothing to initialize; shows the next commands
  anything else              explains and refuses; nothing is guessed or moved

Adopting moves the checkout's .git to .bare/<repo>.git as the shared owner
and its working files to <collection>/<repo>, a worktree of that owner still
on the same branch; nothing is re-cloned or reset. Ignored files stay in the
worktree; the plan lists those that look like configuration or secrets,
without reading them, and --config <path> moves a selected one to
.config/<repo>/ and links it back. Unsupported checkouts (linked worktrees,
submodules, Git LFS, an operation in progress, a nested checkout) are refused
before anything moves. An interrupted adoption is completed by running init
again in the same folder.

Promoting an ad-hoc collection makes its parent folder the project root when
that folder holds only ad-hoc collections, version-manager files, a .config
they share and their own owners in .bare/; every collection there stays where
it is and joins the project. Otherwise the plan names each entry in the way
and what to do about it, and the collection's own folder becomes the root and
the collection moves one level down into main/ (or --collection <name>). Each
owner is mirrored into the project's .bare/ and the collection's worktrees are
re-pointed at the mirror;
the old owner, from the per-user cache or a checkout of yours, stays where it
is for the other worktrees that use it. The registry, settings, hooks and
secrets root become the project's. HEAD, status, refs and stashes of each
worktree are checked after the move, and running init again completes an
interrupted promotion. From an ad-hoc collection, {{command}} new <slug>
offers the same promotion before it creates <slug>.

Joining an ad-hoc collection to a local project re-points its worktrees at the
project's owners, after copying in every branch, tag and stash the project's
owners lack, merges its registry and secrets into the project's, and makes it
a member collection where it is. A setting only one collection has is merged
into the project's settings. Two collections that register one name for
different remotes, a secret that differs at the same path, a setting two of
them give different values or a branch that moved apart are refused, named
together in one plan, before anything changes.

A folder holding only a version-manager file such as the mise.toml that
mise use writes, or Finder's .DS_Store, counts as empty. The file is kept, and the {{command}} release
it selects is reused rather than pinned a second time. Any other file is
named in the refusal.

Every choice shows its plan, what gets created, moved or cloned, and asks
before writing. A promotion's plan is a summary first: whose settings become
the project's, the secrets root and which members' secrets change, each
owner once and the members' worktrees; --verbose lists every step. Without a
terminal, give the choice as a flag and --yes to apply, or --dry-run to only
show the plan; with no choice flag init lists the options and exits
non-zero. It never prompts or picks for you there.

{{command}} init and {{command}} project init are the same command. One
standalone collection, what {{command}} init used to make, is
{{command}} new --standalone.`),
		Example: branding.Text(`  {{command}} init
  {{command}} init --local --yes
  {{command}} init --remote git@example.com:example-org/project.git --dry-run
  {{command}} init --adopt --config .env --dry-run
  {{command}} init --promote --dry-run
  {{command}} init --join --dry-run
  {{command}} project init ~/Code/example --remote https://example.com/example-org/project.git --yes`),
		Args: cobra.MaximumNArgs(1),
	}
	cmd.Flags().BoolVar(&f.local, "local", false, "Empty folder: make an ad-hoc project here, without a project repository")
	cmd.Flags().StringVar(&f.remote, "remote", "", "Empty folder: set up from this existing project repository; with --adopt or at a local project root: attach it")
	cmd.Flags().BoolVar(&f.adopt, "adopt", false, "Git checkout: adopt it in place into a local project, keeping local work")
	cmd.Flags().StringArrayVar(&f.config, "config", nil, "With --adopt: move this ignored file to scoped configuration and link it back (repeatable)")
	cmd.Flags().BoolVar(&f.promote, "promote", false, "Ad-hoc collection or a folder of them: promote them together to a local project, keeping their checkouts")
	cmd.Flags().BoolVar(&f.join, "join", false, "Ad-hoc collection in a local project root, or that root: join the project as member collections, keeping their checkouts")
	cmd.Flags().StringVar(&f.collection, "collection", "", "With --remote or --adopt: name of the first collection (default main); with --promote: the collection's name when it moves one level down (default main)")
	cmd.Flags().StringVar(&f.ref, "ref", "", "With --remote: start the first collection's project repository at this ref, such as origin/main (default: the ref its registry declares); with --adopt: the repository's development base (default: what origin/HEAD names, else origin/main or origin/master)")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "Apply the plan without asking")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "Show the plan and change nothing")
	cmd.Flags().BoolVar(&f.verbose, "verbose", false, "List every step of the plan; a promotion otherwise shows its summary")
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
	if f.remote != "" && !f.adopt {
		chosen = append(chosen, taba.InitRemote)
	}
	if f.adopt {
		chosen = append(chosen, taba.InitAdopt)
	}
	if f.promote {
		chosen = append(chosen, taba.InitPromote)
	}
	if f.join {
		chosen = append(chosen, taba.InitJoin)
	}
	if len(chosen) > 1 {
		return "", errors.New("choose one of --local, --remote, --adopt, --promote and --join")
	}
	choice := taba.InitChoice("")
	if len(chosen) == 1 {
		choice = chosen[0]
	}
	if f.collection != "" && choice != taba.InitRemote && choice != taba.InitAdopt && choice != taba.InitPromote {
		return "", errors.New("--collection applies to --remote, --adopt and --promote")
	}
	if f.ref != "" && choice != taba.InitRemote && choice != taba.InitAdopt {
		return "", errors.New("--ref applies to --remote and --adopt")
	}
	if len(f.config) > 0 && choice != taba.InitAdopt {
		return "", errors.New("--config applies to --adopt")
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
	opt := taba.InitOptions{Dir: dir, Choice: choice, Remote: f.remote, Collection: f.collection, Ref: f.ref, Config: f.config, DryRun: f.dryRun}
	interactive := !asJSON && initInteractive()
	in := bufio.NewReader(initInput)
	plan, err := taba.PlanInit(opt)
	if err != nil {
		return emitInit(plan, err, asJSON, f.verbose)
	}
	if choice == "" {
		switch {
		case plan.Initialized():
			return emitInit(plan, nil, asJSON, f.verbose)
		case plan.Refused():
			return emitInit(plan, errors.New(refusal(plan)), asJSON, f.verbose)
		case !interactive:
			return emitInit(plan, fmt.Errorf("no choice given and no terminal to ask on: rerun with one of %s", optionFlags(plan)), asJSON, f.verbose)
		}
		fmt.Fprint(os.Stderr, initTextAs(plan, initViewFor(os.Stderr, f.verbose)))
		opt.Choice, opt.Remote, err = askInitChoice(plan, in)
		if err != nil {
			return err
		}
		if plan, err = taba.PlanInit(opt); err != nil {
			return emitInit(plan, err, asJSON, f.verbose)
		}
	}
	// On a terminal, adoption asks which configuration candidates move and
	// whether to attach a project repository. Either flag, --config or
	// --remote, means the choices were made: then nothing is asked.
	if interactive && !f.dryRun && !f.yes && plan.Choice == taba.InitAdopt && !plan.Resumed && plan.Adopt != nil && len(f.config) == 0 && f.remote == "" {
		fmt.Fprint(os.Stderr, initTextAs(plan, initViewFor(os.Stderr, f.verbose)))
		opt.Config, opt.Remote = askAdoptDetails(plan, in)
		if len(opt.Config) > 0 || opt.Remote != "" {
			if plan, err = taba.PlanInit(opt); err != nil {
				return emitInit(plan, err, asJSON, f.verbose)
			}
		}
	}
	if interactive && !f.dryRun && !f.yes && plan.Choice == taba.InitPromote && !plan.Resumed && f.collection == "" {
		if name := askPromoteName(plan, in); name != "" {
			opt.Collection = name
			if plan, err = taba.PlanInit(opt); err != nil {
				return emitInit(plan, err, asJSON, f.verbose)
			}
		}
	}
	if f.dryRun {
		return emitInit(plan, nil, asJSON, f.verbose)
	}
	if !f.yes {
		if !interactive {
			return emitInit(plan, errors.New("nothing was changed: add --yes to apply this plan, or --dry-run to only show it"), asJSON, f.verbose)
		}
		fmt.Fprint(os.Stderr, initTextAs(plan, initViewFor(os.Stderr, f.verbose)))
		if !askYes(in, "Apply this plan?") {
			return errors.New("nothing was changed")
		}
	}
	plan, err = taba.ApplyInit(plan)
	return emitInit(plan, err, asJSON, f.verbose)
}

func emitInit(plan taba.InitPlan, err error, asJSON, verbose bool) error {
	view := initView{verbose: verbose}
	if !asJSON {
		view = initViewFor(os.Stdout, verbose)
	}
	summary := initTextAs(plan, view)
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

// askAdoptDetails asks, per candidate, whether it moves to scoped
// configuration, and for an optional project repository to attach.
func askAdoptDetails(plan taba.InitPlan, in *bufio.Reader) (config []string, remote string) {
	for _, c := range plan.Adopt.Config {
		if askYes(in, fmt.Sprintf("Move %s (ignored, %s) to .config/%s/ and link it back?", c.Path, c.Mode, plan.Adopt.Repo)) {
			config = append(config, c.Path)
		}
	}
	fmt.Fprint(os.Stderr, "Attach an existing project repository now? Clone URL, or empty to stay local: ")
	answer, _ := in.ReadString('\n')
	return config, strings.TrimSpace(answer)
}

func askPromoteName(plan taba.InitPlan, in *bufio.Reader) string {
	if plan.Promote == nil || plan.Promote.Layout != taba.PromoteMoveDown {
		return ""
	}
	fmt.Fprintf(os.Stderr, "%s becomes the project root and the collection moves into it. Name of the collection [%s]: ", plan.Promote.Root, plan.Promote.Name)
	answer, _ := in.ReadString('\n')
	if answer = strings.TrimSpace(answer); answer == plan.Promote.Name {
		return ""
	}
	return answer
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
	return initTextAs(plan, initView{})
}

func initTextAs(plan taba.InitPlan, v initView) string {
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
	if problem := plan.RootPin.Outdated(); problem != "" {
		next := "the plan moves it to " + plan.RootPin.Update
		if plan.Choice == taba.InitRemote {
			next = "remove the CLI pin there before attaching"
		}
		fmt.Fprintf(&b, "%s %s; %s\n", v.paint(initToneWarning, "Pin:"), problem, next)
	}
	if plan.Reason != "" && (plan.Choice == "" || plan.Resumed) {
		fmt.Fprintf(&b, "%s%s\n", strings.ToUpper(plan.Reason[:1]), plan.Reason[1:])
	}
	switch len(plan.Blocking) {
	case 0:
	case 1:
		fmt.Fprintf(&b, "%s %s\n", v.paint(initToneBlocker, "In the way:"), plan.Blocking[0])
	default:
		b.WriteString(v.paint(initToneBlocker, "In the way:") + "\n")
		for _, blocker := range plan.Blocking {
			fmt.Fprintf(&b, "  %s\n", blocker)
		}
	}
	if plan.Promote != nil && plan.Promote.Layout == taba.PromoteMoveDown && len(plan.Promote.InTheWay) > 0 {
		fmt.Fprintf(&b, "%s %s cannot become the project root, because of:\n", v.paint(initToneWarning, "Not in place:"), filepath.Dir(plan.Promote.Source))
		for _, e := range plan.Promote.InTheWay {
			fmt.Fprintf(&b, "  %s: %s\n", e.Entry, e.Detail)
		}
		for _, blocker := range plan.Promote.GroupBlocking {
			fmt.Fprintf(&b, "  %s\n", blocker)
		}
	}
	if plan.Choice == "" && len(plan.Options) > 0 {
		b.WriteString("Options:\n")
		for i, o := range plan.Options {
			note := ""
			if o.Default {
				note = " (default)"
			}
			fmt.Fprintf(&b, "  %d. %-15s %s%s\n", i+1, o.Flag, o.Label, note)
		}
	}
	if plan.Choice != "" && (len(plan.Steps) > 0 || promoteSummaryShown(plan, v)) {
		mode := "Plan"
		if plan.DryRun {
			mode = "Plan (dry run, nothing is changed)"
		}
		fmt.Fprintf(&b, "%s for --%s:\n", mode, plan.Choice)
		if promoteSummaryShown(plan, v) {
			writePromoteSummary(&b, plan, v)
		} else {
			for _, s := range plan.Steps {
				done := ""
				if s.Done {
					done = " (already done)"
				}
				fmt.Fprintf(&b, "  %s %s — %s%s\n", v.paint(actionTone(s.Action), fmt.Sprintf("%-8s", s.Action)), displayPath(plan.Directory, s.Path), s.Detail, done)
			}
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
		if plan.Place == taba.InitProjectRoot {
			fmt.Fprintf(&b, "done: attached %s to the project at %s\n", plan.Remote, plan.Directory)
			break
		}
		fmt.Fprintf(&b, "done: project at %s from %s, first collection %s\n", plan.Directory, plan.Remote, plan.Target)
	case taba.InitAdopt:
		fmt.Fprintf(&b, "done: adopted %s into the project at %s; the checkout is now %s\n", plan.Adopt.Repo, plan.Directory, plan.Adopt.Worktree)
		if plan.Adopt.Attach != "" {
			fmt.Fprintf(&b, "attached: %s\n", plan.Adopt.Attach)
		}
	case taba.InitPromote:
		fmt.Fprintf(&b, "done: promoted the ad-hoc collection to the project at %s; the collection is now %s\n", plan.Promote.Root, plan.Promote.Collection)
		if len(plan.Joins) > 0 {
			fmt.Fprintf(&b, "joined: %s\n", joinNames(plan.Joins))
		}
	case taba.InitJoin:
		fmt.Fprintf(&b, "done: joined %s to the project at %s\n", joinNames(plan.Joins), plan.Directory)
	}
	b.WriteString("next:\n")
	for _, n := range plan.Next {
		fmt.Fprintf(&b, "  %s\n", n)
	}
	return b.String()
}

func joinNames(joins []*taba.JoinPlan) string {
	names := make([]string, 0, len(joins))
	for _, jp := range joins {
		names = append(names, jp.Name)
	}
	return strings.Join(names, ", ")
}

func displayPath(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}
