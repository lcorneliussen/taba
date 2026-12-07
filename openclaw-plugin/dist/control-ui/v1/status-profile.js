// Why a collection read was slow, in words for the card's Action log (#623):
// the status profile the gateway's `taba status <name> --json` reports, the
// plugin's own timing of that run, and how busy the host was. Plain functions
// of plain data: no DOM, no clock, no request, so tests can feed them fixtures.
//
// Everything here is counts and durations. Profiles carry no names, paths or
// credentials, and nothing here adds any.

// An action that takes this long, or times out, is shown with the host's
// busyness at the moment it ended.
export const SLOW_ACTION_MS = 10000;
// Several status runs at once on one gateway: each takes as long as all of
// them together on a small host (#602).
export const CONCURRENT_RUNS_WARN = 3;

const finite = (n) => typeof n === "number" && Number.isFinite(n);
const nonNegative = (n) => (finite(n) && n >= 0 ? n : null);

// "58 s", "1.2 s", "340 ms": precise enough to compare, short enough to scan.
export function seconds(ms) {
  if (!finite(ms) || ms < 0) return "?";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 10000) return `${(ms / 1000).toFixed(1).replace(/\.0$/, "")} s`;
  return `${Math.round(ms / 1000)} s`;
}
const number = (n, digits = 1) => String(Number(n.toFixed(digits)));
const plural = (n, word) => `${n} ${word}${n === 1 ? "" : "s"}`;

const PHASES = [["fetch", "fetch_ms"], ["git", "git_ms"], ["forge", "forge_ms"], ["builds", "builds_ms"], ["services", "services_ms"], ["publish", "publish_ms"], ["other", "other_ms"]];
// Labels come from fixed lists in the CLI; anything else is shown as "other"
// rather than repeated, in case a future profile carries something unexpected.
const KNOWN_CLIENTS = new Set(["twg", "gh", "bb", "rest", "other"]);
const client = (c) => (KNOWN_CLIENTS.has(c) ? c : "other");

// One line for a status profile (schema 1), the way the issue sketches it:
// `58 s: forge 49 s (23 twg calls, max 7 s), git 6 s`. Phases under 1 % of
// the wall time, and empty ones, are left out; at most three are named.
// Budget refusals and waits follow when there were any. Null when the
// profile is missing or of a shape this card does not know.
export function profileSummary(profile) {
  if (!profile || profile.schema !== 1 || !finite(profile.wall_ms)) return null;
  const wall = Math.max(0, profile.wall_ms);
  const calls = new Map();
  for (const c of Array.isArray(profile.forge_calls) ? profile.forge_calls : []) {
    if (!c || !finite(c.count) || c.count <= 0) continue;
    const key = client(c.client);
    const sum = calls.get(key) ?? { count: 0, failed: 0, max: 0 };
    sum.count += c.count;
    sum.failed += finite(c.failed) ? c.failed : 0;
    sum.max = Math.max(sum.max, nonNegative(c.max_ms) ?? 0);
    calls.set(key, sum);
  }
  const forgeCalls = [...calls].sort((a, b) => b[1].count - a[1].count)
    .map(([name, s]) => `${s.count} ${name} call${s.count === 1 ? "" : "s"}${s.failed ? `, ${s.failed} failed` : ""}, max ${seconds(s.max)}`).join("; ");
  const phases = PHASES.map(([name, field]) => [name, nonNegative(profile.phases?.[field]) ?? 0])
    .filter(([, ms]) => ms > 0 && ms >= wall / 100)
    .sort((a, b) => b[1] - a[1]).slice(0, 3)
    .map(([name, ms]) => `${name} ${seconds(ms)}${name === "forge" && forgeCalls ? ` (${forgeCalls})` : ""}`);
  if (!phases.some((p) => p.startsWith("forge ")) && forgeCalls) phases.push(`forge calls: ${forgeCalls}`);
  const parts = [phases.join(", ")].filter(Boolean);
  const b = profile.budget ?? {};
  const refused = [finite(b.deferred) && b.deferred > 0 ? `${b.deferred} deferred` : null, finite(b.skipped) && b.skipped > 0 ? `${b.skipped} skipped` : null, finite(b.rate_limited) && b.rate_limited > 0 ? `${b.rate_limited} rate-limited` : null].filter(Boolean);
  if (refused.length) parts.push(`budget: ${refused.join(", ")}`);
  const w = profile.waits ?? {};
  const waited = (nonNegative(w.admission_ms) ?? 0) + (nonNegative(w.lock_ms) ?? 0);
  if (waited > 0) parts.push(`waited ${seconds(waited)} for ${[w.admission_ms > 0 ? "admission" : null, w.lock_ms > 0 ? "a lock" : null].filter(Boolean).join(" and ")}`);
  const head = `${seconds(wall)}${profile.outcome && profile.outcome !== "complete" ? ` (${profile.outcome}${profile.active_phase ? ` in ${profile.active_phase}` : ""})` : ""}`;
  return parts.length ? `${head}: ${parts.join("; ")}` : head;
}

