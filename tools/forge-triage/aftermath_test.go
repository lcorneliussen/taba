package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func aftermathFixture(t *testing.T) (*Snapshot, string, string) {
	t.Helper()
	repo, commits := fixtureRepoWith(t, map[string][]string{"c8": {"v0.3.0"}})
	path := fixtureSnapshot(t, "forge.json", repo, commits)
	s, err := ReadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	return s, path, repo
}

func planFixture(t *testing.T, s *Snapshot, repo, version string) *Aftermath {
	t.Helper()
	refs, err := ReadNotes(os.DirFS(filepath.Join("testdata", "notes")), s.Repo)
	if err != nil {
		t.Fatal(err)
	}
	m, err := BuildReleaseMap(s, refs, Git{Dir: repo})
	if err != nil {
		t.Fatal(err)
	}
	a, err := PlanAftermath(s, m, version, os.DirFS(filepath.Join("testdata", "docs")))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAftermathDryRunGolden(t *testing.T) {
	s, _, repo := aftermathFixture(t)
	for _, version := range []string{"0.3.0", "0.2.0"} {
		var out bytes.Buffer
		WriteAftermath(&out, planFixture(t, s, repo, version), false)
		golden(t, "aftermath-"+version+".md", out.String())
	}
}

func TestAftermathCommandWritesNothingByDefault(t *testing.T) {
	_, path, repo := aftermathFixture(t)
	w := &fakeForge{}
	var out bytes.Buffer
	err := runEnv([]string{"aftermath", "-snapshot", path, "-git", repo, "-notes", filepath.Join("testdata", "notes"), "v0.3.0"}, &out, env{api: refuseNetwork{t}, now: fixedNow, writer: w})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.calls) != 0 || !strings.Contains(out.String(), "dry run") {
		t.Errorf("dry run wrote %v", w.calls)
	}
	if err := runEnv([]string{"aftermath", "-snapshot", path, "-apply", "0.3.0"}, &out, env{api: refuseNetwork{t}, now: fixedNow, writer: w}); err == nil {
		t.Error("-apply with a stale -snapshot must be refused")
	}
	for v, want := range map[string]string{"0.3.0-rc.1": "stable version", "0.9.0": "not a published tag"} {
		err := runEnv([]string{"aftermath", "-snapshot", path, "-git", repo, "-notes", filepath.Join("testdata", "notes"), v}, &out, env{api: refuseNetwork{t}, now: fixedNow})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("aftermath %s: err %v, want %q", v, err, want)
		}
	}
}

func TestAftermathApplyTwiceIsSafe(t *testing.T) {
	s, _, repo := aftermathFixture(t)
	w := &fakeForge{s: s}
	a := planFixture(t, s, repo, "0.3.0")
	n, err := ApplyAftermath(a, w)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"comment #15", "close #15", "unlabel #15 status:awaiting-release",
		"comment #22", "close #22", "unlabel #22 status:prereleased",
		"close milestone 3 due 2026-01-16",
	}
	if n != len(want) || strings.Join(w.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("first apply: %d writes\n%s", n, strings.Join(w.calls, "\n"))
	}
	w.calls = nil
	n, err = ApplyAftermath(planFixture(t, s, repo, "0.3.0"), w)
	if err != nil || n != 0 || len(w.calls) != 0 {
		t.Fatalf("second apply wrote %d: %v (%v)", n, w.calls, err)
	}
	n, err = ApplyAftermath(a, w)
	if err != nil || n != 0 {
		t.Fatalf("replaying the first plan wrote %d: %v (%v)", n, w.calls, err)
	}
}

func TestAftermathKeepsTheMilestoneOpenAfterAFailedWrite(t *testing.T) {
	s, _, repo := aftermathFixture(t)
	w := &fakeForge{s: s, fail: "close #22"}
	if _, err := ApplyAftermath(planFixture(t, s, repo, "0.3.0"), w); err == nil {
		t.Fatal("want the failed close reported")
	}
	for _, c := range w.calls {
		if strings.HasPrefix(c, "close milestone") {
			t.Errorf("milestone closed although #22 is still open: %v", w.calls)
		}
	}
}

