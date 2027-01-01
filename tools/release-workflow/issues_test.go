package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const canonical = "lcorneliussen/taba"

var (
	reviewed = strings.Repeat("d", 64)
	planTime = time.Date(2026, 12, 1, 11, 50, 0, 0, time.UTC)
)

type issueCase struct {
	version string
	plan    map[string]any
	claim   any
	digest  string
	lease   string
	live    bool
	planned bool
}

func issuePlan(changes ...any) map[string]any {
	p := map[string]any{"tag": "v0.2.12-rc.9", "kind": "rc", "repo": repo, "digest": reviewed, "views_issue": 722,
		"actions": []map[string]any{{"issue": 101, "op": "add-label"}, {"issue": 722, "op": "set-body"}}, "blocked": []any{map[string]any{"issue": 7}}}
	for i := 0; i < len(changes); i += 2 {
		p[changes[i].(string)] = changes[i+1]
	}
	return p
}

func viewsClaim(changes ...any) map[string]any {
	return reservation(append([]any{"item", "722", "kind", "issue"}, changes...)...)
}

func decideIssues(t *testing.T, c issueCase) (IssuePlan, error) {
	t.Helper()
	f := &fixture{t: t}
	if c.version == "" {
		c.version = "0.2.12-rc.9"
	}
	in := issueInputs{version: c.version, repo: repo, plan: f.file("plan.json", c.plan), digest: c.digest, lease: c.lease, ownerID: ownerAccount, live: c.live, planned: c.planned}
	if c.claim != nil {
		in.claim = f.file("claim.json", c.claim)
	}
	return PlanIssues(in, planTime)
}