// The plugin's own account of one status run (statusProfile.runs[]), in
// words: how it was obtained, how long it queued behind the collection's
// earlier runs, how long it ran and how many runs the gateway had going.
export function runSummary(run) {
  if (!run || typeof run !== "object") return null;
  const role = run.role === "worker" ? "Worker status" : "Status";
  const how = { started: "started", joined: "joined a run already in flight", reused: "reused a run that had just finished" }[run.how] ?? null;
  const bits = [];
  if (how) bits.push(how);
  if (nonNegative(run.queuedMs) >= 1000) bits.push(`queued ${seconds(run.queuedMs)} behind this collection's other runs`);
  if (nonNegative(run.runMs) != null) bits.push(`${run.outcome === "failed" ? "failed after" : "took"} ${seconds(run.runMs)}`);
  else if (run.outcome === "refreshing") bits.push("still running");
  if (finite(run.concurrent) && run.concurrent > 1) bits.push(`${run.concurrent} status runs at once on this gateway`);
  const profile = run.outcome === "complete" ? profileSummary(run.profile) : null;
  return bits.length || profile ? `${role}: ${[...bits, profile ? `profile ${profile}` : null].filter(Boolean).join("; ")}` : null;
}

// Host busyness from OpenClaw's `system.info` (preferred: it also knows the
// gateway's CPU and event-loop delay), else from the host facts the gateway
// plugin returned with the collection. Null when neither says anything.
// Missing fields stay missing: an unknown reading is not zero.
export function busynessFrom(systemInfo, gatewayHost) {
  const info = systemInfo && typeof systemInfo === "object" ? systemInfo : null;
  const fromInfo = info && finite(info.cpuCount) && info.cpuCount > 0;
  const cpuCount = fromInfo ? info.cpuCount : finite(gatewayHost?.cpuCount) && gatewayHost.cpuCount > 0 ? gatewayHost.cpuCount : null;
  const load = (fromInfo ? info.loadAverage : gatewayHost?.loadAverage);
  const loadAverage = Array.isArray(load) && load.length >= 1 && load.every(finite) && load.some((n) => n > 0) ? load.slice(0, 3) : null;
  const ev = fromInfo && info.eventLoop && typeof info.eventLoop === "object" ? info.eventLoop : null;
  const out = {
    source: fromInfo ? "system.info" : "gateway",
    cpuCount,
    load1: loadAverage ? loadAverage[0] : null,
    load5: loadAverage && loadAverage.length > 1 ? loadAverage[1] : null,
    gatewayCores: nonNegative(ev?.cpuCoreRatio),
    hostUtilization: nonNegative(ev?.cpuBreakdown?.hostUtilization),
    delayP99Ms: nonNegative(ev?.delayP99Ms),
    degraded: ev?.degraded === true,
  };
  if (out.load1 == null && out.gatewayCores == null && out.hostUtilization == null && out.delayP99Ms == null) return null;
  return out;
}

