package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/taba"
)

// projectCLI runs the project, projects and svc command groups in-process
// from dir, returning what they wrote to the process's stdout and stderr, as
// in production: cobra's writers are left unset.
func projectCLI(t *testing.T, dir string, args ...string) (string, string, error) {
	t.Helper()
	t.Chdir(dir)
	var asJSON bool
	root := &cobra.Command{Use: "taba", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "")
	addRuntimeCommands(root, &asJSON)
	addProjectsCommand(root, &asJSON)
	addProjectCommand(root, &asJSON)
	root.SetArgs(args)
	capture := func(stream **os.File) func() string {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		previous := *stream
		*stream = w
		var buf bytes.Buffer
		done := make(chan struct{})
		go func() { _, _ = io.Copy(&buf, r); close(done) }()
		return func() string { *stream = previous; w.Close(); <-done; return buf.String() }
	}
	stdout, stderr := capture(&os.Stdout), capture(&os.Stderr)
	runErr := root.Execute()
	return stdout(), stderr(), runErr
}

func TestProjectConfigureTunnelCommandShape(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"project", "--help"}, {"project", "configure", "--help"}, {"project", "configure", "tunnel", "--help"}} {
		if _, _, err := projectCLI(t, dir, args...); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	help, _, _ := projectCLI(t, dir, "project", "configure", "tunnel", "--help")
	for _, want := range []string{"<service> <name>", ".config/tunnels.toml", "--definition", "--disable", "svc tunnel", "schema = 1", "[tunnels.<repo>.<service>.<name>]", "template"} {
		if !strings.Contains(help, want) {
			t.Errorf("project configure tunnel help lacks %q:\n%s", want, help)
		}
	}
	for label, args := range map[string][]string{
		"no name":      {"project", "configure", "tunnel", "web", "--disable"},
		"extra arg":    {"project", "configure", "tunnel", "web", "tailnet", "extra", "--disable"},
		"neither":      {"project", "configure", "tunnel", "web", "tailnet"},
		"both":         {"project", "configure", "tunnel", "web", "tailnet", "--disable", "--definition", "entry.toml"},
		"unknown kind": {"project", "configure", "widget", "web", "tailnet", "--disable"},
	} {
		if _, _, err := projectCLI(t, dir, args...); err == nil {
			t.Errorf("%s accepted: %v", label, args)
		}
	}
	if _, _, err := projectCLI(t, dir, "project", "configure", "tunnel", "web", "tailnet"); err == nil || !strings.Contains(err.Error(), "exactly one of --definition") || !strings.Contains(err.Error(), "--disable") || !strings.Contains(err.Error(), "schema = 1") || !strings.Contains(err.Error(), "[tunnels.<repo>.web.tailnet]") {
		t.Errorf("missing choice not explained: %v", err)
	}
}

// `projects` stays its own command, the listing shortcut, beside the `project`
// group: the gateway listing under OpenClaw or with WTC_GATEWAY_GIT set,
// `project list` elsewhere.
func TestProjectAndProjectsStayDistinct(t *testing.T) {
	var asJSON bool
	root := &cobra.Command{Use: "taba"}
	addProjectsCommand(root, &asJSON)
	addProjectCommand(root, &asJSON)
	for name, want := range map[string]string{"project": "project", "projects": "projects"} {
		cmd, _, err := root.Find([]string{name})
		if err != nil || cmd.Name() != want {
			t.Fatalf("%s resolves to %v (%v)", name, cmd, err)
		}
	}
	projects, _, _ := root.Find([]string{"projects"})
	if len(projects.Commands()) != 0 || !strings.Contains(projects.Short, "OpenClaw") {
		t.Fatal("projects changed shape", projects.Short)
	}
}

