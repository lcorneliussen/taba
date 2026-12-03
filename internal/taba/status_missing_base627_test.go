package taba

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/gitref"
)

// missingBase627Collection checks out the registered widget beside the
// healthy harness and enlists one harness pull request that a fake gh
// answers, so a status read never reaches a forge.
func missingBase627Collection(t *testing.T) (*Context, string) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \"$2\" in\n" +
		"  list) printf '[]\\n' ;;\n" +
		"  view) printf '{\"number\":7,\"state\":\"OPEN\",\"title\":\"Synthetic PR\",\"statusCheckRollup\":[{\"conclusion\":\"SUCCESS\",\"status\":\"COMPLETED\"}]}\\n' ;;\n" +
		"  *) exit 2 ;;\nesac\n"
	fixtureFile(t, filepath.Join(bin, "gh"), script, 0755)
	c := newWorkspaceFixture(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	owner := filepath.Join(c.Workspace, ".bare", "widget.git")
	widget := filepath.Join(c.Collection, "widget")
	fixtureGit(t, "--git-dir="+owner, "worktree", "add", "-q", "--detach", widget, "origin/main")
	fixtureFile(t, c.PRFile(), "agent-harness 7 - https://github.com/example/agent-harness/pull/7 Synthetic PR\n", 0600)
	return c, widget
}

// emptyOrigin627 is the #627 owner: origin is configured but has never been
// pushed to or fetched, while local main and topic exist without upstreams.
func emptyOrigin627(t *testing.T, c *Context, widget string) {
	t.Helper()
	owner := filepath.Join(c.Workspace, ".bare", "widget.git")
	empty := filepath.Join(c.Workspace, "empty-widget.git")
	fixtureGit(t, "init", "-q", "--bare", empty)
	fixtureGit(t, "--git-dir="+owner, "branch", "-q", "--no-track", "main", "origin/main")
	fixtureGit(t, "--git-dir="+owner, "remote", "set-url", "origin", empty)
	fixtureGit(t, "--git-dir="+owner, "update-ref", "-d", "refs/remotes/origin/main")
	fixtureGit(t, "-C", widget, "switch", "-q", "-c", "topic", "main")
}

func missingBase627Rows(t *testing.T, snapshot StatusSnapshot) (harness, widget StatusRepo) {
	t.Helper()
	found := map[string]StatusRepo{}
	for _, row := range snapshot.Repos {
		found[row.Dir] = row
	}
	harness, okHarness := found["harness"]
	widget, okWidget := found["widget"]
	if !okHarness || !okWidget {
		t.Fatalf("status dropped a sibling row: %+v", snapshot.Repos)
	}
	if harness.AheadUnknown || harness.BehindUnknown || harness.Diagnostic != "" {
		t.Fatalf("healthy sibling degraded: %+v", harness)
	}
	return harness, widget
}

// statusMissingBase627Clean asserts the rendered report keeps every row and
// PR, and never repeats raw Git failures or local paths.
func statusMissingBase627Clean(t *testing.T, c *Context, snapshot StatusSnapshot, wantText ...string) {
	t.Helper()
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	markdown := snapshot.Markdown()
	for name, text := range map[string]string{"json": string(data), "markdown": markdown} {
		for _, raw := range []string{"rev-list", "fatal:", "exit status", "unknown revision"} {
			if strings.Contains(text, raw) {
				t.Fatalf("%s repeats raw git failure %q:\n%s", name, raw, text)
			}
		}
	}
	if strings.Contains(markdown, c.Workspace) {
		t.Fatalf("markdown names a local path:\n%s", markdown)
	}
	for _, want := range append([]string{"**harness**", "**widget**", "#7"}, wantText...) {
		if !strings.Contains(markdown, want) {
			t.Fatalf("markdown lacks %q:\n%s", want, markdown)
		}
	}
	if !strings.Contains(string(data), `"ahead_unknown":true`) || !strings.Contains(string(data), `"diagnostic":`) {
		t.Fatalf("json hides the degraded row:\n%s", data)
	}
}

