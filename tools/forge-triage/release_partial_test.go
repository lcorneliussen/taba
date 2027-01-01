package main

import (
	"strings"
	"testing"
)

func rcNote(issue int) NoteRef {
	return NoteRef{Issue: issue, File: "1.1.0-rc.1.md", Release: "1.1.0-rc.1", Version: "1.1.0"}
}

func stableNote(issue int) NoteRef {
	return NoteRef{Issue: issue, File: "1.1.0.md", Release: "1.1.0", Version: "1.1.0"}
}

func partialWorld() *world {
	w := newWorld()
	w.release = "v1.1.0"
	w.issue(1, "closed", "1.1.0", labelPrereleased)
	w.pr(11, 1, "v1.1.0-rc.1", 8)
	i := w.issue(2, "open", "", labelInProgress)
	w.pr(12, 2, "v1.1.0-rc.1", 8)
	comment(i, 9, "Delivery checkpoint: the first part is merged.\n\nRemaining:\n- the second part")
	w.notes = []NoteRef{rcNote(1), rcNote(2), stableNote(1)}
	return w
}

func TestEarlierPartialReferenceIsNotAStableDelivery(t *testing.T) {
	for _, milestone := range []string{"", "1.1.0", "1.2.0"} {
		w := partialWorld()
		w.s.Issue(2).Milestone = milestone
		r := w.lint(t)
		if len(r.Findings) != 0 {
			t.Errorf("milestone %q: findings = %+v", milestone, r.Findings)
		}
		if want := (PartialReference{Issue: 2, File: "1.1.0-rc.1.md", Milestone: milestone}); len(r.Partial) != 1 || r.Partial[0] != want {
			t.Errorf("milestone %q: partial = %+v, want %+v", milestone, r.Partial, want)
		}
		var out strings.Builder
		WriteLint(&out, r)
		if want := "- #2 in 1.1.0-rc.1.md, milestone " + orNone(milestone); !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}

func TestLaterCandidateListsAnEarlierPartialReference(t *testing.T) {
	w := partialWorld()
	w.release = "v1.1.0-rc.2"
	w.notes = []NoteRef{rcNote(1), rcNote(2), {Issue: 1, File: "1.1.0-rc.2.md", Release: "1.1.0-rc.2", Version: "1.1.0"}}
	if r := w.lint(t); len(r.Findings) != 0 || len(r.Partial) != 1 {
		t.Errorf("findings = %+v, partial = %+v", r.Findings, r.Partial)
	}
}

func TestCandidateNoteNamingAPartWarnsWithoutAskingForAMilestone(t *testing.T) {
	w := partialWorld()
	w.release = "v1.1.0-rc.1"
	r := w.lint(t)
	if len(r.Findings) != 1 || r.Errors() != 0 || r.Findings[0].Issue != 2 || !strings.HasPrefix(r.Findings[0].Fix, "if the entry delivers only a part, leave the open issue") {
		t.Errorf("findings = %+v", r.Findings)
	}
}

func TestReleaseGateKeepsRealFindings(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(*world)
		check   string
		issue   int
		file    string
		message string
	}{
		"stable note claims an open issue a candidate named first": {
			func(w *world) { w.notes = append(w.notes, stableNote(2)) },
			"release-milestone", 2, "1.1.0.md", "open with work remaining",
		},
		"stable note claims an open issue in its own milestone": {
			func(w *world) { w.s.Issue(2).Milestone = "1.1.0"; w.notes = append(w.notes, stableNote(2)) },
			"release-milestone", 2, "1.1.0.md", "open with work remaining",
		},
		"stable note claims an issue of another version": {
			func(w *world) {
				w.issue(3, "closed", "1.0.0")
				w.pr(13, 3, "v1.0.0", 4)
				w.notes = append(w.notes, stableNote(3))
			},
			"release-milestone", 3, "1.1.0.md", "milestone is 1.0.0",
		},
		"stable note names something that is not an issue": {
			func(w *world) { w.notes = append(w.notes, stableNote(99)) },
			"release-milestone", 99, "1.1.0.md", "not an issue",
		},
		"completed issue from a candidate has no milestone": {
			func(w *world) {
				w.issue(3, "closed", "")
				w.pr(13, 3, "v1.1.0-rc.1", 8)
				w.notes = append(w.notes, rcNote(3))
			},
			"release-milestone", 3, "1.1.0-rc.1.md", "milestone is none",
		},
		"completed issue missing from every note": {
			func(w *world) { w.issue(3, "closed", "1.1.0", labelPrereleased); w.pr(13, 3, "v1.1.0-rc.1", 8) },
			"release-unaccounted", 3, "", "no 1.1.0 release note names it",
		},
		"completed issue only a candidate named": {
			func(w *world) {
				w.issue(3, "closed", "1.1.0", labelPrereleased)
				w.pr(13, 3, "v1.1.0-rc.1", 8)
				w.notes = append(w.notes, rcNote(3))
			},
			"release-unaccounted", 3, "", "1.1.0-rc.1.md does",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := partialWorld()
			tc.change(w)
			r := w.lint(t)
			if len(r.Findings) != 1 || r.Errors() != 1 {
				t.Fatalf("findings = %+v, want one error", r.Findings)
			}
			if f := r.Findings[0]; f.Check != tc.check || f.Issue != tc.issue || f.File != tc.file || !strings.Contains(f.Message, tc.message) {
				t.Errorf("finding = %+v", f)
			}
		})
	}
}

func TestStableGateNeedsItsOwnNote(t *testing.T) {
	w := partialWorld()
	w.notes = []NoteRef{rcNote(1), rcNote(2)}
	r := w.lint(t)
	if has(r, "release-milestone") == nil || has(r, "release-unaccounted") == nil {
		t.Errorf("a stable tag without its own note passed: %+v", r.Findings)
	}
}

func TestAftermathLeavesPartialWorkOpen(t *testing.T) {
	for name, tc := range map[string]struct {
		labels    []string
		remaining bool
	}{
		"in progress":                          {[]string{labelInProgress}, true},
		"no delivery label":                    {nil, true},
		"in progress with a stale label":       {[]string{labelInProgress, labelPrereleased}, false},
		"stale label and a stated remaining":   {[]string{labelPrereleased}, true},
		"stale awaiting label, states remains": {[]string{labelAwaitingRelease}, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := partialWorld()
			w.s.Tags = append(w.s.Tags, Tag{Name: "v1.1.0", Commit: "t3", Date: day(15)})
			w.s.Issue(2).Labels = tc.labels
			if !tc.remaining {
				w.s.Issue(2).Comments = nil
			}
			a, err := PlanAftermath(w.s, stateReleaseMap(t, w), "1.1.0", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(a.Close) != 1 || a.Close[0].Issue != 1 || len(a.Partial) != 1 || a.Partial[0].Issue != 2 {
				t.Fatalf("close = %+v, partial = %+v", a.Close, a.Partial)
			}
			f := &fakeForge{s: w.s}
			if _, err := ApplyAftermath(a, f); err != nil {
				t.Fatal(err)
			}
			if calls := strings.Join(f.calls, "\n"); !strings.Contains(calls, "#1") || strings.Contains(calls, "#2") {
				t.Errorf("calls:\n%s", calls)
			}
			if !w.s.Issue(2).Open() {
				t.Error("the partial issue was closed")
			}
		})
	}
}
