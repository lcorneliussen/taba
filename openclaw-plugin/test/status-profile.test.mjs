// The words the Collection card uses for why a read was slow (#623): a status
// profile, the plugin's run account, and the host's busyness.
import { test } from "node:test";
import assert from "node:assert/strict";
import { busynessFrom, busynessText, contentionBadge, profileSummary, refreshDiagnostics, runSummary, seconds, slowOrTimedOut, SLOW_ACTION_MS } from "../dist/control-ui/v1/status-profile.js";

const profile = (fields = {}) => ({
  schema: 1, outcome: "complete", wall_ms: 58000,
  phases: { fetch_ms: 0, git_ms: 6000, forge_ms: 49000, builds_ms: 0, services_ms: 3000, publish_ms: 0, other_ms: 0 },
  forge_calls: [{ kind: "pr", client: "twg", count: 20, failed: 0, total_ms: 40000, max_ms: 7000 }, { kind: "checks", client: "twg", count: 3, failed: 1, total_ms: 9000, max_ms: 4000 }],
  budget: { admitted: 23, deferred: 0, skipped: 0, rate_limited: 0, cached: 0 },
  waits: { admissions: 0, admission_ms: 0, locks: 0, lock_ms: 0 },
  ...fields,
});

test("durations read in the unit that fits", () => {
  assert.equal(seconds(340), "340 ms");
  assert.equal(seconds(1200), "1.2 s");
  assert.equal(seconds(7000), "7 s");
  assert.equal(seconds(58400), "58 s");
  assert.equal(seconds(-1), "?");
  assert.equal(seconds(undefined), "?");
});

test("a profile reads as one line: the slowest phases first, forge calls by client", () => {
  assert.equal(profileSummary(profile()), "58 s: forge 49 s (23 twg calls, 1 failed, max 7 s), git 6 s, services 3 s");
});

test("a profile names budget refusals, waits and how a partial run ended", () => {
  const p = profile({ outcome: "timeout", active_phase: "forge", budget: { deferred: 4, skipped: 2, rate_limited: 1 }, waits: { admission_ms: 2500, lock_ms: 500 } });
  assert.equal(profileSummary(p), "58 s (timeout in forge): forge 49 s (23 twg calls, 1 failed, max 7 s), git 6 s, services 3 s; budget: 4 deferred, 2 skipped, 1 rate-limited; waited 3 s for admission and a lock");
});

test("a phase under 1 % of the run, an unknown client and an empty profile are not spelled out", () => {
  const p = profile({ wall_ms: 10000, phases: { git_ms: 9950, other_ms: 50 }, forge_calls: [{ kind: "pr", client: "/usr/local/bin/secret-wrapper", count: 1, max_ms: 50 }] });
  assert.equal(profileSummary(p), "10 s: git 9.9 s, forge calls: 1 other call, max 50 ms");
  assert.equal(profileSummary(profile({ wall_ms: 0, phases: {}, forge_calls: [] })), "0 ms");
  assert.equal(profileSummary(null), null);
  assert.equal(profileSummary({ schema: 2, wall_ms: 1 }), null, "an unknown schema is not guessed at");
});

test("a run's account says how it was obtained, queued and how many ran at once", () => {
  assert.equal(runSummary({ role: "collection", how: "started", queuedMs: 0, outcome: "complete", runMs: 58000, concurrent: 3, profile: profile() }),
    "Status: started; took 58 s; 3 status runs at once on this gateway; profile 58 s: forge 49 s (23 twg calls, 1 failed, max 7 s), git 6 s, services 3 s");
  assert.equal(runSummary({ role: "worker", how: "joined", queuedMs: 4200, outcome: "failed", runMs: 60000, concurrent: 1, profile: profile() }),
    "Worker status: joined a run already in flight; queued 4.2 s behind this collection's other runs; failed after 60 s", "a failed run shows no profile");
  assert.equal(runSummary({ how: "queued", outcome: "refreshing", runMs: null }), "Status: still running");
  assert.equal(runSummary(null), null);
});

