package taba

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// reader634Fixture is one host with the shared forge budget on, a private
// forge cache, and known GitHub and Bitbucket credential contexts.
func reader634Fixture(t *testing.T) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "")
	t.Setenv("TABA_FORGE_CACHE_AGE", "")
}

// reader634Request registers one request as a pane would, without waiting.
// fetch, when set, is that pane's own read, as if the pane were waiting in
// this process; otherwise the request is another process's.
func reader634Request(t *testing.T, ctx context.Context, kind, forge, slug, key string, fetch func() ([]byte, error)) (*statusReaderQueue, statusReadRequest) {
	t.Helper()
	queue, req, ok := statusReaderFor(ctx, kind, forge, slug, key)
	if !ok {
		t.Fatalf("%s %s %s#%s is not scheduled", kind, forge, slug, key)
	}
	if _, err := queue.register(ctx, &req, time.Now()); err != nil {
		t.Fatal(err)
	}
	if fetch != nil {
		_, remove := queue.addLocal(req.id, fetch)
		t.Cleanup(remove)
	}
	return queue, req
}

func reader634Queued(t *testing.T, queue *statusReaderQueue) []statusReadRequest {
	t.Helper()
	queued, err := queue.pending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return queued
}

// Twelve panes ask for the same uncached entry at once: one read serves them
// all, and nothing is left queued.
func TestStatusReader634ConcurrentPanesMakeOneRead(t *testing.T) {
	reader634Fixture(t)
	var reads atomic.Int32
	release := make(chan struct{})
	fetch := func() ([]byte, error) {
		reads.Add(1)
		<-release
		return []byte(`{"read":1}`), nil
	}
	const panes = 12
	// The cache's credential key exists before the panes start, as on any
	// host that has run status before.
	if statusAuthCacheKey() == nil {
		t.Fatal("no cache key")
	}
	var wg sync.WaitGroup
	got := make([]string, panes)
	errs := make([]error, panes)
	for i := range panes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := statusAuthOperation(context.Background())
			raw, err := statusSingleFlightContext(ctx, "build", "github.com", "example/widget", "main", fetch)
			got[i], errs[i] = string(raw), err
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for reads.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // let every pane register
	close(release)
	wg.Wait()
	for i := range panes {
		if errs[i] != nil || got[i] != `{"read":1}` {
			t.Fatalf("pane %d got %q, %v", i, got[i], errs[i])
		}
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("%d panes made %d reads, want 1", panes, n)
	}
	queue, _, _ := statusReaderFor(statusAuthOperation(context.Background()), "build", "github.com", "example/widget", "main")
	if queued := reader634Queued(t, queue); len(queued) != 0 {
		t.Fatalf("answered request left queued: %+v", queued)
	}
}

// Under a budget with no token, panes asking for the same entry make no read
// and register one request between them; each keeps its older bytes,
// deferred by the shared budget.
func TestStatusReader634CacheOnlyPanesUnderSpentBudget(t *testing.T) {
	reader634Fixture(t)
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "3600")
	ctx := statusAuthOperation(context.Background())
	statusWriteForgeEntry("build", "github.com", "example/widget", "main", []byte(`{"read":0}`))
	budget634Age(t, time.Hour)
	foreground424Budget(t, "github.com", 0, time.Now())
	var reads atomic.Int32
	fetch := func() ([]byte, error) { reads.Add(1); return []byte(`{"read":1}`), nil }
	for pane := range 5 {
		raw, live, refused, err := statusFetchSharedAdmissionContext(statusAuthOperation(context.Background()), "build", "github.com", "example/widget", "main", fetch)
		if err != nil || live || string(raw) != `{"read":0}` || refused.reason != "shared-budget" {
			t.Fatalf("pane %d: %q live=%v refused=%+v err=%v", pane, raw, live, refused, err)
		}
	}
	if reads.Load() != 0 {
		t.Fatalf("a spent budget admitted %d reads", reads.Load())
	}
	queue, _, _ := statusReaderFor(ctx, "build", "github.com", "example/widget", "main")
	if queued := reader634Queued(t, queue); len(queued) != 1 {
		t.Fatalf("five panes queued %d requests, want 1", len(queued))
	}
}

// The reader serves registered requests by priority, not by arrival:
// settling reads, then open lists, then unsettled builds, then builds of
// idle repositories. When the budget is down to its reserve, the settling
// read still goes ahead and the routine reads wait.
func TestStatusReader634ServesInPriorityOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tokens int
		want   []string
	}{
		{"full budget", statusGitHubBurst, []string{"settling", "open list", "unsettled build", "idle build"}},
		// One token above the reserve of four: the settling read takes it, and
		// no routine read may take the reserve.
		{"reserve left", statusForgeReserve(statusGitHubBurst) + 1, []string{"settling"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader634Fixture(t)
			ctx := statusAuthOperation(context.Background())
			var mu sync.Mutex
			var order []string
			read := func(name string) func() ([]byte, error) {
				return func() ([]byte, error) {
					mu.Lock()
					order = append(order, name)
					mu.Unlock()
					return []byte(`{"read":"` + name + `"}`), nil
				}
			}
			// Lowest priority first, so arrival order is the reverse of the
			// serving order.
			idle := statusWithBuildRead(ctx, statusBuildRead{age: statusIdleBuildAge()})
			queue, _ := reader634Request(t, idle, "build", "github.com", "example/idle", "main", read("idle build"))
			reader634Request(t, ctx, "build", "github.com", "example/busy", "topic", read("unsettled build"))
			reader634Request(t, ctx, "openprs", "github.com", "example/busy", "open", read("open list"))
			reader634Request(t, statusSettlingContext(ctx), "pr", "github.com", "example/busy", "7", read("settling"))
			foreground424Budget(t, "github.com", tc.tokens, time.Now())
			refused := queue.lead(ctx)
			if strings.Join(order, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("served %v, want %v", order, tc.want)
			}
			left := reader634Queued(t, queue)
			if len(left) != 4-len(tc.want) {
				t.Fatalf("queued after the term: %+v", left)
			}
			if len(left) > 0 && refused.reason != "shared-budget" {
				t.Fatalf("reader stopped with %+v, want shared-budget", refused)
			}
		})
	}
}

