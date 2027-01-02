package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

func addNewCommand(root *cobra.Command, asJSON *bool) {
	var issue, tracker, pr, branch, baseReason, bootstrap string
	var repoBases map[string]string
	var open, noOpen, tip, review, standalone, promote bool
	var promoteName string
	cmd := &cobra.Command{Use: "new [slug] [repo ...]", Short: "Create a worktree collection", Args: cobra.ArbitraryArgs,
		Long: branding.Text(`Create a collection: a folder with one worktree per repository for one task.

In a project, from its root or from one of its collections, new creates a
member collection of that project named <slug>, from the project's registry.

From an ad-hoc collection, new offers to promote it to a local project first
and create <slug> in that project (the default), or to create <slug> as a
standalone ad-hoc sibling as before. It shows the promotion plan and asks on
a terminal; without one it lists both and exits non-zero unless --promote or
--standalone chooses. {{command}} init --promote describes the promotion.

--standalone creates one ad-hoc collection that belongs to no project, with
its own registry, configuration and secrets: in the current directory when no
folder is given, otherwise in the folder given first, relative to the current
directory. The folder must be empty or missing. Repositories after it are
added as clone URLs, paths to checkouts or names already used by ad-hoc
collections. Inside a project it still belongs to no project: it is not
enlisted and inherits none of the project's settings or secrets.
From an ad-hoc collection, --standalone <slug> [repo ...] creates the
sibling ad-hoc collection <slug> beside it, reusing its repositories.
{{command}} init sets up a project instead.

--bootstrap TEXT is the first message for the new collection's agent; with
it, repositories are optional and the agent adds what it needs with
{{command}} add-repo. When new starts that agent, TEXT is its first prompt,
after the start skill; it is never typed into a pane already in use. When it
is not delivered (--no-open, no multiplexer, the start failed, the agent pane
was in use, the agent did not confirm the prompt, or Rex would have to type
line breaks or tabs into a shell), TEXT is added to HANDOFF.md, marked as not
yet delivered. --json reports which in
"delivered": "prompt" or "handoff".`),
		Example: branding.Text(`  {{command}} new fix-login api web
  {{command}} new --issue api-42 paging
  {{command}} new fix-login --bootstrap "Login fails after token refresh; reproduce and fix it"
  {{command}} new --standalone
  {{command}} new --standalone scratch https://example.com/example-org/api.git
  {{command}} new --promote paging      # from an ad-hoc collection`)}
	cmd.Flags().StringVar(&issue, "issue", "", "Issue ID whose repository becomes the primary sibling")
	cmd.Flags().StringVar(&tracker, "tracker", "", "Tracker key for the launch note")
	cmd.Flags().StringVar(&pr, "pr", "", "Pull request in <repo>#<number> form")
	cmd.Flags().StringVarP(&branch, "branch", "b", "", "Explicitly check out this branch in each sibling")
	cmd.Flags().StringToStringVar(&repoBases, "repo-base", nil, "Receiving repository base: repo=origin/branch (repeatable)")
	cmd.Flags().StringVar(&baseReason, "base-reason", "", "Human reason for explicitly selected repository bases")
	cmd.Flags().StringVar(&bootstrap, "bootstrap", "", "First message for the new collection's agent; repositories become optional")
	cmd.Flags().BoolVar(&review, "review", false, "With --pr: review someone else's PR without writing to its branch")
	cmd.Flags().BoolVar(&tip, "tip", false, "Compatibility flag; detached tip is the default")
	cmd.Flags().BoolVar(&open, "open", false, "Open the new collection in herdr or Rex")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "Leave the collection unopened")
	cmd.Flags().BoolVar(&standalone, "standalone", false, "Create one ad-hoc collection outside any project: [folder] [repo ...]; from an ad-hoc collection, the sibling <slug> [repo ...]")
	cmd.Flags().BoolVar(&promote, "promote", false, "From an ad-hoc collection: promote it to a local project first, then create <slug> in it")
	cmd.Flags().StringVar(&promoteName, "collection", "", "With --promote: the promoted collection's name when it moves one level down (default main)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := refuseUnderGateway("new"); err != nil {
			return err
		}
		if cmd.Flags().Changed("bootstrap") && strings.TrimSpace(bootstrap) == "" {
			return fmt.Errorf("--bootstrap needs a message for the agent")
		}
		if standalone && promote {
			return fmt.Errorf("--standalone and --promote cannot be combined")
		}
		if promoteName != "" && !promote {
			return fmt.Errorf("--collection applies to --promote")
		}
		if standalone && len(args) > 0 && newSlugPattern.MatchString(args[0]) {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if source, err := taba.Discover(cwd); err == nil && source.AdHoc {
				if issue != "" || pr != "" || review {
					return fmt.Errorf("--issue, --pr and --review need a project registry")
				}
				if open && noOpen {
					return fmt.Errorf("--open and --no-open cannot be combined")
				}
				opt := taba.NewOptions{Slug: args[0], Repos: args[1:], Tracker: tracker, Branch: branch, RepoBases: repoBases, BaseReason: baseReason, Bootstrap: bootstrap}
				return runNew(source, opt, open, noOpen, *asJSON)
			}
		}
		if standalone {
			if issue != "" || tracker != "" || pr != "" || review || len(repoBases) > 0 || baseReason != "" || open || bootstrap != "" {
				return fmt.Errorf("--standalone takes a folder, repositories and --branch only")
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			dir, repos := cwd, []string(nil)
			if len(args) > 0 {
				dir, repos = args[0], args[1:]
				if !filepath.IsAbs(dir) {
					dir = filepath.Join(cwd, dir)
				}
			}
			return runNewStandalone(dir, repos, branch, *asJSON)
		}
		if open && noOpen {
			return fmt.Errorf("--open and --no-open cannot be combined")
		}
		if pr == "" && len(args) == 0 {
			return fmt.Errorf("a collection slug is required")
		}
		if tip {
			fmt.Fprintln(os.Stderr, "note: --tip is already the default")
		}
		opt := taba.NewOptions{Issue: issue, Tracker: tracker, PR: pr, Branch: branch, Review: review, RepoBases: repoBases, BaseReason: baseReason, Bootstrap: bootstrap}
		if pr == "" {
			opt.Slug, opt.Repos = args[0], args[1:]
		} else {
			opt.Repos = args
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		if pr == "" && issue == "" {
			if source, err := taba.Discover(cwd); err == nil && source.AdHoc {
				return newFromAdHoc(source, opt, promote, promoteName, open, noOpen, *asJSON)
			}
		}
		if promote {
			if source, err := taba.Discover(cwd); err == nil && source.AdHoc {
				return fmt.Errorf("--promote cannot be combined with --issue or --pr: they need a project registry; promote first with %s init --promote", branding.Name())
			}
			return fmt.Errorf("--promote applies in an ad-hoc collection; this is not one")
		}
		return newFromDirectory(cwd, opt, open, noOpen, *asJSON)
	}
	root.AddCommand(cmd)
}

var newSlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

func newFromAdHoc(source *taba.Context, opt taba.NewOptions, promote bool, name string, open, noOpen, asJSON bool) error {
	interactive := !asJSON && initInteractive()
	in := bufio.NewReader(initInput)
	plan, planErr := taba.PlanInit(taba.InitOptions{Dir: source.Collection, Choice: taba.InitPromote, Collection: name})
	if !promote {
		if !interactive {
			err := fmt.Errorf("this is an ad-hoc collection and no terminal is here to ask on: rerun with --promote to promote it to a local project and create %s there, or --standalone %s for a standalone ad-hoc sibling as before", opt.Slug, opt.Slug)
			if planErr != nil {
				err = fmt.Errorf("%w (promoting it is not possible now: %v)", err, planErr)
			}
			if !asJSON {
				fmt.Fprint(os.Stdout, newChoicesText(plan, opt.Slug))
			}
			return emitNewChoices(plan, err, asJSON)
		}
		fmt.Fprint(os.Stderr, newChoicesText(plan, opt.Slug))
		if planErr != nil {
			fmt.Fprintf(os.Stderr, "Promotion is not possible here now: %v\n", planErr)
		}
		fmt.Fprint(os.Stderr, "Choose 1-2 [1]: ")
		answer, _ := in.ReadString('\n')
		switch strings.TrimSpace(answer) {
		case "", "1":
		case "2":
			return runNew(source, opt, open, noOpen, asJSON)
		default:
			return fmt.Errorf("%q is not one of the options; nothing was changed", strings.TrimSpace(answer))
		}
		if planErr != nil {
			return planErr
		}
		if name == "" {
			if answer := askPromoteName(plan, in); answer != "" {
				if plan, planErr = taba.PlanInit(taba.InitOptions{Dir: source.Collection, Choice: taba.InitPromote, Collection: answer}); planErr != nil {
					return planErr
				}
			}
		}
	} else if planErr != nil {
		return emitNewChoices(plan, planErr, asJSON)
	}
	generated, err := source.GeneratedEnvironment()
	if err != nil {
		return err
	}
	defer withoutEnvironment(generated)()
	var creating *taba.Context
	var applied taba.InitPlan
	result, err := withNewProgress(&opt, asJSON, func() (result taba.NewResult, err error) {
		applied, result, creating, err = taba.PromoteThenNew(plan, opt)
		return result, err
	})
	refusal, rest := taba.SplitSecretRefusal(err)
	if rest != nil {
		return err
	}
	openErr := openNewCollection(creating, &result, opt.Bootstrap, open, noOpen, asJSON)
	data := struct {
		taba.NewResult
		Promotion *taba.PromotePlan `json:"promotion"`
	}{result, applied.Promote}
	if openErr != nil {
		return newOpenFailed(data, result, taba.JoinSecretRefusal(openErr, refusal), asJSON)
	}
	if refusal != nil {
		return refusal
	}
	summary := fmt.Sprintf("done: promoted the ad-hoc collection to the project at %s; it is now %s\ndone: %s", applied.Promote.Root, applied.Promote.Collection, result.Collection)
	if hint := applied.Promote.RefreshHint(); hint != "" {
		summary += "\nnext: " + hint
	}
	return emit(envelope{OK: true, Data: data, Summary: summary}, asJSON)
}