// The #627 reproduction: a registered repository whose origin has no fetched
// branches kept the whole local snapshot from loading.
func TestStatus627EmptyOriginKeepsSiblingsAndPRs(t *testing.T) {
	c, widget := missingBase627Collection(t)
	emptyOrigin627(t, c, widget)
	snapshot, err := c.StatusForgePreview()
	if err != nil {
		t.Fatalf("one repository's missing base failed status: %v", err)
	}
	if len(snapshot.PRs) != 1 || snapshot.PRs[0].Number != "7" {
		t.Fatalf("enlisted PR dropped: %+v", snapshot.PRs)
	}
	if len(snapshot.Unreadable) != 0 {
		t.Fatalf("a missing base is not an unreadable repository: %+v", snapshot.Unreadable)
	}
	_, row := missingBase627Rows(t, snapshot)
	if row.BranchDisplay != "topic" || !row.AheadUnknown || !row.BehindUnknown || row.Ahead != 0 || row.Behind != 0 {
		t.Fatalf("empty origin did not leave counts unknown: %+v", row)
	}
	if row.Next != nil || row.Choices != nil {
		t.Fatalf("next step read from unknown counts: %+v", row.Next)
	}
	if !strings.Contains(row.Diagnostic, "origin/main") || !strings.Contains(row.Diagnostic, "origin has no fetched branches") {
		t.Fatalf("diagnostic does not explain the empty origin: %q", row.Diagnostic)
	}
	if snapshot.StaleCount != 0 {
		t.Fatalf("unknown counts reported as stale: %d", snapshot.StaleCount)
	}
	statusMissingBase627Clean(t, c, snapshot, "ahead/behind unknown (origin/main does not resolve: origin has no fetched branches yet")
}

// Catch-up keeps measuring against the remote base: an empty origin does
// not make local main the development tip, and the branch stays where it is.
// Local main is a commit ahead of topic, so a fallback to it would move HEAD.
func TestStatus627EmptyOriginCatchUpLeavesBranch(t *testing.T) {
	c, widget := missingBase627Collection(t)
	emptyOrigin627(t, c, widget)
	fixtureGit(t, "-C", widget, "switch", "-q", "main")
	fixtureFile(t, filepath.Join(widget, "LOCAL.md"), "local\n", 0644)
	fixtureGit(t, "-C", widget, "add", "-A")
	fixtureGit(t, "-C", widget, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "local")
	fixtureGit(t, "-C", widget, "switch", "-q", "topic")
	before := fixtureGit(t, "-C", widget, "rev-parse", "HEAD")
	report, err := c.CatchUp(CatchUpOptions{Repos: []string{"widget"}, NoSkills: true, NoMCP: true, NoEnv: true})
	if err == nil || report.ExitStatus == 0 {
		t.Fatalf("catch-up against an empty origin reported success: %+v", report)
	}
	seen := false
	for _, outcome := range report.Outcomes {
		if outcome.Kind != "repo" || outcome.Repo != "widget" {
			continue
		}
		seen = true
		if outcome.Outcome != "failed" || outcome.TargetRef != "origin/main" || !strings.Contains(outcome.Reason, "origin/main unavailable") {
			t.Fatalf("catch-up did not keep origin/main as its unavailable target: %+v", outcome)
		}
	}
	if !seen {
		t.Fatalf("catch-up has no widget outcome: %+v", report.Outcomes)
	}
	if got := fixtureGit(t, "-C", widget, "rev-parse", "HEAD"); got != before {
		t.Fatalf("catch-up moved the branch: %s -> %s", before, got)
	}
	if branch := fixtureGit(t, "-C", widget, "symbolic-ref", "--short", "HEAD"); branch != "topic" {
		t.Fatalf("catch-up left topic: %s", branch)
	}
}

