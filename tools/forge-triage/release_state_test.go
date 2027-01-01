package main

import (
	"strings"
	"testing"
)

func stateReleaseMap(t *testing.T, w *world) *ReleaseMap {
	t.Helper()
	w.s.normalize()
	m, err := BuildReleaseMap(w.s, w.notes, fakeContainment(w.releases))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestIncompleteMergeEvidenceIsNotACompletion(t *testing.T) {
	for _, tc := range []struct {
		name, tag, substitute string
		complete              bool
	}{
		{"both tagged", "v1.0.0", "", true},
		{"unreleased", Unreleased, "", false},
		{"missing commit", Unreleased, "missing-local-object", false},
		{"absent SHA", Unreleased, "empty", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld()
			w.issue(1, "open", "1.0.0", labelInProgress)
			w.pr(11, 1, "v1.0.0", 2)
			w.pr(12, 1, tc.tag, 3)
			if tc.substitute == "empty" {
				w.s.Pulls[1].MergeCommit = ""
			} else if tc.substitute != "" {
				w.s.Pulls[1].MergeCommit = tc.substitute
			}
			m := stateReleaseMap(t, w)
			if _, ok := Completion(m.Entry(1)); ok != tc.complete {
				t.Errorf("completion = %t, want %t", ok, tc.complete)
			}
			w.s.Issue(1).Labels = []string{labelAwaitingRelease}
			plan, err := PlanAftermath(w.s, stateReleaseMap(t, w), "1.0.0", nil)
			if err != nil {
				t.Fatal(err)
			}
			if (len(plan.Close) == 1) != tc.complete {
				t.Errorf("planned closures = %d, complete = %t", len(plan.Close), tc.complete)
			}
		})
	}
}

func TestClosedEmptyMilestoneBeforeStable(t *testing.T) {
	w := newWorld()
	if has(w.lint(t), "milestone-state") != nil {
		t.Fatal("stable closed and pending open milestones are valid")
	}
	w.s.Milestones = append(w.s.Milestones, Milestone{Number: 3, Title: "1.2.0", State: "closed", ClosedAt: dayp(16)})
	if f := has(w.lint(t), "milestone-state"); f == nil || f.Milestone != "1.2.0" {
		t.Error("no finding for the closed empty milestone with no tag")
	}
}

func TestAftermathCommentIsNotARequest(t *testing.T) {
	w := newWorld()
	w.issue(1, "closed", "1.0.0", labelAwaitingRelease)
	w.pr(11, 1, "v1.0.0", 2)
	a, err := PlanAftermath(w.s, stateReleaseMap(t, w), "1.0.0", nil)
	if err != nil || len(a.Close) != 1 {
		t.Fatalf("expected one delivery note, plan = %+v, error = %v", a, err)
	}
	note := a.Close[0].Comment
	if !IsProcessComment(note) || !IsDeliveryNote(note) {
		t.Error("the generated comment was not recognized as a delivery note")
	}
	const followup = "Can we also show the format in the preview?"
	comment(w.s.Issue(1), 13, note)
	comment(w.s.Issue(1), 14, followup)
	got := ComputeDelta(w.s, day(12), nil).Requests
	if len(got) != 1 || got[0].Excerpt != followup {
		t.Errorf("delta reported %d requests, want the human follow-up alone", len(got))
	}
}

func TestClosedIssueWaitingForStable(t *testing.T) {
	for _, tc := range []struct{ label, tag string }{
		{labelAwaitingRelease, Unreleased},
		{labelPrereleased, "v1.1.0-rc.1"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorld()
			i := w.issue(1, "closed", "1.1.0", tc.label)
			w.pr(11, 1, tc.tag, 8)
			comment(i, 9, "Work claim released. The preview is on main.")
			if i.ActiveClaim() != nil || i.LastDeliveryNote() == nil {
				t.Fatal("invalid released claim")
			}
			if got := stateReleaseMap(t, w).Entry(1).Delivery; got != tc.label[len("status:"):] {
				t.Errorf("delivery = %s, want %s", got, tc.label)
			}
			for _, f := range w.lint(t).Findings {
				if f.Issue == 1 {
					t.Errorf("closed completed issue with %s got %s", tc.label, f.Check)
				}
			}
		})
	}
}

func TestClosedIssueWithUnknownEvidenceKeepsItsLabel(t *testing.T) {
	w := newWorld()
	w.issue(1, "closed", "1.1.0", labelAwaitingRelease)
	w.pr(11, 1, "v1.1.0-rc.1", 8)
	w.pr(12, 1, Unreleased, 9)
	w.s.Pulls[1].MergeCommit = "missing-local-object"
	for _, f := range w.lint(t).Findings {
		if f.Issue == 1 {
			t.Errorf("a missing merge commit must not decide the release label, got %s", f.Check)
		}
	}
}

func TestReleasedClaimRecords(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		active     bool
	}{
		{"advisory released", "Claim: device-1. Scope: review. State: released. Expires: 2026-03-14T12:00:00Z", false},
		{"workflow released", "Claim: session-7. <!-- work-claim:v1 actor=1 revision=7 --> State: released. Expires: 2026-03-14T12:00:00Z", false},
		{"workflow claimed", "Claim: session-7. <!-- work-claim:v1 actor=1 revision=7 --> State: claimed. Expires: 2026-03-14T12:00:00Z", true},
		{"advisory claimed", "Claim: device-1. Scope: review.\n\nState: claimed. Expires: 2026-03-30T12:00:00Z", true},
		{"release line", "Work claim released: done.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld()
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			comment(i, 13, tc.body)
			if got := i.ActiveClaim() != nil; got != tc.active {
				t.Fatalf("active = %t, want %t", got, tc.active)
			}
			expired := has(w.lint(t), "claim-expired") != nil
			if want := tc.active && strings.Contains(tc.body, "03-14"); expired != want {
				t.Errorf("claim-expired = %t, want %t", expired, want)
			}
		})
	}
}

