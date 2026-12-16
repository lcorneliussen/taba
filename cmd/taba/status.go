package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/envcompat"
	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/taba"
)

// statusInteractiveTerminal reports whether stdin and stdout are terminals,
// which makes a bare status open the live view. Tests replace it.
var statusInteractiveTerminal = func() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

// Explicit previews do not write snapshots that a status pane could mistake
// for a completed one-shot collection.
func addStatusCommand(root *cobra.Command, asJSON *bool) {
	var local, forge, all, md, ansi, reposOnly, cached, noFetch, tui, procs, noClick, click, mouse, noWatch, silent, profile bool
	var watchSeconds, fetchAgeSeconds int
	cmd := &cobra.Command{Use: "status [collection]", Short: "Inspect worktree collection status",
		Long: branding.Text("Show repository and PR status for this collection, a named collection, or --all. At a project root, which is no collection, name a member or pass --all: without either, status stops and names a working command. In a project, only its members can be named or swept. Bare {{command}} status opens the live view when stdin and stdout are terminals; --no-watch prints one pass. Explicit JSON, Markdown, ANSI, preview, and cached modes remain one-shot. Interactive one-shot runs log collector progress on stderr; --silent suppresses it. --cached reads snapshots without Git or forge calls. In the live view, press l for the refresh log (with --mouse, clicking refreshing also opens it), which also keeps stderr written while the view runs on a terminal; press v to select beyond the visible rows. Captured output prints one pass. In a Git checkout outside every collection, status shows that one repository the same way, without fetching or writing anything in the checkout and without collection steps. --profile prints where a one-shot run spent its time (phases, forge calls, budget and waits) on stderr; live one-shot --json output carries the same profile. Watch defaults can be set in WTC_CONFIG_ROOT/wtc.env with WTC_STATUS_WATCH, WTC_STATUS_WATCH_BG, and WTC_STATUS_NO_CLICK."),
		Args: cobra.MaximumNArgs(1)}
	cmd.Flags().BoolVar(&local, "local", false, "Preview local Git facts (no forge facts or cache writes)")
	cmd.Flags().BoolVar(&forge, "forge", false, "Preview local Git and PR facts (no snapshot writes)")
	cmd.Flags().BoolVar(&all, "all", false, "Include every collection in the workspace")
	cmd.Flags().BoolVar(&md, "md", false, "Render agent Markdown")
	cmd.Flags().BoolVar(&ansi, "ansi", false, "Render a terminal table")
	cmd.Flags().BoolVar(&reposOnly, "repos", false, "Show repository rows without the enlisted PR section")
	cmd.Flags().BoolVar(&cached, "cached", false, "Read the last completed snapshot without Git or forge calls")
	cmd.Flags().BoolVar(&noFetch, "no-fetch", false, "Use current local refs without fetching")
	cmd.Flags().BoolVar(&tui, "tui", false, "Run the interactive status view")
	cmd.Flags().BoolVar(&procs, "procs", false, "Show processes in the collections' panes")
	cmd.Flags().BoolVar(&noClick, "no-click", false, "Disable PR and build URL mouse targets in the TUI")
	cmd.Flags().BoolVar(&click, "click", false, "Enable PR and build URL mouse targets in the TUI")
	cmd.Flags().BoolVar(&mouse, "mouse", false, "Capture the mouse in the TUI for in-app wheel, click targets and hover text; by default drag selection stays with the terminal")
	cmd.Flags().BoolVar(&noWatch, "no-watch", false, "Print one status pass and exit")
	cmd.Flags().BoolVar(&silent, "silent", false, "Suppress progress messages during one-shot terminal output")
	cmd.Flags().BoolVar(&profile, "profile", false, "Print a one-shot run's time per phase, forge calls, budget and waits as a table on stderr")
	cmd.Flags().IntVar(&fetchAgeSeconds, "fetch-age", 300, "Refresh remote refs older than this many seconds")
	cmd.Flags().IntVar(&watchSeconds, "watch", 0, "Run the interactive view with this refresh interval in seconds")
	var subs []string
	cmd.Flags().StringArrayVar(&subs, "sub", nil, "Under OpenClaw: also compare this worktree of a sub-session with the collection's checkout of its repository (repeatable)")
	cmd.Flags().Lookup("watch").NoOptDefVal = "30"
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if currentHost() == openclaw.HostOpenClaw {
			return gatewayStatus(args, subs, *asJSON)
		}
		terminal := statusInteractiveTerminal()
		implicitTUI := terminal && !cmd.Flags().Changed("tui") && !cmd.Flags().Changed("watch") &&
			!noWatch && !local && !forge && !cached && !md && !ansi && !*asJSON && !silent && !profile
		interactive := !noWatch && (tui || watchSeconds > 0 || implicitTUI) && terminal
		if watchSeconds < 0 {
			return fmt.Errorf("--watch must be nonnegative")
		}
		if fetchAgeSeconds < 0 {
			return fmt.Errorf("--fetch-age must be nonnegative")
		}
		if click && noClick {
			return fmt.Errorf("--click and --no-click cannot be combined")
		}
		if all && len(args) != 0 {
			return fmt.Errorf("--all and a named collection cannot be combined")
		}
		if err := statusProfileFlagConflict(profile, cached, procs, tui || cmd.Flags().Changed("watch")); err != nil {
			return err
		}
		if procs && (local || forge || cached || all || reposOnly) {
			return fmt.Errorf("--procs cannot be combined with preview, cached, --all, or --repos")
		}
		if cached {
			if local || forge || all || noFetch {
				return fmt.Errorf("--cached cannot be combined with --local, --forge, --all, or --no-fetch")
			}
		} else if local && forge {
			return fmt.Errorf("--local and --forge cannot be combined")
		}
		if forge && all {
			return fmt.Errorf("--forge is currently scoped to this collection")
		}
		if (md && *asJSON) || (ansi && (md || *asJSON)) {
			return fmt.Errorf("--md, --ansi, and --json are mutually exclusive")
		}
		// The profile starts before discovery, so its wall time covers
		// discovery and collection, and a signal during either still writes it.
		var run *statusProfileRun
		var profileCtx context.Context
		if (*asJSON || profile) && !cached && !procs {
			run, profileCtx = startStatusProfile(context.Background(), *asJSON, profile, os.Stderr)
			defer run.close()
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		// Outside every collection, a Git checkout's own status is the same
		// status of a standalone one-repository context; see
		// wtc.OpenStandaloneContext. A collection argument, --all, --cached and
		// --procs still need a collection. Outside a collection and with no
		// sign of Git, the error from discovery is returned without starting
		// the live view: no alternate screen and no terminal queries whose
		// replies could outlive the process.
		//
		// The live view opens a likely checkout (a Git marker at or above
		// cwd, or GIT_DIR or GIT_WORK_TREE set) itself, behind its loading
		// frame: opening runs Git, which must not hold back the first paint
		// (#455). When it turns out not to be a work tree (a stray .git, a
		// bare repository, a refused safe.directory), the same discovery
		// error ends the live view after its loading frame; the program's
		// exit still reads the terminal's pending answers.
		var c *taba.Context
		standalone := false
		if taba.StatusOutsideCollection(cwd) {
			if len(args) == 0 && !all && !cached && !procs {
				if interactive && taba.StatusGitCheckoutLikely(cwd) {
					standalone = true
				} else if c, _, err = taba.OpenStandaloneContext(context.Background(), cwd); err != nil {
					return err
				}
			}
			if c == nil && !standalone {
				interactive = false
			}
		}
		switch {
		case interactive:
			var handled bool
			c, handled, err = runStatusStartup(cwd, args, statusStartupOptions{standalone: standalone, all: all, procs: procs, reposOnly: reposOnly, noFetch: noFetch, noClick: noClick, click: click, mouse: mouse, reposChanged: cmd.Flags().Changed("repos"), noClickChanged: cmd.Flags().Changed("no-click"), watchSeconds: watchSeconds, fetchAgeSeconds: fetchAgeSeconds, incompatible: local || forge || cached || md || ansi || *asJSON})
			if handled || err != nil {
				return err
			}
		case c == nil:
			c, err = taba.DiscoverSelection(context.Background(), cwd, statusSelection(args, all))
		}
		if err != nil {
			return err
		}
		if !interactive && len(args) != 0 {
			if args[0] == "." || args[0] == ".." || filepath.Base(args[0]) != args[0] {
				return fmt.Errorf("expected a collection name")
			}
			if err := c.RequireWorkspace("status <collection>"); err != nil {
				return err
			}
			c, err = c.OpenSelectedCollection(context.Background(), args[0])
			if err != nil {
				return err
			}
		}
		// A one-shot pass on a terminal reports its collector steps: as a
		// spinner line to a person, as the plain log lines to an agent.
		var refreshing *progress
		defer func() { refreshing.Stop() }()
		if (!interactive || (watchSeconds == 0 && statusIntervalSetting(c, "WTC_STATUS_WATCH", 30) == 0)) &&
			!silent && !cached && !procs && !*asJSON && !md &&
			term.IsTerminal(os.Stdout.Fd()) && term.IsTerminal(os.Stderr.Fd()) {
			// A profiled run owns SIGINT and SIGTERM: it unwinds and writes
			// its partial profile.
			if run != nil {
				refreshing = startProgressBeside("refreshing status", false)
			} else {
				refreshing = startProgress("refreshing status", false)
			}
			if refreshing.active() {
				c.StatusProgress = func(message string) { refreshing.Step("refreshing status: " + message) }
			} else {
				started := time.Now()
				c.StatusProgress = func(message string) {
					fmt.Fprintf(os.Stderr, branding.Text("{{command}} status [%s] %s\n"), time.Since(started).Truncate(time.Second), message)
				}
			}
		}
		if *asJSON && !cached && !procs && c.StatusProgress == nil {
			if path := os.Getenv(statusProgressFileEnv); path != "" {
				progress, stop := statusProgressFile(path)
				defer stop()
				c.StatusProgress = progress
			}
		}
		if !procs && !cmd.Flags().Changed("repos") && statusTrue(statusSetting(c, "WTC_STATUS_REPOS")) {
			reposOnly = true
		}
		if interactive {
			seconds := statusIntervalSetting(c, "WTC_STATUS_WATCH", 30)
			if watchSeconds > 0 {
				seconds = watchSeconds
			}
			background := statusIntervalSetting(c, "WTC_STATUS_WATCH_BG", 300)
			if background == 0 {
				background = seconds
			}
			clickSetting := statusSetting(c, "WTC_STATUS_NO_CLICK")
			if clickSetting == "" {
				clickSetting = statusSetting(c, "HARNESS_STATUS_NO_CLICK")
			}
			if !cmd.Flags().Changed("no-click") && statusTrue(clickSetting) {
				noClick = true
			}
			if click {
				noClick = false
			}
			if seconds > 0 {
				if local || forge || cached || md || ansi || *asJSON {
					return fmt.Errorf("--tui/--watch cannot be combined with preview, cached, Markdown, or JSON output")
				}
				return runStatusTUI(c, all, procs, reposOnly, noFetch, noClick, mouse, time.Duration(seconds)*time.Second, time.Duration(background)*time.Second, time.Duration(fetchAgeSeconds)*time.Second)
			}
		}
		if procs {
			processes, err := statusProcesses(c)
			if err != nil {
				return err
			}
			if *asJSON {
				return json.NewEncoder(os.Stdout).Encode(processes)
			}
			fmt.Print(taba.StatusProcessesText(processes))
			return nil
		}
		if cached {
			snapshot, err := c.ReadStatusSnapshot()
			if err == nil {
				if *asJSON {
					return json.NewEncoder(os.Stdout).Encode(snapshot)
				}
				age, err := c.CachedStatusAge()
				if err != nil {
					return err
				}
				if ansi || (!md && term.IsTerminal(os.Stdout.Fd())) {
					fmt.Printf("snapshot %ds old\n%s", age, statusTable(snapshot, reposOnly, statusTerminalWidth()))
					return nil
				}
				body := snapshot.Markdown()
				if reposOnly {
					body = snapshot.ReposMarkdown()
				}
				fmt.Printf("# %s (snapshot, %ds old)\n%s", snapshot.Collection, age, strings.TrimPrefix(body, "# "+snapshot.Collection+"\n"))
				return nil
			}
			if !os.IsNotExist(err) || *asJSON {
				return err
			}
			text, err := c.LegacyStatusText()
			if err != nil {
				return err
			}
			fmt.Print(text)
			return nil
		}
		if run != nil {
			c = c.WithStatusContext(profileCtx)
		}
		var snapshot taba.StatusSnapshot
		var fetched taba.StatusFetchReport
		if forge {
			snapshot, fetched, err = c.StatusLivePreviewWithFetchAge(noFetch, time.Duration(fetchAgeSeconds)*time.Second)
		} else if local {
			snapshot, err = c.StatusLocalSnapshot(all)
		} else {
			snapshot, fetched, err = c.StatusLiveSnapshotWithFetchAge(all, noFetch, time.Duration(fetchAgeSeconds)*time.Second)
		}
		refreshing.Stop()
		if fetched.Failed > 0 {
			fmt.Fprintf(os.Stderr, branding.Text("{{command}}: warning: %d status ref refresh(es) failed; showing local refs\n"), fetched.Failed)
		}
		var report *taba.StatusProfileReport
		if run != nil {
			report = run.finish(err)
		}
		if err != nil {
			return err
		}
		table := ansi || (!md && term.IsTerminal(os.Stdout.Fd()))
		err = writeStatusReportProfile(os.Stdout, snapshot, report, *asJSON, table, reposOnly, statusTerminalWidth())
		if run != nil {
			run.printTable(report)
		}
		return err
	}
	root.AddCommand(cmd)
}

