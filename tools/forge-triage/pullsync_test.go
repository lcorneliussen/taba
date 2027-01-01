package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type pullFixture struct {
	s       *Snapshot
	repo    string
	commits map[string]string
	w       *fakePulls
}

func newPullFixture(t *testing.T) *pullFixture {
	t.Helper()
	repo, commits := fixtureRepo(t)
	git := Git{Dir: repo}
	stacked, err := git.run("commit-tree", "-p", commits["@c8"], "-m", "stacked", commits["@c8"]+"^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	commits["@stack"] = strings.TrimSpace(stacked)
	commits["@policy"] = commitFiles(t, repo, commits["@c8"], toolingAllowlist, "tools/**\n.github/workflows/**\ndocs/development.md\n")
	for _, ref := range []string{"refs/heads/main", "refs/remotes/origin/main"} {
		if _, err := git.run("update-ref", ref, commits["@policy"]); err != nil {
			t.Fatal(err)
		}
	}
	commits["@tool-merged"] = commitFiles(t, repo, commits["@c6"], "tools/x/main.go", "package main\n")
	commits["@tool-open"] = commitFiles(t, repo, commits["@policy"], ".github/workflows/x.yml", "on: push\n")
	tags, err := git.Tags()
	if err != nil {
		t.Fatal(err)
	}
	s := &Snapshot{Schema: SnapshotSchema, Repo: "example/widget", ObservedAt: fixedNow(), Tags: tags, Milestones: []Milestone{
		{Number: 2, Title: "0.2.0", State: "closed"}, {Number: 3, Title: "0.3.0", State: "open"}, {Number: 4, Title: "0.4.0", State: "open"},
	}}
	f := &pullFixture{s: s, repo: repo, commits: commits}
	f.w = &fakePulls{f: f, bodies: map[int]string{}, comments: map[int][]Comment{}}
	f.issue(10, "0.3.0")
	f.issue(11, "0.4.0")
	f.issue(12, "")
	f.issue(13, "", labelInternalTooling)
	f.issue(14, "0.2.0")

	f.merged(101, "@c5", "", "main")
	f.merged(102, "@c6", "0.3.0", "main")
	f.merged(103, "@c7", "0.3.0", "main")
	f.merged(104, "@c8", "", "main")
	f.merged(105, "@stack", "", "stack-base")
	f.merged(106, "@c7", "", "stack-base")
	f.merged(107, "@c1", "", "main")
	f.merged(108, "@c7", "0.3.0", "main", labelInternalTooling, "status:in-progress")
	f.merged(109, "@c7", "", "main").ClosingIssues = []int{13}
	f.pull(109).Head = commits["@tool-merged"]
	f.merged(110, strings.Repeat("0", 39)+"1", "", "main")

	f.open(201, "", "Refs #10")
	f.open(202, "", "Closes #10 and #11")
	f.open(203, "", "No issue here.")
	f.open(204, "0.3.0", "Refs #11").Draft = true
	f.open(205, "0.4.0", "Refs #12")
	f.open(206, "", "Refs #14")
	f.open(207, "", "Refs #13, #10")
	f.open(208, "0.3.0", "Refs #10", "planning:human")
	f.open(209, "0.3.0", "Refs #13").Head = commits["@tool-open"]
	f.open(210, "0.4.0", "Refs #10").State = "closed"
	return f
}

func (f *pullFixture) issue(n int, milestone string, labels ...string) {
	f.s.Issues = append(f.s.Issues, Issue{Number: n, State: "open", Milestone: milestone, Labels: append([]string{}, labels...)})
}

func (f *pullFixture) merged(n int, commit, milestone, base string, labels ...string) *Pull {
	if sha, ok := f.commits[commit]; ok {
		commit = sha
	}
	f.s.Pulls = append(f.s.Pulls, Pull{Number: n, State: "merged", HeadRef: "topic", BaseRef: base, MergeCommit: commit, MergedAt: dayp(1), Milestone: milestone, Labels: append([]string{}, labels...)})
	return &f.s.Pulls[len(f.s.Pulls)-1]
}

func (f *pullFixture) open(n int, milestone, body string, labels ...string) *Pull {
	f.w.bodies[n] = body
	f.s.Pulls = append(f.s.Pulls, Pull{Number: n, State: "open", HeadRef: "topic", BaseRef: "main", References: References(body, f.s.Repo), Mentions: Mentions("", body, f.s.Repo), Milestone: milestone, Labels: append([]string{}, labels...)})
	return &f.s.Pulls[len(f.s.Pulls)-1]
}

func (f *pullFixture) pull(n int) *Pull {
	i := slices.IndexFunc(f.s.Pulls, func(p Pull) bool { return p.Number == n })
	if i < 0 {
		return nil
	}
	return &f.s.Pulls[i]
}

func (f *pullFixture) plan(t *testing.T, scope string) *PullSync {
	t.Helper()
	y, err := f.tryPlan(scope)
	if err != nil {
		t.Fatal(err)
	}
	return y
}

func (f *pullFixture) tryPlan(scope string) (*PullSync, error) {
	git := Git{Dir: f.repo}
	m, err := BuildReleaseMap(f.s, nil, git)
	if err != nil {
		return nil, err
	}
	return PlanPullSync(f.s, m, git, PullOptions{Scope: scope, Main: "main", Tags: "test"})
}

func (f *pullFixture) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	fresh := func(repo, gitDir string) (*Snapshot, string, error) {
		if repo != f.s.Repo || gitDir != f.repo {
			t.Errorf("fresh snapshot of %s in %s", repo, gitDir)
		}
		return f.s, "checked against the forge", nil
	}
	err := runEnv(append([]string{"pr-sync", "-git", f.repo, "-main", "main", "-repo", f.s.Repo}, args...), &out, env{api: refuseNetwork{t}, now: fixedNow, pulls: f.w, fresh: fresh})
	return out.String(), err
}

