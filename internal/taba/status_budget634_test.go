package taba

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// budget634Age moves every forge cache entry back by step, as if step passed.
func budget634Age(t *testing.T, step time.Duration) {
	t.Helper()
	err := filepath.WalkDir(statusForgeCacheDir(), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		at := info.ModTime().Add(-step)
		return os.Chtimes(path, at, at)
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// budget634Clock freezes the shared bucket's clock and returns a way to move it.
func budget634Clock(t *testing.T) func(time.Duration) {
	t.Helper()
	now := time.Now()
	statusForgeNow = func() time.Time { return now }
	t.Cleanup(func() { statusForgeNow = time.Now })
	return func(step time.Duration) { now = now.Add(step) }
}

// Routine background reads leave the reserve of the burst. A settling read
// and an explicit refresh take it.
func TestStatusBudget634RoutineReadsLeaveTheReserve(t *testing.T) {
	foreground424Fixture(t, "exit 0\n")
	budget634Clock(t)
	ctx := context.Background()
	for _, forge := range []string{"bitbucket.org", "github.com"} {
		burst, every := statusForgeAllowance(forge)
		reserve := statusForgeReserve(burst)
		if reserve < 1 {
			t.Fatalf("%s reserves nothing of a burst of %d", forge, burst)
		}
		foreground424Budget(t, forge, reserve, statusForgeNow())
		err := statusTakeForgeToken(ctx, forge)
		var refused *statusAdmissionError
		if !errors.Is(err, errForgeBudget) || !errors.As(err, &refused) || !refused.retry.Equal(statusForgeNow().Add(every)) {
			t.Fatalf("%s: a routine read took the reserve: %v", forge, err)
		}
		for i := range reserve {
			if err := statusTakeForgeToken(statusSettlingContext(ctx), forge); err != nil {
				t.Fatalf("%s: settling read %d refused: %v", forge, i, err)
			}
		}
		foreground424Budget(t, forge, reserve, statusForgeNow())
		if err := statusTakeForegroundToken(ctx, forge); err != nil {
			t.Fatalf("%s: explicit refresh refused the reserve: %v", forge, err)
		}
	}
	// A custom allowance has a burst of one and reserves nothing.
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "60")
	foreground424Budget(t, "bitbucket.org", 1, statusForgeNow())
	if err := statusTakeForgeToken(ctx, "bitbucket.org"); err != nil {
		t.Fatalf("custom allowance: %v", err)
	}
}

// A settling read waits up to one refill for a token, where a routine read is
// refused at once. A refill further away than that is not waited for.
func TestStatusBudget634SettlingReadWaitsOneRefill(t *testing.T) {
	foreground424Fixture(t, "exit 0\n")
	const forge = "bitbucket.org"
	_, every := statusForgeAllowance(forge)
	ctx := context.Background()
	foreground424Budget(t, forge, 0, time.Now().Add(-every+300*time.Millisecond))
	if err := statusTakeForgeToken(ctx, forge); !errors.Is(err, errForgeBudget) {
		t.Fatalf("routine read admitted from an empty bucket: %v", err)
	}
	start := time.Now()
	if err := statusTakeForgeToken(statusSettlingContext(ctx), forge); err != nil {
		t.Fatalf("settling read not admitted after the refill: %v", err)
	}
	if waited := time.Since(start); waited < 150*time.Millisecond || waited > every {
		t.Fatalf("settling read admitted after %s, want the refill", waited)
	}
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "60")
	foreground424Budget(t, forge, 0, time.Now())
	start = time.Now()
	if err := statusTakeForgeToken(statusSettlingContext(ctx), forge); !errors.Is(err, errForgeBudget) {
		t.Fatalf("settling read under a one-minute allowance: %v", err)
	}
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("settling read waited %s for a refill a minute away", waited)
	}
}

// budget634Unlisted is one pane over one Bitbucket repository whose PR #11
// has merged since it was observed open. The repository's open list is fresh
// and complete, and no longer carries #11. The shared bucket is then empty
// and on a frozen clock.
func budget634Unlisted(t *testing.T) (*demand562, func(time.Duration)) {
	t.Helper()
	d := newDemand562(t, 1, map[string]map[string]string{"example/r1": {"11": "OPEN", "15": "OPEN"}})
	d.pass()
	d.setPR("example/r1", "11", "MERGED")
	d.advance(statusOpenListAge("bitbucket.org") + time.Second)
	ctx := statusAuthOperation(context.Background())
	list, err := statusOpenListContext(ctx, "bitbucket.org", "example/r1")
	if _, listed := list.prs["11"]; err != nil || !list.live || list.truncated || listed {
		t.Fatalf("fixture list: %+v %v", list, err)
	}
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "")
	advance := budget634Clock(t)
	foreground424Budget(t, "bitbucket.org", 0, statusForgeNow())
	return d, advance
}

