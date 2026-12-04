package taba

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// statusProfileClock is a manual clock for deterministic phase timings.
type statusProfileClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *statusProfileClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *statusProfileClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestStatusProfile() (*StatusProfile, *statusProfileClock) {
	clock := &statusProfileClock{now: time.Unix(1_700_000_000, 0)}
	return newStatusProfileAt(clock.Now), clock
}

func TestStatusProfilePhasesAreExclusiveAndAddUpToWallTime(t *testing.T) {
	p, clock := newTestStatusProfile()
	ctx := WithStatusProfile(context.Background(), p)
	clock.Advance(5 * time.Millisecond) // before any phase: other
	endFetch := statusProfilePhase(ctx, statusPhaseFetch)
	clock.Advance(100 * time.Millisecond)
	endFetch()
	endGit := statusProfilePhase(ctx, statusPhaseGit)
	clock.Advance(30 * time.Millisecond)
	endServices := statusProfilePhase(ctx, statusPhaseServices) // nested: pauses git
	clock.Advance(20 * time.Millisecond)
	endServices()
	clock.Advance(10 * time.Millisecond)
	endGit()
	endGit() // a second end is ignored
	endForge := statusProfilePhase(ctx, statusPhaseForge)
	clock.Advance(400 * time.Millisecond)
	endForge()
	endBuilds := statusProfilePhase(ctx, statusPhaseBuilds)
	clock.Advance(50 * time.Millisecond)
	endBuilds()
	endPublish := statusProfilePhase(ctx, statusPhasePublish)
	clock.Advance(7 * time.Millisecond)
	endPublish()
	clock.Advance(3 * time.Millisecond)

	report := p.Report(nil)
	want := StatusProfilePhases{FetchMS: 100, GitMS: 40, ForgeMS: 400, BuildsMS: 50, ServicesMS: 20, PublishMS: 7, OtherMS: 8}
	if report.Phases != want {
		t.Fatalf("phases = %+v, want %+v", report.Phases, want)
	}
	sum := want.FetchMS + want.GitMS + want.ForgeMS + want.BuildsMS + want.ServicesMS + want.PublishMS + want.OtherMS
	if report.WallMS != sum || report.Outcome != "complete" || report.ActivePhase != "" || report.Schema != 1 {
		t.Fatalf("report = %+v, want wall %d", report, sum)
	}
}

