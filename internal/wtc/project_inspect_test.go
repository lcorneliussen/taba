package wtc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func repoNames(repos []ProjectRepository) []string {
	names := []string{}
	for _, r := range repos {
		names = append(names, r.Name)
	}
	return names
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		names = append(names, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// A local project root, a directory inside it and one of its member
// collections all report the same project and its registry, and inspecting
// them writes nothing.
func TestInspectLocalProjectRootAndMember(t *testing.T) {
	for _, name := range []string{"TABA_CONFIG_ROOT", "WTC_CONFIG_ROOT"} {
		t.Setenv(name, "")
	}
	p := localProject(t)
	fixtureFile(t, filepath.Join(p.Root, ".taba/config/repos.yml"), "repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n    role: The widget service\n    aliases: [w]\n", 0644)
	member := filepath.Join(p.Root, "task")
	fixtureFile(t, filepath.Join(member, CollectionDescriptorFile), "schema_version=1\nproject='..'\n", 0644)
	docs := filepath.Join(p.Root, "docs")
	if err := os.MkdirAll(docs, 0755); err != nil {
		t.Fatal(err)
	}
	before := dirEntries(t, p.Root)

	for dir, want := range map[string]LocationKind{p.Root: LocationProject, docs: LocationProject, member: LocationCollection} {
		got, err := InspectProject(dir, true)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if got.Location != want || got.Source != "local" || got.Scope != ProjectInspectionScope || got.Project == nil {
			t.Fatalf("%s: %+v", dir, got)
		}
		if got.Project.Root != p.Root || got.Project.Mode != "local" || got.Project.Name != filepath.Base(p.Root) || got.Project.Registry != p.RegistryPath {
			t.Errorf("%s: project %+v", dir, got.Project)
		}
		if !slices.Equal(repoNames(got.Repos), []string{"widget"}) || got.Repos[0].Role != "The widget service" || !slices.Equal(got.Repos[0].Aliases, []string{"w"}) || got.RegistryError != "" {
			t.Errorf("%s: repos %+v %s", dir, got.Repos, got.RegistryError)
		}
		if (want == LocationCollection) != (got.Collection == member) {
			t.Errorf("%s: collection %q", dir, got.Collection)
		}
	}
	// Listing does not read the registry.
	if got, err := InspectProject(p.Root, false); err != nil || len(got.Repos) != 0 || got.Project == nil {
		t.Fatalf("list: %+v %v", got, err)
	}
	if after := dirEntries(t, p.Root); !slices.Equal(before, after) {
		t.Fatalf("inspection wrote files:\nbefore %v\nafter  %v", before, after)
	}
}

// A local project lists nothing until a repository is added: no registry
// file is no error.
func TestInspectLocalProjectWithoutRegistry(t *testing.T) {
	root := t.TempDir()
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n", 0644)
	got, err := InspectProject(root, true)
	if err != nil || got.Location != LocationProject || len(got.Repos) != 0 || got.RegistryError != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".taba/config/repos.yml")); !os.IsNotExist(err) {
		t.Fatal("inspection created the registry")
	}
}

