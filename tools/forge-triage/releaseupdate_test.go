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

type updateFixture struct {
	s       *Snapshot
	path    string
	repo    string
	commits map[string]string
	notes   string
}

func releaseFixture(t *testing.T, stable bool) updateFixture {
	t.Helper()
	var extra map[string][]string
	if stable {
		extra = map[string][]string{"c8": {"v0.3.0"}}
	}
	repo, commits := fixtureRepoWith(t, extra)
	path := fixtureSnapshot(t, "release-update.json", repo, commits)
	s, err := ReadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	return updateFixture{s: s, path: path, repo: repo, commits: commits, notes: t.TempDir()}
}

func (f updateFixture) plan(t *testing.T, tag string, ev *Evidence, leases map[string]bool) *ReleaseUpdate {
	t.Helper()
	m, err := BuildReleaseMapWith(f.s, nil, Git{Dir: f.repo}, ev)
	if err != nil {
		t.Fatal(err)
	}
	u, err := PlanReleaseUpdate(f.s, m, Git{Dir: f.repo}, tag, UpdateOptions{Views: 30, Now: fixedNow(), Leases: leases, Tags: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (f updateFixture) run(t *testing.T, e env, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	if e.api == nil {
		e.api = refuseNetwork{t}
	}
	if e.now == nil {
		e.now = fixedNow
	}
	base := []string{"release-update", "-git", f.repo, "-notes", f.notes, "-views", "30"}
	err := runEnv(append(base, args...), &out, e)
	return out.String(), err
}

func (f updateFixture) evidence(t *testing.T, ev Evidence) string {
	t.Helper()
	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "evidence.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f updateFixture) verifiedEvidence() Evidence {
	return Evidence{
		Links:       []EvidenceLink{{Issue: 48, Pulls: []int{149}, Reason: "named by the delivery comment"}},
		Equivalents: []EvidenceEquivalent{{Pull: 148, Commit: f.commits["@c7"], Reason: "second parent of the absent merge, identical tree"}},
	}
}

func TestReleaseUpdateDryRunGolden(t *testing.T) {
	for _, tc := range []struct {
		tag    string
		stable bool
		golden string
	}{
		{"v0.3.0-rc.1", false, "release-update-rc.md"},
		{"v0.3.0", true, "release-update-stable.md"},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			f := releaseFixture(t, tc.stable)
			if err := os.WriteFile(filepath.Join(f.repo, "README.md"), []byte("Install with `mise use taba@0.2.0`.\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			w := &fakeForge{s: f.s}
			out, err := f.run(t, env{updater: w}, "-snapshot", f.path, tc.tag)
			if err != nil {
				t.Fatal(err)
			}
			again, err := f.run(t, env{updater: w}, "-snapshot", f.path, tc.tag)
			if err != nil || again != out {
				t.Errorf("a second dry run differs (%v)", err)
			}
			if len(w.calls) != 0 {
				t.Errorf("the dry run wrote %v", w.calls)
			}
			golden(t, tc.golden, out)
		})
	}
}

func TestReleaseUpdateUsesEveryChangeAndVerifiedEvidence(t *testing.T) {
	f := releaseFixture(t, false)
	without := f.plan(t, "v0.3.0-rc.1", nil, nil)
	ev := f.verifiedEvidence()
	with := f.plan(t, "v0.3.0-rc.1", &ev, nil)
	touched := func(u *ReleaseUpdate) map[int][]string {
		out := map[int][]string{}
		for _, a := range u.Actions {
			if a.Issue != 0 && a.Op != OpBody {
				out[a.Issue] = append(out[a.Issue], a.Op+" "+a.Value)
			}
		}
		return out
	}
	got := touched(without)
	if strings.Join(got[43], ",") != "set-milestone 0.3.0,add-label status:prereleased,remove-label status:awaiting-release" {
		t.Errorf("#43 completes in v0.3.0-rc.1 through its last PR: %v", got[43])
	}
	for _, n := range []int{44, 45, 46, 47, 48, 53, 54, 55, 56, 57} {
		if len(got[n]) != 0 {
			t.Errorf("#%d must not change without evidence: %v", n, got[n])
		}
	}
	got = touched(with)
	for _, n := range []int{47, 48} {
		if strings.Join(got[n], ",") != "add-label status:prereleased,remove-label status:awaiting-release" {
			t.Errorf("#%d with evidence: %v", n, got[n])
		}
	}
	for _, a := range with.Actions {
		if a.Issue == 47 && !strings.Contains(a.Reason, "equivalent of absent merge 0000000000000000000000000000000000000003") {
			t.Errorf("#47 reason hides the equivalent commit: %q", a.Reason)
		}
		if a.Issue == 48 && !strings.Contains(a.Reason, "manual link: named by the delivery comment") {
			t.Errorf("#48 reason hides the manual link: %q", a.Reason)
		}
	}
	if with.Digest == without.Digest {
		t.Error("evidence changes the plan, so it must change the digest")
	}
}

func TestReleaseUpdateEvidenceIsChecked(t *testing.T) {
	f := releaseFixture(t, false)
	for name, tc := range map[string]struct {
		ev   Evidence
		want string
	}{
		"present merge": {Evidence{Equivalents: []EvidenceEquivalent{{Pull: 140, Commit: f.commits["@c7"], Reason: "r"}}}, "is in the checkout"},
		"unknown PR":    {Evidence{Links: []EvidenceLink{{Issue: 48, Pulls: []int{999}, Reason: "r"}}}, "not a merged PR"},
		"absent commit": {Evidence{Equivalents: []EvidenceEquivalent{{Pull: 148, Commit: strings.Repeat("b", 40), Reason: "r"}}}, "the checkout lacks it"},
		"no reason":     {Evidence{Links: []EvidenceLink{{Issue: 48, Pulls: []int{149}}}}, "needs issue, pulls and reason"},
		"short SHA":     {Evidence{Equivalents: []EvidenceEquivalent{{Pull: 148, Commit: "abc", Reason: "r"}}}, "full 40-character SHA"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.run(t, env{}, "-snapshot", f.path, "-evidence", f.evidence(t, tc.ev), "v0.3.0-rc.1")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err %v, want %q", err, tc.want)
			}
		})
	}
}

func TestReleaseUpdateApplyRCTwiceIsSafe(t *testing.T) {
	f := releaseFixture(t, false)
	w := &fakeForge{s: f.s}
	first := f.plan(t, "v0.3.0-rc.1", nil, nil)
	n, err := ApplyReleaseUpdate(first, w, fixedNow(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"label #40 status:prereleased", "unlabel #40 status:awaiting-release",
		"milestone #42 3", "label #42 status:prereleased", "unlabel #42 status:awaiting-release",
		"milestone #43 3", "label #43 status:prereleased", "unlabel #43 status:awaiting-release",
		"describe milestone 3", "body #30",
	}
	if n != len(want) || strings.Join(w.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("first apply: %d writes\n%s", n, strings.Join(w.calls, "\n"))
	}
	ms := f.s.Milestone("0.3.0")
	if !strings.Contains(ms.Description, "Latest prerelease: v0.3.0-rc.1") || !strings.Contains(ms.Description, "9 closed (4 prereleased, 4 awaiting release), 3 open") {
		t.Errorf("description:\n%s", ms.Description)
	}
	m, err := BuildReleaseMap(f.s, nil, Git{Dir: f.repo})
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range Lint(f.s, m, nil, &LintConfig{}).Findings {
		if finding.Check == "milestone-description" {
			t.Errorf("lint rejects the generated description: %+v", finding)
		}
	}
	w.calls = nil
	second := f.plan(t, "v0.3.0-rc.1", nil, nil)
	if len(second.Actions) != 0 {
		t.Fatalf("second plan still has actions: %+v", second.Actions)
	}
	if n, err := ApplyReleaseUpdate(first, w, fixedNow(), nil); err != nil || n != 0 || len(w.calls) != 0 {
		t.Fatalf("replaying the first plan wrote %d: %v (%v)", n, w.calls, err)
	}
	for _, a := range first.Actions {
		if a.Result != "already in place" {
			t.Errorf("replayed %s %s: %q", a.Item, a.Op, a.Result)
		}
	}
}

func closeMilestoneFixture(f updateFixture) {
	for _, n := range []int{51, 52, 58} {
		f.s.Issue(n).Milestone = "0.4.0"
	}
}

func TestReleaseUpdateApplyStableTwiceIsSafe(t *testing.T) {
	f := releaseFixture(t, true)
	closeMilestoneFixture(f)
	w := &fakeForge{s: f.s}
	first := f.plan(t, "v0.3.0", nil, nil)
	if _, err := ApplyReleaseUpdate(first, w, fixedNow(), nil); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"comment #40", "unlabel #40 status:awaiting-release",
		"comment #41", "unlabel #41 status:prereleased",
		"comment #42", "milestone #42 3", "unlabel #42 status:awaiting-release",
		"comment #43", "milestone #43 3", "unlabel #43 status:awaiting-release",
		"comment #46", "unlabel #46 status:awaiting-release",
		"unlabel #56 status:prereleased",
		"describe milestone 3", "close milestone 3 due 2026-01-16", "body #30",
	}
	if strings.Join(w.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("first apply:\n%s", strings.Join(w.calls, "\n"))
	}
	if !strings.Contains(f.s.Issue(30).Body, "**Next release: 0.4.0 (no prerelease yet)**: [milestone progress](https://github.com/example/widget/milestone/4)") {
		t.Errorf("views do not point at the next milestone:\n%s", f.s.Issue(30).Body)
	}
	w.calls = nil
	if second := f.plan(t, "v0.3.0", nil, nil); len(second.Actions) != 0 {
		t.Fatalf("second plan still has actions: %+v", second.Actions)
	}
	if n, err := ApplyReleaseUpdate(first, w, fixedNow(), nil); err != nil || n != 0 {
		t.Fatalf("replaying the first plan wrote %d: %v (%v)", n, w.calls, err)
	}
}

func TestReleaseUpdateResumesAfterAFailedWrite(t *testing.T) {
	for _, failing := range []string{"comment #41", "unlabel #40 status:awaiting-release", "describe milestone 3"} {
		t.Run(failing, func(t *testing.T) {
			f := releaseFixture(t, true)
			closeMilestoneFixture(f)
			w := &fakeForge{s: f.s, fail: failing}
			u := f.plan(t, "v0.3.0", nil, nil)
			if _, err := ApplyReleaseUpdate(u, w, fixedNow(), nil); err == nil {
				t.Fatal("want the failure reported")
			}
			for _, c := range w.calls {
				if c == "close milestone 3 due 2026-01-16" || c == "body #30" {
					t.Errorf("%s written although an earlier write failed", c)
				}
			}
			w.fail = ""
			if _, err := ApplyReleaseUpdate(f.plan(t, "v0.3.0", nil, nil), w, fixedNow(), nil); err != nil {
				t.Fatal(err)
			}
			for _, n := range []int{40, 41, 42, 43, 46} {
				i := f.s.Issue(n)
				comments := 0
				for _, c := range i.Comments {
					if strings.Contains(c.Body, "release-update:v0.3.0") {
						comments++
					}
				}
				if i.HasLabel(labelAwaitingRelease) || i.HasLabel(labelPrereleased) || comments != 1 || i.Milestone != "0.3.0" {
					t.Errorf("#%d after the retry: labels %v, milestone %q, %d delivery comments", n, i.Labels, i.Milestone, comments)
				}
			}
			if f.s.Milestone("0.3.0").State != "closed" {
				t.Error("the milestone is not closed after the retry")
			}
		})
	}
}

func TestReleaseUpdateLeavesItemsThatChangedSinceThePlan(t *testing.T) {
	f := releaseFixture(t, false)
	u := f.plan(t, "v0.3.0-rc.1", nil, nil)
	f.s.Issue(42).Labels = append(f.s.Issue(42).Labels, "planning:human")
	f.s.Issue(43).Milestone = "0.4.0"
	f.s.Issue(30).Body = "Edited by hand after the plan."
	w := &fakeForge{s: f.s}
	_, err := ApplyReleaseUpdate(u, w, fixedNow(), nil)
	if err == nil || !strings.Contains(err.Error(), "#42 changed since the plan (label planning:human was added)") || !strings.Contains(err.Error(), "#43 changed since the plan (milestone 0.4.0") {
		t.Fatalf("err = %v", err)
	}
	want := []string{"label #40 status:prereleased", "unlabel #40 status:awaiting-release"}
	if strings.Join(w.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s", strings.Join(w.calls, "\n"))
	}
	if f.s.Issue(43).Milestone != "0.4.0" || f.s.Issue(30).Body != "Edited by hand after the plan." {
		t.Error("a stale plan overwrote a human change")
	}
	var out bytes.Buffer
	WriteReleaseUpdate(&out, u)
	for _, want := range []string{"skipped: changed since the plan", "not attempted: earlier writes failed; rerun to finish"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}

func TestReleaseUpdateRCAfterTheStableReleaseIsRefused(t *testing.T) {
	f := releaseFixture(t, true)
	m, err := BuildReleaseMap(f.s, nil, Git{Dir: f.repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PlanReleaseUpdate(f.s, m, Git{Dir: f.repo}, "v0.3.0-rc.1", UpdateOptions{Views: 30, Now: fixedNow()}); err == nil || !strings.Contains(err.Error(), "v0.3.0 is published, so it supersedes v0.3.0-rc.1") {
		t.Fatalf("err = %v", err)
	}
}

func TestReleaseUpdateLeavesAnIssueClosedAsNotPlanned(t *testing.T) {
	f := releaseFixture(t, true)
	u := f.plan(t, "v0.3.0", nil, nil)
	f.s.Issue(40).StateReason = "not_planned"
	w := &fakeForge{s: f.s}
	_, err := ApplyReleaseUpdate(u, w, fixedNow(), nil)
	if err == nil || !strings.Contains(err.Error(), "#40 changed since the plan (closed as not_planned)") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range w.calls {
		if strings.Contains(c, "#40") {
			t.Errorf("wrote to an issue closed as not planned: %s", c)
		}
	}
}

func TestReleaseUpdateGuardsTheMilestoneAndViewsOnTheirOwn(t *testing.T) {
	t.Run("views edited", func(t *testing.T) {
		f := releaseFixture(t, false)
		u := f.plan(t, "v0.3.0-rc.1", nil, nil)
		f.s.Issue(30).Body = "Edited by hand after the plan."
		w := &fakeForge{s: f.s}
		_, err := ApplyReleaseUpdate(u, w, fixedNow(), nil)
		if err == nil || !strings.Contains(err.Error(), "#30: the body changed since the plan") || f.s.Issue(30).Body != "Edited by hand after the plan." {
			t.Fatalf("err = %v, body %q", err, f.s.Issue(30).Body)
		}
		if !strings.Contains(strings.Join(w.calls, "\n"), "describe milestone 3") {
			t.Errorf("the milestone was not written: %v", w.calls)
		}
	})
	t.Run("description edited", func(t *testing.T) {
		f := releaseFixture(t, false)
		u := f.plan(t, "v0.3.0-rc.1", nil, nil)
		f.s.Milestone("0.3.0").Description = "Edited by hand."
		w := &fakeForge{s: f.s}
		_, err := ApplyReleaseUpdate(u, w, fixedNow(), nil)
		if err == nil || !strings.Contains(err.Error(), "milestone 0.3.0: the description changed since the plan") || f.s.Milestone("0.3.0").Description != "Edited by hand." {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("issue added to the milestone", func(t *testing.T) {
		f := releaseFixture(t, true)
		closeMilestoneFixture(f)
		u := f.plan(t, "v0.3.0", nil, nil)
		f.s.Issue(52).Milestone = "0.3.0"
		w := &fakeForge{s: f.s}
		_, err := ApplyReleaseUpdate(u, w, fixedNow(), nil)
		if err == nil || !strings.Contains(err.Error(), "it holds open issues #52; left open") || f.s.Milestone("0.3.0").State != "open" {
			t.Fatalf("err = %v, state %s", err, f.s.Milestone("0.3.0").State)
		}
	})
	t.Run("forge trims the trailing newline", func(t *testing.T) {
		f := releaseFixture(t, false)
		w := &fakeForge{s: f.s}
		if _, err := ApplyReleaseUpdate(f.plan(t, "v0.3.0-rc.1", nil, nil), w, fixedNow(), nil); err != nil {
			t.Fatal(err)
		}
		f.s.Issue(30).Body = strings.TrimRight(f.s.Issue(30).Body, "\n")
		f.s.Milestone("0.3.0").Description = strings.ReplaceAll(f.s.Milestone("0.3.0").Description, "\n", "\r\n")
		if again := f.plan(t, "v0.3.0-rc.1", nil, nil); len(again.Actions) != 0 {
			t.Errorf("normalized text is planned again: %+v", again.Actions)
		}
	})
}

func TestReleaseUpdateRespectsWorkClaims(t *testing.T) {
	f := releaseFixture(t, false)
	claim := Comment{Author: "github-actions", Body: "Edit: session-77. <!-- work-claim:v1 actor=5 revision=77 --> State: claimed. Expires: 2026-01-25T00:15:00Z"}
	f.s.Issue(30).Comments = append(f.s.Issue(30).Comments, claim)
	u := f.plan(t, "v0.3.0-rc.1", nil, nil)
	blocked := map[int]string{}
	for _, b := range u.Blocked {
		blocked[b.Issue] = b.Reason
	}
	if !strings.Contains(blocked[30], "active edit lease session-77") || !strings.Contains(blocked[54], "active claim lease session-900") {
		t.Fatalf("blocked = %v", blocked)
	}
	for _, a := range u.Actions {
		if a.Issue == 30 || a.Issue == 54 {
			t.Errorf("planned a write to a claimed item: %+v", a)
		}
	}
	held := f.plan(t, "v0.3.0-rc.1", nil, map[string]bool{"77": true, "900": true})
	ops := map[int]bool{}
	for _, a := range held.Actions {
		ops[a.Issue] = true
	}
	if !ops[30] || !ops[54] {
		t.Errorf("the caller's own leases still block: %+v", held.Blocked)
	}

	f.s.Issue(40).Comments = append(f.s.Issue(40).Comments, Comment{Author: "example-user", Body: "Claim: example session, labels only. State: claimed. Expires: 2026-01-25T05:00:00Z"})
	w := &fakeForge{s: f.s}
	_, err := ApplyReleaseUpdate(held, w, fixedNow(), map[string]bool{"77": true, "900": true})
	if err == nil || !strings.Contains(err.Error(), "#40: skipped, a manual claim comment") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range w.calls {
		if strings.Contains(c, "#40") {
			t.Errorf("wrote to #40 under another writer's claim: %s", c)
		}
	}
}

func TestClaimBlock(t *testing.T) {
	now := fixedNow()
	record := func(kind, lease, state, expires string) Comment {
		return Comment{Author: "github-actions[bot]", Body: fmt.Sprintf("%s: session-%s. <!-- work-claim:v1 actor=1 revision=%s --> State: %s. Expires: %s", kind, lease, lease, state, expires)}
	}
	for _, tc := range []struct {
		name     string
		comments []Comment
		want     string
	}{
		{"none", nil, ""},
		{"released", []Comment{record("Claim", "5", "released", "2026-01-24T00:00:00Z")}, ""},
		{"active", []Comment{record("Claim", "5", "claimed", "2026-01-25T04:00:00Z")}, "active claim lease session-5"},
		{"expired", []Comment{record("Edit", "5", "claimed", "2026-01-24T23:00:00Z")}, "expired edit lease session-5"},
		{"two records", []Comment{record("Claim", "5", "released", "2026-01-24T00:00:00Z"), record("Claim", "6", "released", "2026-01-24T00:00:00Z")}, "several workflow claim records"},
		{"tampered", []Comment{{Author: "github-actions", Body: "Claim: session-5. <!-- work-claim:v1 actor=1 --> State: claimed."}}, "unrecognized workflow claim"},
		{"manual open", []Comment{{Author: "someone", Body: "Claim: alias-a, docs. State: claimed. Expires: 2026-01-26T00:00:00Z"}}, "manual claim"},
		{"manual released", []Comment{{Author: "someone", Body: "Claim (advisory): alias-a, docs. State: claimed.\n\nState: released."}}, ""},
		{"not a claim", []Comment{{Author: "someone", Body: "I claim this is fixed."}}, ""},
		{"member claim", []Comment{{Author: "someone", Role: "MEMBER", Body: "Claim: alias-a, docs. State: claimed."}}, "manual claim"},
		{"outsider claim", []Comment{{Author: "someone", Role: "NONE", Body: "Claim: alias-a, docs. State: claimed."}}, ""},
		{"record by a person", []Comment{{Author: "someone", Body: "Claim: session-5. <!-- work-claim:v1 actor=1 revision=5 --> State: claimed. Expires: 2026-01-25T04:00:00Z"}}, "manual claim"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ClaimBlock(tc.comments, now, nil)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("ClaimBlock = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReleaseUpdateCommand(t *testing.T) {
	f := releaseFixture(t, false)
	w := &fakeForge{s: f.s}
	fresh := func(repo, gitDir string) (*Snapshot, string, error) {
		if repo != "example/widget" || gitDir != f.repo {
			t.Errorf("fresh snapshot of %s in %s", repo, gitDir)
		}
		s, err := ReadSnapshot(f.path)
		s.Issues = f.s.Issues
		s.Milestones = f.s.Milestones
		return s, "checked against the forge", err
	}
	e := env{updater: w, fresh: fresh}
	if _, err := f.run(t, e, "-snapshot", f.path, "-apply", "v0.3.0-rc.1"); err == nil || !strings.Contains(err.Error(), "leave out -snapshot") {
		t.Errorf("-apply with -snapshot: %v", err)
	}
	for tag, want := range map[string]string{"0.3.0": "release tag", "v0.3.0-rc.9": "not a published release tag", "v0.3.0": "not a published release tag"} {
		if _, err := f.run(t, e, "-snapshot", f.path, tag); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want %q", tag, err, want)
		}
	}
	out, err := f.run(t, e, "-repo", "example/widget", "-json", "v0.3.0-rc.1")
	if err != nil {
		t.Fatal(err)
	}
	var dry ReleaseUpdate
	if err := json.Unmarshal([]byte(out), &dry); err != nil {
		t.Fatal(err)
	}
	if dry.Tags != "checked against the forge" || dry.Mode != "dry run: nothing written" || len(dry.Actions) == 0 || len(w.calls) != 0 {
		t.Fatalf("dry run: tags %q, mode %q, %d actions, calls %v", dry.Tags, dry.Mode, len(dry.Actions), w.calls)
	}
	if _, err := f.run(t, e, "-repo", "example/widget", "-apply", "-expect", strings.Repeat("0", 64), "v0.3.0-rc.1"); err == nil || !strings.Contains(err.Error(), "review a new dry run") || len(w.calls) != 0 {
		t.Fatalf("a different digest must refuse before any write: %v %v", err, w.calls)
	}
	out, err = f.run(t, e, "-repo", "example/widget", "-apply", "-expect", dry.Digest, "v0.3.0-rc.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.calls) != len(dry.Actions) || !strings.Contains(out, "applied: 10 write(s)") {
		t.Fatalf("apply wrote %v\n%s", w.calls, out)
	}
	w.calls = nil
	out, err = f.run(t, e, "-repo", "example/widget", "-apply", "v0.3.0-rc.1")
	if err != nil || len(w.calls) != 0 || !strings.Contains(out, "applied: 0 write(s)") {
		t.Fatalf("second apply wrote %v (%v)\n%s", w.calls, err, out)
	}
}

func TestReleaseUpdateViewsTarget(t *testing.T) {
	f := releaseFixture(t, false)
	w := &fakeForge{s: f.s}
	var out bytes.Buffer
	err := runEnv([]string{"release-update", "-git", f.repo, "-notes", f.notes, "-snapshot", f.path, "-json", "v0.3.0-rc.1"}, &out, env{api: refuseNetwork{t}, now: fixedNow, updater: w})
	if err != nil {
		t.Fatal(err)
	}
	var u ReleaseUpdate
	if err := json.Unmarshal(out.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	if u.Views != 0 {
		t.Errorf("the default planning-views issue applies only to %s, got #%d for %s", defaultRepo, u.Views, u.Repo)
	}
	f.s.Issue(30).Title = "Something else"
	plan := f.plan(t, "v0.3.0-rc.1", nil, nil)
	for _, a := range plan.Actions {
		if a.Issue == 30 {
			t.Errorf("rewrote the body of an issue that is not the planning views: %+v", a)
		}
	}
}

func TestVerifyTags(t *testing.T) {
	s := &Snapshot{Tags: []Tag{{Name: "v0.1.0", Commit: "a"}, {Name: "v0.1.1", Commit: "b"}, {Name: "nightly", Commit: "c"}}}
	dropped, err := VerifyTags(s, map[string]string{"v0.1.0": "a"})
	if err != nil || strings.Join(dropped, ",") != "v0.1.1" || len(s.Tags) != 2 {
		t.Fatalf("VerifyTags = %v %v, tags %v", dropped, err, s.Tags)
	}
	s.Tags = []Tag{{Name: "v0.1.0", Commit: "a"}}
	if _, err := VerifyTags(s, map[string]string{"v0.1.0": "z"}); err == nil || !strings.Contains(err.Error(), "v0.1.0 is a in the checkout but z on the forge") {
		t.Errorf("a moved tag: %v", err)
	}
	s.Tags = []Tag{{Name: "v0.1.0", Commit: "a"}}
	if _, err := VerifyTags(s, map[string]string{"v0.1.0": "a", "v0.2.0": "b", "nightly": "c"}); err == nil || !strings.Contains(err.Error(), "the checkout lacks v0.2.0") || strings.Contains(err.Error(), "nightly") {
		t.Errorf("a release tag missing from the checkout: %v", err)
	}
}

type pagedTags struct{ calls int }

func (p *pagedTags) Query(query string, vars map[string]any, out any) error {
	p.calls++
	page := `{"repository":{"refs":{"pageInfo":{"hasNextPage":true,"endCursor":"next"},"nodes":[{"name":"v0.1.0","target":{"oid":"c1"}}]}}}`
	if vars["after"] == "next" {
		page = `{"repository":{"refs":{"pageInfo":{"hasNextPage":false},"nodes":[{"name":"v0.2.0","target":{"oid":"t2","target":{"oid":"c2"}}}]}}}`
	}
	return json.Unmarshal([]byte(page), out)
}

func TestRemoteTags(t *testing.T) {
	api := &pagedTags{}
	tags, err := RemoteTags(api, "example/widget")
	if err != nil || tags["v0.1.0"] != "c1" || tags["v0.2.0"] != "c2" || api.calls != 2 {
		t.Fatalf("RemoteTags = %v %v after %d calls", tags, err, api.calls)
	}
}

func TestGhWriterReleaseUpdateCalls(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\ncase \"$*\" in\n" +
		"*'milestones/3 --jq'*) printf '%s' '{\"number\":3,\"title\":\"0.3.0\",\"state\":\"open\",\"description\":\"old\",\"open_issues\":2}' ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	w := ghWriter{repo: "example/widget"}
	ms, err := w.MilestoneState(3)
	if err != nil || ms.State != "open" || ms.Description != "old" || ms.Title != "0.3.0" {
		t.Fatalf("MilestoneState = %+v %v", ms, err)
	}
	for _, call := range []func() error{
		func() error { return w.AddLabel(15, "status:prereleased") },
		func() error { return w.SetIssueMilestone(15, 3) },
		func() error { return w.EditIssueBody(30, "views") },
		func() error { return w.SetMilestoneDescription(3, "generated") },
	} {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"api -X POST repos/example/widget/issues/15/labels -f labels[]=status:prereleased",
		"api -X PATCH repos/example/widget/issues/15 -F milestone=3",
		"api -X PATCH repos/example/widget/issues/30 -f body=views",
		"api -X PATCH repos/example/widget/milestones/3 -f description=generated",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("gh was not called with %q:\n%s", want, data)
		}
	}
}

func TestDeliveryCommentIsADeliveryNote(t *testing.T) {
	body := deliveryComment("example/widget", "v0.3.0", "v0.3.0-rc.1")
	if !IsDeliveryNote(body) || !IsProcessComment(body) || HasRemaining(body) {
		t.Errorf("the delivery comment is not read back as a delivery note:\n%s", body)
	}
}

func TestPlanningViewsLinks(t *testing.T) {
	body, err := PlanningViews(viewsText{Repo: "example/widget", Version: "0.3.0", Milestone: 3, Latest: "v0.3.0-rc.1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"**Next release: 0.3.0 (in rc, latest `v0.3.0-rc.1`)**: [milestone progress](https://github.com/example/widget/milestone/3)",
		"[milestone:0.3.0](https://github.com/example/widget/issues?q=is%3Aissue+milestone%3A0.3.0+sort%3Aupdated-desc)",
		"(https://github.com/example/widget/issues?q=is%3Aissue+is%3Aopen+label%3Astatus%3Aprereleased%2Cstatus%3Aawaiting-release)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("views lack %q:\n%s", want, body)
		}
	}
	none, err := PlanningViews(viewsText{Repo: "example/widget"})
	if err != nil || strings.Contains(none, "milestone:") || !strings.Contains(none, "no open version milestone") {
		t.Errorf("views without a next milestone:\n%s (%v)", none, err)
	}
}

func (f *fakeForge) AddLabel(n int, label string) error {
	if err := f.do(fmt.Sprintf("label #%d %s", n, label)); err != nil {
		return err
	}
	i := f.s.Issue(n)
	i.Labels = append(i.Labels, label)
	return nil
}

func (f *fakeForge) SetIssueMilestone(n, milestone int) error {
	if err := f.do(fmt.Sprintf("milestone #%d %d", n, milestone)); err != nil {
		return err
	}
	for _, m := range f.s.Milestones {
		if m.Number == milestone {
			f.s.Issue(n).Milestone = m.Title
			return nil
		}
	}
	return fmt.Errorf("no milestone %d", milestone)
}

func (f *fakeForge) EditIssueBody(n int, body string) error {
	if err := f.do(fmt.Sprintf("body #%d", n)); err != nil {
		return err
	}
	f.s.Issue(n).Body = body
	return nil
}

func (f *fakeForge) MilestoneState(number int) (*Milestone, error) {
	for _, m := range f.s.Milestones {
		if m.Number == number {
			c := m
			return &c, nil
		}
	}
	return nil, fmt.Errorf("no milestone %d", number)
}

func (f *fakeForge) SetMilestoneDescription(number int, text string) error {
	if err := f.do(fmt.Sprintf("describe milestone %d", number)); err != nil {
		return err
	}
	for i := range f.s.Milestones {
		if f.s.Milestones[i].Number == number {
			f.s.Milestones[i].Description = text
		}
	}
	return nil
}