// An explicit refresh waiting for a refill holds the reserve: a settling
// read that asks after the refill does not take it, and the refresh does.
func TestStatusReader634ExplicitRefreshKeepsItsRefill(t *testing.T) {
	reader634Fixture(t)
	advance := budget634Clock(t)
	const forge = "bitbucket.org"
	_, every := statusForgeAllowance(forge)
	// An empty bucket whose next token comes in two seconds.
	foreground424Budget(t, forge, 0, statusForgeNow().Add(-every+2*time.Second))
	ctx := context.Background()
	done := make(chan error, 1)
	go func() { done <- statusTakeForegroundToken(ctx, forge) }()
	deadline := time.Now().Add(5 * time.Second)
	for statusForegroundHeldLocked(t, forge).IsZero() {
		if time.Now().After(deadline) {
			t.Fatal("explicit refresh holds no reserve while it waits")
		}
		time.Sleep(10 * time.Millisecond)
	}
	advance(2 * time.Second)
	if err := statusTakeForgeTokenAs(ctx, forge, statusTokenSettling); !errors.Is(err, errForgeBudget) {
		t.Fatalf("settling read took the refill an explicit refresh waits for: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("explicit refresh lost its refill: %v", err)
	}
	// Once the hold is over, settling reads take the reserve again.
	advance(every + 2*statusForegroundHoldMargin)
	if err := statusTakeForgeTokenAs(ctx, forge, statusTokenSettling); err != nil {
		t.Fatalf("settling read after the hold: %v", err)
	}
}

func statusForegroundHeldLocked(t *testing.T, forge string) time.Time {
	t.Helper()
	unlock, err := statusLockCache(statusForgeStatePath("budget", forge))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	return statusForegroundHeld(forge)
}

// reader634BB is a Bitbucket repository example/r1 behind a fake REST API
// and a fake bb client. PRs are read one by one through bb and in batches
// through the REST pull request query.
type reader634BB struct {
	t       *testing.T
	dir     string
	mu      sync.Mutex
	batches []string // the q of every batched read
	// tooLong refuses batched queries of more IDs than this; omit leaves
	// these IDs out of every batched reply; fail fails every batched read.
	tooLong int
	omit    map[string]bool
	fail    bool
}

func newReader634BB(t *testing.T, states map[string]string) *reader634BB {
	t.Helper()
	reader634Fixture(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BB_USERNAME", "synthetic")
	t.Setenv("BB_API_TOKEN", "synthetic")
	b := &reader634BB{t: t, dir: t.TempDir(), omit: map[string]bool{}}
	for number, state := range states {
		fixtureFile(t, filepath.Join(b.dir, "r1-"+number+".json"), demand562Detail(number, state), 0600)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		if !strings.HasSuffix(r.URL.Path, "/repositories/example/r1/pullrequests") || q == "" {
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		b.batches = append(b.batches, q)
		ids := strings.Split(q, " OR ")
		if states := r.URL.Query()["state"]; len(states) != 4 {
			http.Error(w, "states", http.StatusBadRequest)
			return
		}
		if b.fail {
			http.Error(w, "synthetic outage", http.StatusInternalServerError)
			return
		}
		if b.tooLong > 0 && len(ids) > b.tooLong {
			http.Error(w, "query too long", http.StatusRequestURITooLong)
			return
		}
		var values []string
		for _, id := range ids {
			number := strings.TrimPrefix(id, "id=")
			if b.omit[number] {
				continue
			}
			if raw, err := os.ReadFile(filepath.Join(b.dir, "r1-"+number+".json")); err == nil {
				values = append(values, string(raw))
			}
		}
		fmt.Fprintf(w, `{"values":[%s]}`, strings.Join(values, ","))
	}))
	t.Cleanup(server.Close)
	old := statusBBAPI
	statusBBAPI = server.URL
	t.Cleanup(func() { statusBBAPI = old })
	fixtureFile(t, filepath.Join(b.dir, "bin", "bb"), `#!/bin/sh
printf '%s %s %s\n' "$2" "$7" "$3" >> "$STATUS634_BB_DIR/reads"
case "$2" in
  view) cat "$STATUS634_BB_DIR/$7-$3.json" ;;
  activity) printf '{"activities":[]}' ;;
  *) exit 77 ;;
esac
`, 0700)
	t.Setenv("STATUS634_BB_DIR", b.dir)
	t.Setenv("PATH", filepath.Join(b.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return b
}

// singles counts PR reads by number through the bb client.
func (b *reader634BB) singles() int {
	raw, _ := os.ReadFile(filepath.Join(b.dir, "reads"))
	return strings.Count(string(raw), "view ")
}

func (b *reader634BB) batchReads() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.batches...)
}

// settle registers settling reads of the given PRs, as other panes would.
func (b *reader634BB) settle(ctx context.Context, numbers ...string) *statusReaderQueue {
	b.t.Helper()
	var queue *statusReaderQueue
	for _, number := range numbers {
		queue, _ = reader634Request(b.t, statusSettlingContext(ctx), "pr", "bitbucket.org", "example/r1", number, nil)
		time.Sleep(time.Millisecond) // a distinct arrival order
	}
	return queue
}

func (b *reader634BB) state(ctx context.Context, number string) string {
	b.t.Helper()
	raw, ok := statusReadForgeEntryAnyContext(ctx, "pr", "bitbucket.org", "example/r1", number)
	if !ok {
		return ""
	}
	detail, err := statusParseForgeDetail("bitbucket.org", raw, PRRecord{Number: number})
	if err != nil {
		b.t.Fatal(err)
	}
	return detail.State
}

// Settling reads of several unlisted PRs of one Bitbucket repository are one
// query, and each PR's observation is published as its own read would be.
func TestStatusReader634BitbucketSettlingReadsAreBatched(t *testing.T) {
	b := newReader634BB(t, map[string]string{"11": "MERGED", "12": "DECLINED", "13": "OPEN"})
	ctx := statusAuthOperation(context.Background())
	queue := b.settle(ctx, "11", "12", "13")
	queue.lead(ctx)
	if got := b.batchReads(); len(got) != 1 || got[0] != "id=11 OR id=12 OR id=13" {
		t.Fatalf("batched reads %q, want one for all three PRs", got)
	}
	if n := b.singles(); n != 0 {
		t.Fatalf("%d PRs read on their own", n)
	}
	for number, want := range map[string]string{"11": "MERGED", "12": "DECLINED", "13": "OPEN"} {
		if got := b.state(ctx, number); got != want {
			t.Fatalf("#%s published %q, want %s", number, got, want)
		}
	}
	if queued := reader634Queued(t, queue); len(queued) != 0 {
		t.Fatalf("answered requests left queued: %+v", queued)
	}
}

// A query the forge refuses as too long is split; a PR missing from a reply,
// or a failed batch, is read on its own.
func TestStatusReader634BitbucketBatchFallsBack(t *testing.T) {
	states := map[string]string{"11": "MERGED", "12": "MERGED", "13": "DECLINED", "14": "MERGED"}
	t.Run("too long", func(t *testing.T) {
		b := newReader634BB(t, states)
		b.tooLong = 2
		ctx := statusAuthOperation(context.Background())
		b.settle(ctx, "11", "12", "13", "14").lead(ctx)
		want := []string{"id=11 OR id=12 OR id=13 OR id=14", "id=11 OR id=12", "id=13 OR id=14"}
		if got := b.batchReads(); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("batched reads %q, want %q", got, want)
		}
		if n := b.singles(); n != 0 {
			t.Fatalf("%d PRs read on their own", n)
		}
		for number, want := range states {
			if got := b.state(ctx, number); got != want {
				t.Fatalf("#%s published %q, want %s", number, got, want)
			}
		}
	})
	t.Run("missing from the reply", func(t *testing.T) {
		b := newReader634BB(t, states)
		b.omit["13"] = true
		ctx := statusAuthOperation(context.Background())
		b.settle(ctx, "11", "12", "13").lead(ctx)
		if got := b.batchReads(); len(got) != 1 {
			t.Fatalf("batched reads %q", got)
		}
		if n := b.singles(); n != 1 {
			t.Fatalf("%d PRs read on their own, want the one the batch lacked", n)
		}
		if got := b.state(ctx, "13"); got != "DECLINED" {
			t.Fatalf("#13 published %q", got)
		}
	})
	t.Run("failed batch", func(t *testing.T) {
		b := newReader634BB(t, states)
		b.fail = true
		ctx := statusAuthOperation(context.Background())
		b.settle(ctx, "11", "12", "13").lead(ctx)
		if got := b.batchReads(); len(got) != 1 {
			t.Fatalf("batched reads %q", got)
		}
		if n := b.singles(); n != 3 {
			t.Fatalf("%d PRs read on their own after a failed batch, want 3", n)
		}
	})
}

