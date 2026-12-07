package taba

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// The batch strategy reads every watched PR of a Bitbucket repository in one
// call, in any state, and reads checks only for a head that is still open.
func TestStatusBatchBitbucketReadsARepositoryInOneCall(t *testing.T) {
	t.Setenv("TABA_STATUS_FORGE_STRATEGY", "batch")
	var mu sync.Mutex
	var lists, checks int
	var query string
	setupHeadCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("X-Request-Count", "17")
		switch {
		case strings.HasSuffix(r.URL.Path, "/pullrequests"):
			lists++
			query = r.URL.RawQuery
			fmt.Fprint(w, `{"values":[
 {"id":7,"state":"OPEN","title":"open","source":{"commit":{"hash":"`+checkHeadA+`"}},"destination":{"branch":{"name":"main"},"commit":{"hash":"`+checkHeadB+`"}}},
 {"id":8,"state":"MERGED","title":"merged","updated_on":"2026-12-01T10:00:00Z","merge_commit":{"hash":"`+checkHeadB+`"},"source":{"commit":{"hash":"`+checkHeadB+`"}},"destination":{"branch":{"name":"main"},"commit":{"hash":"`+checkHeadB+`"}}},
 {"id":9,"state":"DECLINED","title":"declined","updated_on":"2026-12-02T10:00:00Z","source":{"commit":{"hash":"`+checkHeadB+`"}},"destination":{"branch":{"name":"main"},"commit":{"hash":"`+checkHeadB+`"}}}]}`)
		case strings.Contains(r.URL.Path, "/commit/"):
			checks++
			if !strings.Contains(r.URL.Path, checkHeadA) {
				t.Errorf("checks read for a head that has ended: %s", r.URL.Path)
			}
			fmt.Fprint(w, `{"values":[{"state":"SUCCESSFUL"}]}`)
		default:
			fmt.Fprint(w, `{"values":[]}`)
		}
	})
	records := []PRRecord{{Repo: "widget", Number: "7"}, {Repo: "widget", Number: "8"}, {Repo: "widget", Number: "9"}}
	identities := [][2]string{{"example/widget", "bitbucket.org"}, {"example/widget", "bitbucket.org"}, {"example/widget", "bitbucket.org"}}
	details := make([]statusPRDetail, len(records))
	resolved := statusBatchEnlisted(statusAuthOperation(context.Background()), StatusRefreshBackground, records, identities, []int{0, 1, 2}, details)
	if len(resolved) != 3 {
		t.Fatalf("resolved %v, want all three", resolved)
	}
	if lists != 1 {
		t.Fatalf("%d PR queries, want one for the repository", lists)
	}
	for _, want := range []string{"id%3D7+OR+id%3D8+OR+id%3D9", "state=OPEN", "state=MERGED", "state=DECLINED", "state=SUPERSEDED"} {
		if !strings.Contains(query, want) {
			t.Fatalf("query %q lacks %q", query, want)
		}
	}
	if checks != 1 {
		t.Fatalf("%d check reads, want one for the open head", checks)
	}
	if got := details[0]; got.State != "OPEN" || got.Checks != "SUCCESS" || got.Freshness != "live" {
		t.Fatalf("open PR: %+v", got)
	}
	if got := details[1]; got.State != "MERGED" || got.MergedOn != "2026-12-01T10:00:00Z" || got.MergeCommit != checkHeadB {
		t.Fatalf("merged PR: %+v", got)
	}
	if got := details[2]; got.State != "DECLINED" || got.ClosedAt != "2026-12-02T10:00:00Z" {
		t.Fatalf("declined PR: %+v", got)
	}
	usage := StatusForgeUsages()[0]
	if usage.Forge != "bitbucket.org" || usage.Strategy != "batch" || usage.Admitted < 2 || usage.RequestCount == nil || *usage.RequestCount != 17 {
		t.Fatalf("usage: %+v", usage)
	}
}

