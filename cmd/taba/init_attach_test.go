package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taba.sh/taba/internal/taba"
)

// attachFixture is an adopted local project whose registry lists the
// project repository example-project, checked out under that name in main
// and in each further collection named.
func attachFixture(t *testing.T, base string, collections ...string) (root, project string) {
	t.Helper()
	root, appRemote := adoptFixture(t, base)
	if _, _, err := initCLI(t, root, "init", "--adopt", "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	project = adoptProjectRepository(t, base, "example-project", appRemote)
	source := filepath.Join(base, "project-checkout")
	git(t, base, "clone", "-q", project, source)
	if _, _, err := initCLI(t, filepath.Join(root, "main"), "add-repo", "--target", "main", source, "--json"); err != nil {
		t.Fatal(err)
	}
	for _, collection := range collections {
		if _, _, err := initCLI(t, root, "new", collection, "example-project", "--no-open", "--json"); err != nil {
			t.Fatal(err)
		}
	}
	return root, project
}

// checkoutState is the branch, commit and changes of a checkout.
func checkoutState(t *testing.T, dir string) string {
	t.Helper()
	return strings.Join([]string{
		git(t, dir, "branch", "--show-current"),
		git(t, dir, "rev-parse", "HEAD"),
		git(t, dir, "status", "--porcelain=v1", "--untracked-files=all"),
	}, "\n")
}

// ownerWorktrees lists the checkouts of owner, relative to root.
func ownerWorktrees(t *testing.T, root, owner string) []string {
	t.Helper()
	var paths []string
	for _, line := range strings.Split(git(t, root, "--git-dir="+owner, "worktree", "list", "--porcelain"), "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok && path != owner {
			if rel, err := filepath.Rel(root, path); err == nil {
				paths = append(paths, rel)
			}
		}
	}
	slices.Sort(paths)
	return paths
}

func stepsOf(t *testing.T, out string) []string {
	t.Helper()
	var steps []string
	for _, s := range decodeInit(t, out).Data.Steps {
		steps = append(steps, s.Action+" "+s.Path)
	}
	return steps
}

// TestAttachReplacesTheGeneratedRegistryMap (#762): the bare-owner map that
// registry refresh writes into a local project is not configuration, and
// attaching replaces it without anything moved by hand. A map that is not
// exactly that generated file is refused, before anything changes.
func TestAttachReplacesTheGeneratedRegistryMap(t *testing.T) {
	base := initEnv(t)
	root, appRemote := adoptFixture(t, base)
	if _, _, err := initCLI(t, root, "init", "--adopt", "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, root, "new", "second", "app", "--no-open", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := initCLI(t, filepath.Join(root, "main"), "registry", "refresh", "--json"); err != nil {
		t.Fatal(err)
	}
	registryMap := filepath.Join(root, ".taba", "config", ".harness-repos")
	generated, err := os.ReadFile(registryMap)
	if err != nil {
		t.Fatalf("registry refresh wrote no map in the local project: %v", err)
	}
	project := adoptProjectRepository(t, base, "example-project", appRemote)

	refused := func(why string) {
		t.Helper()
		tree := treeOf(t, root)
		for _, args := range [][]string{{"--dry-run"}, {"--yes"}} {
			if _, _, err := initCLI(t, root, append([]string{"init", "--remote", project, "--json"}, args...)...); err == nil || !strings.Contains(err.Error(), ".taba/config/.harness-repos is not the bare-owner map") {
				t.Fatalf("%s, %v: %v", why, args, err)
			}
			if after := treeOf(t, root); !slices.Equal(tree, after) {
				t.Fatalf("%s: a refused attach changed files:\nbefore %v\nafter  %v", why, tree, after)
			}
		}
	}
	writeFile(t, registryMap, string(generated)+"app="+filepath.Join(base, "elsewhere", "app.git")+"\n")
	refused("an owner outside .bare")
	writeFile(t, registryMap, strings.Replace(string(generated), "app.git", "other.git", 1))
	refused("an owner under another name")
	writeFile(t, registryMap, "app="+filepath.Join(root, ".bare", "app.git")+"\n")
	refused("no generated header")
	copied := filepath.Join(base, "copied-map")
	writeFile(t, copied, string(generated))
	if err := os.Remove(registryMap); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(copied, registryMap); err != nil {
		t.Fatal(err)
	}
	refused("a link")
	if err := os.Remove(registryMap); err != nil {
		t.Fatal(err)
	}
	writeFile(t, registryMap, string(generated))

	tree := treeOf(t, root)
	dry, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	plan := decodeInit(t, dry).Data
	if i := slices.IndexFunc(plan.Steps, func(s taba.InitStep) bool { return s.Path == filepath.Join(root, ".taba") }); i < 0 || !strings.Contains(plan.Steps[i].Detail, "generated bare-owner map") {
		t.Fatalf("the plan does not say the map is removed: %+v", plan.Steps)
	}
	if !slices.ContainsFunc(plan.Next, func(s string) bool { return strings.Contains(s, "registry refresh") }) {
		t.Fatalf("the plan does not say how to write the map again: %v", plan.Next)
	}
	if after := treeOf(t, root); !slices.Equal(tree, after) {
		t.Fatalf("attach dry run changed files")
	}
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".taba")); !os.IsNotExist(err) {
		t.Fatalf("the local project's .taba stayed: %v", err)
	}
	for _, collection := range []string{"main", "second"} {
		if out, _, err := initCLI(t, filepath.Join(root, collection), "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
			t.Fatalf("%s after attaching: %v\n%s", collection, err, out)
		}
	}
	if _, _, err := initCLI(t, filepath.Join(root, "main"), "registry", "refresh", "--json"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "main", "harness", ".harness-repos"))
	if err != nil || !strings.Contains(string(data), "app="+filepath.Join(root, ".bare", "app.git")) || !strings.Contains(string(data), "example-project="+filepath.Join(root, ".bare", "example-project.git")) {
		t.Fatalf("registry refresh after attaching: %v\n%s", err, data)
	}
}

