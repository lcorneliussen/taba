package taba

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/branding"
)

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
		if filepath.Base(c.Collection) != tc.want || !sameCanonicalPath(c.selectedAtRoot, root) {
			t.Fatalf("%+v: selected %s at %q", tc.req, c.Collection, c.selectedAtRoot)
		}
	}
	if _, err := DiscoverSelection(ctx, filepath.Join(root, ".taba"), SelectionRequest{Command: "status"}); err == nil || !strings.Contains(err.Error(), "needs a member collection or --all") {
		t.Fatalf("a root folder: %v", err)
	}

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
	for _, req := range []SelectionRequest{{Command: "status"}, {Command: "catch-up", All: true}, {Command: "open", NamesOnly: true}} {
		_, err := DiscoverSelection(context.Background(), project.Root, req)
		if err == nil || !strings.Contains(err.Error(), "no member collections yet; `"+branding.Name()+" new <name>`") {
			t.Fatalf("%+v: %v", req, err)
		}
	}
	if _, err := DiscoverSelection(context.Background(), project.Root, SelectionRequest{Command: "status", Names: []string{"one"}}); err == nil || !strings.Contains(err.Error(), "members: none yet") {
		t.Fatalf("no members, a name: %v", err)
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
		if err != nil || filepath.Base(c.Collection) != "one" || c.selectedAtRoot != "" {
			t.Fatalf("%+v: %+v %v", req, c, err)
		}
	}
	if _, err := DiscoverSelection(context.Background(), t.TempDir(), SelectionRequest{Command: "status"}); err == nil || errors.Is(err, errNotProjectMember) {
		t.Fatalf("outside a project: %v", err)
	}
}

