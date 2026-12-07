package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/taba"
)

// addProjectCommand adds the singular project group: read-only inspection of
// the project a directory belongs to, and configuration every collection of
// the project inherits. The plural projects command is its listing shortcut.
func addProjectCommand(root *cobra.Command, asJSON *bool) {
	project := &cobra.Command{Use: "project", Short: "Inspect this project and configure defaults its collections inherit",
		Long: branding.Text(`A {{command}} project is a named set of repositories that collections work in.
Its root marks the project; a registry lists those repositories, kept at the
root or read from the project's own repository. A directory is one of:

  project root        the project's own folder, outside any collection
  member collection   a collection that belongs to a project
  ad-hoc collection   a standalone collection with its own registry
  uninitialized       none of these

Malformed or contradictory project metadata is reported as conflict or
incomplete, and list and show fail there rather than guess.

list and show only read: they fetch nothing, create no descriptor and adopt
no checkout. Locally they know the project enclosing the current directory;
there is no machine-wide list of projects. Under OpenClaw, list shows the
gateway's configured projects instead, as it does in a sandbox whose
WTC_GATEWAY_GIT names the gateway's service.

configure writes defaults to the project root's .config folder; a
collection's own configuration still overrides them.

init sets a project up where it runs; it is the same command as
{{command}} init. One standalone ad-hoc collection is {{command}} new --standalone.`),
		Args: cobra.NoArgs}
	project.AddCommand(projectListCommand(asJSON), projectShowCommand(asJSON), initCommand("init [directory]", asJSON))
	configure := &cobra.Command{Use: "configure", Short: "Write a project default", Args: cobra.NoArgs}

	var opt taba.ProjectTunnelOptions
	tunnel := &cobra.Command{Use: "tunnel <service> <name>", Short: "Write a named tunnel every collection inherits",
		Long: branding.Text(`Write the named tunnel <name> for <service> to <project-root>/.config/tunnels.toml.
Every collection of the project inherits it; a collection's own entry with the
same name replaces it there.

--definition reads a tunnel policy document holding exactly that one complete
entry: schema = 1 and one [tunnels.<repo>.<service>.<name>] table with
provider, mode, access and, as the provider needs them, inputs and options.
Run it without --definition for a template. --disable writes enabled = false instead, so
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
	tunnel.Flags().StringVar(&opt.DefinitionFile, "definition", "", "Tunnel policy document: schema = 1 and the one [tunnels.<repo>.<service>.<name>] entry")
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
			fmt.Print(taba.RuntimeText(result.Items))
		}
		return nil
	}
	configure.AddCommand(tunnel)
	project.AddCommand(configure)
	root.AddCommand(project)
}

func projectListCommand(asJSON *bool) *cobra.Command {
	return &cobra.Command{Use: "list", Short: "List projects: the enclosing local one, or the gateway's under OpenClaw or WTC_GATEWAY_GIT",
		Long: branding.Text(`List projects. Locally the listing omits repositories; project show prints them.

Locally this is the project that encloses the current directory, found from
anywhere under its root, including its collections. {{command}} keeps no
machine-wide record of projects and does not scan for them, so the list has
at most one entry and says so. An ad-hoc collection or an uninitialized
directory lists none.

Under OpenClaw, or in a sandbox whose WTC_GATEWAY_GIT names the gateway's
service, it lists the gateway's configured projects and their repositories,
as {{command}} projects does.`),
		Example: branding.Text(`  {{command}} project list
  {{command}} project list --json`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return runProjectList(*asJSON) }}
}

func projectShowCommand(asJSON *bool) *cobra.Command {
	return &cobra.Command{Use: "show", Short: "Show where this directory sits and the repositories its registry lists",
		Long: branding.Text(`Show the current directory's place in the project model (project root, member
collection, ad-hoc collection or uninitialized), the enclosing project's root
and mode, the registry that governs the directory and the repositories it
lists. In an ad-hoc collection that registry is the collection's own. A
conflicting or incomplete location fails.

It only reads local files and, when the registry lives in the project
repository's bare owner, a commit of that owner; it fetches nothing.`),
		Example: branding.Text(`  {{command}} project show
  {{command}} project show --json`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return runProjectShow(*asJSON) }}
}

// runProjectList is project list and bare projects. Under OpenClaw, or
// wherever WTC_GATEWAY_GIT names the gateway's sandbox Git service, the
// gateway is the source; everywhere else local discovery is.
func runProjectList(asJSON bool) error {
	if gatewayProjectSource() {
		return runGatewayProjects(asJSON)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	inspection, err := taba.InspectProject(cwd, false)
	list := localProjectList{Source: inspection.Source, Scope: inspection.Scope, Directory: inspection.Directory, Location: inspection.Location, Collection: inspection.Collection, SharedOwners: inspection.SharedOwners, Projects: []taba.LocalProject{}}
	if inspection.Project != nil {
		list.Projects = append(list.Projects, *inspection.Project)
	}
	return emitInspection(list, localProjectListSummary(list, err), err, asJSON)
}

func gatewayProjectSource() bool {
	return currentHost() == openclaw.HostOpenClaw || openclaw.GatewayFromEnv(os.Getenv) != nil
}

func runProjectShow(asJSON bool) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	inspection, err := taba.InspectProject(cwd, true)
	return emitInspection(inspection, projectShowSummary(inspection, err), err, asJSON)
}

// emitInspection reports a conflicting or incomplete location as a failure:
// the JSON envelope still carries what was found, and text mode returns the
// location and error as the command's error.
func emitInspection(data any, summary string, err error, asJSON bool) error {
	if asJSON {
		if emitErr := emit(envelope{OK: err == nil, Data: data, Summary: summary}, true); emitErr != nil {
			return emitErr
		}
		return err
	}
	if err != nil {
		return errors.New(summary)
	}
	return emit(envelope{OK: true, Summary: summary}, false)
}

