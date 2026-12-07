package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

// newPromoteFixture is an ad-hoc collection, source, with api from a
// synthetic remote, in a workspace folder that holds nothing else unless
// crowded. Its generated environment is loaded, as in a shell there.
func newPromoteFixture(t *testing.T, crowded bool) (workspace, source string) {
	t.Helper()
	base := initEnv(t)
	remote, _ := syntheticRemote(t, base, "api", map[string]string{"README.md": "api\n"})
	workspace = filepath.Join(base, "ws")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, workspace, "new", "--standalone", "source", "file://"+remote, "--json"); err != nil {
		t.Fatal(err)
	}
	source = filepath.Join(workspace, "source")
	if crowded {
		writeFile(t, filepath.Join(workspace, "notes.txt"), "not a collection\n")
	}
	git(t, filepath.Join(source, "api"), "switch", "-q", "-c", "work")
	writeFile(t, filepath.Join(source, "api", "draft.txt"), "uncommitted\n")
	loadGeneratedEnv(t, source)
	return workspace, source
}

func memberOf(t *testing.T, dir string) string {
	t.Helper()
	out, _, err := initCLI(t, dir, "project", "show", "--json")
	inspection := decodeInspection(t, out)
	if err != nil || inspection.Data.Location != "member-collection" || inspection.Data.Project == nil {
		t.Fatalf("%s is not a member collection: %v\n%s", dir, err, out)
	}
	return inspection.Data.Project.Root
}

// TestNewInAdHocCollectionWithoutATerminalListsTheChoices: no prompt, both
// choices named, a non-zero exit and nothing changed.
func TestNewInAdHocCollectionWithoutATerminalListsTheChoices(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	before := treeOf(t, workspace)
	out, _, err := initCLI(t, source, "new", "xy")
	if err == nil || !strings.Contains(err.Error(), "--promote") || !strings.Contains(err.Error(), "--standalone xy") {
		t.Fatalf("not refused with both choices: %v", err)
	}
	for _, want := range []string{"Plan for --promote", "1. --promote", "2. --standalone"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	if _, _, err := initCLI(t, source, "new", "xy", "--json"); err == nil {
		t.Fatal("--json picked a choice")
	}
	if after := treeOf(t, workspace); !slices.Equal(before, after) {
		t.Fatalf("the refusal changed files:\nbefore %v\nafter  %v", before, after)
	}
}

// TestNewPromoteMakesAProjectWithTwoCollections: from an ad-hoc collection
// with its environment loaded, new --promote turns its parent into a project
// root and creates the new collection there; project show agrees for both.
func TestNewPromoteMakesAProjectWithTwoCollections(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	out, _, err := initCLI(t, source, "new", "--promote", "xy", "api", "--no-open", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, dir := range []string{source, filepath.Join(workspace, "xy")} {
		if root := memberOf(t, dir); !sameFile(root, workspace) {
			t.Fatalf("%s belongs to %s, not %s", dir, root, workspace)
		}
	}
	owner := filepath.Join(workspace, ".bare", "api.git")
	for _, dir := range []string{filepath.Join(source, "api"), filepath.Join(workspace, "xy", "api")} {
		if common := git(t, dir, "rev-parse", "--path-format=absolute", "--git-common-dir"); !sameFile(common, owner) {
			t.Fatalf("%s hangs off %s, not %s", dir, common, owner)
		}
	}
	if got := git(t, filepath.Join(source, "api"), "branch", "--show-current"); got != "work" {
		t.Fatalf("branch is %q after the promotion", got)
	}
	if _, err := os.Stat(filepath.Join(source, "api", "draft.txt")); err != nil {
		t.Fatal("uncommitted work was lost")
	}
	if out, _, err := initCLI(t, workspace, "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "project" {
		t.Fatalf("project show at the root: %v\n%s", err, out)
	}
}

// TestNewStandaloneFromAdHocCollectionMakesASibling: the other choice keeps
// today's behaviour, a standalone ad-hoc sibling, and promotes nothing.
func TestNewStandaloneFromAdHocCollectionMakesASibling(t *testing.T) {
	workspace, source := newPromoteFixture(t, false)
	if out, _, err := initCLI(t, source, "new", "--standalone", "xy", "api", "--no-open", "--json"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if location, err := taba.DiscoverLocation(filepath.Join(workspace, "xy")); err != nil || location.Kind != taba.LocationAdHoc {
		t.Fatalf("xy is not an ad-hoc collection: %v %+v", err, location)
	}
	if _, err := os.Stat(filepath.Join(workspace, "xy", "api", "README.md")); err != nil {
		t.Fatalf("xy has no api worktree: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(workspace, taba.ProjectDescriptorFile)); !os.IsNotExist(err) {
		t.Fatal("--standalone promoted the collection")
	}
	if _, _, err := initCLI(t, source, "new", "--standalone", "--promote", "yz"); err == nil {
		t.Fatal("--standalone and --promote were combined")
	}
	if _, _, err := initCLI(t, source, "new", "--promote", "--issue", "api-1", "yz"); err == nil || !strings.Contains(err.Error(), "cannot be combined with --issue or --pr") {
		t.Fatalf("--promote with --issue: %v", err)
	}
}

// TestNewInAdHocCollectionAsksOnATerminal: the default promotes, asking the
// name of a collection that moves down; 2 makes a standalone sibling.
func TestNewInAdHocCollectionAsksOnATerminal(t *testing.T) {
	t.Run("promote moving down", func(t *testing.T) {
		workspace, source := newPromoteFixture(t, true)
		initInteractive = func() bool { return true }
		initInput = strings.NewReader("\nwork\n")
		_, prompts, err := initCLI(t, source, "new", "xy", "--no-open")
		if err != nil {
			t.Fatalf("%v\n%s", err, prompts)
		}
		for _, want := range []string{"1. --promote", "Choose 1-2 [1]", "Name of the collection [main]"} {
			if !strings.Contains(prompts, want) {
				t.Fatalf("prompts lack %q:\n%s", want, prompts)
			}
		}
		for _, dir := range []string{filepath.Join(source, "work"), filepath.Join(source, "xy")} {
			if root := memberOf(t, dir); !sameFile(root, source) {
				t.Fatalf("%s belongs to %s, not %s", dir, root, source)
			}
		}
		if _, err := os.Stat(filepath.Join(workspace, "notes.txt")); err != nil {
			t.Fatal("the parent's own file was touched")
		}
	})
	t.Run("standalone", func(t *testing.T) {
		workspace, source := newPromoteFixture(t, false)
		initInteractive = func() bool { return true }
		initInput = strings.NewReader("2\n")
		if _, prompts, err := initCLI(t, source, "new", "xy", "--no-open"); err != nil {
			t.Fatalf("%v\n%s", err, prompts)
		}
		if location, err := taba.DiscoverLocation(filepath.Join(workspace, "xy")); err != nil || location.Kind != taba.LocationAdHoc {
			t.Fatalf("xy is not an ad-hoc sibling: %v %+v", err, location)
		}
	})
}
