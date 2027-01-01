package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strings"
	"time"
)

const updateMarker = "<!-- release-update:%s -->"

const (
	KindRC     = "rc"
	KindStable = "stable"
)

const (
	OpComment        = "comment"
	OpSetMilestone   = "set-milestone"
	OpAddLabel       = "add-label"
	OpRemoveLabel    = "remove-label"
	OpDescription    = "set-description"
	OpCloseMilestone = "close-milestone"
	OpBody           = "set-body"
)

type ItemState struct {
	State     string   `json:"state"`
	Milestone string   `json:"milestone,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Text      string   `json:"text,omitempty"`
}

type Action struct {
	Item         string     `json:"item"`
	Issue        int        `json:"issue,omitempty"`
	Milestone    int        `json:"milestone,omitempty"`
	Op           string     `json:"op"`
	Value        string     `json:"value,omitempty"`
	DueOn        *time.Time `json:"due_on,omitempty"`
	Reason       string     `json:"reason"`
	Precondition ItemState  `json:"precondition"`
	Result       string     `json:"result,omitempty"`
}

type Blocked struct {
	Issue     int    `json:"issue,omitempty"`
	Milestone string `json:"milestone,omitempty"`
	Title     string `json:"title,omitempty"`
	Reason    string `json:"reason"`
}

type PartialWork struct {
	Issue     int      `json:"issue"`
	Title     string   `json:"title"`
	Milestone string   `json:"milestone,omitempty"`
	Pulls     []int    `json:"pulls"`
	Progress  bool     `json:"in_progress_label"`
	Remaining string   `json:"remaining"`
	Labels    []string `json:"labels"`
}

type MilestoneSummary struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	State       string `json:"state"`
	Closed      int    `json:"closed"`
	Prereleased int    `json:"prereleased"`
	Awaiting    int    `json:"awaiting_release"`
	Open        int    `json:"open"`
	Description string `json:"description"`
}

type ReleaseUpdate struct {
	Tag       string            `json:"tag"`
	Version   string            `json:"version"`
	Kind      string            `json:"kind"`
	Repo      string            `json:"repo"`
	Released  time.Time         `json:"released"`
	Mode      string            `json:"mode"`
	Tags      string            `json:"tags"`
	Digest    string            `json:"digest"`
	Actions   []Action          `json:"actions"`
	Blocked   []Blocked         `json:"blocked"`
	Partial   []PartialWork     `json:"partial"`
	Remaining []AftermathMove   `json:"remaining"`
	Milestone *MilestoneSummary `json:"milestone,omitempty"`
	Views     int               `json:"views_issue,omitempty"`
	DocsDrift []DocsPin         `json:"docs_drift"`
}

type Ancestry interface {
	Reachable(rev string) (map[string]bool, error)
}

type UpdateOptions struct {
	Views  int
	Docs   fs.FS
	Now    time.Time
	Leases map[string]bool
	Tags   string
}

func deliveryMarkers(tag string) []string {
	return []string{fmt.Sprintf(updateMarker, tag), fmt.Sprintf(aftermathMarker, tag)}
}

func hasMarker(comments []Comment, markers []string) bool {
	for _, c := range comments {
		for _, m := range markers {
			if strings.Contains(c.Body, m) {
				return true
			}
		}
	}
	return false
}

func tracked(label string) bool {
	return label == labelInProgress || label == labelAwaitingRelease || label == labelPrereleased || strings.HasPrefix(label, planningPrefix)
}

func trackedLabels(labels []string) []string {
	out := []string{}
	for _, l := range labels {
		if tracked(l) {
			out = append(out, l)
		}
	}
	sort.Strings(out)
	return out
}

func completedIssue(i *Issue) bool {
	return !i.Open() && (i.StateReason == "completed" || i.StateReason == "")
}

func PlanReleaseUpdate(s *Snapshot, m *ReleaseMap, anc Ancestry, tag string, opt UpdateOptions) (*ReleaseUpdate, error) {
	rel, ok := ParseReleaseTag(tag)
	if !ok {
		return nil, fmt.Errorf("release-update needs a release tag vX.Y.Z or vX.Y.Z-rc.N, not %q", tag)
	}
	released, ok := m.ReleaseDate(tag)
	if !ok {
		return nil, fmt.Errorf("%s is not a release tag in this checkout; fetch tags first", tag)
	}
	reach, err := anc.Reachable(tag)
	if err != nil {
		return nil, err
	}
	version := rel.Version
	if !rel.Stable() && m.HasRelease("v"+version) {
		return nil, fmt.Errorf("v%s is published, so it supersedes %s: run release-update v%s instead", version, tag, version)
	}
	u := &ReleaseUpdate{
		Tag: tag, Version: version, Kind: KindRC, Repo: s.Repo, Released: released, Tags: opt.Tags,
		Actions: []Action{}, Blocked: []Blocked{}, Partial: []PartialWork{}, Remaining: []AftermathMove{}, DocsDrift: []DocsPin{},
	}
	if rel.Stable() {
		u.Kind = KindStable
	}
	ms := s.Milestone(version)
	block := func(i *Issue, reason string) {
		u.Blocked = append(u.Blocked, Blocked{Issue: i.Number, Title: i.Title, Reason: reason})
	}
	inMilestone := map[int]bool{}
	labelsAfter := map[int][]string{}

	for idx := range s.Issues {
		issue := &s.Issues[idx]
		e := m.Entry(issue.Number)
		if issue.Milestone == version {
			inMilestone[issue.Number] = true
		}
		labelsAfter[issue.Number] = issue.Labels
		if issue.HasLabel(labelInternalTooling) || e == nil {
			if issue.Open() && issue.Milestone == version && u.Kind == KindStable {
				u.Remaining = append(u.Remaining, AftermathMove{Issue: issue.Number, Title: issue.Title, Delivery: DeliveryNone, Propose: "remove the milestone (internal-tooling issues carry none, #709 rule 12)"})
			}
			continue
		}
		labelled := issue.HasLabel(labelAwaitingRelease) || issue.HasLabel(labelPrereleased)
		var inTag, missing []int
		allIn := len(e.Slices) > 0
		for _, sl := range e.Slices {
			switch {
			case sl.Release == "":
				missing = append(missing, sl.Pull)
				allIn = false
			case reach[sl.Commit]:
				if r, ok := ParseReleaseTag(sl.Release); ok && r.Version == version {
					inTag = append(inTag, sl.Pull)
				}
			default:
				allIn = false
			}
		}

		if issue.Open() {
			if labelled && (issue.Milestone == version || len(inTag) > 0) {
				block(issue, "open with a release label (#709 rule 4): close it when its acceptance is on main, or replace the label with status:in-progress; release-update never closes or relabels an open issue")
			}
			if issue.Milestone == version && u.Kind == KindStable {
				u.Remaining = append(u.Remaining, remainingMove(s, issue, e, version))
				continue
			}
			if len(inTag) > 0 {
				note := issue.LastDeliveryNote()
				remaining := "not stated: add a Remaining: list"
				if note != nil && HasRemaining(note.Body) {
					remaining = "stated in the last delivery note"
				} else if HasRemaining(issue.Body) {
					remaining = "stated in the issue body"
				}
				u.Partial = append(u.Partial, PartialWork{
					Issue: issue.Number, Title: issue.Title, Milestone: issue.Milestone, Pulls: inTag,
					Progress: issue.HasLabel(labelInProgress), Remaining: remaining, Labels: trackedLabels(issue.Labels),
				})
			}
			continue
		}
		if !completedIssue(issue) {
			continue
		}
		relevant := issue.Milestone == version || labelled || len(inTag) > 0
		if !relevant {
			continue
		}
		if len(e.Slices) == 0 {
			if issue.Milestone == version || labelled {
				block(issue, "no merged PR is linked, so its ancestry cannot be verified: link the PRs in -evidence, or leave it to triage")
			}
			continue
		}
		if len(missing) > 0 {
			block(issue, fmt.Sprintf("the merge commit of %s is absent from the checkout: fetch it, or record a verified equivalent commit in -evidence", pullList(missing)))
			continue
		}
		if !allIn {
			continue
		}
		done, ok := Completion(e)
		if !ok {
			continue
		}
		current := done.Version == version
		if !current && !(u.Kind == KindStable && labelled) {
			continue
		}
		if reason := ClaimBlock(issue.Comments, opt.Now, opt.Leases); reason != "" {
			block(issue, "work claim: "+reason)
			continue
		}
		before := ItemState{State: issue.State, Milestone: issue.Milestone, Labels: trackedLabels(issue.Labels)}
		item := fmt.Sprintf("#%d", issue.Number)
		why := "complete in " + done.Name
		if ev := sliceEvidence(e); ev != "" {
			why += " (" + ev + ")"
		}
		var acts []Action
		add := func(op, value, reason string) {
			acts = append(acts, Action{Item: item, Issue: issue.Number, Op: op, Value: value, Reason: reason, Precondition: before})
		}
		if current {
			switch {
			case issue.Milestone == version:
			case issue.Milestone != "":
				block(issue, fmt.Sprintf("milestone %s, but its work is complete in %s (#709 rule 2): a human or triage decides; release-update never moves a milestone", issue.Milestone, done.Name))
				continue
			case issue.HasLabel("planning:human"):
				block(issue, fmt.Sprintf("planning:human without a milestone, complete in %s: needs a human decision", done.Name))
				continue
			case ms == nil:
				block(issue, fmt.Sprintf("milestone %s does not exist: create it (planning) and rerun", version))
				continue
			default:
				acts = append(acts, Action{Item: item, Issue: issue.Number, Op: OpSetMilestone, Value: version, Milestone: ms.Number, Reason: why, Precondition: before})
			}
		}
		labels := append([]string(nil), issue.Labels...)
		if u.Kind == KindRC {
			if !issue.HasLabel(labelPrereleased) {
				add(OpAddLabel, labelPrereleased, why)
				labels = append(labels, labelPrereleased)
			}
			if issue.HasLabel(labelAwaitingRelease) {
				add(OpRemoveLabel, labelAwaitingRelease, why)
				labels = without(labels, labelAwaitingRelease)
			}
		} else {
			if current && !hasMarker(issue.Comments, deliveryMarkers(tag)) {
				acts = append([]Action{{Item: item, Issue: issue.Number, Op: OpComment, Value: deliveryComment(s.Repo, tag, done.Name), Reason: why, Precondition: before}}, acts...)
			}
			if !current {
				why = fmt.Sprintf("complete in %s, before %s; the release label is stale", done.Name, version)
			}
			for _, l := range []string{labelAwaitingRelease, labelPrereleased} {
				if issue.HasLabel(l) {
					add(OpRemoveLabel, l, why)
					labels = without(labels, l)
				}
			}
		}
		labelsAfter[issue.Number] = labels
		if current {
			inMilestone[issue.Number] = true
		}
		u.Actions = append(u.Actions, acts...)
	}

	if ms == nil {
		u.Blocked = append(u.Blocked, Blocked{Milestone: version, Reason: "no milestone " + version + ": create it (planning); its description and closing are skipped"})
	} else {
		u.planMilestone(s, m, ms, inMilestone, labelsAfter)
	}
	if opt.Views > 0 {
		if err := u.planViews(s, m, opt); err != nil {
			return nil, err
		}
	}
	if u.Kind == KindStable && opt.Docs != nil {
		if u.DocsDrift, err = docsDrift(opt.Docs, version); err != nil {
			return nil, err
		}
		if u.DocsDrift == nil {
			u.DocsDrift = []DocsPin{}
		}
	}
	u.Digest = digest(u)
	return u, nil
}

func (u *ReleaseUpdate) planMilestone(s *Snapshot, m *ReleaseMap, ms *Milestone, inMilestone map[int]bool, labelsAfter map[int][]string) {
	sum := &MilestoneSummary{Number: ms.Number, Title: ms.Title, State: ms.State}
	for n := range inMilestone {
		i := s.Issue(n)
		if i.Open() {
			sum.Open++
			continue
		}
		sum.Closed++
		for _, l := range labelsAfter[n] {
			switch l {
			case labelPrereleased:
				sum.Prereleased++
			case labelAwaitingRelease:
				sum.Awaiting++
			}
		}
	}
	d := milestoneText{Stable: u.Kind == KindStable, Version: u.Version, Date: u.Released.UTC().Format("2006-01-02"), Closed: sum.Closed, Prereleased: sum.Prereleased, Awaiting: sum.Awaiting, Open: sum.Open}
	if !d.Stable {
		d.Latest = latestRC(m, u.Version)
		if at, ok := m.ReleaseDate(d.Latest); ok {
			d.Date = at.UTC().Format("2006-01-02")
		}
	}
	text, err := MilestoneDescription(d)
	if err != nil {
		panic(err)
	}
	sum.Description = text
	u.Milestone = sum
	item := "milestone " + ms.Title
	before := ItemState{State: ms.State, Text: ms.Description}
	if !d.Stable && ms.State != "open" {
		u.Blocked = append(u.Blocked, Blocked{Milestone: ms.Title, Reason: fmt.Sprintf("closed although v%s is not published (#709 rule 9): reopen it (planning); its description is not regenerated", u.Version)})
		return
	}
	if !sameText(ms.Description, text) {
		u.Actions = append(u.Actions, Action{Item: item, Milestone: ms.Number, Op: OpDescription, Value: text, Reason: "generated from the snapshot (#709 rule 10)", Precondition: before})
	}
	if d.Stable && ms.State == "open" {
		if sum.Open > 0 {
			u.Blocked = append(u.Blocked, Blocked{Milestone: ms.Title, Reason: fmt.Sprintf("stays open: %d open issue(s) need a decision first (#709 rule 6)", sum.Open)})
			return
		}
		due := u.Released.UTC()
		u.Actions = append(u.Actions, Action{Item: item, Milestone: ms.Number, Op: OpCloseMilestone, DueOn: &due, Reason: fmt.Sprintf("v%s is published and the milestone holds no open issue (#709 rules 6 and 9)", u.Version), Precondition: before})
	}
}

func (u *ReleaseUpdate) planViews(s *Snapshot, m *ReleaseMap, opt UpdateOptions) error {
	u.Views = opt.Views
	vi := s.Issue(opt.Views)
	if vi == nil || !vi.Open() || !strings.HasPrefix(strings.ToLower(vi.Title), "planning views") {
		u.Blocked = append(u.Blocked, Blocked{Issue: opt.Views, Reason: "not an open issue titled \"Planning views…\" in the snapshot: pass -views with the planning-views issue, or -views 0"})
		return nil
	}
	next := u.Version
	if u.Kind == KindStable {
		next = nextMilestone(s, u.Version)
	}
	d := viewsText{Repo: s.Repo, Version: next}
	if ms := s.Milestone(next); ms != nil {
		d.Milestone = ms.Number
		d.Latest = latestRC(m, next)
	} else {
		d.Version = ""
	}
	body, err := PlanningViews(d)
	if err != nil {
		return err
	}
	if sameText(body, vi.Body) {
		return nil
	}
	if reason := ClaimBlock(vi.Comments, opt.Now, opt.Leases); reason != "" {
		u.Blocked = append(u.Blocked, Blocked{Issue: vi.Number, Title: vi.Title, Reason: "work claim: " + reason})
		return nil
	}
	u.Actions = append(u.Actions, Action{Item: fmt.Sprintf("#%d", vi.Number), Issue: vi.Number, Op: OpBody, Value: body, Reason: "planning views generated for milestone " + orNone(d.Version) + " (#709 rule 10)", Precondition: ItemState{State: vi.State, Text: vi.Body}})
	return nil
}

func remainingMove(s *Snapshot, issue *Issue, e *Entry, version string) AftermathMove {
	next := nextMilestone(s, version)
	move := AftermathMove{Issue: issue.Number, Title: issue.Title, Delivery: e.Delivery, Human: issue.HasLabel("planning:human")}
	move.Propose = "move to milestone " + next
	if next == "" {
		move.Propose = "remove the milestone (no later version milestone is open)"
	}
	if move.Human {
		move.Propose = "needs a human decision (planning:human); proposal: " + move.Propose
	}
	return move
}

func deliveryComment(repo, tag, done string) string {
	return fmt.Sprintf(updateMarker+"\nDelivered in [%s](https://github.com/%s/releases/tag/%s): the stable release contains this issue's work (complete since %s).", tag, tag, repo, tag, done)
}

func sliceEvidence(e *Entry) string {
	var out []string
	for _, sl := range e.Slices {
		if sl.Evidence != "" {
			out = append(out, fmt.Sprintf("#%d %s", sl.Pull, sl.Evidence))
		}
	}
	return strings.Join(out, "; ")
}

func sameText(a, b string) bool {
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), " \n") }
	return norm(a) == norm(b)
}

func without(xs []string, x string) []string {
	var out []string
	for _, y := range xs {
		if y != x {
			out = append(out, y)
		}
	}
	return out
}

func pullList(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprintf("PR #%d", n)
	}
	return strings.Join(parts, ", ")
}

func digest(u *ReleaseUpdate) string {
	data, err := json.Marshal(struct {
		Tag     string   `json:"tag"`
		Kind    string   `json:"kind"`
		Repo    string   `json:"repo"`
		Actions []Action `json:"actions"`
	}{u.Tag, u.Kind, u.Repo, u.Actions})
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type UpdateWriter interface {
	IssueState(n int) (*Issue, error)
	Comment(n int, body string) error
	AddLabel(n int, label string) error
	RemoveLabel(n int, label string) error
	SetIssueMilestone(n, milestone int) error
	EditIssueBody(n int, body string) error
	MilestoneState(number int) (*Milestone, error)
	MilestoneOpenIssues(number int) ([]int, error)
	SetMilestoneDescription(number int, text string) error
	CloseMilestone(number int, due time.Time) error
}

type actionGroup struct {
	key     string
	actions []*Action
}

func groupActions(actions []Action) []actionGroup {
	var groups []actionGroup
	index := map[string]int{}
	for i := range actions {
		a := &actions[i]
		if j, ok := index[a.Item]; ok {
			groups[j].actions = append(groups[j].actions, a)
			continue
		}
		index[a.Item] = len(groups)
		groups = append(groups, actionGroup{key: a.Item, actions: []*Action{a}})
	}
	return groups
}

func ApplyReleaseUpdate(u *ReleaseUpdate, w UpdateWriter, now time.Time, leases map[string]bool) (int, error) {
	writes := 0
	var errs []error
	var later []actionGroup
	for _, g := range groupActions(u.Actions) {
		a := g.actions[0]
		if a.Op == OpBody || a.Issue == 0 {
			later = append(later, g)
			continue
		}
		n, err := applyIssue(u, g, w, now, leases)
		writes += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	for _, g := range later {
		if len(errs) > 0 {
			for _, a := range g.actions {
				a.Result = "not attempted: earlier writes failed; rerun to finish"
			}
			continue
		}
		var n int
		var err error
		if g.actions[0].Op == OpBody {
			n, err = applyViews(g, w, now, leases)
		} else {
			n, err = applyMilestone(g, w)
		}
		writes += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	return writes, errors.Join(errs...)
}

func skip(g actionGroup, result string) {
	for _, a := range g.actions {
		if a.Result == "" {
			a.Result = result
		}
	}
}

func applyIssue(u *ReleaseUpdate, g actionGroup, w UpdateWriter, now time.Time, leases map[string]bool) (int, error) {
	first := g.actions[0]
	n := first.Issue
	cur, err := w.IssueState(n)
	if err != nil {
		skip(g, "failed: "+err.Error())
		return 0, fmt.Errorf("#%d: %w", n, err)
	}
	if reason := ClaimBlock(cur.Comments, now, leases); reason != "" {
		skip(g, "skipped: work claim: "+reason)
		return 0, fmt.Errorf("#%d: skipped, %s", n, reason)
	}
	if why := staleIssue(g, cur); why != "" {
		skip(g, "skipped: changed since the plan: "+why)
		return 0, fmt.Errorf("#%d changed since the plan (%s); left as it is", n, why)
	}
	writes := 0
	for _, a := range g.actions {
		var err error
		switch a.Op {
		case OpComment:
			if hasMarker(cur.Comments, deliveryMarkers(u.Tag)) {
				a.Result = "already in place"
				continue
			}
			err = w.Comment(n, a.Value)
		case OpSetMilestone:
			if cur.Milestone == a.Value {
				a.Result = "already in place"
				continue
			}
			err = w.SetIssueMilestone(n, a.Milestone)
		case OpAddLabel:
			if cur.HasLabel(a.Value) {
				a.Result = "already in place"
				continue
			}
			err = w.AddLabel(n, a.Value)
		case OpRemoveLabel:
			if !cur.HasLabel(a.Value) {
				a.Result = "already in place"
				continue
			}
			err = w.RemoveLabel(n, a.Value)
		default:
			err = fmt.Errorf("unknown operation %s", a.Op)
		}
		if err != nil {
			a.Result = "failed: " + err.Error()
			skip(g, "not attempted: an earlier write to this issue failed")
			return writes, fmt.Errorf("#%d %s: %w", n, a.Op, err)
		}
		a.Result = "written"
		writes++
	}
	return writes, nil
}

func staleIssue(g actionGroup, cur *Issue) string {
	before := g.actions[0].Precondition
	if cur.State != before.State {
		return fmt.Sprintf("state %s, planned from %s", cur.State, before.State)
	}
	if before.State == "closed" && !completedIssue(cur) {
		return "closed as " + cur.StateReason
	}
	target := before.Milestone
	allowed := map[string]bool{}
	for _, l := range before.Labels {
		allowed[l] = true
	}
	required := map[string]bool{}
	for _, l := range before.Labels {
		required[l] = true
	}
	for _, a := range g.actions {
		switch a.Op {
		case OpSetMilestone:
			target = a.Value
		case OpAddLabel:
			allowed[a.Value] = true
		case OpRemoveLabel:
			delete(required, a.Value)
		}
	}
	if cur.Milestone != before.Milestone && cur.Milestone != target {
		return fmt.Sprintf("milestone %s, planned from %s", orNone(cur.Milestone), orNone(before.Milestone))
	}
	now := trackedLabels(cur.Labels)
	for _, l := range now {
		if !allowed[l] {
			return "label " + l + " was added"
		}
	}
	for l := range required {
		if !cur.HasLabel(l) {
			return "label " + l + " was removed"
		}
	}
	return ""
}

func applyMilestone(g actionGroup, w UpdateWriter) (int, error) {
	first := g.actions[0]
	cur, err := w.MilestoneState(first.Milestone)
	if err != nil {
		skip(g, "failed: "+err.Error())
		return 0, fmt.Errorf("%s: %w", first.Item, err)
	}
	writes := 0
	for _, a := range g.actions {
		switch a.Op {
		case OpDescription:
			switch {
			case sameText(cur.Description, a.Value):
				a.Result = "already in place"
				continue
			case sameText(cur.Description, a.Precondition.Text):
			default:
				skip(g, "skipped: the description changed since the plan")
				return writes, fmt.Errorf("%s: the description changed since the plan; left as it is", a.Item)
			}
			if err := w.SetMilestoneDescription(a.Milestone, a.Value); err != nil {
				a.Result = "failed: " + err.Error()
				skip(g, "not attempted: an earlier write to this milestone failed")
				return writes, fmt.Errorf("%s description: %w", a.Item, err)
			}
		case OpCloseMilestone:
			if cur.State != "open" {
				a.Result = "already in place"
				continue
			}
			held, err := w.MilestoneOpenIssues(a.Milestone)
			if err != nil {
				a.Result = "failed: " + err.Error()
				return writes, fmt.Errorf("%s: %w", a.Item, err)
			}
			if len(held) > 0 {
				a.Result = "skipped: it holds open issues " + issueList(held)
				return writes, fmt.Errorf("%s changed since the plan: it holds open issues %s; left open", a.Item, issueList(held))
			}
			if err := w.CloseMilestone(a.Milestone, *a.DueOn); err != nil {
				a.Result = "failed: " + err.Error()
				return writes, fmt.Errorf("%s close: %w", a.Item, err)
			}
		default:
			return writes, fmt.Errorf("unknown operation %s", a.Op)
		}
		a.Result = "written"
		writes++
	}
	return writes, nil
}

func applyViews(g actionGroup, w UpdateWriter, now time.Time, leases map[string]bool) (int, error) {
	a := g.actions[0]
	cur, err := w.IssueState(a.Issue)
	if err != nil {
		a.Result = "failed: " + err.Error()
		return 0, fmt.Errorf("#%d: %w", a.Issue, err)
	}
	switch {
	case sameText(cur.Body, a.Value):
		a.Result = "already in place"
		return 0, nil
	case !cur.Open():
		a.Result = "skipped: the planning-views issue is closed"
		return 0, fmt.Errorf("#%d is closed; planning views left as they are", a.Issue)
	case !sameText(cur.Body, a.Precondition.Text):
		a.Result = "skipped: the body changed since the plan"
		return 0, fmt.Errorf("#%d: the body changed since the plan; left as it is", a.Issue)
	}
	if reason := ClaimBlock(cur.Comments, now, leases); reason != "" {
		a.Result = "skipped: work claim: " + reason
		return 0, fmt.Errorf("#%d: skipped, %s", a.Issue, reason)
	}
	if err := w.EditIssueBody(a.Issue, a.Value); err != nil {
		a.Result = "failed: " + err.Error()
		return 0, fmt.Errorf("#%d body: %w", a.Issue, err)
	}
	a.Result = "written"
	return 1, nil
}

func describe(a Action) string {
	switch a.Op {
	case OpComment:
		return "post the delivery comment"
	case OpSetMilestone:
		return "set milestone " + a.Value
	case OpAddLabel:
		return "add `" + a.Value + "`"
	case OpRemoveLabel:
		return "remove `" + a.Value + "`"
	case OpDescription:
		return "regenerate the description"
	case OpCloseMilestone:
		return "close it with due date " + a.DueOn.Format("2006-01-02")
	case OpBody:
		return "regenerate the body"
	}
	return a.Op
}

func WriteReleaseUpdate(w io.Writer, u *ReleaseUpdate) {
	kind := "prerelease"
	if u.Kind == KindStable {
		kind = "stable release"
	}
	fmt.Fprintf(w, "# Release update for %s (%s; %s)\n\n", u.Tag, kind, u.Mode)
	fmt.Fprintf(w, "Tag %s, published %s. Release tags: %s.\n\n", u.Tag, u.Released.UTC().Format("2006-01-02"), u.Tags)
	fmt.Fprintf(w, "Plan digest `%s` (`-apply -expect` refuses any other plan).\n", u.Digest)

	var issues, rest []Action
	for _, a := range u.Actions {
		if a.Issue != 0 && a.Op != OpBody {
			issues = append(issues, a)
		} else {
			rest = append(rest, a)
		}
	}
	groups := groupActions(issues)
	fmt.Fprintf(w, "\n## Issue updates (%d)\n\n", len(groups))
	if len(groups) == 0 {
		fmt.Fprintln(w, "None planned. Issues left alone for a reason are listed under \"Not changed\".")
	} else {
		fmt.Fprintln(w, "| Issue | Changes | Why |")
		fmt.Fprintln(w, "|---|---|---|")
	}
	for _, g := range groups {
		var changes []string
		for _, a := range g.actions {
			c := describe(*a)
			if a.Result != "" {
				c += " (" + a.Result + ")"
			}
			changes = append(changes, c)
		}
		fmt.Fprintf(w, "| %s | %s | %s |\n", g.key, cell(strings.Join(changes, "; ")), cell(g.actions[0].Reason))
	}

	fmt.Fprintf(w, "\n## Not changed: needs a decision, evidence or a retry (%d)\n\n", len(u.Blocked))
	if len(u.Blocked) == 0 {
		fmt.Fprintln(w, "None.")
	}
	for _, b := range u.Blocked {
		subject := "milestone " + b.Milestone
		if b.Issue != 0 {
			subject = fmt.Sprintf("#%d", b.Issue)
			if b.Title != "" {
				subject += " " + b.Title
			}
		}
		fmt.Fprintf(w, "- %s: %s\n", subject, b.Reason)
	}

	fmt.Fprintf(w, "\n## Open, with slices in %s: they stay open (%d)\n\n", u.Version, len(u.Partial))
	if len(u.Partial) == 0 {
		fmt.Fprintln(w, "None.")
	} else {
		fmt.Fprintln(w, "| Issue | Title | Slices | status:in-progress | Remaining |")
		fmt.Fprintln(w, "|---|---|---|---|---|")
	}
	for _, p := range u.Partial {
		progress := "yes"
		if !p.Progress {
			progress = "missing"
		}
		var pulls []string
		for _, n := range p.Pulls {
			pulls = append(pulls, fmt.Sprintf("#%d", n))
		}
		fmt.Fprintf(w, "| #%d | %s | %s | %s | %s |\n", p.Issue, cell(p.Title), strings.Join(pulls, ", "), progress, p.Remaining)
	}

	if u.Kind == KindStable {
		fmt.Fprintf(w, "\n## Still open in milestone %s: proposals only, nothing is moved (%d)\n\n", u.Version, len(u.Remaining))
		if len(u.Remaining) == 0 {
			fmt.Fprintln(w, "None.")
		} else {
			fmt.Fprintln(w, "| Issue | Title | Delivery | Proposal |")
			fmt.Fprintln(w, "|---|---|---|---|")
		}
		for _, m := range u.Remaining {
			fmt.Fprintf(w, "| #%d | %s | %s | %s |\n", m.Issue, cell(m.Title), m.Delivery, cell(m.Propose))
		}
	}

	fmt.Fprintf(w, "\n## Milestone %s\n\n", u.Version)
	if u.Milestone == nil {
		fmt.Fprintln(w, "Missing.")
	} else {
		ms := u.Milestone
		fmt.Fprintf(w, "%s, %d closed (%d prereleased, %d awaiting release), %d open after this update.\n", ms.State, ms.Closed, ms.Prereleased, ms.Awaiting, ms.Open)
	}
	for _, a := range rest {
		result := ""
		if a.Result != "" {
			result = " (" + a.Result + ")"
		}
		fmt.Fprintf(w, "\n- %s: %s%s.\n", a.Item, describe(a), result)
		if a.Op == OpDescription || a.Op == OpBody {
			fmt.Fprintf(w, "\n<details><summary>Generated text</summary>\n\n````markdown\n%s\n````\n\n</details>\n", strings.TrimRight(a.Value, "\n"))
		}
	}
	if len(rest) == 0 {
		fmt.Fprintln(w, "\nNo change planned to the description or the planning views; see \"Not changed\" for anything skipped.")
	}

	if u.Kind == KindStable {
		fmt.Fprintf(w, "\n## Docs naming an older install version (%d)\n\n", len(u.DocsDrift))
		if len(u.DocsDrift) == 0 {
			fmt.Fprintln(w, "None.")
		} else {
			fmt.Fprintln(w, "File these as issues; release-update does not edit docs.")
			fmt.Fprintln(w)
		}
		for _, p := range u.DocsDrift {
			fmt.Fprintf(w, "- %s:%d `%s`\n", p.File, p.Line, p.Text)
		}
	}
}