func (f *pullFixture) snapshotFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := writeJSON(nil, path, f.s); err != nil {
		t.Fatal(err)
	}
	return path
}

type fakePulls struct {
	f        *pullFixture
	bodies   map[int]string
	comments map[int][]Comment
	calls    []string
	fail     string
}

func (w *fakePulls) do(format string, args ...any) error {
	call := fmt.Sprintf(format, args...)
	if call == w.fail {
		return fmt.Errorf("refused")
	}
	w.calls = append(w.calls, call)
	return nil
}

func (w *fakePulls) IssueState(n int) (*Issue, error) {
	p := w.f.pull(n)
	if p == nil {
		i := *w.f.s.Issue(n)
		return &i, nil
	}
	state := "closed"
	if p.State == "open" {
		state = "open"
	}
	return &Issue{Number: n, State: state, Milestone: p.Milestone, Labels: slices.Clone(p.Labels), Body: w.bodies[n], Comments: w.comments[n]}, nil
}

func (w *fakePulls) PullLinks(n int) (*PullLinks, error) {
	p := w.f.pull(n)
	return &PullLinks{Closing: p.ClosingIssues, Mentions: Mentions(p.Title, w.bodies[n], w.f.s.Repo), Head: p.Head, BaseRef: p.BaseRef}, nil
}

func commitFiles(t *testing.T, dir, parent string, files ...string) string {
	t.Helper()
	index := filepath.Join(t.TempDir(), "index")
	git := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index, "GIT_AUTHOR_DATE=2026-01-20T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-20T00:00:00Z")
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v", strings.Join(args, " "), err)
		}
		return strings.TrimSpace(string(out))
	}
	git("", "read-tree", parent)
	for i := 0; i < len(files); i += 2 {
		blob := git(files[i+1], "hash-object", "-w", "--stdin")
		git("", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+files[i])
	}
	return git("", "commit-tree", "-p", parent, "-m", "change", git("", "write-tree"))
}

func (w *fakePulls) AddLabel(n int, label string) error {
	if err := w.do("label #%d %s", n, label); err != nil {
		return err
	}
	p := w.f.pull(n)
	p.Labels = append(p.Labels, label)
	return nil
}

func (w *fakePulls) RemoveLabel(n int, label string) error {
	if err := w.do("unlabel #%d %s", n, label); err != nil {
		return err
	}
	p := w.f.pull(n)
	p.Labels = append([]string{}, without(p.Labels, label)...)
	return nil
}

func (w *fakePulls) SetIssueMilestone(n, milestone int) error {
	if err := w.do("milestone #%d %d", n, milestone); err != nil {
		return err
	}
	for _, m := range w.f.s.Milestones {
		if m.Number == milestone {
			w.f.pull(n).Milestone = m.Title
			return nil
		}
	}
	return fmt.Errorf("no milestone %d", milestone)
}

func (w *fakePulls) ClearIssueMilestone(n int) error {
	if err := w.do("clear #%d", n); err != nil {
		return err
	}
	w.f.pull(n).Milestone = ""
	return nil
}

