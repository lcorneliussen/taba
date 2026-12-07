package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

func addNewCommand(root *cobra.Command, asJSON *bool) {
	var issue, tracker, pr, branch, baseReason string
	var repoBases map[string]string
	var open, noOpen, tip, review, standalone bool
	cmd := &cobra.Command{Use: "new [slug] [repo ...]", Short: "Create a worktree collection", Args: cobra.ArbitraryArgs,
		Long: branding.Text(`Create a collection: a folder with one worktree per repository for one task.

In a project, from its root or from one of its collections, new creates a
member collection of that project named <slug>, from the project's registry.

--standalone creates one ad-hoc collection that belongs to no project, with
its own registry, configuration and secrets: in the current directory when no
folder is given, otherwise in the folder given first, relative to the current
directory. The folder must be empty or missing. Repositories after it are
added as clone URLs, paths to checkouts or names already used by ad-hoc
collections. Inside a project it still belongs to no project: it is not
enlisted and inherits none of the project's settings or secrets.
{{command}} init sets up a project instead.`),
		Example: branding.Text(`  {{command}} new fix-login api web
  {{command}} new --issue api-42 paging
  {{command}} new --standalone
  {{command}} new --standalone scratch https://example.com/example-org/api.git`)}
	cmd.Flags().StringVar(&issue, "issue", "", "Issue ID whose repository becomes the primary sibling")
	cmd.Flags().StringVar(&tracker, "tracker", "", "Tracker key for the launch note")
	cmd.Flags().StringVar(&pr, "pr", "", "Pull request in <repo>#<number> form")
	cmd.Flags().StringVarP(&branch, "branch", "b", "", "Explicitly check out this branch in each sibling")
	cmd.Flags().StringToStringVar(&repoBases, "repo-base", nil, "Receiving repository base: repo=origin/branch (repeatable)")
	cmd.Flags().StringVar(&baseReason, "base-reason", "", "Human reason for explicitly selected repository bases")
	cmd.Flags().BoolVar(&review, "review", false, "With --pr: review someone else's PR without writing to its branch")
	cmd.Flags().BoolVar(&tip, "tip", false, "Compatibility flag; detached tip is the default")
	cmd.Flags().BoolVar(&open, "open", false, "Open the new collection in herdr or Rex")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "Leave the collection unopened")
	cmd.Flags().BoolVar(&standalone, "standalone", false, "Create one ad-hoc collection outside any project: [folder] [repo ...]")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := refuseUnderGateway("new"); err != nil {
			return err
		}
		if standalone {
			if issue != "" || tracker != "" || pr != "" || review || len(repoBases) > 0 || baseReason != "" || open {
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
		opt := taba.NewOptions{Issue: issue, Tracker: tracker, PR: pr, Branch: branch, Review: review, RepoBases: repoBases, BaseReason: baseReason}
		if pr == "" {
			opt.Slug, opt.Repos = args[0], args[1:]
		} else {
			opt.Repos = args
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		return newFromDirectory(cwd, opt, open, noOpen, *asJSON)
	}
	root.AddCommand(cmd)
}

// runNew creates a collection from the one c describes, then opens it.
func runNew(c *taba.Context, opt taba.NewOptions, open, noOpen, asJSON bool) error {
	result, err := withNewProgress(&opt, asJSON, func() (taba.NewResult, error) { return c.NewCollection(opt) })
	if err != nil {
		return err
	}
	if err := openAfterNew(c, result.Collection, open, noOpen); err != nil {
		return err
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
	if err != nil {
		return err
	}
	if err := openAfterNew(creating, result.Collection, open, noOpen); err != nil {
		return err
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
	if err != nil {
		return err
	}
	if err := openAfterNew(creating, result.Collection, open, noOpen); err != nil {
		return err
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

func openAfterNew(source *taba.Context, collection string, explicitOpen, noOpen bool) error {
	if noOpen {
		return nil
	}
	kind, err := openMultiplexer(source)
	if err != nil {
		return notOpened(collection, err)
	}
	shouldOpen := explicitOpen
	if !explicitOpen {
		if host := newTerminalHost(kind, openSession(source, "")); host.Available() == nil {
			shouldOpen = openProjectRunning(host)
		}
	}
	if !shouldOpen {
		return nil
	}
	if host := newTerminalHost(kind, ""); host.Available() != nil {
		return notOpened(collection, fmt.Errorf("%s is unavailable: %w", host.Kind(), host.Available()))
	}
	// The process still carries the source collection's own generated
	// environment. It is not the new collection's, and not a foreign
	// assignment either: drop it while the new collection opens (#644).
	generated, err := source.GeneratedEnvironment()
	if err != nil {
		return notOpened(collection, err)
	}
	defer withoutEnvironment(generated)()
	target, err := taba.OpenCollection(collection)
	if err != nil {
		return notOpened(collection, fmt.Errorf("cannot read its configuration: %w", err))
	}
	opt := openOptions{Session: openSession(target, ""), Multiplexer: kind, Tools: openWantedTools(statusSetting(target, "WTC_PANES") == "full", nil)}
	host := openHostFor(opt)
	running := host.Running()
	if !running {
		if err := host.EnsureRunning(); err != nil {
			return notOpened(collection, err)
		}
		running = true
	}
	item := openCollection(source, filepath.Base(collection), opt, openDesiredLayout(target, opt, running), running, true)
	if item.Error != "" {
		if strings.Contains(item.Error, "openpty") {
			item.Error += "; " + openPtyHint(host)
		}
		return notOpened(collection, errors.New(item.Error))
	}
	if err := recordOpenedRuntime(collection, kind); err != nil {
		return notOpened(collection, err)
	}
	return nil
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