// A PR missing from the batch answer is left to the shared path.
func TestStatusBatchLeavesUnansweredPRsToTheSharedPath(t *testing.T) {
	t.Setenv("TABA_STATUS_FORGE_STRATEGY", "batch")
	setupHeadCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"values":[]}`)
	})
	records := []PRRecord{{Repo: "widget", Number: "7"}}
	details := make([]statusPRDetail, 1)
	resolved := statusBatchEnlisted(statusAuthOperation(context.Background()), StatusRefreshBackground, records, [][2]string{{"example/widget", "bitbucket.org"}}, []int{0}, details)
	if len(resolved) != 0 {
		t.Fatalf("resolved %v from an empty answer", resolved)
	}
}

// A 429 pauses the forge, and the next batch is held back without a request.
func TestStatusBatchRateLimitPausesTheForge(t *testing.T) {
	t.Setenv("TABA_STATUS_FORGE_STRATEGY", "batch")
	calls := 0
	setupHeadCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	})
	records := []PRRecord{{Repo: "widget", Number: "7"}}
	ctx := statusAuthOperation(context.Background())
	for range 2 {
		statusBatchEnlisted(ctx, StatusRefreshBackground, records, [][2]string{{"example/widget", "bitbucket.org"}}, []int{0}, make([]statusPRDetail, 1))
	}
	if calls != 1 {
		t.Fatalf("%d requests, want the second batch held back by the cooldown", calls)
	}
	usage := StatusForgeUsages()[0]
	if usage.RateLimited != 1 || usage.Refused != 1 || usage.CoolingUntil.IsZero() {
		t.Fatalf("usage after a 429: %+v", usage)
	}
}

func TestStatusGraphQLPullRequestReadsLikeGHView(t *testing.T) {
	node := []byte(`{"number":12,"state":"OPEN","title":"t","isDraft":false,"reviewDecision":"REVIEW_REQUIRED","mergeStateStatus":"BLOCKED","mergeable":"MERGEABLE","mergedAt":null,"closedAt":null,"baseRefName":"main","headRefOid":"` + checkHeadA + `","mergeCommit":null,"reviewRequests":{"totalCount":1},"latestReviews":{"totalCount":0},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[{"__typename":"CheckRun","conclusion":"SUCCESS","status":"COMPLETED"},{"__typename":"StatusContext","state":"PENDING"}]}}}}]}}`)
	view, err := statusGraphQLAsPRView(node)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := statusGHDetail(view, PRRecord{})
	if err != nil {
		t.Fatal(err)
	}
	if detail.State != "OPEN" || detail.Checks != "PENDING" || !detail.ChecksUnsettled || detail.Review != "waiting" || detail.HeadCommit != checkHeadA || detail.Merge != "BLOCKED" {
		t.Fatalf("detail: %+v", detail)
	}
	merged := []byte(`{"number":13,"state":"MERGED","title":"m","isDraft":false,"mergedAt":"2026-12-01T10:00:00Z","mergeCommit":{"oid":"` + checkHeadB + `"},"reviewRequests":{"totalCount":0},"latestReviews":{"totalCount":2},"commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}`)
	view, err = statusGraphQLAsPRView(merged)
	if err != nil {
		t.Fatal(err)
	}
	detail, err = statusGHDetail(view, PRRecord{})
	if err != nil || detail.State != "MERGED" || detail.MergeCommit != checkHeadB || detail.MergedOn != "2026-12-01T10:00:00Z" {
		t.Fatalf("merged detail: %+v, %v", detail, err)
	}
}

func TestStatusForgeStrategyDefaultsToShared(t *testing.T) {
	for value, want := range map[string]string{"": "shared", "batch": "batch", "BATCH": "batch", "other": "shared"} {
		t.Setenv("TABA_STATUS_FORGE_STRATEGY", value)
		if got := StatusForgeStrategy(); got != want {
			t.Fatalf("strategy %q = %q, want %q", value, got, want)
		}
	}
}

func TestStatusForgeUsageLineSaysWhatHoldsReadsBack(t *testing.T) {
	remaining, limit, count := 3353, 5000, 1368
	now := statusForgeNow()
	line, warn := StatusForgeUsageLine([]StatusForgeUsageSummary{
		{Forge: "bitbucket.org", Strategy: "shared", Admitted: 214, Refused: 37, BudgetTokens: 0, BudgetBurst: 20, RequestCount: &count},
		{Forge: "github.com", Strategy: "shared", Admitted: 12, Remaining: &remaining, Limit: &limit},
	}, now)
	want := "forge shared · Bitbucket 0/20 tokens, 214 calls/h, 37 held back · GitHub 12 calls/h, 3353/5000 left"
	if line != want || !warn {
		t.Fatalf("line %q (warn %v), want %q", line, warn, want)
	}
	line, warn = StatusForgeUsageLine([]StatusForgeUsageSummary{
		{Forge: "bitbucket.org", Strategy: "batch", Admitted: 9, RateLimited: 1, CoolingUntil: now.Add(10 * time.Minute)},
		{Forge: "github.com", Strategy: "batch"},
	}, now)
	if !strings.Contains(line, "forge batch · Bitbucket rate-limited, paused until ") || !strings.Contains(line, "9 calls/h, 1×429") || strings.Contains(line, "GitHub") || !warn {
		t.Fatalf("line %q (warn %v)", line, warn)
	}
}
