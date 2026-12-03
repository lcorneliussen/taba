package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/taba"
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
	writeFile(t, filepath.Join(root, taba.ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n")
	writeFile(t, filepath.Join(root, ".taba/config/repos.yml"), "repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n    role: The widget service\n")
	member = filepath.Join(root, "task")
	writeFile(t, filepath.Join(member, taba.CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n")
	return root, member
}

type inspectEnvelope struct {
	OK   bool `json:"ok"`
	Data struct {
		Source     string              `json:"source"`
		Scope      string              `json:"scope"`
		Location   string              `json:"location"`
		Collection string              `json:"collection"`
		Projects   []taba.LocalProject `json:"projects"`
		Project    *taba.LocalProject  `json:"project"`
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
			if !env.OK || env.Data.Source != "local" || env.Data.Scope != taba.ProjectInspectionScope || len(env.Data.Projects) != 1 || env.Data.Projects[0].Root != root || env.Data.Projects[0].Mode != "local" {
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

// treeState names every path under dir with its size and modification time.
func treeState(t *testing.T, dir string) []string {
	t.Helper()
	var state []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		state = append(state, fmt.Sprintf("%s %d %d", rel, info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// project show and projects report every location kind in text and JSON, and
// neither writes anything under the inspected tree.
func TestProjectShowLocations(t *testing.T) {
	clearHosts(t, true)
	root, member := syntheticProject(t)

	adhocParent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	adhoc := filepath.Join(adhocParent, "fix")
	t.Setenv("WTC_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	if _, err := taba.InitAdHoc(adhoc); err != nil {
		t.Fatal(err)
	}

	plain := t.TempDir()
	owners, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(owners, ".bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	underOwners := filepath.Join(owners, "notes")
	if err := os.MkdirAll(underOwners, 0o755); err != nil {
		t.Fatal(err)
	}

	unreadable := t.TempDir()
	writeFile(t, filepath.Join(unreadable, taba.ProjectDescriptorFile), "schema_version = 1\nmode = 'harness'\n[harness]\npath = 'project-config'\n")
	if err := os.MkdirAll(filepath.Join(unreadable, "project-config"), 0o755); err != nil {
		t.Fatal(err)
	}

	conflict := t.TempDir()
	writeFile(t, filepath.Join(conflict, taba.ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n")
	writeFile(t, filepath.Join(conflict, taba.CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n")

	incompleteRoot := t.TempDir()
	writeFile(t, filepath.Join(incompleteRoot, taba.ProjectDescriptorFile), "schema_version = 99\n")
	incomplete := filepath.Join(incompleteRoot, "task")
	writeFile(t, filepath.Join(incomplete, taba.CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n")

	cases := []struct {
		name, tree, dir, location string
		project, fails            bool
		repos                     int
		show, list                []string
	}{
		{name: "project root", tree: root, dir: root, location: "project", project: true, repos: 1,
			show: []string{"Location: project root", "Project:  " + filepath.Base(root) + " (local) at " + root, "Registry: " + filepath.Join(root, ".taba/config/repos.yml"), "  widget  https://example.invalid/widget.git — The widget service"},
			list: []string{"(local project) at " + root + " — project root", "project show", "no machine-wide project list"}},
		{name: "member collection", tree: root, dir: member, location: "member-collection", project: true, repos: 1,
			show: []string{"Location: member collection " + member, "Project:  " + filepath.Base(root) + " (local) at " + root, "  widget  https://example.invalid/widget.git — The widget service"},
			list: []string{"member collection " + member, "no machine-wide project list"}},
		{name: "ad-hoc collection", tree: adhocParent, dir: adhoc, location: "standalone-ad-hoc",
			show: []string{"Location: ad-hoc collection " + adhoc, "Project:  none (ad hoc)", "Repositories: none listed yet"},
			list: []string{"No project: " + adhoc + " is a standalone ad-hoc collection", "project show"}},
		{name: "uninitialized", tree: plain, dir: plain, location: "uninitialized",
			show: []string{"Location: uninitialized", "init", "not a\ncommand yet", "no machine-wide project list"},
			list: []string{"not in a", "no machine-wide project list"}},
		{name: "shared owners", tree: owners, dir: underOwners, location: "uninitialized",
			show: []string{"Location: uninitialized", owners + " holds shared owners in .bare/", "env root --harness <owner>"},
			list: []string{owners + " holds shared owners in .bare/"}},
		{name: "unreadable registry", tree: unreadable, dir: unreadable, location: "project", project: true,
			show: []string{"Location: project root", "(harness)", "Repositories unavailable: "},
			list: []string{"(harness project)"}},
		{name: "conflict", tree: conflict, dir: conflict, location: "conflict", fails: true},
		{name: "incomplete", tree: incompleteRoot, dir: incomplete, location: "incomplete", fails: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := treeState(t, tc.tree)
			out, _, err := projectCLI(t, tc.dir, "project", "show", "--json")
			env := decodeInspection(t, out)
			if (err != nil) != tc.fails || env.OK == tc.fails || env.Data.Source != "local" || env.Data.Location != tc.location || (env.Data.Project != nil) != tc.project || len(env.Data.Repos) != tc.repos {
				t.Fatalf("show --json: %v %+v", err, env)
			}
			text, _, textErr := projectCLI(t, tc.dir, "project", "show")
			listJSON, _, listErr := projectCLI(t, tc.dir, "projects", "--json")
			list := decodeInspection(t, listJSON)
			if (listErr != nil) != tc.fails || list.Data.Location != tc.location || (len(list.Data.Projects) == 1) != tc.project {
				t.Fatalf("projects --json: %v %+v", listErr, list)
			}
			listText, _, listTextErr := projectCLI(t, tc.dir, "projects")
			if tc.fails {
				for _, err := range []error{textErr, listTextErr} {
					if err == nil || !strings.Contains(err.Error(), "project location is "+tc.location) {
						t.Errorf("text error lacks the location: %v", err)
					}
				}
			} else {
				if textErr != nil || listTextErr != nil {
					t.Fatalf("text: %v %v", textErr, listTextErr)
				}
				for _, want := range tc.show {
					if !strings.Contains(text, want) {
						t.Errorf("show text lacks %q:\n%s", want, text)
					}
				}
				for _, want := range tc.list {
					if !strings.Contains(listText, want) {
						t.Errorf("projects text lacks %q:\n%s", want, listText)
					}
				}
			}
			if after := treeState(t, tc.tree); !slices.Equal(before, after) {
				t.Fatalf("inspection changed %s:\nbefore %v\nafter  %v", tc.tree, before, after)
			}
		})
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
	for _, want := range []string{"project root", "member collection", "ad-hoc collection", "uninitialized", "no machine-wide list", "  list ", "  show ", "  configure ", "not\ncommands yet", "conflict or\nincomplete"} {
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