// Hundreds of routine pollers take every refill as it comes. The read that
// would settle a merged PR off a fresh, complete open list still gets a
// token, and the merge is recorded on the first pass.
func TestStatusBudget634UnlistedMergeSettlesUnderContention(t *testing.T) {
	d, advance := budget634Unlisted(t)
	_, every := statusForgeAllowance("bitbucket.org")
	routine := 0
	for step := range 3 {
		advance(2 * every)
		// Every other pane's routine polls.
		for statusTakeForgeToken(context.Background(), "bitbucket.org") == nil {
			routine++
		}
		snapshot, err := d.panes[0].statusForgePreview(false, true)
		if err != nil {
			t.Fatal(err)
		}
		row := demand562Row(t, snapshot, "r1", "11")
		if row.State != "MERGED" {
			t.Fatalf("step %d: merged PR starved behind %d routine reads: %+v", step, routine, row)
		}
	}
	if got := d.reads("view", "r1", "11"); got != 1 {
		t.Fatalf("merged PR read %d times, want once", got)
	}
	if record := demand562Record(t, d.panes[0], "11"); record.MergedOn == "" {
		t.Fatalf("merge not recorded: %+v", record)
	}
}

// With one token left, an explicit refresh spends it on the read that settles
// the PR, not on an open list.
func TestStatusBudget634ExplicitRefreshSettlesFirst(t *testing.T) {
	d, _ := budget634Unlisted(t)
	foreground424Budget(t, "bitbucket.org", 1, statusForgeNow())
	lists := d.listReads()
	c := d.panes[0]
	snapshot, err := c.statusForgePreviewWithIntent(c.resourceContext(), StatusRefreshForeground, false, true, 1500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if row := demand562Row(t, snapshot, "r1", "11"); row.State != "MERGED" {
		t.Fatalf("explicit refresh did not settle the unlisted PR: %+v", row)
	}
	if got := d.reads("view", "r1", "11"); got != 1 {
		t.Fatalf("unlisted PR read %d times, want once", got)
	}
	if got := d.listReads() - lists; got != 0 {
		t.Fatalf("an open list took the only token (%d list reads)", got)
	}
}

// A commit prefix resolved to a full hash is kept at any age, for an explicit
// refresh too. A failed resolution is read again.
func TestStatusBudget634ResolvedCommitPrefixIsKept(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	full := strings.Repeat("ab", 20)
	var reads atomic.Int32
	var answer atomic.Value
	answer.Store(full)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprintf(w, `{"hash":%q}`, answer.Load())
	}))
	defer server.Close()
	old := statusBBAPI
	statusBBAPI = server.URL
	defer func() { statusBBAPI = old }()
	ctx := context.Background()
	for i, intent := range []StatusRefreshIntent{StatusRefreshBackground, StatusRefreshBackground, StatusRefreshForeground} {
		got, err := resolveBBCheckHeadContext(ctx, intent, "team/widget", full[:12], "builder", "token")
		if err != nil || got != full {
			t.Fatalf("resolution %d = %q, %v", i, got, err)
		}
		budget634Age(t, 24*time.Hour)
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("resolved prefix read %d times, want once", got)
	}
	other := strings.Repeat("cd", 20)
	answer.Store(full) // not a commit starting with the prefix
	if _, err := resolveBBCheckHeadContext(ctx, StatusRefreshBackground, "team/widget", other[:12], "builder", "token"); err == nil {
		t.Fatal("mismatched resolution accepted")
	}
	budget634Age(t, 24*time.Hour)
	answer.Store(other)
	if got, err := resolveBBCheckHeadContext(ctx, StatusRefreshBackground, "team/widget", other[:12], "builder", "token"); err != nil || got != other {
		t.Fatalf("resolution after a failed one = %q, %v", got, err)
	}
	if got := reads.Load(); got != 3 {
		t.Fatalf("reads = %d, want the failed resolution read again", got)
	}
}

// budget634Pipelines serves one Bitbucket pipeline of main at commit head in
// the given state, and counts reads.
func budget634Pipelines(t *testing.T) (reads *atomic.Int32, set func(head, state, result string)) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TABA_FORGE_CACHE_AGE", "")
	reads = &atomic.Int32{}
	var page atomic.Value
	set = func(head, state, result string) {
		page.Store(fmt.Sprintf(`{"values":[{"build_number":7,"state":{"name":%q,"result":{"name":%q}},"target":{"ref_name":"main","selector":{"type":"branches"},"commit":{"hash":%q}}}]}`, state, result, head))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprint(w, page.Load())
	}))
	t.Cleanup(server.Close)
	old := statusBBAPI
	statusBBAPI = server.URL
	t.Cleanup(func() { statusBBAPI = old })
	return reads, set
}

