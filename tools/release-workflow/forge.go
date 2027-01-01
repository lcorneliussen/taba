package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"taba.sh/taba/internal/taba"
)

const ciWorkflow = ".github/workflows/ci.yml"

type workflowRun struct {
	ID         int64  `json:"id"`
	HeadSHA    string `json:"head_sha"`
	Path       string `json:"path"`
	Event      string `json:"event"`
	HeadBranch string `json:"head_branch"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	HeadRepository struct {
		FullName string `json:"full_name"`
	} `json:"head_repository"`
}

func CIEvidence(data []byte, sha, repo string) (string, error) {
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
		if r.HeadSHA != sha || r.Path != ciWorkflow || r.Event != "push" || r.HeadBranch != "main" ||
			!strings.EqualFold(r.Repository.FullName, repo) || !strings.EqualFold(r.HeadRepository.FullName, repo) {
			continue
		}
		matched = append(matched, r)
	}
	if len(matched) == 0 {
		return "", fmt.Errorf("no %s push run on main of %s for %s", ciWorkflow, repo, sha)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].ID > matched[j].ID })
	for _, r := range matched {
		if r.Status != "completed" {
			return "", fmt.Errorf("CI run %d for %s is %s; wait for it to complete", r.ID, sha, r.Status)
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
		return p, checkMerger(p)
	}
	if len(merged) == 0 {
		return Pull{}, fmt.Errorf("no release notes pull request from %s in this repository was merged into main", r.Branch)
	}
	return Pull{}, fmt.Errorf("no release notes pull request from %s was merged as %s; merged: %s", r.Branch, sha, strings.Join(merged, ", "))
}

func checkMerger(p Pull) error {
	if p.MergedBy.bot() {
		return fmt.Errorf("pull request #%d was not merged by a person", p.Number)
	}
	return nil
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
		if rv.State != "PENDING" && rv.State != "DISMISSED" {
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