func TestStatusProfileGroupsForgeCallsByKindAndClient(t *testing.T) {
	p, clock := newTestStatusProfile()
	ctx := WithStatusProfile(context.Background(), p)
	call := func(kind, client string, d time.Duration, err error) {
		done := statusProfileForgeCall(statusProfileKind(ctx, kind), client)
		clock.Advance(d)
		done(err)
	}
	call(statusCallPR, "twg", 7*time.Second, nil)
	call(statusCallPR, "/opt/tools/bin/twg", 2*time.Second, errors.New("timed out"))
	call(statusCallPR, "gh", 1*time.Second, nil)
	call(statusCallOpenPRs, statusClientREST, 500*time.Millisecond, nil)
	call("not-a-kind", "/usr/local/bin/some-wrapper", 250*time.Millisecond, nil)
	done := statusProfileForgeCall(ctx, "gh") // no kind on the context
	clock.Advance(100 * time.Millisecond)
	done(nil)
	done(nil) // a second end is ignored

	got := p.Report(nil).ForgeCalls
	want := []StatusProfileCalls{
		{Kind: "pr", Client: "twg", Count: 2, Failed: 1, TotalMS: 9000, MaxMS: 7000},
		{Kind: "pr", Client: "gh", Count: 1, TotalMS: 1000, MaxMS: 1000},
		{Kind: "open-prs", Client: "rest", Count: 1, TotalMS: 500, MaxMS: 500},
		{Kind: "other", Client: "other", Count: 1, TotalMS: 250, MaxMS: 250},
		{Kind: "other", Client: "gh", Count: 1, TotalMS: 100, MaxMS: 100},
	}
	if len(got) != len(want) {
		t.Fatalf("forge calls = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("forge call %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestStatusProfileCountsBudgetDecisionsAndWaits(t *testing.T) {
	p, _ := newTestStatusProfile()
	p.admission(nil)
	p.admission(nil)
	p.admission(&statusAdmissionError{cause: errForgeBudget})
	p.admission(errors.New("forge cache lock")) // unaccountable: nothing admitted
	p.admission(&statusAdmissionError{cause: errForgeCooling})
	p.admission(context.Canceled)
	p.admission(fmt.Errorf("wrapped: %w", context.DeadlineExceeded))
	p.rateLimited()
	p.cached()
	p.cached()
	p.waitedAdmission(1500 * time.Millisecond)
	p.waitedLock(20 * time.Millisecond)
	p.waitedLock(5 * time.Millisecond)

	report := p.Report(nil)
	if want := (StatusProfileBudget{Admitted: 2, Deferred: 2, Skipped: 1, RateLimited: 1, Cached: 2}); report.Budget != want {
		t.Fatalf("budget = %+v, want %+v", report.Budget, want)
	}
	if want := (StatusProfileWaits{Admissions: 1, AdmissionMS: 1500, Locks: 2, LockMS: 25}); report.Waits != want {
		t.Fatalf("waits = %+v, want %+v", report.Waits, want)
	}
}

func TestStatusProfilePartialReportOnCancellation(t *testing.T) {
	p, clock := newTestStatusProfile()
	ctx, cancel := context.WithCancel(context.Background())
	ctx = WithStatusProfile(ctx, p)
	endFetch := statusProfilePhase(ctx, statusPhaseFetch)
	clock.Advance(time.Second)
	endFetch()
	endForge := statusProfilePhase(ctx, statusPhaseForge)
	finished := statusProfileForgeCall(statusProfileKind(ctx, statusCallPR), "twg")
	clock.Advance(4 * time.Second)
	finished(nil)
	running := statusProfileForgeCall(statusProfileKind(ctx, statusCallPR), "twg")
	clock.Advance(6 * time.Second)

	// Taken while the run is still in the forge phase, as a signal handler does.
	partial := p.Report(context.Canceled)
	if partial.Outcome != "canceled" || partial.ActivePhase != "forge" || partial.WallMS != 11000 || partial.Phases.ForgeMS != 10000 {
		t.Fatalf("partial = %+v", partial)
	}
	if want := (StatusProfileCalls{Kind: "pr", Client: "twg", Count: 2, InFlight: 1, TotalMS: 10000, MaxMS: 6000}); len(partial.ForgeCalls) != 1 || partial.ForgeCalls[0] != want {
		t.Fatalf("partial forge calls = %+v, want %+v", partial.ForgeCalls, want)
	}

	// The run unwinds after its context ends; the report still names where
	// it stopped.
	cancel()
	waitForStatusProfileStop(t, p)
	clock.Advance(time.Second)
	running(context.Canceled)
	endForge()
	clock.Advance(500 * time.Millisecond)
	final := p.Report(context.Canceled)
	if final.ActivePhase != "forge" || final.ForgeCalls[0].InFlight != 0 || final.ForgeCalls[0].Failed != 1 || final.WallMS != 12500 {
		t.Fatalf("final partial = %+v", final)
	}
	if timedOut := p.Report(fmt.Errorf("gh: %w", context.DeadlineExceeded)); timedOut.Outcome != "timed_out" {
		t.Fatalf("deadline outcome = %q", timedOut.Outcome)
	}
	if failed := p.Report(errors.New("cannot read status worktree inventory")); failed.Outcome != "failed" {
		t.Fatalf("failure outcome = %q", failed.Outcome)
	}
}

func waitForStatusProfileStop(t *testing.T, p *StatusProfile) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		stopped := p.stopped != nil
		p.mu.Unlock()
		if stopped {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the profile did not note where its run stopped")
}

func TestStatusProfileIsANoOpWithoutACollector(t *testing.T) {
	ctx := context.Background()
	if statusProfileKind(ctx, statusCallPR) != ctx {
		t.Fatal("a kind label was attached without a profile")
	}
	statusProfilePhase(ctx, statusPhaseGit)()
	statusProfileForgeCall(ctx, "gh")(nil)
	var p *StatusProfile
	p.admission(nil)
	p.cached()
	p.rateLimited()
	p.waitedLock(time.Second)
	p.waitedAdmission(time.Second)
	if report := p.Report(nil); report.Outcome != "complete" || report.ForgeCalls == nil {
		t.Fatalf("nil profile report = %+v", report)
	}
	if WithStatusProfile(ctx, nil) != ctx {
		t.Fatal("a nil profile changed the context")
	}
}

func TestStatusProfileIsSafeForConcurrentCalls(t *testing.T) {
	p := NewStatusProfile()
	ctx := WithStatusProfile(context.Background(), p)
	end := statusProfilePhase(ctx, statusPhaseBuilds)
	var workers sync.WaitGroup
	for i := 0; i < 16; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := 0; j < 50; j++ {
				statusProfileForgeCall(statusProfileKind(ctx, statusCallBuild), "gh")(nil)
				p.admission(nil)
				p.cached()
				_ = p.Report(nil)
			}
		}()
	}
	workers.Wait()
	end()
	report := p.Report(nil)
	if len(report.ForgeCalls) != 1 || report.ForgeCalls[0].Count != 800 || report.Budget.Admitted != 800 || report.Budget.Cached != 800 {
		t.Fatalf("report = %+v", report)
	}
}

// The profile keeps no argument of the calls it times: not the repository,
// branch, PR number, URL, path or credential. Only fixed names and numbers
// reach its JSON and its table.
func TestStatusProfileCarriesNoArgumentsBranchesOrSecrets(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	secrets := []string{"example-org/secret-widget", "feature/private-branch", "4242", "synthetic-token-value",
		"api.example.test", "fake-bin", "--head", "--repo"}
	bin := filepath.Join(t.TempDir(), "fake-bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho '{\"number\":4242}'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"values":[]}`))
	}))
	defer server.Close()

	p := NewStatusProfile()
	ctx := WithStatusProfile(context.Background(), p)
	if _, err := statusJSONContext(statusProfileKind(ctx, statusCallBranch), "gh", "pr", "list", "--repo", "example-org/secret-widget",
		"--head", "feature/private-branch", "--json", "number"); err != nil {
		t.Fatal(err)
	}
	if _, err := statusJSONContext(statusProfileKind(ctx, statusCallPR), filepath.Join(bin, "gh"), "pr", "view", "4242"); err != nil {
		t.Fatal(err)
	}
	if _, err := statusBBGETContext(statusProfileKind(ctx, statusCallOpenPRs), StatusRefreshBackground,
		server.URL+"/repositories/example-org/secret-widget/pullrequests?q=feature/private-branch", "synthetic-user", "synthetic-token-value"); err != nil {
		t.Fatal(err)
	}
	report := p.Report(nil)
	if len(report.ForgeCalls) != 3 {
		t.Fatalf("forge calls = %+v", report.ForgeCalls)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{string(encoded), report.Table()} {
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Fatalf("profile carries %q:\n%s", secret, text)
			}
		}
	}
}

