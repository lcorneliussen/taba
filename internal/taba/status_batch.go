package taba

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// statusBatchChunk bounds one batched read: ids in one Bitbucket query, PRs
// in one GitHub GraphQL query.
const statusBatchChunk = 40

// statusBatchEnlisted reads the pending enlisted PRs with the batch strategy:
// one call per Bitbucket repository and one GraphQL query per chunk of
// GitHub PRs, only for the PRs this collection shows. It fills details for
// the records it observed and reports them; the rest keep the shared path.
func statusBatchEnlisted(ctx context.Context, intent StatusRefreshIntent, records []PRRecord, identities [][2]string, pending []int, details []statusPRDetail) map[int]bool {
	resolved := map[int]bool{}
	bySlug := map[[2]string][]int{}
	var order [][2]string
	var github []int
	for _, i := range pending {
		switch identities[i][1] {
		case "bitbucket.org":
			key := identities[i]
			if _, seen := bySlug[key]; !seen {
				order = append(order, key)
			}
			bySlug[key] = append(bySlug[key], i)
		case "github.com":
			github = append(github, i)
		}
	}
	for _, key := range order {
		indices := bySlug[key]
		for start := 0; start < len(indices); start += statusBatchChunk {
			chunk := indices[start:min(start+statusBatchChunk, len(indices))]
			statusBatchBitbucket(ctx, intent, key[0], records, chunk, details, resolved)
		}
	}
	for start := 0; start < len(github); start += statusBatchChunk {
		statusBatchGitHub(ctx, records, identities, github[start:min(start+statusBatchChunk, len(github))], details, resolved)
	}
	return resolved
}

// statusBatchAdmit lets a batched read through unless the forge is cooling
// down after a 429; it is counted in the forge's usage record.
func statusBatchAdmit(ctx context.Context, forge string) bool {
	err := statusTakeForgeTokenAs(ctx, forge, statusTokenForeground)
	statusProfileFrom(ctx).admission(err)
	return err == nil
}

func statusBatchRateLimited(forge string, err error) {
	if statusRateLimited(err) {
		statusForgeCool(forge, statusRetryAfter(err))
	}
}

func statusBatchBitbucket(ctx context.Context, intent StatusRefreshIntent, slug string, records []PRRecord, chunk []int, details []statusPRDetail, resolved map[int]bool) {
	workspace, repo, err := splitBitbucketSlug(slug)
	if err != nil {
		return
	}
	user, pass, err := bitbucketRESTCredentials(ctx, slug)
	if err != nil || !statusBatchAdmit(ctx, "bitbucket.org") {
		return
	}
	ids := make([]string, 0, len(chunk))
	for _, i := range chunk {
		ids = append(ids, "id="+records[i].Number)
	}
	query := url.Values{"q": {strings.Join(ids, " OR ")}, "pagelen": {"50"}, "state": {"OPEN", "MERGED", "DECLINED", "SUPERSEDED"}}
	endpoint := statusBBAPI + "/repositories/" + url.PathEscape(workspace) + "/" + url.PathEscape(repo) + "/pullrequests?" + query.Encode()
	started := time.Now()
	raw, err := statusBBGETContext(statusProfileKind(ctx, statusCallPR), intent, endpoint, user, pass)
	if err != nil {
		statusBatchRateLimited("bitbucket.org", err)
		return
	}
	var page struct {
		Values []json.RawMessage `json:"values"`
	}
	if json.Unmarshal(raw, &page) != nil {
		return
	}
	byNumber := map[string]json.RawMessage{}
	for _, value := range page.Values {
		var id struct {
			ID int `json:"id"`
		}
		if json.Unmarshal(value, &id) == nil && id.ID > 0 {
			byNumber[fmt.Sprint(id.ID)] = value
		}
	}
	for _, i := range chunk {
		value, ok := byNumber[records[i].Number]
		if !ok {
			continue
		}
		detail, err := statusBBDetail(value, records[i])
		if err != nil {
			continue
		}
		// Bitbucket's PR object has no merge or decline time; its last update
		// is that event for a PR that has ended.
		if detail.State == "MERGED" && detail.MergedOn == "" {
			detail.MergedOn = detail.ClosedOn
		}
		if detail.State == "DECLINED" && detail.ClosedAt == "" {
			detail.ClosedAt = detail.ClosedOn
		}
		detail.Freshness = "live"
		detail = statusObserveAt(detail, started, "batch", "bitbucket.org")
		if detail.State == "OPEN" || detail.State == "DRAFT" {
			evidence, _ := statusBBHeadChecksContext(ctx, intent, slug, detail.HeadCommit, false)
			detail = statusWithBBChecks(detail, evidence)
		}
		details[i] = detail
		resolved[i] = true
	}
}

const statusBatchGitHubFields = `number state title isDraft reviewDecision mergeStateStatus mergeable mergedAt closedAt baseRefName headRefOid mergeCommit{oid} reviewRequests(first:1){totalCount} latestReviews(first:1){totalCount} commits(last:1){nodes{commit{statusCheckRollup{contexts(first:100){nodes{__typename ... on CheckRun{conclusion status} ... on StatusContext{state}}}}}}}`