func TestIssuePlanIsReviewedBeforeItIsApplied(t *testing.T) {
	onlyIssues := []map[string]any{{"issue": 101, "op": "add-label"}}
	for name, tc := range map[string]struct {
		c      issueCase
		action string
		lease  string
		says   []string
	}{
		"dry run": {issueCase{plan: issuePlan()}, "review", "",
			[]string{reviewed, "722 edit --checked-owner --apply", "start the Release update workflow with version 0.2.12-rc.9"}},
		"stable dry run":         {issueCase{version: "0.2.12", plan: issuePlan("tag", "v0.2.12", "kind", "stable")}, "review", "", []string{"version 0.2.12,"}},
		"before the release":     {issueCase{plan: issuePlan(), planned: true}, "review", "", []string{"v0.2.12-rc.9 is not published", "nothing can be applied yet"}},
		"dry run with a digest":  {issueCase{plan: issuePlan(), digest: reviewed}, "review", "", nil},
		"dry run with a lease":   {issueCase{plan: issuePlan(), claim: viewsClaim(), lease: leaseID}, "review", leaseID, nil},
		"live":                   {issueCase{plan: issuePlan(), claim: viewsClaim(), digest: reviewed, lease: leaseID, live: true}, "apply", leaseID, []string{"edit lease 6001 on #722"}},
		"live, views unchanged":  {issueCase{plan: issuePlan("actions", onlyIssues), digest: reviewed, live: true}, "apply", "", nil},
		"live, nothing to do":    {issueCase{plan: issuePlan("actions", []any{}), digest: reviewed, live: true}, "none", "", []string{"nothing to change"}},
		"live, lease just lasts": {issueCase{plan: issuePlan(), claim: viewsClaim("expires", planTime.Add(issueWriteWindow).Format(time.RFC3339)), digest: reviewed, lease: leaseID, live: true}, "apply", leaseID, nil},
	} {
		p, err := decideIssues(t, tc.c)
		if err != nil || p.Action != tc.action || p.Digest != reviewed || p.Left != 1 || (p.Claim != nil) != (tc.lease != "") {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
		if tc.c.planned && strings.Contains(p.Markdown(), "start the Release update") {
			t.Errorf("%s: the summary offers to apply a plan for an unpublished release:\n%s", name, p.Markdown())
		}
		for _, want := range tc.says {
			if !strings.Contains(p.Markdown(), want) {
				t.Errorf("%s: summary lacks %q:\n%s", name, want, p.Markdown())
			}
		}
	}
}

func TestIssuePlanRefusesAnythingButTheReviewedPlanOfThisRelease(t *testing.T) {
	live := func(changes ...any) issueCase {
		return issueCase{plan: issuePlan(), claim: viewsClaim(changes...), digest: reviewed, lease: leaseID, live: true}
	}
	for name, tc := range map[string]struct {
		c       issueCase
		wantErr string
	}{
		"other tag":               {issueCase{plan: issuePlan("tag", "v0.2.12-rc.8")}, `is for "v0.2.12-rc.8"`},
		"other kind":              {issueCase{plan: issuePlan("kind", "stable")}, "(stable), not v0.2.12-rc.9 (rc)"},
		"other repository":        {issueCase{plan: issuePlan("repo", "someone/else")}, "repository"},
		"no digest in the plan":   {issueCase{plan: issuePlan("digest", "")}, "has no digest"},
		"edge version":            {issueCase{version: "0.2.12-edge.1", plan: issuePlan()}, "only prerelease form"},
		"live without a digest":   {issueCase{plan: issuePlan(), claim: viewsClaim(), lease: leaseID, live: true}, "needs the digest"},
		"digest cut short":        {issueCase{plan: issuePlan(), digest: reviewed[:12], live: true}, "copy all 64"},
		"plan changed":            {issueCase{plan: issuePlan("digest", strings.Repeat("e", 64)), claim: viewsClaim(), digest: reviewed, lease: leaseID, live: true}, "review a new dry run"},
		"plan changed, dry run":   {issueCase{plan: issuePlan("digest", strings.Repeat("e", 64)), digest: reviewed}, "review a new dry run"},
		"live before the release": {issueCase{plan: issuePlan(), claim: viewsClaim(), digest: reviewed, lease: leaseID, live: true, planned: true}, "is not published"},
		"views without a lease":   {issueCase{plan: issuePlan(), claim: map[string]any{"item": "722", "state": "released"}, digest: reviewed, live: true}, "722 edit --checked-owner --apply` and give the lease ID"},
		"views claimed":           {issueCase{plan: issuePlan(), claim: viewsClaim(), digest: reviewed, live: true}, "must release it"},
		"claim not read":          {issueCase{plan: issuePlan(), digest: reviewed, lease: leaseID, live: true}, "-claim is required"},
		"claim conflict":          {issueCase{plan: issuePlan(), claim: map[string]any{"conflict": "Multiple workflow claims."}, digest: reviewed, lease: leaseID, live: true}, "Multiple workflow claims."},
		"claim read failed":       {issueCase{plan: issuePlan(), claim: map[string]any{"error": "rate limit"}, digest: reviewed, lease: leaseID, live: true}, "rate limit"},
		"lease ends too soon":     {live("expires", planTime.Add(issueWriteWindow-time.Second).Format(time.RFC3339)), "renew --lease 6001"},
		"lease expired":           {live("state", "expired"), "expired at"},
		"lease of a writer":       {live("actor", "78"), "belongs to account 78"},
		"work claim lease":        {live("purpose", "claim"), "not an edit reservation"},
		"lease of a pull request": {live("kind", "pr"), "not for an open issue"},
		"lease of another issue":  {live("item", "101"), "not issue #722"},
		"another lease":           {live("lease", "6005"), "under lease 6005"},
		"lease the plan does not need": {issueCase{plan: issuePlan("actions", []map[string]any{{"issue": 101, "op": "add-label"}}), claim: viewsClaim("lease", "6005"),
			digest: reviewed, lease: leaseID, live: true}, "under lease 6005"},
		"dry run with another's lease": {issueCase{plan: issuePlan(), claim: viewsClaim("lease", "6005"), lease: leaseID}, "under lease 6005"},
		"lease without a views issue":  {issueCase{plan: issuePlan("views_issue", 0), claim: viewsClaim(), lease: leaseID}, "no planning-views issue"},
	} {
		if p, err := decideIssues(t, tc.c); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: %+v, %v, want %q", name, p, err, tc.wantErr)
		}
	}
}

