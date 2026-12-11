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
	for _, v := range []string{"0.3.0-rc.1", "0.9.0"} {
		if err := runEnv([]string{"aftermath", "-snapshot", path, "-git", repo, v}, &out, env{api: refuseNetwork{t}, now: fixedNow}); err == nil {
			t.Errorf("aftermath %s must be refused", v)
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
		"comment #15", "unlabel #15 status:awaiting-release", "close #15",
		"comment #22", "unlabel #22 status:prereleased", "close #22",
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

func (f *fakeForge) IssueState(n int) (bool, []string, []string, error) {
	i := f.s.Issue(n)
	var bodies []string
	for _, c := range i.Comments {
		bodies = append(bodies, c.Body)
	}
	return i.Open(), append([]string(nil), i.Labels...), bodies, nil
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
