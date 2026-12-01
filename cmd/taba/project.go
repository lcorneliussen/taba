package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/wtc"
)

// addProjectCommand adds the singular project group: configuration every
// collection of the project inherits. The plural projects group is the
// OpenClaw gateway listing and stays separate.
func addProjectCommand(root *cobra.Command, asJSON *bool) {
	project := &cobra.Command{Use: "project", Short: "Configure defaults every collection of this project inherits",
		Long: branding.Text(`Configure defaults that every collection of this project inherits, written to
the project root's .config folder. A collection's own configuration still
overrides them. Run it in any collection of the project.

{{command}} projects is a different command: under OpenClaw it lists the
gateway's projects.`),
		Args: cobra.NoArgs}
	configure := &cobra.Command{Use: "configure", Short: "Write a project default", Args: cobra.NoArgs}

	var opt wtc.ProjectTunnelOptions
	tunnel := &cobra.Command{Use: "tunnel <service> <name>", Short: "Write a named tunnel every collection inherits",
		Long: branding.Text(`Write the named tunnel <name> for <service> to <project-root>/.config/tunnels.toml.
Every collection of the project inherits it; a collection's own entry with the
same name replaces it there.

--definition reads a TOML file holding exactly that one complete entry, such as
[tunnels.<repo>.<service>.<name>]. --disable writes enabled = false instead, so
no collection runs the inherited tunnel until a collection override turns it on.

A project default may omit a Tailscale Serve listener_port, which then follows
each collection's service port, or a persistent devtunnel registration, which
then gets a stable per-collection name.

This only writes the default. Collection overrides, and registering, starting,
stopping, unregistering or reconciling a tunnel, stay with
{{command}} svc tunnel <service> --name <name> --action ...`),

		Example: branding.Text(`  {{command}} project configure tunnel widget/web tailnet --definition tailnet.toml
  {{command}} project configure tunnel widget/web external --definition external.toml
  {{command}} project configure tunnel widget/web external --disable
  {{command}} svc tunnel widget/web --name tailnet`),

		Args: cobra.ExactArgs(2)}
	tunnel.Flags().StringVar(&opt.DefinitionFile, "definition", "", "TOML file containing the one complete named entry")
	tunnel.Flags().BoolVar(&opt.Disable, "disable", false, "Write enabled = false: no collection runs the inherited tunnel")
	tunnel.RunE = func(cmd *cobra.Command, args []string) error {
		opt.Service, opt.Name = args[0], args[1]
		result, err := configureProjectTunnel(opt)
		if *asJSON {
			summary := projectTunnelSummary(result, err)
			if emitErr := emit(envelope{OK: err == nil, Data: result, Summary: summary}, true); emitErr != nil {
				return emitErr
			}
		}
		if err != nil {
			return err
		}
		if !*asJSON {
			fmt.Println(projectTunnelSummary(result, nil))
			fmt.Print(wtc.RuntimeText(result.Items))
		}
		return nil
	}
	configure.AddCommand(tunnel)
	project.AddCommand(configure)
	root.AddCommand(project)
}

func configureProjectTunnel(opt wtc.ProjectTunnelOptions) (wtc.ProjectTunnelResult, error) {
	result := wtc.ProjectTunnelResult{Scope: "project", Name: opt.Name, Disabled: opt.Disable}
	if opt.Disable == (opt.DefinitionFile != "") {
		return result, fmt.Errorf("give either --definition <file> with the complete entry or --disable")
	}
	c, err := startContext()
	if err != nil {
		if cwd, cwdErr := os.Getwd(); cwdErr == nil {
			if location, locErr := wtc.DiscoverLocation(cwd); locErr == nil && location.Kind == wtc.LocationProject {
				return result, fmt.Errorf(branding.Text("run {{command}} project configure tunnel in one of this project's collections, which resolves %s to its repository: %w"), opt.Service, err)
			}
		}
		return result, err
	}
	return c.ConfigureProjectTunnel(opt)
}

func projectTunnelSummary(result wtc.ProjectTunnelResult, err error) string {
	if err != nil {
		return err.Error()
	}
	entry := result.Repo + "/" + result.Service + "/" + result.Name
	if result.Disabled {
		return fmt.Sprintf("Project default %s disabled in %s: no collection runs it unless its own entry turns it on.", entry, result.Policy)
	}
	return fmt.Sprintf("Project default %s written to %s: every collection inherits it unless it has its own entry.", entry, result.Policy)
}
