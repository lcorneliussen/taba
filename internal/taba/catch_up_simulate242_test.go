package taba

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var simulate242Pin = catchUpStashRef(catchUpTarget{collection: "main", repo: "agent-harness"})

func simulate242Options(dryRun bool) CatchUpOptions {
	opt := rolloutRepairOptions(dryRun, &fakeCatchUpPanes{})
	opt.Report = ""
	return opt
}

func simulate242Upstream(t *testing.T, c *Context, files map[string]string, deleted ...string) string {
	t.Helper()
	source := filepath.Join(c.Workspace, "source-agent-harness")
	for _, name := range deleted {
		fixtureGit(t, "-C", source, "rm", "-q", name)
	}
	for name, content := range files {
		fixtureFile(t, filepath.Join(source, name), content, 0644)
	}
	fixtureGit(t, "-C", source, "add", "-f", "-A")
	fixtureGit(t, "-C", source, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "upstream")
	fixtureGit(t, "-C", c.Harness, "fetch", "-q", "origin")
	return fixtureGit(t, "-C", source, "rev-parse", "HEAD")
}

func simulate242Commit(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		fixtureFile(t, filepath.Join(dir, name), content, 0644)
	}
	fixtureGit(t, "-C", dir, "add", "-A")
	fixtureGit(t, "-C", dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "local")
	return fixtureGit(t, "-C", dir, "rev-parse", "HEAD")
}

func simulate242Row(t *testing.T, report CatchUpReport) CatchUpRow {
	t.Helper()
	for _, row := range report.Outcomes {
		if row.Kind == "repo" && row.Collection == "main" {
			return row
		}
	}
	t.Fatalf("no harness row: %+v", report.Outcomes)
	return CatchUpRow{}
}

func simulate242EnvRan(t *testing.T, report CatchUpReport, want string) {
	t.Helper()
	for _, row := range report.Outcomes {
		if row.Kind == "hook" && row.Collection == "main" && row.Repo == "env" {
			if row.Outcome != want {
				t.Fatalf("env step %s, want %s: %+v", row.Outcome, want, row)
			}
			return
		}
	}
	t.Fatalf("collection steps skipped: %+v", report.Outcomes)
}

func simulate242NoEnv(t *testing.T, report CatchUpReport) {
	t.Helper()
	for _, row := range report.Outcomes {
		if row.Kind == "hook" && row.Collection == "main" && row.Repo == "env" {
			t.Fatalf("collection steps ran for a harness left to its owner: %+v", row)
		}
	}
}

func simulate242File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func simulate242StashUntouched(t *testing.T, worktree, want string) {
	t.Helper()
	got, _ := catchUpGit(worktree, "rev-parse", "-q", "--verify", "refs/stash")
	if got != want {
		t.Fatalf("shared stash stack changed: %q -> %q", want, got)
	}
	if pinned, _ := catchUpGit(worktree, "for-each-ref", simulate242Pin); pinned != "" {
		t.Fatalf("recovery pin left behind: %s", pinned)
	}
}

func TestRolloutOptionsSimulateUpdates242(t *testing.T) {
	if !RolloutOptions(true).SimulateUpdates || !RolloutOptions(false).SimulateUpdates {
		t.Fatal("rollout does not simulate updates")
	}
}

