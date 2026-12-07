package taba

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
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
	// The activity read that dates an ended PR goes through the CLI client.
	bin := t.TempDir()
	activity := "#!/bin/sh\ncase \"$3\" in\n" +
		"8) echo '{\"activities\":[{\"update\":{\"state\":\"MERGED\",\"date\":\"2026-11-30T09:00:00Z\"}}]}' ;;\n" +
		"*) echo '{\"activities\":[]}' ;;\nesac\n"
	for _, name := range []string{"bb", "twg"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(activity), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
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
	// updated_on is not the merge or decline event: the merge is dated from
	// the PR's activity, as on the shared path.
	if got := details[1]; got.State != "MERGED" || got.MergedOn != "2026-11-30T09:00:00Z" || got.MergeCommit != checkHeadB {
		t.Fatalf("merged PR: %+v", got)
	}
	if got := details[2]; got.State != "DECLINED" || got.ClosedAt == "2026-12-02T10:00:00Z" {
		t.Fatalf("declined PR: %+v", got)
	}
	if cached, ok := statusReadForgeEntryAny("pr", "bitbucket.org", "example/widget", "8"); !ok || !strings.Contains(string(cached), `"MERGED"`) {
		t.Fatalf("batch answer not published to the shared cache: %s", cached)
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

// One GraphQL query reads every GitHub PR; a PR it does not return is left to
// the shared path, and the reported quota is recorded.
func TestStatusBatchGitHubReadsAllPRsInOneQuery(t *testing.T) {
	t.Setenv("TABA_STATUS_FORGE_STRATEGY", "batch")
	t.Setenv("TMPDIR", t.TempDir())
	bin := t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls")
	answer := `{"data":{"rateLimit":{"remaining":4321,"limit":5000},` +
		`"p0":{"pullRequest":{"number":7,"state":"OPEN","title":"open","isDraft":false,"reviewDecision":"APPROVED","mergeStateStatus":"CLEAN","mergeable":"MERGEABLE","headRefOid":"` + checkHeadA + `","reviewRequests":{"totalCount":0},"latestReviews":{"totalCount":1},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[{"__typename":"CheckRun","conclusion":"SUCCESS","status":"COMPLETED"}]}}}}]}}},` +
		`"p1":{"pullRequest":null}}}`
	script := "#!/bin/sh\necho call >> " + calls + "\ncat <<'EOF'\n" + answer + "\nEOF\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	records := []PRRecord{{Repo: "widget", Number: "7"}, {Repo: "gadget", Number: "9"}}
	identities := [][2]string{{"example/widget", "github.com"}, {"example/gadget", "github.com"}}
	details := make([]statusPRDetail, 2)
	resolved := statusBatchEnlisted(statusAuthOperation(context.Background()), StatusRefreshBackground, records, identities, []int{0, 1}, details)
	raw, _ := os.ReadFile(calls)
	if n := strings.Count(string(raw), "call"); n != 1 {
		t.Fatalf("%d gh calls, want one query", n)
	}
	if !resolved[0] || resolved[1] {
		t.Fatalf("resolved %v, want only #7", resolved)
	}
	if got := details[0]; got.State != "OPEN" || got.Checks != "SUCCESS" || got.Review != "approved" || got.Freshness != "live" {
		t.Fatalf("detail: %+v", got)
	}
	usage := StatusForgeUsages()[1]
	if usage.Forge != "github.com" || usage.Remaining == nil || *usage.Remaining != 4321 || usage.Admitted != 1 {
		t.Fatalf("usage: %+v", usage)
	}
}

// A batch answer that conflicts with a retained merge is not shown; the PR
// is left to the shared path, as a single read of it would be. (Both the
// retained-merge check and the ordered cache write refuse it.)
func TestStatusBatchRefusesAnswerConflictingWithARetainedMerge(t *testing.T) {
	t.Setenv("TABA_STATUS_FORGE_STRATEGY", "batch")
	t.Setenv("TMPDIR", t.TempDir())
	statusWriteForgeCache("github.com", "example/widget", "7", []byte(`{"number":7,"state":"MERGED","title":"merged","mergedAt":"2026-11-30T09:00:00Z","mergeCommit":{"oid":"`+checkHeadB+`"}}`))
	bin := t.TempDir()
	answer := `{"data":{"rateLimit":{"remaining":4000,"limit":5000},"p0":{"pullRequest":{"number":7,"state":"OPEN","title":"open","isDraft":false,"headRefOid":"` + checkHeadA + `","reviewRequests":{"totalCount":0},"latestReviews":{"totalCount":0},"commits":{"nodes":[]}}}}}`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\ncat <<'EOF'\n"+answer+"\nEOF\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	details := make([]statusPRDetail, 1)
	resolved := statusBatchEnlisted(statusAuthOperation(context.Background()), StatusRefreshBackground, []PRRecord{{Repo: "widget", Number: "7"}}, [][2]string{{"example/widget", "github.com"}}, []int{0}, details)
	if resolved[0] || details[0].State == "OPEN" {
		t.Fatalf("OPEN answer shown over a retained merge: %v %+v", resolved, details[0])
	}
}

// A rollup with more checks than the first page still shows a failure past
// it: GitHub's overall state is counted.
func TestStatusGraphQLRollupBeyondTheFirstPageKeepsItsFailure(t *testing.T) {
	node := []byte(`{"number":12,"state":"OPEN","title":"t","headRefOid":"` + checkHeadA + `","reviewRequests":{"totalCount":0},"latestReviews":{"totalCount":0},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE","contexts":{"pageInfo":{"hasNextPage":true},"nodes":[{"__typename":"CheckRun","conclusion":"SUCCESS","status":"COMPLETED"}]}}}}]}}`)
	view, err := statusGraphQLAsPRView(node)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := statusGHDetail(view, PRRecord{})
	if err != nil || detail.Checks != "FAILURE" {
		t.Fatalf("checks %q (err %v), want FAILURE from the overall state", detail.Checks, err)
	}
}

// A 429 to a batched Bitbucket read keeps the Retry-After the forge sent.
func TestStatusBatchBitbucketHonoursRetryAfter(t *testing.T) {
	t.Setenv("TABA_STATUS_FORGE_STRATEGY", "batch")
	setupHeadCheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	before := time.Now()
	statusBatchEnlisted(statusAuthOperation(context.Background()), StatusRefreshBackground, []PRRecord{{Repo: "widget", Number: "7"}}, [][2]string{{"example/widget", "bitbucket.org"}}, []int{0}, make([]statusPRDetail, 1))
	until := statusForgeCoolingUntil("bitbucket.org")
	if until.Before(before.Add(29*time.Second)) || until.After(time.Now().Add(31*time.Second)) {
		t.Fatalf("cooling until %s, want about 30 s from now", until)
	}
}

// Through the collector: a PR the batch does not answer is read on the shared
// path, and the batch query is made first.
func TestStatusBatchFallsBackToTheSharedPathThroughTheCollector(t *testing.T) {
	t.Setenv("TABA_STATUS_FORGE_STRATEGY", "batch")
	calls := foreground424Fixture(t, `case "$*" in
  *graphql*) echo graphql >> "$STATUS_424_CALLS"; printf '%s' '{"data":{"p0":{"pullRequest":null}}}' ;;
  *"pr list"*) printf '%s' '[{"number":7,"state":"OPEN","title":"From the shared path","isDraft":false}]' ;;
  *) printf '%s' '{"number":7,"state":"OPEN","title":"From the shared path"}' ;;
esac`)
	c := collector424Collection(t, "github.com")
	got, err := c.StatusForegroundSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(calls)
	if !strings.Contains(string(raw), "graphql") {
		t.Fatalf("batch query not made: %s", raw)
	}
	if len(got.PRs) != 1 || got.PRs[0].State != "OPEN" || got.PRs[0].Freshness != "live" {
		t.Fatalf("unanswered PR not read on the shared path: %+v", got.PRs)
	}
}
