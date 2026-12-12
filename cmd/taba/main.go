package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/taba"
)

var version = "dev"

type envelope struct {
	OK      bool   `json:"ok"`
	Data    any    `json:"data,omitempty"`
	Summary string `json:"summary,omitempty"`
	Meta    any    `json:"meta,omitempty"`
}

func emit(v envelope, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(v)
	}
	if v.Summary != "" {
		fmt.Fprintln(os.Stdout, v.Summary)
	}
	return nil
}

// doctorToolChecks finds git, mise and the multiplexer the collection uses.
func doctorToolChecks(c *taba.Context) (terminalHost, []map[string]any) {
	var checks []map[string]any
	kind, err := openMultiplexer(c)
	if err != nil {
		checks = append(checks, map[string]any{"name": "multiplexer", "ok": false, "detail": err.Error()})
	}
	multiplexer := newTerminalHost(kind, "")
	for _, name := range []string{"git", "mise", multiplexer.Kind()} {
		path, err := exec.LookPath(name)
		if name == "rex" {
			path, err = rexCommand()
		}
		checks = append(checks, map[string]any{"name": name, "ok": err == nil, "detail": path})
	}
	return multiplexer, checks
}

func main() {
	if version == "dev" {
		if v := moduleVersion(debug.ReadBuildInfo); v != "" {
			version = v
		}
	}
	if err := handOverToDevBuild(); err != nil {
		fmt.Fprintln(os.Stderr, branding.Text("{{command}}:"), err)
		os.Exit(1)
	}
	printRenameNotice(os.Stderr)
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, branding.Text("{{command}}:"), err)
		os.Exit(1)
	}
}
func commandRoot(asJSON *bool) *cobra.Command {
	root := &cobra.Command{Use: branding.Name(), Short: "Worktree collection tools", SilenceUsage: true, SilenceErrors: true}
	root.CompletionOptions.DisableDefaultCmd = true
	root.PersistentFlags().BoolVar(asJSON, "json", false, "Emit a JSON result")
	root.Version = versionLabel()
	return root
}

func run() error {
	var asJSON bool
	root := newRootCommand(&asJSON)
	args, err := normalizeStatusWatchArgs(os.Args[1:])
	if err != nil {
		return err
	}
	root.SetArgs(args)
	return root.Execute()
}