func TestRolloutFastForwardsDirtyDetachedHarnessWithoutOverlap242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureFile(t, filepath.Join(c.Harness, "collection-AGENTS.md"), "# Local edit\n", 0644)
	fixtureFile(t, filepath.Join(c.Harness, "notes.txt"), "untracked\n", 0644)
	want := simulate242Upstream(t, c, map[string]string{"README.md": "upstream\n"})

	report, _ := c.CatchUp(simulate242Options(true))
	if row := simulate242Row(t, report); row.Outcome != "planned" || !strings.Contains(row.Reason, "would fast-forward") {
		t.Fatalf("dry run: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got == want {
		t.Fatal("dry run moved the harness")
	}

	report, _ = c.CatchUp(simulate242Options(false))
	row := simulate242Row(t, report)
	if row.Outcome != "updated" || !strings.Contains(row.Reason, "local changes kept") {
		t.Fatalf("dirty harness without overlap not updated: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != want {
		t.Fatalf("harness at %s, want %s", got, want)
	}
	if simulate242File(t, filepath.Join(c.Harness, "collection-AGENTS.md")) != "# Local edit\n" ||
		simulate242File(t, filepath.Join(c.Harness, "notes.txt")) != "untracked\n" ||
		simulate242File(t, filepath.Join(c.Harness, "README.md")) != "upstream\n" {
		t.Fatal("local changes or upstream content lost")
	}
	simulate242StashUntouched(t, c.Harness, "")
	simulate242EnvRan(t, report, "ok")
}

func TestRolloutReappliesOverlappingChangesWhenSimulationIsClean242(t *testing.T) {
	c := newWorkspaceFixture(t)
	simulate242Upstream(t, c, map[string]string{"README.md": "one\ntwo\nthree\nfour\nfive\n"})
	fixtureGit(t, "-C", c.Harness, "checkout", "-q", "--detach", "origin/main")

	other := filepath.Join(c.Workspace, "other-harness")
	fixtureGit(t, "--git-dir="+filepath.Join(c.Workspace, ".bare", "agent-harness.git"), "worktree", "add", "-q", "--detach", other, "origin/main")
	fixtureFile(t, filepath.Join(other, "README.md"), "someone else's work\n", 0644)
	fixtureGit(t, "-C", other, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "stash", "push", "-q", "-m", "foreign")
	foreign := fixtureGit(t, "-C", other, "rev-parse", "refs/stash")

	fixtureFile(t, filepath.Join(c.Harness, "README.md"), "ONE\ntwo\nthree\nfour\nfive\n", 0644)
	want := simulate242Upstream(t, c, map[string]string{"README.md": "one\ntwo\nthree\nfour\nFIVE\n"})

	report, _ := c.CatchUp(simulate242Options(false))
	row := simulate242Row(t, report)
	if row.Outcome != "updated" || !strings.Contains(row.Reason, "simulated merge clean for README.md") {
		t.Fatalf("clean overlap not carried: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != want {
		t.Fatalf("harness at %s, want %s", got, want)
	}
	if got := simulate242File(t, filepath.Join(c.Harness, "README.md")); got != "ONE\ntwo\nthree\nfour\nFIVE\n" {
		t.Fatalf("merged content wrong: %q", got)
	}
	simulate242StashUntouched(t, c.Harness, foreign)
	simulate242EnvRan(t, report, "ok")
}

func TestRolloutHandsPredictedConflictsToOwnerPerFile242(t *testing.T) {
	c := newWorkspaceFixture(t)
	simulate242Upstream(t, c, map[string]string{"doomed.txt": "old\n"})
	fixtureGit(t, "-C", c.Harness, "checkout", "-q", "--detach", "origin/main")
	source := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD")

	fixtureFile(t, filepath.Join(c.Harness, "README.md"), "local\n", 0644)
	fixtureFile(t, filepath.Join(c.Harness, "doomed.txt"), "still needed\n", 0644)
	fixtureFile(t, filepath.Join(c.Harness, "fresh.txt"), "mine\n", 0644)
	fixtureFile(t, filepath.Join(c.Harness, "harness-secret.txt"), "ignored but mine\n", 0600)
	simulate242Upstream(t, c, map[string]string{"README.md": "upstream\n", "fresh.txt": "theirs\n", "harness-secret.txt": "theirs\n"}, "doomed.txt")

	for _, dryRun := range []bool{true, false} {
		report, err := c.CatchUp(simulate242Options(dryRun))
		row := simulate242Row(t, report)
		if err == nil || row.Outcome != "needs-owner" || row.NextAction == "" {
			t.Fatalf("dry run %v: conflict not handed to owner: %+v %v", dryRun, row, err)
		}
		for _, want := range []string{
			"local changes conflict with origin/main",
			"README.md (changed locally and modified upstream)",
			"doomed.txt (changed locally and deleted upstream)",
			"fresh.txt (untracked locally; added upstream)",
			"harness-secret.txt (untracked locally; added upstream)",
		} {
			if !strings.Contains(row.Reason, want) {
				t.Fatalf("dry run %v: reason %q lacks %q", dryRun, row.Reason, want)
			}
		}
		if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != source {
			t.Fatalf("dry run %v: harness moved to %s", dryRun, got)
		}
		if simulate242File(t, filepath.Join(c.Harness, "README.md")) != "local\n" ||
			simulate242File(t, filepath.Join(c.Harness, "doomed.txt")) != "still needed\n" ||
			simulate242File(t, filepath.Join(c.Harness, "fresh.txt")) != "mine\n" ||
			simulate242File(t, filepath.Join(c.Harness, "harness-secret.txt")) != "ignored but mine\n" {
			t.Fatalf("dry run %v: local changes touched", dryRun)
		}
		simulate242StashUntouched(t, c.Harness, "")
		simulate242NoEnv(t, report)
	}
}

func TestRolloutRunsCollectionStepsForDirtyHarnessAtTip242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureFile(t, filepath.Join(c.Harness, "README.md"), "local\n", 0644)
	report, err := c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "current" || !strings.Contains(row.Reason, "already at default tip") {
		t.Fatalf("dirty harness at tip not current: %+v %v", row, err)
	}
	simulate242EnvRan(t, report, "ok")
	if simulate242File(t, filepath.Join(c.Harness, "README.md")) != "local\n" {
		t.Fatal("local change lost")
	}
}

func TestCleanOnlyCatchUpStillRefusesDirtyHarness242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureFile(t, filepath.Join(c.Harness, "notes.txt"), "untracked\n", 0644)
	simulate242Upstream(t, c, map[string]string{"README.md": "upstream\n"})
	report, _ := c.CatchUp(CatchUpOptions{Repos: []string{"harness"}, CleanOnly: true, NoSkills: true, NoMCP: true, NoEnv: true, NoSecrets: true})
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || row.Reason != "dirty worktree; clean-only leaves it untouched" {
		t.Fatalf("clean-only catch-up changed meaning: %+v", row)
	}
}

