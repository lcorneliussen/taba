package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"taba.sh/taba/internal/taba"
)

const ciWorkflow = ".github/workflows/ci.yml"

type actor struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
}

type workflowRun struct {
	ID              int64  `json:"id"`
	HeadSHA         string `json:"head_sha"`
	Path            string `json:"path"`
	Event           string `json:"event"`
	HeadBranch      string `json:"head_branch"`
	Status          string `json:"status"`
	Conclusion      string `json:"conclusion"`
	HTMLURL         string `json:"html_url"`
	RunAttempt      int    `json:"run_attempt"`
	DisplayTitle    string `json:"display_title"`
	Actor           actor  `json:"actor"`
	TriggeringActor actor  `json:"triggering_actor"`
	Repository      struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	HeadRepository struct {
		FullName string `json:"full_name"`
	} `json:"head_repository"`
}

func (r workflowRun) in(repo string) bool {
	return strings.EqualFold(r.Repository.FullName, repo) && strings.EqualFold(r.HeadRepository.FullName, repo)
}

func CIEvidence(data []byte, sha, repo string) (string, error) {
	return ciEvidence(data, sha, repo, "push", "main")
}

func PullRequestCI(data []byte, sha, repo, branch string) (string, error) {
	url, err := ciEvidence(data, sha, repo, "pull_request", branch)
	if err == nil && url == "" {
		err = fmt.Errorf("no %s pull_request run of this repository for %s; if a workflow opened the pull request, choose Approve workflows to run on it to start its checks", ciWorkflow, sha)
	}
	return url, err
}