func statusBatchGitHub(ctx context.Context, records []PRRecord, identities [][2]string, chunk []int, details []statusPRDetail, resolved map[int]bool) {
	var query strings.Builder
	query.WriteString("query{rateLimit{remaining limit}")
	for n, i := range chunk {
		owner, name, ok := strings.Cut(identities[i][0], "/")
		if !ok {
			return
		}
		ownerJSON, _ := json.Marshal(owner)
		nameJSON, _ := json.Marshal(name)
		fmt.Fprintf(&query, " p%d:repository(owner:%s,name:%s){pullRequest(number:%s){%s}}", n, ownerJSON, nameJSON, records[i].Number, statusBatchGitHubFields)
	}
	query.WriteString("}")
	for _, i := range chunk {
		if ValidatePRIdentity(records[i].Repo, records[i].Number) != nil {
			return
		}
	}
	if !statusBatchAdmit(ctx, "github.com") {
		return
	}
	started := time.Now()
	raw, err := statusJSONContext(statusProfileKind(ctx, statusCallPR), "gh", "api", "graphql", "-f", "query="+query.String())
	if err != nil {
		statusBatchRateLimited("github.com", err)
		return
	}
	var answer struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return
	}
	var rate struct {
		Remaining *int `json:"remaining"`
		Limit     *int `json:"limit"`
	}
	if json.Unmarshal(answer.Data["rateLimit"], &rate) == nil {
		statusForgeUsageQuota("github.com", rate.Remaining, rate.Limit, nil)
	}
	for n, i := range chunk {
		var repo struct {
			PullRequest json.RawMessage `json:"pullRequest"`
		}
		if json.Unmarshal(answer.Data[fmt.Sprintf("p%d", n)], &repo) != nil || len(repo.PullRequest) == 0 || string(repo.PullRequest) == "null" {
			continue
		}
		view, err := statusGraphQLAsPRView(repo.PullRequest)
		if err != nil {
			continue
		}
		detail, err := statusGHDetail(view, records[i])
		if err != nil {
			continue
		}
		detail.Freshness = "live"
		details[i] = statusObserveAt(detail, started, "batch", "github.com")
		resolved[i] = true
	}
}

// statusGraphQLAsPRView turns a GraphQL pull request into the shape of
// `gh pr view --json`, so statusGHDetail reads both the same way.
func statusGraphQLAsPRView(raw json.RawMessage) ([]byte, error) {
	var node struct {
		Number           int             `json:"number"`
		State            string          `json:"state"`
		Title            string          `json:"title"`
		IsDraft          bool            `json:"isDraft"`
		ReviewDecision   string          `json:"reviewDecision"`
		MergeStateStatus string          `json:"mergeStateStatus"`
		Mergeable        string          `json:"mergeable"`
		MergedAt         string          `json:"mergedAt"`
		ClosedAt         string          `json:"closedAt"`
		BaseRefName      string          `json:"baseRefName"`
		HeadRefOid       string          `json:"headRefOid"`
		MergeCommit      json.RawMessage `json:"mergeCommit"`
		ReviewRequests   struct {
			TotalCount int `json:"totalCount"`
		} `json:"reviewRequests"`
		LatestReviews struct {
			TotalCount int `json:"totalCount"`
		} `json:"latestReviews"`
		Commits struct {
			Nodes []struct {
				Commit struct {
					StatusCheckRollup *struct {
						Contexts struct {
							Nodes []struct {
								Conclusion string `json:"conclusion"`
								Status     string `json:"status"`
								State      string `json:"state"`
							} `json:"nodes"`
						} `json:"contexts"`
					} `json:"statusCheckRollup"`
				} `json:"commit"`
			} `json:"nodes"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(raw, &node); err != nil {
		return nil, err
	}
	type check struct {
		Conclusion string `json:"conclusion"`
		State      string `json:"state"`
		Status     string `json:"status"`
	}
	rollup := []check{}
	for _, commit := range node.Commits.Nodes {
		if commit.Commit.StatusCheckRollup == nil {
			continue
		}
		for _, c := range commit.Commit.StatusCheckRollup.Contexts.Nodes {
			rollup = append(rollup, check{Conclusion: c.Conclusion, State: c.State, Status: c.Status})
		}
	}
	placeholders := func(n int) []json.RawMessage {
		out := make([]json.RawMessage, n)
		for i := range out {
			out[i] = json.RawMessage(`{}`)
		}
		return out
	}
	view := map[string]any{
		"number": node.Number, "state": node.State, "title": node.Title, "isDraft": node.IsDraft,
		"reviewDecision": node.ReviewDecision, "mergeStateStatus": node.MergeStateStatus, "mergeable": node.Mergeable,
		"mergedAt": node.MergedAt, "closedAt": node.ClosedAt, "baseRefName": node.BaseRefName, "headRefOid": node.HeadRefOid,
		"reviewRequests": placeholders(node.ReviewRequests.TotalCount), "latestReviews": placeholders(node.LatestReviews.TotalCount),
		"statusCheckRollup": rollup,
	}
	if len(node.MergeCommit) > 0 && string(node.MergeCommit) != "null" {
		view["mergeCommit"] = node.MergeCommit
	}
	return json.Marshal(view)
}