func TestIssuesCommandWritesTheDecisionAndTheSummary(t *testing.T) {
	f := &fixture{t: t}
	path := filepath.Join(t.TempDir(), "decision.json")
	var out bytes.Buffer
	if err := run([]string{"issues", "-version", "0.2.12-rc.9", "-repo", repo, "-plan", f.file("plan.json", issuePlan()), "-json", path}, &out); err != nil {
		t.Fatal(err)
	}
	var p IssuePlan
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &p); err != nil || p.Action != "review" || !strings.Contains(out.String(), "## Release 0.2.12-rc.9: issue and milestone plan") {
		t.Errorf("decision %s, %v\n%s", data, err, out.String())
	}
	if err := run([]string{"issues", "-version", "0.2.12-rc.9", "-repo", repo, "-plan", f.file("plan.json", issuePlan()), "-live"}, &out); err == nil {
		t.Error("a live plan without a digest passed")
	}
}

const stubIssuesGH = `#!/usr/bin/env bash
echo "$*" >> "$GH_LOG"
case "$*" in
  "api graphql "*) cat "$GH_FORGE" ;;
  "api repos/lcorneliussen/taba/git/ref/tags/"*) echo "$GH_TAG" ;;
  "api repos/lcorneliussen/taba/releases/tags/"*) [ -n "$GH_RELEASE" ] || exit 1; echo "$GH_RELEASE" ;;
  *"repos/lcorneliussen/taba/issues/722/comments"*) echo '[[]]' ;;
  *"repos/lcorneliussen/taba/issues/722 "*) echo '{"repository_url":"https://api.github.com/repos/lcorneliussen/taba","number":722,"comments":0,"state":"open","labels":[],"assignees":[]}' ;;
  *) echo "unexpected gh $*" >&2; exit 2 ;;
esac
`

func forgeWith(merge string, viewsComments ...any) map[string]any {
	nodes := func(list ...any) map[string]any {
		if list == nil {
			list = []any{}
		}
		return map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": list}
	}
	at := "2026-12-01T10:00:00Z"
	issue := func(number int, title, state string, milestone any, labels ...any) map[string]any {
		return map[string]any{"number": number, "title": title, "state": state, "stateReason": "COMPLETED", "createdAt": at, "updatedAt": at,
			"milestone": milestone, "labels": nodes(labels...), "comments": nodes(), "timelineItems": nodes()}
	}
	views := issue(722, "Planning views", "OPEN", nil)
	views["comments"] = nodes(viewsComments...)
	return map[string]any{"data": map[string]any{"repository": map[string]any{
		"issues": nodes(issue(101, "Example fix", "CLOSED", map[string]any{"title": "0.2.12"}, map[string]any{"name": "status:awaiting-release"}), views),
		"pullRequests": nodes(map[string]any{"number": 201, "title": "Example fix", "state": "MERGED", "createdAt": at, "updatedAt": at, "mergedAt": at,
			"headRefName": "101-example", "baseRefName": "main", "mergeCommit": map[string]any{"oid": merge}, "closingIssuesReferences": nodes(map[string]any{"number": 101})}),
		"milestones": nodes(map[string]any{"number": 3, "title": "0.2.12", "state": "OPEN"}),
		"labels":     nodes(),
		"refs":       nodes(),
	}}}
}

func runIssueFacts(t *testing.T, f *fixture, env []string, args ...string) (string, string, error) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stubIssuesGH), 0o755); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("issues.sh")
	if err != nil {
		t.Fatal(err)
	}
	out, log := filepath.Join(t.TempDir(), "issues"), filepath.Join(t.TempDir(), "gh.log")
	cmd := exec.Command("bash", append([]string{script, args[0], args[1], out}, args[2:]...)...)
	cmd.Dir = f.dir
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_REPOSITORY="+canonical, "GH_LOG="+log, "GH_FORGE="+f.file("forge.json", forgeWith(f.cutoff)))
	for _, e := range env {
		if path, ok := strings.CutPrefix(e, "PATH="); ok {
			e = "PATH=" + bin + string(os.PathListSeparator) + path
		}
		cmd.Env = append(cmd.Env, e)
	}
	output, err := cmd.CombinedOutput()
	calls, _ := os.ReadFile(log)
	for _, write := range []string{"-X ", "--method", "--input", "mutation"} {
		if strings.Contains(string(calls), write) {
			t.Errorf("planning calls gh with %q:\n%s", write, calls)
		}
	}
	return out, string(output), err
}

