package main

import (
	"fmt"
	"sort"
	"time"
)

// Delivery is what the forge and the release map together say about an
// issue's work.
const (
	DeliveryNone            = "none"              // open, no merged work
	DeliveryPartial         = "partial"           // open with merged work, acceptance not complete
	DeliveryAwaitingRelease = "awaiting-release"  // open, whole acceptance merged, in no tag
	DeliveryPrereleased     = "prereleased"       // open, whole acceptance in a published rc
	DeliveryShipped         = "shipped"           // closed as completed, in a stable release
	DeliveryClosedEarly     = "closed-unreleased" // closed as completed, in no stable release yet
	DeliveryClosedUnlinked  = "closed-unlinked"   // closed as completed with no linked work at all
	DeliveryNotPlanned      = "not-planned"       // closed as not planned or duplicate
)

// Flags on a release-map entry: facts triage asked to see.
const (
	FlagBranchOnly           = "branch-only"            // a slice links the issue only by its branch name
	FlagClosedWithoutPR      = "closed-without-pr"      // closed, no merged PR links it
	FlagReopened             = "reopened"               // reopened at least once
	FlagReopenedAfterRelease = "reopened-after-release" // reopened after a stable release containing its work
	FlagMissingCommit        = "missing-commit"         // a slice's merge commit is not in the checkout
)

// Slice is one merged PR linked to an issue.
type Slice struct {
	Pull     int        `json:"pull"`
	Link     string     `json:"link"` // closes | branch
	Branch   string     `json:"branch"`
	Commit   string     `json:"commit,omitempty"`
	MergedAt *time.Time `json:"merged_at,omitempty"`
	Release  string     `json:"release"` // first release tag containing it, or "unreleased"
}

// Source is one source's answer for the first containing version.
type Source struct {
	Version string   `json:"version"`         // X.Y.Z or "unreleased"
	Release string   `json:"release"`         // the first release: v0.2.12-rc.3, 0.2.12-rc.3, or "unreleased"
	Files   []string `json:"files,omitempty"` // notes: the files naming the issue
	Pulls   []int    `json:"pulls,omitempty"` // forge: the merged PRs
}

// Entry is one issue in the release map.
type Entry struct {
	Issue        int      `json:"issue"`
	Title        string   `json:"title"`
	State        string   `json:"state"`
	StateReason  string   `json:"state_reason,omitempty"`
	Milestone    string   `json:"milestone,omitempty"`
	Labels       []string `json:"labels"`
	Version      string   `json:"version,omitempty"` // first containing version, X.Y.Z or "unreleased"
	Release      string   `json:"release,omitempty"` // the first release itself
	Delivery     string   `json:"delivery"`
	Notes        *Source  `json:"notes,omitempty"`
	Forge        *Source  `json:"forge,omitempty"`
	Slices       []Slice  `json:"slices,omitempty"`
	Disagreement string   `json:"disagreement,omitempty"`
	Flags        []string `json:"flags,omitempty"`
}

// ReleaseMap is the issue → release map of a snapshot.
type ReleaseMap struct {
	Repo       string    `json:"repo"`
	ObservedAt time.Time `json:"observed_at"`
	Releases   []string  `json:"releases"` // release tags in release order
	Entries    []Entry   `json:"issues"`
	// Unknown lists issue numbers named by notes or PRs that the snapshot
	// does not have.
	Unknown []int `json:"unknown,omitempty"`

	byIssue map[int]int
	tags    map[string]Tag
}

// Entry returns the issue's entry.
func (m *ReleaseMap) Entry(n int) *Entry {
	if i, ok := m.byIssue[n]; ok {
		return &m.Entries[i]
	}
	return nil
}

// HasRelease reports whether a release tag (v-prefixed name) is published.
func (m *ReleaseMap) HasRelease(name string) bool { _, ok := m.tags[name]; return ok }

// ReleaseDate is the date of a published release tag.
func (m *ReleaseMap) ReleaseDate(name string) (time.Time, bool) {
	t, ok := m.tags[name]
	return t.Date, ok
}

// Containment answers, for a merge commit, the first release containing it.
type Containment interface {
	FirstReleases(releases []Release) (map[string]Release, error)
	HasCommit(sha string) bool
}

