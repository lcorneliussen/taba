package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/taba"
)

func addAddRepoCommand(root *cobra.Command, asJSON *bool) {
	var collection, branch, name, target, worktree, base, harness, worker, work string
	var baseReason string
	var repoBases map[string]string
	var tip, separate, adHoc, replaceMissing bool
	cmd := &cobra.Command{
		Use:   "add-repo <repo|clone-url|path> [...]",
		Short: "Add repository worktrees to a collection",
		Args:  cobra.MinimumNArgs(1),
	}
	cmd.Flags().StringVar(&collection, "collection", "", "Target collection name (default: current)")
	cmd.Flags().StringVarP(&branch, "branch", "b", "", "Explicitly check out a branch in each new worktree")
	cmd.Flags().BoolVar(&tip, "tip", false, "Compatibility flag; detached tip is the default")
	cmd.Flags().StringVar(&name, "name", "", "Ad-hoc collection or local project: registry name for a new repository (default: from its remote)")
	cmd.Flags().StringVar(&target, "target", "", "Ad-hoc collection or local project: development branch and PR target for a new repository (default: ask, or the remote's default)")
	cmd.Flags().StringVar(&worktree, "worktree", "", "Under OpenClaw: the managed worktree name (default: this session's, or $WTC_COLLECTION)")
	cmd.Flags().StringVar(&base, "base", "", "Base for the new worktrees, recorded as the collection's repository base before checkout, e.g. origin/beta (default: the collection's, else the registry's); under OpenClaw, the gateway's base ref")
	cmd.Flags().StringToStringVar(&repoBases, "repo-base", nil, "Base for one new worktree: repo=origin/branch (repeatable; wins over --base)")
	cmd.Flags().StringVar(&baseReason, "base-reason", "", "Why the collection uses --base or --repo-base, recorded with it")
	cmd.Flags().StringVar(&harness, "project", "", branding.Text("Under OpenClaw: the wtc project (a configured harness) this collection works in, or none for an ad-hoc one (default: the collection's, or the one whose repositories these are; {{command}} projects lists them)"))
	// The earlier name of --project.
	cmd.Flags().StringVar(&harness, "harness", "", "Same as --project")
	_ = cmd.Flags().MarkHidden("harness")
	cmd.Flags().StringVar(&worker, "worker", "", "Under OpenClaw: spawn a worker session for part of the task, in collection <worktree>--<worker>, starting from the task's branch where it has one")
	cmd.Flags().StringVar(&work, "work", "", "Under OpenClaw, with --worker: the part of the task the worker takes")
	// Parallel work is a collection of its own now; workers still work, for
	// what started them.
	for _, f := range []string{"worker", "work"} {
		_ = cmd.Flags().MarkDeprecated(f, branding.Text("parallel work is a collection of its own, with its own conversation ({{command}} docs instructions/openclaw.md)"))
	}
	cmd.Flags().BoolVar(&adHoc, "ad-hoc", false, "Under OpenClaw: add repositories the collection's wtc project does not list, as ad hoc ones beside it, once the person chose that")
	cmd.Flags().BoolVar(&separate, "separate", false, "Under OpenClaw: a GitHub repository the gateway has not cloned yet becomes a conversation of its own")
	cmd.Flags().BoolVar(&replaceMissing, "replace-missing", false, "Under OpenClaw, once the person agreed: plan a fresh worktree for a missing checkout nothing can restore, continuing from its pushed branch")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if currentHost() == openclaw.HostOpenClaw {
			return addRepoIntents(args, worktree, base, harness, separate, adHoc, worker, work, replaceMissing)
		}
		if tip {
			_, _ = os.Stderr.WriteString("note: --tip is already the default\n")
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		c, err := taba.Discover(cwd)
		if err != nil {
			return err
		}
		repos := args
		adding := startProgress("adding "+strings.Join(args, ", "), *asJSON)
		defer adding.Stop()
		if c.AdHoc && collection != "" {
			// Refuse before anything is registered or prompted for.
			if err := c.RequireWorkspace("add-repo --collection"); err != nil {
				return err
			}
		}
		if c.AdHoc || c.LocalProject() {
			if (name != "" || target != "") && len(args) != 1 {
				return fmt.Errorf("--name and --target describe one repository")
			}
			var ask func(string, string) (string, error)
			if !*asJSON && term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stderr.Fd()) {
				in := bufio.NewReader(os.Stdin)
				ask = askBesideProgress(adding, func(repo, suggested string) (string, error) {
					fmt.Fprintf(os.Stderr, "%s: development branch and PR target [%s]: ", repo, suggested)
					answer, err := in.ReadString('\n')
					return strings.TrimSpace(answer), err
				})
			}
			repos = make([]string, 0, len(args))
			for _, spec := range args {
				adding.Step("registering " + spec)
				repo, err := c.RegisterAdHocRepo(taba.AdHocRepoOptions{Spec: spec, Name: name, Target: target, Ask: ask})
				if err != nil {
					return err
				}
				repos = append(repos, repo.Name)
			}
		} else if name != "" || target != "" {
			return fmt.Errorf("--name and --target apply to ad-hoc collections and local projects; edit the harness registry instead")
		}
		result, err := c.AddRepositories(taba.AddRepoOptions{Collection: collection, Repos: repos, Branch: branch, Base: base, RepoBases: repoBases, BaseReason: baseReason, Progress: adding.Step})
		adding.Stop()
		if err != nil {
			return err
		}
		return emit(envelope{OK: true, Data: result, Summary: "done: added repositories to " + result.Collection}, *asJSON)
	}
	root.AddCommand(cmd)
}

// askBesideProgress wraps a terminal question so the progress line steps
// aside while it is asked, since the question needs the line the spinner
// draws on, and comes back naming the registration it serves.
func askBesideProgress(p *progress, ask func(repo, suggested string) (string, error)) func(repo, suggested string) (string, error) {
	return func(repo, suggested string) (string, error) {
		p.Step("")
		answer, err := ask(repo, suggested)
		p.Step("registering " + repo)
		return answer, err
	}
}