// A pane whose settling read found no token leaves it queued. Another pane,
// reading something else once the budget refills, serves it first; the first
// pane then reads the answer from the cache without a read of its own.
func TestStatusReader634QueuedReadIsServedByAnotherPane(t *testing.T) {
	b := newReader634BB(t, map[string]string{"11": "MERGED"})
	// One read an hour: nothing is reserved, and nothing waits for a refill.
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "3600")
	foreground424Budget(t, "bitbucket.org", 0, time.Now())
	record := PRRecord{Number: "11", Title: "Synthetic 11"}
	paneA := statusAuthOperation(context.Background())
	listed := time.Now().Add(-time.Minute)
	if detail := statusReadUnlistedContext(statusSettlingContext(paneA), StatusRefreshBackground, record, "example/r1", "bitbucket.org", listed); detail.State == "MERGED" || detail.Reason != "shared-budget" {
		t.Fatalf("pane A read without a token: %+v", detail)
	}
	if n := b.singles(); n != 0 {
		t.Fatalf("pane A made %d reads", n)
	}
	// The budget refills; pane B asks for its own build and serves the queue.
	foreground424Budget(t, "bitbucket.org", 1, time.Now())
	profile := NewStatusProfile()
	paneB := WithStatusProfile(statusAuthOperation(context.Background()), profile)
	var own atomic.Int32
	_, _ = statusSingleFlightContext(paneB, "build", "bitbucket.org", "example/r2", "main", func() ([]byte, error) {
		own.Add(1)
		return []byte(`{"values":[]}`), nil
	})
	if n := b.singles(); n != 1 {
		t.Fatalf("pane B made %d reads for pane A, want 1", n)
	}
	if own.Load() != 0 {
		t.Fatal("pane B's routine read took the token ahead of a settling read")
	}
	if report := profile.Report(nil); report.Reader == nil || report.Reader.Led != 1 || report.Reader.Queued != 1 {
		t.Fatalf("pane B's profile: %+v", report.Reader)
	}
	paneA = statusAuthOperation(context.Background())
	detail := statusReadUnlistedContext(statusSettlingContext(paneA), StatusRefreshBackground, record, "example/r1", "bitbucket.org", listed)
	if detail.State != "MERGED" {
		t.Fatalf("pane A after pane B served it: %+v", detail)
	}
	if n := b.singles(); n != 1 {
		t.Fatalf("pane A read again: %d reads", n)
	}
}

