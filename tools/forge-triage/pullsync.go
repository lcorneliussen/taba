package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"taba.sh/taba/internal/gitref"
)

var defaultMain = gitref.RemoteBranch("origin", "main").String()

const OpClearMilestone = "clear-milestone"

const dryRun = "dry run: nothing written"

type IssueBasis struct {
	Issue     int    `json:"issue"`
	Milestone string `json:"milestone,omitempty"`
	Tooling   bool   `json:"internal_tooling,omitempty"`
}

type PullAction struct {
	Op        string `json:"op"`
	Value     string `json:"value,omitempty"`
	Milestone int    `json:"milestone,omitempty"`
	Result    string `json:"result,omitempty"`
}

type PullChange struct {
	Pull         int           `json:"pull"`
	Kind         string        `json:"kind"`
	Reason       string        `json:"reason"`
	Precondition ItemState     `json:"precondition"`
	Closing      []int         `json:"closing_issues,omitempty"`
	References   []int         `json:"references,omitempty"`
	Issues       []IssueBasis  `json:"issues,omitempty"`
	Tooling      *ToolingCheck `json:"tooling_check,omitempty"`
	Actions      []PullAction  `json:"actions"`
}

type PullNote struct {
	Pull   int    `json:"pull"`
	Reason string `json:"reason"`
}

type PullSync struct {
	Repo     string       `json:"repo"`
	Scope    string       `json:"scope"`
	Mode     string       `json:"mode"`
	Tags     string       `json:"tags"`
	Digest   string       `json:"digest"`
	Checked  int          `json:"checked"`
	Findings []Finding    `json:"findings"`
	Changes  []PullChange `json:"changes"`
	Skipped  []PullNote   `json:"skipped"`
}

type PullOptions struct {
	Scope string
	Main  string
	Tags  string
}

const (
	pullOpen   = "open"
	pullMerged = "merged"

	pullRule = "13"
)

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?(?:-->|\z)`)
	scopeList   = regexp.MustCompile(`^[1-9][0-9]{0,8}(?:,[1-9][0-9]{0,8})*$`)
	numberText  = regexp.MustCompile(`#(\d+)|/issues/(\d+)`)
)

const referenceWords = `(?:[Cc]los(?:e|es|ed)|[Ff]ix(?:es|ed)?|[Rr]esolv(?:e|es|ed)|[Rr]efs?|[Rr]eferences|Part of|Implements|Delivers)`

func prose(body string) string {
	src := []byte(body)
	var out strings.Builder
	_ = ast.Walk(goldmark.DefaultParser().Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			if n.Type() == ast.TypeBlock {
				out.WriteString("\n")
			}
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Blockquote, *ast.CodeBlock, *ast.FencedCodeBlock, *ast.Image, *ast.RawHTML:
			return ast.WalkSkipChildren, nil
		case *ast.HTMLBlock:
			if n.HTMLBlockType == ast.HTMLBlockType6 || n.HTMLBlockType == ast.HTMLBlockType7 {
				out.WriteString(htmlComment.ReplaceAllString(string(n.Lines().Value(src)), " ` "))
			}
			return ast.WalkSkipChildren, nil
		case *ast.CodeSpan:
			out.WriteString("`")
			return ast.WalkSkipChildren, nil
		case *ast.Link:
			fmt.Fprintf(&out, "[](%s)", n.Destination)
			return ast.WalkSkipChildren, nil
		case *ast.AutoLink:
			out.Write(n.URL(src))
		case *ast.Text:
			out.Write(n.Segment.Value(src))
			if n.SoftLineBreak() || n.HardLineBreak() {
				out.WriteString("\n")
			}
		}
		return ast.WalkContinue, nil
	})
	return out.String()
}

