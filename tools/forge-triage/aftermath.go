package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"taba.sh/taba/internal/forgecli"
)

const aftermathMarker = "<!-- release-aftermath:%s -->"

type Aftermath struct {
	Version   string           `json:"version"`
	Tag       string           `json:"tag"`
	Released  time.Time        `json:"released"`
	Close     []AftermathClose `json:"close"`
	Remaining []AftermathMove  `json:"remaining"`
	Partial   []AftermathMove  `json:"partial"`
	Milestone *MilestonePlan   `json:"milestone,omitempty"`
	Views     string           `json:"planning_views"`
	DocsDrift []DocsPin        `json:"docs_drift"`
}

type AftermathClose struct {
	Issue   int    `json:"issue"`
	Title   string `json:"title"`
	Label   string `json:"label"`
	Release string `json:"release"`
	Closed  bool   `json:"already_closed,omitempty"`
	Comment string `json:"comment"`
}

type AftermathMove struct {
	Issue    int    `json:"issue"`
	Title    string `json:"title"`
	Delivery string `json:"delivery"`
	Propose  string `json:"propose"`
	Human    bool   `json:"needs_human_decision"`
}

type MilestonePlan struct {
	Number int       `json:"number"`
	Title  string    `json:"title"`
	State  string    `json:"state"`
	Close  bool      `json:"close"`
	DueOn  time.Time `json:"due_on"`
	Open   int       `json:"open_issues_after_closing"`
}

type DocsPin struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Version string `json:"version"`
	Text    string `json:"text"`
}

func PlanAftermath(s *Snapshot, m *ReleaseMap, version string, docs fs.FS) (*Aftermath, error) {
	version = strings.TrimPrefix(version, "v")
	rel, ok := ParseNoteVersion(version)
	if !ok || !rel.Stable() {
		return nil, fmt.Errorf("aftermath runs for a stable version X.Y.Z, not %q", version)
	}
	tag := "v" + version
	released, ok := m.ReleaseDate(tag)
	if !ok {
		return nil, fmt.Errorf("%s is not a published tag in this checkout; fetch tags first", tag)
	}
	a := &Aftermath{Version: version, Tag: tag, Released: released, Close: []AftermathClose{}, Remaining: []AftermathMove{}, Partial: []AftermathMove{}, DocsDrift: []DocsPin{}}

	closing := map[int]bool{}
	for i := range s.Issues {
		issue := &s.Issues[i]
		if issue.Unfinished() || (!issue.Open() && issue.StateReason != "completed" && issue.StateReason != "") {
			continue
		}
		label := ""
		switch {
		case issue.HasLabel(labelAwaitingRelease):
			label = labelAwaitingRelease
		case issue.HasLabel(labelPrereleased):
			label = labelPrereleased
		default:
			continue
		}
		done, ok := Completion(m.Entry(issue.Number))
		if !ok || VersionLess(version, done.Version) {
			continue
		}
		closing[issue.Number] = true
		a.Close = append(a.Close, AftermathClose{
			Issue: issue.Number, Title: issue.Title, Label: label, Release: done.Name, Closed: !issue.Open(),
			Comment: fmt.Sprintf(aftermathMarker+"\nDelivered in [%s](https://github.com/%s/releases/tag/%s): the stable release contains this issue's work (first complete in %s).", tag, tag, s.Repo, tag, done.Name),
		})
	}

	next := nextMilestone(s, version)
	for i := range s.Issues {
		issue := &s.Issues[i]
		if !issue.Open() || closing[issue.Number] {
			continue
		}
		e := m.Entry(issue.Number)
		human := issue.HasLabel("planning:human")
		move := AftermathMove{Issue: issue.Number, Title: issue.Title, Delivery: e.Delivery, Human: human}
		proposal := "move to milestone " + next
		if next == "" {
			proposal = "remove the milestone (no later version milestone is open)"
		}
		move.Propose = proposal
		if human {
			move.Propose = "needs a human decision (planning:human); proposal: " + proposal
		}
		if issue.Milestone == version {
			a.Remaining = append(a.Remaining, move)
			continue
		}
		for _, sl := range e.Slices {
			if r, ok := ParseReleaseTag(sl.Release); ok && r.Version == version {
				move.Propose = "state what remains"
				if issue.Milestone != "" {
					move.Propose += "; it stays in milestone " + issue.Milestone
				}
				a.Partial = append(a.Partial, move)
				break
			}
		}
	}

	if ms := s.Milestone(version); ms != nil {
		a.Milestone = &MilestonePlan{Number: ms.Number, Title: ms.Title, State: ms.State, DueOn: released, Open: len(a.Remaining)}
		a.Milestone.Close = ms.State == "open" && len(a.Remaining) == 0
	}

	a.Views = "planning views (#722): point them at milestone " + next
	if next == "" {
		a.Views = "planning views (#722): no later version milestone is open; create the next one first"
	}
	if rc := latestRC(m, next); rc != "" {
		a.Views += " and its latest rc " + rc
	}

	if docs != nil {
		pins, err := docsDrift(docs, version)
		if err != nil {
			return nil, err
		}
		a.DocsDrift = pins
	}
	return a, nil
}

