package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// projectCLI runs the project, projects and svc command groups in-process
// from dir, returning stdout, cobra's own output (help) and the error.
func projectCLI(t *testing.T, dir string, args ...string) (string, string, error) {
	t.Helper()
	t.Chdir(dir)
	var asJSON bool
	root := &cobra.Command{Use: "taba", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "")
	addRuntimeCommands(root, &asJSON)
	addProjectsCommand(root, &asJSON)
	addProjectCommand(root, &asJSON)
	var help bytes.Buffer
	root.SetArgs(args)
	root.SetOut(&help)
	root.SetErr(&help)
	stdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := root.Execute()
	os.Stdout = stdout
	w.Close()
	out, _ := io.ReadAll(r)
	return string(out), help.String(), runErr
}

func TestProjectConfigureTunnelCommandShape(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"project", "--help"}, {"project", "configure", "--help"}, {"project", "configure", "tunnel", "--help"}} {
		if _, _, err := projectCLI(t, dir, args...); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	_, help, _ := projectCLI(t, dir, "project", "configure", "tunnel", "--help")
	for _, want := range []string{"<service> <name>", ".config/tunnels.toml", "--definition", "--disable", "svc tunnel"} {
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
	if _, _, err := projectCLI(t, dir, "project", "configure", "tunnel", "web", "tailnet"); err == nil || !strings.Contains(err.Error(), "--definition") || !strings.Contains(err.Error(), "--disable") {
		t.Errorf("missing choice not explained: %v", err)
	}
}

// `projects` stays the OpenClaw gateway listing; `project` is a separate group.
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
	_, help, _ := projectCLI(t, dir, "svc", "tunnel", "--help")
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
	if err == nil || !strings.Contains(err.Error(), "collection") {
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
