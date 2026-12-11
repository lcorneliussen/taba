package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// SnapshotSchema is the version of the snapshot file format. A reader refuses
// any other value instead of guessing at renamed fields.
const SnapshotSchema = 1

// Snapshot is the complete forge inventory triage reads, stamped with the time
// it was observed. Everything else in this tool works from a snapshot, so a
// triage, a lint run and a release aftermath see the same facts.
type Snapshot struct {
	Schema     int         `json:"schema"`
	Repo       string      `json:"repo"`
	ObservedAt time.Time   `json:"observed_at"`
	Issues     []Issue     `json:"issues"`
	Pulls      []Pull      `json:"pulls"`
	Milestones []Milestone `json:"milestones"`
	Labels     []Label     `json:"labels"`
	Tags       []Tag       `json:"tags"`
}

// Issue is one issue with all its comments and its close and reopen events.
type Issue struct {
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	State       string     `json:"state"`                  // open | closed
	StateReason string     `json:"state_reason,omitempty"` // completed | not_planned | duplicate | reopened
	Author      string     `json:"author,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	Labels      []string   `json:"labels"`
	Milestone   string     `json:"milestone,omitempty"`
	Body        string     `json:"body,omitempty"`
	Comments    []Comment  `json:"comments"`
	Events      []Event    `json:"events,omitempty"`
}

// Comment is one issue comment.
type Comment struct {
	ID        string    `json:"id"`
	Author    string    `json:"author,omitempty"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Event is a close or reopen of an issue.
type Event struct {
	Type        string    `json:"type"` // closed | reopened
	At          time.Time `json:"at"`
	StateReason string    `json:"state_reason,omitempty"`
}

// Pull is one pull request.
type Pull struct {
	Number        int        `json:"number"`
	Title         string     `json:"title"`
	State         string     `json:"state"` // open | closed | merged
	Draft         bool       `json:"draft,omitempty"`
	Author        string     `json:"author,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	MergedAt      *time.Time `json:"merged_at,omitempty"`
	HeadRef       string     `json:"head_ref"`
	BaseRef       string     `json:"base_ref"`
	MergeCommit   string     `json:"merge_commit,omitempty"`
	ClosingIssues []int      `json:"closing_issues,omitempty"`
}

// Milestone is one milestone, open or closed.
type Milestone struct {
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	State       string     `json:"state"` // open | closed
	Description string     `json:"description,omitempty"`
	DueOn       *time.Time `json:"due_on,omitempty"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	OpenIssues  int        `json:"open_issues"`
}

// Label is one repository label.
type Label struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
}

// Tag is one Git tag of the checkout the snapshot was taken in, edge tags
// included; readers decide which tags are releases.
type Tag struct {
	Name   string    `json:"name"`
	Commit string    `json:"commit"`
	Date   time.Time `json:"date"`
}

// Delivery labels: the open issue's delivery state (#709, rule 3).
const (
	labelInProgress      = "status:in-progress"
	labelAwaitingRelease = "status:awaiting-release"
	labelPrereleased     = "status:prereleased"
	planningPrefix       = "planning:"
)

// ReadSnapshot reads and validates a snapshot file.
func ReadSnapshot(path string) (*Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.Schema != SnapshotSchema {
		return nil, fmt.Errorf("%s: snapshot schema %d, this tool reads schema %d", path, s.Schema, SnapshotSchema)
	}
	s.normalize()
	return &s, nil
}

// normalize sorts every list, so output never depends on forge order.
func (s *Snapshot) normalize() {
	sort.Slice(s.Issues, func(i, j int) bool { return s.Issues[i].Number < s.Issues[j].Number })
	sort.Slice(s.Pulls, func(i, j int) bool { return s.Pulls[i].Number < s.Pulls[j].Number })
	sort.Slice(s.Milestones, func(i, j int) bool { return s.Milestones[i].Number < s.Milestones[j].Number })
	sort.Slice(s.Labels, func(i, j int) bool { return s.Labels[i].Name < s.Labels[j].Name })
	sort.Slice(s.Tags, func(i, j int) bool { return s.Tags[i].Name < s.Tags[j].Name })
	for i := range s.Issues {
		issue := &s.Issues[i]
		sort.Strings(issue.Labels)
		sort.SliceStable(issue.Comments, func(a, b int) bool { return issue.Comments[a].CreatedAt.Before(issue.Comments[b].CreatedAt) })
		sort.SliceStable(issue.Events, func(a, b int) bool { return issue.Events[a].At.Before(issue.Events[b].At) })
	}
	for i := range s.Pulls {
		sort.Ints(s.Pulls[i].ClosingIssues)
	}
}

