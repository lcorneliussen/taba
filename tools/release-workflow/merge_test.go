package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mergeCase struct {
	head     string
	tags     string
	pulls    []map[string]any
	comments []IssueComment
	threads  *ReviewThreads
	ci       any
	checks   any
	statuses any
	claim    any
	lease    string
	owner    string
	live     string
}

func prRun(id int64, sha, branch, conclusion string) map[string]any {
	r := ciRun(id, sha, "completed", conclusion)
	r["event"], r["head_branch"] = "pull_request", branch
	return r
}

func checkRunsOf(sha string, conclusions ...string) map[string]any {
	list := []map[string]any{}
	for i, c := range conclusions {
		status := "completed"
		if c == "" {
			status = "in_progress"
		}
		list = append(list, map[string]any{"name": fmt.Sprintf("check %d", i), "head_sha": sha, "status": status, "conclusion": c})
	}
	return map[string]any{"total_count": len(list), "check_runs": list}
}

func claimOf(item int, state string) map[string]any {
	return map[string]any{"item": fmt.Sprint(item), "state": state, "expires": "2026-12-01T12:00:00Z"}
}

const leaseID, ownerAccount = "6001", "77"

func reservation(changes ...any) map[string]any {
	c := map[string]any{"purpose": "edit", "lease": leaseID, "actor": ownerAccount, "revision": "6002", "state": "claimed",
		"expires": "2026-12-01T12:00:00Z", "comment": "7001", "item": "901", "open": true, "kind": "pr"}
	for i := 0; i < len(changes); i += 2 {
		c[changes[i].(string)] = changes[i+1]
	}
	return c
}

func openRelease(t *testing.T, version string) (*fixture, Release, string, map[string]any) {
	t.Helper()
	f := newFixture(t)
	r := mustRelease(t, version)
	head := f.notesCommit(r, nil)
	p := pull(r, "OPEN", head, "")
	p["mergeable"] = "MERGEABLE"
	return f, r, head, p
}