func newChoicesText(plan taba.InitPlan, slug string) string {
	var b strings.Builder
	b.WriteString(initText(plan))
	fmt.Fprintf(&b, "%s new %s here can:\n", branding.Name(), slug)
	fmt.Fprintf(&b, "  1. --promote     promote this ad-hoc collection to a local project, then create %s in it (default)\n", slug)
	fmt.Fprintf(&b, "  2. --standalone  create %s as a standalone ad-hoc sibling, as before\n", slug)
	return b.String()
}

func emitNewChoices(plan taba.InitPlan, err error, asJSON bool) error {
	if asJSON {
		if emitErr := emit(envelope{OK: false, Data: plan, Summary: err.Error()}, true); emitErr != nil {
			return emitErr
		}
	}
	return err
}

// runNew creates a collection from the one c describes, then opens it.
func runNew(c *taba.Context, opt taba.NewOptions, open, noOpen, asJSON bool) error {
	result, err := withNewProgress(&opt, asJSON, func() (taba.NewResult, error) { return c.NewCollection(opt) })
	refusal, rest := taba.SplitSecretRefusal(err)
	if rest != nil {
		return err
	}
	if err := openNewCollection(c, &result, opt.Bootstrap, open, noOpen, asJSON); err != nil {
		return newOpenFailed(result, result, taba.JoinSecretRefusal(err, refusal), asJSON)
	}
	if refusal != nil {
		return refusal
	}
	return emit(envelope{OK: true, Data: result, Summary: "done: " + result.Collection}, asJSON)
}

// newFromDirectory runs the same creation for options parsed once: from a
// collection it creates from that collection; from a project root that has a
// generated root selection it creates from the recorded project source.
func newFromDirectory(dir string, opt taba.NewOptions, open, noOpen, asJSON bool) error {
	c, err := taba.Discover(dir)
	if err == nil {
		return runNew(c, opt, open, noOpen, asJSON)
	}
	if location, locErr := taba.DiscoverLocation(dir); locErr == nil && location.Collection == "" {
		if location.Kind == taba.LocationProject && location.Project != nil && location.Project.Mode == "local" {
			return runNewInLocalProject(location.Project.Root, opt, open, noOpen, asJSON)
		}
		if root, ok := taba.FindProjectRoot(dir); ok {
			return runNewAtRoot(root, opt, open, noOpen, asJSON)
		}
	}
	return err
}

// runNewAtRoot creates a collection from the project source a root records.
func runNewAtRoot(root string, opt taba.NewOptions, open, noOpen, asJSON bool) error {
	var creating *taba.Context
	result, err := withNewProgress(&opt, asJSON, func() (result taba.NewResult, err error) {
		result, creating, err = taba.NewCollectionAtRoot(root, opt)
		return result, err
	})
	refusal, rest := taba.SplitSecretRefusal(err)
	if rest != nil {
		return err
	}
	if err := openNewCollection(creating, &result, opt.Bootstrap, open, noOpen, asJSON); err != nil {
		return newOpenFailed(result, result, taba.JoinSecretRefusal(err, refusal), asJSON)
	}
	if refusal != nil {
		return refusal
	}
	return emit(envelope{OK: true, Data: result, Summary: "done: " + result.Collection}, asJSON)
}

