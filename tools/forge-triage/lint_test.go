package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type world struct {
	s        *Snapshot
	notes    []NoteRef
	releases map[string]Release
	cfg      LintConfig
	release  string
	offline  fstest.MapFS
	only     []string
	withSnap bool
}

type fakeContainment map[string]Release

func (f fakeContainment) FirstReleases([]Release) (map[string]Release, error) {
	return f, nil
}

func (f fakeContainment) HasCommit(sha string) bool { return !strings.HasPrefix(sha, "missing") }

func (w *world) Reachable(string) (map[string]bool, error) {
	reach := map[string]bool{}
	for _, p := range w.s.Pulls {
		reach[p.MergeCommit] = p.BaseRef == "main"
	}
	return reach, nil
}

func day(d int) time.Time { return time.Date(2026, 3, d, 0, 0, 0, 0, time.UTC) }

func dayp(d int) *time.Time { t := day(d); return &t }

func newWorld() *world {
	return &world{
		s: &Snapshot{
			Schema: SnapshotSchema, Repo: "example/widget", ObservedAt: day(20),
			Milestones: []Milestone{
				{Number: 1, Title: "1.0.0", State: "closed", ClosedAt: dayp(6)},
				{Number: 2, Title: "1.1.0", State: "open", Description: "Latest prerelease: v1.1.0-rc.1."},
			},
			Tags: []Tag{{Name: "v1.0.0", Commit: "t1", Date: day(5)}, {Name: "v1.1.0-rc.1", Commit: "t2", Date: day(10)}},
		},
		releases: map[string]Release{},
	}
}

func (w *world) issue(n int, state, milestone string, labels ...string) *Issue {
	i := Issue{Number: n, Title: "issue", State: state, Milestone: milestone, Labels: labels, CreatedAt: day(1), UpdatedAt: day(1)}
	if state == "closed" {
		i.StateReason = "completed"
		i.ClosedAt = dayp(12)
	}
	w.s.Issues = append(w.s.Issues, i)
	w.s.normalize()
	return w.s.Issue(n)
}

func (w *world) pr(n, issue int, release string, merged int) {
	commit, milestone := "c"+strings.Repeat("x", n), "1.1.0"
	if release != "" && release != Unreleased {
		r, _ := ParseReleaseTag(release)
		w.releases[commit] = r
		milestone = r.Version
	}
	w.s.Pulls = append(w.s.Pulls, Pull{Number: n, State: "merged", HeadRef: "branch", BaseRef: "main", MergeCommit: commit, MergedAt: dayp(merged), ClosingIssues: []int{issue}, Milestone: milestone, Labels: []string{}})
}

func (w *world) openPR(n int, issues ...int) *Pull {
	w.s.Pulls = append(w.s.Pulls, Pull{Number: n, State: "open", HeadRef: "branch", BaseRef: "main", References: issues, Milestone: "1.1.0", Labels: []string{}})
	return &w.s.Pulls[len(w.s.Pulls)-1]
}

func comment(i *Issue, d int, body string) {
	i.Comments = append(i.Comments, Comment{Body: body, CreatedAt: day(d)})
}