func References(body, repo string) []int {
	own := regexp.QuoteMeta(repo)
	url := `https://github\.com/` + own + `/issues/\d+\b`
	item := `(?:\[[^\]\n]*\]\(` + url + `\)|` + url + `|(?:` + own + `)?#\d+\b)`
	re := regexp.MustCompile(`(?m)(?:^[\s*_+-]*|[.;!?)]\s+|\()` + referenceWords + `:?[ \t]+(` + item + `(?:(?:,[ \t]*and|,|[ \t]and|[ \t]&)[ \t]*` + item + `)*)`)
	linked := regexp.MustCompile(`\[[^\]\n]*\]\(`)
	var out []int
	for rest := prose(strings.ReplaceAll(body, "\r\n", "\n")); ; {
		at := re.FindStringSubmatchIndex(rest)
		if at == nil {
			break
		}
		for _, m := range numberText.FindAllStringSubmatch(linked.ReplaceAllString(rest[at[2]:at[3]], "("), -1) {
			if n, err := strconv.Atoi(m[1] + m[2]); err == nil && n > 0 && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		rest = rest[at[3]:]
	}
	sort.Ints(out)
	return out
}

func (p *Pull) HasLabel(label string) bool { return slices.Contains(p.Labels, label) }

func (s *Snapshot) checkPullMetadata() error {
	for _, p := range s.Pulls {
		if p.Labels == nil {
			return fmt.Errorf("the snapshot does not record the labels and milestone of PR #%d; take a new snapshot", p.Number)
		}
	}
	return nil
}

func BuildingVersion(s *Snapshot, m *ReleaseMap) string {
	latest := Release{Version: "0.0.0"}
	if n := len(m.Releases); n > 0 {
		latest, _ = ParseReleaseTag(m.Releases[n-1])
		if !latest.Stable() {
			return latest.Version
		}
	}
	return nextMilestone(s, latest.Version)
}

type pullScope struct {
	text    string
	kinds   []string
	numbers []int
	tag     *Release
	reach   map[string]bool
}

func parsePullScope(s *Snapshot, m *ReleaseMap, git Ancestry, text string) (*pullScope, error) {
	switch {
	case text == "all":
		return &pullScope{text: text, kinds: []string{pullOpen, pullMerged}}, nil
	case text == pullOpen || text == pullMerged:
		return &pullScope{text: text, kinds: []string{text}}, nil
	case scopeList.MatchString(text):
		sc := &pullScope{kinds: []string{pullOpen, pullMerged, "closed"}}
		for _, f := range strings.Split(text, ",") {
			n, err := strconv.Atoi(f)
			if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(s.Pulls, func(p Pull) bool { return p.Number == n }) {
				return nil, fmt.Errorf("#%d is not a pull request of %s", n, s.Repo)
			}
			sc.numbers = append(sc.numbers, n)
		}
		sort.Ints(sc.numbers)
		sc.numbers = slices.Compact(sc.numbers)
		parts := make([]string, len(sc.numbers))
		for i, n := range sc.numbers {
			parts[i] = strconv.Itoa(n)
		}
		sc.text = strings.Join(parts, ",")
		return sc, nil
	}
	rel, ok := ParseReleaseTag(text)
	if !ok {
		return nil, fmt.Errorf("-scope %q: use all, open, merged, a release tag vX.Y.Z or vX.Y.Z-rc.N, or pull request numbers N[,N...]", text)
	}
	if !m.HasRelease(rel.Name) {
		return nil, fmt.Errorf("%s is not a published release tag (fetch tags first; a tag the forge lacks does not count)", rel.Name)
	}
	reach, err := git.Reachable(rel.Name)
	if err != nil {
		return nil, err
	}
	return &pullScope{text: rel.Name, kinds: []string{pullMerged}, tag: &rel, reach: reach}, nil
}

func (sc *pullScope) includes(p *Pull, m *ReleaseMap) bool {
	if !slices.Contains(sc.kinds, p.State) {
		return false
	}
	if sc.numbers != nil {
		return slices.Contains(sc.numbers, p.Number)
	}
	if sc.tag != nil {
		r, ok := ParseReleaseTag(m.PullRelease(p))
		return ok && sc.reach[p.MergeCommit] && r.Version == sc.tag.Version
	}
	return true
}

type pullPlanner struct {
	s        *Snapshot
	m        *ReleaseMap
	git      Ancestry
	mainRef  string
	onMain   map[string]bool
	building string
	out      *PullSync
}

type pullTarget struct {
	milestone string
	tooling   bool
	inferred  bool
	reason    string
	undecided string
	fix       string
	skip      string
	check     *ToolingCheck
}

func PlanPullSync(s *Snapshot, m *ReleaseMap, git Ancestry, opt PullOptions) (*PullSync, error) {
	if err := s.checkPullMetadata(); err != nil {
		return nil, err
	}
	sc, err := parsePullScope(s, m, git, opt.Scope)
	if err != nil {
		return nil, err
	}
	y := &pullPlanner{s: s, m: m, git: git, mainRef: opt.Main, building: BuildingVersion(s, m), out: &PullSync{
		Repo: s.Repo, Scope: sc.text, Tags: opt.Tags, Findings: []Finding{}, Changes: []PullChange{}, Skipped: []PullNote{},
	}}
	for i := range s.Pulls {
		p := &s.Pulls[i]
		if !sc.includes(p, m) {
			continue
		}
		y.out.Checked++
		if p.State == "closed" {
			y.skip(p, "closed without merging; no rule applies")
			continue
		}
		if err := y.plan(p); err != nil {
			return nil, err
		}
	}
	y.out.Digest = pullDigest(y.out)
	return y.out, nil
}

func pullDigest(y *PullSync) string {
	data, err := json.Marshal(struct {
		Repo    string       `json:"repo"`
		Scope   string       `json:"scope"`
		Changes []PullChange `json:"changes"`
	}{y.Repo, y.Scope, y.Changes})
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (y *pullPlanner) skip(p *Pull, reason string) {
	y.out.Skipped = append(y.out.Skipped, PullNote{Pull: p.Number, Reason: reason})
}

func (y *pullPlanner) basis(p *Pull) []IssueBasis {
	numbers := append(append([]int(nil), p.ClosingIssues...), p.References...)
	if n := BranchIssue(p.HeadRef); n != 0 {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)
	var out []IssueBasis
	for _, n := range slices.Compact(numbers) {
		if i := y.s.Issue(n); i != nil {
			out = append(out, basisOf(i))
		}
	}
	return out
}

func basisOf(i *Issue) IssueBasis {
	return IssueBasis{Issue: i.Number, Milestone: i.Milestone, Tooling: i.HasLabel(labelInternalTooling)}
}

func (y *pullPlanner) target(p *Pull, issues []IssueBasis) (pullTarget, error) {
	if p.HasLabel(labelInternalTooling) {
		return pullTarget{tooling: true, reason: "labelled internal-tooling"}, nil
	}
	if len(issues) > 0 && !slices.ContainsFunc(issues, func(b IssueBasis) bool { return !b.Tooling }) {
		reason := "every issue it closes or references is internal-tooling: " + basisList(issues)
		check, blocked, fix := y.toolingCheck(p)
		if blocked != "" {
			return pullTarget{undecided: reason + ", but " + blocked, fix: fix}, nil
		}
		return pullTarget{tooling: true, inferred: true, reason: reason, check: check}, nil
	}
	if p.State == pullMerged {
		return y.mergedTarget(p)
	}
	return y.openTarget(issues), nil
}

func (y *pullPlanner) mergedTarget(p *Pull) (pullTarget, error) {
	version, reason := "", ""
	switch release := y.m.PullRelease(p); release {
	case "":
		return pullTarget{undecided: "its merge commit is absent from the checkout", fix: "fetch the full history and tags and rerun; if the commit no longer exists, exclude the PR in lint.json with the reason"}, nil
	case Unreleased:
		if y.onMain == nil {
			reach, err := y.git.Reachable(y.mainRef)
			if err != nil {
				return pullTarget{}, fmt.Errorf("-main %s: %w", y.mainRef, err)
			}
			y.onMain = reach
		}
		if !y.onMain[p.MergeCommit] {
			return pullTarget{skip: fmt.Sprintf("merged into %q and not on main yet; its milestone follows when a release or main contains it", p.BaseRef)}, nil
		}
		if y.building == "" {
			return pullTarget{undecided: "merged on main, but no later version milestone is open", fix: "create the milestone of the version main is building (planning)"}, nil
		}
		version, reason = y.building, "merged on main, in no release tag; main is building "+y.building
	default:
		r, _ := ParseReleaseTag(release)
		version, reason = r.Version, "first released in "+release
		if y.s.Milestone(version) == nil && p.Milestone == "" {
			return pullTarget{skip: "first released in " + release + ", which has no milestone; none is created for it"}, nil
		}
	}
	if y.s.Milestone(version) == nil {
		return pullTarget{undecided: reason + ", but milestone " + version + " does not exist", fix: "the planner creates milestone " + version + ", or sets the right milestone on the PR by hand; pr-sync never creates one"}, nil
	}
	return pullTarget{milestone: version, reason: reason}, nil
}

func (y *pullPlanner) openTarget(issues []IssueBasis) pullTarget {
	if len(issues) == 0 {
		return pullTarget{undecided: "it closes or references no issue", fix: "name its issue in the body (Closes #N or Refs #N), or label it internal-tooling"}
	}
	var titles []string
	tooling := false
	for _, b := range issues {
		if b.Tooling {
			tooling = true
		} else if b.Milestone != "" && !slices.Contains(titles, b.Milestone) {
			titles = append(titles, b.Milestone)
		}
	}
	list := basisList(issues)
	if len(titles) > 1 || tooling && len(titles) > 0 {
		return pullTarget{undecided: "its issues target different releases: " + list, fix: "split the PR, or decide on the issues which release it belongs to; pr-sync never chooses"}
	}
	if len(titles) == 0 {
		return pullTarget{reason: "its issues have no milestone: " + list}
	}
	ms := y.s.Milestone(titles[0])
	if !versionTitle.MatchString(titles[0]) || ms == nil {
		return pullTarget{undecided: fmt.Sprintf("milestone %q of its issues is not a release version (#709 rule 1): %s", titles[0], list), fix: "set a version milestone on the issue"}
	}
	if ms.State != "open" {
		return pullTarget{undecided: fmt.Sprintf("its issues are in %s, which is closed: %s", titles[0], list), fix: "reference the issue that tracks the remaining work, in an open milestone"}
	}
	return pullTarget{milestone: titles[0], reason: "follows its issues: " + list}
}

func basisList(issues []IssueBasis) string {
	parts := make([]string, len(issues))
	for i, b := range issues {
		where := orNone(b.Milestone)
		if b.Tooling {
			where = labelInternalTooling
		}
		parts[i] = fmt.Sprintf("#%d (%s)", b.Issue, where)
	}
	return strings.Join(parts, ", ")
}

func issueOnlyLabel(label string) bool {
	return strings.HasPrefix(label, "status:") || strings.HasPrefix(label, planningPrefix)
}

func pullLabels(labels []string) []string {
	var out []string
	for _, l := range labels {
		if issueOnlyLabel(l) || l == labelInternalTooling {
			out = append(out, l)
		}
	}
	sort.Strings(out)
	return out
}

func (y *pullPlanner) plan(p *Pull) error {
	issues := y.basis(p)
	target, err := y.target(p, issues)
	if err != nil {
		return err
	}
	severity, state := Error, "closed"
	if p.State == pullOpen {
		severity, state = Warning, "open"
	}
	change := PullChange{Pull: p.Number, Kind: p.State, Reason: target.reason, Precondition: ItemState{State: state, Milestone: p.Milestone, Labels: pullLabels(p.Labels)}}
	if target.inferred || p.State == pullOpen && !target.tooling && target.undecided == "" {
		change.Closing, change.References, change.Issues = p.ClosingIssues, p.References, issues
	}
	fix := fmt.Sprintf("the repository owner runs the PR sync workflow with scope %d", p.Number)

	if target.tooling && !p.HasLabel(labelInternalTooling) {
		change.Tooling = target.check
		change.Actions = append(change.Actions, PullAction{Op: OpAddLabel, Value: labelInternalTooling})
	}
	switch {
	case target.skip != "":
		y.skip(p, target.skip)
	case target.undecided != "":
		y.out.Findings = append(y.out.Findings, Finding{Rule: pullRule, Check: "pull-undecided", Severity: Warning, Pull: p.Number, Expected: "undecided", Actual: orNone(p.Milestone), Message: target.undecided, Fix: target.fix})
	case target.milestone != p.Milestone:
		act := PullAction{Op: OpClearMilestone}
		if target.milestone != "" {
			act = PullAction{Op: OpSetMilestone, Value: target.milestone, Milestone: y.s.Milestone(target.milestone).Number}
		}
		change.Actions = append(change.Actions, act)
		y.out.Findings = append(y.out.Findings, Finding{Rule: pullRule, Check: "pull-milestone", Severity: severity, Pull: p.Number, Expected: orNone(target.milestone), Actual: orNone(p.Milestone), Message: target.reason, Fix: fix})
	}

	want := []string{}
	for _, l := range change.Precondition.Labels {
		if issueOnlyLabel(l) {
			change.Actions = append(change.Actions, PullAction{Op: OpRemoveLabel, Value: l})
		} else {
			want = append(want, l)
		}
	}
	if target.tooling && !p.HasLabel(labelInternalTooling) {
		want = append(want, labelInternalTooling)
	}
	if !slices.Equal(want, change.Precondition.Labels) {
		why := "status:* and planning:* labels belong on the issue"
		if target.inferred {
			why = target.reason
		}
		y.out.Findings = append(y.out.Findings, Finding{Rule: pullRule, Check: "pull-labels", Severity: severity, Pull: p.Number, Expected: orNone(strings.Join(want, ", ")), Actual: orNone(strings.Join(change.Precondition.Labels, ", ")), Message: why, Fix: fix})
		if change.Reason == "" {
			change.Reason = why
		}
	}
	if len(change.Actions) > 0 {
		y.out.Changes = append(y.out.Changes, change)
	}
	return nil
}

type PullWriter interface {
	IssueState(n int) (*Issue, error)
	PullLinks(n int) (*PullLinks, error)
	AddLabel(n int, label string) error
	RemoveLabel(n int, label string) error
	SetIssueMilestone(n, milestone int) error
	ClearIssueMilestone(n int) error
}

type PullLinks struct {
	Closing  []int
	Mentions []int
	Head     string
	BaseRef  string
}

const linksQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){nameWithOwner pullRequest(number:$number){title body headRefOid baseRefName closingIssuesReferences(first:100){pageInfo{hasNextPage} nodes{number repository{nameWithOwner}}}}}}`

func (g ghWriter) PullLinks(n int) (*PullLinks, error) {
	owner, name, _ := strings.Cut(g.repo, "/")
	var out struct {
		Repository struct {
			NameWithOwner string `json:"nameWithOwner"`
			PullRequest   struct {
				Title                   string        `json:"title"`
				Body                    string        `json:"body"`
				HeadRefOid              string        `json:"headRefOid"`
				BaseRefName             string        `json:"baseRefName"`
				ClosingIssuesReferences closingIssues `json:"closingIssuesReferences"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	if err := (ghGraphQL{}).Query(linksQuery, map[string]any{"owner": owner, "name": name, "number": n}, &out); err != nil {
		return nil, err
	}
	p := out.Repository.PullRequest
	if p.ClosingIssuesReferences.PageInfo.HasNextPage {
		return nil, fmt.Errorf("pull request #%d closes more than 100 issues", n)
	}
	return &PullLinks{Closing: p.ClosingIssuesReferences.in(out.Repository.NameWithOwner), Mentions: Mentions(p.Title, p.Body, g.repo), Head: p.HeadRefOid, BaseRef: p.BaseRefName}, nil
}