// runNewInLocalProject creates a member collection from a local project's
// own registry, with no other collection consulted.
func runNewInLocalProject(root string, opt taba.NewOptions, open, noOpen, asJSON bool) error {
	var creating *taba.Context
	result, err := withNewProgress(&opt, asJSON, func() (result taba.NewResult, err error) {
		result, creating, err = taba.NewCollectionInLocalProject(root, opt)
		return result, err
	})
	refusal, rest := taba.SplitSecretRefusal(err)
	if rest != nil {
		return err
	}
	if err := openNewCollection(creating, &result, opt.Bootstrap, open, noOpen, asJSON); err != nil {
		return newOpenFailed(result, result, taba.JoinSecretRefusal(err, refusal), asJSON)
	}
	if refusal != nil {
		return refusal
	}
	return emit(envelope{OK: true, Data: result, Summary: "done: " + result.Collection}, asJSON)
}

// runNewStandalone makes dir one ad-hoc collection, then adds repos to it.
func runNewStandalone(dir string, repos []string, branch string, asJSON bool) error {
	creating := startProgress("creating "+filepath.Base(dir), asJSON)
	defer creating.Stop()
	result, err := taba.InitAdHoc(dir)
	if err != nil {
		return err
	}
	added := []string{}
	if len(repos) > 0 {
		c, err := taba.OpenCollection(result.Collection)
		if err != nil {
			return err
		}
		for _, spec := range repos {
			creating.Step("registering " + spec)
			repo, err := c.RegisterAdHocRepo(taba.AdHocRepoOptions{Spec: spec})
			if err != nil {
				return fmt.Errorf("%w (ad-hoc collection at %s)", err, result.Collection)
			}
			added = append(added, repo.Name)
		}
		if _, err := c.AddRepositories(taba.AddRepoOptions{Repos: added, Branch: branch, Progress: creating.Step}); err != nil {
			return fmt.Errorf("%w (ad-hoc collection at %s)", err, result.Collection)
		}
	}
	creating.Stop()
	data := struct {
		taba.InitResult
		Repositories []string `json:"repositories"`
	}{result, added}
	summary := "done: ad-hoc collection at " + result.Collection
	if len(added) == 0 {
		summary += branding.Text("\nnext: {{command}} add-repo <clone-url|path-to-checkout>")
	}
	return emit(envelope{OK: true, Data: data, Summary: summary}, asJSON)
}

// withNewProgress runs one collection creation with a terminal progress line
// naming its slow steps, and clears the line before anything else is
// printed: the result, an error, or opening the collection.
func withNewProgress(opt *taba.NewOptions, asJSON bool, create func() (taba.NewResult, error)) (taba.NewResult, error) {
	name := opt.Slug
	if opt.PR != "" {
		name = opt.PR
	}
	creating := startProgress("creating "+name, asJSON)
	defer creating.Stop()
	opt.Progress = creating.Step
	return create()
}

func openNewCollection(source *taba.Context, result *taba.NewResult, bootstrap string, explicitOpen, noOpen, asJSON bool) error {
	delivered, err := openNew(source, result.Collection, explicitOpen, noOpen, asJSON, bootstrap)
	if bootstrap == "" {
		return err
	}
	if delivered == "prompt" {
		result.Delivered = delivered
		return err
	}
	if delivered == "" {
		if noteErr := appendNewBootstrap(source, result.Collection, bootstrap); noteErr != nil {
			return errors.Join(err, fmt.Errorf("the --bootstrap message reached no agent and could not be added to HANDOFF.md: %w", noteErr))
		}
	}
	result.Delivered = "handoff"
	if !asJSON {
		fmt.Fprintf(os.Stderr, "note: the --bootstrap message was not delivered to an agent; it is in %s\n", filepath.Join(result.Collection, "HANDOFF.md"))
	}
	return err
}

func appendNewBootstrap(source *taba.Context, collection, bootstrap string) error {
	generated, err := source.GeneratedEnvironment()
	if err != nil {
		return err
	}
	restore := withoutEnvironment(generated)
	target, err := taba.OpenCollection(collection)
	restore()
	if err != nil {
		return err
	}
	return taba.AppendBootstrap(target.Prompts(), collection, bootstrap)
}