func TestPullSyncExpectations(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	y := f.plan(t, "all")
	changes := map[int]string{}
	for _, c := range y.Changes {
		var ops []string
		for _, a := range c.Actions {
			ops = append(ops, strings.TrimSpace(a.Op+" "+a.Value))
		}
		changes[c.Pull] = strings.Join(ops, ", ")
	}
	wantChanges := map[int]string{
		101: "set-milestone 0.2.0",
		102: "set-milestone 0.2.0",
		104: "set-milestone 0.3.0",
		106: "set-milestone 0.3.0",
		108: "clear-milestone, remove-label status:in-progress",
		109: "add-label internal-tooling",
		201: "set-milestone 0.3.0",
		204: "set-milestone 0.4.0",
		205: "clear-milestone",
		208: "remove-label planning:human",
		209: "add-label internal-tooling, clear-milestone",
	}
	if !reflect.DeepEqual(changes, wantChanges) {
		t.Errorf("changes:\n got %v\nwant %v", changes, wantChanges)
	}
	undecided := map[int]string{}
	for _, fd := range y.Findings {
		merged := f.pull(fd.Pull).State == "merged"
		if fd.Check == "pull-undecided" {
			undecided[fd.Pull] = fd.Message
		} else if (fd.Severity == Error) != merged {
			t.Errorf("PR #%d: severity %s, merged %v", fd.Pull, fd.Severity, merged)
		}
		if fd.Expected == "" || fd.Actual == "" || fd.Fix == "" || fd.Message == "" {
			t.Errorf("incomplete finding %+v", fd)
		}
	}
	for n, want := range map[int]string{
		110: "absent from the checkout",
		202: "different releases: #10 (0.3.0), #11 (0.4.0)",
		203: "closes or references no issue",
		206: "0.2.0, which is closed",
		207: "different releases: #10 (0.3.0), #13 (internal-tooling)",
	} {
		if !strings.Contains(undecided[n], want) {
			t.Errorf("PR #%d: undecided %q, want %q", n, undecided[n], want)
		}
		delete(undecided, n)
	}
	if len(undecided) != 0 {
		t.Errorf("also undecided: %v", undecided)
	}
	skipped := map[int]string{}
	for _, n := range y.Skipped {
		skipped[n.Pull] = n.Reason
	}
	if len(skipped) != 2 || !strings.Contains(skipped[105], "not on main yet") || !strings.Contains(skipped[107], "v0.1.0, which has no milestone") {
		t.Errorf("skipped: %v", skipped)
	}
	if y.Checked != 19 {
		t.Errorf("checked %d pull requests, want the 19 open and merged ones", y.Checked)
	}
}

func TestPullSyncScopes(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	for scope, want := range map[string][]int{
		"v0.2.0-rc.2": {101},
		"v0.2.0":      {101, 102},
		"v0.3.0-rc.1": {106, 108, 109},
		"open":        {201, 204, 205, 208, 209},
		"merged":      {101, 102, 104, 106, 108, 109},
		"204,101,204": {101, 204},
		"210":         nil,
	} {
		y := f.plan(t, scope)
		var got []int
		for _, c := range y.Changes {
			got = append(got, c.Pull)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: changes %v, want %v", scope, got, want)
		}
	}
	if a, b := f.plan(t, "204,101"), f.plan(t, "101,204,101"); a.Digest != b.Digest {
		t.Error("the order of the numbers changes the digest")
	}
	if a, b := f.plan(t, "all"), f.plan(t, "merged"); a.Digest == b.Digest {
		t.Error("two scopes share a digest")
	}
	for scope, want := range map[string]string{
		"": "use all, open", "v0.9.0": "not a published release tag", "10": "#10 is not a pull request", "999": "not a pull request", "0": "use all", "1;id": "use all", "nightly": "use all",
	} {
		if _, err := f.tryPlan(scope); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("scope %q: %v, want %q", scope, err, want)
		}
	}
}

func TestPullSyncBuildingVersion(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	building := func() string {
		m, err := BuildReleaseMap(f.s, nil, Git{Dir: f.repo})
		if err != nil {
			t.Fatal(err)
		}
		return BuildingVersion(f.s, m)
	}
	if got := building(); got != "0.3.0" {
		t.Errorf("after an rc of 0.3.0 main builds %q", got)
	}
	if _, err := (Git{Dir: f.repo}).run("tag", "v0.3.0", f.commits["@c7"]); err != nil {
		t.Fatal(err)
	}
	f.s.Tags, _ = Git{Dir: f.repo}.Tags()
	if got := building(); got != "0.4.0" {
		t.Errorf("after the stable 0.3.0 main builds %q", got)
	}
	f.s.Milestones = f.s.Milestones[:2]
	y := f.plan(t, "104")
	if len(y.Changes) != 0 || len(y.Findings) != 1 || !strings.Contains(y.Findings[0].Message, "no later version milestone is open") {
		t.Errorf("without a next milestone: %+v", y)
	}
}

