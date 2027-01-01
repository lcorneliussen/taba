package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type prepareCase struct {
	version, kind, branch string
	tags                  string
	ci                    map[string]any
	pulls                 []map[string]any
	extra                 map[string]string
	cutoff                string
}

func (f *fixture) prepare(tc prepareCase) (Plan, string, error) {
	f.t.Helper()
	r, err := ParseRelease("", tc.version)
	if err != nil {
		return Plan{}, "", err
	}
	candidate := f.notesCommit(r, tc.extra)
	cutoff := f.cutoff
	if tc.cutoff != "" {
		cutoff = tc.cutoff
	}
	ci := tc.ci
	if ci == nil {
		ci = runs(ciRun(1, cutoff, "completed", "success"))
	}
	pulls := tc.pulls
	if pulls == nil {
		pulls = []map[string]any{}
	}
	branch := tc.branch
	if branch == "same" {
		branch = candidate
	}
	out := filepath.Join(f.t.TempDir(), "plan.json")
	body := filepath.Join(f.t.TempDir(), "body.md")
	var stdout bytes.Buffer
	err = run([]string{"prepare", "-kind", tc.kind, "-version", tc.version, "-cutoff", cutoff, "-repo", repo, "-git", f.dir,
		"-tags", f.file("tags", tc.tags), "-runs", f.file("runs.json", ci), "-pulls", f.file("pulls.json", pulls),
		"-candidate", candidate, "-branch", branch, "-json", out, "-body", body}, &stdout)
	if err != nil {
		return Plan{}, stdout.String(), err
	}
	var p Plan
	data, rerr := os.ReadFile(out)
	if rerr != nil {
		f.t.Fatal(rerr)
	}
	if rerr := json.Unmarshal(data, &p); rerr != nil {
		f.t.Fatal(rerr)
	}
	text, rerr := os.ReadFile(body)
	if rerr != nil || !strings.Contains(string(text), "Release notes for "+tc.version) {
		f.t.Fatalf("pull request body %q, %v", text, rerr)
	}
	return p, stdout.String(), nil
}

func TestPrepareDryRunPlansRCAndStable(t *testing.T) {
	for _, tc := range []struct{ kind, version string }{{"rc", "0.2.12-rc.9"}, {"stable", "0.2.12"}} {
		f := newFixture(t)
		tags := "v0.2.11 " + f.cutoff + "\nv0.2.12-rc.8 " + f.cutoff + "\n"
		p, summary, err := f.prepare(prepareCase{version: tc.version, kind: tc.kind, tags: tags})
		if err != nil {
			t.Fatalf("%s: %v", tc.kind, err)
		}
		if p.Action != "create" || p.Kind != tc.kind || p.Tag != "v"+tc.version || p.Cutoff != f.cutoff || p.Tree == "" || p.Evidence == "" {
			t.Errorf("%s plan %+v", tc.kind, p)
		}
		for _, want := range []string{"prepare plan", "`v" + tc.version + "`", f.cutoff, "`release/" + tc.version + "`", "push release/" + tc.version} {
			if !strings.Contains(summary, want) {
				t.Errorf("%s summary lacks %q:\n%s", tc.kind, want, summary)
			}
		}
	}
}

func TestPrepareIsSafeToRerun(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	f := newFixture(t)
	tags := "v0.2.12-rc.8 " + f.cutoff + "\n"
	merged := pull(r, "MERGED", f.cutoff, f.cutoff)
	open := pull(r, "OPEN", f.cutoff, "")
	closed := pull(r, "CLOSED", f.cutoff, "")
	for name, tc := range map[string]struct {
		branch string
		pulls  []map[string]any
		want   string
	}{
		"branch pushed, no pull request": {"same", nil, "open-pr"},
		"pull request open":              {"same", []map[string]any{open}, "exists"},
		"closed pull request only":       {"", []map[string]any{closed}, "create"},
		"merged notes no longer on main": {"", []map[string]any{merged, closed}, "create"},
	} {
		p, _, err := f.prepare(prepareCase{version: r.Version, kind: "rc", tags: tags, branch: tc.branch, pulls: tc.pulls})
		if err != nil || p.Action != tc.want {
			t.Errorf("%s: action %q, %v; want %q", name, p.Action, err, tc.want)
		}
	}
}