func ApplyPullSync(y *PullSync, w PullWriter, now time.Time, leases map[string]bool) (int, error) {
	writes := 0
	var errs []error
	for i := range y.Changes {
		n, err := applyPull(y.Repo, &y.Changes[i], w, now, leases)
		writes += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	return writes, errors.Join(errs...)
}

func (c *PullChange) leave(result string) {
	for i := range c.Actions {
		if c.Actions[i].Result == "" {
			c.Actions[i].Result = result
		}
	}
}

func applyPull(repo string, c *PullChange, w PullWriter, now time.Time, leases map[string]bool) (int, error) {
	cur, err := w.IssueState(c.Pull)
	if err != nil {
		c.leave("failed: " + err.Error())
		return 0, fmt.Errorf("PR #%d: %w", c.Pull, err)
	}
	if reason := ClaimBlock(cur.Comments, now, leases); reason != "" {
		c.leave("skipped: work claim: " + reason)
		return 0, fmt.Errorf("PR #%d: skipped, %s", c.Pull, reason)
	}
	why := c.stale(cur)
	if why == "" && len(c.Issues) > 0 && !slices.Equal(References(cur.Body, repo), c.References) {
		why = "the issues its body references changed"
	}
	if why == "" && (len(c.Issues) > 0 || c.Tooling != nil) {
		links, err := w.PullLinks(c.Pull)
		if err != nil {
			c.leave("failed: " + err.Error())
			return 0, fmt.Errorf("PR #%d: %w", c.Pull, err)
		}
		why = c.moved(links)
	}
	for _, b := range c.Issues {
		if why != "" {
			break
		}
		issue, err := w.IssueState(b.Issue)
		if err != nil {
			c.leave("failed: " + err.Error())
			return 0, fmt.Errorf("PR #%d: its issue #%d: %w", c.Pull, b.Issue, err)
		}
		issue.Number = b.Issue
		if basisOf(issue) != b {
			why = fmt.Sprintf("the milestone or internal-tooling label of its issue #%d changed", b.Issue)
		}
	}
	if why != "" {
		c.leave("skipped: changed since the plan: " + why)
		return 0, fmt.Errorf("PR #%d changed since the plan (%s); left as it is", c.Pull, why)
	}
	writes := 0
	for i := range c.Actions {
		a := &c.Actions[i]
		var done bool
		var write func() error
		switch a.Op {
		case OpSetMilestone:
			done, write = cur.Milestone == a.Value, func() error { return w.SetIssueMilestone(c.Pull, a.Milestone) }
		case OpClearMilestone:
			done, write = cur.Milestone == "", func() error { return w.ClearIssueMilestone(c.Pull) }
		case OpAddLabel:
			done, write = cur.HasLabel(a.Value), func() error { return w.AddLabel(c.Pull, a.Value) }
		case OpRemoveLabel:
			done, write = !cur.HasLabel(a.Value), func() error { return w.RemoveLabel(c.Pull, a.Value) }
		default:
			return writes, fmt.Errorf("PR #%d: unknown operation %s", c.Pull, a.Op)
		}
		if done {
			a.Result = "already in place"
			continue
		}
		if err := write(); err != nil {
			a.Result = "failed: " + err.Error()
			c.leave("not attempted: an earlier write to this pull request failed")
			return writes, fmt.Errorf("PR #%d %s: %w", c.Pull, a.Op, err)
		}
		a.Result = "written"
		writes++
	}
	return writes, nil
}

func (c *PullChange) moved(links *PullLinks) string {
	t := c.Tooling
	switch {
	case len(c.Issues) > 0 && !slices.Equal(links.Closing, c.Closing):
		return "the issues it closes changed"
	case t == nil:
		return ""
	case links.Head != t.Head:
		return "its head commit changed"
	case links.BaseRef != t.BaseRef:
		return "its base branch changed"
	case !slices.Equal(links.Mentions, t.Mentions):
		return "the issues its title or body mention changed"
	}
	return ""
}

func (c *PullChange) stale(cur *Issue) string {
	before := c.Precondition
	if cur.State != before.State {
		return fmt.Sprintf("state %s, planned from %s", cur.State, before.State)
	}
	target := before.Milestone
	after := slices.Clone(before.Labels)
	for _, a := range c.Actions {
		switch a.Op {
		case OpSetMilestone:
			target = a.Value
		case OpClearMilestone:
			target = ""
		case OpAddLabel:
			after = append(after, a.Value)
		case OpRemoveLabel:
			after = without(after, a.Value)
		}
	}
	if cur.Milestone != before.Milestone && cur.Milestone != target {
		return fmt.Sprintf("milestone %s, planned from %s", orNone(cur.Milestone), orNone(before.Milestone))
	}
	now := pullLabels(cur.Labels)
	for _, l := range now {
		if !slices.Contains(before.Labels, l) && !slices.Contains(after, l) {
			return "label " + l + " was added"
		}
	}
	for _, l := range before.Labels {
		if slices.Contains(after, l) && !slices.Contains(now, l) {
			return "label " + l + " was removed"
		}
	}
	return ""
}

type pullArgs struct {
	snapshot, gitDir, scope, main, expect string
	apply, asJSON                         bool
	leases                                leaseFlag
}

func pullSync(stdout io.Writer, e env, a pullArgs) error {
	if a.apply && a.snapshot != "" {
		return errors.New("-apply plans from a fresh snapshot; leave out -snapshot")
	}
	if a.apply && a.expect == "" {
		return errors.New("-apply needs -expect with the digest of the dry run you reviewed")
	}
	var s *Snapshot
	var err error
	tags := "from the snapshot's checkout, not checked against the forge"
	if a.snapshot != "" {
		s, err = ReadSnapshot(a.snapshot)
	} else {
		fresh := e.fresh
		if fresh == nil {
			fresh = freshSnapshot(e.api, e.now())
		}
		s, tags, err = fresh(e.repo, a.gitDir)
	}
	if err != nil {
		return err
	}
	git := Git{Dir: a.gitDir}
	m, err := BuildReleaseMap(s, nil, git)
	if err != nil {
		return err
	}
	y, err := PlanPullSync(s, m, git, PullOptions{Scope: a.scope, Main: a.main, Tags: tags})
	if err != nil {
		return err
	}
	y.Mode = dryRun
	if a.expect != "" && a.expect != y.Digest && len(y.Changes) > 0 {
		return fmt.Errorf("the plan's digest is %s, not the expected %s: the forge or the checkout changed since the reviewed dry run; review a new dry run", y.Digest, a.expect)
	}
	var applyErr error
	if a.apply {
		w := e.pulls
		if w == nil {
			w = ghWriter{repo: s.Repo}
		}
		var n int
		n, applyErr = ApplyPullSync(y, w, e.now(), a.leases)
		y.Mode = fmt.Sprintf("applied: %d write(s)", n)
		if applyErr != nil {
			y.Mode += "; incomplete, review a new dry run to finish"
		}
		fmt.Fprintf(os.Stderr, "pr-sync: %d write(s)\n", n)
	}
	if a.asJSON {
		if err := writeJSON(stdout, "", y); err != nil {
			return err
		}
	} else {
		WritePullSync(stdout, y)
	}
	return applyErr
}

func describePull(a PullAction) string {
	if a.Op == OpClearMilestone {
		return "remove the milestone"
	}
	return describe(Action{Op: a.Op, Value: a.Value})
}

func WritePullSync(w io.Writer, y *PullSync) {
	fmt.Fprintf(w, "# Pull request milestones and labels, scope %s (%s)\n\n", y.Scope, y.Mode)
	fmt.Fprintf(w, "%d pull request(s) checked. Release tags: %s.\n\n", y.Checked, y.Tags)
	fmt.Fprintf(w, "Plan digest `%s` (`-apply -expect` refuses any other plan).\n", y.Digest)
	if len(y.Changes) > 0 && y.Mode == dryRun {
		when := ""
		if _, ok := ParseReleaseTag(y.Scope); ok {
			when = ", once that release is published"
		}
		fmt.Fprintf(w, "To write it, the repository owner starts the PR sync workflow from main with scope `%s`, this digest and dry run off%s.\n", y.Scope, when)
	}

	fmt.Fprintf(w, "\n## Changes (%d)\n\n", len(y.Changes))
	if len(y.Changes) == 0 {
		fmt.Fprintln(w, "None planned.")
	} else {
		fmt.Fprintln(w, "| PR | State | Milestone now | Changes | Why |")
		fmt.Fprintln(w, "|---|---|---|---|---|")
	}
	for _, c := range y.Changes {
		var changes []string
		for _, a := range c.Actions {
			text := describePull(a)
			if a.Result != "" {
				text += " (" + a.Result + ")"
			}
			changes = append(changes, text)
		}
		fmt.Fprintf(w, "| #%d | %s | %s | %s | %s |\n", c.Pull, c.Kind, cell(orNone(c.Precondition.Milestone)), cell(strings.Join(changes, "; ")), cell(c.Reason))
	}

	var undecided []Finding
	for _, f := range y.Findings {
		if f.Check == "pull-undecided" {
			undecided = append(undecided, f)
		}
	}
	fmt.Fprintf(w, "\n## Milestone needs a decision (%d)\n\n", len(undecided))
	if len(undecided) == 0 {
		fmt.Fprintln(w, "None.")
	}
	for _, f := range undecided {
		fmt.Fprintf(w, "- #%d (milestone %s): %s. Fix: %s.\n", f.Pull, f.Actual, f.Message, f.Fix)
	}

	reasons := map[string][]int{}
	for _, n := range y.Skipped {
		reasons[n.Reason] = append(reasons[n.Reason], n.Pull)
	}
	keys := make([]string, 0, len(reasons))
	for r := range reasons {
		keys = append(keys, r)
	}
	sort.Strings(keys)
	fmt.Fprintf(w, "\n## No milestone expected (%d)\n\n", len(y.Skipped))
	if len(keys) == 0 {
		fmt.Fprintln(w, "None.")
	}
	for _, r := range keys {
		fmt.Fprintf(w, "- %s: %s\n", issueList(reasons[r]), r)
	}
}