func TestPullSyncUsesTheIssueOfTheBranch(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	f.open(221, "", "No issue here.").HeadRef = "10-branch-only"
	f.open(222, "", "Refs #11").HeadRef = "issue-10-other"
	f.open(223, "", "No issue here.").HeadRef = "999-unknown"
	f.merged(121, "@c7", "0.3.0", "main").HeadRef = "13-tooling"
	f.pull(121).Head = f.commits["@tool-merged"]
	y := f.plan(t, "121,221,222,223")
	got := map[int]string{}
	for _, c := range y.Changes {
		for _, a := range c.Actions {
			got[c.Pull] += a.Op + " " + a.Value + ";"
		}
	}
	if want := map[int]string{121: "add-label internal-tooling;clear-milestone ;", 221: "set-milestone 0.3.0;"}; !reflect.DeepEqual(got, want) {
		t.Errorf("changes %v, want %v", got, want)
	}
	undecided := map[int]string{}
	for _, fd := range y.Findings {
		if fd.Check == "pull-undecided" {
			undecided[fd.Pull] = fd.Message
		}
	}
	if len(undecided) != 2 || !strings.Contains(undecided[222], "#10 (0.3.0), #11 (0.4.0)") || !strings.Contains(undecided[223], "no issue") {
		t.Errorf("undecided %v", undecided)
	}
}

func TestPullSyncNeverCreatesAMilestone(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	f.s.Milestones = f.s.Milestones[:1]
	f.pull(103).Milestone = "0.2.0"
	y := f.plan(t, "103,104")
	if len(y.Changes) != 0 || len(y.Findings) != 2 {
		t.Fatalf("plan = %+v", y)
	}
	for _, fd := range y.Findings {
		if fd.Check != "pull-undecided" || !strings.Contains(fd.Message, "milestone 0.3.0 does not exist") {
			t.Errorf("finding %+v", fd)
		}
	}
}

func TestPullSyncApplyTwiceAndReplay(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	first := f.plan(t, "all")
	n, err := ApplyPullSync(first, f.w, fixedNow(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"milestone #101 2", "milestone #102 2", "milestone #104 3", "milestone #106 3",
		"clear #108", "unlabel #108 status:in-progress", "label #109 internal-tooling",
		"milestone #201 3", "milestone #204 4", "clear #205", "unlabel #208 planning:human",
		"label #209 internal-tooling", "clear #209",
	}
	if n != len(want) || !slices.Equal(f.w.calls, want) {
		t.Fatalf("first apply: %d writes\n%s", n, strings.Join(f.w.calls, "\n"))
	}
	f.w.calls = nil
	second := f.plan(t, "all")
	if len(second.Changes) != 0 {
		t.Errorf("the second plan still changes %+v", second.Changes)
	}
	if n, err := ApplyPullSync(first, f.w, fixedNow(), nil); err != nil || n != 0 || len(f.w.calls) != 0 {
		t.Errorf("replaying the first plan wrote %d: %v (%v)", n, f.w.calls, err)
	}
}

func TestPullSyncResumesAfterAFailedWrite(t *testing.T) {
	t.Parallel()
	for _, failing := range []string{"milestone #101 2", "clear #108", "unlabel #108 status:in-progress", "label #209 internal-tooling", "clear #209"} {
		t.Run(failing, func(t *testing.T) {
			t.Parallel()
			f := newPullFixture(t)
			f.w.fail = failing
			y := f.plan(t, "all")
			n, err := ApplyPullSync(y, f.w, fixedNow(), nil)
			if err == nil || n == 0 {
				t.Fatalf("%d writes, err %v; want the failure reported and the other pull requests written", n, err)
			}
			f.w.fail = ""
			if _, err := ApplyPullSync(f.plan(t, "all"), f.w, fixedNow(), nil); err != nil {
				t.Fatal(err)
			}
			if rest := f.plan(t, "all"); len(rest.Changes) != 0 {
				t.Errorf("after the retry: %+v", rest.Changes)
			}
			seen := map[string]bool{}
			for _, c := range f.w.calls {
				if seen[c] {
					t.Errorf("%s written twice", c)
				}
				seen[c] = true
			}
		})
	}
}

func TestPullSyncLeavesWhatChangedSinceThePlan(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pull   int
		change func(*pullFixture)
		want   string
	}{
		"merged meanwhile":    {201, func(f *pullFixture) { f.pull(201).State = "merged" }, "state closed, planned from open"},
		"other milestone":     {101, func(f *pullFixture) { f.pull(101).Milestone = "0.4.0" }, "milestone 0.4.0, planned from none"},
		"tooling label added": {201, func(f *pullFixture) { f.pull(201).Labels = []string{labelInternalTooling} }, "label internal-tooling was added"},
		"tooling removed":     {108, func(f *pullFixture) { f.pull(108).Labels = []string{"status:in-progress"} }, "label internal-tooling was removed"},
		"body edited":         {201, func(f *pullFixture) { f.w.bodies[201] = "Refs #11" }, "the issues its body references changed"},
		"closing link added":  {201, func(f *pullFixture) { f.pull(201).ClosingIssues = []int{11} }, "the issues it closes changed"},
		"closing link gone":   {109, func(f *pullFixture) { f.pull(109).ClosingIssues = nil }, "the issues it closes changed"},
		"head moved":          {209, func(f *pullFixture) { f.pull(209).Head = f.commits["@c8"] }, "its head commit changed"},
		"retargeted":          {209, func(f *pullFixture) { f.pull(209).BaseRef = "stack-base" }, "its base branch changed"},
		"mention added":       {209, func(f *pullFixture) { f.w.bodies[209] = "Refs #13\n\nSee #10." }, "the issues its title or body mention changed"},
		"issue moved":         {201, func(f *pullFixture) { f.s.Issue(10).Milestone = "0.4.0" }, "label of its issue #10 changed"},
		"issue relabelled":    {109, func(f *pullFixture) { f.s.Issue(13).Labels = nil }, "label of its issue #13 changed"},
		"claimed": {201, func(f *pullFixture) {
			f.w.comments[201] = []Comment{{Author: "github-actions[bot]", Body: "Claim: session-77. <!-- work-claim:v1 actor=5 revision=77 --> State: claimed. Expires: 2026-01-25T04:00:00Z"}}
		}, "active claim lease session-77"},
		"expired claim": {201, func(f *pullFixture) {
			f.w.comments[201] = []Comment{{Author: "github-actions[bot]", Body: "Claim: session-77. <!-- work-claim:v1 actor=5 revision=77 --> State: claimed. Expires: 2026-01-24T04:00:00Z"}}
		}, "expired claim lease session-77"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPullFixture(t)
			y := f.plan(t, fmt.Sprint(tc.pull))
			tc.change(f)
			n, err := ApplyPullSync(y, f.w, fixedNow(), nil)
			if n != 0 || len(f.w.calls) != 0 || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%d writes %v, err %v, want %q", n, f.w.calls, err, tc.want)
			}
			if y.Changes[0].Actions[0].Result == "" {
				t.Error("the report does not say why nothing was written")
			}
		})
	}
	f := newPullFixture(t)
	f.w.comments[201] = []Comment{{Author: "github-actions[bot]", Body: "Edit: session-77. <!-- work-claim:v1 actor=5 revision=77 --> State: claimed. Expires: 2026-01-25T04:00:00Z"}}
	if n, err := ApplyPullSync(f.plan(t, "201"), f.w, fixedNow(), map[string]bool{"77": true}); err != nil || n != 1 {
		t.Errorf("under the caller's own lease: %d, %v", n, err)
	}
}

