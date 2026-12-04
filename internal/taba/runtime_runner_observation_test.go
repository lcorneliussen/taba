package taba

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A live runner that lost its discovery record keeps its lock, socket and
// tasks but reports starting for as long as it runs. These tests drive the
// synthetic backend through that state with a controlled clock.

func observationClock(t *testing.T) *time.Time {
	t.Helper()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	old := runtimeObservationNow
	runtimeObservationNow = func() time.Time { return now }
	t.Cleanup(func() { runtimeObservationNow = old })
	return &now
}

func observationRecord(t *testing.T, m *runtimeManifest) (runtimeRunnerObservation, bool) {
	t.Helper()
	data, err := os.ReadFile(runtimeRunnerObservationPath(m.Root))
	if os.IsNotExist(err) {
		return runtimeRunnerObservation{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var o runtimeRunnerObservation
	if err := json.Unmarshal(data, &o); err != nil {
		t.Fatal(err)
	}
	return o, true
}

func observeRunner(t *testing.T, c *Context, m *runtimeManifest, plan observationPlan, runner string) []RuntimeItem {
	t.Helper()
	plan.Runner = runner
	writeObservationPlan(t, plan)
	return runtimeTaskDiagnostics(c.runtimeStatusObservation(m))
}

const lostRunner = `{"selected_binary":"/synthetic/dekit","selection_error":null,"status":"starting"}`

// Reproduction: the runner reports starting with no record. Within the
// startup grace this is ordinary startup; past it, status stops calling it
// starting and says the record is unavailable, without listing or touching
// tasks.
func TestRuntimeLostDiscoveryBoundedByGrace284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	first := *now

	items := observeRunner(t, c, m, plan, lostRunner)
	for _, item := range items[:2] {
		if item.State != "checking" || item.Diagnosis == nil || item.Diagnosis.Cause != DiagnosisRunnerStarting {
			t.Fatalf("starting runner within grace: %+v", item)
		}
	}
	if o, ok := observationRecord(t, m); !ok || o.StartingSince != first.Unix() {
		t.Fatalf("first starting report not recorded: %+v %v", o, ok)
	}

	*now = first.Add(runtimeDiscoveryGrace - time.Second)
	if items = observeRunner(t, c, m, plan, lostRunner); items[0].State != "checking" {
		t.Fatalf("grace ended early: %+v", items[0])
	}
	if o, _ := observationRecord(t, m); o.StartingSince != first.Unix() {
		t.Fatalf("a later starting report moved the start of the run: %+v", o)
	}

	*now = first.Add(runtimeDiscoveryGrace)
	items = observeRunner(t, c, m, plan, lostRunner)
	for _, item := range items[:2] {
		d := item.Diagnosis
		if item.State != "unknown" || item.Error != "" || d == nil || d.Cause != DiagnosisRunnerDiscovery || d.Scope != DiagnosisScopeRunner || d.Next != DiagnosisNextInspect || d.Target != item.Collection {
			t.Fatalf("expired grace not reported as lost discovery: %+v %+v", item, d)
		}
		if d.Since != first.Format(time.RFC3339) || d.LastObserved != "" {
			t.Fatalf("discovery dates: %+v", d)
		}
		for _, want := range []string{"discovery record unavailable", "since " + first.Format(time.RFC3339), "never recorded running", "not stopped", "restarted nothing", "reachable port"} {
			if !strings.Contains(d.Detail, want) {
				t.Errorf("evidence lacks %q: %s", want, d.Detail)
			}
		}
	}
	if items[2].State != "provision-hook-completed" {
		t.Fatalf("lost resource fact: %+v", items[2])
	}
	// Status read the runner only: no task list, no start, restart or reload.
	for _, line := range strings.Split(strings.TrimSpace(observationCalls(t, m)), "\n") {
		if !strings.HasSuffix(line, "--json runner status") {
			t.Fatalf("status issued %q", line)
		}
	}
}

// Control decisions keep the raw runner observation; only publication
// changes once the grace runs out.
func TestRuntimeLostDiscoveryKeepsRawControlState284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	observeRunner(t, c, m, plan, lostRunner)
	*now = now.Add(time.Hour)
	raw := c.runtimeStatusObservation(m)
	if raw[0].State != "starting" || !raw[0].runnerStarting || !raw[0].runnerDiscovery.Lost {
		t.Fatalf("raw control observation changed: %+v", raw[0])
	}
}

