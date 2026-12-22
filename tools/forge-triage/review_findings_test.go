package main

import "testing"

func reviewReleaseMap(t *testing.T, w *world) *ReleaseMap {
	t.Helper()
	w.s.normalize()
	m, err := BuildReleaseMap(w.s, w.notes, fakeContainment(w.releases))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestReviewIncompleteMergeEvidence(t *testing.T) {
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
			m := reviewReleaseMap(t, w)
			if _, ok := Completion(m.Entry(1)); ok != tc.complete {
				t.Errorf("completion = %t, want %t", ok, tc.complete)
			}
			if f := has(w.lint(t), "looks-finished"); f != nil && !tc.complete {
				t.Errorf("unexpected looks-finished with incomplete evidence")
			}
			w.s.Issue(1).Labels = []string{labelAwaitingRelease}
			plan, err := PlanAftermath(w.s, reviewReleaseMap(t, w), "1.0.0", nil)
			if err != nil {
				t.Fatal(err)
			}
			if (len(plan.Close) == 1) != tc.complete {
				t.Errorf("planned closures = %d, complete = %t", len(plan.Close), tc.complete)
			}
		})
	}
}

func TestReviewEmptyMilestoneBeforeStable(t *testing.T) {
	w := newWorld()
	if has(w.lint(t), "milestone-state") != nil {
		t.Fatal("stable closed and pending open milestones are valid")
	}
	w.s.Milestones = append(w.s.Milestones, Milestone{Number: 3, Title: "1.2.0", State: "closed", ClosedAt: dayp(16)})
	if f := has(w.lint(t), "milestone-state"); f == nil || f.Milestone != "1.2.0" {
		t.Error("no finding for the closed empty milestone with no tag")
	}
}

func TestReviewGeneratedDeliveryInDelta(t *testing.T) {
	w := newWorld()
	w.issue(1, "closed", "1.0.0", labelAwaitingRelease)
	w.pr(11, 1, "v1.0.0", 2)
	a, err := PlanAftermath(w.s, reviewReleaseMap(t, w), "1.0.0", nil)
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