func TestAftermathResumesAfterAFailedWrite(t *testing.T) {
	for _, failing := range []string{"close #15", "unlabel #15 status:awaiting-release"} {
		t.Run(failing, func(t *testing.T) {
			s, _, repo := aftermathFixture(t)
			w := &fakeForge{s: s, fail: failing}
			if _, err := ApplyAftermath(planFixture(t, s, repo, "0.3.0"), w); err == nil {
				t.Fatal("want the failure reported")
			}
			w.fail = ""
			if _, err := ApplyAftermath(planFixture(t, s, repo, "0.3.0"), w); err != nil {
				t.Fatal(err)
			}
			i := s.Issue(15)
			comments := 0
			for _, c := range i.Comments {
				if strings.Contains(c.Body, "release-aftermath:v0.3.0") {
					comments++
				}
			}
			if i.Open() || i.HasLabel(labelAwaitingRelease) || comments != 1 {
				t.Errorf("after the retry: state %s, labels %v, %d delivery comments", i.State, i.Labels, comments)
			}
			if s.Milestone("0.3.0").State != "closed" {
				t.Error("the milestone is not closed after the retry")
			}
		})
	}
}

func TestGhWriterCalls(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\ncase \"$*\" in\n" +
		"*'issues/15 --jq'*) printf '%s' '{\"state\":\"open\",\"state_reason\":\"\",\"labels\":[\"status:awaiting-release\",\"bug\"],\"milestone\":\"0.3.0\",\"body\":\"Issue text\"}' ;;\n" +
		"*comments?per_page=100*) printf '%s\\n' '{\"body\":\"Delivery checkpoint\\n\\nRemaining:\\n- docs\",\"author\":\"example-user\",\"created_at\":\"2026-01-20T00:00:00Z\"}' '{\"body\":\"second\",\"author\":\"github-actions[bot]\",\"author_association\":\"NONE\",\"created_at\":\"2026-01-21T00:00:00Z\"}' ;;\n" +
		"*'issues?milestone=3&state=open'*) printf '8\\n9\\n' ;;\n" +
		"*'milestones/3 --jq'*) printf 'open\\n' ;;\n" +
		"*DELETE*) echo 'HTTP 404: Label does not exist' >&2; exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	w := ghWriter{repo: "example/widget"}
	issue, err := w.IssueState(15)
	if err != nil || !issue.Open() || strings.Join(issue.Labels, ",") != "status:awaiting-release,bug" || len(issue.Comments) != 2 || issue.Comments[1].Body != "second" || !issue.Unfinished() {
		t.Fatalf("IssueState = %+v %v", issue, err)
	}
	if issue.Milestone != "0.3.0" || issue.Body != "Issue text" || issue.Comments[1].Author != "github-actions[bot]" || issue.Comments[1].Role != "NONE" || !issue.Comments[1].CreatedAt.Equal(time.Date(2026, 1, 21, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("IssueState lost the fields the apply guards read: milestone %q, body %q, comment %+v", issue.Milestone, issue.Body, issue.Comments[1])
	}
	if held, err := w.MilestoneOpenIssues(3); err != nil || len(held) != 2 || held[1] != 9 {
		t.Fatalf("MilestoneOpenIssues = %v %v", held, err)
	}
	if open, err := w.MilestoneOpen(3); err != nil || !open {
		t.Fatalf("MilestoneOpen = %v %v", open, err)
	}
	for _, call := range []func() error{
		func() error { return w.Comment(15, "done") },
		func() error { return w.CloseIssue(15) },
		func() error { return w.CloseMilestone(3, time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC)) },
	} {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}
	err = w.RemoveLabel(15, "status:awaiting-release")
	if err == nil || !strings.Contains(err.Error(), "DELETE repos/example/widget/issues/15/labels/status:awaiting-release") || !strings.Contains(err.Error(), "Label does not exist") {
		t.Errorf("RemoveLabel error = %v, want the method, endpoint and gh's stderr", err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"api -X POST repos/example/widget/issues/15/comments -f body=done",
		"api -X PATCH repos/example/widget/issues/15 -f state=closed -f state_reason=completed",
		"author: (.user.login // \"\"), author_association, created_at",
		"api -X PATCH repos/example/widget/milestones/3 -f state=closed -f due_on=2026-01-16T00:00:00Z",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("gh was not called with %q:\n%s", want, data)
		}
	}
}

