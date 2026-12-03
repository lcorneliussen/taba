package taba

import (
	"fmt"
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

// treeState names every path under dir with its size and modification time,
// so a created, removed or rewritten file changes it.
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

// inspect runs InspectProject and fails the test if anything under tree
// changed: inspection is read-only in every location.
func inspect(t *testing.T, tree, dir string, repos bool) (ProjectInspection, error) {
	t.Helper()
	before := treeState(t, tree)
	got, err := InspectProject(dir, repos)
	if after := treeState(t, tree); !slices.Equal(before, after) {
		t.Fatalf("inspecting %s changed %s:\nbefore %v\nafter  %v", dir, tree, before, after)
	}
	return got, err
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
	for dir, want := range map[string]LocationKind{p.Root: LocationProject, docs: LocationProject, member: LocationCollection} {
		got, err := inspect(t, p.Root, dir, true)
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
	if got, err := inspect(t, p.Root, p.Root, false); err != nil || len(got.Repos) != 0 || got.Project == nil {
		t.Fatalf("list: %+v %v", got, err)
	}
}

// A local project lists nothing until a repository is added: no registry
// file is no error, from its root or from a member collection.
func TestInspectLocalProjectWithoutRegistry(t *testing.T) {
	root := t.TempDir()
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n", 0644)
	member := filepath.Join(root, "task")
	fixtureFile(t, filepath.Join(member, CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n", 0644)
	for dir, want := range map[string]LocationKind{root: LocationProject, member: LocationCollection} {
		got, err := inspect(t, root, dir, true)
		if err != nil || got.Location != want || len(got.Repos) != 0 || got.RegistryError != "" {
			t.Fatalf("%s: %+v %v", dir, got, err)
		}
	}
}

// A harness project without its registry reports why instead of an empty list.
func TestInspectHarnessProjectMissingRegistry(t *testing.T) {
	root := t.TempDir()
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 1\nmode = 'harness'\n[harness]\npath = 'project-config'\n", 0644)
	if err := os.MkdirAll(filepath.Join(root, "project-config"), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := inspect(t, root, root, true)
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
	got, err := inspect(t, c.Workspace, filepath.Join(c.Collection, "harness"), true)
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
	got, err := inspect(t, c.Workspace, c.Workspace, true)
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
	got, err := inspect(t, root, dir, true)
	if err != nil || got.Location != LocationAdHoc || got.Project != nil || got.Collection != realPath(t, dir) || got.RegistryError != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if listed, err := inspect(t, root, dir, false); err != nil || listed.Project != nil {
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
	for _, dir := range []string{checkout, plain} {
		got, err := inspect(t, root, dir, true)
		if err != nil || got.Location != LocationUninitialized || got.Project != nil || got.Collection != "" || len(got.Repos) != 0 || got.SharedOwners != "" {
			t.Fatalf("%s: %+v %v", dir, got, err)
		}
	}
	// Shared owners without a recorded harness are named, not adopted.
	if err := os.MkdirAll(filepath.Join(root, ".bare"), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := inspect(t, root, plain, true)
	if err != nil || got.Location != LocationUninitialized || got.Project != nil || got.SharedOwners != realPath(t, root) {
		t.Fatalf("shared owners: %+v %v", got, err)
	}
}

// Conflicting descriptors are an error that still names the location kind.
func TestInspectConflictingDescriptors(t *testing.T) {
	root := t.TempDir()
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 1\nmode = 'local'\n", 0644)
	fixtureFile(t, filepath.Join(root, CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n", 0644)
	got, err := inspect(t, root, root, true)
	if err == nil || got.Location != LocationConflict || got.Project != nil {
		t.Fatalf("%+v %v", got, err)
	}
}

// A member whose project descriptor is unusable is incomplete, not a guess.
func TestInspectIncompleteMember(t *testing.T) {
	root := t.TempDir()
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 99\n", 0644)
	member := filepath.Join(root, "task")
	fixtureFile(t, filepath.Join(member, CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n", 0644)
	got, err := inspect(t, root, member, true)
	if err == nil || got.Location != LocationIncomplete || got.Project != nil {
		t.Fatalf("%+v %v", got, err)
	}
}

// A harness project with an owner/ref source reads its registry from that
// commit of the local bare owner, without a worktree or fetch.
func TestInspectHarnessSnapshotProject(t *testing.T) {
	t.Setenv("PATH", fixtureSystemPath(t))
	root := realPath(t, t.TempDir())
	work := filepath.Join(t.TempDir(), "harness")
	fixtureFile(t, filepath.Join(work, ".harness-repos.yml"), "repos:\n  - name: widget\n    remote: https://example.invalid/widget.git\n    default_ref: origin/main\n", 0644)
	fixtureGit(t, "-C", work, "init", "-q", "-b", "main")
	fixtureGit(t, "-C", work, "add", "-A")
	fixtureGit(t, "-C", work, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "registry")
	owner := filepath.Join(root, ".bare", "harness.git")
	fixtureGit(t, "clone", "-q", "--bare", work, owner)
	commit := fixtureGit(t, "-C", work, "rev-parse", "HEAD")
	fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 1\nmode = 'harness'\n[harness]\nowner = '.bare/harness.git'\nref = 'main'\n", 0644)

	got, err := inspect(t, root, root, true)
	if err != nil || got.Location != LocationProject || got.Project == nil || got.Project.Mode != "harness" || got.Project.Source == nil {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Project.Source.Owner != owner || got.Project.Source.Ref != commit || got.Project.Registry != owner+"@"+commit+":.harness-repos.yml" {
		t.Errorf("source %+v registry %q", got.Project.Source, got.Project.Registry)
	}
	if got.RegistryError != "" || !slices.Equal(repoNames(got.Repos), []string{"widget"}) {
		t.Errorf("repos %+v %s", got.Repos, got.RegistryError)
	}
}
