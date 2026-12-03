package taba

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The marker probe runs before the live view, so it must agree with full
// discovery about which folders are outside every collection.
func TestStatusOutsideCollectionAgreesWithDiscovery(t *testing.T) {
	layouts := map[string]func(root string){
		"plain": func(string) {},
		"legacy collection": func(root string) {
			fixtureFile(t, filepath.Join(root, "harness", ".harness-repos.yml"), "repos: []\n", 0644)
		},
		"ad-hoc collection": func(root string) {
			fixtureFile(t, filepath.Join(root, ".wtc", "config", "repos.yml"), "repos: []\n", 0644)
		},
		"project": func(root string) {
			fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "schema_version = 1\nmode = \"local\"\n", 0644)
		},
		"malformed project": func(root string) { fixtureFile(t, filepath.Join(root, ProjectDescriptorFile), "not toml", 0644) },
		"collection marker": func(root string) {
			fixtureFile(t, filepath.Join(root, CollectionDescriptorFile), "schema_version = 1\n", 0644)
		},
		"retired collection": func(root string) { fixtureFile(t, filepath.Join(root, retiredMarkerNames[0]), "{}\n", 0644) },
	}
	for name, layout := range layouts {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			layout(root)
			nested := filepath.Join(root, "app", "src")
			if err := os.MkdirAll(nested, 0755); err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{root, nested} {
				location, err := DiscoverLocation(dir)
				want := err == nil && location.Kind == LocationUninitialized
				if got := StatusOutsideCollection(dir); got != want {
					t.Fatalf("%s: probe says outside=%v, discovery says kind=%q err=%v", dir, got, location.Kind, err)
				}
			}
		})
	}
	missing := filepath.Join(t.TempDir(), "missing")
	location, err := DiscoverLocation(missing)
	if got, want := StatusOutsideCollection(missing), err == nil && location.Kind == LocationUninitialized; got != want {
		t.Fatalf("missing start: probe says outside=%v, discovery says kind=%q err=%v", got, location.Kind, err)
	}
}

const statusStandalonePRs = `[{"number":7,"headRefName":"topic","state":"OPEN","isDraft":false,"title":"Synthetic change","baseRefName":"main","reviewDecision":"APPROVED","statusCheckRollup":[{"conclusion":"SUCCESS","status":"COMPLETED"}]}]`

