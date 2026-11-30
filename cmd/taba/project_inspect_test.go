package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/wtc"
)

// clearHosts makes the test a plain terminal; herdr adds a herdr session.
func clearHosts(t *testing.T, herdr bool) {
	t.Helper()
	for _, name := range []string{"OPENCLAW_SHELL", "OPENCLAW_STATE_DIR", openclaw.GatewayGitEnv, "HERDR_SESSION", "HERDR_WORKSPACE_ID", "HARNESS_HERDR_SESSION", "TABA_CONFIG_ROOT", "WTC_CONFIG_ROOT"} {
		t.Setenv(name, "")
	}
	if herdr {
		t.Setenv("HERDR_SESSION", "s")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// syntheticProject is a local project root with one member collection.
func syntheticProject(t *testing.T) (root, member string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, wtc.ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n")
	writeFile(t, filepath.Join(root, ".taba/config/repos.yml"), "repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n    role: The widget service\n")
	member = filepath.Join(root, "task")
	writeFile(t, filepath.Join(member, wtc.CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n")
	return root, member
}

type inspectEnvelope struct {
	OK   bool `json:"ok"`
	Data struct {
		Source     string             `json:"source"`
		Scope      string             `json:"scope"`
		Location   string             `json:"location"`
		Collection string             `json:"collection"`
		Projects   []wtc.LocalProject `json:"projects"`
		Project    *wtc.LocalProject  `json:"project"`
		Repos      []struct {
			Name   string `json:"name"`
			Remote string `json:"remote"`
			Role   string `json:"role"`
		} `json:"repos"`
	} `json:"data"`
	Summary string `json:"summary"`
}

func decodeInspection(t *testing.T, out string) inspectEnvelope {
	t.Helper()
	var env inspectEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return env
}

// Outside OpenClaw, in herdr or a plain terminal, projects is project list:
// the enclosing local project, never a refusal because of the host.
func TestProjectsOutsideOpenClaw(t *testing.T) {
	root, member := syntheticProject(t)
	for _, herdr := range []bool{true, false} {
		clearHosts(t, herdr)
		for _, dir := range []string{root, member} {
			plural, _, err := projectCLI(t, dir, "projects", "--json")
			if err != nil {
				t.Fatalf("herdr=%v %s projects: %v", herdr, dir, err)
			}
			singular, _, err := projectCLI(t, dir, "project", "list", "--json")
			if err != nil || plural != singular {
				t.Fatalf("project list differs from projects: %v\n%s\n%s", err, plural, singular)
			}
			env := decodeInspection(t, plural)
			if !env.OK || env.Data.Source != "local" || env.Data.Scope != wtc.ProjectInspectionScope || len(env.Data.Projects) != 1 || env.Data.Projects[0].Root != root || env.Data.Projects[0].Mode != "local" {
				t.Fatalf("herdr=%v %s: %+v", herdr, dir, env)
			}
			// Listing projects is not the repository inventory.
			if env.Data.Repos != nil || strings.Contains(plural, "widget.git") {
				t.Errorf("list carries repositories:\n%s", plural)
			}
		}
	}
	text, _, err := projectCLI(t, member, "projects")
	for _, want := range []string{"(local project) at " + root, "member collection " + member, "project show", "no machine-wide project list"} {
		if err != nil || !strings.Contains(text, want) {
			t.Errorf("projects text lacks %q (%v):\n%s", want, err, text)
		}
	}
}

// project show distinguishes the four kinds of location and prints the
// repositories of the registry that governs it.
func TestProjectShowLocations(t *testing.T) {
	clearHosts(t, true)
	root, member := syntheticProject(t)
	for dir, want := range map[string]string{root: "project", member: "member-collection"} {
		out, _, err := projectCLI(t, dir, "project", "show", "--json")
		env := decodeInspection(t, out)
		if err != nil || !env.OK || env.Data.Location != want || env.Data.Project == nil || env.Data.Project.Root != root || len(env.Data.Repos) != 1 || env.Data.Repos[0].Name != "widget" {
			t.Fatalf("%s: %v %+v", dir, err, env)
		}
	}
	text, _, err := projectCLI(t, member, "project", "show")
	for _, want := range []string{"Location: member collection " + member, "Project:  " + filepath.Base(root) + " (local) at " + root, "Registry: ", "  widget  https://example.invalid/widget.git — The widget service"} {
		if err != nil || !strings.Contains(text, want) {
			t.Errorf("show text lacks %q (%v):\n%s", want, err, text)
		}
	}

	// An ad-hoc collection has no project.
	adhoc := filepath.Join(t.TempDir(), "fix")
	t.Setenv("WTC_DATA_HOME", filepath.Join(filepath.Dir(adhoc), "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(filepath.Dir(adhoc), "config"))
	if _, err := wtc.InitAdHoc(adhoc); err != nil {
		t.Fatal(err)
	}
	out, _, err := projectCLI(t, adhoc, "project", "show", "--json")
	if env := decodeInspection(t, out); err != nil || env.Data.Location != "standalone-ad-hoc" || env.Data.Project != nil {
		t.Fatalf("ad hoc: %v %+v", err, env)
	}
	out, _, err = projectCLI(t, adhoc, "projects", "--json")
	if env := decodeInspection(t, out); err != nil || len(env.Data.Projects) != 0 || env.Data.Location != "standalone-ad-hoc" {
		t.Fatalf("ad hoc list: %v %+v", err, env)
	}
	if text, _, err := projectCLI(t, adhoc, "projects"); err != nil || !strings.Contains(text, "standalone ad-hoc collection") {
		t.Fatalf("ad hoc text: %v\n%s", err, text)
	}

	// An ordinary checkout or unrelated folder: honest and empty.
	plain := t.TempDir()
	out, _, err = projectCLI(t, plain, "projects", "--json")
	if env := decodeInspection(t, out); err != nil || !env.OK || env.Data.Location != "uninitialized" || len(env.Data.Projects) != 0 {
		t.Fatalf("uninitialized: %v %+v", err, env)
	}
	text, _, err = projectCLI(t, plain, "project", "show")
	for _, want := range []string{"Location: uninitialized", "init", "not a\ncommand yet", "no machine-wide project list"} {
		if err != nil || !strings.Contains(text, want) {
			t.Errorf("uninitialized show lacks %q (%v):\n%s", want, err, text)
		}
	}
	if entries, _ := os.ReadDir(plain); len(entries) != 0 {
		t.Fatalf("inspection wrote into an uninitialized folder: %v", entries)
	}

	// Conflicting descriptors fail, and JSON still says where.
	conflict := t.TempDir()
	writeFile(t, filepath.Join(conflict, wtc.ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n")
	writeFile(t, filepath.Join(conflict, wtc.CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n")
	out, _, err = projectCLI(t, conflict, "project", "show", "--json")
	if env := decodeInspection(t, out); err == nil || env.OK || env.Data.Location != "conflict" {
		t.Fatalf("conflict: %v %+v", err, env)
	}
	if _, _, err := projectCLI(t, conflict, "projects"); err == nil || !strings.Contains(err.Error(), "project location is conflict") {
		t.Fatalf("conflict listed without its location: %v", err)
	}
}

// Under OpenClaw, project list is the gateway listing with its JSON unchanged.
func TestProjectListUnderOpenClaw(t *testing.T) {
	_, _ = harnessGateway(t)
	withGatewayConfig(t, `{"harnesses": [{"name": "platform", "remote": "https://github.com/example-org/platform-harness"}]}`)
	dir := t.TempDir()
	plural, _, err := projectCLI(t, dir, "projects", "--json")
	if err != nil {
		t.Fatal(err)
	}
	singular, _, err := projectCLI(t, dir, "project", "list", "--json")
	if err != nil || singular != plural || !strings.Contains(plural, `"name":"platform"`) || strings.Contains(plural, `"source"`) {
		t.Fatalf("%v\n%s\n%s", err, plural, singular)
	}
}

// A sandbox configured for the gateway's service asks the gateway, even when
// no OpenClaw host variable is set: never a local listing in its place.
func TestProjectListInGatewaySandbox(t *testing.T) {
	clearHosts(t, false)
	t.Setenv(openclaw.GatewayGitEnv, "http://127.0.0.1:1")
	if !gatewayProjectSource() {
		t.Fatal("a configured gateway service is not the project source")
	}
	out, _, err := projectCLI(t, t.TempDir(), "projects", "--json")
	if err == nil || strings.Contains(out, `"source":"local"`) {
		t.Fatalf("unreachable gateway fell back to local listing: %v\n%s", err, out)
	}
}

// Help explains projects without a host, names the shipped subcommands and
// does not present planned ones as commands.
func TestProjectHelp(t *testing.T) {
	clearHosts(t, false)
	dir := t.TempDir()
	help, _, err := projectCLI(t, dir, "project", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"project root", "member collection", "ad-hoc collection", "uninitialized", "no machine-wide list", "  list ", "  show ", "  configure ", "not\ncommands yet"} {
		if !strings.Contains(help, want) {
			t.Errorf("project help lacks %q:\n%s", want, help)
		}
	}
	for _, unwanted := range []string{"  init ", "  adopt ", "  scaffold ", ".harness-repos.yml"} {
		if strings.Contains(help, unwanted) {
			t.Errorf("project help shows %q:\n%s", unwanted, help)
		}
	}
	plural, _, err := projectCLI(t, dir, "projects", "--help")
	for _, want := range []string{"Under OpenClaw", "project list", "project show"} {
		if err != nil || !strings.Contains(plural, want) {
			t.Errorf("projects help lacks %q:\n%s", want, plural)
		}
	}
	for _, sub := range []string{"list", "show"} {
		if out, _, err := projectCLI(t, dir, "project", sub, "--help"); err != nil || !strings.Contains(out, "--json") {
			t.Errorf("project %s help: %v\n%s", sub, err, out)
		}
	}
}