// A request made in another credential context is never read with this one:
// the reader leaves it for a reader of its own account.
func TestStatusReader634AccountsStayApart(t *testing.T) {
	calls := foreground424Fixture(t, "printf '{}'\n")
	reader634Fixture(t)
	ctx := statusAuthOperation(context.Background())
	queue, req := reader634Request(t, ctx, "build", "github.com", "example/widget", "main", nil)
	foreign := req
	foreign.Scope = strings.Repeat("0", 32)
	foreign.id = statusReaderID(foreign)
	raw, err := json.Marshal(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if err := statusReaderWriteFile(queue.path("q-", foreign.id), raw); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(queue.path("q-", req.id)); err != nil {
		t.Fatal(err)
	}
	queue.lead(ctx)
	if n := foreground424Count(calls); n != 0 {
		t.Fatalf("another account's request was read %d times", n)
	}
	if queued := reader634Queued(t, queue); len(queued) != 1 || queued[0].Scope != foreign.Scope {
		t.Fatalf("another account's request: %+v", queued)
	}
}

// Requests and answers are bounded: a full queue refuses new requests
// without a read, and expired requests, old answers, unreadable files and
// leftovers of interrupted writes are removed.
func TestStatusReader634QueueIsBounded(t *testing.T) {
	reader634Fixture(t)
	ctx := statusAuthOperation(context.Background())
	queue, req := reader634Request(t, ctx, "build", "github.com", "example/widget", "main", nil)
	expired := req
	expired.Key, expired.Expires = "old", time.Now().Add(-time.Second).UnixNano()
	expired.id = statusReaderID(expired)
	raw, _ := json.Marshal(expired)
	fixtureFile(t, queue.path("q-", expired.id), string(raw), 0600)
	fixtureFile(t, queue.path("q-", "garbage"), "{", 0600)
	for _, name := range []string{"a-" + strings.Repeat("1", 32), ".tmp-left"} {
		fixtureFile(t, filepath.Join(queue.dir, name), "{}", 0600)
		old := time.Now().Add(-statusReaderAnswerAge - time.Minute)
		if err := os.Chtimes(filepath.Join(queue.dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if queued := reader634Queued(t, queue); len(queued) != 1 || queued[0].id != req.id {
		t.Fatalf("queue after cleanup: %+v", queued)
	}
	entries, _ := os.ReadDir(queue.dir)
	for _, entry := range entries {
		if name := entry.Name(); name != "q-"+req.id && !strings.HasSuffix(name, ".lock") {
			t.Fatalf("left behind: %s", name)
		}
	}
	for i := 1; i < statusReaderMaxQueued; i++ {
		fill := req
		fill.Key = fmt.Sprint("fill-", i)
		fill.id = statusReaderID(fill)
		fill.Expires = time.Now().Add(time.Hour).UnixNano()
		raw, _ := json.Marshal(fill)
		fixtureFile(t, queue.path("q-", fill.id), string(raw), 0600)
	}
	var reads atomic.Int32
	_, _, refused, err := statusFetchSharedAdmissionContext(ctx, "build", "github.com", "example/other", "main", func() ([]byte, error) {
		reads.Add(1)
		return []byte("{}"), nil
	})
	if !errors.Is(err, errForgeBudget) || refused.reason != "shared-budget" || reads.Load() != 0 {
		t.Fatalf("full queue: refused=%+v err=%v reads=%d", refused, err, reads.Load())
	}
	// A request already queued is joined, not refused.
	other := req
	if _, err := queue.register(ctx, &other, time.Now()); err != nil {
		t.Fatalf("joining a queued request: %v", err)
	}
	// A queue full of requests that have since expired admits a new one:
	// registration sweeps them, as no leader may come to.
	later := time.Now().Add(2 * time.Hour)
	fresh := req
	fresh.Key = "fresh"
	fresh.id = statusReaderID(fresh)
	if _, err := queue.register(ctx, &fresh, later); err != nil {
		t.Fatalf("a queue of expired requests refused: %v", err)
	}
	entries, _ = os.ReadDir(queue.dir)
	for _, entry := range entries {
		if name := entry.Name(); strings.HasPrefix(name, "q-") && name != "q-"+fresh.id {
			t.Fatalf("expired request left behind: %s", name)
		}
	}
}

// Joining a queued request keeps its place and takes the higher priority.
func TestStatusReader634RegistrationJoins(t *testing.T) {
	reader634Fixture(t)
	ctx := statusAuthOperation(context.Background())
	queue, first := reader634Request(t, ctx, "pr", "github.com", "example/widget", "7", nil)
	time.Sleep(time.Millisecond)
	_, again := reader634Request(t, statusSettlingContext(ctx), "pr", "github.com", "example/widget", "7", nil)
	queued := reader634Queued(t, queue)
	if len(queued) != 1 {
		t.Fatalf("one PR queued %d requests", len(queued))
	}
	got := queued[0]
	if got.Tier != statusTierSettling || got.Registered != first.Registered || got.Asked != again.Asked || got.Asked <= first.Asked {
		t.Fatalf("joined request %+v; first %+v", got, first)
	}
}

// TestStatusReader634HelperHoldsLeadership is a reader process for
// TestStatusReader634LeaderExitHandsOver: it takes the leader lock and keeps
// it until it is killed.
func TestStatusReader634HelperHoldsLeadership(t *testing.T) {
	path := os.Getenv("STATUS634_LEADER_LOCK")
	if path == "" {
		t.Skip("run by TestStatusReader634LeaderExitHandsOver")
	}
	if _, ok := statusTryLock(path); !ok {
		os.Exit(3)
	}
	fmt.Println("held")
	time.Sleep(time.Minute)
	os.Exit(0)
}

// A reader killed while it holds the leadership leaves nothing behind: a
// waiter queued behind it gives up and keeps its request queued, and the
// next pane to ask serves the queue.
func TestStatusReader634LeaderExitHandsOver(t *testing.T) {
	reader634Fixture(t)
	ctx := statusAuthOperation(context.Background())
	queue, req, ok := statusReaderFor(ctx, "build", "github.com", "example/widget", "main")
	if !ok || !queue.ready() {
		t.Fatal("no queue")
	}
	child := exec.Command(os.Args[0], "-test.run=^TestStatusReader634HelperHoldsLeadership$")
	child.Env = append(os.Environ(), "STATUS634_LEADER_LOCK="+filepath.Join(queue.dir, "leader.lock"))
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "held\n" {
		t.Fatalf("helper: %q, %v", line, err)
	}
	var reads atomic.Int32
	fetch := func() ([]byte, error) { reads.Add(1); return []byte(`{"read":1}`), nil }
	result := statusReaderAwait(ctx, queue, req, fetch, 200*time.Millisecond)
	if result.served || !errors.Is(result.err, errForgeBudget) || reads.Load() != 0 {
		t.Fatalf("waiter behind a busy reader: %+v reads=%d", result, reads.Load())
	}
	if queued := reader634Queued(t, queue); len(queued) != 1 {
		t.Fatalf("waiter's request: %+v", queued)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	// The next pane asks for something else and serves both requests.
	_, other, _ := statusReaderFor(ctx, "build", "github.com", "example/widget", "topic")
	queue.addLocal(req.id, fetch)
	result = statusReaderAwait(ctx, queue, other, fetch, time.Second)
	if !result.served || result.err != nil || reads.Load() != 2 {
		t.Fatalf("after the reader exited: %+v reads=%d", result, reads.Load())
	}
	if queued := reader634Queued(t, queue); len(queued) != 0 {
		t.Fatalf("left queued: %+v", queued)
	}
}

// A read the reader made for another pane and that failed reaches the
// waiter as its reason only.
func TestStatusReader634FailedReadReachesOtherPanes(t *testing.T) {
	err := &statusReaderError{reason: "bitbucket-forbidden"}
	if got := statusObservationFailure(err); got.Reason != "bitbucket-forbidden" || got.Freshness != "unavailable" {
		t.Fatalf("observation of a failed scheduled read: %+v", got)
	}
	if !errors.Is(&statusReaderError{reason: "shared-budget"}, errForgeBudget) {
		t.Fatal("a scheduled budget refusal is not a budget refusal")
	}
	report := NewStatusProfile()
	report.scheduled()
	report.queued()
	report.led()
	report.waitedReader(1500 * time.Millisecond)
	text := report.Report(nil).Table()
	if !strings.Contains(text, "reader: 1 answered by the shared reader, 1 left queued, 1 read for other panes, waited 1.5s (1)") {
		t.Fatalf("profile text:\n%s", text)
	}
	if NewStatusProfile().Report(nil).Reader != nil {
		t.Fatal("a run that asked no reader reports one")
	}
}

// Panes that need the checks of the same Bitbucket head share one read of
// its status and pipeline pages, made by the account's reader.
func TestStatusReader634HeadChecksAreReadOnceForAllPanes(t *testing.T) {
	reader634Fixture(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BB_USERNAME", "synthetic")
	t.Setenv("BB_API_TOKEN", "synthetic")
	var statuses, pipelines atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/statuses"):
			statuses.Add(1)
			time.Sleep(50 * time.Millisecond)
			fmt.Fprint(w, `{"values":[{"state":"SUCCESSFUL"}]}`)
		case strings.HasSuffix(r.URL.Path, "/pipelines/"):
			pipelines.Add(1)
			fmt.Fprint(w, `{"values":[]}`)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	old := statusBBAPI
	statusBBAPI = server.URL
	t.Cleanup(func() { statusBBAPI = old })
	if statusAuthCacheKey() == nil {
		t.Fatal("no cache key")
	}
	head := strings.Repeat("ab", 20)
	const panes = 8
	var wg sync.WaitGroup
	results := make([]headCheckEvidence, panes)
	for i := range panes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], _ = statusBBHeadChecksContext(statusAuthOperation(context.Background()), StatusRefreshBackground, "example/r1", head, false)
		}()
	}
	wg.Wait()
	for i, evidence := range results {
		if evidence.Result != "SUCCESS" || !evidence.Complete {
			t.Fatalf("pane %d: %+v", i, evidence)
		}
	}
	if statuses.Load() != 1 || pipelines.Load() != 1 {
		t.Fatalf("%d panes read %d status and %d pipeline pages, want one of each", panes, statuses.Load(), pipelines.Load())
	}
	queue, _, ok := statusReaderFor(statusAuthOperation(context.Background()), "checks", "bitbucket.org", "example/r1", head)
	if !ok {
		t.Fatal("head checks are not scheduled")
	}
	if queued := reader634Queued(t, queue); len(queued) != 0 {
		t.Fatalf("answered request left queued: %+v", queued)
	}
}

// Every kind the reader serves for another pane is rebuilt into the read
// that pane would have made, from its kind, repository and key alone.
func TestStatusReader634ExecutorsRebuildEachRead(t *testing.T) {
	reader634Fixture(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BB_USERNAME", "synthetic")
	t.Setenv("BB_API_TOKEN", "synthetic")
	var mu sync.Mutex
	var paths []string
	head := strings.Repeat("ab", 20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path+"?"+r.URL.Query().Get("target.branch"))
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/commit/"+head[:12]):
			fmt.Fprintf(w, `{"hash":%q}`, head)
		case strings.HasSuffix(r.URL.Path, "/pipelines/"):
			fmt.Fprintf(w, `{"values":[{"build_number":3,"state":{"name":"COMPLETED","result":{"name":"SUCCESSFUL"}},"target":{"ref_name":"main","selector":{"type":"branches"},"commit":{"hash":%q}}}]}`, head)
		default:
			fmt.Fprint(w, `{"values":[]}`)
		}
	}))
	t.Cleanup(server.Close)
	old := statusBBAPI
	statusBBAPI = server.URL
	t.Cleanup(func() { statusBBAPI = old })
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	for _, name := range []string{"gh", "bb"} {
		fixtureFile(t, filepath.Join(bin, name), "#!/bin/sh\nprintf '"+name+" %s\\n' \"$*\" >> \""+calls+"\"\ncase \"$*\" in *activity*) printf '{\"activities\":[]}' ;; *'pr view'*) printf '{\"number\":7,\"id\":7,\"state\":\"MERGED\",\"title\":\"T\",\"mergedAt\":\"2026-11-20T10:00:00Z\"}' ;; *) printf '[]' ;; esac\n", 0700)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := statusAuthOperation(context.Background())
	for _, tc := range []struct {
		kind, forge, slug, key string
		want                   string // a call or request path the read makes
	}{
		{"openprs", "github.com", "example/r1", "open", "gh pr list --repo example/r1 --state open"},
		{"pr", "github.com", "example/r1", "7", "gh pr view 7 --repo example/r1"},
		{"build", "github.com", "example/r1", "main", "gh api graphql"},
		{"branch", "github.com", "example/r1", "topic", "gh pr list --repo example/r1 --head topic"},
		{"activity", "bitbucket.org", "example/r1", "7@2026-11-20T10:00:00Z", "bb pr activity 7"},
		{"openprs", "bitbucket.org", "example/r1", "open", "/repositories/example/r1/pullrequests?"},
		{"pipelines", "bitbucket.org", "example/r1", "recent", "/repositories/example/r1/pipelines/?"},
		{"build", "bitbucket.org", "example/r1", "topic", "/repositories/example/r1/pipelines/?topic"},
		{"branch", "bitbucket.org", "example/r1", "topic", "/repositories/example/r1/pullrequests?"},
		{"checkhead", "bitbucket.org", "example/r1", head[:12], "/repositories/example/r1/commit/" + head[:12] + "?"},
	} {
		t.Run(tc.kind+"/"+tc.forge, func(t *testing.T) {
			_ = os.Remove(calls)
			mu.Lock()
			paths = nil
			mu.Unlock()
			fetch, after := statusReaderExecutor(ctx, statusReadRequest{Kind: tc.kind, Forge: tc.forge, Slug: tc.slug, Key: tc.key})
			if fetch == nil {
				t.Fatal("no executor")
			}
			raw, err := fetch()
			if err != nil || len(raw) == 0 {
				t.Fatalf("read: %q, %v", raw, err)
			}
			made, _ := os.ReadFile(calls)
			mu.Lock()
			made = append(made, strings.Join(paths, "\n")...)
			mu.Unlock()
			if !strings.Contains(string(made), tc.want) {
				t.Fatalf("made %q, want %q", made, tc.want)
			}
			if tc.kind == "pipelines" {
				if after == nil {
					t.Fatal("the recent page saves no builds")
				}
				after(raw, time.Now())
				if _, ok := statusReadForgeEntryAnyContext(ctx, "build", "bitbucket.org", tc.slug, "main"); !ok {
					t.Fatal("the recent page's build of main was not saved")
				}
			}
		})
	}
	for _, req := range []statusReadRequest{
		{Kind: "openprs", Forge: "github.com", Slug: "example/r1", Key: "closed"},
		{Kind: "pr", Forge: "github.com", Slug: "example/r1", Key: "x7"},
		{Kind: "activity", Forge: "github.com", Slug: "example/r1", Key: "7"},
		{Kind: "pipelines", Forge: "bitbucket.org", Slug: "example/r1", Key: "main"},
		{Kind: "checkhead", Forge: "bitbucket.org", Slug: "example/r1", Key: "zz"},
		{Kind: "unknown", Forge: "github.com", Slug: "example/r1", Key: "x"},
	} {
		if fetch, _ := statusReaderExecutor(ctx, req); fetch != nil {
			t.Fatalf("%+v has an executor", req)
		}
	}
}

// A read made with a waiter's fetch that the waiter's own cancellation ended
// answers nobody: the request stays queued for a later reader.
func TestStatusReader634CancelledWaiterLeavesItsRequestQueued(t *testing.T) {
	reader634Fixture(t)
	ctx := statusAuthOperation(context.Background())
	queue, req := reader634Request(t, ctx, "build", "github.com", "example/widget", "main", func() ([]byte, error) {
		return nil, context.Canceled
	})
	queue.lead(ctx)
	if queued := reader634Queued(t, queue); len(queued) != 1 {
		t.Fatalf("queue after a cancelled waiter's read: %+v", queued)
	}
	if _, ok := queue.readAnswer(req.id); ok {
		t.Fatal("a cancelled waiter's read answered the request")
	}
}

// A pane whose head checks the reader cannot read yet is deferred by the
// budget with unknown evidence; a read that publishes nothing since the ask
// answers with its reason instead of passing an older entry off as new.
func TestStatusReader634HeadChecksNotServedOrFailed(t *testing.T) {
	reader634Fixture(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BB_USERNAME", "synthetic")
	t.Setenv("BB_API_TOKEN", "synthetic")
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if strings.HasSuffix(r.URL.Path, "/pipelines/") {
			fmt.Fprint(w, `{"values":[]}`)
			return
		}
		fmt.Fprint(w, `{"values":[{"state":"SUCCESSFUL"}]}`)
	}))
	t.Cleanup(server.Close)
	old := statusBBAPI
	statusBBAPI = server.URL
	t.Cleanup(func() { statusBBAPI = old })
	head := strings.Repeat("cd", 20)
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "3600")
	foreground424Budget(t, "bitbucket.org", 0, time.Now())
	ctx := statusAuthOperation(context.Background())
	evidence, err := statusBBHeadChecksContext(ctx, StatusRefreshBackground, "example/r1", head, false)
	if !errors.Is(err, errForgeBudget) || evidence.Complete || evidence.Result != "UNKNOWN" || reads.Load() != 0 {
		t.Fatalf("not served: %+v, %v, reads=%d", evidence, err, reads.Load())
	}
	queue, req, _ := statusReaderFor(ctx, "checks", "bitbucket.org", "example/r1", head)
	if queued := reader634Queued(t, queue); len(queued) != 1 {
		t.Fatalf("queued: %+v", queued)
	}
	// The budget refills, and a pane asks again after the cache age: the
	// reader reads the head's pages.
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "")
	foreground424Budget(t, "bitbucket.org", statusBitbucketBurst, time.Now())
	budget634Age(t, time.Hour)
	if _, err := queue.register(ctx, &req, time.Now()); err != nil {
		t.Fatal(err)
	}
	queue.lead(ctx)
	if reads.Load() != 2 {
		t.Fatalf("after the refill the reader read %d pages, want statuses and pipelines", reads.Load())
	}
	if answer, ok := queue.readAnswer(req.id); !ok || !answer.OK {
		t.Fatalf("answer after the refill: %+v %v", answer, ok)
	}
	evidence, err = statusBBHeadChecksContext(statusAuthOperation(context.Background()), StatusRefreshBackground, "example/r1", head, false)
	if err != nil || !evidence.Complete || evidence.Result != "SUCCESS" || reads.Load() != 2 {
		t.Fatalf("served evidence: %+v, %v, reads=%d", evidence, err, reads.Load())
	}
	// An ask the read cannot answer: the current evidence, served without a
	// read, predates it.
	if _, err := queue.register(ctx, &req, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	queue.lead(ctx)
	if reads.Load() != 2 {
		t.Fatalf("the reader read %d pages for current evidence", reads.Load())
	}
	answer, ok := queue.readAnswer(req.id)
	if !ok || answer.OK || answer.Reason == "" {
		t.Fatalf("answer to a read that published nothing since the ask: %+v %v", answer, ok)
	}
}