// TestAttachMovesTheProjectRepositoryCheckout (#763): a collection that has
// the project repository checked out under its own name keeps that one
// checkout, as harness/, on its branch or commit; a collection without one
// gets a new checkout. The plan says which, and a rerun completes nothing
// twice.
func TestAttachMovesTheProjectRepositoryCheckout(t *testing.T) {
	base := initEnv(t)
	root, project := attachFixture(t, base, "second", "third")
	if _, _, err := initCLI(t, root, "new", "fourth", "app", "--no-open", "--json"); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(root, ".bare", "example-project.git")
	second := filepath.Join(root, "second", "example-project")
	git(t, second, "switch", "-q", "-c", "feature")
	writeFile(t, filepath.Join(second, "feature.txt"), "published\n")
	git(t, second, "add", "feature.txt")
	git(t, second, "commit", "-q", "-m", "published work")
	git(t, second, "push", "-q", "origin", "feature")
	git(t, filepath.Join(root, "third", "example-project"), "switch", "-q", "--detach")
	before := map[string]string{}
	for _, collection := range []string{"main", "second", "third"} {
		before[collection] = checkoutState(t, filepath.Join(root, collection, "example-project"))
	}

	tree := treeOf(t, root)
	dry, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var moves []string
	for _, step := range stepsOf(t, dry) {
		if strings.HasPrefix(step, "move ") || strings.HasPrefix(step, "checkout ") {
			moves = append(moves, step)
		}
	}
	if !slices.Equal(moves, []string{
		"checkout " + filepath.Join(root, "fourth", "harness"),
		"move " + filepath.Join(root, "main", "harness"),
		"move " + filepath.Join(root, "second", "harness"),
		"move " + filepath.Join(root, "third", "harness"),
	}) {
		t.Fatalf("planned checkouts: %v", moves)
	}
	if text, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run"); err != nil || !strings.Contains(text, "on branch feature") || !strings.Contains(text, filepath.Join(root, "second", "example-project")) {
		t.Fatalf("the plan does not name the checkout that moves and its branch: %v\n%s", err, text)
	}
	if after := treeOf(t, root); !slices.Equal(tree, after) {
		t.Fatalf("attach dry run changed files")
	}

	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	for _, collection := range []string{"main", "second", "third"} {
		if _, err := os.Lstat(filepath.Join(root, collection, "example-project")); !os.IsNotExist(err) {
			t.Errorf("%s still has example-project: %v", collection, err)
		}
		if after := checkoutState(t, filepath.Join(root, collection, "harness")); after != before[collection] {
			t.Errorf("%s/harness is not the checkout that was there:\nbefore %q\nafter  %q", collection, before[collection], after)
		}
	}
	if got := ownerWorktrees(t, root, owner); !slices.Equal(got, []string{"fourth/harness", "main/harness", "second/harness", "third/harness"}) {
		t.Fatalf("checkouts of the project repository: %v", got)
	}
	for _, collection := range []string{"main", "second", "fourth"} {
		if out, _, err := initCLI(t, filepath.Join(root, collection), "project", "show", "--json"); err != nil || decodeInspection(t, out).Data.Location != "member-collection" {
			t.Fatalf("%s after attaching: %v\n%s", collection, err, out)
		}
		// Two checkouts of the project repository made status and service
		// discovery report it as ambiguous.
		t.Chdir(filepath.Join(root, collection))
		if out, stderr, err := statusCapture(t, "status", "--json"); err != nil || strings.Contains(out, "ambiguous") {
			t.Fatalf("status in %s after attaching: %v\n%s\n%s", collection, err, stderr, out)
		}
	}
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if got := ownerWorktrees(t, root, owner); len(got) != 4 {
		t.Fatalf("a rerun changed the checkouts: %v", got)
	}
}

