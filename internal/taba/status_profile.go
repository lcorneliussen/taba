package taba

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// A StatusProfile records where one status run spends its time: wall time
// per phase, forge calls by kind and client, what the shared forge budget
// admitted or refused, and time spent waiting for admission or a cache lock.
// It holds counts and durations only. Phase, kind and client names come from
// fixed lists; no argument, branch, repository, URL, path or credential ever
// enters it.
//
// One collector belongs to one run and travels on its context
// (WithStatusProfile). Every method is safe for concurrent use and a no-op on
// a nil collector, so code paths without one pay nothing. Phases are opened by
// the run's own goroutine; forge calls and waits may be recorded from any.
type StatusProfile struct {
	mu      sync.Mutex
	now     func() time.Time
	started time.Time
	mark    time.Time
	stack   []*statusProfileSpan
	phases  [statusPhaseCount]time.Duration
	calls   map[statusProfileCallKey]*statusProfileCallStats
	active  map[*statusProfileActiveCall]struct{}
	budget  StatusProfileBudget
	waits   statusProfileWaits
	reader  StatusProfileReader
	// stopped is the phase open when the run's context ended, once it has.
	stopped *statusPhase
}

type statusPhase int

// Phases, in report order. statusPhaseOther is time with no phase open.
const (
	statusPhaseFetch statusPhase = iota
	statusPhaseGit
	statusPhaseForge
	statusPhaseBuilds
	statusPhaseServices
	statusPhasePublish
	statusPhaseOther
	statusPhaseCount
)

var statusPhaseNames = [statusPhaseCount]string{"fetch", "git", "forge", "builds", "services", "publish", "other"}

// Forge call kinds. A call made without one of these on its context is
// counted as "other".
const (
	statusCallPR       = "pr"
	statusCallActivity = "activity"
	statusCallBranch   = "branch"
	statusCallOpenPRs  = "open-prs"
	statusCallChecks   = "checks"
	statusCallBuild    = "build"
	statusCallAuth     = "auth"
	statusCallOther    = "other"
)

// Forge clients. A child process is named by its executable's base name
// when that is a known client.
const (
	statusClientGH    = "gh"
	statusClientTWG   = "twg"
	statusClientBB    = "bb"
	statusClientREST  = "rest"
	statusClientOther = "other"
)

var statusProfileKinds = map[string]bool{statusCallPR: true, statusCallActivity: true, statusCallBranch: true,
	statusCallOpenPRs: true, statusCallChecks: true, statusCallBuild: true, statusCallAuth: true}

type statusProfileCallKey struct{ kind, client string }

type statusProfileCallStats struct {
	count, failed int
	total, max    time.Duration
}

type statusProfileActiveCall struct {
	key     statusProfileCallKey
	started time.Time
}

type statusProfileSpan struct {
	phase statusPhase
	ended bool
}

type statusProfileWaits struct {
	admissions, locks, readers int
	admission, lock, reader    time.Duration
}

// StatusProfileReport is the JSON form of a profile. Outcome is "complete"
// for a run that finished; "canceled", "timed_out" or "failed" mark a partial
// profile, taken when the run stopped early. ActivePhase names the phase that
// was open when the run's context was cancelled or, for a library caller that
// gives it one, reached its deadline; for a report taken while the run is
// still unwinding, it is the phase open now. Calls still running when a
// partial profile is taken count with their time so far and are also counted
// in InFlight.
type StatusProfileReport struct {
	Schema      int                  `json:"schema"`
	Outcome     string               `json:"outcome"`
	ActivePhase string               `json:"active_phase,omitempty"`
	WallMS      int64                `json:"wall_ms"`
	Phases      StatusProfilePhases  `json:"phases"`
	ForgeCalls  []StatusProfileCalls `json:"forge_calls"`
	Budget      StatusProfileBudget  `json:"budget"`
	Waits       StatusProfileWaits   `json:"waits"`
	Reader      *StatusProfileReader `json:"reader,omitempty"`
}

// StatusProfileReader is what the run asked of its forge accounts' scheduled
// readers, present when it asked anything. Scheduled reads were answered by a
// reader without a call of this run's own; Queued ones were left queued when
// the run stopped waiting; Led are reads this run made, as the reader, for
// other panes. WaitMS is time spent waiting for another pane's reader.
type StatusProfileReader struct {
	Scheduled int   `json:"scheduled"`
	Queued    int   `json:"queued"`
	Led       int   `json:"led"`
	Waits     int   `json:"waits"`
	WaitMS    int64 `json:"wait_ms"`
}

