package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	DeliveryNone            = "none"
	DeliveryPartial         = "partial"
	DeliveryAwaitingRelease = "awaiting-release"
	DeliveryPrereleased     = "prereleased"
	DeliveryShipped         = "shipped"
	DeliveryClosedEarly     = "closed-unreleased"
	DeliveryClosedUnlinked  = "closed-unlinked"
	DeliveryNotPlanned      = "not-planned"
)

const (
	FlagBranchOnly           = "branch-only"
	FlagClosedWithoutPR      = "closed-without-pr"
	FlagReopened             = "reopened"
	FlagReopenedAfterRelease = "reopened-after-release"
	FlagMissingCommit        = "missing-commit"
)

type Slice struct {
	Pull     int        `json:"pull"`
	Link     string     `json:"link"`
	Branch   string     `json:"branch"`
	Commit   string     `json:"commit,omitempty"`
	MergedAt *time.Time `json:"merged_at,omitempty"`
	Release  string     `json:"release"`
	Evidence string     `json:"evidence,omitempty"`
}

type Source struct {
	Version string   `json:"version"`
	Release string   `json:"release"`
	Files   []string `json:"files,omitempty"`
	Pulls   []int    `json:"pulls,omitempty"`
}

type Entry struct {
	Issue        int      `json:"issue"`
	Title        string   `json:"title"`
	State        string   `json:"state"`
	StateReason  string   `json:"state_reason,omitempty"`
	Milestone    string   `json:"milestone,omitempty"`
	Labels       []string `json:"labels"`
	Version      string   `json:"version,omitempty"`
	Release      string   `json:"release,omitempty"`
	Delivery     string   `json:"delivery"`
	Notes        *Source  `json:"notes,omitempty"`
	Forge        *Source  `json:"forge,omitempty"`
	Slices       []Slice  `json:"slices,omitempty"`
	Disagreement string   `json:"disagreement,omitempty"`
	Flags        []string `json:"flags,omitempty"`
}

type ReleaseMap struct {
	Repo       string    `json:"repo"`
	ObservedAt time.Time `json:"observed_at"`
	Releases   []string  `json:"releases"`
	Entries    []Entry   `json:"issues"`

	Unknown []int `json:"unknown,omitempty"`

	byIssue map[int]int
	tags    map[string]Tag
	first   map[string]Release
	git     Containment
}

func (m *ReleaseMap) Entry(n int) *Entry {
	if i, ok := m.byIssue[n]; ok {
		return &m.Entries[i]
	}
	return nil
}

func (m *ReleaseMap) HasRelease(name string) bool { _, ok := m.tags[name]; return ok }

func (m *ReleaseMap) ReleaseDate(name string) (time.Time, bool) {
	t, ok := m.tags[name]
	return t.Date, ok
}

func (m *ReleaseMap) PullRelease(p *Pull) string {
	if r, ok := m.first[p.MergeCommit]; ok {
		return r.Name
	}
	if p.MergeCommit == "" || !m.git.HasCommit(p.MergeCommit) {
		return ""
	}
	return Unreleased
}

type Containment interface {
	FirstReleases(releases []Release) (map[string]Release, error)
	HasCommit(sha string) bool
}

func BuildReleaseMap(s *Snapshot, notes []NoteRef, git Containment) (*ReleaseMap, error) {
	return BuildReleaseMapWith(s, notes, git, nil)
}

func BuildReleaseMapWith(s *Snapshot, notes []NoteRef, git Containment, ev *Evidence) (*ReleaseMap, error) {
	releases := ReleaseTags(s.Tags)
	first, err := git.FirstReleases(releases)
	if err != nil {
		return nil, err
	}
	m := &ReleaseMap{Repo: s.Repo, ObservedAt: s.ObservedAt, byIssue: map[int]int{}, tags: map[string]Tag{}, first: first, git: git}
	for _, r := range releases {
		m.Releases = append(m.Releases, r.Name)
	}
	for _, t := range s.Tags {
		m.tags[t.Name] = t
	}

	byHead := map[string][]Pull{}
	for _, p := range s.Pulls {
		if p.HeadRef != "" && p.State != "closed" && !p.CrossRepo && p.HeadRef != p.BaseRef {
			byHead[p.HeadRef] = append(byHead[p.HeadRef], p)
		}
	}
	offMain := func(base string) bool {
		seen := map[string]bool{}
		queue := []string{base}
		for len(queue) > 0 {
			b := queue[0]
			queue = queue[1:]
			if seen[b] {
				continue
			}
			seen[b] = true
			for _, p := range byHead[b] {
				if p.State == "open" {
					return true
				}
				queue = append(queue, p.BaseRef)
			}
		}
		return false
	}
	slices := map[int][]Slice{}
	for _, p := range s.Pulls {
		if p.State != "merged" {
			continue
		}
		commit, equivalent := p.MergeCommit, ""
		if eq := ev.equivalent(p.Number); eq != nil && (commit == "" || !git.HasCommit(commit)) {
			commit = eq.Commit
			equivalent = fmt.Sprintf("equivalent of absent merge %s: %s", orNone(p.MergeCommit), eq.Reason)
		}
		if _, tagged := first[commit]; !tagged && offMain(p.BaseRef) {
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
		manual := map[int]string{}
		for _, l := range ev.links(p.Number) {
			if _, ok := linked[l.Issue]; !ok {
				linked[l.Issue] = "manual"
				manual[l.Issue] = "manual link: " + l.Reason
			}
		}
		for n, link := range linked {
			sl := Slice{Pull: p.Number, Link: link, Branch: p.HeadRef, Commit: commit, MergedAt: p.MergedAt, Release: Unreleased}
			var evidence []string
			for _, e := range []string{manual[n], equivalent} {
				if e != "" {
					evidence = append(evidence, e)
				}
			}
			sl.Evidence = strings.Join(evidence, "; ")
			if r, ok := first[commit]; ok {
				sl.Release = r.Name
			} else if commit == "" || !git.HasCommit(commit) {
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

func (m *ReleaseMap) resolve(e *Entry, issue *Issue) {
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
		forge := "first in " + e.Forge.Release
		if e.Forge.Release == Unreleased {
			forge = "in no release tag yet"
		}
		e.Disagreement = fmt.Sprintf("release notes say %s, merged PRs are %s", e.Notes.Release, forge)
	}

	for _, sl := range e.Slices {
		if sl.Link == "branch" {
			e.Flags = appendFlag(e.Flags, FlagBranchOnly)
		}
		if sl.Release == "" {
			e.Flags = appendFlag(e.Flags, FlagMissingCommit)
		}
	}
	hasWork := len(e.Slices) > 0 || e.Notes != nil
	if !issue.Open() && len(e.Slices) == 0 {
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
		switch {
		case m.InStable(e):
			e.Delivery = DeliveryShipped
		case issue.HasLabel(labelPrereleased):
			e.Delivery = DeliveryPrereleased
		case issue.HasLabel(labelAwaitingRelease):
			e.Delivery = DeliveryAwaitingRelease
		default:
			e.Delivery = DeliveryClosedEarly
		}
	case !hasWork:
		e.Delivery = DeliveryNone
	case issue.HasLabel(labelPrereleased):
		e.Delivery = DeliveryPrereleased
	case issue.HasLabel(labelAwaitingRelease):
		e.Delivery = DeliveryAwaitingRelease
	default:
		e.Delivery = DeliveryPartial
	}
}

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