test("busyness comes from system.info, else from the gateway's own host reading", () => {
  const info = { cpuCount: 2, loadAverage: [8, 6, 4], eventLoop: { cpuCoreRatio: 1.9, delayP99Ms: 120, degraded: true, cpuBreakdown: { hostUtilization: 0.97 } } };
  const b = busynessFrom(info, { cpuCount: 16, loadAverage: [0.1, 0.1, 0.1] });
  assert.deepEqual(b, { source: "system.info", cpuCount: 2, load1: 8, load5: 6, gatewayCores: 1.9, hostUtilization: 0.97, delayP99Ms: 120, degraded: true });
  assert.equal(busynessText(b), "host at 4× load (8 on 2 cores), host CPU 97 %, gateway CPU 1.9 cores, event-loop p99 120 ms (degraded)");

  // system.info refused, or answered without the host's cores.
  const fallback = busynessFrom(null, { cpuCount: 8, loadAverage: [2, 1.5, 1] });
  assert.equal(fallback.source, "gateway");
  assert.equal(busynessText(fallback), "host load 2 on 8 cores (not saturated)");
  assert.equal(busynessFrom({}, { cpuCount: 8, loadAverage: [2, 1.5, 1] }).source, "gateway");

  // An unknown reading is not zero: all-zero averages (Windows) and missing
  // fields leave nothing to say.
  assert.equal(busynessFrom(null, { cpuCount: 4, loadAverage: [0, 0, 0] }), null);
  assert.equal(busynessFrom(null, null), null);
  assert.equal(busynessText(null), "host busyness unavailable");
  assert.equal(busynessText(busynessFrom({ cpuCount: 4, eventLoop: { delayP99Ms: 0 } })), "event-loop p99 0 ms");
});

test("an action is explained when it was slow or timed out", () => {
  assert.equal(slowOrTimedOut(SLOW_ACTION_MS - 1, "done"), false);
  assert.equal(slowOrTimedOut(SLOW_ACTION_MS, "done"), true);
  assert.equal(slowOrTimedOut(200, "wtc status timed out after 60 s"), true);
  assert.equal(slowOrTimedOut(undefined, undefined), false);
});

test("the busy badge warns of several runs at once or a host load above its cores", () => {
  const quiet = { runs: [{ concurrent: 1 }], gateway: { inFlight: 1, host: { cpuCount: 4, loadAverage: [1, 1, 1] } } };
  assert.equal(contentionBadge(quiet), null);
  assert.equal(contentionBadge(null), null);
  const runs = contentionBadge({ ...quiet, runs: [{ concurrent: 3 }] });
  assert.equal(runs.text, "Busy");
  assert.match(runs.title, /3 status runs at once on this gateway/);
  assert.match(runs.title, /closing idle conversations' collection panels/);
  // Sustained load (5 minutes), not a spike in the last minute.
  assert.equal(contentionBadge({ ...quiet, gateway: { inFlight: 0, host: { cpuCount: 2, loadAverage: [9, 1.5, 1] } } }), null);
  assert.match(contentionBadge({ ...quiet, gateway: { inFlight: 0, host: { cpuCount: 2, loadAverage: [3, 2.5, 2] } } }).title, /host load 2\.5 on 2 cores over 5 minutes/);
  assert.match(contentionBadge({ runs: [], gateway: { inFlight: 4 } }).title, /4 status runs/);
});

test("a refresh's diagnostics: timing, each run, and the host only when slow", () => {
  const statusProfile = { runs: [{ role: "collection", how: "started", queuedMs: 0, outcome: "complete", runMs: 1500, concurrent: 1, profile: profile({ wall_ms: 1400, phases: { git_ms: 1400 }, forge_calls: [] }) }] };
  assert.deepEqual(refreshDiagnostics({ firstDataMs: 300, totalMs: 1600, statusProfile, slow: false }), ["Refresh: first data after 300 ms, done after 1.6 s", "Status: started; took 1.5 s; profile 1.4 s: git 1.4 s"]);
  assert.deepEqual(refreshDiagnostics({ firstDataMs: null, totalMs: 61000, statusProfile: null, busyness: null, slow: true }), ["Refresh: done after 61 s", "Host: host busyness unavailable"]);
});