// Within a tier, the pane serving the queue reads what it is waiting for
// before a request whose pane has gone; a higher tier still goes first, and
// the orphan is served after.
func TestStatusReader634WaitedRequestGoesFirstInItsTier(t *testing.T) {
	reader634Fixture(t)
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "3600")
	ctx := statusAuthOperation(context.Background())
	var order []string
	read := func(name string) func() ([]byte, error) {
		return func() ([]byte, error) {
			order = append(order, name)
			return []byte(`{"read":"` + name + `"}`), nil
		}
	}
	// A list a pane that has exited asked for, then this pane's own list.
	queue, orphan := reader634Request(t, ctx, "openprs", "github.com", "example/gone", "open", nil)
	reader634Request(t, ctx, "openprs", "github.com", "example/here", "open", read("own list"))
	// One token: this pane's list takes it.
	foreground424Budget(t, "github.com", 1, time.Now())
	queue.lead(ctx)
	if strings.Join(order, ",") != "own list" {
		t.Fatalf("served %v, want this pane's list", order)
	}
	if queued := reader634Queued(t, queue); len(queued) != 1 || queued[0].id != orphan.id {
		t.Fatalf("queued: %+v", queued)
	}
	// A settling read still outranks a list this pane waits for.
	settling, _ := reader634Request(t, statusSettlingContext(ctx), "pr", "github.com", "example/gone", "7", read("settling"))
	reader634Request(t, ctx, "openprs", "github.com", "example/here2", "open", read("own list 2"))
	foreground424Budget(t, "github.com", 1, time.Now())
	settling.lead(ctx)
	if strings.Join(order, ",") != "own list,settling" {
		t.Fatalf("served %v, want the settling read next", order)
	}
}