// localProjectList is the local listing. Source and scope tell it apart from
// the gateway listing, whose JSON is unchanged.
type localProjectList struct {
	Source       string              `json:"source"`
	Scope        string              `json:"scope"`
	Directory    string              `json:"directory"`
	Location     taba.LocationKind   `json:"location"`
	Collection   string              `json:"collection,omitempty"`
	SharedOwners string              `json:"shared_owners,omitempty"`
	Projects     []taba.LocalProject `json:"projects"`
}

func locationError(kind taba.LocationKind, err error) string {
	return fmt.Sprintf("This directory's project location is %s: %v", kind, err)
}

const localScopeNote = "Only the project enclosing this directory is known locally; {{command}} keeps no machine-wide project list."

func localProjectListSummary(list localProjectList, err error) string {
	if err != nil {
		return locationError(list.Location, err)
	}
	var b strings.Builder
	switch {
	case len(list.Projects) > 0:
		p := list.Projects[0]
		fmt.Fprintf(&b, "%s (%s project) at %s — %s\n", p.Name, p.Mode, p.Root, locationPhrase(list.Location, list.Collection))
		b.WriteString(branding.Text("Its repositories: {{command}} project show.\n"))
	case list.Location == taba.LocationAdHoc:
		fmt.Fprintf(&b, "No project: %s is a standalone ad-hoc collection with its own registry.\n", list.Collection)
		b.WriteString(branding.Text("Its repositories: {{command}} project show.\n"))
	default:
		b.WriteString(uninitializedText(list.SharedOwners))
	}
	b.WriteString(branding.Text(localScopeNote))
	return b.String()
}

func projectShowSummary(inspection taba.ProjectInspection, err error) string {
	if err != nil {
		return locationError(inspection.Location, err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Location: %s\n", locationPhrase(inspection.Location, inspection.Collection))
	if inspection.Location == taba.LocationUninitialized {
		b.WriteString(uninitializedText(inspection.SharedOwners))
		b.WriteString(branding.Text(localScopeNote))
		return b.String()
	}
	if p := inspection.Project; p != nil {
		fmt.Fprintf(&b, "Project:  %s (%s) at %s\n", p.Name, p.Mode, p.Root)
		if p.Harness != "" {
			fmt.Fprintf(&b, "Harness:  %s\n", p.Harness)
		}
		if p.Registry != "" {
			fmt.Fprintf(&b, "Registry: %s\n", p.Registry)
		}
	} else {
		b.WriteString("Project:  none (ad hoc)\n")
	}
	if inspection.RegistryError != "" {
		fmt.Fprintf(&b, "Repositories unavailable: %s", inspection.RegistryError)
		return b.String()
	}
	if len(inspection.Repos) == 0 {
		b.WriteString("Repositories: none listed yet")
		return b.String()
	}
	b.WriteString("Repositories:")
	for _, r := range inspection.Repos {
		role := ""
		if r.Role != "" {
			role = " — " + r.Role
		}
		fmt.Fprintf(&b, "\n  %s  %s%s", r.Name, r.Remote, role)
	}
	return b.String()
}

func locationPhrase(kind taba.LocationKind, collection string) string {
	switch kind {
	case taba.LocationProject:
		return "project root"
	case taba.LocationCollection:
		return "member collection " + collection
	case taba.LocationAdHoc:
		return "ad-hoc collection " + collection
	case taba.LocationUninitialized:
		return "uninitialized"
	}
	return string(kind)
}

func uninitializedText(sharedOwners string) string {
	text := branding.Text(`This directory is not in a {{command}} project or collection. Run this from a
project root or one of its collections, or set a project up with
{{command}} init, which offers what fits here. One standalone ad-hoc
collection is {{command}} new --standalone.
`)
	if sharedOwners != "" {
		text += fmt.Sprintf(branding.Text(`%s holds shared owners in .bare/ but records no project harness. If it is a
project root, {{command}} env root --harness <owner> records it from there.
`), sharedOwners)
	}
	return text
}

func configureProjectTunnel(opt taba.ProjectTunnelOptions) (taba.ProjectTunnelResult, error) {
	result := taba.ProjectTunnelResult{Scope: "project", Name: opt.Name, Disabled: opt.Disable}
	c, err := startContext()
	if err != nil {
		if opt.Disable == (opt.DefinitionFile != "") {
			service := opt.Service
			if _, name, ok := strings.Cut(service, "/"); ok {
				service = name
			}
			return result, taba.ProjectTunnelChoiceError("", service, opt.Name)
		}
		if cwd, cwdErr := os.Getwd(); cwdErr == nil {
			if location, locErr := taba.DiscoverLocation(cwd); locErr == nil && location.Kind == taba.LocationProject {
				return result, fmt.Errorf(branding.Text("run {{command}} project configure tunnel in one of this project's collections, which resolves %s to its repository: %w"), opt.Service, err)
			}
		}
		return result, err
	}
	return c.ConfigureProjectTunnel(opt)
}

func projectTunnelSummary(result taba.ProjectTunnelResult, err error) string {
	if err != nil {
		return err.Error()
	}
	entry := result.Repo + "/" + result.Service + "/" + result.Name
	if result.Disabled {
		return fmt.Sprintf("Project default %s disabled in %s: no collection runs it unless its own entry turns it on.", entry, result.Policy)
	}
	return fmt.Sprintf("Project default %s written to %s: every collection inherits it unless it has its own entry.", entry, result.Policy)
}