func newOpenFailed(data any, result taba.NewResult, err error, asJSON bool) error {
	if asJSON && result.Delivered != "" {
		if emitErr := emit(envelope{OK: false, Data: data, Summary: err.Error()}, true); emitErr != nil {
			return emitErr
		}
	}
	return err
}

func openAfterNew(source *taba.Context, collection string, explicitOpen, noOpen, asJSON bool) error {
	_, err := openNew(source, collection, explicitOpen, noOpen, asJSON, "")
	return err
}

func openNew(source *taba.Context, collection string, explicitOpen, noOpen, asJSON bool, bootstrap string) (string, error) {
	if noOpen {
		return "", nil
	}
	kind, err := openMultiplexer(source)
	if err != nil {
		return "", notOpened(collection, err)
	}
	shouldOpen := explicitOpen
	if !explicitOpen {
		if host := newTerminalHost(kind, openSession(source, "")); host.Available() == nil {
			shouldOpen = openProjectRunning(host)
		}
	}
	if !shouldOpen {
		return "", nil
	}
	if host := newTerminalHost(kind, ""); host.Available() != nil {
		return "", notOpened(collection, fmt.Errorf("%s is unavailable: %w", host.Kind(), host.Available()))
	}
	// The process still carries the source collection's own generated
	// environment. It is not the new collection's, and not a foreign
	// assignment either: drop it while the new collection opens (#644).
	generated, err := source.GeneratedEnvironment()
	if err != nil {
		return "", notOpened(collection, err)
	}
	defer withoutEnvironment(generated)()
	target, err := taba.OpenCollection(collection)
	if err != nil {
		return "", notOpened(collection, fmt.Errorf("cannot read its configuration: %w", err))
	}
	progress, stopProgress := openStartProgress("opening "+filepath.Base(collection), asJSON)
	defer stopProgress()
	opt := openOptions{Session: openSession(target, ""), Multiplexer: kind, Tools: openWantedTools(statusSetting(target, "WTC_PANES") == "full", nil), Progress: progress, Bootstrap: bootstrap}
	host := openHostFor(opt)
	running := host.Running()
	if !running {
		opt.step(fmt.Sprintf("starting the %s session %s", host.Kind(), opt.Session))
		if err := host.EnsureRunning(); err != nil {
			return "", notOpened(collection, err)
		}
		running = true
	}
	item := openCollection(source, filepath.Base(collection), opt, openDesiredLayout(target, opt, running), running, true)
	recordOpenedItem(collection, kind, &item)
	if item.Error != "" {
		if strings.Contains(item.Error, "openpty") {
			item.Error += "; " + openPtyHint(host)
		}
		return item.Bootstrap, notOpened(collection, errors.New(item.Error))
	}
	return item.Bootstrap, nil
}

// notOpenedError: new created the collection; opening it failed. It says
// so, and how to open it, rather than that nothing changed.
type notOpenedError struct {
	collection string
	cause      error
}

func notOpened(collection string, cause error) error {
	return &notOpenedError{collection: collection, cause: cause}
}

func (e *notOpenedError) Error() string {
	// Receiving-policy refusals (receiving_scope.go) end in "; no files
	// changed", which is true of opening but false of new: the collection was
	// just created. Keep the reason and its guidance, not that claim.
	reason := strings.TrimSuffix(e.cause.Error(), "; no files changed")
	return fmt.Sprintf("collection %s was created but not opened: %s; to open it: cd %s && %s open", e.collection, reason, shellQuote(e.collection), branding.Name())
}

func (e *notOpenedError) Unwrap() error { return e.cause }

// withoutEnvironment unsets names in this process and returns what sets them
// back.
func withoutEnvironment(names []string) (restore func()) {
	saved := make(map[string]string, len(names))
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			saved[name] = value
			os.Unsetenv(name)
		}
	}
	return func() {
		for name, value := range saved {
			_ = os.Setenv(name, value)
		}
	}
}

// openProjectRunning: herdr runs a server per project session, Rex one for
// everything, so there a project runs once one of its collections has a session.
func openProjectRunning(host terminalHost) bool {
	if host.Kind() != "rex" {
		return host.Running()
	}
	workspaces, err := host.Workspaces()
	return err == nil && len(workspaces) > 0
}
