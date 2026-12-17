package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

type Check struct {
	ID       string
	Rule     string
	Severity Severity
	Summary  string
}

var Checks = []Check{
	{"milestone-title", "1", Error, "A milestone names a release version X.Y.Z; no rc milestones."},
	{"milestone-version", "2", Error, "An issue whose completed work is in a published tag has that version's milestone."},
	{"closed-before-stable", "3", Error, "An issue closes as completed only when a stable release contains its work."},
	{"closed-unlinked", "3", Warning, "An issue closed as completed has a merged PR or a release note."},
	{"one-delivery-label", "3", Error, "An open issue carries at most one delivery label."},
	{"awaiting-release-tagged", "3", Error, "status:awaiting-release means the work is in no published tag."},
	{"delivery-label-open", "4", Error, "status:awaiting-release and status:prereleased only on open issues with a milestone."},
	{"prereleased-rc", "4", Error, "status:prereleased needs a published rc of the milestone's version that contains the work."},
	{"released-milestone", "5", Error, "A released milestone is closed and holds no open issues."},
	{"remaining-stated", "6", Warning, "An open issue with merged slices states what remains, or carries a delivery label."},
	{"delivery-note-remaining", "6", Warning, "A delivery note that keeps an issue open contains a Remaining: list."},
	{"looks-finished", "6", Warning, "An open issue whose merged slices are all released, with no claim and nothing remaining, looks finished."},
	{"planning-milestone", "7", Warning, "planning:* labels need a milestone."},
	{"planning-comment", "7", Warning, "An issue has at most one planning comment."},
	{"in-progress-label", "8", Warning, "An issue with a claim or merged slices carries status:in-progress until its acceptance is merged."},
	{"claim-expired", "8", Warning, "A work claim is not expired."},
	{"milestone-state", "9", Error, "A version's milestone is open until its stable tag is published."},
	{"milestone-description", "9", Error, "A prereleased milestone's description names its latest prerelease."},

	{"release-milestone", "2", Error, "Every issue the tag's release notes name has the tag's version as milestone (an rc warns)."},
	{"release-unaccounted", "5", Error, "Every delivered issue in the tag's milestone is named by its release notes (an rc warns)."},

	{"fragment-issue", "offline", Error, "An unreleased fragment is named <issue>-<slug>.md and links that issue."},
	{"fragment-unknown", "offline", Error, "An unreleased fragment names an existing issue (only with -snapshot)."},
	{"notes-one-version", "offline", Error, "Release notes and fragments do not name the same issue for two versions."},
}

func checkByID(id string) Check {
	for _, c := range Checks {
		if c.ID == id {
			return c
		}
	}
	panic("unknown check " + id)
}

type Finding struct {
	Check     string   `json:"check"`
	Rule      string   `json:"rule"`
	Severity  Severity `json:"severity"`
	Issue     int      `json:"issue,omitempty"`
	Milestone string   `json:"milestone,omitempty"`
	File      string   `json:"file,omitempty"`
	Message   string   `json:"message"`
	Fix       string   `json:"fix"`
}

func (f Finding) Subject() string {
	switch {
	case f.Issue != 0:
		return fmt.Sprintf("#%d", f.Issue)
	case f.Milestone != "":
		return "milestone " + f.Milestone
	}
	return f.File
}

type LintConfig struct {
	HistoryCutoff *HistoryCutoff `json:"history_cutoff,omitempty"`
	Exclusions    []Exclusion    `json:"exclusions,omitempty"`
}

type HistoryCutoff struct {
	Date    string `json:"date"`
	Version string `json:"version"`
	Reason  string `json:"reason"`
}

type Exclusion struct {
	Issue     int      `json:"issue,omitempty"`
	Milestone string   `json:"milestone,omitempty"`
	Checks    []string `json:"checks"`
	Date      string   `json:"date"`
	Reason    string   `json:"reason"`
}

func (e Exclusion) label() string {
	subject := e.Milestone
	if e.Issue != 0 {
		subject = fmt.Sprintf("#%d", e.Issue)
	}
	return fmt.Sprintf("%s (%s): %s", subject, e.Date, e.Reason)
}