func TestRolloutKeepsTipContainingBranchCurrentWithoutPRState242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureGit(t, "-C", c.Harness, "switch", "-qc", "topic")
	head := simulate242Commit(t, c.Harness, map[string]string{"topic.txt": "topic\n"})
	fixtureFile(t, filepath.Join(c.Harness, "scratch.txt"), "dirty\n", 0644)

	report, err := c.CatchUp(simulate242Options(false))
	row := simulate242Row(t, report)
	if row.Outcome != "current" || !strings.Contains(row.Reason, "already contains origin/main; PR state unavailable") {
		t.Fatalf("tip-containing branch blocked: %+v %v", row, err)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != head {
		t.Fatalf("branch moved to %s", got)
	}
	simulate242EnvRan(t, report, "ok")
}

func TestRolloutMergesCleanLocalOnlyBranchWithoutPushing242(t *testing.T) {
	c := newWorkspaceFixture(t)
	t.Setenv("GIT_AUTHOR_NAME", "fixture")
	t.Setenv("GIT_AUTHOR_EMAIL", "fixture@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "fixture")
	t.Setenv("GIT_COMMITTER_EMAIL", "fixture@example.invalid")
	fixtureGit(t, "-C", c.Harness, "switch", "-qc", "topic")
	head := simulate242Commit(t, c.Harness, map[string]string{"topic.txt": "topic\n"})
	want := simulate242Upstream(t, c, map[string]string{"README.md": "upstream\n"})

	report, _ := c.CatchUp(simulate242Options(true))
	if row := simulate242Row(t, report); row.Outcome != "planned" || !strings.Contains(row.Reason, "into local-only topic without pushing") {
		t.Fatalf("dry run: %+v", row)
	}
	report, err := c.CatchUp(simulate242Options(false))
	row := simulate242Row(t, report)
	if row.Outcome != "updated" || !strings.Contains(row.Reason, "merged origin/main into topic locally; not pushed") {
		t.Fatalf("local-only branch not merged: %+v %v", row, err)
	}
	if !catchUpGitOK(c.Harness, "merge-base", "--is-ancestor", want, "HEAD") || !catchUpGitOK(c.Harness, "merge-base", "--is-ancestor", head, "HEAD") {
		t.Fatal("merge does not contain both sides")
	}
	if catchUpGitOK(filepath.Join(c.Workspace, "source-agent-harness"), "rev-parse", "-q", "--verify", "refs/heads/topic") {
		t.Fatal("local-only branch was pushed")
	}
	simulate242EnvRan(t, report, "ok")
}

func TestRolloutPredictsBranchConflictWithoutMergeState242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureGit(t, "-C", c.Harness, "switch", "-qc", "topic")
	head := simulate242Commit(t, c.Harness, map[string]string{"README.md": "topic\n"})
	simulate242Upstream(t, c, map[string]string{"README.md": "upstream\n"})

	report, err := c.CatchUp(simulate242Options(false))
	row := simulate242Row(t, report)
	if err == nil || row.Outcome != "needs-owner" || row.Reason != "merge conflict; predicted by simulation, nothing written; paths: README.md" ||
		!strings.Contains(row.NextAction, "merge origin/main") {
		t.Fatalf("conflict not predicted: %+v %v", row, err)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != head {
		t.Fatalf("branch moved to %s", got)
	}
	if catchUpGitOK(c.Harness, "rev-parse", "-q", "--verify", "MERGE_HEAD") {
		t.Fatal("simulation left merge state")
	}
	simulate242NoEnv(t, report)
}

func TestRolloutLeavesPublishedBranchWithoutPRStateToOwner242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureGit(t, "-C", c.Harness, "switch", "-qc", "topic")
	head := simulate242Commit(t, c.Harness, map[string]string{"topic.txt": "topic\n"})
	source := filepath.Join(c.Workspace, "source-agent-harness")
	fixtureGit(t, "-C", c.Harness, "push", "-q", "origin", "topic")
	simulate242Upstream(t, c, map[string]string{"README.md": "upstream\n"})
	if !catchUpGitOK(source, "rev-parse", "-q", "--verify", "refs/heads/topic") {
		t.Fatal("fixture push failed")
	}

	report, _ := c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.HasPrefix(row.Reason, "PR state unavailable; branch left untouched") {
		t.Fatalf("published branch merged without PR state: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != head {
		t.Fatalf("branch moved to %s", got)
	}
}

func simulate242GitShim(t *testing.T, c *Context, refuse string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(c.Workspace, "shim-bin")
	fixtureFile(t, filepath.Join(bin, "git"), "#!/bin/sh\ncase \" $* \" in *\" "+refuse+" \"*) echo refused >&2; exit 129 ;; esac\nexec "+real+" \"$@\"\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func simulate242OverlapFixture(t *testing.T) (*Context, string) {
	t.Helper()
	c := newWorkspaceFixture(t)
	simulate242Upstream(t, c, map[string]string{"README.md": "one\ntwo\nthree\nfour\nfive\n"})
	fixtureGit(t, "-C", c.Harness, "checkout", "-q", "--detach", "origin/main")
	source := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD")
	fixtureFile(t, filepath.Join(c.Harness, "README.md"), "ONE\ntwo\nthree\nfour\nfive\n", 0644)
	simulate242Upstream(t, c, map[string]string{"README.md": "one\ntwo\nthree\nfour\nFIVE\n"})
	return c, source
}

func TestRolloutKeepsRecoveryPinWhenReapplyFails242(t *testing.T) {
	c, _ := simulate242OverlapFixture(t)
	simulate242GitShim(t, c, "apply")
	report, _ := c.CatchUp(simulate242Options(false))
	row := simulate242Row(t, report)
	pin := simulate242Pin
	if row.Outcome != "needs-owner" || !strings.Contains(row.Reason, "pinned at "+pin) {
		t.Fatalf("failed reapply not handed over with its pin: %+v", row)
	}
	snapshot := fixtureGit(t, "-C", c.Harness, "rev-parse", pin)
	if !strings.Contains(row.Reason, snapshot) {
		t.Fatalf("reason does not name the snapshot %s: %s", snapshot, row.Reason)
	}
	if got := fixtureGit(t, "-C", c.Harness, "show", snapshot+":README.md"); got != "ONE\ntwo\nthree\nfour\nfive" {
		t.Fatalf("pinned snapshot lost the local change: %q", got)
	}
}

func TestRolloutNeverReplacesAnEarlierRecoveryPin242(t *testing.T) {
	c, source := simulate242OverlapFixture(t)
	pin := simulate242Pin
	fixtureGit(t, "-C", c.Harness, "update-ref", pin, source)
	for _, dryRun := range []bool{true, false} {
		report, _ := c.CatchUp(simulate242Options(dryRun))
		if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.Contains(row.Reason, "earlier recovery snapshot "+source) {
			t.Fatalf("dry run %v: earlier pin not protected: %+v", dryRun, row)
		}
		if got := fixtureGit(t, "-C", c.Harness, "rev-parse", pin); got != source {
			t.Fatalf("dry run %v: earlier pin replaced by %s", dryRun, got)
		}
		if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != source {
			t.Fatalf("dry run %v: harness moved", dryRun)
		}
	}
}

func TestRolloutWithoutMergeTreeKeepsDirtyOverlapAndFallsBackForBranches242(t *testing.T) {
	c, source := simulate242OverlapFixture(t)
	simulate242GitShim(t, c, "merge-tree")
	report, _ := c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.Contains(row.Reason, "merge simulation unavailable") {
		t.Fatalf("overlap carried without simulation: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != source {
		t.Fatal("harness moved without simulation")
	}

	fixtureGit(t, "-C", c.Harness, "checkout", "-q", "--", "README.md")
	fixtureGit(t, "-C", c.Harness, "switch", "-qc", "topic")
	simulate242Commit(t, c.Harness, map[string]string{"README.md": "topic\n"})
	head := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD")
	report, _ = c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.HasPrefix(row.Reason, "merge conflict; aborted to original tree") {
		t.Fatalf("branch did not fall back to merge-and-abort: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != head || catchUpGitOK(c.Harness, "rev-parse", "-q", "--verify", "MERGE_HEAD") {
		t.Fatal("fallback left the branch moved or mid-merge")
	}
}

func TestRolloutTreatsBranchWithPrunedUpstreamAsPublished242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureGit(t, "-C", c.Harness, "switch", "-qc", "topic")
	head := simulate242Commit(t, c.Harness, map[string]string{"topic.txt": "topic\n"})
	fixtureGit(t, "-C", c.Harness, "config", "branch.topic.remote", "origin")
	fixtureGit(t, "-C", c.Harness, "config", "branch.topic.merge", "refs/heads/topic")
	simulate242Upstream(t, c, map[string]string{"README.md": "upstream\n"})
	report, _ := c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.HasPrefix(row.Reason, "PR state unavailable") {
		t.Fatalf("branch with pruned upstream merged as local-only: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != head {
		t.Fatal("branch moved")
	}
}

func TestRolloutSeesQuotedPathsAddedUpstream242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureFile(t, filepath.Join(c.Harness, ".gitignore"), "harness-secret.txt\nnotiz-*.txt\n", 0644)
	name := "notiz-ä ö.txt"
	fixtureFile(t, filepath.Join(c.Harness, name), "ignored but mine\n", 0600)
	simulate242Upstream(t, c, map[string]string{name: "theirs\n"})
	report, _ := c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.Contains(row.Reason, name+" (untracked locally; added upstream)") {
		t.Fatalf("quoted path added upstream not seen: %+v", row)
	}
	if simulate242File(t, filepath.Join(c.Harness, name)) != "ignored but mine\n" {
		t.Fatal("ignored local file overwritten")
	}
}

func TestPlainCatchUpNeverReplacesAnEarlierRecoveryPin242(t *testing.T) {
	c, source := simulate242OverlapFixture(t)
	fixtureGit(t, "-C", c.Harness, "update-ref", simulate242Pin, source)
	for _, dryRun := range []bool{true, false} {
		report, _ := c.CatchUp(CatchUpOptions{Repos: []string{"harness"}, DryRun: dryRun, NoSkills: true, NoMCP: true, NoEnv: true, NoSecrets: true})
		if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.Contains(row.Reason, "earlier recovery snapshot "+source) {
			t.Fatalf("dry run %v: plain catch-up did not protect the earlier pin: %+v", dryRun, row)
		}
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", simulate242Pin); got != source {
		t.Fatalf("earlier pin replaced by %s", got)
	}
	if got, _ := catchUpGit(c.Harness, "rev-parse", "-q", "--verify", "refs/stash"); got != "" {
		t.Fatalf("plain catch-up stashed beside an earlier pin: %s", got)
	}
}

func TestRolloutKeepsIgnoredFileWhereUpstreamAddsADirectory242(t *testing.T) {
	c := newWorkspaceFixture(t)
	fixtureFile(t, filepath.Join(c.Harness, "local-note"), "dirty\n", 0644)
	fixtureFile(t, filepath.Join(c.Harness, ".gitignore"), "harness-secret.txt\ncache\n", 0644)
	fixtureFile(t, filepath.Join(c.Harness, "cache"), "ignored but mine\n", 0600)
	simulate242Upstream(t, c, map[string]string{"cache/entry.txt": "theirs\n"})
	report, _ := c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.Contains(row.Reason, "cache (untracked locally; upstream adds paths beneath it)") {
		t.Fatalf("ignored parent path not protected: %+v", row)
	}
	if simulate242File(t, filepath.Join(c.Harness, "cache")) != "ignored but mine\n" {
		t.Fatal("ignored file where upstream adds a directory was removed")
	}
}

func TestRolloutKeepsPartiallyStagedFileWithItsOwner242(t *testing.T) {
	c, source := simulate242OverlapFixture(t)
	fixtureFile(t, filepath.Join(c.Harness, "collection-AGENTS.md"), "# staged version\n", 0644)
	fixtureGit(t, "-C", c.Harness, "add", "collection-AGENTS.md")
	fixtureFile(t, filepath.Join(c.Harness, "collection-AGENTS.md"), "# working version\n", 0644)
	report, _ := c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.Contains(row.Reason, "collection-AGENTS.md (staged differently from the working tree") {
		t.Fatalf("partially staged file carried through reapply: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != source {
		t.Fatal("harness moved")
	}
	if got := fixtureGit(t, "-C", c.Harness, "show", ":collection-AGENTS.md"); got != "# staged version" {
		t.Fatalf("staged content lost: %q", got)
	}
}

func TestRolloutKeepsFileRemovedFromIndexButKeptOnDisk242(t *testing.T) {
	c := newWorkspaceFixture(t)
	simulate242Upstream(t, c, map[string]string{"cache": "tracked\n"})
	fixtureGit(t, "-C", c.Harness, "checkout", "-q", "--detach", "origin/main")
	source := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD")
	fixtureGit(t, "-C", c.Harness, "rm", "-q", "--cached", "cache")
	fixtureFile(t, filepath.Join(c.Harness, ".gitignore"), "harness-secret.txt\ncache\n", 0644)
	fixtureFile(t, filepath.Join(c.Harness, "cache"), "kept on disk\n", 0600)
	simulate242Upstream(t, c, map[string]string{"README.md": "upstream\n"}, "cache")
	report, _ := c.CatchUp(simulate242Options(false))
	if row := simulate242Row(t, report); row.Outcome != "needs-owner" || !strings.Contains(row.Reason, "cache (removed from the index but kept on disk") {
		t.Fatalf("file removed from the index carried through reapply: %+v", row)
	}
	if got := fixtureGit(t, "-C", c.Harness, "rev-parse", "HEAD"); got != source {
		t.Fatal("harness moved")
	}
	if simulate242File(t, filepath.Join(c.Harness, "cache")) != "kept on disk\n" {
		t.Fatal("file kept on disk was lost")
	}
}
