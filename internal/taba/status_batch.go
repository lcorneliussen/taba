package taba

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// statusBatchChunk bounds one batched read: ids in one Bitbucket query, PRs
// in one GitHub GraphQL query.
const statusBatchChunk = 40

// statusBatchEnlisted reads the pending enlisted PRs with the batch strategy:
// per Bitbucket repository one query, and for GitHub one GraphQL query, for
// every statusBatchChunk PRs, only for the PRs this collection shows. It
// fills details for the records it observed and reports them; the rest keep
// the shared path.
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

// statusBatchAccept checks one PR of a batch answer as a single read of it
// would be checked, and publishes it to the shared cache. A state that
// conflicts with a retained merge, or an answer another pane superseded
// while the batch was in flight, is left to the shared path.
func statusBatchAccept(ctx context.Context, record PRRecord, slug, forge string, raw []byte, started time.Time) bool {
	if statusCheckUnlistedPR(ctx, record, slug, forge, raw) != nil {
		return false
	}
	return statusResourceWriteSince(ctx, "pr", forge, slug, record.Number, raw, started)
}

func statusBatchRateLimited(ctx context.Context, forge string, err error) {
	if statusRateLimited(err) {
		statusProfileFrom(ctx).rateLimited()
		statusForgeCool(forge, statusRetryAfter(err))
	}
}

func statusBatchBitbucket(ctx context.Context, intent StatusRefreshIntent, slug string, records []PRRecord, chunk []int, details []statusPRDetail, resolved map[int]bool) {
	if !statusBatchAdmit(ctx, "bitbucket.org") {
		return
	}
	numbers := make([]string, 0, len(chunk))
	for _, i := range chunk {
		numbers = append(numbers, records[i].Number)
	}
	started := time.Now()
	raw, err := statusFetchBBPRBatchContext(ctx, slug, numbers)
	if err != nil {
		statusBatchRateLimited(ctx, "bitbucket.org", err)
		return
	}
	byNumber, err := statusParseBBPRBatch(raw)
	if err != nil {
		return
	}
	for _, i := range chunk {
		value, ok := byNumber[records[i].Number]
		if !ok {
			continue
		}
		if !statusBatchAccept(ctx, records[i], slug, "bitbucket.org", value, started) {
			continue
		}
		detail, err := statusBBDetail(value, records[i])
		if err != nil {
			continue
		}
		detail.Freshness = "live"
		detail = statusObserveAt(detail, started, "batch", "bitbucket.org")
		if detail.State == "OPEN" || detail.State == "DRAFT" {
			evidence, _ := statusBBHeadChecksContext(ctx, intent, slug, detail.HeadCommit, false)
			detail = statusWithBBChecks(detail, evidence)
		}
		// A merge or decline is dated from the PR's activity, once: the
		// list's updated_on is not that event.
		detail = statusBBCompleteMergeTimeContext(ctx, detail, slug)
		details[i] = detail
		resolved[i] = true
	}
}

const statusBatchGitHubFields = `number state title isDraft reviewDecision mergeStateStatus mergeable mergedAt closedAt baseRefName headRefOid mergeCommit{oid} reviewRequests(first:1){totalCount} latestReviews(first:1){totalCount} commits(last:1){nodes{commit{statusCheckRollup{state contexts(first:100){pageInfo{hasNextPage} nodes{__typename ... on CheckRun{conclusion status} ... on StatusContext{state}}}}}}}`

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
		statusBatchRateLimited(ctx, "github.com", err)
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
		if !statusBatchAccept(ctx, records[i], identities[i][0], "github.com", view, started) {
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
						State    string `json:"state"`
						Contexts struct {
							PageInfo struct {
								HasNextPage bool `json:"hasNextPage"`
							} `json:"pageInfo"`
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
		if commit.Commit.StatusCheckRollup.Contexts.PageInfo.HasNextPage {
			// A check past the first page is not listed; GitHub's overall
			// state counts it, so a failure or pending check there still shows.
			rollup = append(rollup, check{State: commit.Commit.StatusCheckRollup.State})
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
