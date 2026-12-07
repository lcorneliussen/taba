package taba

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The target setup of #580: one project-wide Tailscale Serve default started
// with the service and one devtunnel default kept off, written through
// `project configure tunnel` into <project-root>/.config/tunnels.toml.
func TestProjectConfigureTunnelWritesProjectDefaults(t *testing.T) {
	f := newDerivedFixture(t)
	project, collection, err := f.alpha.tunnelPolicyPaths()
	if err != nil || project == "" {
		t.Fatal("fixture has no project root", err)
	}
	policy, err := readTunnelPolicyFile(project)
	if err != nil {
		t.Fatal(err)
	}
	tailnet, ok := policy.Entries[tunnelKey{"widget", "web", "tailnet"}]
	if !ok || tailnet.Provider != "tailscale" || !tailnet.StartWithService {
		t.Fatal("tailnet project default not written", policy.Entries)
	}
	external, ok := policy.Entries[tunnelKey{"widget", "web", "external"}]
	if !ok || external.Provider != "devtunnel" || external.StartWithService {
		t.Fatal("external project default not written", policy.Entries)
	}
	if _, err := os.Stat(collection); !os.IsNotExist(err) {
		t.Fatal("project configure wrote a collection override", err)
	}
	// Both collections inherit it, each with its own derived values (#582).
	alpha, _ := derivedDefinition(t, f.alpha, "tailnet")
	beta, _ := derivedDefinition(t, f.beta, "tailnet")
	if alpha.Entry.Scope != "project" || beta.Entry.Scope != "project" || alpha.Entry.Policy.Options.ListenerPort == beta.Entry.Policy.Options.ListenerPort {
		t.Fatal("collections did not inherit per-collection project defaults", alpha.Entry, beta.Entry)
	}
}

func TestProjectConfigureTunnelResultAndDisable(t *testing.T) {
	f := newDerivedFixture(t)
	result, err := f.beta.ConfigureProjectTunnel(ProjectTunnelOptions{Service: "web", Name: "external", Disable: true})
	if err != nil {
		t.Fatal(err)
	}
	project, _, _ := f.beta.tunnelPolicyPaths()
	if result.Scope != "project" || result.Policy != project || result.Repo != "widget" || result.Service != "web" || result.Name != "external" || !result.Disabled {
		t.Fatalf("unexpected result %+v", result)
	}
	b, err := json.Marshal(result)
	if err != nil || !strings.Contains(string(b), `"policy":`) || !strings.Contains(string(b), `"items":`) {
		t.Fatal("result JSON lacks the policy path or runtime items", string(b), err)
	}
	policy, err := readTunnelPolicyFile(project)
	if err != nil {
		t.Fatal(err)
	}
	if !policy.Entries[tunnelKey{"widget", "web", "external"}].disabled() {
		t.Fatal("project default not disabled", policy.Entries)
	}
	for _, c := range []*Context{f.alpha, f.beta} {
		if item := derivedItem(t, c, "external"); item.State != "disabled" {
			t.Fatal("collection did not inherit the disabled project default", c.Collection, item.State)
		}
	}
}