// TestAttachRefusesCheckoutsThatWouldLoseWork (#763): before anything is
// written, attach names every member whose checkout under the project
// repository's name holds uncommitted changes, unpublished commits on a
// branch or detached, or belongs to another owner. A refused or declined
// plan changes nothing; once each is resolved, a rerun attaches.
func TestAttachRefusesCheckoutsThatWouldLoseWork(t *testing.T) {
	base := initEnv(t)
	root, project := attachFixture(t, base, "second", "third", "fourth")
	checkout := func(collection string) string { return filepath.Join(root, collection, "example-project") }
	writeFile(t, filepath.Join(checkout("main"), "taba.toml"), "# edited\n")
	writeFile(t, filepath.Join(checkout("main"), "draft.txt"), "uncommitted\n")
	git(t, checkout("second"), "switch", "-q", "-c", "local-work")
	git(t, checkout("second"), "commit", "-q", "--allow-empty", "-m", "unpublished on a branch")
	git(t, checkout("third"), "switch", "-q", "--detach")
	git(t, checkout("third"), "commit", "-q", "--allow-empty", "-m", "unpublished and detached")
	git(t, root, "--git-dir="+filepath.Join(root, ".bare", "example-project.git"), "worktree", "remove", checkout("fourth"))
	git(t, root, "clone", "-q", project, checkout("fourth"))

	states := func(collections ...string) []string {
		var s []string
		for _, collection := range collections {
			s = append(s, checkoutState(t, filepath.Join(root, collection, "example-project")))
		}
		return s
	}
	all := []string{"main", "second", "third", "fourth"}
	before, tree := states(all...), treeOf(t, root)
	unchanged := func(what string) {
		t.Helper()
		if after := treeOf(t, root); !slices.Equal(tree, after) {
			t.Fatalf("%s changed files:\nbefore %v\nafter  %v", what, tree, after)
		}
		if after := states(all...); !slices.Equal(before, after) {
			t.Fatalf("%s changed a checkout:\nbefore %q\nafter  %q", what, before, after)
		}
	}
	for _, args := range [][]string{{"--dry-run"}, {"--yes"}} {
		_, _, err := initCLI(t, root, append([]string{"init", "--remote", project, "--json"}, args...)...)
		if err == nil {
			t.Fatalf("%v attached over unsafe checkouts", args)
		}
		for _, want := range []string{
			checkout("main") + " cannot become " + filepath.Join(root, "main", "harness") + ": it has uncommitted changes (taba.toml, draft.txt)",
			checkout("second") + " cannot become " + filepath.Join(root, "second", "harness") + ": branch local-work has 1 commits that no remote has",
			checkout("third") + " cannot become " + filepath.Join(root, "third", "harness") + ": it is detached at ",
			checkout("fourth") + " cannot become " + filepath.Join(root, "fourth", "harness") + ": it is a checkout, but not a worktree of the project repository's owner",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v: the refusal does not name %q:\n%v", args, want, err)
			}
		}
		unchanged("a refused attach")
	}

	git(t, checkout("main"), "switch", "-q", "-c", "draft")
	git(t, checkout("main"), "add", "taba.toml", "draft.txt")
	git(t, checkout("main"), "commit", "-q", "-m", "draft")
	git(t, checkout("main"), "push", "-q", "origin", "draft")
	git(t, checkout("second"), "push", "-q", "origin", "local-work")
	git(t, checkout("third"), "switch", "-q", "-c", "rescued")
	git(t, checkout("third"), "push", "-q", "origin", "rescued")
	if err := os.RemoveAll(checkout("fourth")); err != nil {
		t.Fatal(err)
	}
	before, tree = states("main", "second", "third"), treeOf(t, root)

	initInteractive = func() bool { return true }
	initInput = strings.NewReader("n\n")
	if _, _, err := initCLI(t, root, "init", "--remote", project); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("declined plan: %v", err)
	}
	if after := treeOf(t, root); !slices.Equal(tree, after) {
		t.Fatalf("a declined attach changed files")
	}
	initInteractive = func() bool { return false }

	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	for i, collection := range []string{"main", "second", "third"} {
		if after := checkoutState(t, filepath.Join(root, collection, "harness")); after != before[i] {
			t.Errorf("%s/harness is not the checkout that was there:\nbefore %q\nafter  %q", collection, before[i], after)
		}
	}
	if got := ownerWorktrees(t, root, filepath.Join(root, ".bare", "example-project.git")); !slices.Equal(got, []string{"fourth/harness", "main/harness", "second/harness", "third/harness"}) {
		t.Fatalf("checkouts of the project repository: %v", got)
	}
}