// Panes of one process that wait for the same head share the one read, even
// when its evidence is incomplete: each shows what it published, not unknown
// checks.
func TestStatusReader634HeadChecksSiblingsShareIncompleteEvidence(t *testing.T) {
	reader634Fixture(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BB_USERNAME", "synthetic")
	t.Setenv("BB_API_TOKEN", "synthetic")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/statuses") {
			once.Do(func() { close(entered) })
			<-release
			fmt.Fprint(w, `{"values":[{"state":"FAILED"}]}`)
			return
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	old := statusBBAPI
	statusBBAPI = server.URL
	t.Cleanup(func() { statusBBAPI = old })
	if statusAuthCacheKey() == nil {
		t.Fatal("no cache key")
	}
	head := strings.Repeat("ef", 20)
	queue, req, ok := statusReaderFor(statusAuthOperation(context.Background()), "checks", "bitbucket.org", "example/r1", head)
	if !ok {
		t.Fatal("head checks are not scheduled")
	}
	results := make([]headCheckEvidence, 2)
	var wg sync.WaitGroup
	read := func(i int) {
		defer wg.Done()
		results[i], _ = statusBBHeadChecksContext(statusAuthOperation(context.Background()), StatusRefreshBackground, "example/r1", head, false)
	}
	wg.Add(1)
	go read(0)
	<-entered
	wg.Add(1)
	go read(1)
	for deadline := time.Now().Add(5 * time.Second); len(queue.locals(req.id)) < 2; {
		if time.Now().After(deadline) {
			t.Fatal("the second pane did not join the read")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	for i, evidence := range results {
		if evidence.Result != "FAILURE" || evidence.Complete {
			t.Fatalf("pane %d: %+v", i, evidence)
		}
	}
}

// An answered read reaches every waiter as answered, whatever error the
// serving pane's own read carries; a failed one reaches them as failed.
func TestStatusReader634FinishTellsWaitersTheAnswer(t *testing.T) {
	reader634Fixture(t)
	ctx := statusAuthOperation(context.Background())
	for _, ok := range []bool{true, false} {
		queue, req := reader634Request(t, ctx, "checks", "bitbucket.org", "example/r1", strings.Repeat(map[bool]string{true: "0a", false: "0b"}[ok], 20), nil)
		own, removeOwn := queue.addLocal(req.id, nil)
		other, removeOther := queue.addLocal(req.id, nil)
		incomplete := errors.New("incomplete head checks")
		answer := statusReadAnswer{OK: ok}
		if !ok {
			answer.Reason = "refresh-failed"
		}
		queue.finish(ctx, req, queue.locals(req.id), statusReaderResult{served: true, own: true, err: incomplete}, answer)
		<-own.done
		<-other.done
		if own.result.err != incomplete || !own.result.own {
			t.Fatalf("ok=%v: the serving pane's own result: %+v", ok, own.result)
		}
		if got := other.result; !got.served || got.own || (got.err == nil) == !ok {
			t.Fatalf("ok=%v: another waiter's result: %+v", ok, got)
		}
		removeOwn()
		removeOther()
	}
}