// StatusProfilePhases is the wall time of each phase, in milliseconds. A
// nested phase pauses the one around it, so the phases add up to the run's
// wall time.
type StatusProfilePhases struct {
	FetchMS    int64 `json:"fetch_ms"`
	GitMS      int64 `json:"git_ms"`
	ForgeMS    int64 `json:"forge_ms"`
	BuildsMS   int64 `json:"builds_ms"`
	ServicesMS int64 `json:"services_ms"`
	PublishMS  int64 `json:"publish_ms"`
	OtherMS    int64 `json:"other_ms"`
}

// StatusProfileCalls groups the forge calls of one kind made with one client.
type StatusProfileCalls struct {
	Kind     string `json:"kind"`
	Client   string `json:"client"`
	Count    int    `json:"count"`
	Failed   int    `json:"failed"`
	InFlight int    `json:"in_flight,omitempty"`
	TotalMS  int64  `json:"total_ms"`
	MaxMS    int64  `json:"max_ms"`
}

// StatusProfileBudget counts the shared forge budget's decisions. Admitted
// calls took a token; Deferred were refused because the budget was spent (or
// could not be accounted); Skipped were refused because the forge was cooling
// down after a rate limit; RateLimited calls were answered with one. Cached
// reads were served from a current shared observation without a call.
type StatusProfileBudget struct {
	Admitted    int `json:"admitted"`
	Deferred    int `json:"deferred"`
	Skipped     int `json:"skipped"`
	RateLimited int `json:"rate_limited"`
	Cached      int `json:"cached"`
}

// StatusProfileWaits is time spent waiting: for the forge budget to refill
// before a settling read was admitted (an explicit refresh never waits), and
// for a contended cache lock.
type StatusProfileWaits struct {
	Admissions  int   `json:"admissions"`
	AdmissionMS int64 `json:"admission_ms"`
	Locks       int   `json:"locks"`
	LockMS      int64 `json:"lock_ms"`
}

// NewStatusProfile starts a profile now.
func NewStatusProfile() *StatusProfile { return newStatusProfileAt(time.Now) }

func newStatusProfileAt(now func() time.Time) *StatusProfile {
	start := now()
	return &StatusProfile{now: now, started: start, mark: start,
		calls: map[statusProfileCallKey]*statusProfileCallStats{}, active: map[*statusProfileActiveCall]struct{}{}}
}

type statusProfileKey struct{}
type statusProfileKindKey struct{}

// WithStatusProfile attaches p to ctx; status reads under ctx record into it.
// When ctx ends, p notes the phase open then: the run unwinds through its
// remaining phases afterwards, and a partial report names where it stopped.
func WithStatusProfile(ctx context.Context, p *StatusProfile) context.Context {
	if p == nil {
		return ctx
	}
	context.AfterFunc(ctx, p.markStopped)
	return context.WithValue(ctx, statusProfileKey{}, p)
}

func (p *StatusProfile) markStopped() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped == nil {
		phase := p.currentLocked()
		p.stopped = &phase
	}
}

func statusProfileFrom(ctx context.Context) *StatusProfile {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(statusProfileKey{}).(*StatusProfile)
	return p
}

// statusProfileKind labels the forge calls made under the returned context.
// Without a profile it returns ctx unchanged.
func statusProfileKind(ctx context.Context, kind string) context.Context {
	if statusProfileFrom(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, statusProfileKindKey{}, kind)
}

// statusProfilePhase opens phase on ctx's profile; the returned function
// closes it and may be called more than once.
func statusProfilePhase(ctx context.Context, phase statusPhase) func() {
	return statusProfileFrom(ctx).begin(phase)
}

// statusProfileForgeCall starts one forge call by client (an executable name
// or statusClientREST); the returned function ends it with the call's error.
func statusProfileForgeCall(ctx context.Context, client string) func(error) {
	p := statusProfileFrom(ctx)
	if p == nil {
		return func(error) {}
	}
	kind, _ := ctx.Value(statusProfileKindKey{}).(string)
	return p.call(statusProfileCallKey{kind: statusProfileKindName(kind), client: statusProfileClientName(client)})
}

func statusProfileKindName(kind string) string {
	if statusProfileKinds[kind] {
		return kind
	}
	return statusCallOther
}

// statusProfileClientName keeps only a known client's name: never a path.
func statusProfileClientName(client string) string {
	switch name := strings.TrimSuffix(filepath.Base(client), ".exe"); name {
	case statusClientGH, statusClientTWG, statusClientBB, statusClientREST:
		return name
	}
	return statusClientOther
}

func (p *StatusProfile) begin(phase statusPhase) func() {
	if p == nil || phase < 0 || phase >= statusPhaseOther {
		return func() {}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.advanceLocked()
	span := &statusProfileSpan{phase: phase}
	p.stack = append(p.stack, span)
	return func() { p.end(span) }
}

func (p *StatusProfile) end(span *statusProfileSpan) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if span.ended {
		return
	}
	span.ended = true
	p.advanceLocked()
	for i := len(p.stack) - 1; i >= 0; i-- {
		if p.stack[i] == span {
			p.stack = append(p.stack[:i], p.stack[i+1:]...)
			break
		}
	}
}