// A finished build of the commit the branch points at is reused at any age.
// A build of another commit, or one still running, is read again at the
// cache age.
func TestStatusBudget634SettledBuildOfTheHeadIsKept(t *testing.T) {
	reads, set := budget634Pipelines(t)
	head, next := strings.Repeat("1", 40), strings.Repeat("2", 40)
	set(head, "COMPLETED", "SUCCESSFUL")
	ctx := statusWithBuildRead(context.Background(), statusBuildRead{head: head})
	build := func(ctx context.Context, want string) {
		t.Helper()
		got, err := statusBBBuildContext(ctx, "team/widget", "main")
		if err != nil || got == nil || got.Checks == nil || *got.Checks != want {
			t.Fatalf("build = %+v, %v; want %s", got, err, want)
		}
	}
	build(ctx, "SUCCESS")
	for range 3 {
		budget634Age(t, 24*time.Hour)
		build(ctx, "SUCCESS")
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("settled build read %d times, want once", got)
	}
	// The branch moved: its new head is read.
	set(next, "IN_PROGRESS", "")
	build(statusWithBuildRead(context.Background(), statusBuildRead{head: next}), "PENDING")
	if got := reads.Load(); got != 2 {
		t.Fatalf("reads = %d after the branch moved", got)
	}
	// A running build is read again once the cache age is up.
	budget634Age(t, statusForgeCacheAge()+time.Second)
	build(statusWithBuildRead(context.Background(), statusBuildRead{head: next}), "PENDING")
	if got := reads.Load(); got != 3 {
		t.Fatalf("reads = %d, want the running build read again", got)
	}
	// Without a known head nothing is settled.
	budget634Age(t, statusForgeCacheAge()+time.Second)
	build(context.Background(), "PENDING")
	if got := reads.Load(); got != 4 {
		t.Fatalf("reads = %d, want a read without a known head", got)
	}
}

// An idle repository's builds are read at the slow cadence.
func TestStatusBudget634IdleRepositoryBuildCadence(t *testing.T) {
	reads, set := budget634Pipelines(t)
	set(strings.Repeat("1", 40), "IN_PROGRESS", "")
	idle := statusWithBuildRead(context.Background(), statusBuildRead{age: statusIdleBuildAge()})
	if _, err := statusBBBuildContext(idle, "team/widget", "main"); err != nil {
		t.Fatal(err)
	}
	budget634Age(t, 5*time.Minute)
	if _, err := statusBBBuildContext(idle, "team/widget", "main"); err != nil || reads.Load() != 1 {
		t.Fatalf("idle build read again within the slow cadence: reads %d, %v", reads.Load(), err)
	}
	if _, err := statusBBBuildContext(context.Background(), "team/widget", "main"); err != nil || reads.Load() != 2 {
		t.Fatalf("active build not read at the cache age: reads %d, %v", reads.Load(), err)
	}
	budget634Age(t, statusIdleBuildAge()+time.Second)
	if _, err := statusBBBuildContext(idle, "team/widget", "main"); err != nil || reads.Load() != 3 {
		t.Fatalf("idle build not read after the slow cadence: reads %d, %v", reads.Load(), err)
	}
	t.Setenv("TABA_FORGE_CACHE_AGE", "30")
	if got := statusIdleBuildAge(); got != 30*time.Second {
		t.Fatalf("an explicit cache age gives an idle age of %s", got)
	}
}

// A repository is idle on its base branch or detached, with no PR row that is
// not archived; a working branch or a PR makes it active.
func TestStatusBudget634ActiveBuildRepos(t *testing.T) {
	c := newWorkspaceFixture(t)
	name := c.Registry.Repos[0].Name
	for _, tc := range []struct {
		desc   string
		row    StatusRepo
		prs    []StatusPRRow
		active bool
	}{
		{"detached", StatusRepo{Repo: name, BranchKind: "detached"}, nil, false},
		{"on its base branch", StatusRepo{Repo: name, BranchKind: "branch", Branch: "main"}, nil, false},
		{"on a working branch", StatusRepo{Repo: name, BranchKind: "branch", Branch: "topic"}, nil, true},
		{"with a PR", StatusRepo{Repo: name, BranchKind: "detached"}, []StatusPRRow{{Repo: name, State: "OPEN"}}, true},
		{"with a merged PR being followed", StatusRepo{Repo: name, BranchKind: "detached"}, []StatusPRRow{{Repo: name, State: "MERGED"}}, true},
		{"with an archived PR", StatusRepo{Repo: name, BranchKind: "detached"}, []StatusPRRow{{Repo: name, State: "MERGED", Archived: true}}, false},
	} {
		snapshot := StatusSnapshot{Repos: []StatusRepo{tc.row}, PRs: tc.prs}
		if got := c.statusActiveBuildRepos(&snapshot, "")[name]; got != tc.active {
			t.Errorf("%s: active = %v, want %v", tc.desc, got, tc.active)
		}
	}
}

// A PR enlisted after its repository's list was cached may be newer than the
// list: an explicit refresh finds it on the list instead of reading it first.
func TestStatusBudget634ExplicitRefreshFindsANewPROnItsList(t *testing.T) {
	d := newDemand562(t, 1, map[string]map[string]string{"example/r1": {"11": "OPEN"}})
	d.pass()
	d.setPR("example/r1", "16", "OPEN")
	d.enlist("example/r1", "16")
	if row := demand562Row(t, d.refresh(0), "r1", "16"); row.State != "OPEN" {
		t.Fatalf("new PR row %+v", row)
	}
	if got := d.reads("view", "r1", "16"); got != 0 {
		t.Fatalf("new PR read %d times on its own, want it from the list", got)
	}
}