func TestStatusProfileRecordsTheSharedBudgetAndForegroundWait(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "60")
	p := NewStatusProfile()
	ctx := WithStatusProfile(context.Background(), p)
	fetch := func() ([]byte, error) { return []byte(`{"ok":true}`), nil }
	if _, err := statusSingleFlightContext(ctx, "probe", "bitbucket.org", "example/widget", "one", fetch); err != nil {
		t.Fatal(err)
	}
	// The same record again is current in the shared cache: no call.
	if _, err := statusSingleFlightContext(ctx, "probe", "bitbucket.org", "example/widget", "one", fetch); err != nil {
		t.Fatal(err)
	}
	// Another record finds the budget spent.
	if _, err := statusSingleFlightContext(ctx, "probe", "bitbucket.org", "example/widget", "two", fetch); !errors.Is(err, errForgeBudget) {
		t.Fatalf("second record = %v", err)
	}
	statusForgeCool("github.com", time.Minute)
	if _, err := statusSingleFlightContext(ctx, "probe", "github.com", "example/widget", "three", fetch); !errors.Is(err, errForgeCooling) {
		t.Fatalf("cooling forge = %v", err)
	}
	if want := (StatusProfileBudget{Admitted: 1, Deferred: 1, Skipped: 1, Cached: 1}); p.Report(nil).Budget != want {
		t.Fatalf("budget = %+v, want %+v", p.Report(nil).Budget, want)
	}

	// An explicit refresh waits for the next refill and counts that wait.
	t.Setenv("TABA_FORGE_MIN_INTERVAL", "") // set and empty: the default allowance
	waiting := NewStatusProfile()
	ctx = WithStatusProfile(context.Background(), waiting)
	path := statusForgeStatePath("budget", "bitbucket.org")
	if err := os.WriteFile(path, []byte(fmt.Sprintf("0 %d\n", time.Now().Add(-statusBitbucketEvery+100*time.Millisecond).UnixNano())), 0600); err != nil {
		t.Fatal(err)
	}
	if err := statusTakeForegroundToken(ctx, "bitbucket.org"); err != nil {
		t.Fatal(err)
	}
	report := waiting.Report(nil)
	if report.Budget.Admitted != 1 || report.Budget.Deferred != 0 || report.Waits.Admissions != 1 || report.Waits.AdmissionMS < 50 {
		t.Fatalf("foreground report = %+v", report)
	}
}