// BuildReleaseMap joins the snapshot, the release notes and the checkout's
// tags into one entry per issue that has work or is closed, plus every open
// issue, so a report can list a milestone in full.
func BuildReleaseMap(s *Snapshot, notes []NoteRef, git Containment) (*ReleaseMap, error) {
	releases := ReleaseTags(s.Tags)
	first, err := git.FirstReleases(releases)
	if err != nil {
		return nil, err
	}
	m := &ReleaseMap{Repo: s.Repo, ObservedAt: s.ObservedAt, byIssue: map[int]int{}, tags: map[string]Tag{}}
	for _, r := range releases {
		m.Releases = append(m.Releases, r.Name)
	}
	for _, t := range s.Tags {
		m.tags[t.Name] = t
	}

	slices := map[int][]Slice{}
	for _, p := range s.Pulls {
		if p.State != "merged" {
			continue
		}
		linked := map[int]string{}
		for _, n := range p.ClosingIssues {
			linked[n] = "closes"
		}
		if n := BranchIssue(p.HeadRef); n != 0 {
			if _, ok := linked[n]; !ok {
				linked[n] = "branch"
			}
		}
		for n, link := range linked {
			sl := Slice{Pull: p.Number, Link: link, Branch: p.HeadRef, Commit: p.MergeCommit, MergedAt: p.MergedAt, Release: Unreleased}
			if r, ok := first[p.MergeCommit]; ok {
				sl.Release = r.Name
			} else if p.MergeCommit == "" || !git.HasCommit(p.MergeCommit) {
				sl.Release = ""
			}
			slices[n] = append(slices[n], sl)
		}
	}
	noteRefs := map[int][]NoteRef{}
	for _, r := range notes {
		noteRefs[r.Issue] = append(noteRefs[r.Issue], r)
	}

	unknown := map[int]bool{}
	for n := range slices {
		if s.Issue(n) == nil {
			unknown[n] = true
		}
	}
	for n := range noteRefs {
		if s.Issue(n) == nil {
			unknown[n] = true
		}
	}
	for n := range unknown {
		m.Unknown = append(m.Unknown, n)
	}
	sort.Ints(m.Unknown)

	for i := range s.Issues {
		issue := &s.Issues[i]
		e := Entry{
			Issue: issue.Number, Title: issue.Title, State: issue.State, StateReason: issue.StateReason,
			Milestone: issue.Milestone, Labels: issue.Labels,
		}
		e.Slices = slices[issue.Number]
		sort.Slice(e.Slices, func(a, b int) bool { return e.Slices[a].Pull < e.Slices[b].Pull })
		e.Forge = forgeSource(e.Slices)
		e.Notes = notesSource(noteRefs[issue.Number])
		m.resolve(&e, issue)
		m.byIssue[e.Issue] = len(m.Entries)
		m.Entries = append(m.Entries, e)
	}
	return m, nil
}

func forgeSource(slices []Slice) *Source {
	var src *Source
	var best *Release
	for _, sl := range slices {
		if sl.Release == "" {
			continue
		}
		if src == nil {
			src = &Source{Version: Unreleased, Release: Unreleased}
		}
		src.Pulls = append(src.Pulls, sl.Pull)
		if r, ok := ParseReleaseTag(sl.Release); ok && (best == nil || r.Less(*best)) {
			best = &r
		}
	}
	if best != nil {
		src.Version, src.Release = best.Version, best.Name
	}
	return src
}

func notesSource(refs []NoteRef) *Source {
	if len(refs) == 0 {
		return nil
	}
	src := &Source{Version: Unreleased, Release: Unreleased}
	var best *Release
	for _, r := range refs {
		src.Files = append(src.Files, r.File)
		if rel, ok := ParseNoteVersion(r.Release); ok && (best == nil || rel.Less(*best)) {
			best = &rel
		}
	}
	if best != nil {
		src.Version, src.Release = best.Version, best.Name
	}
	return src
}

// resolve picks the first containing version, reports disagreements, and
// classifies the delivery.
func (m *ReleaseMap) resolve(e *Entry, issue *Issue) {
	// The forge answer comes from Git containment; the notes are statements
	// about it. Prefer containment and report where they differ.
	switch {
	case e.Forge != nil:
		e.Version, e.Release = e.Forge.Version, e.Forge.Release
	case e.Notes != nil:
		e.Version, e.Release = e.Notes.Version, e.Notes.Release
		if r, ok := ParseNoteVersion(e.Notes.Release); ok {
			e.Release = "v" + r.Name
		}
	}
	if e.Forge != nil && e.Notes != nil && e.Forge.Version != e.Notes.Version {
		e.Disagreement = fmt.Sprintf("release notes say %s, merged PRs are first in %s", e.Notes.Release, e.Forge.Release)
	}

	for _, sl := range e.Slices {
		if sl.Link == "branch" {
			e.Flags = appendFlag(e.Flags, FlagBranchOnly)
		}
		if sl.Release == "" {
			e.Flags = appendFlag(e.Flags, FlagMissingCommit)
		}
	}
	hasWork := e.Forge != nil || e.Notes != nil
	if !issue.Open() && e.Forge == nil {
		e.Flags = appendFlag(e.Flags, FlagClosedWithoutPR)
	}
	if issue.Reopened() {
		e.Flags = appendFlag(e.Flags, FlagReopened)
		if at, ok := issue.LastReopened(); ok && e.Version != "" && e.Version != Unreleased {
			if date, ok := m.ReleaseDate("v" + e.Version); ok && at.After(date) {
				e.Flags = appendFlag(e.Flags, FlagReopenedAfterRelease)
			}
		}
	}

	switch {
	case !issue.Open() && (issue.StateReason == "not_planned" || issue.StateReason == "duplicate"):
		e.Delivery = DeliveryNotPlanned
	case !issue.Open() && !hasWork:
		e.Delivery = DeliveryClosedUnlinked
	case !issue.Open():
		if m.InStable(e) {
			e.Delivery = DeliveryShipped
		} else {
			e.Delivery = DeliveryClosedEarly
		}
	case !hasWork:
		e.Delivery = DeliveryNone
	case issue.HasLabel(labelPrereleased):
		e.Delivery = DeliveryPrereleased
	case issue.HasLabel(labelAwaitingRelease):
		e.Delivery = DeliveryAwaitingRelease
	default:
		// Merged work on an open issue is a slice: the issue is open because
		// acceptance remains, unless a delivery label says it is complete.
		e.Delivery = DeliveryPartial
	}
}

// InStable reports whether the entry's first version has a published stable
// release (which then contains the work).
func (m *ReleaseMap) InStable(e *Entry) bool {
	return e.Version != "" && e.Version != Unreleased && m.HasRelease("v"+e.Version)
}

func appendFlag(flags []string, f string) []string {
	for _, x := range flags {
		if x == f {
			return flags
		}
	}
	return append(flags, f)
}
