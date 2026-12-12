package taba

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAttachSiblingsRefusesBusyLockedAndLinkedCheckouts(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "source")
	fixtureGit(t, "init", "-q", "-b", "main", source)
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "first")
	owner := filepath.Join(root, ".bare", "example-project.git")
	fixtureGit(t, "clone", "-q", "--bare", source, owner)
	fixtureGit(t, "--git-dir="+owner, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	fixtureGit(t, "--git-dir="+owner, "fetch", "-q", "origin")

	checkout := func(collection string) string {
		path := filepath.Join(root, collection, "example-project")
		fixtureGit(t, "--git-dir="+owner, "worktree", "add", "-q", "--detach", path, "origin/main")
		return path
	}
	record := func(path string) string {
		dir, err := worktreeRecord(path)
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	merging := checkout("merging")
	fixtureFile(t, filepath.Join(record(merging), "MERGE_HEAD"), "0\n", 0o644)
	indexed := checkout("indexed")
	fixtureFile(t, filepath.Join(record(indexed), "index.lock"), "", 0o644)
	locked := checkout("locked")
	fixtureGit(t, "--git-dir="+owner, "worktree", "lock", locked)
	clean := checkout("clean")
	aliased := checkout("aliased")
	if err := os.Symlink(aliased, filepath.Join(root, "aliased", "harness")); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(root, "linked", "example-project")
	if err := os.MkdirAll(filepath.Dir(linked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(clean, linked); err != nil {
		t.Fatal(err)
	}

	var collections []string
	for _, name := range []string{"merging", "indexed", "locked", "linked", "aliased"} {
		collections = append(collections, filepath.Join(root, name))
	}
	_, err = attachSiblings(owner, "example-project", collections)
	if err == nil {
		t.Fatal("unsafe checkouts were accepted")
	}
	for _, want := range []string{
		merging + " cannot become " + filepath.Join(root, "merging", "harness") + ": a merge is in progress in it",
		indexed + " cannot become " + filepath.Join(root, "indexed", "harness") + ": a Git process holds " + filepath.Join(record(indexed), "index.lock"),
		locked + " cannot become " + filepath.Join(root, "locked", "harness") + ": it is locked with git worktree lock; unlock it with git -C " + locked + " worktree unlock " + locked,
		linked + " cannot become " + filepath.Join(root, "linked", "harness") + ": it is a link to a checkout",
		aliased + " cannot become " + filepath.Join(root, "aliased", "harness") + ": " + filepath.Join(root, "aliased", "harness") + " is a link",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q:\n%v", want, err)
		}
	}

	found, err := attachSiblings(owner, "example-project", []string{filepath.Join(root, "clean")})
	if err != nil || len(found) != 1 || found[0].path != clean || found[0].remove {
		t.Fatalf("a clean, published checkout: %+v, %v", found, err)
	}
	named := filepath.Join(root, "named")
	fixtureGit(t, "--git-dir="+owner, "worktree", "add", "-q", "--detach", filepath.Join(named, "harness"), "origin/main")
	if found, err := attachSiblings(owner, "harness", []string{named}); err != nil || len(found) != 0 {
		t.Fatalf("a project repository named harness found itself beside harness: %+v, %v", found, err)
	}
	if _, err := os.Stat(filepath.Join(named, "HARNESS")); err != nil {
		t.Log("case-sensitive volume: a name differing only in case is another directory")
		return
	}
	if found, err := attachSiblings(owner, "Harness", []string{named}); err != nil || len(found) != 0 {
		t.Fatalf("on a case-insensitive volume, Harness found harness as a second checkout: %+v, %v", found, err)
	}
}

func TestRegistryMapProblemNamesWhatIsNotGenerated(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "map")
	for _, tc := range []struct{ content, want string }{
		{registryMapHeader + "app=" + filepath.Join(root, ".bare", "app.git") + "\n", ""},
		{registryMapHeader, ""},
		{"app=" + filepath.Join(root, ".bare", "app.git") + "\n", "does not start with the generated header"},
		{registryMapHeader + "# mine\n", `its line "# mine" does not map a repository to an owner`},
		{registryMapHeader + "app=/elsewhere/app.git\n", "it maps app to /elsewhere/app.git, not to " + filepath.Join(root, ".bare", "app.git")},
		{registryMapHeader + "app=" + filepath.Join(root, ".bare", "other.git") + "\n", "it maps app to " + filepath.Join(root, ".bare", "other.git")},
	} {
		fixtureFile(t, path, tc.content, 0o644)
		if got := registryMapProblem(path, root); tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%q: %q, want %q", tc.content, got, tc.want)
		}
	}
}
