package taba

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"taba.sh/taba/internal/branding"
)

// ProjectTunnelOptions selects one named project tunnel default: a complete
// definition read from DefinitionFile, or Disable for an `enabled = false`
// entry that turns the inherited default off in each collection without an
// entry of its own.
type ProjectTunnelOptions struct {
	Service        string
	Name           string
	DefinitionFile string
	Disable        bool
}

// ProjectTunnelResult reports a project default write: the project policy file,
// the entry, and this collection's named tunnels afterwards. A refused write
// still names the policy file once the project is known, but leaves it as it was.
type ProjectTunnelResult struct {
	RuntimeResult
	Scope    string `json:"scope"`
	Policy   string `json:"policy"`
	Repo     string `json:"repo"`
	Service  string `json:"service"`
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
}

// ConfigureProjectTunnel writes one named entry of the receiving project's
// .config/tunnels.toml, which every collection of the project inherits unless
// it has its own override. It runs from a member collection, which resolves
// the service to its registered repository, and shares the one desired-policy
// writer with collection overrides.
func (c *Context) ConfigureProjectTunnel(opt ProjectTunnelOptions) (ProjectTunnelResult, error) {
	result := ProjectTunnelResult{RuntimeResult: RuntimeResult{Root: c.runtimeRoot(), Action: "project-tunnel", Items: []RuntimeItem{}}, Scope: "project", Name: opt.Name, Disabled: opt.Disable}
	if opt.Name == "" {
		return result, fmt.Errorf("name the project tunnel default")
	}
	project, _, err := c.tunnelPolicyPaths()
	if err != nil {
		return result, err
	}
	if project == "" {
		return result, fmt.Errorf(branding.Text("this collection belongs to no project, so there is no project default to write; configure this collection's override with {{command}} svc tunnel %s --name %s --action configure"), opt.Service, opt.Name)
	}
	result.Policy = project
	repo, service, err := c.runtimeServiceRepo(opt.Service, true)
	if err != nil {
		return result, err
	}
	result.Repo, result.Service = repo.repo, service
	if opt.Disable == (opt.DefinitionFile != "") {
		return result, ProjectTunnelChoiceError(repo.repo, service, opt.Name)
	}
	// Resolution falls back to the only repository, so a mistyped service
	// would otherwise get a default that never matches, and the intended
	// entry would stay as it was. Discovery does not source the env files.
	plan, _, err := c.runtimePlanResolving("dekit", false, false)
	if err != nil {
		return result, err
	}
	if !declaredTunnelServices(plan)[repo.repo+"/"+service] {
		return result, fmt.Errorf(branding.Text("%s/%s is not a service of this collection: run this in a collection that declares it, or enlist it with {{command}} svc add"), repo.dir, service)
	}
	tunnel := TunnelOptions{Service: opt.Service, Name: opt.Name, Action: "disable", Project: true}
	if !opt.Disable {
		tunnel.Action = "configure"
		if tunnel.DefinitionFile, err = filepath.Abs(opt.DefinitionFile); err != nil {
			return result, err
		}
		// A missing file would otherwise read as an empty policy.
		if info, err := os.Stat(tunnel.DefinitionFile); err != nil || !info.Mode().IsRegular() {
			return result, fmt.Errorf("--definition %s is not a readable file", opt.DefinitionFile)
		}
	}
	run, err := c.Tunnel(tunnel)
	result.RuntimeResult = run
	result.Action = "project-tunnel"
	return result, err
}

func ProjectTunnelChoiceError(repo, service, name string) error {
	if repo == "" {
		repo = "<repo>"
	}
	if service == "" {
		service = "<service>"
	}
	if name == "" {
		name = "<name>"
	}
	table := "tunnels." + projectTunnelKeyPart(repo) + "." + projectTunnelKeyPart(service) + "." + projectTunnelKeyPart(name)
	return fmt.Errorf(`give exactly one of --definition <file> with the complete entry or --disable.
The file is a tunnel policy document holding schema = 1 and exactly one
[%[1]s] table, such as

  schema = 1
  [%[1]s]
  provider = "tailscale"
  mode = "serve"
  access = "tailnet"
  start_with_service = true
  [%[1]s.inputs]
  socket = "/var/run/tailscaled.socket"
  node_id = "<host node id>"
  dns_name = "<host>.<tailnet>.ts.net"

A project default may leave out options.listener_port: each collection then
listens on its own service port.`, table)
}

var projectTunnelBareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func projectTunnelKeyPart(part string) string {
	if projectTunnelBareKey.MatchString(part) || strings.HasPrefix(part, "<") {
		return part
	}
	return strconv.Quote(part)
}