func TestPrepareRefuses(t *testing.T) {
	f := newFixture(t)
	git(t, f.dir, "commit", "-q", "--allow-empty", "-m", "off main")
	offMain := git(t, f.dir, "rev-parse", "HEAD")
	git(t, f.dir, "reset", "-q", "--hard", f.cutoff)
	other := git(t, f.dir, "commit-tree", "-m", "other", git(t, f.dir, "rev-parse", f.cutoff+"^{tree}"))
	base := "v0.2.12-rc.8 " + f.cutoff + "\n"
	for name, tc := range map[string]struct {
		c       prepareCase
		wantErr string
	}{
		"already tagged":   {prepareCase{version: "0.2.12-rc.9", kind: "rc", tags: base + "v0.2.12-rc.9 " + f.cutoff}, "already tagged"},
		"skips an rc":      {prepareCase{version: "0.2.12-rc.10", kind: "rc", tags: base}, "is rc.9"},
		"kind mismatch":    {prepareCase{version: "0.2.12", kind: "rc", tags: base}, "not rc"},
		"no kind":          {prepareCase{version: "0.2.12", tags: base}, "-kind is required"},
		"red CI":           {prepareCase{version: "0.2.12", kind: "stable", tags: base, ci: runs(ciRun(1, f.cutoff, "completed", "failure"))}, "concluded failure"},
		"no push CI":       {prepareCase{version: "0.2.12", kind: "stable", tags: base, ci: runs()}, "no CI push run on main for the cutoff " + f.cutoff},
		"CI of another":    {prepareCase{version: "0.2.12", kind: "stable", tags: base, ci: runs(ciRun(1, offMain, "completed", "success"))}, "no CI push run on main for the cutoff"},
		"pull request CI":  {prepareCase{version: "0.2.12", kind: "stable", tags: base, ci: runs(prRun(1, f.cutoff, "main", "success"))}, "no CI push run on main for the cutoff"},
		"cutoff off main":  {prepareCase{version: "0.2.12", kind: "stable", tags: base, cutoff: offMain}, "is not on main"},
		"code in notes":    {prepareCase{version: "0.2.12", kind: "stable", tags: base, extra: map[string]string{"main.go": "package evil\n"}}, "may only add"},
		"branch differs":   {prepareCase{version: "0.2.12", kind: "stable", tags: base, branch: other}, "differs from the prepared notes"},
		"branch not a sha": {prepareCase{version: "0.2.12", kind: "stable", tags: base, branch: "main"}, "not a full lowercase SHA"},
	} {
		if _, _, err := f.prepare(tc.c); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: %v, want %q", name, err, tc.wantErr)
		}
	}
}

type publishCase struct {
	version, stage, sha string
	tags, releases      string
	ci                  map[string]any
	pulls               []map[string]any
	comments            []IssueComment
	threads             *ReviewThreads
	lifecycle           []string
	ciResult            string
	mergeRuns, jobs     any
}

func (f *fixture) publish(tc publishCase) (Plan, string, error) {
	f.t.Helper()
	ci := tc.ci
	if ci == nil {
		ci = runs(ciRun(1, tc.sha, "completed", "success"))
	}
	comments := tc.comments
	if comments == nil {
		comments = []IssueComment{}
		for _, p := range tc.pulls {
			if head, ok := p["headRefOid"].(string); ok {
				comments = append(comments, comment(recordLine(head, "pass", 0), "OWNER", "maintainer", "2026-12-01T10:00:00Z"))
			}
		}
	}
	threads := resolvedThreads(1, 0)
	if tc.threads != nil {
		threads = *tc.threads
	}
	args := []string{"publish", "-version", tc.version, "-sha", tc.sha, "-repo", repo, "-git", f.dir, "-stage", tc.stage,
		"-comments", f.file("comments.json", comments), "-threads", f.file("threads.json", threads),
		"-tags", f.file("tags", tc.tags), "-runs", f.file("runs.json", ci), "-pulls", f.file("pulls.json", tc.pulls),
		"-releases", f.file("releases", tc.releases)}
	if tc.lifecycle != nil {
		args = append(args, "-lifecycle", tc.lifecycle[0], "-lifecycle-version", tc.lifecycle[1], "-lifecycle-sha", tc.lifecycle[2])
		if tc.ciResult == "" {
			tc.ciResult = "success"
		}
	}
	if tc.ciResult != "" {
		args = append(args, "-ci", tc.ciResult)
	}
	if tc.mergeRuns != nil {
		args = append(args, "-merge-runs", f.file("attempts.json", tc.mergeRuns), "-merge-jobs", f.file("jobs.json", tc.jobs))
	}
	out := filepath.Join(f.t.TempDir(), "plan.json")
	var stdout bytes.Buffer
	if err := run(append(args, "-json", out), &stdout); err != nil {
		return Plan{}, stdout.String(), err
	}
	var p Plan
	data, err := os.ReadFile(out)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := json.Unmarshal(data, &p); err != nil {
		f.t.Fatal(err)
	}
	return p, stdout.String(), nil
}