func nextMilestone(s *Snapshot, version string) string {
	best := ""
	for _, ms := range s.Milestones {
		if ms.State != "open" || !versionTitle.MatchString(ms.Title) || !VersionLess(version, ms.Title) {
			continue
		}
		if best == "" || VersionLess(ms.Title, best) {
			best = ms.Title
		}
	}
	return best
}

func latestRC(m *ReleaseMap, version string) string {
	latest := ""
	for _, name := range m.Releases {
		if r, ok := ParseReleaseTag(name); ok && r.Version == version && !r.Stable() {
			latest = name
		}
	}
	return latest
}

var installPin = []*regexp.Regexp{
	regexp.MustCompile(`(?:lcorneliussen/taba|\btaba)@v?(\d+\.\d+\.\d+(?:-rc\.\d+)?)\b`),
	regexp.MustCompile(`--cli-version[ =]v?(\d+\.\d+\.\d+(?:-rc\.\d+)?)\b`),
	regexp.MustCompile(`"github:lcorneliussen/taba"\s*=\s*"v?(\d+\.\d+\.\d+(?:-rc\.\d+)?)"`),
}

func docsDrift(docs fs.FS, version string) ([]DocsPin, error) {
	var pins []DocsPin
	err := fs.WalkDir(docs, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (p != "docs" && !strings.HasPrefix(p, "docs/") || strings.HasPrefix(d.Name(), ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if path.Ext(p) != ".md" {
			return nil
		}
		data, err := fs.ReadFile(docs, p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			for _, re := range installPin {
				for _, m := range re.FindAllStringSubmatch(line, -1) {
					r, ok := ParseNoteVersion(m[1])
					if ok && r.Less(Release{Name: version, Version: version}) {
						pins = append(pins, DocsPin{File: p, Line: i + 1, Version: m[1], Text: strings.TrimSpace(m[0])})
					}
				}
			}
		}
		return nil
	})
	sort.SliceStable(pins, func(i, j int) bool {
		if pins[i].File != pins[j].File {
			return pins[i].File < pins[j].File
		}
		return pins[i].Line < pins[j].Line
	})
	return pins, err
}

func WriteAftermath(w io.Writer, a *Aftermath, applied bool) {
	mode := "dry run: nothing written; -apply needs release authorization"
	if applied {
		mode = "applied"
	}
	fmt.Fprintf(w, "# Release aftermath for %s (%s)\n\nReleased %s.\n", a.Tag, mode, a.Released.Format("2006-01-02"))

	fmt.Fprintf(w, "\n## Close (%d)\n\n", len(a.Close))
	if len(a.Close) == 0 {
		fmt.Fprintln(w, "None.")
	}
	for _, c := range a.Close {
		if c.Closed {
			fmt.Fprintf(w, "- #%d %s: complete in %s, closed; comment, remove `%s`\n", c.Issue, c.Title, c.Release, c.Label)
			continue
		}
		fmt.Fprintf(w, "- #%d %s: complete in %s; comment, close as completed, remove `%s`\n", c.Issue, c.Title, c.Release, c.Label)
	}

	moves := func(title string, ms []AftermathMove) {
		fmt.Fprintf(w, "\n## %s (%d)\n\n", title, len(ms))
		if len(ms) == 0 {
			fmt.Fprintln(w, "None.")
			return
		}
		fmt.Fprintln(w, "| Issue | Title | Delivery | Proposal |")
		fmt.Fprintln(w, "|---|---|---|---|")
		for _, m := range ms {
			fmt.Fprintf(w, "| #%d | %s | %s | %s |\n", m.Issue, cell(m.Title), m.Delivery, cell(m.Propose))
		}
	}
	moves("Still open in milestone "+a.Version+" (proposals only; nothing is moved)", a.Remaining)
	moves("Partial: slices in "+a.Version+", issue stays open", a.Partial)

	fmt.Fprintln(w, "\n## Milestone")
	fmt.Fprintln(w)
	switch {
	case a.Milestone == nil:
		fmt.Fprintf(w, "No milestone %s.\n", a.Version)
	case a.Milestone.State == "closed":
		fmt.Fprintf(w, "%s is closed.\n", a.Milestone.Title)
	case a.Milestone.Close:
		fmt.Fprintf(w, "Close %s with due date %s.\n", a.Milestone.Title, a.Milestone.DueOn.Format("2006-01-02"))
	default:
		fmt.Fprintf(w, "%s stays open: %d open issue(s) need a decision first.\n", a.Milestone.Title, a.Milestone.Open)
	}

	fmt.Fprintf(w, "\n## Planning views\n\n%s (manual until #722 is built).\n", a.Views)

	fmt.Fprintf(w, "\n## Docs naming an older install version (%d)\n\n", len(a.DocsDrift))
	if len(a.DocsDrift) == 0 {
		fmt.Fprintln(w, "None.")
	} else {
		fmt.Fprintln(w, "File these as issues; the aftermath does not edit docs.")
		fmt.Fprintln(w)
	}
	for _, p := range a.DocsDrift {
		fmt.Fprintf(w, "- %s:%d `%s`\n", p.File, p.Line, p.Text)
	}
}

type ForgeWriter interface {
	IssueState(n int) (*Issue, error)
	Comment(n int, body string) error
	RemoveLabel(n int, label string) error
	CloseIssue(n int) error
	MilestoneOpen(number int) (bool, error)
	MilestoneOpenIssues(number int) ([]int, error)
	CloseMilestone(number int, due time.Time) error
}

func ApplyAftermath(a *Aftermath, w ForgeWriter) (int, error) {
	writes := 0
	var errs []error
	for _, c := range a.Close {
		issue, err := w.IssueState(c.Issue)
		if err != nil {
			errs = append(errs, fmt.Errorf("#%d: %w", c.Issue, err))
			continue
		}
		marker := fmt.Sprintf(aftermathMarker, a.Tag)
		commented := false
		for _, comment := range issue.Comments {
			commented = commented || strings.Contains(comment.Body, marker)
		}
		var release []string
		for _, l := range []string{labelAwaitingRelease, labelPrereleased} {
			if issue.HasLabel(l) {
				release = append(release, l)
			}
		}
		if issue.Unfinished() {
			errs = append(errs, fmt.Errorf("#%d changed since the plan: it is open with work remaining; left as it is", c.Issue))
			continue
		}
		if !issue.Open() && len(release) > 0 && issue.StateReason != "" && issue.StateReason != "completed" {
			errs = append(errs, fmt.Errorf("#%d changed since the plan: it is closed as %s; left as it is", c.Issue, issue.StateReason))
			continue
		}
		if !commented && (issue.Open() || len(release) > 0) {
			if err := w.Comment(c.Issue, c.Comment); err != nil {
				errs = append(errs, fmt.Errorf("#%d comment: %w", c.Issue, err))
				continue
			}
			writes++
		}
		if issue.Open() {
			if err := w.CloseIssue(c.Issue); err != nil {
				errs = append(errs, fmt.Errorf("#%d close: %w", c.Issue, err))
				continue
			}
			writes++
		}
		for _, l := range release {
			if err := w.RemoveLabel(c.Issue, l); err != nil {
				errs = append(errs, fmt.Errorf("#%d label: %w", c.Issue, err))
				break
			}
			writes++
		}
	}
	if len(errs) == 0 && a.Milestone != nil && a.Milestone.Close {
		open, err := w.MilestoneOpen(a.Milestone.Number)
		var held []int
		if err == nil && open {
			held, err = w.MilestoneOpenIssues(a.Milestone.Number)
		}
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("milestone %s: %w", a.Milestone.Title, err))
		case len(held) > 0:
			errs = append(errs, fmt.Errorf("milestone %s changed since the plan: it holds open issues %s; left open", a.Milestone.Title, issueList(held)))
		case open:
			if err := w.CloseMilestone(a.Milestone.Number, a.Milestone.DueOn); err != nil {
				errs = append(errs, fmt.Errorf("milestone %s: %w", a.Milestone.Title, err))
			} else {
				writes++
			}
		}
	}
	return writes, errors.Join(errs...)
}