// The last running observation, with the runner's own pid, is kept and
// reported when discovery is later lost.
func TestRuntimeLostDiscoveryReportsLastObserved284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	running := *now
	items := observeRunner(t, c, m, plan, `{"status":"running","pid":4242,"started_at":1700000000}`)
	if items[0].State != "ready" || items[0].Diagnosis != nil {
		t.Fatalf("healthy runner: %+v", items[0])
	}
	if o, _ := observationRecord(t, m); o.LastRunningAt != running.Unix() || o.RunnerPID != 4242 || o.RunnerStartedAt != 1700000000 || o.StartingSince != 0 {
		t.Fatalf("running observation: %+v", o)
	}

	*now = running.Add(10 * time.Minute)
	lostAt := *now
	observeRunner(t, c, m, plan, lostRunner)
	*now = lostAt.Add(runtimeDiscoveryGrace + time.Second)
	items = observeRunner(t, c, m, plan, lostRunner)
	d := items[0].Diagnosis
	if d == nil || d.Cause != DiagnosisRunnerDiscovery || d.Since != lostAt.Format(time.RFC3339) || d.LastObserved != running.Format(time.RFC3339) {
		t.Fatalf("lost discovery dates: %+v", d)
	}
	if !strings.Contains(d.Detail, "last recorded running at "+running.Format(time.RFC3339)+" (runner pid 4242)") {
		t.Fatalf("evidence lacks last observation: %s", d.Detail)
	}
	// JSON consumers that never see the in-process flags keep the dates.
	data, err := json.Marshal(items[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded RuntimeItem
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if again := RuntimeDiagnose([]RuntimeItem{decoded}); again[0].Diagnosis.Cause != DiagnosisRunnerDiscovery || again[0].Diagnosis.LastObserved != d.LastObserved || !strings.Contains(string(data), `"last_observed"`) {
		t.Fatalf("recorded diagnosis lost: %s", data)
	}
}

// Runner facts that do not decode leave the runner state readable.
func TestRuntimeRunnerFactsAreBestEffort284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	items := observeRunner(t, c, m, plan, `{"status":"running","pid":"not-a-number","started_at":1.5}`)
	if items[0].State != "ready" || items[0].Error != "" {
		t.Fatalf("undecodable runner facts broke status: %+v", items[0])
	}
	if o, _ := observationRecord(t, m); o.LastRunningAt != now.Unix() || o.RunnerPID != 0 {
		t.Fatalf("running observation: %+v", o)
	}
}

// An unchanged running runner does not rewrite the observation on every
// read; a new runner process does.
func TestRuntimeRunnerObservationWritesOnlyOnChange284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	first := *now
	healthy := `{"status":"running","pid":4242,"started_at":1700000000}`
	observeRunner(t, c, m, plan, healthy)
	*now = first.Add(runtimeObservationRefresh / 2)
	observeRunner(t, c, m, plan, healthy)
	if o, _ := observationRecord(t, m); o.LastRunningAt != first.Unix() {
		t.Fatalf("unchanged runner rewrote its observation: %+v", o)
	}
	observeRunner(t, c, m, plan, `{"status":"running","pid":5151,"started_at":1700000100}`)
	if o, _ := observationRecord(t, m); o.RunnerPID != 5151 || o.LastRunningAt != now.Unix() {
		t.Fatalf("new runner not recorded: %+v", o)
	}
	*now = now.Add(runtimeObservationRefresh)
	observeRunner(t, c, m, plan, `{"status":"running","pid":5151,"started_at":1700000100}`)
	if o, _ := observationRecord(t, m); o.LastRunningAt != now.Unix() {
		t.Fatalf("last running time not refreshed: %+v", o)
	}
	// An absent runner with nothing to end records nothing new.
	path := runtimeRunnerObservationPath(m.Root)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	observeRunner(t, c, m, plan, `{"status":"absent"}`)
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("absent runner rewrote observation: %s", after)
	}
}

// A reachable address is not task ownership or readiness: while discovery is
// unavailable no address is probed and no task is shown as ready.
func TestRuntimeLostDiscoveryIgnoresReachablePort284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	m.Tasks[0].URL = "http://127.0.0.1:43100"
	m.Tasks[0].HealthURL = "http://127.0.0.1:43100/health"
	if err := runtimeSaveManifest(m); err != nil {
		t.Fatal(err)
	}
	probed := 0
	runtimeAnswerCheck = func(string) (bool, string) { probed++; return true, "" }
	observeRunner(t, c, m, plan, lostRunner)
	*now = now.Add(runtimeDiscoveryGrace)
	items := c.RuntimeStatus()
	found := false
	for _, item := range items {
		if item.Path != m.Tasks[0].Path {
			continue
		}
		found = true
		if item.State != "unknown" || item.Answering != "" || item.Diagnosis == nil || item.Diagnosis.Cause != DiagnosisRunnerDiscovery {
			t.Fatalf("reachable address treated as task evidence: %+v", item)
		}
	}
	if !found || probed != 0 {
		t.Fatalf("found=%v probed=%d", found, probed)
	}
}