func mergedRelease(t *testing.T, version string, extra map[string]string) (*fixture, Release, string, []map[string]any) {
	t.Helper()
	f := newFixture(t)
	r := mustRelease(t, version)
	notes := f.notesCommit(r, extra)
	merge := f.merge(notes)
	p := pull(r, "MERGED", notes, merge, reviewOf("maintainer", "COMMENTED", notes))
	p["author"] = person("maintainer")
	return f, r, merge, []map[string]any{p}
}

func TestPublishPlansTagAndPublicationAfterAPassingCheck(t *testing.T) {
	for _, version := range []string{"0.2.12-rc.9", "0.2.12"} {
		f, r, merge, pulls := mergedRelease(t, version, nil)
		tags := "v0.2.12-rc.8 " + f.cutoff + "\n"
		releases := "v0.2.12-rc.8 published\n"
		p, summary, err := f.publish(publishCase{version: version, stage: "facts", sha: merge, tags: tags, releases: releases, pulls: pulls})
		if err != nil || p.Action != "create" || p.Release != "publish" || p.Lifecycle != "pending" || p.Pull == "" {
			t.Fatalf("%s facts: %+v, %v", version, p, err)
		}
		for _, want := range []string{"publish plan", "run CI on " + merge + " and the lifecycle check", "create tag " + r.Tag, "issue and milestone update"} {
			if !strings.Contains(summary, want) {
				t.Errorf("%s summary lacks %q:\n%s", version, want, summary)
			}
		}
		p, _, err = f.publish(publishCase{version: version, stage: "gate", sha: merge, tags: tags, releases: releases, pulls: pulls,
			lifecycle: []string{"pass", version, merge}})
		if err != nil || p.Lifecycle != "pass" || p.CI != "pass" || p.Action != "create" {
			t.Errorf("%s gate: %+v, %v", version, p, err)
		}
		for _, ci := range []string{"failure", "skipped", "cancelled", "none"} {
			_, _, err := f.publish(publishCase{version: version, stage: "gate", sha: merge, tags: tags, releases: releases, pulls: pulls,
				lifecycle: []string{"pass", version, merge}, ciResult: ci})
			if err == nil || !strings.Contains(err.Error(), "full CI suite") {
				t.Errorf("%s gate accepted CI %q: %v", version, ci, err)
			}
		}
		if p, _, err := f.publish(publishCase{version: version, stage: "facts", sha: merge, tags: tags, releases: releases, pulls: pulls, ci: runs()}); err != nil ||
			p.Evidence != "no CI push run of "+merge || p.CI != "pending" {
			t.Errorf("%s facts without a push run: %+v, %v", version, p, err)
		}
		for _, lc := range [][]string{{"fail", version, merge}, {"", version, merge}, {"incomplete", version, merge}, {"pass", "0.2.12-rc.8", merge}, {"pass", version, f.cutoff}} {
			if _, _, err := f.publish(publishCase{version: version, stage: "gate", sha: merge, tags: tags, releases: releases, pulls: pulls, lifecycle: lc}); err == nil {
				t.Errorf("%s gate accepted lifecycle %v", version, lc)
			}
		}
	}
}