// statusSelection is status's request for DiscoverSelection: at a project
// root it needs a member name or --all.
func statusSelection(args []string, all bool) taba.SelectionRequest {
	return taba.SelectionRequest{Command: "status", Names: args, All: all, Example: "--no-watch"}
}

// writeStatusReport renders a live or local report, then returns its exit. A
// workspace sweep that could not read every collection is a partial result:
// the report is written in full, and the exit status says so.
func writeStatusReport(w io.Writer, snapshot taba.StatusSnapshot, asJSON, table, reposOnly bool, width int) error {
	return writeStatusReportProfile(w, snapshot, nil, asJSON, table, reposOnly, width)
}

// writeStatusReportProfile is writeStatusReport with the run's profile, which
// JSON output carries as "profile".
func writeStatusReportProfile(w io.Writer, snapshot taba.StatusSnapshot, profile *taba.StatusProfileReport, asJSON, table, reposOnly bool, width int) error {
	var err error
	switch {
	case asJSON && profile != nil:
		err = json.NewEncoder(w).Encode(statusProfileJSON{StatusSnapshot: snapshot, Profile: profile})
	case asJSON:
		err = json.NewEncoder(w).Encode(snapshot)
	case table:
		_, err = io.WriteString(w, statusTable(snapshot, reposOnly, width))
	case reposOnly:
		_, err = io.WriteString(w, snapshot.ReposMarkdown())
	default:
		_, err = io.WriteString(w, snapshot.Markdown())
	}
	if err != nil {
		return err
	}
	if len(snapshot.Unreadable) != 0 {
		return fmt.Errorf("partial status: %d collection(s) or worktree(s) unreadable", len(snapshot.Unreadable))
	}
	return nil
}