type ghWriter struct{ repo string }

func (g ghWriter) api(method, endpoint string, extra ...string) ([]byte, error) {
	args := append([]string{"api", "-X", method, endpoint}, extra...)
	out, err := forgecli.Command("gh", args...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(bytes.TrimSpace(exit.Stderr)) > 0 {
			err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
		}
		return nil, fmt.Errorf("gh api %s %s: %w (check `gh auth status`; rerunning -apply resumes where this stopped)", method, endpoint, err)
	}
	return out, nil
}

func (g ghWriter) IssueState(n int) (*Issue, error) {
	endpoint := fmt.Sprintf("repos/%s/issues/%d", g.repo, n)
	out, err := g.api("GET", endpoint, "--jq", `{state, state_reason: (.state_reason // ""), labels: [.labels[].name], milestone: (.milestone.title // ""), body: (.body // "")}`)
	if err != nil {
		return nil, err
	}
	issue := &Issue{Number: n}
	if err := json.Unmarshal(out, issue); err != nil {
		return nil, fmt.Errorf("%s: %w", endpoint, err)
	}
	out, err = g.api("GET", endpoint+"/comments?per_page=100", "--paginate", "--jq", ".[] | {body: (.body // \"\"), author: (.user.login // \"\"), author_association, created_at}")
	if err != nil {
		return nil, err
	}
	for d := json.NewDecoder(bytes.NewReader(out)); ; {
		var c Comment
		if err := d.Decode(&c); errors.Is(err, io.EOF) {
			return issue, nil
		} else if err != nil {
			return nil, fmt.Errorf("%s comments: %w", endpoint, err)
		}
		issue.Comments = append(issue.Comments, c)
	}
}