func ciEvidence(data []byte, sha, repo, event, branch string) (string, error) {
	if !fullSHA.MatchString(sha) {
		return "", fmt.Errorf("commit %q is not a full lowercase SHA", sha)
	}
	if repo == "" {
		return "", errors.New("trusted repository is required")
	}
	var payload struct {
		WorkflowRuns []workflowRun `json:"workflow_runs"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", fmt.Errorf("read workflow runs: %w", err)
	}
	var matched []workflowRun
	for _, r := range payload.WorkflowRuns {
		if r.HeadSHA != sha || r.Path != ciWorkflow || r.Event != event || r.HeadBranch != branch || !r.in(repo) {
			continue
		}
		matched = append(matched, r)
	}
	if len(matched) == 0 {
		return "", nil
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].ID > matched[j].ID })
	for _, r := range matched {
		if r.Status != "completed" {
			return "", fmt.Errorf("CI run %d for %s is %s; wait for it to complete", r.ID, sha, r.Status)
		}
		if r.Conclusion == "action_required" {
			return "", fmt.Errorf("CI run %d for %s concluded action_required; choose Approve workflows to run on the pull request and wait for it to complete", r.ID, sha)
		}
		if r.Conclusion != "success" {
			return "", fmt.Errorf("CI run %d for %s concluded %s", r.ID, sha, r.Conclusion)
		}
	}
	return matched[0].HTMLURL, nil
}

type account struct {
	Login string `json:"login"`
	IsBot bool   `json:"is_bot"`
	Type  string `json:"type"`
}

func (a *account) bot() bool {
	return a == nil || a.Login == "" || a.IsBot || strings.HasSuffix(a.Login, "[bot]")
}

func (a *account) actionsBot() bool {
	return a != nil && a.IsBot && strings.TrimSuffix(strings.TrimPrefix(a.Login, "app/"), "[bot]") == "github-actions"
}

type review struct {
	Author account `json:"author"`
	State  string  `json:"state"`
	Commit struct {
		OID string `json:"oid"`
	} `json:"commit"`
}

type Pull struct {
	Number            int      `json:"number"`
	State             string   `json:"state"`
	URL               string   `json:"url"`
	HeadRefName       string   `json:"headRefName"`
	HeadRefOID        string   `json:"headRefOid"`
	BaseRefName       string   `json:"baseRefName"`
	IsCrossRepository bool     `json:"isCrossRepository"`
	IsDraft           *bool    `json:"isDraft"`
	UpdatedAt         string   `json:"updatedAt"`
	Mergeable         string   `json:"mergeable"`
	Author            account  `json:"author"`
	MergedBy          *account `json:"mergedBy"`
	MergeCommit       *struct {
		OID string `json:"oid"`
	} `json:"mergeCommit"`
	Reviews []review `json:"reviews"`
}

func ReadPulls(data []byte, r Release) ([]Pull, error) {
	var all []Pull
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("read pull requests: %w", err)
	}
	var pulls []Pull
	for _, p := range all {
		if p.HeadRefName == r.Branch && !p.IsCrossRepository && p.BaseRefName == "main" {
			pulls = append(pulls, p)
		}
	}
	return pulls, nil
}

func MergedNotesPull(pulls []Pull, r Release, sha string) (Pull, error) {
	var merged []string
	for _, p := range pulls {
		if p.State != "MERGED" || p.MergeCommit == nil {
			continue
		}
		if p.MergeCommit.OID != sha {
			merged = append(merged, fmt.Sprintf("#%d as %s", p.Number, p.MergeCommit.OID))
			continue
		}
		return p, nil
	}
	if len(merged) == 0 {
		return Pull{}, fmt.Errorf("no release notes pull request from %s in this repository was merged into main", r.Branch)
	}
	return Pull{}, fmt.Errorf("no release notes pull request from %s was merged as %s; merged: %s", r.Branch, sha, strings.Join(merged, ", "))
}

func OpenNotesPull(pulls []Pull, r Release, head string) (Pull, bool, error) {
	var open []Pull
	for _, p := range pulls {
		switch {
		case p.State == "MERGED" && p.HeadRefOID == head:
			return p, true, nil
		case p.State == "OPEN":
			open = append(open, p)
		}
	}
	switch {
	case len(open) == 0:
		return Pull{}, false, fmt.Errorf("no open release notes pull request from %s into main in this repository", r.Branch)
	case len(open) > 1:
		return Pull{}, false, fmt.Errorf("%d open pull requests from %s; expected one", len(open), r.Branch)
	case open[0].HeadRefOID != head:
		return Pull{}, false, fmt.Errorf("pull request #%d is at %s, not the reviewed commit %s", open[0].Number, open[0].HeadRefOID, head)
	case open[0].IsDraft == nil:
		return Pull{}, false, fmt.Errorf("cannot tell whether pull request #%d is a draft", open[0].Number)
	case *open[0].IsDraft:
		return Pull{}, false, fmt.Errorf("pull request #%d is a draft; mark it ready for review after its review passes", open[0].Number)
	case open[0].UpdatedAt == "":
		return Pull{}, false, fmt.Errorf("cannot tell when pull request #%d last changed", open[0].Number)
	case open[0].Mergeable != "MERGEABLE":
		return Pull{}, false, fmt.Errorf("pull request #%d is %s, not MERGEABLE; wait for GitHub to compute it or resolve the conflict", open[0].Number, open[0].Mergeable)
	}
	return open[0], false, nil
}

const mergeWorkflow = ".github/workflows/release-merge.yml"

var mergeTrailer = regexp.MustCompile(`(?m)^Release-merge-run: ([1-9][0-9]*)$`)

type jobsPayload struct {
	Jobs []struct {
		Name       string `json:"name"`
		RunID      int64  `json:"run_id"`
		RunAttempt int    `json:"run_attempt"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	} `json:"jobs"`
}