func readIssuePlan(t *testing.T, out string) triagePlan {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p triagePlan
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestIssuePlanForATagThatDoesNotExistYetMatchesTheOneAfterPublication(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"0.2.12-rc.1", "0.2.12"} {
		f := newFixture(t)
		r := mustRelease(t, version)
		merge := f.merge(f.notesCommit(r, nil))
		before := git(t, f.dir, "for-each-ref")
		out, output, err := runIssueFacts(t, f, nil, version, "planned", merge)
		if err != nil {
			t.Fatalf("%s planned: %v\n%s", version, err, output)
		}
		if after := git(t, f.dir, "for-each-ref"); after != before {
			t.Errorf("%s: planning changed the refs of the checkout:\n%s", version, after)
		}
		planned := readIssuePlan(t, out)
		if planned.Tag != r.Tag || planned.Kind != r.Kind || planned.Repo != canonical || planned.Views != 722 || !planned.writesViews() {
			t.Errorf("%s: plan %+v", version, planned)
		}
		var updates bool
		for _, a := range planned.Actions {
			updates = updates || a.Issue == 101
		}
		report, _ := os.ReadFile(filepath.Join(out, "report.md"))
		if !updates || !strings.Contains(string(report), planned.Digest) || !strings.Contains(string(report), "nothing written") {
			t.Errorf("%s: the plan does not update the delivered issue, or the report is for another plan:\n%s", version, report)
		}
		claim, _ := os.ReadFile(filepath.Join(out, "claim.json"))
		if _, err := CheckClaim(claim, issueItem, 722, "", "", false); err != nil {
			t.Errorf("%s: claim %s: %v", version, claim, err)
		}

		git(t, f.dir, "tag", r.Tag, merge)
		out, output, err = runIssueFacts(t, f, []string{"GH_TAG=" + merge, "GH_RELEASE=" + r.Tag + " false"}, version, "published", merge, leaseID)
		if err != nil {
			t.Fatalf("%s published: %v\n%s", version, err, output)
		}
		if got := readIssuePlan(t, out); got.Digest != planned.Digest {
			t.Errorf("%s: digest %s after publication, %s planned", version, got.Digest, planned.Digest)
		}
	}
}

func TestIssuePlanKeepsItsDigestUnderTheReservationOfTheViewsIssue(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := mustRelease(t, "0.2.12-rc.1")
	merge := f.merge(f.notesCommit(r, nil))
	reserved := f.file("reserved.json", forgeWith(f.cutoff, map[string]any{"author": map[string]any{"login": "github-actions"}, "createdAt": "2026-12-01T10:00:00Z", "updatedAt": "2026-12-01T10:00:00Z",
		"body": "Edit: session-6001. <!-- work-claim:v1 actor=77 revision=6001 --> State: claimed. Expires: 2999-01-01T00:00:00Z"}))
	plans := map[string]triagePlan{}
	pulls := ""
	for name, tc := range map[string]struct {
		env  []string
		args []string
	}{
		"reviewed":      {nil, nil},
		"own lease":     {[]string{"GH_FORGE=" + reserved}, []string{leaseID}},
		"no lease":      {[]string{"GH_FORGE=" + reserved}, nil},
		"another lease": {[]string{"GH_FORGE=" + reserved}, []string{"6005"}},
	} {
		out, output, err := runIssueFacts(t, f, tc.env, append([]string{r.Version, "planned", merge}, tc.args...)...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, output)
		}
		plans[name] = readIssuePlan(t, out)
		data, err := os.ReadFile(filepath.Join(out, "pulls.md"))
		if err != nil {
			t.Fatal(err)
		}
		pulls = string(data)
	}
	if !strings.Contains(pulls, "scope v0.2.12-rc.1 (dry run") || !strings.Contains(pulls, "| #201 | merged | none | set milestone 0.2.12 |") {
		t.Errorf("the facts lack the pull request plan of the release:\n%s", pulls)
	}
	if plans["own lease"].Digest != plans["reviewed"].Digest || !plans["own lease"].writesViews() {
		t.Errorf("the reservation changed the plan: %+v, reviewed %+v", plans["own lease"], plans["reviewed"])
	}
	for _, name := range []string{"no lease", "another lease"} {
		if plans[name].writesViews() {
			t.Errorf("%s: the plan writes an issue someone else has reserved: %+v", name, plans[name])
		}
	}
}

