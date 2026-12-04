package openclaw

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// A StatusProfile records where one collection's gateway status spends its
// time: wall time per phase and forge calls by kind and client. It holds
// counts and durations only. Phase, kind and client names come from fixed
// lists; no argument, branch, repository, URL, path or credential enters it.
//
// Every method is safe for concurrent use and a no-op on a nil profile, so
// code paths without one pay nothing. Phases are opened by the status run's
// own goroutine; forge calls may be recorded from any.
type StatusProfile struct {
	mu      sync.Mutex
	now     func() time.Time
	started time.Time
	mark    time.Time
	stack   []*profileSpan
	phases  [profilePhaseCount]time.Duration
	calls   map[ProfileCallKey]*profileCallStats
}

// ProfilePhase is one phase of a gateway status run.
type ProfilePhase int

// Phases, in report order. Time with no phase open counts as other.
const (
	// ProfileFetch is refreshing the clones' base branches.
	ProfileFetch ProfilePhase = iota
	// ProfileGit is reading the checkouts, the harness and the workers.
	ProfileGit
	// ProfileForge is pull request reads.
	ProfileForge
	// ProfileServices is keeping the collection folder and reading its
	// services.
	ProfileServices
	profileOther
	profilePhaseCount
)

// Forge call kinds and clients a profile reports. Anything else is "other".
const (
	ProfileCallPR      = "pr"
	ProfileClientGH    = "gh"
	ProfileClientTWG   = "twg"
	ProfileClientBB    = "bb"
	ProfileClientREST  = "rest"
	ProfileClientOther = "other"
	profileCallOther   = "other"
)

// ProfileCallKey groups forge calls: one kind of read made with one client.
type ProfileCallKey struct{ Kind, Client string }

type profileCallStats struct {
	count, failed int
	total, max    time.Duration
}

type profileSpan struct {
	phase ProfilePhase
	ended bool
}

// ProfileReport is a profile's totals: the wall time since it started, the
// exclusive time of each phase (a nested phase pauses the one around it, so
// they add up to Wall) and the forge calls, the most expensive first.
type ProfileReport struct {
	Wall   time.Duration
	Phases [profilePhaseCount]time.Duration
	Calls  []ProfileCalls
}

// Phase is the exclusive time of phase.
func (r ProfileReport) Phase(phase ProfilePhase) time.Duration {
	if phase < 0 || phase >= profilePhaseCount {
		return 0
	}
	return r.Phases[phase]
}

// Other is the time no phase was open.
func (r ProfileReport) Other() time.Duration { return r.Phases[profileOther] }

// ProfileCalls is the forge calls of one kind made with one client.
type ProfileCalls struct {
	ProfileCallKey
	Count, Failed int
	Total, Max    time.Duration
}

// NewStatusProfile starts a profile now.
func NewStatusProfile() *StatusProfile { return NewStatusProfileAt(time.Now) }

// NewStatusProfileAt starts a profile on clock now, which a test can control.
func NewStatusProfileAt(now func() time.Time) *StatusProfile {
	start := now()
	return &StatusProfile{now: now, started: start, mark: start, calls: map[ProfileCallKey]*profileCallStats{}}
}

// Phase opens phase; the returned function closes it and may be called more
// than once.
func (p *StatusProfile) Phase(phase ProfilePhase) func() {
	if p == nil || phase < 0 || phase >= profileOther {
		return func() {}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.advanceLocked()
	span := &profileSpan{phase: phase}
	p.stack = append(p.stack, span)
	return func() { p.end(span) }
}

func (p *StatusProfile) end(span *profileSpan) {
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

func (p *StatusProfile) currentLocked() ProfilePhase {
	if len(p.stack) == 0 {
		return profileOther
	}
	return p.stack[len(p.stack)-1].phase
}

// ForgeCall starts one forge call of kind with client (an executable name or
// path, or ProfileClientREST); the returned function ends it, failed or not,
// and counts it once however often it is called. Only the kinds and clients
// listed above are kept; a path keeps its executable's name if that is one.
func (p *StatusProfile) ForgeCall(kind, client string) func(failed bool) {
	if p == nil {
		return func(bool) {}
	}
	key := ProfileCallKey{Kind: profileKindName(kind), Client: profileClientName(client)}
	p.mu.Lock()
	started := p.now()
	p.mu.Unlock()
	var once sync.Once
	return func(failed bool) {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			stats := p.calls[key]
			if stats == nil {
				stats = &profileCallStats{}
				p.calls[key] = stats
			}
			d := p.now().Sub(started)
			stats.count++
			stats.total += d
			stats.max = max(stats.max, d)
			if failed {
				stats.failed++
			}
		})
	}
}

func profileKindName(kind string) string {
	if kind == ProfileCallPR {
		return kind
	}
	return profileCallOther
}

func profileClientName(client string) string {
	switch name := strings.TrimSuffix(filepath.Base(client), ".exe"); name {
	case ProfileClientGH, ProfileClientTWG, ProfileClientBB, ProfileClientREST:
		return name
	}
	return ProfileClientOther
}

// Report is the profile so far. It does not stop the profile.
func (p *StatusProfile) Report() ProfileReport {
	var r ProfileReport
	if p == nil {
		return r
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	r.Wall = now.Sub(p.started)
	r.Phases = p.phases
	r.Phases[p.currentLocked()] += now.Sub(p.mark)
	for key, stats := range p.calls {
		r.Calls = append(r.Calls, ProfileCalls{ProfileCallKey: key, Count: stats.count, Failed: stats.failed, Total: stats.total, Max: stats.max})
	}
	sort.Slice(r.Calls, func(i, j int) bool {
		a, b := r.Calls[i], r.Calls[j]
		if a.Total != b.Total {
			return a.Total > b.Total
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Client < b.Client
	})
	return r
}