// TestAttachCompletesAfterSomeCheckoutsMoved: an attach interrupted after
// some collections got harness/ is completed by a rerun. A second checkout
// beside an existing harness/ is removed when nothing in it could be lost,
// with its branch kept, and refused while removing it would delete ignored
// files.
func TestAttachCompletesAfterSomeCheckoutsMoved(t *testing.T) {
	base := initEnv(t)
	root, project := attachFixture(t, base, "second")
	owner := filepath.Join(root, ".bare", "example-project.git")
	git(t, root, "--git-dir="+owner, "worktree", "move", filepath.Join(root, "main", "example-project"), filepath.Join(root, "main", "harness"))
	second := filepath.Join(root, "second", "example-project")
	git(t, second, "switch", "-q", "-c", "kept")
	git(t, second, "push", "-q", "origin", "kept")
	git(t, root, "--git-dir="+owner, "worktree", "add", "-q", "--detach", filepath.Join(root, "second", "harness"), "main")
	writeFile(t, filepath.Join(owner, "info", "exclude"), "local.cache\n")
	writeFile(t, filepath.Join(second, "local.cache"), "ignored\n")

	tree := treeOf(t, root)
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json"); err == nil || !strings.Contains(err.Error(), "removing it would delete its ignored files (local.cache)") {
		t.Fatalf("ignored files in a second checkout: %v", err)
	}
	if after := treeOf(t, root); !slices.Equal(tree, after) {
		t.Fatalf("a refused attach changed files")
	}
	if err := os.Remove(filepath.Join(second, "local.cache")); err != nil {
		t.Fatal(err)
	}
	dry, _, err := initCLI(t, root, "init", "--remote", project, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	plan := decodeInit(t, dry).Data
	for _, s := range plan.Steps {
		if s.Action == "checkout" && !s.Done {
			t.Errorf("rerun would check out %s again", s.Path)
		}
	}
	if i := slices.IndexFunc(plan.Steps, func(s taba.InitStep) bool { return s.Action == "remove" && s.Path == second }); i < 0 || !strings.Contains(plan.Steps[i].Detail, "branch kept stays in the owner and on the remote") {
		t.Fatalf("the plan does not remove the second checkout keeping its branch: %+v", plan.Steps)
	}
	if _, _, err := initCLI(t, root, "init", "--remote", project, "--yes", "--json"); err != nil {
		t.Fatal(err)
	}
	if got := ownerWorktrees(t, root, owner); !slices.Equal(got, []string{"main/harness", "second/harness"}) {
		t.Fatalf("checkouts of the project repository: %v", got)
	}
	git(t, root, "--git-dir="+owner, "rev-parse", "--verify", "refs/heads/kept")
}
