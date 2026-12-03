package taba

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"taba.sh/taba/internal/gitref"
)

// extMasterSibling checks out an unmanaged ext. sibling whose owner's only
// development branch is master. originHEAD records origin/HEAD in the owner,
// as a clone does; without it no default branch resolves.
func extMasterSibling(t *testing.T, c *Context, name string, originHEAD bool) (path, source, owner string) {
	t.Helper()
	source = filepath.Join(c.Workspace, "ext-source-"+name)
	fixtureGit(t, "init", "-q", "-b", "master", source)
	fixtureFile(t, filepath.Join(source, "README.md"), name+"\n", 0644)
	fixtureGit(t, "-C", source, "add", "-A")
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
	owner = filepath.Join(c.Workspace, ".bare", "ext-"+name+".git")
	fixtureGit(t, "init", "-q", "--bare", owner)
	fixtureGit(t, "--git-dir="+owner, "remote", "add", "origin", source)
	fixtureGit(t, "--git-dir="+owner, "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
	if originHEAD {
		fixtureGit(t, "--git-dir="+owner, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")
	}
	path = filepath.Join(c.Collection, "ext."+name)
	fixtureGit(t, "--git-dir="+owner, "worktree", "add", "-q", "--detach", path, "origin/master")
	return path, source, owner
}

func extAdvance(t *testing.T, source, owner string) string {
	t.Helper()
	fixtureFile(t, filepath.Join(source, "NEXT.md"), "next\n", 0644)
	fixtureGit(t, "-C", source, "add", "-A")
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "next")
	fixtureGit(t, "--git-dir="+owner, "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
	return fixtureGit(t, "-C", source, "rev-parse", "HEAD")
}

func extStatusRow(t *testing.T, c *Context, dir string) StatusRepo {
	t.Helper()
	snapshot, err := c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatalf("status failed with an unmanaged sibling: %v", err)
	}
	for _, row := range snapshot.Repos {
		if row.Dir == dir {
			return row
		}
	}
	t.Fatalf("status dropped %s: %+v", dir, snapshot.Repos)
	return StatusRepo{}
}

func TestExtSiblingFollowsOriginHEAD(t *testing.T) {
	c := newWorkspaceFixture(t)
	path, source, owner := extMasterSibling(t, c, "widget", true)
	row := extStatusRow(t, c, "ext.widget")
	if row.ComparisonRef != "origin/master" || row.Behind != 0 || row.AheadUnknown || row.BehindUnknown {
		t.Fatalf("ext. sibling not measured against origin/HEAD: %+v", row)
	}
	if base := row.DevelopmentBase; base == nil || base.EffectiveRef != "origin/master" || base.Source != "fallback" {
		t.Fatalf("ext. sibling base: %+v", row.DevelopmentBase)
	}
	if row.BranchDisplay != "⌂ master" {
		t.Fatalf("detached ext. sibling shown as %q", row.BranchDisplay)
	}
	tip := extAdvance(t, source, owner)
	if row := extStatusRow(t, c, "ext.widget"); row.Behind != 1 {
		t.Fatalf("ext. sibling behind count: %+v", row)
	}
	report, err := c.CatchUp(CatchUpOptions{Repos: []string{"ext.widget"}, NoSkills: true, NoMCP: true, NoEnv: true})
	if err != nil || report.ExitStatus != 0 {
		t.Fatalf("catch-up of a master-default ext. sibling: %+v %v", report, err)
	}
	for _, outcome := range report.Outcomes {
		if outcome.Kind == "repo" && (outcome.Outcome != "updated" || outcome.TargetRef != "origin/master") {
			t.Fatalf("catch-up targeted the wrong ref: %+v", outcome)
		}
	}
	if got := fixtureGit(t, "-C", path, "rev-parse", "HEAD"); got != tip {
		t.Fatalf("ext. sibling at %s, want origin/master %s", got, tip)
	}
}

func TestExtSiblingUnresolvedBaseKeepsStatusRow(t *testing.T) {
	c := newWorkspaceFixture(t)
	extMasterSibling(t, c, "widget", false)
	row := extStatusRow(t, c, "ext.widget")
	if !row.AheadUnknown || !row.BehindUnknown || row.Ahead != 0 || row.Behind != 0 {
		t.Fatalf("unresolved base did not leave ahead/behind unknown: %+v", row)
	}
	snapshot, err := c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.StaleCount != 0 {
		t.Fatalf("unknown counts reported as stale: %d", snapshot.StaleCount)
	}
	if text := snapshot.Markdown(); !strings.Contains(text, "ahead/behind unknown") {
		t.Fatalf("markdown hides unknown counts:\n%s", text)
	}
}

func TestExtSiblingRepositoryBaseSetShowClear(t *testing.T) {
	c := newWorkspaceFixture(t)
	path, source, owner := extMasterSibling(t, c, "widget", false)
	base, err := c.RepositoryBase("ext.widget")
	if err != nil || base.Repository != "ext.widget" || base.Source != "fallback" || base.EffectiveRef != "origin/HEAD" {
		t.Fatalf("show of an unmanaged worktree: %+v %v", base, err)
	}
	base, err = c.SetRepositoryBase("ext.widget", "master", "Default branch is master")
	if err != nil || base.EffectiveRef != "origin/master" || base.Source != "collection" || base.Reason != "Default branch is master" {
		t.Fatalf("set on an unmanaged worktree: %+v %v", base, err)
	}
	for _, browse := range []bool{false, true} {
		if base, err := c.RepositoryBase("ext.widget", browse); err != nil || base.EffectiveRef != "origin/master" || base.Source != "collection" {
			t.Fatalf("stored base lost for unmanaged worktree (browse=%v): %+v %v", browse, base, err)
		}
	}
	extAdvance(t, source, owner)
	row := extStatusRow(t, c, "ext.widget")
	if row.AheadUnknown || row.BehindUnknown || row.Behind != 1 || row.ComparisonRef != "origin/master" {
		t.Fatalf("status ignored the collection base: %+v", row)
	}
	if row.DevelopmentBase == nil || row.DevelopmentBase.Source != "collection" {
		t.Fatalf("status base source: %+v", row.DevelopmentBase)
	}
	outcome, err := c.ClearRepositoryBase("ext.widget")
	if err != nil || outcome.Orphaned || outcome.Resolution == nil || outcome.Resolution.Source != "fallback" {
		t.Fatalf("clear of an unmanaged worktree: %+v %v", outcome, err)
	}
	if body, _ := os.ReadFile(filepath.Join(c.Collection, ".wtc", "repo-bases.toml")); strings.Contains(string(body), "ext.widget") {
		t.Fatalf("clear kept the entry: %s", body)
	}

	// Intent stored for a folder that is later removed is an orphan.
	if _, err := c.SetRepositoryBase("ext.widget", "master", "Default branch is master"); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, "--git-dir="+owner, "worktree", "remove", "--force", path)
	if _, err := c.RepositoryBase("ext.widget"); err == nil || !strings.Contains(err.Error(), "clear ext.widget") {
		t.Fatalf("removed unmanaged worktree hid its orphan: %v", err)
	}
	if outcome, err := c.ClearRepositoryBase("ext.widget"); err != nil || !outcome.Orphaned {
		t.Fatalf("orphan cleanup for a removed unmanaged worktree: %+v %v", outcome, err)
	}
}