func (f *fixture) mergePlan(r Release, tc mergeCase) (Plan, string, error) {
	f.t.Helper()
	or := func(v, def any) any {
		if v == nil {
			return def
		}
		return v
	}
	comments := tc.comments
	if comments == nil {
		comments = []IssueComment{comment(recordLine(tc.head, "pass", 0), "OWNER", "maintainer", "2026-12-01T10:00:00Z")}
	}
	threads := resolvedThreads(1, 0)
	if tc.threads != nil {
		threads = *tc.threads
	}
	args := []string{"merge", "-version", r.Version, "-head", tc.head, "-repo", repo, "-git", f.dir,
		"-tags", f.file("tags", tc.tags), "-pulls", f.file("pulls.json", tc.pulls),
		"-comments", f.file("comments.json", comments), "-threads", f.file("threads.json", threads),
		"-runs", f.file("runs.json", or(tc.ci, runs(prRun(5, tc.head, r.Branch, "success")))),
		"-checks", f.file("checks.json", or(tc.checks, checkRunsOf(tc.head, "success", "skipped", "neutral"))),
		"-statuses", f.file("statuses.json", or(tc.statuses, map[string]any{"total_count": 0, "statuses": []any{}})),
		"-claim", f.file("claim.json", or(tc.claim, claimOf(901, "released")))}
	if tc.lease != "" {
		args = append(args, "-lease", tc.lease)
	}
	if tc.owner != "" {
		args = append(args, "-owner-id", tc.owner)
	}
	if tc.live != "" {
		args = append(args, "-live="+tc.live)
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

func TestMergePlansOnlyTheReviewedReleasePullRequest(t *testing.T) {
	for _, version := range []string{"0.2.12-rc.9", "0.2.12"} {
		f, r, head, open := openRelease(t, version)
		tags := "v0.2.12-rc.8 " + f.cutoff + "\n"
		p, summary, err := f.mergePlan(r, mergeCase{head: head, tags: tags, pulls: []map[string]any{open}})
		if err != nil || p.Action != "merge" || p.Number != 901 || p.Cutoff != f.cutoff || p.Commit != head || p.Review == "" || p.Evidence == "" {
			t.Fatalf("%s: %+v, %v", version, p, err)
		}
		for _, want := range []string{"merge plan", "merge pull request #901 at " + head, "while main is still at " + f.cutoff, "3 checks on " + head, "| Reservation | none; a live merge needs the lease"} {
			if !strings.Contains(summary, want) {
				t.Errorf("%s summary lacks %q:\n%s", version, want, summary)
			}
		}
		for _, live := range []string{"true", "false"} {
			p, summary, err = f.mergePlan(r, mergeCase{head: head, tags: tags, pulls: []map[string]any{open}, claim: reservation(), lease: leaseID, owner: ownerAccount, live: live})
			if err != nil || p.Action != "merge" || p.Updated != "2026-12-01T11:00:00Z" || p.Claim == nil || p.Claim.Lease != leaseID || p.Claim.Revision != "6002" ||
				p.Claim.Comment != "7001" || p.Claim.Expires != "2026-12-01T12:00:00Z" || !strings.Contains(summary, "edit lease "+leaseID+" until 2026-12-01T12:00:00Z") {
				t.Errorf("%s live %s with a reservation: %+v, %v", version, live, p, err)
			}
		}
		merged := pull(r, "MERGED", head, strings.Repeat("9", 40))
		p, _, err = f.mergePlan(r, mergeCase{head: head, tags: tags, pulls: []map[string]any{merged}, claim: "{}", lease: leaseID, owner: ownerAccount, live: "true"})
		if err != nil || p.Action != "merged" {
			t.Errorf("%s live rerun after the merge: %+v, %v", version, p, err)
		}
		p, _, err = f.mergePlan(r, mergeCase{head: head, tags: tags, pulls: []map[string]any{merged}})
		if err != nil || p.Action != "merged" {
			t.Errorf("%s rerun after the merge: %+v, %v", version, p, err)
		}
	}
}

func TestMergeRefuses(t *testing.T) {
	f, r, head, open := openRelease(t, "0.2.12-rc.9")
	tags := "v0.2.12-rc.8 " + f.cutoff + "\n"
	pulls := []map[string]any{open}
	moved := pull(r, "OPEN", f.cutoff, "")
	moved["mergeable"] = "MERGEABLE"
	conflict := pull(r, "OPEN", head, "")
	conflict["mergeable"] = "CONFLICTING"
	fork := pull(r, "OPEN", head, "")
	fork["isCrossRepository"], fork["mergeable"] = true, "MERGEABLE"
	unresolved := resolvedThreads(2, 1)
	reserved := func(c mergeCase) mergeCase {
		c.head, c.tags, c.lease, c.owner, c.live = head, tags, leaseID, ownerAccount, "true"
		if c.pulls == nil {
			c.pulls = pulls
		}
		if c.claim == nil {
			c.claim = reservation()
		}
		return c
	}
	for name, tc := range map[string]struct {
		c       mergeCase
		wantErr string
	}{
		"short head":            {mergeCase{head: head[:12], tags: tags, pulls: pulls}, "not a full lowercase SHA"},
		"already tagged":        {mergeCase{head: head, tags: tags + r.Tag + " " + f.cutoff, pulls: pulls}, "already tagged"},
		"skips an rc":           {mergeCase{head: head, tags: "v0.2.12-rc.7 " + f.cutoff, pulls: pulls}, "is rc.8"},
		"no pull request":       {mergeCase{head: head, tags: tags, pulls: []map[string]any{}}, "no open release notes pull request"},
		"fork":                  {mergeCase{head: head, tags: tags, pulls: []map[string]any{fork}}, "no open release notes pull request"},
		"head moved":            {mergeCase{head: head, tags: tags, pulls: []map[string]any{moved}}, "not the reviewed commit"},
		"conflict":              {mergeCase{head: head, tags: tags, pulls: []map[string]any{conflict}}, "CONFLICTING"},
		"stale review":          {mergeCase{head: head, tags: tags, pulls: pulls, comments: []IssueComment{comment(recordLine(f.cutoff, "pass", 0), "OWNER", "maintainer", "2026-12-01T10:00:00Z")}}, "not its final commit"},
		"no review":             {mergeCase{head: head, tags: tags, pulls: pulls, comments: []IssueComment{}}, "no review record"},
		"unresolved thread":     {mergeCase{head: head, tags: tags, pulls: pulls, threads: &unresolved}, "unresolved review threads"},
		"changes requested":     {mergeCase{head: head, tags: tags, pulls: []map[string]any{withReviews(open, reviewOf("other", "CHANGES_REQUESTED", head))}}, "changes requested"},
		"no pull request CI":    {mergeCase{head: head, tags: tags, pulls: pulls, ci: runs()}, "choose Approve workflows to run"},
		"push CI only":          {mergeCase{head: head, tags: tags, pulls: pulls, ci: runs(ciRun(1, head, "completed", "success"))}, "no .github/workflows/ci.yml pull_request run"},
		"red pull request CI":   {mergeCase{head: head, tags: tags, pulls: pulls, ci: runs(prRun(5, head, r.Branch, "failure"))}, "concluded failure"},
		"PR CI needs approval":  {mergeCase{head: head, tags: tags, pulls: pulls, ci: runs(prRun(5, head, r.Branch, "action_required"))}, "choose Approve workflows to run"},
		"draft":                 {mergeCase{head: head, tags: tags, pulls: []map[string]any{with(open, "isDraft", true)}}, "is a draft"},
		"live draft":            {reserved(mergeCase{pulls: []map[string]any{with(open, "isDraft", true)}}), "is a draft"},
		"draft state unknown":   {mergeCase{head: head, tags: tags, pulls: []map[string]any{with(open, "isDraft", nil)}}, "cannot tell whether"},
		"last change unknown":   {mergeCase{head: head, tags: tags, pulls: []map[string]any{with(open, "updatedAt", nil)}}, "cannot tell when"},
		"live, no lease":        {mergeCase{head: head, tags: tags, pulls: pulls, owner: ownerAccount, live: "true"}, "reserve it with `python3 -I tools/ci/work_claim.py OWNER/REPO 901 edit --checked-owner --apply`"},
		"live, lease not given": {mergeCase{head: head, tags: tags, pulls: pulls, owner: ownerAccount, live: "true", claim: reservation()}, "Only if it is the repository owner's own active edit reservation"},
		"lease released":        {reserved(mergeCase{claim: reservation("state", "released")}), "is not active"},
		"lease never taken":     {reserved(mergeCase{claim: map[string]any{"item": "901", "state": "unclaimed", "lease": "0", "revision": "0"}}), "is not active"},
		"lease expired":         {reserved(mergeCase{claim: reservation("state", "expired")}), "expired at 2026-12-01T12:00:00Z"},
		"another lease":         {reserved(mergeCase{claim: reservation("lease", "6005")}), "under lease 6005, not 6001"},
		"work claim lease":      {reserved(mergeCase{claim: reservation("purpose", "claim")}), "not an edit reservation"},
		"lease of a writer":     {reserved(mergeCase{claim: reservation("actor", "78")}), "belongs to account 78"},
		"lease of an issue":     {reserved(mergeCase{claim: reservation("kind", "issue")}), "not for an open pull request"},
		"lease on a closed PR":  {reserved(mergeCase{claim: reservation("open", false)}), "not for an open pull request"},
		"lease of another PR":   {reserved(mergeCase{claim: reservation("item", "902")}), "not pull request #901"},
		"lease, no revision":    {reserved(mergeCase{claim: reservation("revision", "")}), "no revision"},
		"lease, no comment":     {reserved(mergeCase{claim: reservation("comment", "")}), "no revision or record comment"},
		"lease, no expiry":      {reserved(mergeCase{claim: reservation("expires", "")}), "read the expiry"},
		"lease not an ID":       {mergeCase{head: head, tags: tags, pulls: pulls, claim: reservation(), lease: "6001;x", owner: ownerAccount, live: "true"}, "is not a lease ID"},
		"lease, no owner":       {mergeCase{head: head, tags: tags, pulls: pulls, claim: reservation(), lease: leaseID, live: "true"}, "-owner-id is required"},
		"dry run, bad lease":    {mergeCase{head: head, tags: tags, pulls: pulls, claim: reservation("lease", "6005"), lease: leaseID, owner: ownerAccount, live: "false"}, "under lease 6005"},
		"live not a boolean":    {mergeCase{head: head, tags: tags, pulls: pulls, live: "maybe"}, "invalid boolean"},
		"failed check":          {mergeCase{head: head, tags: tags, pulls: pulls, checks: checkRunsOf(head, "success", "failure")}, "concluded failure"},
		"running check":         {mergeCase{head: head, tags: tags, pulls: pulls, checks: checkRunsOf(head, "success", "")}, "wait for it"},
		"waiting approval":      {mergeCase{head: head, tags: tags, pulls: pulls, checks: checkRunsOf(head, "action_required")}, "concluded action_required"},
		"check of other":        {mergeCase{head: head, tags: tags, pulls: pulls, checks: checkRunsOf(f.cutoff, "success")}, "is for " + f.cutoff},
		"checks not all read":   {mergeCase{head: head, tags: tags, pulls: pulls, checks: map[string]any{"total_count": 101, "check_runs": []any{}}}, "cannot prove"},
		"failed status":         {mergeCase{head: head, tags: tags, pulls: pulls, statuses: map[string]any{"total_count": 1, "statuses": []any{map[string]string{"context": "ext", "state": "pending"}}}}, "is pending"},
		"active claim":          {mergeCase{head: head, tags: tags, pulls: pulls, claim: claimOf(901, "claimed")}, "work claim state claimed"},
		"expired claim":         {mergeCase{head: head, tags: tags, pulls: pulls, claim: claimOf(901, "expired")}, "work claim state expired"},
		"claim of another":      {mergeCase{head: head, tags: tags, pulls: pulls, claim: claimOf(7, "released")}, "not pull request #901"},
		"unreadable claim":      {mergeCase{head: head, tags: tags, pulls: pulls, claim: "not json"}, "read the work claim"},
		"unknown claim state":   {mergeCase{head: head, tags: tags, pulls: pulls, claim: claimOf(901, "editing")}, "unknown work claim state"},
		"checks not JSON":       {mergeCase{head: head, tags: tags, pulls: pulls, checks: "[]"}, "read check runs"},
		"statuses not JSON":     {mergeCase{head: head, tags: tags, pulls: pulls, statuses: "[]"}, "read commit statuses"},
		"threads not all read":  {mergeCase{head: head, tags: tags, pulls: pulls, threads: ptr(ReviewThreads{}.with(101, 100))}, "cannot prove"},
	} {
		if _, _, err := f.mergePlan(r, tc.c); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: %v, want %q", name, err, tc.wantErr)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func with(p map[string]any, key string, value any) map[string]any {
	q := map[string]any{}
	for k, v := range p {
		q[k] = v
	}
	q[key] = value
	return q
}

func withReviews(p map[string]any, reviews ...map[string]any) map[string]any {
	return with(p, "reviews", reviews)
}

func TestMergeRefusesABranchMainHasMovedPastOrThatChangesCode(t *testing.T) {
	f, r, head, open := openRelease(t, "0.2.12-rc.9")
	git(t, f.dir, "checkout", "-q", "main")
	write(t, filepath.Join(f.dir, "later.go"), "package later\n")
	git(t, f.dir, "add", "-A")
	git(t, f.dir, "commit", "-q", "-m", "merged during review")
	git(t, f.dir, "update-ref", "refs/remotes/origin/main", git(t, f.dir, "rev-parse", "HEAD"))
	_, _, err := f.mergePlan(r, mergeCase{head: head, tags: "v0.2.12-rc.8 " + f.cutoff, pulls: []map[string]any{open}})
	if err == nil || !strings.Contains(err.Error(), "main moved past the start of the notes branch") {
		t.Errorf("main moved: %v", err)
	}

	f, r, _, _ = openRelease(t, "0.2.12-rc.9")
	code := f.notesCommit(r, map[string]string{"main.go": "package changed\n"})
	p := pull(r, "OPEN", code, "")
	p["mergeable"] = "MERGEABLE"
	_, _, err = f.mergePlan(r, mergeCase{head: code, tags: "v0.2.12-rc.8 " + f.cutoff, pulls: []map[string]any{p}})
	if err == nil || !strings.Contains(err.Error(), "may only add") {
		t.Errorf("code in the notes branch: %v", err)
	}
}

const mergeRunID = 4242

func mergeAttempt(attempt int, title, actorLogin, triggering string) map[string]any {
	r := ciRun(mergeRunID, strings.Repeat("0", 40), "completed", "success")
	r["path"], r["event"], r["run_attempt"], r["display_title"] = mergeWorkflow, "workflow_dispatch", attempt, title
	r["actor"] = map[string]any{"login": actorLogin, "id": 1}
	r["triggering_actor"] = map[string]any{"login": triggering, "id": 1}
	return r
}

func mergeJobs(conclusions ...string) map[string]any {
	jobs := []map[string]any{}
	for i, c := range conclusions {
		jobs = append(jobs, map[string]any{"name": "merge", "run_id": mergeRunID, "run_attempt": i + 1, "status": "completed", "conclusion": c},
			map[string]any{"name": "plan", "run_id": mergeRunID, "run_attempt": i + 1, "status": "completed", "conclusion": "success"})
	}
	return map[string]any{"jobs": jobs}
}

func botMergedRelease(t *testing.T, message string) (*fixture, Release, string, []map[string]any, string) {
	t.Helper()
	f := newFixture(t)
	r := mustRelease(t, "0.2.12-rc.9")
	notes := f.notesCommit(r, nil)
	git(t, f.dir, "checkout", "-q", "main")
	git(t, f.dir, "merge", "-q", "--no-ff", "-m", message, notes)
	merge := git(t, f.dir, "rev-parse", "HEAD")
	git(t, f.dir, "update-ref", "refs/remotes/origin/main", merge)
	p := pull(r, "MERGED", notes, merge)
	p["mergedBy"] = bot()
	return f, r, merge, []map[string]any{p}, fmt.Sprintf("Release merge %s at %s", r.Version, notes)
}

func TestPublishTrustsAWorkflowMergeOnlyWithItsRunEvidence(t *testing.T) {
	trailer := fmt.Sprintf("Merge pull request #901 from example-owner/release/0.2.12-rc.9\n\nRelease notes for 0.2.12-rc.9\n\nRelease-merge-run: %d", mergeRunID)
	f, r, merge, pulls, title := botMergedRelease(t, trailer)
	tags := "v0.2.12-rc.8 " + f.cutoff + "\n"
	good := []any{mergeAttempt(1, title, "example-owner", "example-owner")}
	p, summary, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: tags, pulls: pulls, mergeRuns: good, jobs: mergeJobs("success")})
	if err != nil || !strings.Contains(p.Merger, "release merge workflow") || !strings.Contains(summary, fmt.Sprintf("/actions/runs/%d/attempts/1", mergeRunID)) {
		t.Fatalf("workflow merge: %+v, %v", p, err)
	}
	rerun := []any{mergeAttempt(1, title, "example-owner", "example-owner"), mergeAttempt(2, title, "example-owner", "example-owner")}
	if _, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: tags, pulls: pulls, mergeRuns: rerun, jobs: mergeJobs("success", "skipped")}); err != nil {
		t.Errorf("a rerun after the merge: %v", err)
	}
	wrongPath := mergeAttempt(1, title, "example-owner", "example-owner")
	wrongPath["path"] = ".github/workflows/other.yml"
	branch := mergeAttempt(1, title, "example-owner", "example-owner")
	branch["head_branch"] = "topic"
	pushed := mergeAttempt(1, title, "example-owner", "example-owner")
	pushed["event"] = "push"
	failed := mergeAttempt(1, title, "example-owner", "example-owner")
	failed["conclusion"] = "failure"
	forked := mergeAttempt(1, title, "example-owner", "example-owner")
	forked["head_repository"] = map[string]string{"full_name": "someone/fork"}
	for name, tc := range map[string]struct {
		attempts []any
		jobs     map[string]any
		wantErr  string
	}{
		"other writer started it":   {[]any{mergeAttempt(1, title, "writer", "example-owner")}, mergeJobs("success"), "not both by the repository owner"},
		"other writer reran it":     {[]any{mergeAttempt(1, title, "example-owner", "writer")}, mergeJobs("success"), "not both by the repository owner"},
		"another workflow":          {[]any{wrongPath}, mergeJobs("success"), "not " + mergeWorkflow},
		"another branch":            {[]any{branch}, mergeJobs("success"), "started by hand from main"},
		"not dispatched":            {[]any{pushed}, mergeJobs("success"), "started by hand from main"},
		"fork":                      {[]any{forked}, mergeJobs("success"), "started by hand from main"},
		"failed attempt":            {[]any{failed}, mergeJobs("success"), "concluded"},
		"another release":           {[]any{mergeAttempt(1, "Release merge 0.2.12-rc.8 at "+strings.Repeat("1", 40), "example-owner", "example-owner")}, mergeJobs("success"), "not \"Release merge"},
		"merge job skipped":         {good, mergeJobs("skipped"), "no successful merge job"},
		"dry run only":              {good, map[string]any{"jobs": []any{}}, "no successful merge job"},
		"merged twice":              {rerun, mergeJobs("success", "success"), "more than once"},
		"attempt not read":          {[]any{}, mergeJobs("success"), "was not read"},
		"other attempt read":        {[]any{mergeAttempt(2, title, "example-owner", "example-owner")}, mergeJobs("success"), "was not read"},
		"unreadable attempts":       {nil, mergeJobs("success"), "read release merge runs"},
		"other run in the trailer":  {[]any{withID(mergeAttempt(1, title, "example-owner", "example-owner"), 7)}, mergeJobs("success"), "was not read"},
		"jobs of another run":       {good, withRunID(mergeJobs("success"), 7), "no successful merge job"},
		"owner by case, still good": {[]any{mergeAttempt(1, title, "Example-Owner", "example-owner")}, mergeJobs("success"), ""},
	} {
		var attempts any = tc.attempts
		if tc.attempts == nil {
			attempts = "not json"
		}
		_, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: tags, pulls: pulls, mergeRuns: attempts, jobs: tc.jobs})
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: %v, want %q", name, err, tc.wantErr)
		}
	}
	if _, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: tags, pulls: pulls}); err == nil || !strings.Contains(err.Error(), "-merge-runs is required") {
		t.Errorf("no run evidence given: %v", err)
	}
}