func TestStatusProfileRecordsLockWaits(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	p := NewStatusProfile()
	ctx := WithStatusProfile(context.Background(), p)
	path := statusForgeStatePath("budget", "github.com")
	unlock, err := statusLockCacheContext(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if report := p.Report(nil); report.Waits.Locks != 0 {
		t.Fatalf("an uncontended lock counted as a wait: %+v", report.Waits)
	}
	acquired := make(chan error, 1)
	go func() {
		second, err := statusLockCacheContext(ctx, path)
		if err == nil {
			second()
		}
		acquired <- err
	}()
	time.Sleep(120 * time.Millisecond)
	unlock()
	if err := <-acquired; err != nil {
		t.Fatal(err)
	}
	if report := p.Report(nil); report.Waits.Locks != 1 || report.Waits.LockMS < 50 {
		t.Fatalf("lock waits = %+v", report.Waits)
	}
}

func TestStatusProfileTable(t *testing.T) {
	report := StatusProfileReport{Schema: 1, Outcome: "timed_out", ActivePhase: "forge", WallMS: 58000,
		Phases:     StatusProfilePhases{FetchMS: 1200, GitMS: 6000, ForgeMS: 49000, ServicesMS: 1800},
		ForgeCalls: []StatusProfileCalls{{Kind: "pr", Client: "twg", Count: 23, Failed: 1, InFlight: 1, TotalMS: 49000, MaxMS: 7000}},
		Budget:     StatusProfileBudget{Admitted: 23, Deferred: 2, Cached: 4},
		Waits:      StatusProfileWaits{Admissions: 1, AdmissionMS: 1500, Locks: 3, LockMS: 40}}
	table := report.Table()
	for _, line := range []string{
		"status profile: timed out in 58.0s (stopped during forge)\n",
		"forge     49.0s\n",
		"builds    0.0s\n",
		"FORGE CALLS  CLIENT  COUNT  FAILED  TOTAL     MAX\n",
		"pr           twg     23 (1 running) 1       49.0s     7.0s\n",
		"budget: 23 admitted, 2 deferred, 0 skipped (cooling), 0 rate limited, 4 cached\n",
		"waits: admission 1.5s (1), lock 0.0s (3)\n",
	} {
		if !strings.Contains(table, line) {
			t.Fatalf("table lacks %q:\n%s", line, table)
		}
	}
	if empty := (StatusProfileReport{Outcome: "complete"}).Table(); !strings.Contains(empty, "forge calls: none\n") {
		t.Fatalf("empty table:\n%s", empty)
	}
}

func TestStatusProfileOfACollectionRun(t *testing.T) {
	c := newWorkspaceFixture(t)
	p := NewStatusProfile()
	run := c.WithStatusContext(WithStatusProfile(context.Background(), p))
	if _, report, err := run.StatusLiveSnapshotWithFetchAge(false, false, 0); err != nil || report.Attempted != 1 {
		t.Fatalf("status run: %+v %v", report, err)
	}
	profile := p.Report(nil)
	if profile.Outcome != "complete" || profile.ActivePhase != "" || profile.Phases.FetchMS <= 0 || profile.Phases.GitMS <= 0 {
		t.Fatalf("profile = %+v", profile)
	}
	phases := profile.Phases
	if sum := phases.FetchMS + phases.GitMS + phases.ForgeMS + phases.BuildsMS + phases.ServicesMS + phases.PublishMS + phases.OtherMS; sum > profile.WallMS || profile.WallMS-sum > 7 {
		t.Fatalf("phases add up to %d of %d ms: %+v", sum, profile.WallMS, phases)
	}
	// The profile belongs to the run's output, never to the saved snapshot.
	saved, err := os.ReadFile(filepath.Join(c.Collection, ".wtc-status.json")) // taba:allow-wtc: the snapshot file keeps its released name
	if err != nil || strings.Contains(string(saved), "profile") {
		t.Fatalf("saved snapshot: %v\n%s", err, saved)
	}
}

func TestStatusProfileOfACanceledCollectionRun(t *testing.T) {
	c := newWorkspaceFixture(t)
	p := NewStatusProfile()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := c.WithStatusContext(WithStatusProfile(ctx, p))
	// Cancel while the worktrees are read, as a signal would.
	run.StatusProgress = func(step string) {
		if strings.HasPrefix(step, "Reading worktrees") {
			cancel()
			waitForStatusProfileStop(t, p)
		}
	}
	_, _, err := run.StatusLiveSnapshotWithFetchAge(false, true, 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled run = %v", err)
	}
	profile := p.Report(err)
	if profile.Outcome != "canceled" || profile.ActivePhase != "git" || profile.Phases.ForgeMS != 0 {
		t.Fatalf("partial profile = %+v", profile)
	}
}

func TestStatusProfileOfAWorkspaceSweep(t *testing.T) {
	c := newWorkspaceFixture(t)
	if _, err := c.NewCollection(NewOptions{Slug: "other"}); err != nil {
		t.Fatal(err)
	}
	p := NewStatusProfile()
	run := c.WithStatusContext(WithStatusProfile(context.Background(), p))
	if _, _, err := run.StatusLiveSnapshot(true, true); err != nil {
		t.Fatal(err)
	}
	if profile := p.Report(nil); profile.Phases.GitMS <= 0 || profile.Phases.FetchMS != 0 {
		t.Fatalf("sweep profile = %+v", profile)
	}
}

// Every phase of a scoped run is entered, whether or not it finds work.
func TestStatusProfileEntersEveryPhaseOfACollectionRun(t *testing.T) {
	c := newWorkspaceFixture(t)
	p := NewStatusProfile()
	run := c.WithStatusContext(WithStatusProfile(context.Background(), p))
	if _, _, err := run.StatusLiveSnapshotWithFetchAge(false, false, 0); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for phase := statusPhaseFetch; phase < statusPhaseOther; phase++ {
		if p.phases[phase] <= 0 {
			t.Fatalf("phase %s was never entered: %v", statusPhaseNames[phase], p.phases)
		}
	}
}

// The real read functions label their calls, and each client is named.
func TestStatusProfileLabelsTheReadFunctionsAndClients(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	bin := t.TempDir()
	for _, name := range []string{"gh", "twg", "bb"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho '{}'\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := NewStatusProfile()
	ctx := WithStatusProfile(context.Background(), p)
	_, _ = statusFetchPRContext(ctx, PRRecord{Repo: "widget", Number: "7"}, "example/widget", "github.com")
	_, _ = statusFetchOpenListContext(ctx, StatusRefreshBackground, "github.com", "example/widget")
	_, _ = statusDiscoverGitHubBranchContext(ctx, "example/widget", "topic")
	_, _ = statusGHBuildContext(ctx, "example/widget", "main")
	_, _ = bitbucketReadRun(statusProfileKind(ctx, statusCallActivity), nil, "twg read", "twg", "bitbucket")
	_, _ = bitbucketReadRun(statusProfileKind(ctx, statusCallActivity), nil, "bb read", "bb", "pr", "view")
	got := map[string]int{}
	for _, calls := range p.Report(nil).ForgeCalls {
		got[calls.Kind+"/"+calls.Client] += calls.Count
	}
	for _, want := range []string{"pr/gh", "open-prs/gh", "branch/gh", "build/gh", "activity/twg", "activity/bb"} {
		if got[want] == 0 {
			t.Fatalf("no %s call recorded: %v", want, got)
		}
	}
}

func TestStatusProfileCountsARateLimitedRead(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	p := NewStatusProfile()
	ctx := WithStatusProfile(context.Background(), p)
	_, _, _, err := statusWithForgeAdmissionContext(ctx, StatusRefreshBackground, "github.com", nil, func() ([]byte, error) {
		return nil, errors.New("gh api: HTTP 429: You have exceeded a secondary rate limit. Retry-After: 30")
	})
	if err == nil {
		t.Fatal("a rate-limited read succeeded")
	}
	if budget := p.Report(nil).Budget; budget.Admitted != 1 || budget.RateLimited != 1 {
		t.Fatalf("budget = %+v", budget)
	}
}

func TestStatusProfileRecordsAContendedOperationGate(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	p := NewStatusProfile()
	ctx := statusAuthOperation(WithStatusProfile(context.Background(), p))
	path := filepath.Join(t.TempDir(), "entry")
	statusAuthMemoryPath(ctx, path)
	unlock, err := statusLockCacheContext(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if waits := p.Report(nil).Waits; waits.Locks != 0 {
		t.Fatalf("a free gate counted as a wait: %+v", waits)
	}
	acquired := make(chan error, 1)
	go func() {
		second, err := statusLockCacheContext(ctx, path)
		if err == nil {
			second()
		}
		acquired <- err
	}()
	time.Sleep(120 * time.Millisecond)
	unlock()
	if err := <-acquired; err != nil {
		t.Fatal(err)
	}
	if waits := p.Report(nil).Waits; waits.Locks != 1 || waits.LockMS < 50 {
		t.Fatalf("gate waits = %+v", waits)
	}
}

// A library caller's deadline stops the run like a cancellation does.
func TestStatusProfileNamesThePhaseADeadlineStopped(t *testing.T) {
	p := NewStatusProfile()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	ctx = WithStatusProfile(ctx, p)
	end := statusProfilePhase(ctx, statusPhaseBuilds)
	<-ctx.Done()
	waitForStatusProfileStop(t, p)
	end()
	if report := p.Report(ctx.Err()); report.Outcome != "timed_out" || report.ActivePhase != "builds" {
		t.Fatalf("report = %+v", report)
	}
}