// advanceLocked gives the time since the last mark to the innermost open
// phase, or to other.
func (p *StatusProfile) advanceLocked() {
	now := p.now()
	p.phases[p.currentLocked()] += now.Sub(p.mark)
	p.mark = now
}

func (p *StatusProfile) currentLocked() statusPhase {
	if len(p.stack) == 0 {
		return statusPhaseOther
	}
	return p.stack[len(p.stack)-1].phase
}

func (p *StatusProfile) call(key statusProfileCallKey) func(error) {
	p.mu.Lock()
	active := &statusProfileActiveCall{key: key, started: p.now()}
	p.active[active] = struct{}{}
	p.mu.Unlock()
	var once sync.Once
	return func(err error) {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			delete(p.active, active)
			stats := p.statsLocked(key)
			stats.add(p.now().Sub(active.started))
			if err != nil {
				stats.failed++
			}
		})
	}
}

func (p *StatusProfile) statsLocked(key statusProfileCallKey) *statusProfileCallStats {
	stats := p.calls[key]
	if stats == nil {
		stats = &statusProfileCallStats{}
		p.calls[key] = stats
	}
	return stats
}

func (s *statusProfileCallStats) add(d time.Duration) {
	s.count++
	s.total += d
	if d > s.max {
		s.max = d
	}
}

// admission records one decision of the shared forge budget: nil admits, a
// spent budget defers, a cooling forge skips. A canceled run records nothing.
func (p *StatusProfile) admission(err error) {
	if p == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case err == nil:
		p.budget.Admitted++
	case errors.Is(err, errForgeCooling):
		p.budget.Skipped++
	default:
		p.budget.Deferred++
	}
}

func (p *StatusProfile) rateLimited() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.budget.RateLimited++
	p.mu.Unlock()
}

func (p *StatusProfile) cached() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.budget.Cached++
	p.mu.Unlock()
}

// scheduled counts a read a scheduled reader answered for this run.
func (p *StatusProfile) scheduled() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.reader.Scheduled++
	p.mu.Unlock()
}

// queued counts a read left queued for a later reader.
func (p *StatusProfile) queued() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.reader.Queued++
	p.mu.Unlock()
}

// led counts a read this run made as the reader for another pane.
func (p *StatusProfile) led() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.reader.Led++
	p.mu.Unlock()
}

func (p *StatusProfile) waitedReader(d time.Duration) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.waits.readers++
	p.waits.reader += d
	p.mu.Unlock()
}

func (p *StatusProfile) waitedAdmission(d time.Duration) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.waits.admissions++
	p.waits.admission += d
	p.mu.Unlock()
}

func (p *StatusProfile) waitedLock(d time.Duration) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.waits.locks++
	p.waits.lock += d
	p.mu.Unlock()
}