func TestProjectSweepSelectsMembersOnly783(t *testing.T) {
	root, one := selectionProject(t)
	fixtureFile(t, filepath.Join(root, ".hidden", CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n", 0644)
	dirs, err := one.selectionSweepCollections()
	if err != nil || !slices.Equal(selectionNames(dirs), []string{"one", "two"}) {
		t.Fatalf("sweep: %v %v", selectionNames(dirs), err)
	}
	if dirs, err := one.WorkspaceSweepCollections(); err != nil || len(dirs) != 0 {
		t.Fatalf("workspace sweep changed: %v %v", selectionNames(dirs), err)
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

	if _, err := one.OpenSelectedCollection(context.Background(), "solo"); !errors.Is(err, errNotProjectMember) {
		t.Fatalf("named non-member opened: %v", err)
	}
	if two, err := one.OpenSelectedCollection(context.Background(), "two"); err != nil || filepath.Base(two.Collection) != "two" {
		t.Fatalf("named member: %v", err)
	}
	for name, reason := range map[string]string{
		"solo":    unreadableNotMember,
		"missing": unreadableNoMember,
		"one/x":   unreadableName,
	} {
		report, targets, err := one.CatchUpInventory(CatchUpOptions{Collections: []string{"two", name}, DryRun: true})
		if err == nil || len(targets) != 0 {
			t.Fatalf("%s: %v %v", name, targetCollections(targets), err)
		}
		if len(report.Outcomes) != 1 || report.Outcomes[0].Collection != name || report.Outcomes[0].Outcome != "failed" || report.Outcomes[0].Reason != reason {
			t.Fatalf("%s: rows %+v", name, report.Outcomes)
		}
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
	if _, _, err := c.CatchUpInventory(CatchUpOptions{DryRun: true}); err == nil {
		t.Fatal("a root context widened an empty selection to its member")
	}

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

func selectionTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		tree[path] = info.Mode().String()
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			tree[path] += string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func advanceSelectionSource(t *testing.T, c *Context) {
	t.Helper()
	name := filepath.Base(c.Collection)
	repo, err := c.Repository("repo-" + name)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.TrimPrefix(repo.Remote, "file://")
	fixtureFile(t, filepath.Join(source, "README.md"), "next\n", 0644)
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qam", "next")
}

func TestCatchUpChecksTheWholeListFirst783(t *testing.T) {
	root, one := selectionProject(t)
	two, err := OpenCollection(filepath.Join(root, "two"))
	if err != nil {
		t.Fatal(err)
	}
	solo, err := OpenCollection(filepath.Join(root, "solo"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*Context{one, two, solo} {
		advanceSelectionSource(t, c)
	}
	catchUp := func(start string, names []string, all bool) (CatchUpReport, error) {
		c, err := DiscoverSelection(context.Background(), start, SelectionRequest{Command: "catch-up", Names: names, All: all})
		if err != nil {
			return CatchUpReport{}, err
		}
		return c.CatchUp(CatchUpOptions{Collections: names, All: all, CleanOnly: true, NoSkills: true, NoMCP: true, NoSecrets: true, NoEnv: true})
	}
	readme := func(name string) string {
		data, err := os.ReadFile(filepath.Join(root, name, "repo-"+name, "README.md"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	before := selectionTree(t, root)
	for _, start := range []string{root, one.Collection} {
		for _, bad := range []string{"solo", "missing", ".taba"} {
			for _, names := range [][]string{{bad}, {bad, "one", "two"}, {"one", bad, "two"}, {"one", "two", bad}} {
				report, err := catchUp(start, names, false)
				if err == nil || !strings.Contains(err.Error(), bad) {
					t.Errorf("%s %v: %v", filepath.Base(start), names, err)
				}
				for _, row := range report.Outcomes {
					if row.Collection != bad || row.Outcome != "failed" {
						t.Errorf("%s %v acted on %+v", filepath.Base(start), names, row)
					}
				}
			}
		}
	}
	if after := selectionTree(t, root); !maps.Equal(before, after) {
		t.Fatal("a refused list changed the project")
	}

	report, err := catchUp(root, []string{"two"}, false)
	if err != nil || readme("one") != "repo-one\n" || readme("two") != "next\n" {
		t.Fatalf("one named member from the root: %v %+v", err, report.Outcomes)
	}
	reports := func() []string {
		var found []string
		for _, pattern := range []string{".*-catch-up.json", "*/.*-catch-up.json"} {
			paths, err := filepath.Glob(filepath.Join(root, pattern))
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range paths {
				found = append(found, filepath.Base(filepath.Dir(path)))
			}
		}
		return found
	}
	if got := reports(); !slices.Equal(got, []string{filepath.Base(root)}) {
		t.Fatalf("a run from the root reported in %v", got)
	}
	if report, err := catchUp(one.Collection, nil, true); err != nil || readme("one") != "next\n" || readme("solo") != "repo-solo\n" {
		t.Fatalf("--all inside a member: %v %+v", err, report.Outcomes)
	}
	if got := reports(); !slices.Equal(got, []string{filepath.Base(root), "one"}) {
		t.Fatalf("a run inside a member reported in %v", got)
	}
}

func TestSelectionReportsUnusualMembers783(t *testing.T) {
	root, one := selectionProject(t)
	ctx := context.Background()
	fixtureFile(t, filepath.Join(root, "a1.2", CollectionDescriptorFile), "schema_version = 1\nproject = '..'\n", 0644)
	dotted, err := OpenCollection(filepath.Join(root, "a1.2"))
	if err != nil {
		t.Fatal(err)
	}
	addAdHoc(t, dotted, AdHocRepoOptions{Spec: "file://" + adHocSource(t, t.TempDir(), "repo-dotted")})

	_, err = DiscoverSelection(ctx, root, SelectionRequest{Command: "status", Example: "--no-watch"})
	if err == nil || !strings.Contains(err.Error(), "status a1.2 --no-watch`") {
		t.Fatalf("example: %v", err)
	}
	c, err := DiscoverSelection(ctx, root, SelectionRequest{Command: "status", Names: []string{"a1.2"}})
	if err != nil || filepath.Base(c.Collection) != "a1.2" {
		t.Fatalf("a suggested member was refused: %v", err)
	}
	for _, opt := range []CatchUpOptions{{Collections: []string{"a1.2"}, DryRun: true}, {All: true, DryRun: true}} {
		report, targets, err := one.CatchUpInventory(opt)
		if err != nil || report.ExitStatus != 0 || !slices.Contains(targetCollections(targets), "a1.2/repo-dotted") {
			t.Fatalf("%+v: %v %+v %v", opt, targetCollections(targets), report.Outcomes, err)
		}
	}
	if _, targets, err := dotted.CatchUpInventory(CatchUpOptions{DryRun: true}); err != nil || len(targets) != 1 {
		t.Fatalf("inside the member: %v %v", targetCollections(targets), err)
	}

	fixtureFile(t, filepath.Join(root, "a-broken", CollectionDescriptorFile), "schema_version = 2\nproject = '..'\n", 0644)
	_, err = DiscoverSelection(ctx, root, SelectionRequest{Command: "status"})
	if err == nil || !strings.Contains(err.Error(), "members: a-broken, a1.2, one, two") || !strings.Contains(err.Error(), "status a1.2`") {
		t.Fatalf("a member that cannot be read: %v", err)
	}
	for _, names := range [][]string{{"a-broken"}, {"one", "a-broken"}} {
		_, err := DiscoverSelection(ctx, root, SelectionRequest{Command: "status", Names: names})
		if err == nil || errors.Is(err, errNotProjectMember) || !strings.Contains(err.Error(), "a-broken cannot be read: invalid collection project association") {
			t.Fatalf("%v: %v", names, err)
		}
		if err := one.CheckSelection(ctx, names); err == nil || !strings.Contains(err.Error(), "invalid collection project association") {
			t.Fatalf("%v inside a member: %v", names, err)
		}
	}
	report, targets, err := one.CatchUpInventory(CatchUpOptions{All: true, DryRun: true})
	if err != nil || len(targets) != 3 || len(report.Outcomes) != 1 || report.Outcomes[0].Collection != "a-broken" || report.Outcomes[0].Outcome != "failed" {
		t.Fatalf("--all beside a member that cannot be read: %v %+v %v", targetCollections(targets), report.Outcomes, err)
	}
	if c, err := DiscoverSelection(ctx, root, SelectionRequest{Command: "catch-up", All: true}); err != nil || filepath.Base(c.Collection) != "a1.2" {
		t.Fatalf("root --all beside a member that cannot be read: %v", err)
	}
}

func TestSelectionNamesARetiredMember783(t *testing.T) {
	root, one := selectionProject(t)
	fixtureFile(t, filepath.Join(root, "two", retiredMarkerNames[0]), "", 0644)
	if _, err := DiscoverSelection(context.Background(), root, SelectionRequest{Command: "open", Names: []string{"two"}, NamesOnly: true}); err == nil || err.Error() != retiredFolderError(filepath.Join(root, "two")).Error()+" (members: one)" {
		t.Fatalf("from the root: %v", err)
	}
	report, _, err := one.CatchUpInventory(CatchUpOptions{Collections: []string{"one", "two"}})
	if err == nil || len(report.Outcomes) != 1 || report.Outcomes[0].Reason != unreadableRetired {
		t.Fatalf("inside a member: %+v %v", report.Outcomes, err)
	}
}

func TestRootNamesKeepAMemberThatCannotBeOpenedAsARow783(t *testing.T) {
	root, _ := selectionProject(t)
	fixtureFile(t, filepath.Join(root, "two", ".env.collection"), "TABA_CONFIG_ROOT=/synthetic/elsewhere\n", 0644)
	for _, names := range [][]string{{"two", "one"}, {"one", "two"}} {
		c, err := DiscoverSelection(context.Background(), root, SelectionRequest{Command: "catch-up", Names: names})
		if err != nil || filepath.Base(c.Collection) != "one" {
			t.Fatalf("%v: %v", names, err)
		}
		report, targets, err := c.CatchUpInventory(CatchUpOptions{Collections: names, DryRun: true})
		if err != nil || !slices.Equal(targetCollections(targets), []string{"one/repo-one"}) || len(report.Outcomes) != 1 || report.Outcomes[0].Collection != "two" {
			t.Fatalf("%v: %v %+v %v", names, targetCollections(targets), report.Outcomes, err)
		}
	}
}

func TestRootSelectionReportsEveryUnopenableMember783(t *testing.T) {
	root, _ := selectionProject(t)
	for _, name := range []string{"one", "two"} {
		fixtureFile(t, filepath.Join(root, name, ".env.collection"), "TABA_CONFIG_ROOT=/synthetic/elsewhere\n", 0644)
	}
	for _, req := range []SelectionRequest{{Command: "catch-up", All: true}, {Command: "catch-up", Names: []string{"one", "two"}}} {
		_, err := DiscoverSelection(context.Background(), root, req)
		if err == nil || !strings.Contains(err.Error(), "member collection one cannot be opened") || !strings.Contains(err.Error(), "member collection two cannot be opened") {
			t.Fatalf("%+v: %v", req, err)
		}
	}
}

func TestRootSelectorNamesNoMember783(t *testing.T) {
	root, _ := selectionProject(t)
	c, err := DiscoverSelection(context.Background(), root, SelectionRequest{Command: "catch-up", All: true})
	if err != nil {
		t.Fatal(err)
	}
	report, _, err := c.CatchUpInventory(CatchUpOptions{All: true, Repos: []string{"typo"}, DryRun: true})
	if err == nil || len(report.Outcomes) != 1 || report.Outcomes[0].Collection != "" || !sameCanonicalPath(report.Outcomes[0].CollectionPath, root) {
		t.Fatalf("%+v %v", report.Outcomes, err)
	}
}

func TestRolloutKeepsItsWorkspaceSweep783(t *testing.T) {
	root, one := selectionProject(t)
	fixtureFile(t, filepath.Join(root, "two", ".env.collection"), "TABA_CONFIG_ROOT=/synthetic/elsewhere\n", 0644)
	before := selectionTree(t, root)
	if _, targets, err := one.CatchUpInventory(RolloutOptions(false)); err == nil || err.Error() != "no collections" || len(targets) != 0 {
		t.Fatalf("rollout: %v %v", targetCollections(targets), err)
	}
	if !maps.Equal(before, selectionTree(t, root)) {
		t.Fatal("a rollout without a harness changed a member")
	}
}

func TestStatusSweepsProjectMembersOnly783(t *testing.T) {
	root, one := selectionProject(t)
	for _, name := range []string{"one", "two", "solo"} {
		c, err := OpenCollection(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		fixtureFile(t, filepath.Join(c.runtimeRoot(), "manifest.json"), "synthetic", 0600)
	}
	fromRoot, err := DiscoverSelection(context.Background(), root, SelectionRequest{Command: "status", All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*Context{one, fromRoot} {
		snapshot, _, err := c.StatusLiveSnapshot(true, true)
		if err != nil {
			t.Fatal(err)
		}
		var rows []string
		for _, r := range snapshot.Repos {
			rows = append(rows, r.Collection+"/"+r.Repo)
		}
		slices.Sort(rows)
		if !slices.Equal(rows, []string{"one/repo-one", "two/repo-two"}) || len(snapshot.Unreadable) != 0 {
			t.Fatalf("live --all: %v, unreadable %+v", rows, snapshot.Unreadable)
		}
		var services []string
		for _, item := range snapshot.Runtime {
			services = append(services, item.Collection)
		}
		if !slices.Equal(slices.Compact(services), []string{"one", "two"}) {
			t.Fatalf("services --all: %v", services)
		}
	}
}