func TestPullSyncCommand(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	path := f.snapshotFile(t)
	out, err := f.run(t, "-snapshot", path)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "pr-sync.md", out)
	if again, err := f.run(t, "-snapshot", path); err != nil || again != out {
		t.Errorf("a second dry run differs (%v)", err)
	}
	out, err = f.run(t, "-json", "-scope", "merged")
	if err != nil {
		t.Fatal(err)
	}
	var dry PullSync
	if err := json.Unmarshal([]byte(out), &dry); err != nil {
		t.Fatal(err)
	}
	if dry.Mode != "dry run: nothing written" || dry.Tags != "checked against the forge" || len(dry.Changes) != 6 || len(f.w.calls) != 0 {
		t.Fatalf("dry run %+v wrote %v", dry, f.w.calls)
	}
	all := f.plan(t, "all")
	rules := map[string]string{}
	for _, c := range Checks {
		rules[c.ID] = c.Rule
	}
	seen := map[string]bool{}
	for _, fd := range all.Findings {
		seen[fd.Check] = true
		if fd.Rule == "" || fd.Rule != rules[fd.Check] || fd.Pull == 0 || fd.Expected == "" || fd.Actual == "" || fd.Fix == "" {
			t.Errorf("incomplete finding %+v", fd)
		}
	}
	if len(seen) != 3 {
		t.Errorf("checks seen: %v", seen)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-apply", "-expect", dry.Digest, "-snapshot", path}, "leave out -snapshot"},
		{[]string{"-apply", "-scope", "merged"}, "needs -expect"},
		{[]string{"-apply", "-scope", "merged", "-expect", strings.Repeat("0", 64)}, "review a new dry run"},
		{[]string{"-apply", "-scope", "all", "-expect", dry.Digest}, "review a new dry run"},
		{[]string{"-scope", "merged", "-expect", strings.Repeat("0", 64)}, "review a new dry run"},
		{[]string{"merged"}, "usage: forge-triage pr-sync"},
	} {
		if _, err := f.run(t, tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) || len(f.w.calls) != 0 {
			t.Errorf("%v: %v, wrote %v, want %q", tc.args, err, f.w.calls, tc.want)
		}
	}
	out, err = f.run(t, "-apply", "-scope", "merged", "-expect", dry.Digest)
	if err != nil || len(f.w.calls) != 7 || !strings.Contains(out, "applied: 7 write(s)") {
		t.Fatalf("apply wrote %v: %v\n%s", f.w.calls, err, out)
	}
	f.w.calls = nil
	out, err = f.run(t, "-apply", "-scope", "merged", "-expect", dry.Digest)
	if err != nil || len(f.w.calls) != 0 || !strings.Contains(out, "applied: 0 write(s)") {
		t.Errorf("the second apply wrote %v: %v", f.w.calls, err)
	}
}