// Report is the profile so far, for a run that ended with err (nil for one
// that completed). It does not stop the profile: a partial report can be
// taken while the run is still unwinding, and a later one includes more.
func (p *StatusProfile) Report(err error) StatusProfileReport {
	report := StatusProfileReport{Schema: 1, Outcome: statusProfileOutcome(err), ForgeCalls: []StatusProfileCalls{}}
	if p == nil {
		return report
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	phases := p.phases
	current := p.currentLocked()
	phases[current] += now.Sub(p.mark)
	if report.Outcome != "complete" {
		active := current
		if p.stopped != nil {
			active = *p.stopped
		}
		if active != statusPhaseOther {
			report.ActivePhase = statusPhaseNames[active]
		}
	}
	report.WallMS = statusProfileMS(now.Sub(p.started))
	report.Phases = StatusProfilePhases{FetchMS: statusProfileMS(phases[statusPhaseFetch]), GitMS: statusProfileMS(phases[statusPhaseGit]),
		ForgeMS: statusProfileMS(phases[statusPhaseForge]), BuildsMS: statusProfileMS(phases[statusPhaseBuilds]),
		ServicesMS: statusProfileMS(phases[statusPhaseServices]), PublishMS: statusProfileMS(phases[statusPhasePublish]),
		OtherMS: statusProfileMS(phases[statusPhaseOther])}
	groups := map[statusProfileCallKey]*StatusProfileCalls{}
	group := func(key statusProfileCallKey) *StatusProfileCalls {
		if groups[key] == nil {
			groups[key] = &StatusProfileCalls{Kind: key.kind, Client: key.client}
		}
		return groups[key]
	}
	totals := map[statusProfileCallKey]*statusProfileCallStats{}
	for key, stats := range p.calls {
		copy := *stats
		totals[key] = &copy
		group(key).Failed = stats.failed
	}
	for active := range p.active {
		if totals[active.key] == nil {
			totals[active.key] = &statusProfileCallStats{}
		}
		totals[active.key].add(now.Sub(active.started))
		group(active.key).InFlight++
	}
	for key, stats := range totals {
		g := group(key)
		g.Count, g.TotalMS, g.MaxMS = stats.count, statusProfileMS(stats.total), statusProfileMS(stats.max)
		report.ForgeCalls = append(report.ForgeCalls, *g)
	}
	sort.Slice(report.ForgeCalls, func(i, j int) bool {
		a, b := report.ForgeCalls[i], report.ForgeCalls[j]
		if a.TotalMS != b.TotalMS {
			return a.TotalMS > b.TotalMS
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Client < b.Client
	})
	report.Budget = p.budget
	if reader := p.reader; reader != (StatusProfileReader{}) || p.waits.readers > 0 {
		reader.Waits, reader.WaitMS = p.waits.readers, statusProfileMS(p.waits.reader)
		report.Reader = &reader
	}
	report.Waits = StatusProfileWaits{Admissions: p.waits.admissions, AdmissionMS: statusProfileMS(p.waits.admission),
		Locks: p.waits.locks, LockMS: statusProfileMS(p.waits.lock)}
	return report
}

func statusProfileOutcome(err error) string {
	switch {
	case err == nil:
		return "complete"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed_out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "failed"
}

func statusProfileMS(d time.Duration) int64 {
	if d < 0 {
		return 0
	}
	return d.Milliseconds()
}

// Table renders the report for a terminal: a summary line, then every phase
// with its time, the forge calls and the budget and wait counters.
func (r StatusProfileReport) Table() string {
	var b strings.Builder
	fmt.Fprintf(&b, "status profile: %s in %s", strings.ReplaceAll(r.Outcome, "_", " "), statusProfileSeconds(r.WallMS))
	if r.ActivePhase != "" {
		fmt.Fprintf(&b, " (stopped during %s)", r.ActivePhase)
	}
	b.WriteString("\n\n")
	phases := []struct {
		name string
		ms   int64
	}{{"fetch", r.Phases.FetchMS}, {"git", r.Phases.GitMS}, {"forge", r.Phases.ForgeMS}, {"builds", r.Phases.BuildsMS},
		{"services", r.Phases.ServicesMS}, {"publish", r.Phases.PublishMS}, {"other", r.Phases.OtherMS}}
	b.WriteString("PHASE     TIME\n")
	for _, phase := range phases {
		fmt.Fprintf(&b, "%-9s %s\n", phase.name, statusProfileSeconds(phase.ms))
	}
	b.WriteString("\n")
	if len(r.ForgeCalls) == 0 {
		b.WriteString("forge calls: none\n")
	} else {
		b.WriteString("FORGE CALLS  CLIENT  COUNT  FAILED  TOTAL     MAX\n")
		for _, calls := range r.ForgeCalls {
			count := fmt.Sprint(calls.Count)
			if calls.InFlight > 0 {
				count += fmt.Sprintf(" (%d running)", calls.InFlight)
			}
			fmt.Fprintf(&b, "%-12s %-7s %-6s %-7d %-9s %s\n", calls.Kind, calls.Client, count, calls.Failed,
				statusProfileSeconds(calls.TotalMS), statusProfileSeconds(calls.MaxMS))
		}
	}
	fmt.Fprintf(&b, "\nbudget: %d admitted, %d deferred, %d skipped (cooling), %d rate limited, %d cached\n",
		r.Budget.Admitted, r.Budget.Deferred, r.Budget.Skipped, r.Budget.RateLimited, r.Budget.Cached)
	fmt.Fprintf(&b, "waits: admission %s (%d), lock %s (%d)\n",
		statusProfileSeconds(r.Waits.AdmissionMS), r.Waits.Admissions, statusProfileSeconds(r.Waits.LockMS), r.Waits.Locks)
	if r.Reader != nil {
		fmt.Fprintf(&b, "reader: %d answered by the shared reader, %d left queued, %d read for other panes, waited %s (%d)\n",
			r.Reader.Scheduled, r.Reader.Queued, r.Reader.Led, statusProfileSeconds(r.Reader.WaitMS), r.Reader.Waits)
	}
	if line, _ := StatusForgeUsageLine(StatusForgeUsages(), time.Now()); line != "" {
		fmt.Fprintf(&b, "machine, last hour: %s\n", line)
	}
	return b.String()
}

func statusProfileSeconds(ms int64) string {
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}