func CheckMerger(p Pull, r Release, repo, message string, attempts, jobs []byte) (string, error) {
	owner, _, _ := strings.Cut(repo, "/")
	switch {
	case p.MergedBy == nil:
		return "", fmt.Errorf("pull request #%d has no merger", p.Number)
	case !p.MergedBy.bot() && strings.EqualFold(p.MergedBy.Login, owner):
		return "merged by the repository owner " + p.MergedBy.Login, nil
	case !p.MergedBy.actionsBot():
		return "", fmt.Errorf("pull request #%d was merged by %s, not by the repository owner or the release merge workflow; revert the notes on main, prepare the release again and merge it through the release merge workflow or as the owner", p.Number, p.MergedBy.Login)
	}
	found := mergeTrailer.FindAllStringSubmatch(message, -1)
	if len(found) != 1 {
		return "", fmt.Errorf("pull request #%d was merged by GitHub Actions, and its merge commit names %d release merge runs, not one", p.Number, len(found))
	}
	id, _ := strconv.ParseInt(found[0][1], 10, 64)
	var js jobsPayload
	if err := json.Unmarshal(jobs, &js); err != nil {
		return "", fmt.Errorf("read release merge jobs: %w", err)
	}
	attempt := 0
	for _, j := range js.Jobs {
		if j.RunID == id && j.Name == "merge" && j.Status == "completed" && j.Conclusion == "success" {
			if attempt != 0 {
				return "", fmt.Errorf("release merge run %d merged more than once", id)
			}
			attempt = j.RunAttempt
		}
	}
	if attempt == 0 {
		return "", fmt.Errorf("release merge run %d has no successful merge job; it did not merge pull request #%d", id, p.Number)
	}
	var runs []workflowRun
	if err := json.Unmarshal(attempts, &runs); err != nil {
		return "", fmt.Errorf("read release merge runs: %w", err)
	}
	for _, run := range runs {
		if run.ID != id || run.RunAttempt != attempt {
			continue
		}
		title := fmt.Sprintf("Release merge %s at %s", r.Version, p.HeadRefOID)
		switch {
		case run.Path != mergeWorkflow || run.Event != "workflow_dispatch" || run.HeadBranch != "main" || !run.in(repo):
			return "", fmt.Errorf("run %d is not %s started by hand from main of %s", id, mergeWorkflow, repo)
		case !strings.EqualFold(run.Actor.Login, owner) || !strings.EqualFold(run.TriggeringActor.Login, owner):
			return "", fmt.Errorf("release merge run %d attempt %d was started by %s and run by %s, not both by the repository owner", id, attempt, run.Actor.Login, run.TriggeringActor.Login)
		case run.Status != "completed" || run.Conclusion != "success":
			return "", fmt.Errorf("release merge run %d attempt %d concluded %q", id, attempt, run.Conclusion)
		case run.DisplayTitle != title:
			return "", fmt.Errorf("release merge run %d is %q, not %q", id, run.DisplayTitle, title)
		}
		return fmt.Sprintf("merged by the release merge workflow: %s/attempts/%d", run.HTMLURL, attempt), nil
	}
	return "", fmt.Errorf("attempt %d of release merge run %d was not read", attempt, id)
}