func ReadLintConfig(path string, required bool) (*LintConfig, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !required {
		return &LintConfig{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c LintConfig
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, c.validate(path)
}

func (c *LintConfig) validate(path string) error {
	date := func(s string) error {
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return fmt.Errorf("%s: date %q: use YYYY-MM-DD", path, s)
		}
		return nil
	}
	if h := c.HistoryCutoff; h != nil {
		if err := date(h.Date); err != nil {
			return err
		}
		if _, ok := ParseNoteVersion(h.Version); !ok || h.Reason == "" {
			return fmt.Errorf("%s: history_cutoff needs a version X.Y.Z and a reason", path)
		}
	}
	for _, e := range c.Exclusions {
		if err := date(e.Date); err != nil {
			return err
		}
		if e.Reason == "" || (e.Issue == 0) == (e.Milestone == "") {
			return fmt.Errorf("%s: an exclusion names one issue or one milestone, a date and a reason", path)
		}
		for _, id := range e.Checks {
			found := false
			for _, ch := range Checks {
				found = found || ch.ID == id
			}
			if !found {
				return fmt.Errorf("%s: exclusion %s names unknown check %q", path, e.label(), id)
			}
		}
	}
	return nil
}

type LintResult struct {
	Mode     string         `json:"mode"`
	Findings []Finding      `json:"findings"`
	Excluded map[string]int `json:"excluded,omitempty"`
}

func (r *LintResult) Errors() int {
	n := 0
	for _, f := range r.Findings {
		if f.Severity == Error {
			n++
		}
	}
	return n
}

type linter struct {
	cfg    *LintConfig
	cutoff time.Time
	out    *LintResult

	issueClosed     map[int]*time.Time
	milestoneClosed map[string]*time.Time
}

func newLinter(mode string, cfg *LintConfig, s *Snapshot) *linter {
	l := &linter{cfg: cfg, out: &LintResult{Mode: mode, Findings: []Finding{}, Excluded: map[string]int{}}, issueClosed: map[int]*time.Time{}, milestoneClosed: map[string]*time.Time{}}
	if cfg.HistoryCutoff != nil {
		l.cutoff, _ = time.Parse("2006-01-02", cfg.HistoryCutoff.Date)
	}
	if s != nil {
		for i := range s.Issues {
			if !s.Issues[i].Open() {
				l.issueClosed[s.Issues[i].Number] = s.Issues[i].ClosedAt
			}
		}
		for _, m := range s.Milestones {
			if m.State == "closed" {
				l.milestoneClosed[m.Title] = m.ClosedAt
			}
		}
	}
	return l
}

func (l *linter) add(f Finding) {
	c := checkByID(f.Check)
	f.Rule = c.Rule
	if f.Severity == "" {
		f.Severity = c.Severity
	}
	for _, e := range l.cfg.Exclusions {
		if (e.Issue != 0 && e.Issue == f.Issue) || (e.Milestone != "" && e.Milestone == f.Milestone && f.Issue == 0) {
			if len(e.Checks) == 0 || containsString(e.Checks, f.Check) {
				l.out.Excluded["exclusion "+e.label()]++
				return
			}
		}
	}
	if !l.cutoff.IsZero() {
		closed := l.issueClosed[f.Issue]
		if f.Issue == 0 && f.Milestone != "" {
			closed = l.milestoneClosed[f.Milestone]
		}
		if closed != nil && closed.Before(l.cutoff) {
			l.out.Excluded["history cutoff "+l.cfg.HistoryCutoff.Date+": "+l.cfg.HistoryCutoff.Reason]++
			return
		}
	}
	l.out.Findings = append(l.out.Findings, f)
}

func (l *linter) result() *LintResult {
	sort.SliceStable(l.out.Findings, func(i, j int) bool {
		a, b := l.out.Findings[i], l.out.Findings[j]
		if a.Severity != b.Severity {
			return a.Severity == Error
		}
		if a.Issue != b.Issue {
			return a.Issue < b.Issue
		}
		if a.Milestone != b.Milestone {
			return a.Milestone < b.Milestone
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Check < b.Check
	})
	return l.out
}

func containsString(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

var versionTitle = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func Completion(e *Entry) (Release, bool) {
	var last *Release
	for _, sl := range e.Slices {
		if sl.Release == "" {
			continue
		}
		r, ok := ParseReleaseTag(sl.Release)
		if !ok {
			return Release{}, false
		}
		if last == nil || last.Less(r) {
			last = &r
		}
	}
	if last == nil && e.Notes != nil && e.Forge == nil {
		for _, f := range e.Notes.Files {
			r, ok := ParseNoteVersion(strings.TrimSuffix(f, ".md"))
			if !ok {
				return Release{}, false
			}
			if last == nil || last.Less(r) {
				r.Name = "v" + r.Name
				last = &r
			}
		}
	}
	if last == nil {
		return Release{}, false
	}
	return *last, true
}

func Lint(s *Snapshot, m *ReleaseMap, cfg *LintConfig) *LintResult {
	l := newLinter("full", cfg, s)
	stable := func(version string) bool { return m.HasRelease("v" + version) }
	latestRC := map[string]Release{}
	for _, name := range m.Releases {
		r, _ := ParseReleaseTag(name)
		if !r.Stable() {
			latestRC[r.Version] = r
		}
	}

	for _, ms := range s.Milestones {
		if !versionTitle.MatchString(ms.Title) {
			l.add(Finding{Check: "milestone-title", Milestone: ms.Title, Message: fmt.Sprintf("milestone %q is not a release version X.Y.Z", ms.Title), Fix: "rename it to the version it targets, or move its issues to a version milestone and close it"})
			continue
		}
		switch {
		case stable(ms.Title) && ms.State == "open":
			l.add(Finding{Check: "released-milestone", Milestone: ms.Title, Message: fmt.Sprintf("v%s is published but its milestone is open", ms.Title), Fix: "close the open issues it still holds or move them out (the release aftermath, #712), then close the milestone"})
		case !stable(ms.Title) && ms.State == "closed":
			if _, rc := latestRC[ms.Title]; rc || ms.OpenIssues > 0 {
				l.add(Finding{Check: "milestone-state", Milestone: ms.Title, Message: fmt.Sprintf("milestone is closed but v%s is not published", ms.Title), Fix: "reopen it until the stable tag is published"})
			}
		}
		if rc, ok := latestRC[ms.Title]; ok && !stable(ms.Title) && !strings.Contains(ms.Description, strings.TrimPrefix(rc.Name, "v")) {
			l.add(Finding{Check: "milestone-description", Milestone: ms.Title, Message: fmt.Sprintf("the description does not name the latest prerelease %s", rc.Name), Fix: "update the milestone description to name " + rc.Name})
		}
	}

	for i := range s.Issues {
		issue := &s.Issues[i]
		e := m.Entry(issue.Number)
		lintIssue(l, s, m, issue, e, stable)
	}
	return l.result()
}

func lintIssue(l *linter, s *Snapshot, m *ReleaseMap, issue *Issue, e *Entry, stable func(string) bool) {
	n := issue.Number
	delivery := 0
	for _, label := range []string{labelInProgress, labelAwaitingRelease, labelPrereleased} {
		if issue.HasLabel(label) {
			delivery++
		}
	}
	awaiting, pre := issue.HasLabel(labelAwaitingRelease), issue.HasLabel(labelPrereleased)
	completion, released := Completion(e)
	merged := len(e.Slices) > 0
	claim := issue.ActiveClaim()

	completed := e.Delivery == DeliveryShipped || e.Delivery == DeliveryClosedEarly || awaiting || pre
	if completed && released && issue.Milestone != completion.Version {
		l.add(Finding{Check: "milestone-version", Issue: n, Message: fmt.Sprintf("work completed in %s, milestone is %s", completion.Name, orNone(issue.Milestone)), Fix: "set milestone " + completion.Version})
	}

	if !issue.Open() {
		if issue.StateReason == "completed" || issue.StateReason == "" {
			switch e.Delivery {
			case DeliveryClosedEarly:
				l.add(Finding{Check: "closed-before-stable", Issue: n, Message: fmt.Sprintf("closed as completed, but its work (%s) is in no stable release", orDash(e.Release)), Fix: "reopen it with status:awaiting-release or status:prereleased until the stable release"})
			case DeliveryClosedUnlinked:
				l.add(Finding{Check: "closed-unlinked", Issue: n, Message: "closed as completed with no merged PR or release note", Fix: "link the delivering PR, or close it as not planned"})
			}
		}
		if awaiting || pre {
			l.add(Finding{Check: "delivery-label-open", Issue: n, Message: "a closed issue carries a release-wait label", Fix: "remove status:awaiting-release / status:prereleased"})
		}
		return
	}

	if delivery > 1 {
		l.add(Finding{Check: "one-delivery-label", Issue: n, Message: "carries " + strings.Join(deliveryLabels(issue), ", "), Fix: "keep the one label that matches its state"})
	}
	if (awaiting || pre) && issue.Milestone == "" {
		l.add(Finding{Check: "delivery-label-open", Issue: n, Message: "a release-wait label without a milestone", Fix: "set the milestone of the version that will ship it"})
	}
	if awaiting && released {
		l.add(Finding{Check: "awaiting-release-tagged", Issue: n, Message: "status:awaiting-release, but its work is in " + completion.Name, Fix: "relabel status:prereleased (rc) or close it (stable)"})
	}
	if pre && !(released && completion.Stable()) && !(released && completion.Version == issue.Milestone) {
		why := "its work is in no published rc"
		if released {
			why = fmt.Sprintf("its work is complete in %s, not in an rc of %s", completion.Name, orNone(issue.Milestone))
		}
		l.add(Finding{Check: "prereleased-rc", Issue: n, Message: "status:prereleased, but " + why, Fix: "use status:awaiting-release until an rc of the milestone's version contains it"})
	}
	if issue.Milestone != "" && stable(issue.Milestone) {
		l.add(Finding{Check: "released-milestone", Issue: n, Milestone: issue.Milestone, Message: fmt.Sprintf("open in released milestone %s", issue.Milestone), Fix: "close it if v" + issue.Milestone + " contains its whole acceptance; otherwise state what remains and move it out"})
	}

	if merged && !awaiting && !pre {
		lastMerge := lastMerged(e)
		remaining := false
		for _, c := range issue.Comments {
			if c.CreatedAt.After(lastMerge) && HasRemaining(c.Body) {
				remaining = true
			}
		}
		note := issue.LastDeliveryNote()
		allReleased := released
		for _, sl := range e.Slices {
			if sl.Release == Unreleased {
				allReleased = false
			}
		}
		switch {
		case remaining:
		case note != nil && IsDeliveryNote(note.Body) && note.CreatedAt.After(lastMerge):
			l.add(Finding{Check: "delivery-note-remaining", Issue: n, Message: fmt.Sprintf("the delivery note of %s keeps it open without a Remaining: list", note.CreatedAt.Format("2006-01-02")), Fix: "add a Remaining: list (linked issues where scope moved), or close it with the stable release"})
		case allReleased && claim == nil:
			l.add(Finding{Check: "looks-finished", Issue: n, Message: fmt.Sprintf("all merged slices are in %s or earlier, no active claim, nothing stated as remaining", completion.Name), Fix: "verify and close, or state what remains"})
		default:
			l.add(Finding{Check: "remaining-stated", Issue: n, Message: "merged slices, but no comment since the last one states what remains", Fix: "add a Remaining: list, or label status:awaiting-release if the acceptance is complete"})
		}
	}

	hasPlanning := false
	for _, label := range issue.Labels {
		hasPlanning = hasPlanning || strings.HasPrefix(label, planningPrefix)
	}
	if hasPlanning && issue.Milestone == "" {
		l.add(Finding{Check: "planning-milestone", Issue: n, Message: "a planning label without a milestone", Fix: "the planner sets the milestone or removes the label"})
	}
	if pc := issue.PlanningComments(); len(pc) > 1 {
		l.add(Finding{Check: "planning-comment", Issue: n, Message: fmt.Sprintf("%d planning comments", len(pc)), Fix: "keep one planning comment and edit it"})
	}

	if (claim != nil || merged) && delivery == 0 {
		l.add(Finding{Check: "in-progress-label", Issue: n, Message: "work has started (a claim or merged slice) but it has no delivery label", Fix: "label status:in-progress"})
	}
	if claim != nil && claim.Expires != nil && claim.Expires.Before(s.ObservedAt) {
		l.add(Finding{Check: "claim-expired", Issue: n, Message: "its work claim expired " + claim.Expires.Format(time.RFC3339), Fix: "renew or release the claim (ask its owner)"})
	}
}

func deliveryLabels(issue *Issue) []string {
	var out []string
	for _, l := range issue.Labels {
		if l == labelInProgress || l == labelAwaitingRelease || l == labelPrereleased {
			out = append(out, l)
		}
	}
	return out
}

func lastMerged(e *Entry) time.Time {
	var t time.Time
	for _, sl := range e.Slices {
		if sl.MergedAt != nil && sl.MergedAt.After(t) {
			t = *sl.MergedAt
		}
	}
	return t
}

func LintRelease(s *Snapshot, m *ReleaseMap, notes []NoteRef, tag string, cfg *LintConfig) (*LintResult, error) {
	rel, ok := ParseReleaseTag(tag)
	if !ok {
		return &LintResult{Mode: "release " + tag + ": not a vX.Y.Z or vX.Y.Z-rc.N release tag, nothing to gate", Findings: []Finding{}}, nil
	}
	l := newLinter("release "+tag, cfg, nil)
	severity := Error
	if !rel.Stable() {
		severity = Warning
	}
	named := map[int]string{}
	for _, r := range notes {
		nr, ok := ParseNoteVersion(r.Release)
		if !ok || nr.Version != rel.Version || rel.Less(nr) {
			continue
		}
		if _, seen := named[r.Issue]; !seen {
			named[r.Issue] = r.File
		}
	}
	if len(named) == 0 {
		l.add(Finding{Check: "release-milestone", Severity: severity, Milestone: rel.Version, Message: fmt.Sprintf("no %s release note links an issue", rel.Version), Fix: "link the issue each entry delivers, next to its PR"})
	}
	for n, file := range named {
		issue := s.Issue(n)
		if issue == nil {
			l.add(Finding{Check: "release-milestone", Severity: severity, Issue: n, File: file, Message: fmt.Sprintf("%s names #%d, which is not an issue", file, n), Fix: "link the issue the change belongs to"})
			continue
		}
		if issue.Milestone != rel.Version {
			l.add(Finding{Check: "release-milestone", Severity: severity, Issue: n, File: file, Message: fmt.Sprintf("%s names it, milestone is %s", file, orNone(issue.Milestone)), Fix: "set milestone " + rel.Version + " (the first containing version)"})
		}
	}
	for i := range s.Issues {
		issue := &s.Issues[i]
		if issue.Milestone != rel.Version {
			continue
		}
		if _, ok := named[issue.Number]; ok {
			continue
		}
		var state string
		switch {
		case !issue.Open() && issue.StateReason != "not_planned" && issue.StateReason != "duplicate":
			state = "closed as completed"
		case issue.HasLabel(labelAwaitingRelease):
			state = labelAwaitingRelease
		case issue.HasLabel(labelPrereleased):
			state = labelPrereleased
		}
		if state != "" {
			l.add(Finding{Check: "release-unaccounted", Severity: severity, Issue: issue.Number, Message: fmt.Sprintf("in milestone %s and %s, but no %s release note names it", rel.Version, state, rel.Version), Fix: "add it to the release notes, or move it to the milestone that delivers it"})
		}
	}
	return l.result(), nil
}

var issueLink = regexp.MustCompile(`/issues/(\d+)\b`)
var pullLink = regexp.MustCompile(`/pull/(\d+)\b`)

func LintOffline(root fs.FS, repo string, only []string, s *Snapshot, cfg *LintConfig) (*LintResult, error) {
	l := newLinter("offline", cfg, nil)
	refs, err := ReadNotes(root, repo)
	if err != nil {
		return nil, err
	}
	selected := func(file string) bool { return only == nil || containsString(only, file) }

	entries, err := fs.ReadDir(root, "unreleased")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		file := "unreleased/" + name
		if e.IsDir() || name == "README.md" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || !selected(file) {
			continue
		}
		m := fragmentName.FindStringSubmatch(name)
		if m == nil {
			l.add(Finding{Check: "fragment-issue", File: file, Message: "a fragment is named <issue>-<slug>.md", Fix: "rename it after the issue it closes"})
			continue
		}
		data, err := fs.ReadFile(root, file)
		if err != nil {
			return nil, err
		}
		n := m[1]
		linksIssue := false
		for _, x := range issueLink.FindAllStringSubmatch(string(data), -1) {
			linksIssue = linksIssue || x[1] == n
		}
		linksPull := false
		for _, x := range pullLink.FindAllStringSubmatch(string(data), -1) {
			linksPull = linksPull || x[1] == n
		}
		switch {
		case !linksIssue && linksPull:
			l.add(Finding{Check: "fragment-issue", File: file, Message: fmt.Sprintf("named after #%s, which it links as a pull request", n), Fix: "rename it after the issue the PR delivers, and link that issue"})
		case !linksIssue:
			l.add(Finding{Check: "fragment-issue", File: file, Message: fmt.Sprintf("named after #%s but does not link that issue", n), Fix: "link the issue, or rename the fragment after the issue it links"})
		}
		if s != nil && linksIssue {
			num, _ := strconv.Atoi(n)
			if s.Issue(num) == nil {
				l.add(Finding{Check: "fragment-unknown", File: file, Message: fmt.Sprintf("#%s is not an issue of %s", n, s.Repo), Fix: "rename it after an existing issue"})
			}
		}
	}

	pending := Unreleased
	var newest *Release
	stableNotes := map[string]bool{}
	for _, r := range refs {
		if rel, ok := ParseNoteVersion(r.Release); ok {
			if rel.Stable() {
				stableNotes[rel.Version] = true
			}
			if newest == nil || newest.Less(rel) {
				newest = &rel
			}
		}
	}
	if newest != nil && !newest.Stable() && !stableNotes[newest.Version] {
		pending = newest.Version
	}
	versions := map[int]map[string][]string{}
	for _, r := range refs {
		v := r.Version
		if v == Unreleased {
			v = pending
		} else if h := cfg.HistoryCutoff; h != nil && VersionLess(v, h.Version) {
			continue
		}
		if versions[r.Issue] == nil {
			versions[r.Issue] = map[string][]string{}
		}
		versions[r.Issue][v] = append(versions[r.Issue][v], r.File)
	}
	for n, byVersion := range versions {
		if len(byVersion) < 2 {
			continue
		}
		var vs, files []string
		touched := false
		for v, fs := range byVersion {
			vs = append(vs, v)
			files = append(files, fs...)
			for _, f := range fs {
				touched = touched || selected(f)
			}
		}
		if !touched {
			continue
		}
		sort.Slice(vs, func(i, j int) bool { return VersionLess(vs[i], vs[j]) })
		sort.Strings(files)
		l.add(Finding{Check: "notes-one-version", Issue: n, Message: fmt.Sprintf("the release notes list it under two versions, %s (%s)", strings.Join(vs, " and "), strings.Join(files, ", ")), Fix: "link the issue the change belongs to; split remaining scope into its own issue"})
	}
	return l.result(), nil
}

func WriteLint(w io.Writer, r *LintResult) {
	errs := r.Errors()
	fmt.Fprintf(w, "# forge-lint (%s): %d error(s), %d warning(s)\n\n", r.Mode, errs, len(r.Findings)-errs)
	if len(r.Findings) == 0 {
		fmt.Fprintln(w, "No findings.")
	} else {
		fmt.Fprintln(w, "| Severity | Rule | Check | Subject | Finding | Suggested fix |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|")
		for _, f := range r.Findings {
			fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s |\n", f.Severity, f.Rule, f.Check, f.Subject(), cell(f.Message), cell(f.Fix))
		}
	}
	if len(r.Excluded) > 0 {
		keys := make([]string, 0, len(r.Excluded))
		for k := range r.Excluded {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintln(w, "\nExcluded:")
		for _, k := range keys {
			fmt.Fprintf(w, "- %d by %s\n", r.Excluded[k], k)
		}
	}
}