// newRootCommand builds the whole command tree without parsing or executing
// anything, so help, completion and command metadata can be inspected.
func newRootCommand(jsonFlag *bool) *cobra.Command {
	root := commandRoot(jsonFlag)
	taba.CLIVersion = version
	cwd := func() (*taba.Context, error) {
		dir, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		return taba.Discover(dir)
	}
	envCmd := &cobra.Command{Use: "env", Short: "Inspect or set up collection environment", Args: cobra.NoArgs}
	var collection string
	var dryRun bool
	var envAll bool
	var envSkipHooks bool
	var envRunHooks bool
	var envRepairRoots bool
	setupFlags := func(cmd *cobra.Command) {
		envSetupFlags(cmd, &collection, &dryRun, &envAll, &envSkipHooks, &envRunHooks, &envRepairRoots)
	}
	setupFlags(envCmd) // Existing flagged invocations remain compatible.
	setup := &cobra.Command{Use: "setup", Short: "Generate this collection's environment and mise configuration", Args: cobra.NoArgs}
	setupFlags(setup)
	runEnvSetup := func(cmd *cobra.Command, args []string) error {
		if envRepairRoots {
			if envAll || envRunHooks {
				return fmt.Errorf("--repair-generated-roots is single-collection and cannot run hooks")
			}
			return repairGeneratedRoots(collection, dryRun, *jsonFlag)
		}
		if envRunHooks && (!envAll || envSkipHooks) {
			return fmt.Errorf("--run-hooks requires --all and cannot be combined with --skip-hooks")
		}
		invokeHooks := !envSkipHooks && (!envAll || envRunHooks)
		var c *taba.Context
		var err error
		if collection == "" {
			c, err = cwd()
		} else {
			c, err = taba.OpenCollection(collection)
		}
		if err != nil {
			return err
		}
		if envAll {
			if err := c.RequireWorkspace("env setup --all"); err != nil {
				return err
			}
		}
		if !envAll {
			result, err := refreshEnvCollection(c, dryRun, invokeHooks)
			if err != nil {
				return err
			}
			if dryRun && !*jsonFlag {
				printEnvPreview(result)
				return nil
			}
			return emit(envelope{OK: true, Data: result, Summary: envSummary(result)}, *jsonFlag)
		}
		collections, err := c.WorkspaceSweepCollections()
		if err != nil {
			return err
		}
		results := make([]envSweepResult, 0, len(collections))
		failures := 0
		reservedPorts := map[int]bool{}
		for _, dir := range collections {
			item := envSweepResult{Collection: dir}
			target, openErr := taba.OpenCollection(dir)
			if openErr != nil {
				item.Error = openErr.Error()
			} else {
				previewBase := 0
				if dryRun {
					previewBase, openErr = target.PreviewPortBase(reservedPorts)
				}
				if openErr == nil {
					item.envResult, openErr = refreshEnvCollection(target, dryRun, invokeHooks)
					if openErr == nil && dryRun {
						reservedPorts[previewBase] = true
					}
				}
				item.Collection = dir // A failed render returns a zero-value result.
				if openErr != nil {
					item.Error = openErr.Error()
				}
			}
			if item.Error != "" {
				failures++
			}
			results = append(results, item)
			if !*jsonFlag {
				fmt.Printf("=== %s\n", filepath.Base(dir))
				if item.Error != "" {
					fmt.Fprintln(os.Stderr, "error:", item.Error)
				} else if dryRun {
					printEnvPreview(item.envResult)
				} else {
					fmt.Println(envSummary(item.envResult))
				}
			}
		}
		summary := fmt.Sprintf("swept %d collection(s), %d failed", len(results), failures)
		if *jsonFlag {
			if err := emit(envelope{OK: failures == 0, Data: map[string]any{"results": results, "dry_run": dryRun, "failed": failures, "hooks_run": invokeHooks && !dryRun}, Summary: summary}, true); err != nil {
				return err
			}
		} else {
			fmt.Println(summary)
			if !invokeHooks {
				fmt.Println("note: target lifecycle hooks were not run and mise was not trusted")
			}
		}
		if failures > 0 {
			return fmt.Errorf("%d collection(s) failed environment refresh", failures)
		}
		return nil
	}
	envCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !cmd.Flags().Changed("collection") && !cmd.Flags().Changed("dry-run") &&
			!cmd.Flags().Changed("all") && !cmd.Flags().Changed("skip-hooks") &&
			!cmd.Flags().Changed("run-hooks") && !cmd.Flags().Changed("repair-generated-roots") {
			return cmd.Help()
		}
		return runEnvSetup(cmd, args)
	}
	setup.RunE = runEnvSetup
	envCmd.AddCommand(setup)
	addEnvListCommand(envCmd, jsonFlag, cwd)
	addEnvRootCommand(envCmd, jsonFlag)
	addEnvVersionCommand(envCmd, jsonFlag, cwd)
	root.AddCommand(envCmd)
	commands := &cobra.Command{Use: "commands", Short: "List commands and machine-readable metadata", Args: cobra.NoArgs}
	commands.RunE = func(cmd *cobra.Command, args []string) error {
		items := []map[string]string{}
		for _, c := range root.Commands() {
			if c.Hidden || c.Name() == "help" {
				continue
			}
			items = append(items, map[string]string{"name": c.Name(), "description": c.Short})
		}
		if *jsonFlag {
			return emit(envelope{OK: true, Data: items, Summary: fmt.Sprintf("%d commands", len(items))}, true)
		}
		for _, item := range items {
			fmt.Printf("%-12s %s\n", item["name"], item["description"])
		}
		return nil
	}
	root.AddCommand(commands)
	doctor := &cobra.Command{Use: "doctor", Short: "Check this collection's configuration and dependencies", Args: cobra.NoArgs,
		Long: `Check this collection's configuration and dependencies: the registry, git, mise
and herdr, the harness's compatibility range, the CLI version selection, the global taba
selection in mise, conventions still in use, configuration requirements, Bitbucket access,
named tunnels, and setup drift: what add-repo, new or catch-up would still change here
(secrets to link or refused, init hooks that did not complete, skills, MCP and toolchain
renders). Doctor changes nothing.

At a local project's root, doctor checks the project instead: its registry, the
owners in .bare, the shared secrets root, the CLI pin, the project
configuration's conventions and each member collection.

Under OpenClaw, or with --openclaw, doctor checks the OpenClaw gateway on this
host instead, and inside an OpenClaw sandbox the sandbox. --all checks every
collection in the workspace for conventions still in use.`}
	var doctorOpenClaw, doctorAll bool
	var doctorRequirementFlags requirementsFlags
	addRequirementsFlags(doctor, &doctorRequirementFlags)
	doctor.Flags().BoolVar(&doctorOpenClaw, "openclaw", false, "Check the OpenClaw gateway on this host, also from outside an agent's command")
	doctor.Flags().BoolVar(&doctorBitbucketReadProbe, "bitbucket-read-probe", false, "Try one read of each Bitbucket repository through the selected client and read credential (contacts Bitbucket and the credential helper)")
	doctor.Flags().BoolVar(&doctorAll, "all", false, "Check every collection in the workspace for wtc conventions still in use; also works from the workspace root")
	doctor.RunE = func(cmd *cobra.Command, args []string) error {
		if (doctorOpenClaw || currentHost() == openclaw.HostOpenClaw || openclaw.GatewayFromEnv(os.Getenv) != nil) && (len(doctorRequirementFlags.examples) > 0 || doctorRequirementFlags.process) {
			return fmt.Errorf("requirements flags apply only to one local collection")
		}
		if doctorAll {
			if len(doctorRequirementFlags.examples) > 0 || doctorRequirementFlags.process {
				return fmt.Errorf("requirements flags apply only to one local collection")
			}
			if doctorOpenClaw {
				return fmt.Errorf("--all and --openclaw cannot be combined")
			}
			c, err := cwd()
			return runDoctorAll(c, err, *jsonFlag)
		}
		if gw := openclaw.GatewayFromEnv(os.Getenv); gw != nil {
			env := realOpenClawEnv()
			return printDoctor(sandboxChecks(gw, os.Getenv, env), "OpenClaw sandbox diagnostics", *jsonFlag)
		}
		if doctorOpenClaw || currentHost() == openclaw.HostOpenClaw {
			return printDoctor(append(openClawChecks(realOpenClawEnv()), gatewayBitbucketReadChecks()...), "OpenClaw gateway diagnostics", *jsonFlag)
		}
		c, err := cwd()
		if err != nil {
			if dir, wdErr := os.Getwd(); wdErr == nil {
				if p := localProjectAt(dir); p != nil {
					if len(doctorRequirementFlags.examples) > 0 || doctorRequirementFlags.process {
						return fmt.Errorf("--example and --process-environment check one collection; run doctor in a member collection of the project")
					}
					return runProjectDoctor(p, *jsonFlag)
				}
				if checks := adHocFolderChecks(dir); checks != nil {
					return printDoctor(checks, "ad-hoc collections in this folder", *jsonFlag)
				}
			}
			return err
		}
		checks := []map[string]any{{"name": "registry", "ok": len(c.Registry.Repos) > 0 || c.LocalProject(), "detail": fmt.Sprintf("%d repositories", len(c.Registry.Repos))}}
		checks = append(checks, adHocChecks(c)...)
		multiplexer, tools := doctorToolChecks(c)
		checks = append(checks, tools...)
		if budget, low := openPtyReport(multiplexer); budget != "" {
			checks = append(checks, map[string]any{"name": "pty", "ok": !low, "detail": budget})
		}
		if c.Config.Compatibility.Requires != "" {
			checks = append(checks, map[string]any{"name": "compatibility", "ok": compatible(c.Config.Compatibility.Requires, version), "detail": fmt.Sprintf("requires %s; running %s", c.Config.Compatibility.Requires, version)})
		}
		selection := c.VersionSelection()
		checks = append(checks, map[string]any{"name": "version", "ok": len(selection.Drift()) == 0, "detail": versionSelectionSummary(selection)})
		globalPin := c.GlobalPin()
		checks = append(checks, globalPinCheck(globalPin))
		findings, err := c.ConventionFindings()
		if err != nil {
			return err
		}
		findings = append(findings, taba.UserConventionFindings(c.ConfigRoot)...)
		taba.SortConventionFindings(findings)
		checks = append(checks, compatCheck(c), conventionsCheck(findings))
		conventionsRequired := !c.WTCCompat()
		requirements, inventory, err := doctorRequirements(c, doctorRequirementFlags)
		if err != nil {
			return err
		}
		checks = append(checks, requirements)
		checks = append(checks, bitbucketClientCheck(c))
		checks = append(checks, bitbucketReadChecks(c)...)
		tunnelsRow, tunnels := namedTunnelsCheck(c)
		checks = append(checks, tunnelsRow)
		setupRow, drift := setupCheck(c)
		checks = append(checks, setupRow)
		okay := true
		for _, check := range checks {
			if check["name"] == "git" || check["name"] == "registry" || check["name"] == "compatibility" || check["name"] == "requirements" || check["name"] == "conventions" && conventionsRequired {
				if !check["ok"].(bool) {
					okay = false
				}
			}
		}
		if *jsonFlag {
			if err := emit(envelope{OK: okay, Data: checks, Summary: "collection diagnostics"}, true); err != nil {
				return err
			}
			if !okay {
				return fmt.Errorf("required checks failed")
			}
			return nil
		}
		for _, check := range checks {
			state := "ok"
			if !check["ok"].(bool) {
				state = "missing"
				if check["name"] == "pty" {
					state = "low"
				}
				if check["name"] == "conventions" {
					state = "migrate"
				}
				if name, _ := check["name"].(string); strings.HasPrefix(name, "bitbucket-read ") {
					state = "problem"
				}
				if check["name"] == "named-tunnels" {
					state = "problem"
				}
				if check["name"] == "ad-hoc" || check["name"] == "secrets-root" {
					state = "advice"
				}
				if check["name"] == "version" || check["name"] == "setup" {
					state = "drift"
				}
				if check["name"] == "global-pin" {
					state = check["state"].(string)
				}
			}
			fmt.Printf("%-15s %-8s %v\n", check["name"], state, check["detail"])
		}
		printGlobalPinSection(os.Stdout, globalPin)
		printConventionSection(os.Stdout, findings)
		printRequirementsRows(inventory)
		printNamedTunnelSection(os.Stdout, tunnels)
		printSetupSection(os.Stdout, drift)
		if !okay {
			return fmt.Errorf("required checks failed")
		}
		return nil
	}
	root.AddCommand(doctor)
	addConfigCommands(root, jsonFlag)
	root.AddCommand(conventionsCommand(jsonFlag))
	root.AddCommand(promptsCommand(jsonFlag, cwd))
	eject := &cobra.Command{Use: "eject <glob>...", Short: "Copy embedded defaults into the harness for editing", Args: cobra.MinimumNArgs(1)}
	eject.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := cwd()
		if err != nil {
			return err
		}
		paths, err := taba.Eject(c.Harness, args)
		if err != nil {
			return err
		}
		if *jsonFlag {
			return emit(envelope{OK: true, Data: paths, Summary: fmt.Sprintf("ejected %d files", len(paths))}, true)
		}
		fmt.Println(strings.Join(paths, "\n"))
		return nil
	}
	root.AddCommand(eject)
	customize := &cobra.Command{Use: "customize", Short: "Show harness and repository customization points", Args: cobra.NoArgs}
	customize.RunE = func(cmd *cobra.Command, args []string) error {
		guide, err := taba.ReadDefault("instructions/customize.md")
		if err != nil {
			return err
		}
		if *jsonFlag {
			return emit(envelope{OK: true, Data: map[string]string{"guide": string(guide)}, Summary: "customization guide"}, true)
		}
		_, err = os.Stdout.Write(guide)
		return err
	}
	root.AddCommand(customize)
	addPRCommands(root, jsonFlag)
	addHostCommands(root, jsonFlag)
	addOpenClawCommands(root)
	addRegistryCommands(root, jsonFlag)
	addRepoBaseCommands(root, jsonFlag)
	addMCPCommands(root, jsonFlag)
	addSecretsCommands(root, jsonFlag)
	addAgentEnvCommand(root, jsonFlag)
	addSkillsCommands(root, jsonFlag)
	addReviewCommands(root, jsonFlag)
	addInitCommand(root, jsonFlag)
	addNewCommand(root, jsonFlag)
	addAddRepoCommand(root, jsonFlag)
	addRetireCommand(root, jsonFlag)
	addCatchUpCommand(root, jsonFlag)
	addStatusCommand(root, jsonFlag)
	addOpenCommand(root, jsonFlag)
	addBrowseCommand(root, jsonFlag)
	addRuntimeCommands(root, jsonFlag)
	addProjectCommand(root, jsonFlag)
	addHarnessCommands(root, jsonFlag)
	addReleaseNotesCommand(root, jsonFlag)
	addUpgradeCommand(root, jsonFlag)
	addDevCommands(root, jsonFlag)
	installHelp(root)
	return root
}

func compatible(requirement, actual string) bool {
	constraint, err := semver.NewConstraint(requirement)
	if err != nil {
		return false
	}
	// Dev builds past a release are prereleases of the next patch
	// (0.1.40-dev.3); they sit inside the same ranges as the releases around them.
	constraint.IncludePrerelease = true
	v, err := semver.NewVersion(actual)
	if err != nil {
		return false
	}
	return constraint.Check(v)
}