func withID(run map[string]any, id int64) map[string]any {
	run["id"] = id
	return run
}

func withRunID(jobs map[string]any, id int64) map[string]any {
	for _, j := range jobs["jobs"].([]map[string]any) {
		j["run_id"] = id
	}
	return jobs
}

func TestPublishRefusesAWorkflowMergeWithoutOneRunTrailer(t *testing.T) {
	for name, message := range map[string]string{
		"no trailer":   "Merge pull request #901 from example-owner/release/0.2.12-rc.9",
		"two trailers": fmt.Sprintf("Merge\n\nRelease-merge-run: %d\nRelease-merge-run: 7", mergeRunID),
	} {
		f, r, merge, pulls, title := botMergedRelease(t, message)
		_, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: "", pulls: pulls,
			mergeRuns: []any{mergeAttempt(1, title, "example-owner", "example-owner")}, jobs: mergeJobs("success")})
		if err == nil || !strings.Contains(err.Error(), "not one") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPublishAcceptsOnlyTheOwnerAsAPersonMerging(t *testing.T) {
	for name, tc := range map[string]struct {
		merger  map[string]any
		wantErr string
	}{
		"owner":              {person("example-owner"), ""},
		"another writer":     {person("writer"), "merged by writer, not by the repository owner"},
		"another bot":        {map[string]any{"login": "app/other-bot", "is_bot": true}, "merged by app/other-bot"},
		"bot named as owner": {map[string]any{"login": "example-owner", "is_bot": true}, "merged by example-owner, not by"},
		"person named bot":   {person("github-actions"), "merged by github-actions, not by"},
		"nobody":             {nil, "has no merger"},
	} {
		f, r, merge, pulls := mergedRelease(t, "0.2.12-rc.9", nil)
		if tc.merger == nil {
			delete(pulls[0], "mergedBy")
		} else {
			pulls[0]["mergedBy"] = tc.merger
		}
		_, _, err := f.publish(publishCase{version: r.Version, stage: "facts", sha: merge, tags: "v0.2.12-rc.8 " + f.cutoff, pulls: pulls})
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: %v, want %q", name, err, tc.wantErr)
		}
	}
}