type checkRuns struct {
	TotalCount int `json:"total_count"`
	CheckRuns  []struct {
		Name       string `json:"name"`
		HeadSHA    string `json:"head_sha"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	} `json:"check_runs"`
}

type combinedStatus struct {
	TotalCount int `json:"total_count"`
	Statuses   []struct {
		Context string `json:"context"`
		State   string `json:"state"`
	} `json:"statuses"`
}

func CheckCommitChecks(sha string, checks, statuses []byte) (int, error) {
	var cr checkRuns
	if err := json.Unmarshal(checks, &cr); err != nil {
		return 0, fmt.Errorf("read check runs: %w", err)
	}
	if cr.TotalCount != len(cr.CheckRuns) {
		return 0, fmt.Errorf("%s has %d check runs, %d read; cannot prove they passed", sha, cr.TotalCount, len(cr.CheckRuns))
	}
	for _, c := range cr.CheckRuns {
		switch {
		case c.HeadSHA != sha:
			return 0, fmt.Errorf("check run %q is for %s, not %s", c.Name, c.HeadSHA, sha)
		case c.Status != "completed":
			return 0, fmt.Errorf("check run %q on %s is %s; wait for it to complete", c.Name, sha, c.Status)
		case c.Conclusion != "success" && c.Conclusion != "neutral" && c.Conclusion != "skipped":
			return 0, fmt.Errorf("check run %q on %s concluded %s", c.Name, sha, c.Conclusion)
		}
	}
	var cs combinedStatus
	if err := json.Unmarshal(statuses, &cs); err != nil {
		return 0, fmt.Errorf("read commit statuses: %w", err)
	}
	if cs.TotalCount != len(cs.Statuses) {
		return 0, fmt.Errorf("%s has %d commit statuses, %d read; cannot prove they passed", sha, cs.TotalCount, len(cs.Statuses))
	}
	for _, s := range cs.Statuses {
		if s.State != "success" {
			return 0, fmt.Errorf("commit status %q on %s is %s", s.Context, sha, s.State)
		}
	}
	return len(cr.CheckRuns) + len(cs.Statuses), nil
}

type Claim struct {
	Purpose  string `json:"purpose"`
	Lease    string `json:"lease"`
	Actor    string `json:"actor"`
	Revision string `json:"revision"`
	State    string `json:"state"`
	Expires  string `json:"expires"`
	Comment  string `json:"comment"`
	Item     string `json:"item"`
	Kind     string `json:"kind"`
	Open     bool   `json:"open"`
	Conflict string `json:"conflict,omitempty"`
	Error    string `json:"error,omitempty"`
}

var claimID = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

const claimCommand = "python3 -I tools/ci/work_claim.py OWNER/REPO"

type claimItem struct{ kind, name, write string }

var (
	pullItem  = claimItem{"pr", "pull request", "merge"}
	issueItem = claimItem{"issue", "issue", "issue update"}
)

func CheckClaim(data []byte, item claimItem, number int, lease, ownerID string, live bool) (*Claim, error) {
	name := fmt.Sprintf("%s #%d", item.name, number)
	var c Claim
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("read the work claim of %s: %w", name, err)
	}
	if c.Conflict != "" || c.Error != "" {
		return nil, fmt.Errorf("the work claim of %s cannot be used: %s%s", name, c.Conflict, c.Error)
	}
	if c.Item != strconv.Itoa(number) {
		return nil, fmt.Errorf("the work claim read is for %q, not %s", c.Item, name)
	}
	if lease == "" {
		switch {
		case c.State != "unclaimed" && c.State != "released" && c.State != "claimed" && c.State != "expired":
			return nil, fmt.Errorf("%s has the unknown work claim state %q", name, c.State)
		case c.State == "claimed" || c.State == "expired":
			return nil, fmt.Errorf("%s has the work claim state %s (expires %s); its writer must release it with work_claim.py first. Only if it is the repository owner's own active edit reservation, give its lease ID instead", name, c.State, c.Expires)
		case live:
			return nil, fmt.Errorf("a live %s needs the repository owner's active edit reservation. Check that nobody else is writing to %s, reserve it with `%s %d edit --checked-owner --apply` and give the lease ID it prints", item.write, name, claimCommand, number)
		}
		return nil, nil
	}
	switch {
	case !claimID.MatchString(lease):
		return nil, fmt.Errorf("lease %q is not a lease ID", lease)
	case !claimID.MatchString(ownerID):
		return nil, errors.New("-owner-id is required to check a lease")
	case c.State == "expired":
		return nil, fmt.Errorf("the work claim of %s expired at %s; its writer releases it, then the repository owner reserves a new edit", name, c.Expires)
	case c.State != "claimed":
		return nil, fmt.Errorf("lease %s is not active; the work claim of %s is %s", lease, name, c.State)
	case c.Lease != lease:
		return nil, fmt.Errorf("%s is claimed under lease %s, not %s", name, c.Lease, lease)
	case c.Purpose != "edit":
		return nil, fmt.Errorf("lease %s is a %s, not an edit reservation", lease, c.Purpose)
	case c.Actor != ownerID:
		return nil, fmt.Errorf("lease %s belongs to account %s, not to the repository owner", lease, c.Actor)
	case c.Kind != item.kind || !c.Open:
		return nil, fmt.Errorf("lease %s is not for an open %s", lease, item.name)
	case !claimID.MatchString(c.Revision) || !claimID.MatchString(c.Comment):
		return nil, fmt.Errorf("the work claim of %s has no revision or record comment", name)
	}
	if _, err := time.Parse(time.RFC3339, c.Expires); err != nil {
		return nil, fmt.Errorf("read the expiry of lease %s: %w", lease, err)
	}
	return &c, nil
}

type IssueComment struct {
	URL               string  `json:"url"`
	Body              string  `json:"body"`
	CreatedAt         string  `json:"createdAt"`
	AuthorAssociation string  `json:"authorAssociation"`
	Author            account `json:"author"`
}

type ReviewThreads struct {
	Data struct {
		Repository struct {
			PullRequest struct {
				ReviewThreads struct {
					TotalCount int `json:"totalCount"`
					Nodes      []struct {
						IsResolved bool `json:"isResolved"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
}

func CheckReviewEvidence(p Pull, data []byte, threads ReviewThreads) (string, error) {
	latest := map[string]string{}
	for _, rv := range p.Reviews {
		if rv.State == "APPROVED" || rv.State == "CHANGES_REQUESTED" {
			latest[rv.Author.Login] = rv.State
		}
	}
	for login, state := range latest {
		if state == "CHANGES_REQUESTED" {
			return "", fmt.Errorf("pull request #%d has changes requested by %s", p.Number, login)
		}
	}
	t := threads.Data.Repository.PullRequest.ReviewThreads
	if t.TotalCount != len(t.Nodes) {
		return "", fmt.Errorf("pull request #%d has %d review threads, %d read; cannot prove they are resolved", p.Number, t.TotalCount, len(t.Nodes))
	}
	for _, n := range t.Nodes {
		if !n.IsResolved {
			return "", fmt.Errorf("pull request #%d has unresolved review threads", p.Number)
		}
	}
	var comments []IssueComment
	if err := json.Unmarshal(data, &comments); err != nil {
		return "", fmt.Errorf("read pull request comments: %w", err)
	}
	status, err := taba.ParseReviewStatusComments(data, p.Number, p.HeadRefOID, "github", "", "", false)
	if err != nil {
		return "", err
	}
	if status.State == "none" {
		return "", fmt.Errorf("pull request #%d has no review record; run the local review on its final commit before publishing", p.Number)
	}
	var record *IssueComment
	for i := range comments {
		if status.CommentID != "" && comments[i].URL == status.CommentURL {
			record = &comments[i]
		}
	}
	switch {
	case record == nil:
		return "", fmt.Errorf("cannot identify the newest review record on pull request #%d", p.Number)
	case record.Author.bot() || record.Author.Type == "Bot" || (record.AuthorAssociation != "OWNER" && record.AuthorAssociation != "MEMBER"):
		return "", fmt.Errorf("the newest review record on pull request #%d, %s, is not by a repository owner or member", p.Number, record.URL)
	case status.ReviewHead != p.HeadRefOID || !fullSHA.MatchString(p.HeadRefOID):
		return "", fmt.Errorf("the newest review record on pull request #%d reviewed %s, not its final commit %s", p.Number, status.ReviewHead, p.HeadRefOID)
	case status.Verdict != "pass" && status.Verdict != "pass-with-notes":
		return "", fmt.Errorf("the newest review record on pull request #%d has verdict %s", p.Number, status.Verdict)
	case status.Blockers == nil || *status.Blockers != 0:
		return "", fmt.Errorf("the newest review record on pull request #%d has open blockers", p.Number)
	}
	return record.URL, nil
}
