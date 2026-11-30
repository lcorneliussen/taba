package wtc

import (
	"context"
	"os"
	"path/filepath"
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

func statusStandaloneFixture(t *testing.T, remote string) string {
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
	return dir
}

func TestStatusStandaloneReportsBranchPR(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://github.com/example/app.git")
	bin := t.TempDir()
	payload := `[{"number":7,"headRefName":"topic","state":"OPEN","isDraft":false,"title":"Synthetic change","baseRefName":"main","reviewDecision":"APPROVED","statusCheckRollup":[{"conclusion":"SUCCESS","status":"COMPLETED"}]}]`
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\n[ \"$2\" = list ] || exit 3\nprintf '%s\\n' '"+payload+"'\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	status, ok, err := StatusStandaloneContext(context.Background(), filepath.Join(dir), true)
	if err != nil || !ok {
		t.Fatalf("standalone status: ok=%v err=%v", ok, err)
	}
	r := status.Repo
	if !status.NotCollection || r.Collection != "" || r.Branch != "topic" || r.Ahead != 1 || r.Behind != 0 || r.Changed != 1 || r.UpstreamState != "none" || r.ComparisonRef != "origin/main" {
		t.Fatalf("local facts: %+v", r)
	}
	if status.PRLookup != "found" || r.PR == nil || r.PR.Number != "7" || r.PR.URL != "https://github.com/example/app/pull/7" {
		t.Fatalf("branch PR: lookup=%s pr=%+v", status.PRLookup, r.PR)
	}
	for _, report := range []string{status.Text(), status.Markdown()} {
		for _, want := range []string{"topic", "↑1 ↓0 vs origin/main", "±1", "#7", "✓ approved", "not a worktree collection", "init`"} {
			if !strings.Contains(report, want) {
				t.Fatalf("report lacks %q:\n%s", want, report)
			}
		}
	}
	if strings.Contains(status.Text(), "`topic`") {
		t.Fatalf("terminal report quotes the branch as Markdown:\n%s", status.Text())
	}
}

func TestStatusStandaloneDegradesWithoutForge(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://github.com/example/app.git")
	bin := t.TempDir()
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\nexit 3\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	status, ok, err := StatusStandaloneContext(context.Background(), dir, true)
	if err != nil || !ok || status.PRLookup != "unavailable" || status.Repo.PR != nil || status.Repo.Branch != "topic" {
		t.Fatalf("forge failure: ok=%v err=%v lookup=%s repo=%+v", ok, err, status.PRLookup, status.Repo)
	}
	if !strings.Contains(status.Text(), "forge unavailable") {
		t.Fatalf("report hides the failed forge read:\n%s", status.Text())
	}
	status, _, _ = StatusStandaloneContext(context.Background(), dir, false)
	if status.PRLookup != "skipped" || strings.Contains(status.Text(), "PR ") {
		t.Fatalf("local preview read or reported a PR: %s\n%s", status.PRLookup, status.Text())
	}
}

func TestStatusStandaloneDetachedAndOutsideGit(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://example.invalid/app.git")
	fixtureGit(t, "-C", dir, "checkout", "-q", "--detach")
	status, ok, err := StatusStandaloneContext(context.Background(), filepath.Join(dir), true)
	if err != nil || !ok {
		t.Fatalf("detached: ok=%v err=%v", ok, err)
	}
	if status.PRLookup != "detached" || status.Repo.Branch != "" || !strings.HasPrefix(status.Repo.BranchDisplay, "detached at ") {
		t.Fatalf("detached checkout: %s %+v", status.PRLookup, status.Repo)
	}
	if _, ok, err := StatusStandaloneContext(context.Background(), t.TempDir(), true); ok || err != nil {
		t.Fatalf("a folder outside Git was read as a checkout: ok=%v err=%v", ok, err)
	}
}

// statusStandaloneAdvance points ref at n new empty commits on top of it.
func statusStandaloneAdvance(t *testing.T, dir, ref string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		tree := fixtureGit(t, "-C", dir, "rev-parse", ref+"^{tree}")
		commit := fixtureGit(t, "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit-tree", tree, "-p", ref, "-m", "advance")
		fixtureGit(t, "-C", dir, "update-ref", ref, commit)
	}
}

// A pushed feature branch counts both ways against its own upstream, not the
// default branch, however far that has moved.
func TestStatusStandaloneTrackingCountsAgainstUpstream(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://example.invalid/app.git")
	fixtureGit(t, "-C", dir, "update-ref", "refs/remotes/origin/topic", "HEAD")
	fixtureGit(t, "-C", dir, "branch", "-q", "--set-upstream-to=origin/topic")
	statusStandaloneAdvance(t, dir, "refs/remotes/origin/main", 5)
	status, _, err := StatusStandaloneContext(context.Background(), dir, false)
	r := status.Repo
	if err != nil || r.UpstreamState != "tracking" || r.Ahead != 0 || r.Behind != 0 || r.AheadRef != "origin/topic" || r.ComparisonRef != "origin/topic" {
		t.Fatalf("tracking counts: %v %+v", err, r)
	}
	if text := status.Text(); !strings.Contains(text, "→ origin/topic  up to date\n") {
		t.Fatalf("up-to-date tracking branch:\n%s", text)
	}
	statusStandaloneAdvance(t, dir, "refs/remotes/origin/topic", 2)
	status, _, _ = StatusStandaloneContext(context.Background(), dir, false)
	if r := status.Repo; r.Ahead != 0 || r.Behind != 2 || !strings.Contains(status.Text(), "→ origin/topic  ↑0 ↓2\n") {
		t.Fatalf("new upstream commits: %+v\n%s", r, status.Text())
	}
	fixtureGit(t, "-C", dir, "update-ref", "-d", "refs/remotes/origin/topic")
	status, _, _ = StatusStandaloneContext(context.Background(), dir, false)
	if status.Repo.UpstreamState != "gone" || !strings.Contains(status.Text(), "upstream gone") {
		t.Fatalf("gone upstream: %+v\n%s", status.Repo, status.Text())
	}
}

func TestStatusStandaloneUsesOriginDefaultBranch(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://example.invalid/app.git")
	fixtureGit(t, "-C", dir, "update-ref", "refs/remotes/origin/develop", "refs/remotes/origin/main")
	statusStandaloneAdvance(t, dir, "refs/remotes/origin/develop", 3)
	fixtureGit(t, "-C", dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	status, _, err := StatusStandaloneContext(context.Background(), dir, true)
	if r := status.Repo; err != nil || r.ComparisonRef != "origin/develop" || r.Ahead != 1 || r.Behind != 3 {
		t.Fatalf("origin default branch: %v %+v", err, r)
	}
	if status.PRLookup != "unsupported" || !strings.Contains(status.Text(), "no upstream  ↑1 ↓3 vs origin/develop") || !strings.Contains(status.Text(), "not on a supported forge") {
		t.Fatalf("report: %s\n%s", status.PRLookup, status.Text())
	}
}

func TestStatusStandaloneNoOpenPR(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://github.com/example/app.git")
	bin := t.TempDir()
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\n[ \"$2\" = list ] || exit 3\nprintf '[]\\n'\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	status, _, err := StatusStandaloneContext(context.Background(), dir, true)
	if err != nil || status.PRLookup != "none" || status.Repo.PR != nil || !strings.Contains(status.Text(), "none open for this branch") {
		t.Fatalf("no PR: %v %s\n%s", err, status.PRLookup, status.Text())
	}
}

func TestStatusStandaloneRendersTreeAndUnknownCounts(t *testing.T) {
	status := StatusStandalone{Root: "/synthetic/app", Hint: "hint", Repo: StatusRepo{BranchKind: "branch", BranchDisplay: "topic", UpstreamState: "none",
		AheadRef: "origin/main", ComparisonRef: "origin/main", Ahead: 2, BehindUnknown: true, Changed: 3, Conflict: true}}
	text := status.Text()
	for _, want := range []string{"↑2 behind unknown (origin/main does not resolve) vs origin/main", "±3 changed or untracked; ✗ unresolved conflicts"} {
		if !strings.Contains(text, want) {
			t.Fatalf("report lacks %q:\n%s", want, text)
		}
	}
	status.Repo.Conflict, status.Repo.Operation = false, "rebase-merge"
	status.Repo.AheadUnknown = true
	text = status.Text()
	for _, want := range []string{"ahead/behind unknown (origin/main does not resolve)", "⚠ in-progress rebase-merge"} {
		if !strings.Contains(text, want) {
			t.Fatalf("report lacks %q:\n%s", want, text)
		}
	}
	status.Repo.UpstreamState, status.Repo.AheadRef, status.Repo.AheadUnknown, status.Repo.BehindUnknown = "tracking", "origin/topic", false, false
	if text = status.Text(); !strings.Contains(text, "→ origin/topic  ↑2 vs origin/topic  ↓0 vs origin/main") {
		t.Fatalf("counts against different refs must each name theirs:\n%s", text)
	}
}

// A deadline during the PR lookup keeps the local facts already read and
// reports the PR as unavailable rather than failing the command.
func TestStatusStandaloneDeadlineDuringPRLookupKeepsLocalFacts(t *testing.T) {
	dir := statusStandaloneFixture(t, "https://github.com/example/app.git")
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	local, _, err := StatusStandaloneContext(context.Background(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := filepath.Join(t.TempDir(), "gh-started")
	fixtureFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\n: > '"+calls+"'\nexec sleep 30\n", 0755)
	go func() {
		for {
			if _, err := os.Stat(calls); err == nil {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	status, ok, err := StatusStandaloneContext(ctx, dir, true)
	if err != nil || !ok {
		t.Fatalf("deadline during the PR lookup failed the report: ok=%v err=%v", ok, err)
	}
	if status.PRLookup != "unavailable" || status.Repo.PR != nil {
		t.Fatalf("PR lookup after the deadline: %s %+v", status.PRLookup, status.Repo.PR)
	}
	if r := status.Repo; r.Branch != local.Repo.Branch || r.Ahead != local.Repo.Ahead || r.Changed != local.Repo.Changed || r.ComparisonRef != local.Repo.ComparisonRef {
		t.Fatalf("local facts changed: %+v vs %+v", r, local.Repo)
	}
	if !strings.Contains(status.Text(), "forge unavailable") {
		t.Fatalf("report:\n%s", status.Text())
	}
}