// A collection override written through svc tunnel still replaces the project
// default in that collection only; a later project write does not touch it.
func TestProjectConfigureTunnelKeepsCollectionOverridePrecedence(t *testing.T) {
	f := newDerivedFixture(t)
	dir := t.TempDir()
	override := filepath.Join(dir, "override.toml")
	withRegistration := func(name string) string {
		return strings.Replace(derivedExternalDefinition, "start_with_service = false", "start_with_service = false\n[tunnels.widget.web.external.options]\nregistration = \""+name+"\"", 1)
	}
	fixtureFile(t, override, withRegistration("synthetic-override"), 0600)
	if _, err := f.beta.Tunnel(TunnelOptions{Service: "web", Name: "external", Action: "configure", DefinitionFile: override}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.alpha.ConfigureProjectTunnel(ProjectTunnelOptions{Service: "web", Name: "external", DefinitionFile: filepath.Join(dir, "missing.toml")}); err == nil || !strings.Contains(err.Error(), "--definition") {
		t.Fatal("missing definition file not named", err)
	}
	project := filepath.Join(dir, "project.toml")
	fixtureFile(t, project, withRegistration("synthetic-project"), 0600)
	if _, err := f.alpha.ConfigureProjectTunnel(ProjectTunnelOptions{Service: "web", Name: "external", DefinitionFile: project}); err != nil {
		t.Fatal(err)
	}
	alpha, _ := derivedDefinition(t, f.alpha, "external")
	beta, _ := derivedDefinition(t, f.beta, "external")
	if alpha.Entry.Scope != "project" || alpha.Entry.Policy.Options.Registration != "synthetic-project" {
		t.Fatal("alpha did not inherit the new project default", alpha.Entry)
	}
	if beta.Entry.Scope != "collection" || beta.Entry.Policy.Options.Registration != "synthetic-override" {
		t.Fatal("collection override lost precedence", beta.Entry)
	}
}

func TestProjectConfigureTunnelRefusesInvalidRequests(t *testing.T) {
	f := newDerivedFixture(t)
	dir := t.TempDir()
	other := filepath.Join(dir, "other.toml")
	fixtureFile(t, other, strings.ReplaceAll(derivedExternalDefinition, "web.external", "web.other"), 0600)
	for label, opt := range map[string]ProjectTunnelOptions{
		"no name":            {Service: "web", DefinitionFile: other},
		"neither":            {Service: "web", Name: "external"},
		"both":               {Service: "web", Name: "external", DefinitionFile: other, Disable: true},
		"entry not selected": {Service: "web", Name: "external", DefinitionFile: other},
		"unknown service":    {Service: "nope", Name: "external", Disable: true},
		"unknown qualified":  {Service: "widget/nope", Name: "external", Disable: true},
	} {
		if _, err := f.alpha.ConfigureProjectTunnel(opt); err == nil {
			t.Fatal(label, "accepted")
		}
	}
	project, _, _ := f.alpha.tunnelPolicyPaths()
	policy, err := readTunnelPolicyFile(project)
	if err != nil || len(policy.Entries) != 2 {
		t.Fatal("refused request changed the project defaults", policy.Entries, err)
	}
}

// A collection that belongs to no project has nowhere to write a project
// default; the refusal names the collection-scoped alternative.
func TestProjectConfigureTunnelRefusesWithoutProjectRoot(t *testing.T) {
	for _, name := range []string{"WTC_CONFIG_ROOT", "TABA_CONFIG_ROOT", "WTC_PROJECT_ROOT", "TABA_PROJECT_ROOT"} {
		t.Setenv(name, "")
	}
	collection := realPath(t, t.TempDir())
	fixtureFile(t, filepath.Join(collection, "harness/.harness-repos.yml"), "repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n", 0644)
	// Its own configuration folder makes it an ad-hoc collection.
	fixtureFile(t, filepath.Join(collection, ".wtc/config/repos.yml"), "repos: []\n", 0644)
	c, err := OpenCollection(collection)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.ConfigureProjectTunnel(ProjectTunnelOptions{Service: "web", Name: "tailnet", Disable: true})
	if err == nil || !strings.Contains(err.Error(), "no project") || !strings.Contains(err.Error(), "svc tunnel web --name tailnet --action configure") {
		t.Fatal("configured a project default outside a project, or did not name the override", err)
	}
	if c.Project != nil {
		t.Fatal("fixture belongs to a project", c.Project.Root)
	}
	if _, err := os.Stat(filepath.Join(collection, ".config")); !os.IsNotExist(err) {
		t.Fatal("refusal wrote policy", err)
	}
}

func TestProjectTunnelChoiceErrorTemplateIsDefinition(t *testing.T) {
	f := newDerivedFixture(t)
	for _, opt := range []ProjectTunnelOptions{
		{Service: "web", Name: "tailnet"},
		{Service: "widget/web", Name: "tailnet", Disable: true, DefinitionFile: "entry.toml"},
	} {
		_, err := f.alpha.ConfigureProjectTunnel(opt)
		if err == nil {
			t.Fatalf("%+v accepted", opt)
		}
		msg := err.Error()
		for _, want := range []string{"exactly one of --definition", "--disable", "schema = 1", "[tunnels.widget.web.tailnet]", "listener_port"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%+v: message lacks %q:\n%s", opt, want, msg)
			}
		}
		var template []string
		for _, line := range strings.Split(msg, "\n") {
			if strings.HasPrefix(line, "  ") {
				template = append(template, strings.TrimPrefix(line, "  "))
			}
		}
		path := filepath.Join(t.TempDir(), "work", "tailnet.toml")
		filled := strings.NewReplacer("<host node id>", "synthetic-node", "<host>.<tailnet>.ts.net", "host.example.ts.net").Replace(strings.Join(template, "\n"))
		fixtureFile(t, path, filled+"\n", 0600)
		policy, err := readTunnelPolicyFile(path)
		if err != nil {
			t.Fatalf("template does not parse: %v\n%s", err, filled)
		}
		entry, ok := policy.Entries[tunnelKey{"widget", "web", "tailnet"}]
		if !ok || len(policy.Entries) != 1 || entry.Provider != "tailscale" || entry.Mode != "serve" || entry.Options.ListenerPort != 0 {
			t.Fatalf("template is not the one selected entry: %+v", policy.Entries)
		}
	}
	if msg := ProjectTunnelChoiceError("", "web", "tailnet").Error(); !strings.Contains(msg, "[tunnels.<repo>.web.tailnet]") {
		t.Errorf("unresolved repository not left as a placeholder:\n%s", msg)
	}
	msg := ProjectTunnelChoiceError("my.repo", "web", "tail.net").Error()
	var template []string
	for _, line := range strings.Split(msg, "\n") {
		if strings.HasPrefix(line, "  ") {
			template = append(template, strings.TrimPrefix(line, "  "))
		}
	}
	path := filepath.Join(t.TempDir(), "work", "dotted.toml")
	filled := strings.NewReplacer("<host node id>", "synthetic-node", "<host>.<tailnet>.ts.net", "host.example.ts.net").Replace(strings.Join(template, "\n"))
	fixtureFile(t, path, filled+"\n", 0600)
	policy, err := readTunnelPolicyFile(path)
	if _, ok := policy.Entries[tunnelKey{"my.repo", "web", "tail.net"}]; err != nil || !ok || len(policy.Entries) != 1 {
		t.Fatalf("dotted names do not template one entry: %v %+v\n%s", err, policy.Entries, filled)
	}
}
