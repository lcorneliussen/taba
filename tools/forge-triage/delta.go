package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Delta is what changed on the forge since the last triage.
type Delta struct {
	Since      time.Time `json:"since"`
	ObservedAt time.Time `json:"observed_at"`
	// Baseline is true when the cutoff came from an earlier snapshot, which
	// also gives field-level changes.
	Baseline      bool           `json:"baseline"`
	NewIssues     []DeltaIssue   `json:"new_issues"`
	ChangedIssues []DeltaIssue   `json:"changed_issues"`
	NewPulls      []DeltaPull    `json:"new_pulls"`
	ChangedPulls  []DeltaPull    `json:"changed_pulls"`
	Requests      []FinishedNote `json:"requests_on_finished_work"`
}

// DeltaIssue is one new or changed issue.
type DeltaIssue struct {
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	Author      string   `json:"author"`
	State       string   `json:"state"`
	Milestone   string   `json:"milestone,omitempty"`
	Labels      []string `json:"labels"`
	NewComments int      `json:"new_comments"`
	Changes     []string `json:"changes,omitempty"`
}

// DeltaPull is one new or changed PR.
type DeltaPull struct {
	Number  int      `json:"number"`
	Title   string   `json:"title"`
	Author  string   `json:"author"`
	State   string   `json:"state"`
	Branch  string   `json:"branch"`
	Issues  []int    `json:"issues,omitempty"`
	Changes []string `json:"changes,omitempty"`
}

// FinishedNote is a comment posted since the cutoff on an issue whose work
// had already merged: possibly a new request to split into its own issue.
type FinishedNote struct {
	Issue   int       `json:"issue"`
	Title   string    `json:"title"`
	Author  string    `json:"author"`
	At      time.Time `json:"at"`
	Pulls   []int     `json:"merged_pulls"`
	Excerpt string    `json:"excerpt"`
}

// ComputeDelta lists what is new or changed in s since the cutoff. before is
// the earlier snapshot when there is one.
func ComputeDelta(s *Snapshot, since time.Time, before *Snapshot) *Delta {
	d := &Delta{Since: since.UTC(), ObservedAt: s.ObservedAt, Baseline: before != nil}
	for i := range s.Issues {
		issue := &s.Issues[i]
		di := DeltaIssue{Number: issue.Number, Title: issue.Title, Author: issue.Author, State: issue.State, Milestone: issue.Milestone, Labels: issue.Labels}
		for _, c := range issue.Comments {
			if c.CreatedAt.After(since) {
				di.NewComments++
			}
		}
		switch {
		case issue.CreatedAt.After(since):
			d.NewIssues = append(d.NewIssues, di)
		case issue.UpdatedAt.After(since):
			if before != nil {
				if old := before.Issue(issue.Number); old != nil {
					di.Changes = issueChanges(old, issue)
				}
			}
			d.ChangedIssues = append(d.ChangedIssues, di)
		}
	}

	var oldPulls map[int]*Pull
	if before != nil {
		oldPulls = map[int]*Pull{}
		for i := range before.Pulls {
			oldPulls[before.Pulls[i].Number] = &before.Pulls[i]
		}
	}
	merged := map[int][]*Pull{} // issue -> merged PRs linking it
	for i := range s.Pulls {
		p := &s.Pulls[i]
		issues := pullIssues(p)
		if p.State == "merged" {
			for _, n := range issues {
				merged[n] = append(merged[n], p)
			}
		}
		dp := DeltaPull{Number: p.Number, Title: p.Title, Author: p.Author, State: p.State, Branch: p.HeadRef, Issues: issues}
		switch {
		case p.CreatedAt.After(since):
			d.NewPulls = append(d.NewPulls, dp)
		case p.UpdatedAt.After(since):
			if old := oldPulls[p.Number]; old != nil && old.State != p.State {
				dp.Changes = []string{fmt.Sprintf("state %s → %s", old.State, p.State)}
			} else if p.MergedAt != nil && p.MergedAt.After(since) {
				dp.Changes = []string{"merged"}
			}
			d.ChangedPulls = append(d.ChangedPulls, dp)
		}
	}

	for i := range s.Issues {
		issue := &s.Issues[i]
		for _, c := range issue.Comments {
			if !c.CreatedAt.After(since) || IsProcessComment(c.Body) {
				continue
			}
			var done []int
			for _, p := range merged[issue.Number] {
				if p.MergedAt != nil && p.MergedAt.Before(c.CreatedAt) {
					done = append(done, p.Number)
				}
			}
			if len(done) == 0 {
				continue
			}
			sort.Ints(done)
			d.Requests = append(d.Requests, FinishedNote{Issue: issue.Number, Title: issue.Title, Author: c.Author, At: c.CreatedAt, Pulls: done, Excerpt: excerpt(c.Body, 120)})
		}
	}
	return d
}

