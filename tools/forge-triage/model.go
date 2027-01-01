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

const SnapshotSchema = 1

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

type Issue struct {
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	State       string     `json:"state"`
	StateReason string     `json:"state_reason,omitempty"`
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

type Comment struct {
	ID        string    `json:"id"`
	Author    string    `json:"author,omitempty"`
	Role      string    `json:"author_association,omitempty"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Event struct {
	Type        string    `json:"type"`
	At          time.Time `json:"at"`
	StateReason string    `json:"state_reason,omitempty"`
}

type Pull struct {
	Number        int        `json:"number"`
	Title         string     `json:"title"`
	State         string     `json:"state"`
	Draft         bool       `json:"draft,omitempty"`
	Author        string     `json:"author,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	MergedAt      *time.Time `json:"merged_at,omitempty"`
	HeadRef       string     `json:"head_ref"`
	BaseRef       string     `json:"base_ref"`
	CrossRepo     bool       `json:"cross_repository,omitempty"`
	MergeCommit   string     `json:"merge_commit,omitempty"`
	ClosingIssues []int      `json:"closing_issues,omitempty"`
	References    []int      `json:"references,omitempty"`
	Head          string     `json:"head,omitempty"`
	Mentions      []int      `json:"mentions,omitempty"`
	Milestone     string     `json:"milestone,omitempty"`
	Labels        []string   `json:"labels"`
}

type Milestone struct {
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	State       string     `json:"state"`
	Description string     `json:"description,omitempty"`
	DueOn       *time.Time `json:"due_on,omitempty"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	OpenIssues  int        `json:"open_issues"`
}

type Label struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
}

type Tag struct {
	Name   string    `json:"name"`
	Commit string    `json:"commit"`
	Date   time.Time `json:"date"`
}

const (
	labelInProgress      = "status:in-progress"
	labelAwaitingRelease = "status:awaiting-release"
	labelPrereleased     = "status:prereleased"
	planningPrefix       = "planning:"
	labelInternalTooling = "internal-tooling"
)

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
		return nil, fmt.Errorf("%s: snapshot schema %d, this tool reads schema %d; take a new snapshot", path, s.Schema, SnapshotSchema)
	}
	s.normalize()
	return &s, nil
}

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
		sort.Ints(s.Pulls[i].References)
		sort.Strings(s.Pulls[i].Labels)
	}
}

func (s *Snapshot) Issue(n int) *Issue {
	i := sort.Search(len(s.Issues), func(i int) bool { return s.Issues[i].Number >= n })
	if i < len(s.Issues) && s.Issues[i].Number == n {
		return &s.Issues[i]
	}
	return nil
}

func (s *Snapshot) Milestone(title string) *Milestone {
	for i := range s.Milestones {
		if s.Milestones[i].Title == title {
			return &s.Milestones[i]
		}
	}
	return nil
}

func (i *Issue) HasLabel(label string) bool {
	for _, l := range i.Labels {
		if l == label {
			return true
		}
	}
	return false
}

func (i *Issue) Open() bool { return i.State == "open" }

func (i *Issue) Reopened() bool {
	for _, e := range i.Events {
		if e.Type == "reopened" {
			return true
		}
	}
	return false
}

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

var branchIssue = regexp.MustCompile(`^(?:[\w.-]+/)*(?:issue-)?(\d+)-`)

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

var (
	planningComment = regexp.MustCompile(`^\s*Planning:`)
	claimComment    = regexp.MustCompile(`(?i)^\s*(?:Work\s+)?claim\b`)
	claimReleased   = regexp.MustCompile(`(?i)^\s*(?:Work\s+)?claim\s+released\b`)
	claimStateDone  = regexp.MustCompile(`(?i)\bState:\s*released\b`)
	claimExpiry     = regexp.MustCompile(`(?i)\bExpires:\s*(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z)`)
	deliveryNote    = regexp.MustCompile(`(?i)^\s*(?:<!--\s*(?:delivery-checkpoint[^>]*|release-(?:aftermath|update):v\d+\.\d+\.\d+\s*)-->\s*)?(?:Delivery\s+(?:checkpoint|note)|Delivered\b|Work\s+claim\s+released\b)`)
	remainingList   = regexp.MustCompile(`(?m)^\s*#{1,6}\s*Remaining\b|\bRemaining:|\*\*Remaining\*\*|\*\*Remaining:\*\*`)
)

func IsPlanningComment(body string) bool { return planningComment.MatchString(body) }

func IsDeliveryNote(body string) bool { return deliveryNote.MatchString(body) }

func HasRemaining(body string) bool { return remainingList.MatchString(body) }

func IsProcessComment(body string) bool {
	return IsPlanningComment(body) || claimComment.MatchString(body) || IsDeliveryNote(body)
}

type Claim struct {
	Active  bool       `json:"active"`
	At      time.Time  `json:"at"`
	Expires *time.Time `json:"expires,omitempty"`
}

func (i *Issue) Unfinished() bool {
	if !i.Open() {
		return false
	}
	if i.HasLabel(labelInProgress) || !(i.HasLabel(labelAwaitingRelease) || i.HasLabel(labelPrereleased)) {
		return true
	}
	note := i.LastDeliveryNote()
	return note != nil && HasRemaining(note.Body)
}

func (i *Issue) ActiveClaim() *Claim {
	var claim *Claim
	for _, c := range i.Comments {
		switch {
		case claimReleased.MatchString(c.Body), claimComment.MatchString(c.Body) && claimStateDone.MatchString(c.Body):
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

func (i *Issue) PlanningComments() []Comment {
	var out []Comment
	for _, c := range i.Comments {
		if IsPlanningComment(c.Body) {
			out = append(out, c)
		}
	}
	return out
}

func (i *Issue) LastDeliveryNote() *Comment {
	for j := len(i.Comments) - 1; j >= 0; j-- {
		c := i.Comments[j]
		if IsDeliveryNote(c.Body) || (HasRemaining(c.Body) && !IsPlanningComment(c.Body)) {
			return &i.Comments[j]
		}
	}
	return nil
}