func TestPublishRerunFinishesWithoutDuplicates(t *testing.T) {
	f, r, merge, pulls := mergedRelease(t, "0.2.12-rc.9", nil)
	tags := "v0.2.12-rc.8 " + f.cutoff + "\n" + r.Tag + " " + merge + "\n"
	p, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: tags, releases: "v0.2.12-rc.8 published\n", pulls: pulls})
	if err != nil || p.Action != "exists" || p.Release != "publish" {
		t.Errorf("tagged, not published: %+v, %v", p, err)
	}
	p, summary, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: tags, releases: r.Tag + " published\n", pulls: pulls})
	if err != nil || p.Action != "exists" || p.Release != "published" || !strings.Contains(summary, "skip publication") {
		t.Errorf("tagged and published: %+v, %v", p, err)
	}
}

func TestPublishRefuses(t *testing.T) {
	f, r, merge, pulls := mergedRelease(t, "0.2.12-rc.9", nil)
	tags := "v0.2.12-rc.8 " + f.cutoff + "\n"
	staleRecord := []IssueComment{comment(recordLine(f.cutoff, "pass", 0), "OWNER", "maintainer", "2026-12-01T10:00:00Z")}
	otherHead := []map[string]any{pull(r, "MERGED", f.cutoff, merge)}
	unresolved := resolvedThreads(1, 1)
	for name, tc := range map[string]struct {
		c       publishCase
		wantErr string
	}{
		"not the merge commit": {publishCase{sha: f.cutoff, tags: tags, pulls: pulls}, "was merged as " + f.cutoff},
		"no pull request":      {publishCase{sha: merge, tags: tags, pulls: []map[string]any{}}, "was merged into main"},
		"stale review record":  {publishCase{sha: merge, tags: tags, pulls: pulls, comments: staleRecord}, "not its final commit"},
		"unresolved thread":    {publishCase{sha: merge, tags: tags, pulls: pulls, threads: &unresolved}, "unresolved review threads"},
		"merged another head":  {publishCase{sha: merge, tags: tags, pulls: otherHead, comments: []IssueComment{comment(recordLine(f.cutoff, "pass", 0), "OWNER", "maintainer", "2026-12-01T10:00:00Z")}}, "does not merge the reviewed commit"},
		"no review evidence":   {publishCase{sha: merge, tags: tags, pulls: pulls, comments: []IssueComment{}}, "no review record"},
		"tag elsewhere":        {publishCase{sha: merge, tags: tags + r.Tag + " " + f.cutoff, pulls: pulls}, "never moved"},
		"newer release exists": {publishCase{sha: merge, tags: tags + "v0.2.12 " + f.cutoff, pulls: pulls}, "not newer"},
		"draft release":        {publishCase{sha: merge, tags: tags, releases: r.Tag + " draft", pulls: pulls}, "draft release"},
		"release without tag":  {publishCase{sha: merge, tags: tags, releases: r.Tag + " published", pulls: pulls}, "without its tag"},
		"CI running":           {publishCase{sha: merge, tags: tags, pulls: pulls, ci: runs(ciRun(1, merge, "queued", ""))}, "wait for it"},
		"bad stage":            {publishCase{stage: "tag", sha: merge, tags: tags, pulls: pulls}, "-stage"},
	} {
		tc.c.version = r.Version
		if tc.c.stage == "" {
			tc.c.stage = "facts"
		}
		if _, _, err := f.publish(tc.c); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: %v, want %q", name, err, tc.wantErr)
		}
	}
}

func TestPublishRefusesAMergeThatChangesCode(t *testing.T) {
	f, r, merge, pulls := mergedRelease(t, "0.2.12-rc.9", map[string]string{"main.go": "package changed\n"})
	_, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: "", pulls: pulls})
	if err == nil || !strings.Contains(err.Error(), "may only add") {
		t.Fatalf("error %v", err)
	}
}

func TestPublishRefusesACommitOffMain(t *testing.T) {
	f, r, merge, pulls := mergedRelease(t, "0.2.12-rc.9", nil)
	git(t, f.dir, "update-ref", "refs/remotes/origin/main", f.cutoff)
	_, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: "", pulls: pulls})
	if err == nil || !strings.Contains(err.Error(), "is not on main") {
		t.Fatalf("error %v", err)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"tag"}, {"publish", "extra"}, {"prepare", "-sha", "x"}} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("run(%q) succeeded", args)
		}
	}
}