// A PR base that resolves replaces the missing default base, and with it the
// diagnostic that named that base.
func TestStatus627PRBaseClearsDiagnostic(t *testing.T) {
	c, _ := missingBase627Collection(t)
	registry := filepath.Join(c.Harness, ".harness-repos.yml")
	data, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, registry, strings.Replace(string(data), "default_ref: origin/main\n    port_offset: 1", "default_ref: origin/develop\n    port_offset: 1", 1), 0644)
	if c, err = OpenCollection(c.Collection); err != nil {
		t.Fatal(err)
	}
	snapshot, err := c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	index := -1
	for i, row := range snapshot.Repos {
		if row.Dir == "widget" {
			index = i
		}
	}
	if index < 0 || snapshot.Repos[index].Diagnostic == "" || !snapshot.Repos[index].BehindUnknown {
		t.Fatalf("fixture row: %+v", snapshot.Repos)
	}
	// Ahead stays unknown against the missing base, so its reason stays.
	statusPRBase(&snapshot, index, "main")
	if row := snapshot.Repos[index]; row.BehindUnknown || row.Diagnostic == "" {
		t.Fatalf("one-sided recount: %+v", row)
	}
	snapshot.Repos[index].AheadUnknown = false
	snapshot.Repos[index].BehindUnknown = true
	statusPRBase(&snapshot, index, "main")
	if row := snapshot.Repos[index]; row.BehindUnknown || row.Diagnostic != "" || row.ComparisonRef != "origin/main" {
		t.Fatalf("resolved counts kept a stale diagnostic: %+v", row)
	}
	// An unreadable row is not recounted.
	unreadable := StatusSnapshot{Repos: []StatusRepo{statusUnreadableRepo(catchUpTarget{path: snapshot.Repos[index].Worktree}, nil)}}
	statusPRBase(&unreadable, 0, "main")
	if row := unreadable.Repos[0]; !row.BehindUnknown || row.Diagnostic != "worktree could not be read" {
		t.Fatalf("unreadable row recounted: %+v", row)
	}
}

// A registry default_ref the remote does not have degrades the same way and
// points at the base setting instead of claiming the remote is empty.
func TestStatus627MismatchedDefaultRef(t *testing.T) {
	c, _ := missingBase627Collection(t)
	registry := filepath.Join(c.Harness, ".harness-repos.yml")
	data, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(data), "default_ref: origin/main\n    port_offset: 1", "default_ref: origin/develop\n    port_offset: 1", 1)
	if text == string(data) {
		t.Fatal("fixture registry did not change")
	}
	fixtureFile(t, registry, text, 0644)
	if c, err = OpenCollection(c.Collection); err != nil {
		t.Fatal(err)
	}
	snapshot, err := c.StatusForgePreview()
	if err != nil {
		t.Fatalf("mismatched default_ref failed status: %v", err)
	}
	_, row := missingBase627Rows(t, snapshot)
	if !row.AheadUnknown || !row.BehindUnknown || row.ComparisonRef != "origin/develop" {
		t.Fatalf("mismatched default_ref did not leave counts unknown: %+v", row)
	}
	if !strings.Contains(row.Diagnostic, "origin/develop") || !strings.Contains(row.Diagnostic, "repo base set") || strings.Contains(row.Diagnostic, "no fetched branches") {
		t.Fatalf("diagnostic for a mismatched default_ref: %q", row.Diagnostic)
	}
	if len(snapshot.PRs) != 1 {
		t.Fatalf("enlisted PR dropped: %+v", snapshot.PRs)
	}
	statusMissingBase627Clean(t, c, snapshot, "ahead/behind unknown (origin/develop does not resolve: check default_ref")
}

// A worktree on a branch with no commits yet has no HEAD to count from.
func TestStatus627UnbornHEAD(t *testing.T) {
	c, widget := missingBase627Collection(t)
	fixtureGit(t, "-C", widget, "switch", "-q", "--orphan", "fresh")
	snapshot, err := c.StatusForgePreview()
	if err != nil {
		t.Fatalf("unborn HEAD failed status: %v", err)
	}
	_, row := missingBase627Rows(t, snapshot)
	if row.BranchDisplay != "fresh" || !row.AheadUnknown || !row.BehindUnknown {
		t.Fatalf("unborn HEAD did not leave counts unknown: %+v", row)
	}
	if !strings.Contains(row.Diagnostic, "no commits yet") {
		t.Fatalf("diagnostic for an unborn HEAD: %q", row.Diagnostic)
	}
	if len(snapshot.PRs) != 1 || len(snapshot.Unreadable) != 0 {
		t.Fatalf("unborn HEAD changed the rest of the snapshot: %+v %+v", snapshot.PRs, snapshot.Unreadable)
	}
	statusMissingBase627Clean(t, c, snapshot, "HEAD has no commits yet")
}