// How loaded the host was relative to its cores, from the 1-minute average.
export const loadRatio = (b) => (b && finite(b.load1) && finite(b.cpuCount) && b.cpuCount > 0 ? b.load1 / b.cpuCount : null);

// "host at 4× load (8 on 2 cores), gateway CPU 1.9 cores, event-loop p99
// 120 ms": what was happening on the host when an action ended.
export function busynessText(b) {
  if (!b) return "host busyness unavailable";
  const parts = [];
  const ratio = loadRatio(b);
  if (ratio != null) parts.push(ratio >= 1 ? `host at ${number(ratio)}× load (${number(b.load1, 2)} on ${plural(b.cpuCount, "core")})` : `host load ${number(b.load1, 2)} on ${plural(b.cpuCount, "core")} (not saturated)`);
  if (b.hostUtilization != null) parts.push(`host CPU ${Math.round(b.hostUtilization * 100)} %`);
  if (b.gatewayCores != null) parts.push(`gateway CPU ${number(b.gatewayCores, 2)} cores`);
  if (b.delayP99Ms != null) parts.push(`event-loop p99 ${seconds(b.delayP99Ms)}${b.degraded ? " (degraded)" : ""}`);
  return parts.length ? parts.join(", ") : "host busyness unavailable";
}

// Whether an action that ended now is worth explaining with the host's state.
export function slowOrTimedOut(durationMs, message) {
  return (finite(durationMs) && durationMs >= SLOW_ACTION_MS) || /timed out/i.test(String(message ?? ""));
}

// The card's warning before it hurts: several status runs at once on the
// gateway, or a host whose load has stayed above its core count (5-minute
// average). Null when neither. `title` says what to do about it.
export function contentionBadge(statusProfile) {
  if (!statusProfile || typeof statusProfile !== "object") return null;
  const runs = Array.isArray(statusProfile.runs) ? statusProfile.runs : [];
  const gw = statusProfile.gateway ?? {};
  const concurrent = Math.max(finite(gw.inFlight) ? gw.inFlight : 0, ...runs.map((r) => (finite(r?.concurrent) ? r.concurrent : 0)));
  const host = busynessFrom(null, gw.host);
  const sustained = host && finite(host.load5) && finite(host.cpuCount) && host.cpuCount > 0 ? host.load5 / host.cpuCount : null;
  const reasons = [];
  if (concurrent >= CONCURRENT_RUNS_WARN) reasons.push(`${concurrent} status runs at once on this gateway`);
  if (sustained != null && sustained > 1) reasons.push(`host load ${number(host.load5, 2)} on ${plural(host.cpuCount, "core")} over 5 minutes`);
  if (!reasons.length) return null;
  return {
    text: "Busy",
    title: `Gateway busy: ${reasons.join("; ")}. Status reads will be slow; closing idle conversations' collection panels frees the gateway.`,
  };
}

// The lines a collection refresh adds to its Action log entry: when the
// first data came, how long the whole refresh took, each run's account,
// and the host's busyness when it was slow or timed out.
export function refreshDiagnostics({ firstDataMs, totalMs, statusProfile, busyness, slow }) {
  const lines = [];
  const timing = [nonNegative(firstDataMs) != null ? `first data after ${seconds(firstDataMs)}` : null, nonNegative(totalMs) != null ? `done after ${seconds(totalMs)}` : null].filter(Boolean);
  if (timing.length) lines.push(`Refresh: ${timing.join(", ")}`);
  for (const run of Array.isArray(statusProfile?.runs) ? statusProfile.runs : []) {
    const line = runSummary(run);
    if (line) lines.push(line);
  }
  if (slow) lines.push(`Host: ${busynessText(busyness)}`);
  return lines;
}