// When the record reappears, task state comes from the runner again and the
// starting run ends.
func TestRuntimeLostDiscoveryRecovers284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	observeRunner(t, c, m, plan, lostRunner)
	*now = now.Add(runtimeDiscoveryGrace * 3)
	if items := observeRunner(t, c, m, plan, lostRunner); items[0].Diagnosis == nil || items[0].Diagnosis.Cause != DiagnosisRunnerDiscovery {
		t.Fatalf("not lost: %+v", items[0])
	}
	items := observeRunner(t, c, m, plan, `{"status":"running","pid":4242,"started_at":1700000000}`)
	if items[0].State != "ready" || items[0].Diagnosis != nil || items[1].State != "exited" || items[1].Reason != "task stopped" {
		t.Fatalf("recovered observation: %+v", items[:2])
	}
	if o, _ := observationRecord(t, m); o.StartingSince != 0 || o.LastRunningAt != now.Unix() {
		t.Fatalf("starting run not ended: %+v", o)
	}
}

// A runner that is started again after being seen absent or stopped gets a
// fresh grace: an old starting run is never inherited.
func TestRuntimeNewStartGetsFreshGrace284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	observeRunner(t, c, m, plan, lostRunner)
	*now = now.Add(24 * time.Hour)
	observeRunner(t, c, m, plan, `{"status":"absent"}`)
	if o, _ := observationRecord(t, m); o.StartingSince != 0 {
		t.Fatalf("absent runner kept the starting run: %+v", o)
	}
	items := observeRunner(t, c, m, plan, lostRunner)
	if items[0].State != "checking" || items[0].Diagnosis.Cause != DiagnosisRunnerStarting {
		t.Fatalf("new start inherited the old run: %+v", items[0])
	}
}

// A workspace sweep applies an existing observation but writes none.
func TestRuntimeSweepReadsButNeverRecordsObservation284(t *testing.T) {
	c, m, plan := observationFixture(t)
	now := observationClock(t)
	plan.Runner = lostRunner
	writeObservationPlan(t, plan)
	var snapshot StatusSnapshot
	c.statusRuntime(&snapshot, true)
	if _, ok := observationRecord(t, m); ok {
		t.Fatal("sweep recorded an observation")
	}
	since := now.Add(-2 * runtimeDiscoveryGrace)
	record, err := json.Marshal(runtimeRunnerObservation{Schema: 1, StartingSince: since.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, runtimeRunnerObservationPath(m.Root), string(record), 0600)
	snapshot = StatusSnapshot{}
	c.statusRuntime(&snapshot, true)
	lost := 0
	for _, item := range snapshot.Runtime {
		if item.Diagnosis != nil && item.Diagnosis.Cause == DiagnosisRunnerDiscovery && item.Diagnosis.Since == since.Format(time.RFC3339) {
			lost++
		}
	}
	if lost != 2 {
		t.Fatalf("sweep ignored the recorded observation: %+v", snapshot.Runtime)
	}
	if data, _ := os.ReadFile(runtimeRunnerObservationPath(m.Root)); string(data) != string(record) {
		t.Fatalf("sweep rewrote the observation: %s", data)
	}
}

// An unreadable observation is no observation; a symlink in its place is
// replaced, never followed.
func TestRuntimeRunnerObservationRejectsUntrustedFiles284(t *testing.T) {
	c, m, plan := observationFixture(t)
	observationClock(t)
	path := runtimeRunnerObservationPath(m.Root)
	for name, content := range map[string]string{
		"corrupt":   "{",
		"schema":    `{"schema":2,"starting_since":1}`,
		"oversized": `{"schema":1,"starting_since":1,"pad":"` + strings.Repeat("x", runtimeRunnerObservationLimit) + `"}`,
	} {
		fixtureFile(t, path, content, 0600)
		if items := observeRunner(t, c, m, plan, lostRunner); items[0].State != "checking" {
			t.Fatalf("%s observation trusted: %+v", name, items[0])
		}
	}
	target := filepath.Join(t.TempDir(), "outside.json")
	stale, _ := json.Marshal(runtimeRunnerObservation{Schema: 1, StartingSince: 1})
	fixtureFile(t, target, string(stale), 0600)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if items := observeRunner(t, c, m, plan, lostRunner); items[0].State != "checking" {
		t.Fatalf("symlinked observation trusted: %+v", items[0])
	}
	if data, _ := os.ReadFile(target); string(data) != string(stale) {
		t.Fatalf("write followed the symlink: %s", data)
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("symlink not replaced by a regular file: %v %v", info, err)
	}
}