// A read failure in one sibling keeps the others and the enlisted PRs, marks
// that row unreadable with a fixed reason, and makes the result partial.
func TestStatus627ReadErrorIsolatedToItsRow(t *testing.T) {
	c, widget := missingBase627Collection(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	// Counts in widget fail against a resolving ref; everything else is Git.
	fixtureFile(t, filepath.Join(shim, "git"), "#!/bin/sh\ncase \" $* \" in *\" "+widget+" \"*rev-list*) echo 'fatal: synthetic failure' >&2; exit 1 ;; esac\nexec '"+realGit+"' \"$@\"\n", 0755)
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	snapshot, err := c.StatusForgePreview()
	if err != nil {
		t.Fatalf("one sibling's read error failed status: %v", err)
	}
	if len(snapshot.PRs) != 1 {
		t.Fatalf("enlisted PR dropped: %+v", snapshot.PRs)
	}
	_, row := missingBase627Rows(t, snapshot)
	if !row.Unreadable || !row.AheadUnknown || !row.BehindUnknown || row.Tree != "?" || row.Next != nil {
		t.Fatalf("unreadable sibling not degraded: %+v", row)
	}
	if row.Diagnostic != "worktree could not be read (ahead count)" {
		t.Fatalf("unreadable diagnostic: %q", row.Diagnostic)
	}
	if len(snapshot.Unreadable) != 1 || snapshot.Unreadable[0].Reason != "cannot read worktree of widget" {
		t.Fatalf("partial result not named: %+v", snapshot.Unreadable)
	}
	statusMissingBase627Clean(t, c, snapshot, "worktree could not be read")
	blocked := false
	for _, a := range snapshot.Retirement {
		for _, reason := range a.Blockers {
			blocked = blocked || strings.Contains(reason, "widget: worktree could not be read")
		}
	}
	if !blocked {
		t.Fatalf("retirement ignores an unreadable worktree: %+v", snapshot.Retirement)
	}
}

// A workspace sweep keeps a collection whose one repository is unreadable,
// and names that repository in the partial result.
func TestStatus627SweepKeepsPartialCollection(t *testing.T) {
	c, widget := missingBase627Collection(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	fixtureFile(t, filepath.Join(shim, "git"), "#!/bin/sh\ncase \" $* \" in *\" "+widget+" \"*rev-list*) exit 1 ;; esac\nexec '"+realGit+"' \"$@\"\n", 0755)
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	snapshot, _, err := c.StatusLiveSnapshot(true, true)
	if err != nil {
		t.Fatal(err)
	}
	missingBase627Rows(t, snapshot)
	want := "cannot read worktree of widget"
	for _, row := range snapshot.Unreadable {
		if row.Reason == want && row.Collection == filepath.Base(c.Collection) {
			return
		}
	}
	t.Fatalf("sweep dropped the unreadable repository: %+v", snapshot.Unreadable)
}

func TestStatus627RefRemote(t *testing.T) {
	for _, tc := range []struct {
		ref    gitref.Ref
		remote string
	}{
		{gitref.RemoteBranch("origin", "main"), "origin"},
		{gitref.RemoteBranch("upstream", "release/1.x"), "upstream"},
		{gitref.LocalBranch("main"), ""},
	} {
		if got, ok := statusRefRemote(tc.ref); got != tc.remote || ok != (tc.remote != "") {
			t.Fatalf("statusRefRemote(%s) = %q %v", tc.ref, got, ok)
		}
	}
}

// Only a branch with no commit yet is an unborn HEAD. A HEAD that names a
// missing object is another failure, which the row read reports.
func TestStatus627BrokenHEADIsNotUnborn(t *testing.T) {
	_, widget := missingBase627Collection(t)
	target := catchUpTarget{path: widget, managed: true, ref: gitref.RemoteBranch("origin", "main")}
	fixtureGit(t, "-C", widget, "switch", "-q", "--orphan", "fresh")
	if got := statusCountUnknownReason(context.Background(), target, target.ref); got != "HEAD has no commits yet" {
		t.Fatalf("unborn HEAD reason: %q", got)
	}
	// A branch below the unborn name does not make it born.
	fixtureGit(t, "-C", widget, "branch", "fresh/child", "origin/main")
	if got := statusCountUnknownReason(context.Background(), target, target.ref); got != "HEAD has no commits yet" {
		t.Fatalf("unborn HEAD with a namespaced child branch: %q", got)
	}
	head := fixtureGit(t, "-C", widget, "rev-parse", "--path-format=absolute", "--git-path", "HEAD")
	fixtureFile(t, head, strings.Repeat("1", 40)+"\n", 0644)
	if got := statusCountUnknownReason(context.Background(), target, target.ref); got != "" {
		t.Fatalf("broken HEAD reported as %q", got)
	}
}