func TestStackedMergeIsNotOnMain(t *testing.T) {
	w := newWorld()
	w.issue(1, "open", "1.1.0", labelInProgress)
	w.pr(21, 1, Unreleased, 11)
	w.s.Pulls[0].BaseRef = "7-base"
	w.s.Pulls = append(w.s.Pulls, Pull{Number: 20, State: "merged", HeadRef: "7-base", BaseRef: "6-base", Labels: []string{}}, Pull{Number: 19, State: "open", HeadRef: "6-base", BaseRef: "main", Labels: []string{}})
	if e := stateReleaseMap(t, w).Entry(1); len(e.Slices) != 0 {
		t.Errorf("a PR merged into an open PR's branch counted as merged on main: %+v", e.Slices)
	}
	if has(w.lint(t), "looks-finished") != nil {
		t.Error("looks-finished for work that is not on main")
	}
	for i := range w.s.Pulls {
		if w.s.Pulls[i].Number == 19 {
			w.s.Pulls[i].State = "merged"
		}
	}
	if e := stateReleaseMap(t, w).Entry(1); len(e.Slices) != 1 {
		t.Errorf("once the base PR merged, the slice is on main: %+v", e.Slices)
	}
}

func TestRCDeliveredIssueAfterTheStableRelease(t *testing.T) {
	for _, tc := range []struct {
		labels []string
		want   bool
	}{
		{nil, false},
		{[]string{labelPrereleased}, true},
	} {
		w := newWorld()
		w.s.Tags = append(w.s.Tags, Tag{Name: "v1.1.0", Commit: "t3", Date: day(15)})
		w.releases["stable"] = Release{Name: "v1.1.0", Version: "1.1.0"}
		w.issue(1, "closed", "1.1.0", tc.labels...)
		w.pr(11, 1, "v1.1.0-rc.1", 8)
		if got := has(w.lint(t), "release-label") != nil; got != tc.want {
			t.Errorf("labels %v: release-label = %t, want %t", tc.labels, got, tc.want)
		}
	}
}

func TestForkMainIsNotAStackedBase(t *testing.T) {
	for _, fork := range []Pull{
		{Number: 30, State: "open", HeadRef: "main", BaseRef: "main", CrossRepo: true},
		{Number: 30, State: "open", HeadRef: "main", BaseRef: "main"},
	} {
		w := newWorld()
		w.issue(1, "open", "1.1.0", labelInProgress)
		w.pr(11, 1, "v1.0.0", 4)
		w.pr(12, 1, Unreleased, 11)
		for i := range w.s.Pulls {
			w.s.Pulls[i].BaseRef = "main"
		}
		w.s.Pulls = append(w.s.Pulls, fork)
		for n := 40; n < 45; n++ {
			w.s.Pulls = append(w.s.Pulls, Pull{Number: n, State: "merged", HeadRef: "main", BaseRef: "main", MergeCommit: "m"})
		}
		if e := stateReleaseMap(t, w).Entry(1); len(e.Slices) != 2 {
			t.Errorf("cross repo %t: an open PR from a fork's main hid merged work: %+v", fork.CrossRepo, e.Slices)
		}
	}
}

func TestAftermathRemovesBothReleaseLabels(t *testing.T) {
	s, _, repo := aftermathFixture(t)
	i := s.Issue(15)
	i.State, i.StateReason, i.ClosedAt = "closed", "completed", dayp(12)
	i.Labels = append(i.Labels, labelPrereleased)
	w := &fakeForge{s: s}
	if _, err := ApplyAftermath(planFixture(t, s, repo, "0.3.0"), w); err != nil {
		t.Fatal(err)
	}
	if s.Issue(15).HasLabel(labelAwaitingRelease) || s.Issue(15).HasLabel(labelPrereleased) {
		t.Errorf("labels left after one apply: %v (%v)", s.Issue(15).Labels, w.calls)
	}
}

func TestStackDetectionEdges(t *testing.T) {
	for name, extra := range map[string][]Pull{
		"fork head named like the base": {{Number: 30, State: "open", HeadRef: "7-base", BaseRef: "main", CrossRepo: true}},
		"cycle between two branches": {
			{Number: 31, State: "merged", HeadRef: "7-base", BaseRef: "dev"},
			{Number: 32, State: "merged", HeadRef: "dev", BaseRef: "7-base"},
		},
	} {
		w := newWorld()
		w.issue(1, "open", "1.1.0", labelInProgress)
		w.pr(21, 1, Unreleased, 11)
		w.s.Pulls[0].BaseRef = "7-base"
		w.s.Pulls = append(w.s.Pulls, extra...)
		if e := stateReleaseMap(t, w).Entry(1); len(e.Slices) != 1 {
			t.Errorf("%s: merged work was hidden: %+v", name, e.Slices)
		}
	}
}

func TestReleaseGateSkipsInternalToolingMilestone(t *testing.T) {
	w := newWorld()
	w.release = "v1.1.0"
	w.issue(1, "closed", "", labelInternalTooling)
	w.notes = []NoteRef{{Issue: 1, File: "1.1.0.md", Release: "1.1.0", Version: "1.1.0"}}
	if f := has(w.lint(t), "release-milestone"); f != nil {
		t.Errorf("the release gate asks an internal-tooling issue for a milestone: %+v", *f)
	}
}