func TestPullMetadataIsRequired(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	f.pull(101).Labels = nil
	path := f.snapshotFile(t)
	if _, err := f.run(t, "-snapshot", path); err == nil || !strings.Contains(err.Error(), "take a new snapshot") {
		t.Errorf("pr-sync on an older snapshot: %v", err)
	}
	var out bytes.Buffer
	err := runEnv([]string{"lint", "-snapshot", path, "-git", f.repo, "-notes", t.TempDir(), "-main", "main"}, &out, env{api: refuseNetwork{t}, now: fixedNow})
	if err == nil || !strings.Contains(err.Error(), "take a new snapshot") {
		t.Errorf("lint on an older snapshot: %v", err)
	}
}

func TestLintReportsPullRequests(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	path := f.snapshotFile(t)
	config := filepath.Join(t.TempDir(), "lint.json")
	if err := os.WriteFile(config, []byte(`{"exclusions":[{"pull":102,"date":"2026-01-20","reason":"decided by hand"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	lint := func(args ...string) *LintResult {
		t.Helper()
		var out bytes.Buffer
		err := runEnv(append([]string{"lint", "-json", "-snapshot", path, "-git", f.repo, "-notes", t.TempDir(), "-main", "main", "-config", config}, args...), &out, env{api: refuseNetwork{t}, now: fixedNow, pulls: f.w})
		if err == nil || !strings.Contains(err.Error(), "error(s)") {
			t.Fatalf("lint: %v", err)
		}
		var r LintResult
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return &r
	}
	r := lint()
	got := map[int]Finding{}
	for _, fd := range r.Findings {
		if fd.Pull != 0 {
			got[fd.Pull] = fd
		}
	}
	if fd := got[101]; fd.Check != "pull-milestone" || fd.Rule != "13" || fd.Severity != Error || fd.Expected != "0.2.0" || fd.Actual != "none" || fd.Subject() != "PR #101" {
		t.Errorf("PR #101: %+v", fd)
	}
	if fd := got[201]; fd.Severity != Warning || fd.Expected != "0.3.0" {
		t.Errorf("PR #201: %+v", fd)
	}
	if _, ok := got[102]; ok || r.Excluded["exclusion PR #102 (2026-01-20): decided by hand"] != 1 {
		t.Errorf("PR #102 is not counted as excluded: %v", r.Excluded)
	}
	if len(f.w.calls) != 0 {
		t.Errorf("lint wrote %v", f.w.calls)
	}
	if err := os.WriteFile(config, []byte(`{"history_cutoff":{"date":"2026-04-01","version":"0.2.0","reason":"before"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, m, err := load(path, f.repo, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadLintConfig(config, true)
	if err != nil {
		t.Fatal(err)
	}
	y, err := PlanPullSync(s, m, Git{Dir: f.repo}, PullOptions{Scope: "all", Main: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range Lint(s, m, y, cfg).Findings {
		if fd.Pull != 0 && f.pull(fd.Pull).State == "merged" {
			t.Errorf("merged before the cutoff, but reported: %+v", fd)
		}
	}
}

func TestReferences(t *testing.T) {
	for body, want := range map[string][]int{
		"Refs #5":                                                                {5},
		"refs: #5, #6 and #7":                                                    {5, 6, 7},
		"Closes #5. Closes #6.":                                                  {5, 6},
		"Summary.\r\n\r\n- Fixes #5 (part 1)":                                    {5},
		"Part of #8 and #9. Uses code from #10.":                                 {8, 9},
		"**Refs #5**":                                                            {5},
		"Implements #5. Stacked on #6":                                           {5},
		"Refs example/widget#5":                                                  {5},
		"Refs https://github.com/example/widget/issues/5":                        {5},
		"Refs [#9](https://github.com/example/widget/issues/5)":                  {5},
		"Refs other/widget#5":                                                    nil,
		"Refs [#5](https://github.com/other/widget/issues/5)":                    nil,
		"Refs https://github.com/example/widget/pull/5":                          nil,
		"This is mentioned in #5 and the slice is part of #6":                    nil,
		"<!-- Refs #5 -->\n```\nRefs #6\n```\n> Refs #7\nand `Refs #8`":          nil,
		"<!-- Refs #5":                                                           nil,
		"Handles `<!--` and ``` in text.\n\nRefs #5":                             {5},
		"Handles `` `<!--` ``.\nRefs #5":                                         {5},
		"````\n```\nRefs #6\n```\nRefs #7\n````\nRefs #5":                        {5},
		"```\n<!--\n```\nRefs #5":                                                {5},
		"Text `code` Refs #5":                                                    nil,
		"- ```sh\n  cmd\n  ```\n\nRefs #5":                                       {5},
		"1. ```\n   Refs #6\n   ```\n2. Refs #5":                                 {5},
		"- * ~~~\n    Refs #6\n    ~~~\n\nRefs #5":                               {5},
		"```make check``` passes\n\nRefs #5":                                     {5},
		"- ```make check``` passes\n- Refs #5":                                   {5},
		"`````\n````\nRefs #6\n`````\nRefs #5":                                   {5},
		"> ```\n> Refs #6\n\nRefs #5":                                            {5},
		"Example:\n\n    Refs #6\n\nRefs #5":                                     {5},
		"<details>\nRefs #5\n<!-- Refs #6 -->\n</details>":                       {5},
		"<pre>\nRefs #6\n</pre>\n\nRefs #5":                                      {5},
		"Refs <https://github.com/example/widget/issues/5>":                      {5},
		"Refs [the issue][i]\n\n[i]: https://github.com/example/widget/issues/5": {5},
		"See ![Refs #6](x.png)\n<!-- Refs #7 -->":                                nil,
		"Refs #0":                       nil,
		"Prefs #5":                      nil,
		"Refs #99999999999999999999999": nil,
	} {
		if got := References(body, "example/widget"); !slices.Equal(got, want) {
			t.Errorf("References(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestGhWriterPullRequestCalls(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+log+"\ncase \"$*\" in *graphql*) echo '{\"data\":{\"repository\":{\"nameWithOwner\":\"example/widget\",\"pullRequest\":{\"title\":\"3: Tidy\",\"body\":\"See other/widget#5.\",\"headRefOid\":\"abc\",\"baseRefName\":\"main\",\"closingIssuesReferences\":{\"nodes\":[{\"number\":9,\"repository\":{\"nameWithOwner\":\"example/widget\"}},{\"number\":5,\"repository\":{\"nameWithOwner\":\"other/widget\"}},{\"number\":4,\"repository\":{\"nameWithOwner\":\"example/widget\"}}]}}}}}' ;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := (ghWriter{repo: "example/widget"}).ClearIssueMilestone(7); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	links, err := ghWriter{repo: "example/widget"}.PullLinks(7)
	if err != nil || !reflect.DeepEqual(*links, PullLinks{Closing: []int{4, 9}, Mentions: []int{3}, Head: "abc", BaseRef: "main"}) {
		t.Errorf("PullLinks = %+v, %v", links, err)
	}
	if string(data) != "api -X PATCH repos/example/widget/issues/7 -F milestone=null\n" {
		t.Errorf("gh was called with %q", data)
	}
}

func TestPullSyncToolingLabelFollowsThePathCheck(t *testing.T) {
	t.Parallel()
	f := newPullFixture(t)
	head := func(files ...string) string { return commitFiles(t, f.repo, f.commits["@policy"], files...) }
	f.open(231, "", "Refs #13").Head = head("docs/guide.md", "x\n", "tools/x.go", "package x\n")
	f.open(232, "", "Refs #13").Head = head(toolingAllowlist, "**/**\n")
	f.open(233, "", "Refs #13")
	f.open(234, "", "Refs #13").Head = strings.Repeat("0", 39) + "1"
	f.open(235, "", "Refs #13\n\nUnlike #10, this only touches tools.").Head = head("tools/x.go", "package x\n")
	f.open(236, "", "Refs #13, and see #999.").Head = head("tools/x.go", "package x\n")
	f.open(237, "", "Refs #13").Head = head("tools/x.go", "package x\n", "docs/development.md", "x\n")
	f.merged(131, "@c7", "", "main").ClosingIssues = []int{13}
	f.pull(131).Head = commitFiles(t, f.repo, f.commits["@c6"], "README.md", "x\n")
	y := f.plan(t, "109,131,209,231,232,233,234,235,236,237")
	changes := map[int]*PullChange{}
	for i, c := range y.Changes {
		changes[c.Pull] = &y.Changes[i]
	}
	undecided := map[int]Finding{}
	for _, fd := range y.Findings {
		if fd.Check == "pull-undecided" {
			undecided[fd.Pull] = fd
		}
	}
	for n, want := range map[int]string{
		131: "1 of its 1 changed path(s) are outside the tooling allowlist of main: `README.md`",
		231: "1 of its 2 changed path(s) are outside the tooling allowlist of main: `docs/guide.md`",
		232: "outside the tooling allowlist of main: `tools/ci/internal-tooling-paths.txt`",
		233: "does not record its head commit",
		234: "the head commit is not in the checkout",
		235: "also mentions #10, which is not internal-tooling",
		236: "mentions #999, which the snapshot does not hold",
	} {
		fd := undecided[n]
		if !strings.Contains(fd.Message, "every issue it closes or references is internal-tooling: #13") || !strings.Contains(fd.Message, want) || fd.Fix == "" {
			t.Errorf("PR #%d: %+v, want %q", n, fd, want)
		}
		if changes[n] != nil {
			t.Errorf("PR #%d: planned %+v", n, changes[n].Actions)
		}
	}
	for _, n := range []int{109, 209, 237} {
		c := changes[n]
		if c == nil || c.Actions[0] != (PullAction{Op: OpAddLabel, Value: labelInternalTooling}) {
			t.Fatalf("PR #%d: %+v", n, c)
		}
		if tc := c.Tooling; tc == nil || tc.Head != f.pull(n).Head || tc.Base == "" || tc.Allowlist == "" || tc.Changed == 0 || tc.BaseRef != f.pull(n).BaseRef {
			t.Errorf("PR #%d: tooling check %+v", n, c.Tooling)
		}
	}
	if len(undecided) != 7 {
		t.Errorf("undecided: %v", undecided)
	}

	before := f.plan(t, "209")
	wider := commitFiles(t, f.repo, f.commits["@policy"], toolingAllowlist, "tools/**\n.github/workflows/**\ndocs/**\n")
	narrower := commitFiles(t, f.repo, f.commits["@policy"], toolingAllowlist, "tools/**\n")
	for _, tc := range []struct{ policy, want string }{
		{wider, ""},
		{narrower, "outside the tooling allowlist of main: `.github/workflows/x.yml`"},
		{commitFiles(t, f.repo, f.commits["@policy"], toolingAllowlist, "tools/*\n"), "has an invalid line"},
	} {
		if _, err := (Git{Dir: f.repo}).run("update-ref", "refs/heads/main", tc.policy); err != nil {
			t.Fatal(err)
		}
		y := f.plan(t, "209")
		switch {
		case tc.want == "" && (len(y.Changes) != 1 || y.Digest == before.Digest):
			t.Errorf("a changed allowlist that still allows the PR: %+v, same digest %v", y.Changes, y.Digest == before.Digest)
		case tc.want != "" && (len(y.Findings) == 0 || !strings.Contains(y.Findings[0].Message, tc.want) || slices.ContainsFunc(y.Changes, func(c PullChange) bool { return c.Tooling != nil })):
			t.Errorf("policy %s: %+v %+v, want %q", tc.policy, y.Changes, y.Findings, tc.want)
		}
	}
}

func TestMentions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		title, body string
		want        []int
	}{
		{"12: Tidy", "", []int{12}},
		{"Tidy #3 and example/WIDGET#4", "other/widget#5 and gh-6, https://github.com/example/widget/issues/7", []int{3, 4, 6, 7}},
		{"", "> quoted #8\n\n```\n#9\n```\n<!-- #10 -->", []int{8, 9, 10}},
		{"", "&#35;11 and https://github.com/example/widget/pull/12#issuecomment-1", []int{11, 12, 35}},
		{"", "https://github.com/other/widget/issues/13 and step 14", nil},
	} {
		if got := Mentions(tc.title, tc.body, "example/widget"); !slices.Equal(got, tc.want) {
			t.Errorf("Mentions(%q, %q) = %v, want %v", tc.title, tc.body, got, tc.want)
		}
	}
}

func TestToolingAllowlist(t *testing.T) {
	t.Parallel()
	allowed, err := parseAllowlist("tools/**\r\ndocs/development.md\r\n")
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"tools/x.go": true, "tools/a/b.go": true, "docs/development.md": true,
		"toolsx/a.go": false, "tools": false, "docs/development.md.bak": false, "docs/other.md": false, toolingAllowlist: false,
	} {
		if allowed(path) != want {
			t.Errorf("%s: allowed %v", path, !want)
		}
	}
	for _, bad := range []string{"", "tools/*", " tools/**", "tools//x", "../x", "tools/./x", "\n", "a\n\nb", "[x]"} {
		if _, err := parseAllowlist(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