func TestPrepareAfterMergeOrRevert(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	f := newFixture(t)
	tags := "v0.2.12-rc.8 " + f.cutoff + "\n"
	merged := pull(r, "MERGED", f.cutoff, f.cutoff)
	f.merge(f.notesCommit(r, nil))
	p, _, err := f.prepare(prepareCase{version: r.Version, kind: "rc", tags: tags, pulls: []map[string]any{merged}})
	if err != nil || p.Action != "merged" {
		t.Errorf("notes merged: %+v, %v", p, err)
	}
	if _, _, err := f.prepare(prepareCase{version: r.Version, kind: "rc", tags: tags}); err == nil || !strings.Contains(err.Error(), "without a merged pull request") {
		t.Errorf("notes on main without a pull request: %v", err)
	}
	git(t, f.dir, "rm", "-q", r.Notes)
	git(t, f.dir, "commit", "-q", "-m", "revert notes")
	git(t, f.dir, "update-ref", "refs/remotes/origin/main", git(t, f.dir, "rev-parse", "HEAD"))
	p, _, err = f.prepare(prepareCase{version: r.Version, kind: "rc", tags: tags, pulls: []map[string]any{merged}})
	if err != nil || p.Action != "create" {
		t.Errorf("notes reverted: %+v, %v", p, err)
	}
}

func TestPrepareRefusesABranchWithOtherNotesOnTheCutoff(t *testing.T) {
	r := mustRelease(t, "0.2.12")
	f := newFixture(t)
	other := f.notesCommit(r, map[string]string{r.Notes: "# taba 0.2.12\n\nDifferent notes.\n"})
	_, _, err := f.prepare(prepareCase{version: r.Version, kind: "stable", tags: "v0.2.12-rc.8 " + f.cutoff, branch: other})
	if err == nil || !strings.Contains(err.Error(), "its tree") {
		t.Fatalf("error %v", err)
	}
}

func TestPublishRefusesWhenMainMovedDuringReview(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	f := newFixture(t)
	notes := f.notesCommit(r, nil)
	git(t, f.dir, "checkout", "-q", "main")
	write(t, filepath.Join(f.dir, "later.go"), "package later\n")
	git(t, f.dir, "add", "-A")
	git(t, f.dir, "commit", "-q", "-m", "merged during review")
	merge := f.merge(notes)
	pulls := []map[string]any{pull(r, "MERGED", notes, merge)}
	_, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, pulls: pulls})
	if err == nil || !strings.Contains(err.Error(), "main moved past the start of the notes branch") {
		t.Fatalf("main moved: %v", err)
	}

	f = newFixture(t)
	notes = f.notesCommit(r, nil)
	git(t, f.dir, "checkout", "-q", "main")
	write(t, filepath.Join(f.dir, "later.go"), "package later\n")
	git(t, f.dir, "add", "-A")
	git(t, f.dir, "commit", "-q", "-m", "merged during review")
	later := git(t, f.dir, "rev-parse", "HEAD")
	git(t, f.dir, "checkout", "-q", "--detach", notes)
	git(t, f.dir, "merge", "-q", "--no-ff", "-m", "merge main into the notes", later)
	head := git(t, f.dir, "rev-parse", "HEAD")
	merge = f.merge(head)
	pulls = []map[string]any{pull(r, "MERGED", head, merge)}
	_, _, err = f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, pulls: pulls})
	if err == nil || !strings.Contains(err.Error(), "contains the merge commit") {
		t.Fatalf("main merged into the notes branch: %v", err)
	}
}

func TestPublishRefusesASquashOrRebaseMerge(t *testing.T) {
	r := mustRelease(t, "0.2.12-rc.9")
	f := newFixture(t)
	notes := f.notesCommit(r, nil)
	git(t, f.dir, "update-ref", "refs/remotes/origin/main", notes)
	_, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: notes, pulls: []map[string]any{pull(r, "MERGED", notes, notes)}})
	if err == nil || !strings.Contains(err.Error(), "squashed or rebased") {
		t.Fatalf("error %v", err)
	}
}
