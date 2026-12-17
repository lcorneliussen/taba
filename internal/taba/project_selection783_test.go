package taba

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/branding"
)

// selectionProject is a local project with members one and two, each with
// one repository and neither with a harness checkout, and a standalone
// collection solo beside them that is no member.
func selectionProject(t *testing.T) (root string, one *Context) {
	t.Helper()
	adHocFixture(t)
	project := localProject(t)
	fixtureFile(t, project.RegistryPath, localProjectRegistryHeader, 0644)
	sources := t.TempDir()
	for _, name := range []string{"one", "two"} {
		member := filepath.Join(project.Root, name)
		fixtureFile(t, filepath.Join(member, CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n", 0644)
		c, err := OpenCollection(member)
		if err != nil {
			t.Fatal(err)
		}
		addAdHoc(t, c, AdHocRepoOptions{Spec: "file://" + adHocSource(t, sources, "repo-"+name)})
		if name == "one" {
			one = c
		}
	}
	solo := initAdHoc(t, filepath.Join(project.Root, "solo"))
	addAdHoc(t, solo, AdHocRepoOptions{Spec: "file://" + adHocSource(t, sources, "repo-solo")})
	return project.Root, one
}

func selectionNames(dirs []string) []string {
	var names []string
	for _, dir := range dirs {
		names = append(names, filepath.Base(dir))
	}
	return names
}

func targetCollections(targets []catchUpTarget) []string {
	var got []string
	for _, t := range targets {
		got = append(got, t.collection+"/"+t.repo)
	}
	slices.Sort(got)
	return slices.Compact(got)
}

func rootEntries(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestDiscoverSelectionAtProjectRoot783(t *testing.T) {
	root, _ := selectionProject(t)
	ctx := context.Background()
	before := rootEntries(t, root)

	// A bare root invocation never widens into a sweep: it stops with a
	// working example, and creates nothing.
	for _, req := range []SelectionRequest{
		{Command: "status", Example: "--no-watch"},
		{Command: "catch-up", Example: "--dry-run"},
	} {
		_, err := DiscoverSelection(ctx, root, req)
		if err == nil {
			t.Fatalf("%s: a bare root invocation selected something", req.Command)
		}
		command := "`" + branding.Name() + " " + req.Command
		for _, want := range []string{"members: one, two", command + " one " + req.Example + "`", command + " --all " + req.Example + "`"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %q lacks %q", req.Command, err, want)
			}
		}
	}

	// Named members and --all run from a member, marked as started at the root.
	for _, tc := range []struct {
		req  SelectionRequest
		want string
	}{
		{SelectionRequest{Command: "status", Names: []string{"two"}}, "two"},
		{SelectionRequest{Command: "catch-up", Names: []string{"two", "one"}}, "two"},
		{SelectionRequest{Command: "catch-up", All: true}, "one"},
	} {
		c, err := DiscoverSelection(ctx, root, tc.req)
		if err != nil {
			t.Fatalf("%+v: %v", tc.req, err)
		}
		if filepath.Base(c.Collection) != tc.want || !sameCanonicalPath(c.SelectedAtProjectRoot(), root) {
			t.Fatalf("%+v: selected %s at %q", tc.req, c.Collection, c.SelectedAtProjectRoot())
		}
	}
	// A folder of the root that is no member selects like the root.
	if _, err := DiscoverSelection(ctx, filepath.Join(root, ".taba"), SelectionRequest{Command: "status"}); err == nil || !strings.Contains(err.Error(), "needs a member collection or --all") {
		t.Fatalf("a root folder: %v", err)
	}

	// Missing names and non-members are refused before anything is opened.
	for name, want := range map[string]string{
		"solo":    "solo: not a member collection",
		"missing": "no member collection missing",
		"..":      "expected a collection name",
		"one/x":   "expected a collection name",
	} {
		_, err := DiscoverSelection(ctx, root, SelectionRequest{Command: "status", Names: []string{name}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
		if name == "solo" && !errors.Is(err, errNotProjectMember) {
			t.Errorf("solo: %v is not a membership refusal", err)
		}
	}
	if _, err := DiscoverSelection(ctx, root, SelectionRequest{Command: "catch-up", Names: []string{"one", "solo"}}); !errors.Is(err, errNotProjectMember) {
		t.Fatalf("a non-member among members was not refused: %v", err)
	}
	if after := rootEntries(t, root); !slices.Equal(before, after) {
		t.Fatalf("selection wrote at the root: %v -> %v", before, after)
	}
}

func TestDiscoverSelectionWithoutMembers783(t *testing.T) {
	adHocFixture(t)
	project := localProject(t)
	_, err := DiscoverSelection(context.Background(), project.Root, SelectionRequest{Command: "status"})
	if err == nil || !strings.Contains(err.Error(), "members: none yet") || !strings.Contains(err.Error(), "`"+branding.Name()+" status <member>`") {
		t.Fatalf("no members, no selector: %v", err)
	}
	_, err = DiscoverSelection(context.Background(), project.Root, SelectionRequest{Command: "catch-up", All: true})
	if err == nil || !strings.Contains(err.Error(), "no member collections yet") {
		t.Fatalf("no members, --all: %v", err)
	}
}

func TestDiscoverSelectionInsideAMemberKeepsItsScope783(t *testing.T) {
	root, _ := selectionProject(t)
	inside := filepath.Join(root, "one")
	for _, req := range []SelectionRequest{
		{Command: "status"},
		{Command: "status", Names: []string{"two"}},
		{Command: "catch-up", All: true},
	} {
		c, err := DiscoverSelection(context.Background(), inside, req)
		if err != nil || filepath.Base(c.Collection) != "one" || c.SelectedAtProjectRoot() != "" {
			t.Fatalf("%+v: %+v %v", req, c, err)
		}
	}
	// Outside every project, discovery answers as before.
	if _, err := DiscoverSelection(context.Background(), t.TempDir(), SelectionRequest{Command: "status"}); err == nil || errors.Is(err, errNotProjectMember) {
		t.Fatalf("outside a project: %v", err)
	}
}

func TestProjectSweepSelectsMembersOnly783(t *testing.T) {
	root, one := selectionProject(t)
	// A dot-folder with a descriptor is no member.
	fixtureFile(t, filepath.Join(root, ".hidden", CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n", 0644)
	dirs, err := one.selectionSweepCollections()
	if err != nil || !slices.Equal(selectionNames(dirs), []string{"one", "two"}) {
		t.Fatalf("sweep: %v %v", selectionNames(dirs), err)
	}
	// Other workspace sweeps, such as env setup --all, keep their candidates.
	if dirs, err := one.WorkspaceSweepCollections(); err != nil || len(dirs) != 0 {
		t.Fatalf("workspace sweep changed: %v %v", selectionNames(dirs), err)
	}
	members, err := ProjectMemberCollections(root)
	if err != nil || !slices.Equal(selectionNames(members), []string{"one", "two"}) {
		t.Fatalf("members: %v %v", selectionNames(members), err)
	}

	report, targets, err := one.CatchUpInventory(CatchUpOptions{All: true, DryRun: true})
	if err != nil || report.ExitStatus != 0 || !slices.Equal(targetCollections(targets), []string{"one/repo-one", "two/repo-two"}) {
		t.Fatalf("--all inside a member: %v %+v %v", targetCollections(targets), report, err)
	}
	snapshot, err := one.StatusLocalSnapshot(true)
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, r := range snapshot.Repos {
		rows = append(rows, r.Collection+"/"+r.Repo)
	}
	slices.Sort(rows)
	if !slices.Equal(rows, []string{"one/repo-one", "two/repo-two"}) || len(snapshot.Unreadable) != 0 {
		t.Fatalf("status --all inside a member: %v, unreadable %+v", rows, snapshot.Unreadable)
	}

	// The standalone sibling is refused by name, and reported, never acted on.
	if _, err := one.OpenSelectedCollection(context.Background(), "solo"); !errors.Is(err, errNotProjectMember) {
		t.Fatalf("named non-member opened: %v", err)
	}
	if two, err := one.OpenSelectedCollection(context.Background(), "two"); err != nil || filepath.Base(two.Collection) != "two" {
		t.Fatalf("named member: %v", err)
	}
	report, targets, err = one.CatchUpInventory(CatchUpOptions{Collections: []string{"solo", "two"}, DryRun: true})
	if err != nil || !slices.Equal(targetCollections(targets), []string{"two/repo-two"}) {
		t.Fatalf("named non-member: %v %v", targetCollections(targets), err)
	}
	if len(report.Outcomes) == 0 || report.Outcomes[0].Collection != "solo" || report.Outcomes[0].Outcome != "failed" || report.Outcomes[0].Reason != unreadableNotMember {
		t.Fatalf("named non-member row: %+v", report.Outcomes)
	}
	if rows := statusInventoryUnreadable(report); len(rows) != 1 || rows[0].Reason != unreadableNotMember {
		t.Fatalf("non-member status row: %+v", rows)
	}
	// A missing name keeps its established row.
	report, _, _ = one.CatchUpInventory(CatchUpOptions{Collections: []string{"missing"}, DryRun: true})
	if len(report.Outcomes) != 1 || report.Outcomes[0].Reason != catchUpOpenFailurePrefix+unreadableNotCollection {
		t.Fatalf("missing member row: %+v", report.Outcomes)
	}
}

func TestRootSelectionIsNoCollectionOfTheCaller783(t *testing.T) {
	root, one := selectionProject(t)
	c, err := DiscoverSelection(context.Background(), root, SelectionRequest{Command: "catch-up", All: true})
	if err != nil {
		t.Fatal(err)
	}
	report, targets, err := c.CatchUpInventory(CatchUpOptions{All: true, DryRun: true})
	if err != nil || !slices.Equal(targetCollections(targets), []string{"one/repo-one", "two/repo-two"}) {
		t.Fatalf("root --all: %v %v", targetCollections(targets), err)
	}
	if !sameCanonicalPath(report.Initiator, root) {
		t.Fatalf("initiator %s, want the project root", report.Initiator)
	}
	report.add("collection", "two", "", "planned", "", "", "", "")
	if got := report.Outcomes[len(report.Outcomes)-1].CollectionPath; !sameCanonicalPath(got, filepath.Join(root, "two")) {
		t.Fatalf("collection path %s", got)
	}
	// Without a selection the root context never falls back to its member.
	if _, _, err := c.CatchUpInventory(CatchUpOptions{DryRun: true}); err == nil {
		t.Fatal("a root context widened an empty selection to its member")
	}

	// Its member is not the caller's own collection: idle-only asks every
	// member's agent, and nothing is enlisted automatically.
	panes := &fakeCatchUpPanes{busy: map[string]string{"one": "working"}}
	opt := CatchUpOptions{All: true, IdleOnly: true, DryRun: true, NoSkills: true, NoMCP: true, NoSecrets: true, NoEnv: true, Panes: panes}
	report, _ = c.CatchUp(opt)
	var held bool
	for _, row := range report.Outcomes {
		if row.Collection == "one" && row.Kind == "repo" && row.Outcome == "needs-owner" && strings.Contains(row.Reason, "agent working") {
			held = true
		}
	}
	if !held {
		t.Fatalf("idle-only from the root updated a member with a working agent: %+v", report.Outcomes)
	}
	report, _ = one.CatchUp(opt)
	for _, row := range report.Outcomes {
		if row.Collection == "one" && row.Outcome == "needs-owner" {
			t.Fatalf("inside the member its own agent lost its exemption: %+v", row)
		}
	}
	own := catchUpTarget{collection: "one"}
	if catchUpMayEnlist(c, own, CatchUpOptions{Collections: []string{"one"}}) || !catchUpMayEnlist(one, own, CatchUpOptions{}) {
		t.Fatal("automatic enlistment does not follow where the run started")
	}
}