// statusStandaloneFixture is a checkout on branch topic, one commit ahead of
// origin/main, with one untracked file. gh answers list calls with prs.
func statusStandaloneFixture(t *testing.T, remote, prs string) string {
	t.Helper()
	t.Setenv("PATH", fixtureSystemPath(t))
	t.Setenv("TMPDIR", t.TempDir())
	dir := filepath.Join(t.TempDir(), "app")
	fixtureGit(t, "init", "-q", "-b", "main", dir)
	fixtureGit(t, "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "base")
	fixtureGit(t, "-C", dir, "remote", "add", "origin", remote)
	fixtureGit(t, "-C", dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	fixtureGit(t, "-C", dir, "switch", "-qc", "topic")
	fixtureGit(t, "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "change")
	fixtureFile(t, filepath.Join(dir, "untracked.txt"), "x\n", 0644)
	bin := t.TempDir()
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\n[ \"$2\" = list ] || exit 3\nprintf '%s\\n' '"+prs+"'\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// statusStandaloneFiles is everything in the checkout a user could see:
// the work tree outside .git, Git's own view of it, and every ref.
func statusStandaloneFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{
		"git status": fixtureGit(t, "-C", dir, "status", "--porcelain", "--ignored", "--untracked-files=all"),
		"refs":       fixtureGit(t, "-C", dir, "for-each-ref"),
		"HEAD":       fixtureGit(t, "-C", dir, "symbolic-ref", "HEAD"),
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "FETCH_HEAD")); err == nil {
		files["FETCH_HEAD"] = "present"
	}
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == ".git" {
			return filepath.SkipDir
		}
		if !entry.IsDir() {
			data, err := os.ReadFile(path)
			files[path] = string(data)
			return err
		}
		files[path] = "dir"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func statusStandaloneOpen(t *testing.T, start string) *Context {
	t.Helper()
	c, ok, err := OpenStandaloneContext(context.Background(), start)
	if err != nil || !ok {
		t.Fatalf("open standalone %s: ok=%v err=%v", start, ok, err)
	}
	return c
}

// A Git checkout outside every collection runs the complete status collector
// as a collection of one: its row, its branch's PR, the same renderers. It
// fetches, writes, records and moves nothing in the checkout.
func TestStatusStandaloneRunsCollectionPipeline(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://github.com/example/app.git", statusStandalonePRs)
	before := statusStandaloneFiles(t, dir)
	c := statusStandaloneOpen(t, filepath.Join(dir))
	snapshot, _, err := c.StatusLiveSnapshotWithFetchAge(false, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Standalone || snapshot.Collection != "app" || len(snapshot.Repos) != 1 {
		t.Fatalf("snapshot: %+v", snapshot)
	}
	r := snapshot.Repos[0]
	if r.Dir != "app" || r.Repo != "app" || r.Branch != "topic" || r.Ahead != 1 || r.Behind != 0 || r.Changed != 1 || r.ComparisonRef != "origin/main" || filepath.Base(r.Worktree) != "app" {
		t.Fatalf("repository row: %+v", r)
	}
	if r.PR == nil || r.PR.Number != "7" || r.PR.URL != "https://github.com/example/app/pull/7" || r.PR.Review != "approved" {
		t.Fatalf("branch PR: %+v", r.PR)
	}
	if r.Next != nil || r.Choices != nil || len(snapshot.Retirement) != 0 {
		t.Fatalf("collection steps offered for a standalone checkout: next=%+v choices=%+v retirement=%+v", r.Next, r.Choices, snapshot.Retirement)
	}
	if len(snapshot.PRs) != 1 || snapshot.PRs[0].EnlistCommand != "" || snapshot.PRsEmptyHint {
		t.Fatalf("PR section suggests enlisting into the checkout: %+v", snapshot.PRs)
	}
	markdown := snapshot.Markdown()
	for _, want := range []string{"# app", StatusStandaloneNote, "**app** (`topic`)", "PR #7", "Synthetic change"} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("Markdown lacks %q:\n%s", want, markdown)
		}
	}
	for _, unwanted := range []string{"init", "enlist", "catch-up", "retire"} {
		if strings.Contains(markdown, unwanted) {
			t.Fatalf("Markdown suggests %q for a standalone checkout:\n%s", unwanted, markdown)
		}
	}
	// The refresh path reopens the same checkout, and the live view's
	// watcher lease is not a file in it.
	receiver, err := c.StatusReadContext(context.Background())
	if err != nil || !receiver.Standalone || receiver.Collection != c.Collection {
		t.Fatalf("reopen: %+v %v", receiver, err)
	}
	cleanup, err := receiver.RegisterStatusWatcherContext(context.Background(), func() {})
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := receiver.StatusForegroundSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if local, err := receiver.StatusLocalSnapshot(false); err != nil || !local.Standalone || len(local.Repos) != 1 || local.Repos[0].PR != nil {
		t.Fatalf("local preview: %+v %v", local, err)
	}
	if after := statusStandaloneFiles(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatalf("status changed the checkout:\nbefore %v\nafter  %v", before, after)
	}
}

// What a checkout already carries shows up: an enlisted PR registry and
// declared services. Status reads them and leaves them as they were: a PR
// merged from the checked-out branch is neither recorded nor returned from.
func TestStatusStandalonePicksUpEnlistedPRsAndServices(t *testing.T) {
	merged := `[{"number":5,"headRefName":"topic","state":"MERGED","isDraft":false,"title":"Earlier change","baseRefName":"main","mergedAt":"2026-01-02T00:00:00Z"}]`
	dir := statusStandaloneFixture(t, "https://github.com/example/app.git", merged)
	fixtureFile(t, filepath.Join(dir, ".wtc-prs"), "app 5 topic - Earlier change\n", 0644)
	fixtureFile(t, filepath.Join(dir, ".harness", "dekit.tasks.yaml"), "tasks:\n web/server:\n  cmd: [sh, -c, 'sleep 60']\n", 0644)
	before := statusStandaloneFiles(t, dir)
	c := statusStandaloneOpen(t, dir)
	snapshot, _, err := c.StatusLiveSnapshotWithFetchAge(false, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.PRs) != 1 || snapshot.PRs[0].Number != "5" || snapshot.PRs[0].NotEnlisted || !snapshot.PRs[0].OnBranch {
		t.Fatalf("enlisted PR merged from the checked-out branch: %+v", snapshot.PRs)
	}
	if r := snapshot.Repos[0]; r.Branch != "topic" || r.Next != nil {
		t.Fatalf("merged branch row: %+v", r)
	}
	services := 0
	for _, item := range snapshot.Runtime {
		if item.Path == "app/web/server" && item.State == "unconfigured" && item.Collection == "app" {
			services++
		} else if item.Error != "" {
			t.Fatalf("runtime diagnostic for a standalone checkout: %+v", item)
		}
	}
	if services != 1 {
		t.Fatalf("declared service: %+v", snapshot.Runtime)
	}
	if after := statusStandaloneFiles(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatalf("status changed the checkout:\nbefore %v\nafter  %v", before, after)
	}
}

func TestStatusStandaloneDegradesWithoutForge(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://github.com/example/app.git", statusStandalonePRs)
	bin := t.TempDir()
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\nexit 3\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	snapshot, _, err := statusStandaloneOpen(t, dir).StatusLiveSnapshotWithFetchAge(false, false, 0)
	if err != nil || len(snapshot.Repos) != 1 || snapshot.Repos[0].PR != nil || snapshot.Repos[0].Branch != "topic" {
		t.Fatalf("forge failure: %v %+v", err, snapshot.Repos)
	}
}

func TestStatusStandaloneOpensOnlyCheckoutsOutsideCollections(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://example.invalid/app.git", statusStandalonePRs)
	nested := filepath.Join(dir, "src")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	if c := statusStandaloneOpen(t, nested); filepath.Base(c.Collection) != "app" {
		t.Fatalf("a subfolder opened %s, not its checkout", c.Collection)
	}
	fixtureGit(t, "-C", dir, "checkout", "-q", "--detach")
	snapshot, err := statusStandaloneOpen(t, dir).StatusLocalSnapshot(false)
	if err != nil || len(snapshot.Repos) != 1 || snapshot.Repos[0].BranchKind != "detached" {
		t.Fatalf("detached checkout: %v %+v", err, snapshot.Repos)
	}
	if _, ok, err := OpenStandaloneContext(context.Background(), t.TempDir()); ok || err != nil {
		t.Fatalf("a folder outside Git opened: ok=%v err=%v", ok, err)
	}
	collection := t.TempDir()
	fixtureFile(t, filepath.Join(collection, ".wtc", "config", "repos.yml"), "repos: []\n", 0644)
	fixtureGit(t, "init", "-q", filepath.Join(collection, "app"))
	if _, ok, err := OpenStandaloneContext(context.Background(), filepath.Join(collection, "app")); ok || err != nil {
		t.Fatalf("a collection's repository opened standalone: ok=%v err=%v", ok, err)
	}
	// A checkout that became a collection is no longer refreshed as one.
	c := statusStandaloneOpen(t, dir)
	fixtureFile(t, filepath.Join(dir, ".wtc", "config", "repos.yml"), "repos: []\n", 0644)
	if _, err := c.StatusReadContext(context.Background()); err == nil {
		t.Fatal("refresh reopened a checkout that is now a collection")
	}
}

func TestStatusStandaloneUsesOriginDefaultBranch(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://example.invalid/app.git", statusStandalonePRs)
	fixtureGit(t, "-C", dir, "update-ref", "refs/remotes/origin/develop", "refs/remotes/origin/main")
	fixtureGit(t, "-C", dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	snapshot, err := statusStandaloneOpen(t, dir).StatusLocalSnapshot(false)
	if err != nil || snapshot.Repos[0].ComparisonRef != "origin/develop" {
		t.Fatalf("default branch: %v %+v", err, snapshot.Repos)
	}
}

// A deadline during the forge read ends the collection with the context's
// error, as for a collection; nothing is written meanwhile.
func TestStatusStandaloneDeadlineWritesNothing(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://github.com/example/app.git", statusStandalonePRs)
	bin := t.TempDir()
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\nexec sleep 5\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	before := statusStandaloneFiles(t, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	c, ok, err := OpenStandaloneContext(ctx, dir)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	started := time.Now()
	if _, _, err := c.StatusLiveSnapshotWithFetchAge(false, false, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("collection error: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Fatalf("the deadline did not end the forge read: %s", elapsed)
	}
	if after := statusStandaloneFiles(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatalf("status changed the checkout:\nbefore %v\nafter  %v", before, after)
	}
}

// Ordinary repositories without a resolvable development tip still get their
// status, with the counts that need the tip shown as unknown.
func TestStatusStandaloneTipThatDoesNotResolve(t *testing.T) {
	t.Setenv("PATH", fixtureSystemPath(t))
	t.Setenv("TMPDIR", t.TempDir())
	commit := func(dir string) {
		fixtureGit(t, "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "base")
	}
	for _, scenario := range []struct {
		name, branch, remote, ref string
		unknown                   bool
	}{
		{name: "no remote on master", branch: "master", ref: "master"},
		{name: "no remote on trunk", branch: "trunk", ref: "main", unknown: true},
		{name: "origin never fetched", branch: "main", remote: "https://example.invalid/app.git", ref: "origin/main", unknown: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "app")
			fixtureGit(t, "init", "-q", "-b", scenario.branch, dir)
			commit(dir)
			if scenario.remote != "" {
				fixtureGit(t, "-C", dir, "remote", "add", "origin", scenario.remote)
			}
			for _, local := range []bool{true, false} {
				c := statusStandaloneOpen(t, dir)
				var snapshot StatusSnapshot
				var err error
				if local {
					snapshot, err = c.StatusLocalSnapshot(false)
				} else {
					snapshot, _, err = c.StatusLiveSnapshotWithFetchAge(false, false, 0)
				}
				if err != nil {
					t.Fatalf("local=%v: %v", local, err)
				}
				r := snapshot.Repos[0]
				if r.ComparisonRef != scenario.ref || r.BehindUnknown != scenario.unknown || r.AheadUnknown != scenario.unknown || r.Branch != scenario.branch {
					t.Fatalf("local=%v: %+v", local, r)
				}
			}
		})
	}
}

// A checkout behind its tip shows ↓ without the collection's catch-up line.
func TestStatusStandaloneBehindHasNoCatchUpLine(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://example.invalid/app.git", statusStandalonePRs)
	tree := fixtureGit(t, "-C", dir, "rev-parse", "origin/main^{tree}")
	next := fixtureGit(t, "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit-tree", tree, "-p", "origin/main", "-m", "advance")
	fixtureGit(t, "-C", dir, "update-ref", "refs/remotes/origin/main", next)
	snapshot, err := statusStandaloneOpen(t, dir).StatusLocalSnapshot(false)
	if err != nil || snapshot.Repos[0].Behind != 1 || snapshot.StaleCount != 1 {
		t.Fatalf("behind: %v %+v", err, snapshot.Repos)
	}
	if markdown := snapshot.Markdown(); !strings.Contains(markdown, "↓1") || strings.Contains(markdown, "catch-up") {
		t.Fatalf("Markdown:\n%s", markdown)
	}
}
