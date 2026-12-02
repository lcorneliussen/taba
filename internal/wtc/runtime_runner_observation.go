package wtc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// runtimeRunnerObservationFile is generated collection state beside the
// runtime manifest. It holds only what Taba itself observed about the runner;
// it is never a dekit record and never grants task ownership.
const runtimeRunnerObservationFile = "taba-runner-observation.json"

// runtimeRunnerObservationLimit bounds a read of the observation file.
const runtimeRunnerObservationLimit = 4096

var (
	// runtimeDiscoveryGrace is how long a runner may report starting before
	// status calls its discovery record unavailable. A runner normally
	// publishes its record as it starts (immediately in local dekit 0.10
	// runs); a live runner that lost the record keeps reporting starting for
	// as long as it runs.
	runtimeDiscoveryGrace = time.Minute
	// runtimeObservationRefresh limits how often an unchanged running
	// observation rewrites the file.
	runtimeObservationRefresh = time.Minute
	runtimeObservationNow     = time.Now
)

// runtimeRunnerObservation is what Taba saw of a collection's runner. Times
// are Unix seconds.
type runtimeRunnerObservation struct {
	Schema int `json:"schema"`
	// StartingSince is when Taba first saw the current, unbroken run of
	// starting reports. Any other runner state ends the run. A starting
	// report carries no pid or start time, so a runner restarted outside
	// Taba with no Taba read in between continues the stored run: status
	// then reports discovery unavailable early, with the older time, until
	// the next running report ends the run.
	StartingSince int64 `json:"starting_since,omitempty"`
	// LastRunningAt is the time of a recorded running report, with the
	// runner's own pid and start time from it. An unchanged runner is
	// recorded at most once per runtimeObservationRefresh, so this can lag
	// the latest running report by up to that interval.
	LastRunningAt   int64 `json:"last_running_at,omitempty"`
	RunnerPID       int   `json:"runner_pid,omitempty"`
	RunnerStartedAt int64 `json:"runner_started_at,omitempty"`
}

// runtimeRunnerReport is the part of dekit's runner status that Taba reads.
type runtimeRunnerReport struct {
	Status    string `json:"status"`
	PID       int    `json:"pid"`
	StartedAt int64  `json:"started_at"`
}

// runtimeDiscovery is the publication view of a starting runner: whether the
// startup grace has run out, and the times that say so.
type runtimeDiscovery struct {
	Lost          bool
	StartingSince time.Time
	LastRunningAt time.Time
	RunnerPID     int
}

func runtimeRunnerObservationPath(root string) string {
	return filepath.Join(root, runtimeRunnerObservationFile)
}

// runtimeReadRunnerObservation reads the observation file. A missing,
// oversized, irregular or unreadable file is no observation.
func runtimeReadRunnerObservation(root string) runtimeRunnerObservation {
	path := runtimeRunnerObservationPath(root)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > runtimeRunnerObservationLimit {
		return runtimeRunnerObservation{}
	}
	data, err := os.ReadFile(path)
	var o runtimeRunnerObservation
	if err != nil || len(data) > runtimeRunnerObservationLimit || json.Unmarshal(data, &o) != nil || o.Schema != 1 {
		return runtimeRunnerObservation{}
	}
	return o
}

// runtimeObserveRunner folds one runner report into the observation and
// returns it. It writes the file only when it changes, and never when the
// manifest is a read-only view such as another collection in a sweep. The
// observation is advisory, but the grace is measured from the saved file: if
// writes keep failing, every read starts a new starting run and its tasks
// stay checking, as they did before the grace existed.
func runtimeObserveRunner(m *runtimeManifest, report runtimeRunnerReport) runtimeRunnerObservation {
	if m == nil || m.Root == "" {
		return runtimeRunnerObservation{}
	}
	now := runtimeObservationNow().Unix()
	before := runtimeReadRunnerObservation(m.Root)
	before.Schema = 1
	after := before
	switch report.Status {
	case "starting":
		if after.StartingSince == 0 {
			after.StartingSince = now
		}
	case "running":
		after.StartingSince = 0
		if report.PID != after.RunnerPID || report.StartedAt != after.RunnerStartedAt || now-after.LastRunningAt >= int64(runtimeObservationRefresh/time.Second) {
			after.LastRunningAt, after.RunnerPID, after.RunnerStartedAt = now, report.PID, report.StartedAt
		}
	default:
		// absent, stopped or anything else ends a starting run; the last
		// running facts stay as history.
		after.StartingSince = 0
	}
	if after == before || m.observeOnly {
		return after
	}
	path := runtimeRunnerObservationPath(m.Root)
	if runtimeSafeParents(m.Root, path) != nil {
		return after
	}
	if info, err := os.Lstat(m.Root); err != nil || !info.IsDir() {
		return after
	}
	if data, err := json.Marshal(after); err == nil {
		_ = runtimeWrite(path, append(data, '\n'))
	}
	return after
}

// runtimeDiscoveryOf says whether a starting runner has outlasted the
// startup grace.
func runtimeDiscoveryOf(o runtimeRunnerObservation) runtimeDiscovery {
	d := runtimeDiscovery{RunnerPID: o.RunnerPID}
	if o.StartingSince != 0 {
		d.StartingSince = time.Unix(o.StartingSince, 0).UTC()
		d.Lost = runtimeObservationNow().Sub(d.StartingSince) >= runtimeDiscoveryGrace
	}
	if o.LastRunningAt != 0 {
		d.LastRunningAt = time.Unix(o.LastRunningAt, 0).UTC()
	}
	return d
}

// runtimeDiscoveryReason is the evidence for a runner whose discovery record
// is unavailable. It states what is not known, and what status did not do.
func runtimeDiscoveryReason(d runtimeDiscovery) string {
	reason := fmt.Sprintf("runner discovery record unavailable: the runner has reported starting since %s, longer than the %s startup grace", d.StartingSince.Format(time.RFC3339), runtimeDiscoveryGrace)
	if !d.LastRunningAt.IsZero() {
		reason += "; last observed running at " + d.LastRunningAt.Format(time.RFC3339)
		if d.RunnerPID > 0 {
			reason += fmt.Sprintf(" (runner pid %d)", d.RunnerPID)
		}
	} else {
		reason += "; never observed running"
	}
	return reason + "; task state is unavailable, not stopped, and a reachable port does not show which runner owns a task; status restarted nothing. A runner that lost its record cannot be reached by a live upgrade; restarting it stops its tasks"
}
