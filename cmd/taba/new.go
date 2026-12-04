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
	var open, noOpen, tip, review bool
	cmd := &cobra.Command{Use: "new [slug] [repo ...]", Short: "Create a worktree collection", Args: cobra.ArbitraryArgs}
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
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := refuseUnderGateway("new"); err != nil {
			return err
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
	result, err := c.NewCollection(opt)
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
		if root, ok := taba.FindProjectRoot(dir); ok {
			return runNewAtRoot(root, opt, open, noOpen, asJSON)
		}
	}
	return err
}

// runNewAtRoot creates a collection from the project source a root records.
func runNewAtRoot(root string, opt taba.NewOptions, open, noOpen, asJSON bool) error {
	result, creating, err := taba.NewCollectionAtRoot(root, opt)
	if err != nil {
		return err
	}
	if err := openAfterNew(creating, result.Collection, open, noOpen); err != nil {
		return err
	}
	return emit(envelope{OK: true, Data: result, Summary: "done: " + result.Collection}, asJSON)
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
	return nil
}

// notOpenedError: new made the collection and it is usable; only opening it
// failed. It says so, and how to open it, rather than that nothing changed.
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