func statusTerminalWidth() int {
	width, _, err := term.GetSize(os.Stdout.Fd())
	if err != nil || width <= 0 {
		return 80
	}
	return width
}

// Cobra's optional-value flags do not consume a following token. Preserve the
// established `--watch 30` spelling while also accepting bare `--watch`.
func normalizeStatusWatchArgs(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--watch" && i+1 < len(args) && len(args[i+1]) > 0 && args[i+1][0] >= '0' && args[i+1][0] <= '9' {
			if !statusDigits(args[i+1]) {
				return nil, fmt.Errorf("--watch wants a whole number of seconds")
			}
			out = append(out, "--watch="+args[i+1])
			i++
		} else if strings.HasPrefix(args[i], "--watch=") && !statusDigits(strings.TrimPrefix(args[i], "--watch=")) {
			return nil, fmt.Errorf("--watch wants a whole number of seconds")
		} else {
			out = append(out, args[i])
		}
	}
	return out, nil
}

func statusDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func statusSetting(c *taba.Context, name string) string {
	if value, ok := envcompat.LookupEnv(name); ok && value != "" {
		return value
	}
	if c.ConfigRoot == "" {
		// A standalone checkout has no control root; a relative path would
		// read the working directory.
		return ""
	}
	path, err := taba.MachineEnvFile(c.ConfigRoot)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	value, _ := envcompat.LookupMap(name, envcompat.Assignments(data))
	return value
}

func statusTrue(value string) bool {
	switch strings.ToLower(value) {
	case "yes", "true", "1":
		return true
	}
	return false
}

func statusIntervalSetting(c *taba.Context, name string, fallback int) int {
	raw := statusSetting(c, name)
	if raw == "" && name == "WTC_STATUS_WATCH" {
		raw = statusSetting(c, "HARNESS_STATUS_WATCH")
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return fallback
	}
	return value
}