func TestExtSiblingRepositoryBaseRejectsNonWorktrees(t *testing.T) {
	c := newWorkspaceFixture(t)
	if err := os.Mkdir(filepath.Join(c.Collection, "ext.plain"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{"ext.missing", "ext.plain"} {
		if _, err := c.SetRepositoryBase(selector, "master", "Not a worktree"); err == nil {
			t.Fatalf("set accepted %s", selector)
		}
		if _, err := c.RepositoryBase(selector); err == nil {
			t.Fatalf("show accepted %s", selector)
		}
		if _, err := c.ClearRepositoryBase(selector); err == nil {
			t.Fatalf("clear accepted %s", selector)
		}
	}
	if _, err := os.Stat(filepath.Join(c.Collection, ".wtc", "repo-bases.toml")); err == nil {
		t.Fatal("rejected selectors wrote a store")
	}
}

func TestExtSiblingBasePrecedence(t *testing.T) {
	c := newWorkspaceFixture(t)
	path, source, owner := extMasterSibling(t, c, "widget", true)
	fixtureGit(t, "-C", source, "branch", "main")
	fixtureGit(t, "-C", source, "branch", "feature")
	fixtureGit(t, "--git-dir="+owner, "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
	ref := func() string {
		t.Helper()
		base, err := c.RepositoryBase("ext.widget")
		if err != nil {
			t.Fatal(err)
		}
		return base.EffectiveRef
	}
	// origin/HEAD wins over an existing origin/main.
	if got := ref(); got != "origin/master" {
		t.Fatalf("origin/HEAD did not take precedence: %s", got)
	}
	// A dangling origin/HEAD falls back to origin/main.
	fixtureGit(t, "--git-dir="+owner, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/gone")
	if got := ref(); got != "origin/main" {
		t.Fatalf("dangling origin/HEAD fallback: %s", got)
	}
	// Stored unmanaged intent wins over both, and catch-up follows it.
	fixtureGit(t, "--git-dir="+owner, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")
	if _, err := c.SetRepositoryBase("ext.widget", "feature", "Feature line"); err != nil {
		t.Fatal(err)
	}
	if got := ref(); got != "origin/feature" {
		t.Fatalf("stored intent lost precedence: %s", got)
	}
	fixtureGit(t, "-C", source, "switch", "-q", "feature")
	tip := extAdvance(t, source, owner)
	report, err := c.CatchUp(CatchUpOptions{Repos: []string{"ext.widget"}, NoSkills: true, NoMCP: true, NoEnv: true})
	if err != nil || report.ExitStatus != 0 {
		t.Fatalf("catch-up with stored unmanaged intent: %+v %v", report, err)
	}
	for _, outcome := range report.Outcomes {
		if outcome.Kind == "repo" && outcome.TargetRef != "origin/feature" {
			t.Fatalf("catch-up ignored stored intent: %+v", outcome)
		}
	}
	if got := fixtureGit(t, "-C", path, "rev-parse", "HEAD"); got != tip {
		t.Fatalf("ext. sibling at %s, want origin/feature %s", got, tip)
	}
}

func TestExtSiblingOneSidedUnknownCount(t *testing.T) {
	c := newWorkspaceFixture(t)
	path, _, _ := extMasterSibling(t, c, "widget", false)
	// The branch's upstream resolves; the development base does not.
	fixtureGit(t, "-C", path, "switch", "-q", "-c", "topic", "--track", "origin/master")
	snapshot, err := c.StatusLocalSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	index := -1
	for i, row := range snapshot.Repos {
		if row.Dir == "ext.widget" {
			index = i
		}
	}
	if index < 0 {
		t.Fatalf("status dropped ext.widget: %+v", snapshot.Repos)
	}
	row := snapshot.Repos[index]
	if row.AheadUnknown || !row.BehindUnknown || row.AheadRef != "origin/master" {
		t.Fatalf("one-sided unknown count: %+v", row)
	}
	if row.Next != nil || row.Choices != nil {
		t.Fatalf("next step read from an unknown count: %+v", row.Next)
	}
	if text := snapshot.Markdown(); !strings.Contains(text, "behind unknown (origin/main does not resolve: set a base with") || !strings.Contains(text, "repo base set ext.widget <ref>") {
		t.Fatalf("markdown hides the unknown behind count:\n%s", text)
	}
	// A resolvable PR base replaces the comparison and its unknown mark.
	statusPRBase(&snapshot, index, "master")
	if row := snapshot.Repos[index]; row.BehindUnknown || row.ComparisonRef != "origin/master" {
		t.Fatalf("PR base recount kept the unknown mark: %+v", row)
	}
}

// A comparison ref that does not resolve, or an unborn HEAD, leaves a count
// unknown. A failed count against a resolving ref, or a canceled read, still
// fails.
func TestExtSiblingCountFailureStillFails(t *testing.T) {
	c := newWorkspaceFixture(t)
	path, _, _ := extMasterSibling(t, c, "widget", true)
	target := catchUpTarget{collection: filepath.Base(c.Collection), path: path, repo: "ext.widget", ref: gitref.RemoteBranch("origin", "master")}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if row, err := statusLocalRepoContext(canceled, target); err == nil {
		t.Fatalf("canceled read reported as unknown counts: %+v", row)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	fixtureFile(t, filepath.Join(shim, "git"), "#!/bin/sh\nfor arg in \"$@\"; do [ \"$arg\" = rev-list ] && exit 1; done\nexec '"+realGit+"' \"$@\"\n", 0755)
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	if row, err := statusLocalRepoContext(context.Background(), target); err == nil || !strings.Contains(err.Error(), "count") {
		t.Fatalf("failed count against a resolving ref was hidden: %+v %v", row, err)
	}
}