// A harness project without its registry reports why instead of an empty list.
func TestInspectHarnessProjectMissingRegistry(t *testing.T) {
	root := t.TempDir()
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 1\nmode = 'harness'\n[harness]\npath = 'project-config'\n", 0644)
	if err := os.MkdirAll(filepath.Join(root, "project-config"), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := InspectProject(root, true)
	if err != nil || got.Location != LocationProject || got.Project.Mode != "harness" || got.RegistryError == "" || len(got.Repos) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	if !strings.HasSuffix(got.Project.Registry, filepath.Join("project-config", ".harness-repos.yml")) {
		t.Errorf("registry %q", got.Project.Registry)
	}
}

// A collection in the legacy layout belongs to the folder holding it; its
// repositories come from its own registry.
func TestInspectLegacyMemberCollection(t *testing.T) {
	c := fixture(t)
	got, err := InspectProject(filepath.Join(c.Collection, "harness"), true)
	if err != nil || got.Location != LocationCollection || got.Project == nil || got.Project.Mode != "legacy" {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Collection != realPath(t, c.Collection) || got.Project.Root != realPath(t, c.Workspace) {
		t.Errorf("collection %q project %+v", got.Collection, got.Project)
	}
	if !slices.Equal(repoNames(got.Repos), []string{"harness-example", "widget"}) {
		t.Errorf("repos %+v %s", got.Repos, got.RegistryError)
	}
}

// A legacy project root with a generated root selection is a project root;
// its repositories are read from the harness owner without a collection.
func TestInspectLegacyProjectRoot(t *testing.T) {
	c := newWorkspaceFixture(t)
	if _, err := syncFromCollection(t, c, RootSyncOptions{Create: true}); err != nil {
		t.Fatal(err)
	}
	got, err := InspectProject(c.Workspace, true)
	if err != nil || got.Location != LocationProject || got.Collection != "" || got.Project == nil {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Project.Mode != "legacy" || got.Project.Harness != "agent-harness" || !strings.HasPrefix(got.Project.Registry, filepath.Join(realPath(t, c.Workspace), ".bare", "agent-harness.git")+"@") {
		t.Errorf("project %+v", got.Project)
	}
	if got.RegistryError != "" || !slices.Contains(repoNames(got.Repos), "agent-harness") {
		t.Errorf("repos %+v %s", got.Repos, got.RegistryError)
	}
}

// An ad-hoc collection belongs to no project and lists its own registry.
func TestInspectAdHocCollection(t *testing.T) {
	root := adHocFixture(t)
	dir := filepath.Join(root, "fix")
	initAdHoc(t, dir)
	got, err := InspectProject(dir, true)
	if err != nil || got.Location != LocationAdHoc || got.Project != nil || got.Collection != realPath(t, dir) || got.RegistryError != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if listed, err := InspectProject(dir, false); err != nil || listed.Project != nil {
		t.Fatalf("list: %+v %v", listed, err)
	}
}

// An ordinary Git checkout or an unrelated folder is uninitialized: an honest
// empty result, never a guessed or created project.
func TestInspectUninitializedDirectories(t *testing.T) {
	root := t.TempDir()
	checkout := filepath.Join(root, "widget")
	fixtureFile(t, filepath.Join(checkout, "README.md"), "widget\n", 0644)
	fixtureGit(t, "-C", checkout, "init", "-q", "-b", "main")
	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0755); err != nil {
		t.Fatal(err)
	}
	before := dirEntries(t, root)
	for _, dir := range []string{checkout, plain} {
		got, err := InspectProject(dir, true)
		if err != nil || got.Location != LocationUninitialized || got.Project != nil || got.Collection != "" || len(got.Repos) != 0 || got.SharedOwners != "" {
			t.Fatalf("%s: %+v %v", dir, got, err)
		}
	}
	if after := dirEntries(t, root); !slices.Equal(before, after) {
		t.Fatalf("inspection wrote files:\nbefore %v\nafter  %v", before, after)
	}
	// Shared owners without a recorded harness are named, not adopted.
	if err := os.MkdirAll(filepath.Join(root, ".bare"), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := InspectProject(plain, true)
	if err != nil || got.Location != LocationUninitialized || got.Project != nil || got.SharedOwners != realPath(t, root) {
		t.Fatalf("shared owners: %+v %v", got, err)
	}
}

// Conflicting descriptors are an error that still names the location kind.
func TestInspectConflictingDescriptors(t *testing.T) {
	root := t.TempDir()
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n", 0644)
	fixtureFile(t, filepath.Join(root, CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n", 0644)
	got, err := InspectProject(root, true)
	if err == nil || got.Location != LocationConflict || got.Project != nil {
		t.Fatalf("%+v %v", got, err)
	}
}