// Issue returns the issue with number n.
func (s *Snapshot) Issue(n int) *Issue {
	i := sort.Search(len(s.Issues), func(i int) bool { return s.Issues[i].Number >= n })
	if i < len(s.Issues) && s.Issues[i].Number == n {
		return &s.Issues[i]
	}
	return nil
}

// Milestone returns the milestone titled title.
func (s *Snapshot) Milestone(title string) *Milestone {
	for i := range s.Milestones {
		if s.Milestones[i].Title == title {
			return &s.Milestones[i]
		}
	}
	return nil
}

// HasLabel reports whether the issue carries label.
func (i *Issue) HasLabel(label string) bool {
	for _, l := range i.Labels {
		if l == label {
			return true
		}
	}
	return false
}

// Open reports whether the issue is open.
func (i *Issue) Open() bool { return i.State == "open" }

// Reopened reports whether the issue was ever reopened.
func (i *Issue) Reopened() bool {
	for _, e := range i.Events {
		if e.Type == "reopened" {
			return true
		}
	}
	return false
}

// LastReopened is the time of the last reopen, if any.
func (i *Issue) LastReopened() (time.Time, bool) {
	var at time.Time
	found := false
	for _, e := range i.Events {
		if e.Type == "reopened" {
			at, found = e.At, true
		}
	}
	return at, found
}

// branchIssue reads the issue a branch is named after: <n>-<slug> or
// issue-<n>-<slug>, optionally below a path prefix such as user/.
var branchIssue = regexp.MustCompile(`^(?:[\w.-]+/)*(?:issue-)?(\d+)-`)

// BranchIssue returns the issue number a head branch names, or 0.
func BranchIssue(branch string) int {
	m := branchIssue.FindStringSubmatch(branch)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

// Comment kinds that carry process state rather than requests.
var (
	planningComment = regexp.MustCompile(`^\s*Planning:`)
	claimComment    = regexp.MustCompile(`(?i)^\s*(?:Work\s+)?claim\b`)
	claimReleased   = regexp.MustCompile(`(?i)^\s*(?:Work\s+)?claim\s+released\b`)
	claimExpiry     = regexp.MustCompile(`(?i)\bExpires:\s*(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z)`)
	deliveryNote    = regexp.MustCompile(`(?i)^\s*(?:<!--\s*delivery-checkpoint[^>]*-->\s*)?(?:Delivery\s+(?:checkpoint|note)|Delivered\b|Work\s+claim\s+released\b)`)
	remainingList   = regexp.MustCompile(`(?m)^\s*#{1,6}\s*Remaining\b|\bRemaining:|\*\*Remaining\*\*|\*\*Remaining:\*\*`)
)

// IsPlanningComment reports whether body is a planning comment.
func IsPlanningComment(body string) bool { return planningComment.MatchString(body) }

// IsDeliveryNote reports whether body records delivered work.
func IsDeliveryNote(body string) bool { return deliveryNote.MatchString(body) }

// HasRemaining reports whether body states what remains.
func HasRemaining(body string) bool { return remainingList.MatchString(body) }

// IsProcessComment reports whether body is a planning, claim or delivery
// comment: triage reads those through other columns, not as new requests.
func IsProcessComment(body string) bool {
	return IsPlanningComment(body) || claimComment.MatchString(body) || IsDeliveryNote(body)
}

// Claim is the state of an issue's work claim, read from its comments: the
// latest claim comment, unless a later one released it.
type Claim struct {
	Active  bool       `json:"active"`
	At      time.Time  `json:"at"`
	Expires *time.Time `json:"expires,omitempty"`
}

// ActiveClaim returns the issue's live claim, if any.
func (i *Issue) ActiveClaim() *Claim {
	var claim *Claim
	for _, c := range i.Comments {
		switch {
		case claimReleased.MatchString(c.Body):
			claim = nil
		case claimComment.MatchString(c.Body):
			claim = &Claim{Active: true, At: c.CreatedAt}
			if m := claimExpiry.FindStringSubmatch(c.Body); m != nil {
				if t, err := time.Parse(time.RFC3339, m[1]); err == nil {
					claim.Expires = &t
				}
			}
		}
	}
	return claim
}

// PlanningComments returns the issue's planning comments.
func (i *Issue) PlanningComments() []Comment {
	var out []Comment
	for _, c := range i.Comments {
		if IsPlanningComment(c.Body) {
			out = append(out, c)
		}
	}
	return out
}

// LastDeliveryNote returns the issue's latest delivery note: a delivery
// checkpoint, a released claim, or any comment that states what remains.
func (i *Issue) LastDeliveryNote() *Comment {
	for j := len(i.Comments) - 1; j >= 0; j-- {
		c := i.Comments[j]
		if IsDeliveryNote(c.Body) || (HasRemaining(c.Body) && !IsPlanningComment(c.Body)) {
			return &i.Comments[j]
		}
	}
	return nil
}