func TestIssuePlanOutlivesAFailedPullRequestReport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := mustRelease(t, "0.2.12-rc.1")
	merge := f.merge(f.notesCommit(r, nil))
	real, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	shim := "#!/bin/sh\nset -e\n\"$REAL_GO\" \"$@\"\nwhile [ $# -gt 0 ]; do [ \"$1\" = -o ] && o=\"$2\"; shift; done\nmv \"$o\" \"$o.real\"\nprintf '#!/bin/sh\\n[ \"$1\" = pr-sync ] && { echo broken >&2; exit 1; }\\nexec \"$0.real\" \"$@\"\\n' > \"$o\"\nchmod +x \"$o\"\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	out, output, err := runIssueFacts(t, f, []string{"REAL_GO=" + real, "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}, r.Version, "planned", merge)
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	pulls, _ := os.ReadFile(filepath.Join(out, "pulls.md"))
	report, _ := os.ReadFile(filepath.Join(out, "report.md"))
	claim, _ := os.ReadFile(filepath.Join(out, "claim.json"))
	if !strings.Contains(string(pulls), "pull request report of v0.2.12-rc.1 failed") || !strings.Contains(output, "broken") {
		t.Errorf("the failure is not reported:\n%s\n%s", pulls, output)
	}
	if readIssuePlan(t, out).Digest == "" || !strings.Contains(string(report), "nothing written") || len(claim) == 0 {
		t.Errorf("the issue plan did not survive: %s\n%s", report, claim)
	}
}

func TestIssueFactsRefuseAReleaseThatIsNotPublishedAtItsTag(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := mustRelease(t, "0.2.12-rc.1")
	merge := f.merge(f.notesCommit(r, nil))
	git(t, f.dir, "tag", r.Tag, merge)
	tag, release := "GH_TAG="+merge, "GH_RELEASE="+r.Tag+" false"
	for name, tc := range map[string]struct {
		env     []string
		args    []string
		wantErr string
	}{
		"no tag":            {[]string{tag, release}, []string{"0.2.12-rc.2", "published"}, "publish the release first"},
		"tag moved":         {[]string{"GH_TAG=" + f.cutoff, release}, []string{r.Version, "published"}, "not what this checkout has"},
		"no release":        {[]string{tag}, []string{r.Version, "published"}, "has no published release"},
		"draft release":     {[]string{tag, "GH_RELEASE=" + r.Tag + " true"}, []string{r.Version, "published"}, "has no published release"},
		"another commit":    {[]string{tag, release}, []string{r.Version, "published", f.cutoff}, "not " + f.cutoff},
		"planned elsewhere": {nil, []string{r.Version, "planned", f.cutoff}, "not " + f.cutoff},
		"planned nowhere":   {nil, []string{"0.2.12-rc.2", "planned"}, "needs its commit"},
		"bad version":       {nil, []string{"0.2.12;id", "planned", merge}, "unexpected version"},
		"bad mode":          {nil, []string{r.Version, "apply", merge}, "unexpected mode"},
		"bad commit":        {nil, []string{r.Version, "planned", "main"}, "unexpected commit"},
		"bad lease":         {nil, []string{r.Version, "planned", merge, "$(id)"}, "unexpected lease"},
	} {
		if _, output, err := runIssueFacts(t, f, tc.env, tc.args...); err == nil || !strings.Contains(output, tc.wantErr) {
			t.Errorf("%s: %v\n%s\nwant %q", name, err, output, tc.wantErr)
		}
	}
}