// --project keeps working for scripts written since 0.2.5, hidden from help
// and pointing to the project command.
func TestSvcTunnelProjectFlagIsDeprecated(t *testing.T) {
	var asJSON bool
	root := &cobra.Command{Use: "taba"}
	addRuntimeCommands(root, &asJSON)
	tunnel, _, err := root.Find([]string{"svc", "tunnel"})
	if err != nil || tunnel.Name() != "tunnel" {
		t.Fatal(err)
	}
	flag := tunnel.Flags().Lookup("project")
	if flag == nil || !flag.Hidden || !strings.Contains(flag.Deprecated, "project configure tunnel") {
		t.Fatalf("--project is not a hidden deprecated flag: %+v", flag)
	}
	if strings.Contains(tunnel.Long, "--project") || !strings.Contains(tunnel.Long, "project configure tunnel") {
		t.Fatalf("svc tunnel help still documents --project:\n%s", tunnel.Long)
	}
	dir := t.TempDir()
	help, _, _ := projectCLI(t, dir, "svc", "tunnel", "--help")
	if strings.Contains(help, "--project") {
		t.Fatalf("svc tunnel --help lists --project:\n%s", help)
	}
}

// Outside a collection the command fails before writing anything and, with
// --json, reports the failure as an envelope.
func TestProjectConfigureTunnelOutsideCollection(t *testing.T) {
	for _, name := range []string{"WTC_CONFIG_ROOT", "TABA_CONFIG_ROOT", "WTC_PROJECT_ROOT", "TABA_PROJECT_ROOT"} {
		t.Setenv(name, "")
	}
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".taba", "config"), 0755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{".taba/project.toml": "schema_version = 1\nmode = 'local'\n", ".taba/config/repos.yml": "repos: []\n"} {
		if err := os.WriteFile(filepath.Join(project, path), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := projectCLI(t, project, "project", "configure", "tunnel", "widget/web", "tailnet", "--disable")
	if err == nil || !strings.Contains(err.Error(), "in one of this project's collections") {
		t.Fatalf("project root without a collection: %v", err)
	}
	out, _, err := projectCLI(t, project, "project", "configure", "tunnel", "widget/web", "tailnet", "--disable", "--json")
	var envelope struct {
		OK bool `json:"ok"`
	}
	if err == nil || json.Unmarshal([]byte(out), &envelope) != nil || envelope.OK {
		t.Fatalf("--json failure: %q %v", out, err)
	}
	if _, statErr := os.Stat(filepath.Join(project, ".config")); !os.IsNotExist(statErr) {
		t.Fatal("refusal wrote policy")
	}
}

// projectWorkspace is a workspace of local bare owners whose project root is
// the workspace folder, with one collection that checks out widget, whose
// committed task file declares the web service.
func projectWorkspace(t *testing.T) (root, collection string) {
	t.Helper()
	for _, name := range []string{"WTC_CONFIG_ROOT", "TABA_CONFIG_ROOT", "WTC_PROJECT_ROOT", "TABA_PROJECT_ROOT"} {
		t.Setenv(name, "")
	}
	t.Setenv("WTC_HARNESS_REPO", "agent-harness")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	source := func(name string) string { return filepath.Join(root, "source-"+name) }
	write(filepath.Join(source("agent-harness"), ".harness-repos.yml"), "repos:\n  - name: agent-harness\n    remote: "+source("agent-harness")+"\n    default_ref: origin/main\n  - name: widget\n    remote: "+source("widget")+"\n    default_ref: origin/main\n    port_offset: 1\n")
	write(filepath.Join(source("agent-harness"), "wtc.toml"), "[runtime]\nbackend = \"dekit\"\n")
	write(filepath.Join(source("widget"), ".harness", "dekit.tasks.yaml"), "tasks:\n web/server:\n  cmd: [sh, -c, 'sleep 60']\n  x-wtc: {port_env: WIDGET_PORT}\n")
	for _, name := range []string{"agent-harness", "widget"} {
		git("-C", source(name), "init", "-q", "-b", "main")
		git("-C", source(name), "add", "-A")
		git("-C", source(name), "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
		bare := filepath.Join(root, ".bare", name+".git")
		git("init", "-q", "--bare", bare)
		git("--git-dir="+bare, "remote", "add", "origin", source(name))
		git("--git-dir="+bare, "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
	}
	main := filepath.Join(root, "main")
	git("--git-dir="+filepath.Join(root, ".bare", "agent-harness.git"), "worktree", "add", "-q", "--detach", filepath.Join(main, "harness"), "origin/main")
	owner, err := taba.OpenCollection(main)
	if err != nil {
		t.Fatal(err)
	}
	made, err := owner.NewCollection(taba.NewOptions{Slug: "alpha", Repos: []string{"widget"}})
	if err != nil {
		t.Fatal(err)
	}
	return root, made.Collection
}

func TestProjectConfigureTunnelThroughTheCLI(t *testing.T) {
	root, collection := projectWorkspace(t)
	policy := filepath.Join(root, ".config", "tunnels.toml")
	// A relative --definition resolves against the working directory.
	entry := "schema = 1\n[tunnels.widget.web.external]\nprovider = \"devtunnel\"\nmode = \"persistent\"\naccess = \"public\"\nstart_with_service = false\n"
	if err := os.WriteFile(filepath.Join(collection, "external.toml"), []byte(entry), 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err := projectCLI(t, collection, "project", "configure", "tunnel", "web", "external", "--definition", "external.toml", "--json")
	var result struct {
		OK   bool `json:"ok"`
		Data struct {
			Scope, Policy, Repo, Service, Name string
			Disabled                           bool
			Items                              []struct {
				Repo       string `json:"repo"`
				Managed    bool   `json:"managed_tunnel"`
				TunnelName string `json:"tunnel_name"`
			}
		} `json:"data"`
	}
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || !result.OK {
		t.Fatalf("configure: %q %v", out, err)
	}
	if d := result.Data; d.Scope != "project" || d.Policy != policy || d.Repo != "widget" || d.Service != "web" || d.Name != "external" || d.Disabled {
		t.Fatalf("unexpected result %+v", d)
	}
	inherited := false
	for _, item := range result.Data.Items {
		inherited = inherited || item.Managed && item.Repo == "widget" && item.TunnelName == "external"
	}
	if !inherited {
		t.Fatalf("result lacks the collection's inherited external tunnel: %+v", result.Data.Items)
	}
	written, err := os.ReadFile(policy)
	if err != nil || !strings.Contains(string(written), "[tunnels.widget.web.external]") || !strings.Contains(string(written), "devtunnel") {
		t.Fatalf("project policy: %q %v", written, err)
	}
	if _, err := os.Stat(filepath.Join(collection, ".config", "tunnels.toml")); !os.IsNotExist(err) {
		t.Fatal("wrote a collection override", err)
	}
	out, _, err = projectCLI(t, collection, "project", "configure", "tunnel", "widget/web", "external", "--disable")
	if err != nil || !strings.Contains(out, "widget/web/external disabled in "+policy) {
		t.Fatalf("disable: %q %v", out, err)
	}
	if written, _ = os.ReadFile(policy); !strings.Contains(string(written), "enabled = false") {
		t.Fatalf("disable not written: %s", written)
	}
	// A mistyped service is refused, not written as a default nothing matches.
	if _, _, err = projectCLI(t, collection, "project", "configure", "tunnel", "wbe", "external", "--disable"); err == nil || !strings.Contains(err.Error(), "not a service of this collection") {
		t.Fatalf("mistyped service: %v", err)
	}
	if again, _ := os.ReadFile(policy); string(again) != string(written) {
		t.Fatal("refusal changed the project policy")
	}
	// The deprecated svc tunnel --project still writes the project default;
	// like every svc tunnel definition, it takes an absolute path.
	out, notice, err := projectCLI(t, collection, "svc", "tunnel", "web", "--name", "external", "--action", "configure", "--definition", filepath.Join(collection, "external.toml"), "--project", "--json")
	if err != nil {
		t.Fatal("deprecated --project:", err)
	}
	if !strings.Contains(notice, "--project has been deprecated, use ") || !strings.Contains(notice, " project configure tunnel <service> <name>") || strings.Contains(out, "deprecated") || json.Unmarshal([]byte(out), &result) != nil || !result.OK {
		t.Fatalf("deprecation notice must go to stderr and keep --json stdout clean: stdout %q, stderr %q", out, notice)
	}
	if written, _ = os.ReadFile(policy); strings.Contains(string(written), "enabled = false") || !strings.Contains(string(written), "devtunnel") {
		t.Fatalf("deprecated --project did not write the project default: %s", written)
	}
}