func (w *world) lint(t *testing.T) *LintResult {
	t.Helper()
	cfg := w.cfg
	if w.offline != nil {
		var s *Snapshot
		if w.withSnap {
			s = w.s
		}
		r, err := LintOffline(w.offline, "example/widget", w.only, s, &cfg)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	w.s.normalize()
	m, err := BuildReleaseMap(w.s, w.notes, fakeContainment(w.releases))
	if err != nil {
		t.Fatal(err)
	}
	if w.release != "" {
		r, err := LintRelease(w.s, m, w.notes, w.release, &cfg)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	pulls, err := PlanPullSync(w.s, m, w, PullOptions{Scope: "all", Main: "main"})
	if err != nil {
		t.Fatal(err)
	}
	return Lint(w.s, m, pulls, &cfg)
}

func has(r *LintResult, check string) *Finding {
	for i, f := range r.Findings {
		if f.Check == check {
			return &r.Findings[i]
		}
	}
	return nil
}

func fragment(n, link string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("## Status\n\n- **x** ([#" + n + "](https://github.com/example/widget/" + link + "/" + n + ")).\n")}
}

func note(version string, issues ...string) *fstest.MapFile {
	body := "# taba " + version + "\n\n## Status\n\n"
	for _, n := range issues {
		body += "- **x** ([#" + n + "](https://github.com/example/widget/issues/" + n + ")).\n"
	}
	return &fstest.MapFile{Data: []byte(body)}
}

var lintCases = []struct {
	check string
	pass  func(*world)
	fail  func(*world)
}{
	{"milestone-title",
		func(w *world) {},
		func(w *world) {
			w.s.Milestones = append(w.s.Milestones, Milestone{Number: 3, Title: "1.1.0-rc.1", State: "open"})
		}},
	{"milestone-version",
		func(w *world) { w.issue(1, "closed", "1.0.0"); w.pr(1, 1, "v1.0.0", 4) },
		func(w *world) { w.issue(1, "closed", "1.1.0"); w.pr(1, 1, "v1.0.0", 4) }},
	{"release-label",
		func(w *world) { w.issue(1, "closed", "1.1.0", labelPrereleased); w.pr(1, 1, "v1.1.0-rc.1", 9) },
		func(w *world) { w.issue(1, "closed", "1.1.0"); w.pr(1, 1, "v1.1.0-rc.1", 9) }},
	{"closed-unlinked",
		func(w *world) { w.issue(1, "closed", "1.0.0"); w.pr(1, 1, "v1.0.0", 4) },
		func(w *world) { w.issue(1, "closed", "") }},
	{"one-delivery-label",
		func(w *world) { w.issue(1, "open", "1.1.0", labelInProgress) },
		func(w *world) { w.issue(1, "open", "1.1.0", labelInProgress, labelAwaitingRelease) }},
	{"awaiting-release-tagged",
		func(w *world) { w.issue(1, "closed", "1.1.0", labelAwaitingRelease); w.pr(1, 1, Unreleased, 11) },
		func(w *world) { w.issue(1, "closed", "1.1.0", labelAwaitingRelease); w.pr(1, 1, "v1.1.0-rc.1", 9) }},
	{"delivery-label-state",
		func(w *world) { w.issue(1, "closed", "1.1.0", labelAwaitingRelease); w.pr(1, 1, Unreleased, 11) },
		func(w *world) { w.issue(1, "open", "1.1.0", labelAwaitingRelease); w.pr(1, 1, Unreleased, 11) }},
	{"prereleased-rc",
		func(w *world) { w.issue(1, "closed", "1.1.0", labelPrereleased); w.pr(1, 1, "v1.1.0-rc.1", 9) },
		func(w *world) { w.issue(1, "closed", "1.1.0", labelPrereleased); w.pr(1, 1, Unreleased, 11) }},
	{"released-milestone",
		func(w *world) { w.issue(1, "closed", "1.0.0"); w.pr(1, 1, "v1.0.0", 4) },
		func(w *world) { w.issue(1, "open", "1.0.0", labelInProgress) }},
	{"remaining-stated",
		func(w *world) {
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			w.pr(1, 1, Unreleased, 11)
			comment(i, 12, "Slice one merged.\n\nRemaining:\n- docs")
		},
		func(w *world) {
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			w.pr(1, 1, Unreleased, 11)
			comment(i, 13, "Work claim: issue-1-x. Expires: 2026-03-30T00:00:00Z")
		}},
	{"delivery-note-remaining",
		func(w *world) {
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			w.pr(1, 1, Unreleased, 11)
			comment(i, 12, "Delivery checkpoint: #1 is merged.\n\nRemaining:\n- #9")
		},
		func(w *world) {
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			w.pr(1, 1, Unreleased, 11)
			comment(i, 12, "Delivery checkpoint: #1 is merged.")
		}},
	{"looks-finished",
		func(w *world) {
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			w.pr(1, 1, "v1.1.0-rc.1", 9)
			comment(i, 13, "Work claim: issue-1-x. Expires: 2026-03-30T00:00:00Z")
		},
		func(w *world) { w.issue(1, "open", "1.1.0", labelInProgress); w.pr(1, 1, "v1.1.0-rc.1", 9) }},
	{"planning-milestone",
		func(w *world) {
			w.issue(1, "open", "1.1.0", "planning:human")
			w.issue(2, "open", "", "planning:human", labelInternalTooling)
		},
		func(w *world) { w.issue(1, "open", "", "planning:human") }},
	{"internal-tooling-milestone",
		func(w *world) { w.issue(1, "open", "", labelInternalTooling) },
		func(w *world) { w.issue(1, "open", "1.1.0", labelInternalTooling) }},
	{"planning-comment",
		func(w *world) { i := w.issue(1, "open", "1.1.0"); comment(i, 2, "Planning: target `1.1.0`") },
		func(w *world) {
			i := w.issue(1, "open", "1.1.0")
			comment(i, 2, "Planning: target `1.1.0`")
			comment(i, 3, "Planning: target `1.2.0`")
		}},
	{"in-progress-label",
		func(w *world) {
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			comment(i, 13, "Work claim: issue-1-x.")
		},
		func(w *world) { i := w.issue(1, "open", "1.1.0"); comment(i, 13, "Work claim: issue-1-x.") }},
	{"claim-expired",
		func(w *world) {
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			comment(i, 13, "Claim: device-1 / issue-1-x. Expires: 2026-03-30T00:00:00Z")
		},
		func(w *world) {
			i := w.issue(1, "open", "1.1.0", labelInProgress)
			comment(i, 13, "Claim: device-1 / issue-1-x. Expires: 2026-03-15T00:00:00Z")
		}},
	{"milestone-state",
		func(w *world) {},
		func(w *world) { w.s.Milestones[1].State, w.s.Milestones[1].ClosedAt = "closed", dayp(15) }},
	{"milestone-description",
		func(w *world) {},
		func(w *world) { w.s.Milestones[1].Description = "Release 1.1.0." }},
	{"pull-milestone",
		func(w *world) { w.issue(1, "closed", "1.0.0"); w.pr(1, 1, "v1.0.0", 4) },
		func(w *world) {
			w.issue(1, "closed", "1.0.0")
			w.pr(1, 1, "v1.0.0", 4)
			w.s.Pulls[0].Milestone = "1.1.0"
		}},
	{"pull-labels",
		func(w *world) { w.issue(1, "closed", "1.0.0"); w.pr(1, 1, "v1.0.0", 4) },
		func(w *world) {
			w.issue(1, "closed", "1.0.0")
			w.pr(1, 1, "v1.0.0", 4)
			w.s.Pulls[0].Labels = []string{"planning:human"}
		}},
	{"pull-undecided",
		func(w *world) { w.issue(1, "open", "1.1.0"); w.openPR(9, 1) },
		func(w *world) { w.openPR(9) }},
	{"release-milestone",
		func(w *world) {
			w.release = "v1.1.0-rc.1"
			w.issue(1, "open", "1.1.0", labelPrereleased)
			w.notes = []NoteRef{{Issue: 1, File: "1.1.0-rc.1.md", Release: "1.1.0-rc.1", Version: "1.1.0"}}
		},
		func(w *world) {
			w.release = "v1.1.0"
			w.issue(1, "open", "1.0.0", labelPrereleased)
			w.notes = []NoteRef{{Issue: 1, File: "1.1.0-rc.1.md", Release: "1.1.0-rc.1", Version: "1.1.0"}}
		}},
	{"release-unaccounted",
		func(w *world) {
			w.release = "v1.1.0"
			w.issue(1, "open", "1.1.0", labelPrereleased)
			w.issue(2, "open", "1.1.0", labelInProgress)
			w.notes = []NoteRef{{Issue: 1, File: "1.1.0.md", Release: "1.1.0", Version: "1.1.0"}}
		},
		func(w *world) {
			w.release = "v1.1.0"
			w.issue(1, "open", "1.1.0", labelPrereleased)
			w.issue(2, "closed", "1.1.0")
			w.notes = []NoteRef{{Issue: 1, File: "1.1.0.md", Release: "1.1.0", Version: "1.1.0"}}
		}},
	{"fragment-issue",
		func(w *world) { w.offline = fstest.MapFS{"unreleased/5-x.md": fragment("5", "issues")} },
		func(w *world) { w.offline = fstest.MapFS{"unreleased/5-x.md": fragment("5", "pull")} }},
	{"fragment-unknown",
		func(w *world) {
			w.issue(5, "open", "1.1.0")
			w.withSnap = true
			w.offline = fstest.MapFS{"unreleased/5-x.md": fragment("5", "issues")}
		},
		func(w *world) {
			w.withSnap = true
			w.offline = fstest.MapFS{"unreleased/5-x.md": fragment("5", "issues")}
		}},
	{"notes-one-version",
		func(w *world) {
			w.cfg.HistoryCutoff = &HistoryCutoff{Date: "2026-03-01", Version: "1.1.0", Reason: "before the contract"}
			w.offline = fstest.MapFS{
				"1.0.0.md":          note("1.0.0", "5"),
				"1.1.0-rc.1.md":     note("1.1.0-rc.1", "5", "6"),
				"unreleased/6-x.md": fragment("6", "issues"),
			}
		},
		func(w *world) {
			w.offline = fstest.MapFS{
				"1.0.0.md":          note("1.0.0", "5"),
				"1.1.0.md":          note("1.1.0"),
				"unreleased/5-x.md": fragment("5", "issues"),
			}
		}},
}

func TestEveryCheckHasPassingAndFailingFixtures(t *testing.T) {
	covered := map[string]bool{}
	for _, c := range lintCases {
		covered[c.check] = true
		t.Run(c.check, func(t *testing.T) {
			w := newWorld()
			c.pass(w)
			if f := has(w.lint(t), c.check); f != nil {
				t.Errorf("passing fixture reports %+v", *f)
			}
			w = newWorld()
			c.fail(w)
			if has(w.lint(t), c.check) == nil {
				t.Errorf("failing fixture reports nothing for %s", c.check)
			}
		})
	}
	for _, c := range Checks {
		if !covered[c.ID] {
			t.Errorf("check %s has no fixtures", c.ID)
		}
	}
}

func TestPassingWorldIsClean(t *testing.T) {
	w := newWorld()
	w.issue(1, "closed", "1.0.0")
	w.pr(1, 1, "v1.0.0", 4)
	i := w.issue(2, "closed", "1.1.0", labelPrereleased, "planning:human")
	w.pr(2, 2, "v1.1.0-rc.1", 9)
	comment(i, 3, "Planning: target `1.1.0`")
	w.issue(3, "closed", "1.1.0", labelAwaitingRelease)
	w.pr(3, 3, Unreleased, 15)
	j := w.issue(4, "open", "1.1.0", labelInProgress)
	w.pr(4, 4, "v1.1.0-rc.1", 9)
	comment(j, 14, "Delivery checkpoint: the first slice is merged.\n\nRemaining:\n- docs")
	k := w.issue(5, "closed", "1.1.0", labelAwaitingRelease)
	w.pr(5, 5, Unreleased, 16)
	comment(k, 17, "Claim: device-1. State: released. Expires: 2026-03-18T00:00:00Z")
	if r := w.lint(t); len(r.Findings) != 0 {
		t.Errorf("findings in a world that keeps the contract: %+v", r.Findings)
	}
}

func TestReleaseGateWarnsForAnRC(t *testing.T) {
	w := newWorld()
	w.release = "v1.1.0-rc.1"
	w.issue(1, "open", "1.0.0", labelPrereleased)
	w.notes = []NoteRef{{Issue: 1, File: "1.1.0-rc.1.md", Release: "1.1.0-rc.1", Version: "1.1.0"}}
	r := w.lint(t)
	if f := has(r, "release-milestone"); f == nil || f.Severity != Warning || r.Errors() != 0 {
		t.Errorf("rc gate = %+v, want a warning and no errors", r.Findings)
	}
	w.release = "v1.1.0"
	if r := w.lint(t); r.Errors() == 0 {
		t.Error("stable gate must fail on the same finding")
	}
	w.release = "v1.1.0-rc.1"
	w.notes = []NoteRef{{Issue: 1, File: "1.1.0-rc.2.md", Release: "1.1.0-rc.2", Version: "1.1.0"}}
	r, err := LintRelease(w.s, &ReleaseMap{}, w.notes, w.release, &LintConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if f := has(r, "release-milestone"); f == nil || f.Issue != 0 || f.Severity != Warning {
		t.Errorf("a later rc's notes do not belong to an earlier tag: %+v", r.Findings)
	}
}

func TestExclusionsAreCountedNotSilent(t *testing.T) {
	w := newWorld()
	w.issue(1, "closed", "")
	w.s.Issues[0].ClosedAt = dayp(2)
	w.issue(2, "open", "", "planning:human")
	w.cfg = LintConfig{
		HistoryCutoff: &HistoryCutoff{Date: "2026-03-05", Version: "1.0.0", Reason: "before the contract"},
		Exclusions:    []Exclusion{{Issue: 2, Checks: []string{"planning-milestone"}, Date: "2026-03-20", Reason: "the planner decides"}},
	}
	r := w.lint(t)
	if len(r.Findings) != 0 {
		t.Errorf("findings = %+v", r.Findings)
	}
	var out strings.Builder
	WriteLint(&out, r)
	for _, want := range []string{"1 by history cutoff 2026-03-05: before the contract", "1 by exclusion #2 (2026-03-20): the planner decides"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}

func TestLintConfigValidates(t *testing.T) {
	for name, body := range map[string]string{
		"undated":       `{"exclusions":[{"issue":1,"reason":"r"}]}`,
		"no reason":     `{"exclusions":[{"issue":1,"date":"2026-01-01"}]}`,
		"no subject":    `{"exclusions":[{"date":"2026-01-01","reason":"r"}]}`,
		"two subjects":  `{"exclusions":[{"issue":1,"pull":2,"date":"2026-01-01","reason":"r"}]}`,
		"unknown check": `{"exclusions":[{"issue":1,"checks":["nope"],"date":"2026-01-01","reason":"r"}]}`,
		"unknown field": `{"exclusion":[]}`,
		"cutoff":        `{"history_cutoff":{"date":"2026-01-01","reason":"r"}}`,
	} {
		path := t.TempDir() + "/lint.json"
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadLintConfig(path, true); err == nil {
			t.Errorf("%s: accepted %s", name, body)
		}
	}
	if _, err := ReadLintConfig("lint.json", true); err != nil {
		t.Errorf("the committed lint.json: %v", err)
	}
}

func TestOfflineChecksOnlyTheGivenFiles(t *testing.T) {
	fsys := fstest.MapFS{
		"unreleased/5-x.md": fragment("5", "pull"),
		"unreleased/6-y.md": fragment("6", "issues"),
	}
	r, err := LintOffline(fsys, "example/widget", []string{"unreleased/6-y.md"}, nil, &LintConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) != 0 {
		t.Errorf("another change's fragment blocked the commit: %+v", r.Findings)
	}
}

func TestChecksTableInReadme(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range Checks {
		row := "| `" + c.ID + "` | " + c.Rule + " | " + string(c.Severity) + " | " + c.Summary + " |"
		if !strings.Contains(string(readme), row) {
			t.Errorf("README.md lacks the row\n%s", row)
		}
	}
}

func TestMoreFailingBranches(t *testing.T) {
	for name, c := range map[string]struct {
		check string
		fail  func(*world)
	}{
		"open released milestone": {"released-milestone", func(w *world) { w.s.Milestones[0].State, w.s.Milestones[0].ClosedAt = "open", nil }},
		"released with a release label": {"release-label", func(w *world) {
			w.issue(1, "closed", "1.0.0", labelAwaitingRelease)
			w.pr(1, 1, "v1.0.0", 4)
		}},
		"closed in no tag without a label": {"release-label", func(w *world) {
			w.issue(1, "closed", "1.1.0")
			w.pr(1, 1, Unreleased, 11)
		}},
		"closed with status:in-progress": {"delivery-label-state", func(w *world) {
			w.issue(1, "closed", "1.1.0", labelInProgress)
			w.pr(1, 1, Unreleased, 11)
		}},
		"release label without a milestone": {"delivery-label-state", func(w *world) {
			w.issue(1, "closed", "", labelAwaitingRelease)
			w.pr(1, 1, Unreleased, 11)
		}},
		"release label on a not planned issue": {"delivery-label-state", func(w *world) {
			w.issue(1, "closed", "1.1.0", labelAwaitingRelease).StateReason = "not_planned"
		}},
		"prereleased but complete only in a later version's rc": {"prereleased-rc", func(w *world) {
			w.issue(1, "closed", "1.0.0", labelPrereleased)
			w.pr(1, 1, "v1.1.0-rc.1", 9)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			c.fail(w)
			if has(w.lint(t), c.check) == nil {
				t.Errorf("no %s finding", c.check)
			}
		})
	}
}

func TestOneVersionChecksOnlyTouchedIssues(t *testing.T) {
	fsys := fstest.MapFS{
		"1.0.0.md":          note("1.0.0", "5"),
		"1.1.0.md":          note("1.1.0", "5"),
		"unreleased/6-y.md": fragment("6", "issues"),
	}
	r, err := LintOffline(fsys, "example/widget", []string{"unreleased/6-y.md"}, nil, &LintConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if has(r, "notes-one-version") != nil {
		t.Errorf("an issue the commit does not touch blocked it: %+v", r.Findings)
	}
	r, err = LintOffline(fsys, "example/widget", []string{"1.1.0.md"}, nil, &LintConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if has(r, "notes-one-version") == nil {
		t.Error("the touched notes file's issue is not checked")
	}
}

func TestReleaseGateWithoutIssueLinksWarnsForAnRC(t *testing.T) {
	w := newWorld()
	w.issue(2, "closed", "1.1.0")
	for tag, errors := range map[string]int{"v1.1.0-rc.1": 0, "v1.1.0": 2} {
		w.release = tag
		r := w.lint(t)
		if r.Errors() != errors || has(r, "release-milestone") == nil {
			t.Errorf("%s: %d errors, findings %+v", tag, r.Errors(), r.Findings)
		}
		if tag == "v1.1.0" && has(r, "release-unaccounted") == nil {
			t.Errorf("%s: the delivered #2 is not reported", tag)
		}
	}
}

func TestReleaseGateIgnoresOtherTags(t *testing.T) {
	w := newWorld()
	w.release = "v1.1.0-beta.1"
	if r := w.lint(t); len(r.Findings) != 0 || !strings.Contains(r.Mode, "nothing to gate") {
		t.Errorf("result = %+v", r)
	}
}

func TestLintCommandStagedHook(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if _, err := (Git{Dir: repo}).run(args...); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	unreleased := filepath.Join(repo, notesDir, "unreleased")
	if err := os.MkdirAll(unreleased, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(unreleased, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		var out strings.Builder
		err := runEnv(append([]string{"lint", "-offline", "-staged", "-git", repo, "-repo", "example/widget"}, args...), &out, env{api: refuseNetwork{t}, now: fixedNow})
		return out.String(), err
	}
	write("589-x.md", string(fragment("589", "pull").Data))
	if out, err := run(); err != nil || out != "" {
		t.Fatalf("nothing staged: out %q, err %v", out, err)
	}
	write("7-ok.md", string(fragment("7", "issues").Data))
	git("add", filepath.Join(notesDir, "unreleased", "7-ok.md"))
	if out, err := run(); err != nil || !strings.Contains(out, "0 error(s)") {
		t.Fatalf("a good staged fragment beside an unstaged bad one: out %q, err %v", out, err)
	}
	git("add", filepath.Join(notesDir, "unreleased", "589-x.md"))
	out, err := run()
	if err == nil || !strings.Contains(out, "589-x.md") || !strings.Contains(out, "fragment-issue") {
		t.Fatalf("a bad staged fragment: out %q, err %v", out, err)
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	if _, err := run("-config", missing); err == nil || !strings.Contains(err.Error(), "open "+missing+":") {
		t.Fatalf("an explicit missing -config must fail naming %s, got %v", missing, err)
	}
	config := filepath.Join(t.TempDir(), "lint.json")
	if err := os.WriteFile(config, []byte(`{"exclusions":[{"issue":0,"milestone":"x","date":"2026-01-01","reason":"r"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run("-config", config); err == nil {
		t.Fatal("want the fragment still failing")
	}
	if err := os.WriteFile(config, []byte(`{"exclusions":[{"milestone":"x","date":"bad","reason":"r"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run("-config", config); err == nil || !strings.HasPrefix(err.Error(), config+": ") {
		t.Fatalf("an absolute -config must be read from its own path, got %v", err)
	}
}
