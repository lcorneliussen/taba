package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// WriteReport renders one table per milestone: every issue in it with its
// state, labels, first containing version, merged slices and last delivery
// note. Open issues without a milestone come last.
func WriteReport(w io.Writer, s *Snapshot, m *ReleaseMap) {
	fmt.Fprintf(w, "# Triage report for %s\n\nObserved %s. Releases: %s.\n", s.Repo, s.ObservedAt.Format(time.RFC3339), orDash(lastReleases(m.Releases, 3)))

	groups := map[string][]*Issue{}
	for i := range s.Issues {
		issue := &s.Issues[i]
		if issue.Milestone == "" && !issue.Open() {
			continue
		}
		groups[issue.Milestone] = append(groups[issue.Milestone], issue)
	}
	titles := make([]string, 0, len(groups))
	for title := range groups {
		if title != "" {
			titles = append(titles, title)
		}
	}
	for _, ms := range s.Milestones {
		if _, ok := groups[ms.Title]; !ok && ms.State == "open" {
			titles = append(titles, ms.Title)
		}
	}
	sort.Slice(titles, func(i, j int) bool { return VersionLess(titles[i], titles[j]) })
	if _, ok := groups[""]; ok {
		titles = append(titles, "")
	}

	for _, title := range titles {
		issues := groups[title]
		if title == "" {
			fmt.Fprintf(w, "\n## No milestone (open issues)\n\n")
		} else {
			ms := s.Milestone(title)
			if ms == nil {
				ms = &Milestone{Title: title, State: "unknown"}
			}
			state := ms.State
			if ms.DueOn != nil {
				state += ", due " + ms.DueOn.Format("2006-01-02")
			}
			fmt.Fprintf(w, "\n## %s (%s)\n\n", title, state)
			if ms.Description != "" {
				fmt.Fprintf(w, "%s\n\n", strings.TrimSpace(ms.Description))
			}
		}
		if len(issues) == 0 {
			fmt.Fprintln(w, "No issues.")
			continue
		}
		fmt.Fprintln(w, "| Issue | Title | State | Labels | Version | Delivery | Slices | Last delivery note |")
		fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|")
		for _, issue := range issues {
			e := m.Entry(issue.Number)
			state := issue.State
			if issue.StateReason != "" && issue.StateReason != "completed" && issue.StateReason != "reopened" {
				state += " (" + strings.ReplaceAll(issue.StateReason, "_", " ") + ")"
			}
			version := orDash(e.Version)
			if e.Release != "" && e.Release != Unreleased && strings.TrimPrefix(e.Release, "v") != e.Version {
				version += " (" + e.Release + ")"
			}
			delivery := e.Delivery
			if len(e.Flags) > 0 {
				delivery += "; " + strings.Join(e.Flags, ", ")
			}
			if e.Disagreement != "" {
				delivery += "; ⚠ " + e.Disagreement
			}
			var slices []string
			for _, sl := range e.Slices {
				slices = append(slices, fmt.Sprintf("#%d", sl.Pull))
			}
			note := "–"
			if c := issue.LastDeliveryNote(); c != nil {
				note = c.CreatedAt.Format("2006-01-02") + ": " + excerpt(c.Body, 80)
			}
			fmt.Fprintf(w, "| #%d | %s | %s | %s | %s | %s | %s | %s |\n",
				issue.Number, cell(issue.Title), state, cell(orDash(strings.Join(issue.Labels, ", "))), version, cell(delivery), orDash(strings.Join(slices, " ")), cell(note))
		}
	}
	if len(m.Unknown) > 0 {
		fmt.Fprintf(w, "\n## Not in the snapshot\n\nNamed by release notes or merged PRs, but not an issue of %s: %s.\n", s.Repo, issueList(m.Unknown))
	}
}

func lastReleases(rs []string, n int) string {
	if len(rs) > n {
		rs = rs[len(rs)-n:]
	}
	return strings.Join(rs, ", ")
}

// WriteReleaseMapText renders the release map as a table of issues with
// work, and its disagreements.
func WriteReleaseMapText(w io.Writer, m *ReleaseMap) {
	fmt.Fprintln(w, "| Issue | State | Milestone | Version | Release | Delivery | Notes | Forge | Flags |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|")
	for _, e := range m.Entries {
		if e.Notes == nil && e.Forge == nil && e.State == "open" {
			continue
		}
		notes, forge := "–", "–"
		if e.Notes != nil {
			notes = e.Notes.Release
		}
		if e.Forge != nil {
			forge = e.Forge.Release + " " + issueList(e.Forge.Pulls)
		}
		fmt.Fprintf(w, "| #%d | %s | %s | %s | %s | %s | %s | %s | %s |\n", e.Issue, e.State, orDash(e.Milestone), orDash(e.Version), orDash(e.Release), e.Delivery, notes, forge, orDash(strings.Join(e.Flags, ", ")))
	}
	var disagree []Entry
	for _, e := range m.Entries {
		if e.Disagreement != "" {
			disagree = append(disagree, e)
		}
	}
	fmt.Fprintf(w, "\n## Disagreements (%d)\n\n", len(disagree))
	if len(disagree) == 0 {
		fmt.Fprintln(w, "None.")
	}
	for _, e := range disagree {
		fmt.Fprintf(w, "- #%d: %s\n", e.Issue, e.Disagreement)
	}
	if len(m.Unknown) > 0 {
		fmt.Fprintf(w, "\nNot in the snapshot: %s\n", issueList(m.Unknown))
	}
}