// pullIssues are the issues a PR links: closing references and the issue
// its branch is named after.
func pullIssues(p *Pull) []int {
	out := append([]int(nil), p.ClosingIssues...)
	if n := BranchIssue(p.HeadRef); n != 0 && !containsInt(out, n) {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

func issueChanges(old, cur *Issue) []string {
	var out []string
	if old.State != cur.State {
		out = append(out, fmt.Sprintf("state %s → %s", old.State, cur.State))
	}
	if old.Milestone != cur.Milestone {
		out = append(out, fmt.Sprintf("milestone %s → %s", orNone(old.Milestone), orNone(cur.Milestone)))
	}
	if old.Title != cur.Title {
		out = append(out, "title changed")
	}
	added, removed := diffStrings(old.Labels, cur.Labels)
	for _, l := range added {
		out = append(out, "+"+l)
	}
	for _, l := range removed {
		out = append(out, "-"+l)
	}
	return out
}

func diffStrings(old, cur []string) (added, removed []string) {
	in := func(xs []string, x string) bool {
		for _, y := range xs {
			if y == x {
				return true
			}
		}
		return false
	}
	for _, x := range cur {
		if !in(old, x) {
			added = append(added, x)
		}
	}
	for _, x := range old {
		if !in(cur, x) {
			removed = append(removed, x)
		}
	}
	return added, removed
}

func containsInt(xs []int, x int) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// excerpt is the first line of body, cut to n runes.
func excerpt(body string, n int) string {
	line := strings.TrimSpace(body)
	for _, l := range strings.Split(line, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "<!--") {
			line = t
			break
		}
	}
	r := []rune(line)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return line
}

// WriteDelta renders the delta as Markdown.
func WriteDelta(w io.Writer, d *Delta) {
	fmt.Fprintf(w, "# Forge delta since %s\n\nObserved %s.\n", d.Since.Format(time.RFC3339), d.ObservedAt.Format(time.RFC3339))
	section := func(title string, n int) bool {
		fmt.Fprintf(w, "\n## %s (%d)\n\n", title, n)
		if n == 0 {
			fmt.Fprintln(w, "None.")
			return false
		}
		return true
	}
	if section("Filed since the cutoff", len(d.NewIssues)) {
		fmt.Fprintln(w, "| Issue | Title | Author | State | Milestone | Labels |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|")
		for _, i := range d.NewIssues {
			fmt.Fprintf(w, "| #%d | %s | %s | %s | %s | %s |\n", i.Number, cell(i.Title), i.Author, i.State, orDash(i.Milestone), cell(strings.Join(i.Labels, ", ")))
		}
	}
	if section("Changed issues", len(d.ChangedIssues)) {
		fmt.Fprintln(w, "| Issue | Title | State | Milestone | New comments | Changes |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|")
		for _, i := range d.ChangedIssues {
			changes := "updated"
			if len(i.Changes) > 0 {
				changes = strings.Join(i.Changes, ", ")
			}
			fmt.Fprintf(w, "| #%d | %s | %s | %s | %d | %s |\n", i.Number, cell(i.Title), i.State, orDash(i.Milestone), i.NewComments, cell(changes))
		}
	}
	pulls := func(ps []DeltaPull) {
		fmt.Fprintln(w, "| PR | Title | Author | State | Branch | Issues | Changes |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|---|")
		for _, p := range ps {
			fmt.Fprintf(w, "| #%d | %s | %s | %s | `%s` | %s | %s |\n", p.Number, cell(p.Title), p.Author, p.State, p.Branch, issueList(p.Issues), cell(orDash(strings.Join(p.Changes, ", "))))
		}
	}
	if section("New PRs", len(d.NewPulls)) {
		pulls(d.NewPulls)
	}
	if section("Changed PRs", len(d.ChangedPulls)) {
		pulls(d.ChangedPulls)
	}
	if section("Requests on finished work", len(d.Requests)) {
		fmt.Fprintln(w, "New comments on issues whose work had merged; split new requests into their own issues.")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "| Issue | Merged PRs | Author | At | Comment |")
		fmt.Fprintln(w, "|---|---|---|---|---|")
		for _, r := range d.Requests {
			fmt.Fprintf(w, "| #%d | %s | %s | %s | %s |\n", r.Issue, issueList(r.Pulls), r.Author, r.At.Format(time.RFC3339), cell(r.Excerpt))
		}
	}
}

func issueList(ns []int) string {
	if len(ns) == 0 {
		return "–"
	}
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprintf("#%d", n)
	}
	return strings.Join(parts, " ")
}

func orDash(s string) string {
	if s == "" {
		return "–"
	}
	return s
}

// cell makes text safe inside a Markdown table cell.
func cell(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", `\|`)
}