type fakeForge struct {
	s     *Snapshot
	calls []string
	fail  string
}

func (f *fakeForge) do(call string) error {
	if call == f.fail {
		return fmt.Errorf("refused")
	}
	f.calls = append(f.calls, call)
	return nil
}

func (f *fakeForge) IssueState(n int) (*Issue, error) {
	i := *f.s.Issue(n)
	i.Labels = append([]string(nil), i.Labels...)
	return &i, nil
}

func (f *fakeForge) MilestoneOpenIssues(number int) ([]int, error) {
	var open []int
	for _, m := range f.s.Milestones {
		for _, i := range f.s.Issues {
			if m.Number == number && i.Milestone == m.Title && i.Open() {
				open = append(open, i.Number)
			}
		}
	}
	return open, nil
}

func (f *fakeForge) Comment(n int, body string) error {
	if err := f.do(fmt.Sprintf("comment #%d", n)); err != nil {
		return err
	}
	i := f.s.Issue(n)
	i.Comments = append(i.Comments, Comment{Body: body, CreatedAt: fixedNow()})
	return nil
}

func (f *fakeForge) RemoveLabel(n int, label string) error {
	if err := f.do(fmt.Sprintf("unlabel #%d %s", n, label)); err != nil {
		return err
	}
	i := f.s.Issue(n)
	var kept []string
	for _, l := range i.Labels {
		if l != label {
			kept = append(kept, l)
		}
	}
	i.Labels = kept
	return nil
}

func (f *fakeForge) CloseIssue(n int) error {
	if err := f.do(fmt.Sprintf("close #%d", n)); err != nil {
		return err
	}
	i := f.s.Issue(n)
	i.State, i.StateReason = "closed", "completed"
	now := fixedNow()
	i.ClosedAt = &now
	return nil
}

func (f *fakeForge) MilestoneOpen(number int) (bool, error) {
	for _, m := range f.s.Milestones {
		if m.Number == number {
			return m.State == "open", nil
		}
	}
	return false, fmt.Errorf("no milestone %d", number)
}

func (f *fakeForge) CloseMilestone(number int, due time.Time) error {
	if err := f.do(fmt.Sprintf("close milestone %d due %s", number, due.Format("2006-01-02"))); err != nil {
		return err
	}
	for i := range f.s.Milestones {
		if f.s.Milestones[i].Number == number {
			f.s.Milestones[i].State = "closed"
		}
	}
	return nil
}

func TestAftermathCommentsAndUnlabelsAClosedIssue(t *testing.T) {
	s, _, repo := aftermathFixture(t)
	for _, n := range []int{15, 22} {
		i := s.Issue(n)
		i.State, i.StateReason, i.ClosedAt = "closed", "completed", dayp(12)
	}
	w := &fakeForge{s: s}
	a := planFixture(t, s, repo, "0.3.0")
	if _, err := ApplyAftermath(a, w); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"comment #15", "unlabel #15 status:awaiting-release",
		"comment #22", "unlabel #22 status:prereleased",
		"close milestone 3 due 2026-01-16",
	}
	if strings.Join(w.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s", strings.Join(w.calls, "\n"))
	}
	w.calls = nil
	if n, err := ApplyAftermath(planFixture(t, s, repo, "0.3.0"), w); err != nil || n != 0 {
		t.Fatalf("second apply wrote %d: %v (%v)", n, w.calls, err)
	}
}