func (g ghWriter) Comment(n int, body string) error {
	_, err := g.api("POST", fmt.Sprintf("repos/%s/issues/%d/comments", g.repo, n), "-f", "body="+body)
	return err
}

func (g ghWriter) RemoveLabel(n int, label string) error {
	_, err := g.api("DELETE", fmt.Sprintf("repos/%s/issues/%d/labels/%s", g.repo, n, url.PathEscape(label)))
	return err
}

func (g ghWriter) CloseIssue(n int) error {
	_, err := g.api("PATCH", fmt.Sprintf("repos/%s/issues/%d", g.repo, n), "-f", "state=closed", "-f", "state_reason=completed")
	return err
}

func (g ghWriter) MilestoneOpen(number int) (bool, error) {
	out, err := g.api("GET", "repos/"+g.repo+"/milestones/"+strconv.Itoa(number), "--jq", ".state")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "open", nil
}

func (g ghWriter) MilestoneOpenIssues(number int) ([]int, error) {
	out, err := g.api("GET", fmt.Sprintf("repos/%s/issues?milestone=%d&state=open&per_page=100", g.repo, number), "--paginate", "--jq", ".[] | select(.pull_request == null) | .number")
	if err != nil {
		return nil, err
	}
	var open []int
	for _, field := range strings.Fields(string(out)) {
		n, err := strconv.Atoi(field)
		if err != nil {
			return nil, fmt.Errorf("open issues of milestone %d: %w", number, err)
		}
		open = append(open, n)
	}
	return open, nil
}

func (g ghWriter) CloseMilestone(number int, due time.Time) error {
	_, err := g.api("PATCH", "repos/"+g.repo+"/milestones/"+strconv.Itoa(number), "-f", "state=closed", "-f", "due_on="+due.UTC().Format(time.RFC3339))
	return err
}

func (g ghWriter) AddLabel(n int, label string) error {
	_, err := g.api("POST", fmt.Sprintf("repos/%s/issues/%d/labels", g.repo, n), "-f", "labels[]="+label)
	return err
}

func (g ghWriter) SetIssueMilestone(n, milestone int) error {
	_, err := g.api("PATCH", fmt.Sprintf("repos/%s/issues/%d", g.repo, n), "-F", "milestone="+strconv.Itoa(milestone))
	return err
}

func (g ghWriter) ClearIssueMilestone(n int) error {
	_, err := g.api("PATCH", fmt.Sprintf("repos/%s/issues/%d", g.repo, n), "-F", "milestone=null")
	return err
}

func (g ghWriter) EditIssueBody(n int, body string) error {
	_, err := g.api("PATCH", fmt.Sprintf("repos/%s/issues/%d", g.repo, n), "-f", "body="+body)
	return err
}

func (g ghWriter) MilestoneState(number int) (*Milestone, error) {
	out, err := g.api("GET", "repos/"+g.repo+"/milestones/"+strconv.Itoa(number), "--jq", `{number, title, state, description: (.description // ""), open_issues}`)
	if err != nil {
		return nil, err
	}
	var ms Milestone
	if err := json.Unmarshal(out, &ms); err != nil {
		return nil, fmt.Errorf("milestone %d: %w", number, err)
	}
	return &ms, nil
}

func (g ghWriter) SetMilestoneDescription(number int, text string) error {
	_, err := g.api("PATCH", "repos/"+g.repo+"/milestones/"+strconv.Itoa(number), "-f", "description="+text)
	return err
}
