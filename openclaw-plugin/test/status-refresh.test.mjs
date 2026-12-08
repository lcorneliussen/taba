// How the collection view reads `wtc status --json`: a run that times out or
// fails says so, and overlapping refreshes of one collection share one run.
import { test } from "node:test";
import assert from "node:assert/strict";
import plugin from "../index.js";

const child = (parent, name, worktree) => ({
  sessionKey: `${parent}:repo:${worktree}`,
  entry: { parentSessionKey: parent, projectId: "site", worktree: { id: worktree, branch: `openclaw/${name}` }, workspaceDir: `/worktrees/${worktree}` },
});

// A plugin whose host answers `wtc status` with `status(argv)`; every other
// command succeeds with no output.
const register = (entries, status, other = async () => ({ code: 0, stdout: "", stderr: "" }), stateDir = "/nonexistent") => {
  const actions = new Map();
  const methods = new Map();
  const statusCalls = [];
  plugin.register({
    pluginConfig: { pullRequestPollMinutes: 0, pullRequestEvents: "off" },
    runtime: {
      state: { resolveStateDir: () => stateDir },
      agent: { session: { listSessionEntriesAsync: async () => entries, getSessionEntryAsync: async ({ sessionKey }) => entries.find((e) => e.sessionKey === sessionKey)?.entry } },
      system: {
        runCommandWithTimeout: async (argv, options) => {
          if (argv[1] !== "status") return other(argv, options);
          statusCalls.push({ argv, options });
          return status(argv, options);
        },
      },
    },
    session: { controls: { registerSessionAction: (a) => actions.set(a.id, a), registerControlUiDescriptor() {} } },
    registerGatewayMethod: (name, handler) => methods.set(name, handler),
    registerHttpRoute() {},
    on() {},
    logger: {},
  });
  const collection = async (sessionKey, payload = {}) => (await actions.get("collection").handler({ sessionKey, agentId: "main", payload })).result;
  const act = (id, sessionKey, payload = {}) => actions.get(id).handler({ sessionKey, agentId: "main", payload });
  return { collection, act, methods, statusCalls };
};

// A status run the test answers when it likes: `answer(r)` settles the oldest
// run in flight.
const controlled = () => {
  const pending = [];
  const status = () => new Promise((resolve) => pending.push(resolve));
  return { status, answer: (r) => pending.shift()(r) };
};
const ok = (extra = {}) => ({ code: 0, stdout: statusOf("9-x", "/worktrees/w1", extra), stderr: "" });
const STATUS_WAIT_MS = 5000;
// One collection whose checkout is on disk, so that a row without status is
// a checkout without status, not a missing checkout.
const onDisk = async (t) => {
  const { mkdirSync, mkdtempSync, rmSync } = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const dir = mkdtempSync(path.join(os.tmpdir(), "taba-status-partial-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const worktree = path.join(dir, "w1");
  mkdirSync(path.join(worktree, ".git"), { recursive: true });
  const entries = [{ sessionKey: "agent:main:c", entry: {} }, { ...one[1], entry: { ...one[1].entry, workspaceDir: worktree } }];
  return { entries, ok: (extra = {}) => ({ code: 0, stdout: statusOf("9-x", worktree, extra), stderr: "" }) };
};

const one = [{ sessionKey: "agent:main:c", entry: {} }, child("agent:main:c", "9-x", "w1")];
const statusOf = (name, path, extra = {}) => JSON.stringify({ [name]: { repos: [{ repo: "site", path, branch: `openclaw/${name}`, ...extra }] } });
const turns = async (n = 20) => { for (let i = 0; i < n; i++) await new Promise(setImmediate); };
const statusWarnings = (result) => result.warnings.filter((w) => /wtc status/.test(w));

test("a status run the host stopped at its time limit reads as a timeout, not as a JSON error", async () => {
  for (const [label, answer] of [
    ["host reports the timeout", { code: 124, stdout: "", stderr: "", termination: "timeout", signal: "SIGKILL", killed: true }],
    ["output cut short", { code: 124, stdout: "{\"9-x\": {\"re", stderr: "", termination: "timeout", signal: "SIGKILL", killed: true }],
    ["host reports only exit 124", { code: 124, stdout: "", stderr: "" }],
  ]) {
    const { collection, statusCalls } = register(one, async () => answer);
    const warnings = statusWarnings(await collection("agent:main:c"));
    assert.deepEqual(warnings, ["wtc status timed out after 60 s"], label);
    assert.equal(statusCalls[0].options.timeoutMs, 60000, label);
  }
});

test("a status run without output says whether it timed out waiting for output", async () => {
  const { collection } = register(one, async () => ({ code: 124, stdout: "", stderr: "", termination: "no-output-timeout", noOutputTimedOut: true }));
  assert.deepEqual(statusWarnings(await collection("agent:main:c")), ["wtc status timed out waiting for output"]);
});

test("a status run that fails or is stopped says how, with what it wrote", async () => {
  for (const [answer, want] of [
    [{ code: 2, stdout: "", stderr: "wtc: no collection named 9-x\n" }, "wtc status failed (exit 2): wtc: no collection named 9-x"],
    [{ code: 1, stdout: "", stderr: "" }, "wtc status failed (exit 1) without output"],
    [{ code: null, stdout: "", stderr: "", termination: "signal", signal: "SIGTERM", killed: true }, "wtc status was stopped by SIGTERM"],
    [{ code: 0, stdout: "", stderr: "" }, "wtc status returned no output"],
    [{ code: 0, stdout: "not json", stderr: "" }, /^wtc status returned invalid JSON: /],
  ]) {
    const { collection } = register(one, async () => answer);
    const warnings = statusWarnings(await collection("agent:main:c"));
    assert.equal(warnings.length, 1, JSON.stringify(answer));
    if (want instanceof RegExp) assert.match(warnings[0], want);
    else assert.equal(warnings[0], want);
    assert.doesNotMatch(warnings[0], /Unexpected end of JSON input/);
  }
});

test("a status command that cannot start says so", async () => {
  const { collection } = register(one, async () => { throw new Error("spawn wtc ENOENT"); });
  assert.deepEqual(statusWarnings(await collection("agent:main:c")), ["wtc status failed: spawn wtc ENOENT"]);
});

test("refreshes of one collection that overlap share one status run", async () => {
  let release;
  const held = new Promise((r) => { release = r; });
  const { collection, statusCalls } = register(one, async (argv) => { await held; return { code: 0, stdout: statusOf(argv[2], "/worktrees/w1", { pullRequest: { number: 7, state: "open" } }), stderr: "" }; });
  const first = collection("agent:main:c");
  const second = collection(one[1].sessionKey);
  while (statusCalls.length === 0) await new Promise(setImmediate);
  await turns(5);
  assert.equal(statusCalls.length, 1, "the second refresh waits for the run in flight");
  release();
  const results = await Promise.all([first, second]);
  for (const r of results) {
    assert.deepEqual(statusWarnings(r), []);
    assert.equal(r.repos[0].branch, "openclaw/9-x");
  }
  // Each refresh parses the run's output itself: even the objects passed
  // through unchanged are equal but not the same.
  assert.deepEqual(results[0].repos[0].pullRequest, results[1].repos[0].pullRequest);
  assert.notEqual(results[0].repos[0].pullRequest, results[1].repos[0].pullRequest);
  // Once settled, the next refresh runs status again.
  await collection("agent:main:c");
  assert.equal(statusCalls.length, 2);
});

test("different collections, or the same name with other sub-sessions, never share a status run", async () => {
  const entries = [
    { sessionKey: "agent:main:a", entry: {} }, child("agent:main:a", "9-x", "w1"),
    { sessionKey: "agent:main:b", entry: {} }, child("agent:main:b", "10-y", "w2"),
    { sessionKey: "agent:main:s", entry: {} }, child("agent:main:s", "9-x", "w3"), child("agent:main:s", "9-x--worker", "w4"),
  ];
  let release;
  const held = new Promise((r) => { release = r; });
  const paths = { "9-x": "/worktrees/w1", "10-y": "/worktrees/w2", "9-x--worker": "/worktrees/w4" };
  const { collection, statusCalls } = register(entries, async (argv) => {
    await held;
    const path = argv.includes("--sub") ? "/worktrees/w3" : paths[argv[2]];
    return { code: 0, stdout: statusOf(argv[2], path), stderr: "" };
  });
  const pending = [collection("agent:main:a"), collection("agent:main:b"), collection("agent:main:s")];
  for (let i = 0; i < 20; i++) await new Promise(setImmediate);
  release();
  const [a, b, s] = await Promise.all(pending);
  assert.deepEqual(statusCalls.map((c) => c.argv.slice(2)).sort(), [
    ["10-y", "--json"],
    ["9-x", "--json"],
    ["9-x", "--json", "--sub", "/worktrees/w4"],
    ["9-x--worker", "--json"],
  ].sort());
  assert.deepEqual(a.repos.map((r) => r.path), ["/worktrees/w1"]);
  assert.deepEqual(b.repos.map((r) => r.path), ["/worktrees/w2"]);
  assert.deepEqual(s.repos.map((r) => r.path), ["/worktrees/w3"]);
  for (const r of [a, b, s]) assert.deepEqual(statusWarnings(r), []);
});

test("a status run that timed out, failed or threw never blocks the next refresh", async () => {
  const answers = [
    async () => ({ code: 124, stdout: "", stderr: "", termination: "timeout" }),
    async () => { throw new Error("spawn wtc EAGAIN"); },
    async () => ({ code: 2, stdout: "", stderr: "boom" }),
    async (argv) => ({ code: 0, stdout: statusOf(argv[2], "/worktrees/w1"), stderr: "" }),
  ];
  let gate;
  const { collection, statusCalls } = register(one, async (argv) => { const answer = answers[statusCalls.length - 1]; await gate; return answer(argv); });
  // Two overlapping refreshes share each failure, and both hear about it.
  for (const want of ["wtc status timed out after 60 s", "wtc status failed: spawn wtc EAGAIN", "wtc status failed (exit 2): boom"]) {
    let open;
    gate = new Promise((r) => { open = r; });
    const before = statusCalls.length;
    const pending = [collection("agent:main:c"), collection("agent:main:c")];
    for (let i = 0; i < 20; i++) await new Promise(setImmediate);
    open();
    const results = await Promise.all(pending);
    assert.equal(statusCalls.length, before + 1);
    for (const r of results) assert.deepEqual(statusWarnings(r), [want]);
  }
  gate = null;
  const ok = await collection("agent:main:c");
  assert.equal(statusCalls.length, 4);
  assert.deepEqual(statusWarnings(ok), []);
  assert.equal(ok.repos[0].path, "/worktrees/w1");
});

test("a complete status document is read however the run ended", async () => {
  for (const answer of [
    { code: 1, stdout: statusOf("9-x", "/worktrees/w1"), stderr: "wtc: one forge could not be read" },
    { code: 124, stdout: statusOf("9-x", "/worktrees/w1"), stderr: "", termination: "timeout", signal: "SIGKILL" },
    { code: null, stdout: statusOf("9-x", "/worktrees/w1"), stderr: "", termination: "signal", signal: "SIGTERM" },
  ]) {
    const { collection } = register(one, async () => answer);
    const r = await collection("agent:main:c");
    assert.deepEqual(statusWarnings(r), [], JSON.stringify(answer));
    assert.equal(r.repos[0].branch, "openclaw/9-x");
  }
});

test("a refresh after a catch-up does not join a status run that started before it", async () => {
  let state = "before";
  let release;
  const held = new Promise((r) => { release = r; });
  const { collection, act, statusCalls } = register(one, async (argv) => {
    const seen = state;
    await held;
    return { code: 0, stdout: statusOf(argv[2], "/worktrees/w1", { state: seen }), stderr: "" };
  }, async (argv) => {
    if (argv[1] === "catch-up") state = "after";
    return { code: 0, stdout: "{}", stderr: "" };
  });
  const early = collection("agent:main:c");
  await turns();
  assert.equal(statusCalls.length, 1);
  assert.equal((await act("catch-up", one[1].sessionKey)).ok, true);
  const late = collection("agent:main:c");
  await turns();
  assert.equal(statusCalls.length, 2, "the refresh after the catch-up starts its own run");
  // A third refresh, with nothing changed since, joins the newer run.
  const later = collection("agent:main:c");
  await turns();
  assert.equal(statusCalls.length, 2);
  release();
  const [a, b, c] = await Promise.all([early, late, later]);
  assert.equal(a.repos[0].state, "before");
  assert.equal(b.repos[0].state, "after");
  assert.equal(c.repos[0].state, "after");
});

test("the next action rechecks with a status run of its own", async () => {
  let release;
  const held = new Promise((r) => { release = r; });
  const { collection, act, statusCalls } = register(one, async (argv) => { await held; return { code: 0, stdout: statusOf(argv[2], "/worktrees/w1"), stderr: "" }; });
  const refresh = collection("agent:main:c");
  await turns();
  const next = act("next", "agent:main:c", { ownerSessionKey: one[1].sessionKey, key: "none" });
  await turns();
  assert.equal(statusCalls.length, 2, "the recheck does not join the refresh in flight");
  release();
  await refresh;
  assert.equal((await next).ok, false);
});

test("a refresh that enlists a pull request does not join a status run that started before it", async () => {
  const { mkdirSync, mkdtempSync, rmSync, symlinkSync } = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const { registerPublicationBridge } = await import("../publication.js");
  const dir = mkdtempSync(path.join(os.tmpdir(), "taba-status-enlist-"));
  let release;
  try {
    const worktree = path.join(dir, "worktrees/widget/task"), folder = path.join(dir, "wtc/ad-hoc/task");
    mkdirSync(path.join(worktree, ".git"), { recursive: true });
    mkdirSync(folder, { recursive: true });
    symlinkSync(worktree, path.join(folder, "widget"));
    const owner = "agent:main:repo:widget", parent = "agent:main:collection:task";
    const entry = { parentSessionKey: parent, projectId: "widget", label: "task widget", workspaceDir: worktree, worktree: { branch: "openclaw/task" } };
    const published = { requestId: "request", status: "published", url: "https://github.com/example/widget/pull/7", repository: "example/widget", branch: "topic", headCommit: "1".repeat(40) };
    let enlisted = false;
    const held = new Promise((r) => { release = r; });
    const statusRuns = [];
    const actions = new Map();
    plugin.register({
      pluginConfig: { pullRequestPollMinutes: 0, pullRequestEvents: "off" },
      runtime: {
        state: { resolveStateDir: () => dir },
        agent: { session: { listSessionEntriesAsync: async () => [{ sessionKey: parent, entry: {} }, { sessionKey: owner, entry }], getSessionEntryAsync: async () => entry } },
        system: {
          runCommandWithTimeout: async (argv) => {
            if (argv[1] === "openclaw" && argv[2] === "enlist-publication") { enlisted = true; return { code: 0, stdout: "" }; }
            if (argv[1] !== "status") return { code: 0, stdout: "" };
            const pullRequest = enlisted ? { url: published.url, number: 7, state: "open" } : undefined;
            statusRuns.push(argv);
            await held;
            return { code: 0, stdout: JSON.stringify({ task: { folder, repos: [{ repo: "widget", path: worktree, branch: "openclaw/task", ...(pullRequest ? { pullRequest } : {}) }] } }) };
          },
        },
      },
      session: { controls: { registerSessionAction: (a) => actions.set(a.id, a), registerControlUiDescriptor() {} } },
      registerGatewayMethod() {}, registerHttpRoute() {}, on() {}, logger: {},
    });
    const read = () => actions.get("collection").handler({ agentId: "main", sessionKey: parent, payload: {} });
    // A refresh is reading status when the publication lands.
    const before = read();
    await turns();
    assert.equal(statusRuns.length, 1);
    const handlers = new Map();
    registerPublicationBridge({ registerGatewayMethod: (name, handler) => handlers.set(name, handler) }, { stateDir: dir, getSessionEntry: async () => entry, run: async () => ({ code: 1 }), dispatch: async () => ({ ok: true, payload: published }) });
    await handlers.get("wtc.github.confirm")({ params: { sessionKey: owner, requestId: "request", requestDigest: "digest" }, respond() {} });
    // The next refresh enlists it, then reads status of its own.
    const after = read();
    await turns();
    assert.equal(enlisted, true);
    assert.equal(statusRuns.length, 2, "the refresh that enlisted does not join the earlier run");
    release();
    const [a, b] = await Promise.all([before, after]);
    assert.equal(a.result.repos[0].pullRequest, undefined);
    assert.equal(b.result.repos[0].pullRequest?.url, published.url);
  } finally {
    release?.();
    rmSync(dir, { recursive: true, force: true });
  }
});

test("a refresh after a service change does not join an earlier status run; reading logs changes nothing", async () => {
  const { mkdirSync, mkdtempSync, rmSync } = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const state = mkdtempSync(path.join(os.tmpdir(), "taba-status-svc-"));
  mkdirSync(path.join(state, "wtc/ad-hoc/9-x"), { recursive: true });
  let release;
  try {
    const held = new Promise((r) => { release = r; });
    const { collection, act, statusCalls } = register(one, async (argv) => { await held; return { code: 0, stdout: statusOf(argv[2], "/worktrees/w1"), stderr: "" }; },
      async () => ({ code: 0, stdout: "", stderr: "" }), state);
    const pending = [collection("agent:main:c")];
    await turns();
    assert.equal(statusCalls.length, 1);
    assert.equal((await act("svc-logs", "agent:main:c", { group: "site/web" })).ok, true);
    pending.push(collection("agent:main:c"));
    await turns();
    assert.equal(statusCalls.length, 1, "reading logs changes nothing status reads");
    assert.equal((await act("svc", "agent:main:c", { op: "up" })).ok, true);
    pending.push(collection("agent:main:c"));
    await turns();
    assert.equal(statusCalls.length, 2, "the refresh after starting services reads status afresh");
    release();
    for (const r of await Promise.all(pending)) assert.deepEqual(statusWarnings(r), []);
  } finally {
    release?.();
    rmSync(state, { recursive: true, force: true });
  }
});

test("a publish confirmation that enlists right away reports the change", async () => {
  const { mkdirSync, mkdtempSync, rmSync, symlinkSync } = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const { registerPublicationBridge } = await import("../publication.js");
  const dir = mkdtempSync(path.join(os.tmpdir(), "taba-status-confirm-"));
  try {
    const worktree = path.join(dir, "worktrees/widget/task"), folder = path.join(dir, "wtc/ad-hoc/task");
    mkdirSync(path.join(worktree, ".git"), { recursive: true });
    mkdirSync(folder, { recursive: true });
    symlinkSync(worktree, path.join(folder, "widget"));
    const entry = { projectId: "widget", workspaceDir: worktree, worktree: { branch: "openclaw/task" } };
    const published = { status: "published", url: "https://github.com/example/widget/pull/7", branch: "topic" };
    for (const code of [0, 1]) {
      let changes = 0, enlistedWhenTold = null;
      const handlers = new Map();
      let enlisted = false;
      registerPublicationBridge({ registerGatewayMethod: (name, handler) => handlers.set(name, handler) }, {
        stateDir: dir, getSessionEntry: async () => entry,
        run: async () => { enlisted = code === 0; return { code }; },
        dispatch: async () => ({ ok: true, payload: published }),
        onChange: () => { changes++; enlistedWhenTold = enlisted; },
      });
      let reply;
      await handlers.get("wtc.github.confirm")({ params: { sessionKey: "agent:main:repo:widget", requestId: "r", requestDigest: "d" }, respond: (ok, payload) => { reply = payload; } });
      assert.equal(reply.tracking.state, code === 0 ? "enlisted" : "pending");
      assert.equal(changes, 1, `told once whatever the outcome (exit ${code})`);
      assert.equal(enlistedWhenTold, code === 0);
    }
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("a refresh after a checkout restore settles does not join an earlier status run", async () => {
  const { mkdirSync, mkdtempSync, rmSync } = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const { RESTORE_METHOD } = await import("../restore.js");
  const dir = mkdtempSync(path.join(os.tmpdir(), "taba-status-restore-"));
  let release;
  try {
    // The checkout is back already: the restore settles without dispatching.
    const worktree = path.join(dir, "w1");
    mkdirSync(path.join(worktree, ".git"), { recursive: true });
    const owner = { sessionKey: "agent:main:c:repo:w1", entry: { parentSessionKey: "agent:main:c", projectId: "site", worktree: { id: "w1", branch: "openclaw/9-x" }, workspaceDir: worktree } };
    const entries = [{ sessionKey: "agent:main:c", entry: {} }, owner];
    const held = new Promise((r) => { release = r; });
    const { collection, methods, statusCalls } = register(entries, async (argv) => { await held; return { code: 0, stdout: statusOf(argv[2], worktree), stderr: "" }; });
    const pending = [collection("agent:main:c")];
    await turns();
    assert.equal(statusCalls.length, 1);
    let reply;
    await methods.get(RESTORE_METHOD)({ params: { agentId: "main", sessionKey: "agent:main:c", ownerSessionKey: owner.sessionKey, key: "k" }, respond: (ok, payload) => { reply = payload; } });
    assert.equal(reply.status, "refused");
    pending.push(collection("agent:main:c"));
    await turns();
    assert.equal(statusCalls.length, 2, "the refresh after the restore reads status afresh");
    release();
    for (const r of await Promise.all(pending)) assert.deepEqual(statusWarnings(r), []);
  } finally {
    release?.();
    rmSync(dir, { recursive: true, force: true });
  }
});

// The panel is drawn from what is known while a slow status run is still
// asking the forges, and a run that fails keeps it.

test("a refresh that outlasts its wait shows the last known status, and a follow-up read joins the run in flight", async (t) => {
  const run = controlled();
  const { collection, statusCalls } = register(one, run.status);
  const first = collection("agent:main:c");
  await turns();
  run.answer(ok({ ahead: 2, dirty: 1, pullRequest: { number: 7, state: "open" } }));
  const complete = await first;
  assert.equal(complete.statusRead.state, "complete");
  assert.equal(complete.repos[0].pullRequest.state, "open");

  t.mock.timers.enable({ apis: ["setTimeout"] });
  const slow = collection("agent:main:c");
  await turns();
  assert.equal(statusCalls.length, 2);
  t.mock.timers.tick(STATUS_WAIT_MS);
  const early = await slow;
  assert.equal(early.statusRead.state, "refreshing");
  assert.equal(early.statusRead.at, complete.statusRead.at, "says how old what it shows is");
  assert.deepEqual(statusWarnings(early), []);
  assert.equal(early.repos[0].branch, "openclaw/9-x");
  assert.equal(early.repos[0].ahead, 2);
  assert.equal(early.repos[0].dirty, 1);
  assert.equal(early.repos[0].pullRequest.state, "open", "the last known pull request stays while it is refreshed");
  assert.equal(early.repos[0].pullRequestUnknown, undefined);

  // The follow-up joins the run in flight rather than starting another.
  const follow = collection("agent:main:c", { follow: true });
  await turns();
  assert.equal(statusCalls.length, 2);
  run.answer(ok({ ahead: 2, pullRequest: { number: 7, state: "merged" } }));
  const filled = await follow;
  assert.equal(filled.statusRead.state, "complete");
  assert.equal(filled.repos[0].pullRequest.state, "merged");

  // A follow-up after the run settled reads its outcome without a new run.
  const again = await collection("agent:main:c", { follow: true });
  assert.equal(statusCalls.length, 2);
  assert.equal(again.statusRead.state, "complete");
  assert.equal(again.repos[0].pullRequest.state, "merged");
});

test("a first refresh that outlasts its wait draws the repositories from their sessions, marked pending", async (t) => {
  const run = controlled();
  const { entries, ok } = await onDisk(t);
  const { collection, statusCalls } = register(entries, run.status);
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const slow = collection("agent:main:c");
  await turns();
  t.mock.timers.tick(STATUS_WAIT_MS);
  const early = await slow;
  assert.equal(early.statusRead.state, "refreshing");
  assert.equal(early.statusRead.at, null);
  assert.equal(early.repos.length, 1);
  assert.equal(early.repos[0].branch, "openclaw/9-x");
  assert.equal(early.repos[0].error, "status pending");
  assert.deepEqual(statusWarnings(early), []);
  run.answer(ok({ pullRequest: { number: 7, state: "open" } }));
  const filled = await collection("agent:main:c", { follow: true });
  assert.equal(statusCalls.length, 1);
  assert.equal(filled.statusRead.state, "complete");
  assert.equal(filled.repos[0].error, undefined);
  assert.equal(filled.repos[0].pullRequest.number, 7);
});

test("a status run that times out after a good one keeps what is known and marks pull request state unknown", async () => {
  for (const [label, failure, want] of [
    ["timeout", { code: 124, stdout: "", stderr: "", termination: "timeout", signal: "SIGKILL", killed: true }, "wtc status timed out after 60 s"],
    ["failure", { code: 2, stdout: "", stderr: "boom" }, "wtc status failed (exit 2): boom"],
  ]) {
    const answers = [ok({ ahead: 2, unpublished: 1, pullRequest: { number: 7, state: "open", checks: "success" } }), failure];
    const { collection } = register(one, async () => answers.shift());
    const known = await collection("agent:main:c");
    const r = await collection("agent:main:c");
    assert.equal(r.statusRead.state, "failed", label);
    assert.equal(r.statusRead.at, known.statusRead.at, label);
    assert.deepEqual(statusWarnings(r), [want], label);
    assert.equal(r.repos[0].error, undefined, `${label}: the checkout keeps its known state`);
    assert.equal(r.repos[0].branch, "openclaw/9-x", label);
    assert.equal(r.repos[0].ahead, 2, label);
    assert.equal(r.repos[0].unpublished, 1, label);
    assert.equal(r.repos[0].pullRequest.number, 7, `${label}: the last known pull request is not taken for none`);
    assert.equal(r.repos[0].pullRequestUnknown, want, label);
  }
});

test("a status run that fails with nothing known yet still reads as unavailable", async (t) => {
  const { entries } = await onDisk(t);
  const { collection } = register(entries, async () => ({ code: 124, stdout: "", stderr: "", termination: "timeout" }));
  const r = await collection("agent:main:c");
  assert.equal(r.statusRead.state, "failed");
  assert.equal(r.statusRead.at, null);
  assert.equal(r.repos[0].error, "status unavailable");
  assert.equal(r.repos[0].pullRequestUnknown, undefined);
});

test("a follow-up read starts a run when what it would read is stale", async () => {
  const answers = [];
  const { collection, act, statusCalls } = register(one, async () => answers.shift() ?? ok(), async () => ({ code: 0, stdout: "{}", stderr: "" }));
  await collection("agent:main:c");
  assert.equal(statusCalls.length, 1);
  // A catch-up changed what status reads: the earlier outcome is not current.
  assert.equal((await act("catch-up", one[1].sessionKey)).ok, true);
  const r = await collection("agent:main:c", { follow: true });
  assert.equal(statusCalls.length, 2);
  assert.equal(r.statusRead.state, "complete");
});

test("the next action waits for the whole status run, however long it takes", async (t) => {
  const run = controlled();
  const { act, statusCalls } = register(one, run.status);
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let settled = false;
  const next = act("next", "agent:main:c", { ownerSessionKey: one[1].sessionKey, key: "none" }).finally(() => { settled = true; });
  await turns();
  t.mock.timers.tick(STATUS_WAIT_MS * 4);
  await turns();
  assert.equal(statusCalls.length, 1);
  assert.equal(settled, false, "a recheck before acting is never answered from what was known");
  run.answer(ok());
  await next;
});

test("a recheck before acting that fails refuses the step, even with a good status known", async () => {
  const step = { key: "k", step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], available: true };
  const answers = [ok({ behind: 2, next: step }), { code: 124, stdout: "", stderr: "", termination: "timeout" }];
  const others = [];
  const { collection, act } = register(one, async () => answers.shift(), async (argv) => { others.push(argv[1]); return { code: 0, stdout: "{}", stderr: "" }; });
  const known = await collection("agent:main:c");
  assert.equal(known.repos[0].next.key, "k");
  const r = await act("next", "agent:main:c", { ownerSessionKey: one[1].sessionKey, key: "k" });
  assert.equal(r.ok, false);
  assert.ok(!others.includes("catch-up"), "no catch-up runs on what was known");
  // The view still keeps what it knew after that failure.
  answers.push({ code: 124, stdout: "", stderr: "", termination: "timeout" });
  const view = await collection("agent:main:c");
  assert.equal(view.statusRead.state, "failed");
  assert.equal(view.repos[0].next.key, "k");
});

test("only a complete read is looked at by the pull request watch", async (t) => {
  const { mkdtempSync, readFileSync, rmSync } = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const dir = mkdtempSync(path.join(os.tmpdir(), "taba-status-watch-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  t.mock.timers.enable({ apis: ["Date"], now: 1_000_000 });
  const answers = [ok({ pullRequest: { number: 7, state: "open" } }), { code: 124, stdout: "", stderr: "", termination: "timeout" }, ok({ pullRequest: { number: 7, state: "open" } })];
  const { collection } = register(one, async () => answers.shift(), undefined, dir);
  const seen = () => JSON.parse(readFileSync(path.join(dir, "plugins", "wtc", "pull-requests.json"), "utf8"))["main agent:main:c"].at;
  await collection("agent:main:c");
  assert.equal(seen(), 1_000_000);
  t.mock.timers.tick(1000);
  assert.equal((await collection("agent:main:c")).statusRead.state, "failed");
  assert.equal(seen(), 1_000_000, "a read of what was known is not an observation");
  t.mock.timers.tick(1000);
  await collection("agent:main:c");
  assert.equal(seen(), 1_002_000);
});

test("a collection whose worker's run fails while its own completes reads as failed, and only the worker's pull requests are unknown", async () => {
  const entries = [{ sessionKey: "agent:main:s", entry: {} }, child("agent:main:s", "9-x", "w3"), child("agent:main:s", "9-x--worker", "w4")];
  let workerFails = false;
  const { collection } = register(entries, async (argv) => {
    if (argv[2] === "9-x") return { code: 0, stdout: statusOf("9-x", "/worktrees/w3", { pullRequest: { number: 7, state: "open" } }), stderr: "" };
    return workerFails ? { code: 2, stdout: "", stderr: "boom" } : { code: 0, stdout: statusOf("9-x--worker", "/worktrees/w4", { pullRequest: { number: 8, state: "open" } }), stderr: "" };
  });
  await collection("agent:main:s");
  workerFails = true;
  const r = await collection("agent:main:s");
  assert.equal(r.statusRead.state, "failed");
  assert.deepEqual(statusWarnings(r), ["wtc status failed (exit 2): boom"]);
  assert.equal(r.repos[0].pullRequest.number, 7);
  assert.equal(r.repos[0].pullRequestUnknown, undefined);
  assert.equal(r.subSessions[0].repos[0].pullRequest.number, 8);
  assert.equal(r.subSessions[0].repos[0].pullRequestUnknown, "wtc status failed (exit 2): boom");
});

test("a recheck before acting refuses the step when any run it waited for failed", async () => {
  const step = { key: "k", step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], available: true };
  const entries = [{ sessionKey: "agent:main:s", entry: {} }, child("agent:main:s", "9-x", "w3"), child("agent:main:s", "9-x--worker", "w4")];
  let workerFails = false;
  const others = [];
  const { collection, act } = register(entries, async (argv) => {
    if (argv[2] === "9-x") return { code: 0, stdout: statusOf("9-x", "/worktrees/w3", { behind: 2, next: step }), stderr: "" };
    return workerFails ? { code: 2, stdout: "", stderr: "boom" } : { code: 0, stdout: statusOf("9-x--worker", "/worktrees/w4"), stderr: "" };
  }, async (argv) => { others.push(argv[1]); return { code: 0, stdout: "{}", stderr: "" }; });
  assert.equal((await collection("agent:main:s")).statusRead.state, "complete");
  workerFails = true;
  // The collection's own checkout reads well, with its step: only the
  // incomplete read refuses it.
  const r = await act("next", "agent:main:s", { ownerSessionKey: entries[1].sessionKey, key: "k" });
  assert.equal(r.ok, false);
  assert.ok(!others.includes("catch-up"));
});

test("a read that shows known checkouts beside ones without any is as old as the known ones", async () => {
  const entries = [{ sessionKey: "agent:main:s", entry: {} }, child("agent:main:s", "9-x", "w3"), child("agent:main:s", "9-x--worker", "w4")];
  let fail = false;
  const { collection } = register(entries, async (argv) => {
    if (argv[2] === "9-x") return fail ? { code: 2, stdout: "", stderr: "boom" } : { code: 0, stdout: statusOf("9-x", "/worktrees/w3"), stderr: "" };
    return { code: 2, stdout: "", stderr: "worker boom" };
  });
  const first = await collection("agent:main:s");
  assert.equal(first.statusRead.state, "failed", "the worker has never been read");
  assert.ok(Number.isFinite(first.statusRead.at), "the collection's own read gives the time");
  fail = true;
  const second = await collection("agent:main:s");
  assert.equal(second.statusRead.at, first.statusRead.at);
});

test("a read says a run is still going even when another of its runs failed, and how old what it shows is", async (t) => {
  const entries = [{ sessionKey: "agent:main:s", entry: {} }, child("agent:main:s", "9-x", "w3"), child("agent:main:s", "9-x--worker", "w4")];
  const run = controlled();
  let fails = false;
  const { collection } = register(entries, async (argv) => {
    if (argv[2] === "9-x") return fails ? { code: 2, stdout: "", stderr: "boom" } : { code: 0, stdout: statusOf("9-x", "/worktrees/w3"), stderr: "" };
    return run.status();
  });
  t.mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_000_000 });
  const first = collection("agent:main:s");
  await turns();
  run.answer({ code: 0, stdout: statusOf("9-x--worker", "/worktrees/w4"), stderr: "" });
  const known = await first;
  assert.deepEqual([known.statusRead.state, known.statusRead.refreshing, known.statusRead.ageMs], ["complete", false, 0]);
  t.mock.timers.tick(7000);
  fails = true;
  // The collection's own run fails; the worker's, which follows it, is slow.
  const slow = collection("agent:main:s");
  await turns();
  t.mock.timers.tick(STATUS_WAIT_MS);
  const early = await slow;
  assert.equal(early.statusRead.state, "failed");
  assert.equal(early.statusRead.refreshing, true, "a view follows up on the run still going");
  assert.equal(early.statusRead.ageMs, 7000 + STATUS_WAIT_MS);
  run.answer({ code: 0, stdout: statusOf("9-x--worker", "/worktrees/w4"), stderr: "" });
  await turns();
  const later = await collection("agent:main:s", { follow: true });
  assert.equal(later.statusRead.state, "failed");
  assert.equal(later.statusRead.refreshing, false);
});

test("a run that started before a change is not what a later read knows", async (t) => {
  const { entries, ok } = await onDisk(t);
  const held = [];
  let calls = 0;
  const fail = { code: 2, stdout: "", stderr: "boom" };
  const { collection, act } = register(entries, async () => {
    calls++;
    if (calls === 1) return ok({ ahead: 1 });
    if (calls === 2 || calls === 3) return new Promise((resolve) => held.push(resolve));
    return fail;
  }, async () => ({ code: 0, stdout: "{}", stderr: "" }));
  assert.equal((await collection("agent:main:c")).repos[0].ahead, 1);
  t.mock.timers.enable({ apis: ["setTimeout"] });
  // A slow run is going when a catch-up changes what status reads.
  const before = collection("agent:main:c");
  await turns();
  t.mock.timers.tick(STATUS_WAIT_MS);
  assert.equal((await before).repos[0].ahead, 1);
  assert.equal((await act("catch-up", entries[1].sessionKey)).ok, true);
  // What was read before the catch-up is not shown as known after it.
  const after = collection("agent:main:c");
  await turns();
  held[1](fail);
  const failed = await after;
  assert.equal(failed.statusRead.state, "failed");
  assert.equal(failed.repos[0].error, "status unavailable");
  assert.equal(failed.repos[0].ahead, undefined);
  // Nor does the slow run, settling now with what it read before, become it.
  held[0](ok({ ahead: 5 }));
  await turns();
  const later = await collection("agent:main:c");
  assert.equal(later.statusRead.state, "failed");
  assert.equal(later.repos[0].error, "status unavailable");
  assert.equal(later.repos[0].ahead, undefined);
});

const PROFILE = { schema: 1, outcome: "complete", wall_ms: 58000, phases: { fetch_ms: 0, git_ms: 6000, forge_ms: 49000, builds_ms: 0, services_ms: 3000, publish_ms: 0, other_ms: 0 }, forge_calls: [{ kind: "pr", client: "gh", count: 23, failed: 0, total_ms: 48000, max_ms: 7000 }], budget: { admitted: 0, deferred: 0, skipped: 0, rate_limited: 0, cached: 0 }, waits: { admissions: 0, admission_ms: 0, locks: 0, lock_ms: 0 } };
const profiled = (name, path) => JSON.stringify({ [name]: { repos: [{ repo: "site", path, branch: `openclaw/${name}` }], profile: PROFILE } });

test("a read carries each run's profile and the plugin's account of it, with counts and durations only", async () => {
  const run = controlled();
  const { collection } = register(one, run.status);
  const first = collection("agent:main:c");
  const second = collection(one[1].sessionKey);
  await turns();
  run.answer({ code: 0, stdout: profiled("9-x", "/worktrees/w1"), stderr: "" });
  const [a, b] = await Promise.all([first, second]);
  for (const r of [a, b]) {
    assert.equal(r.statusProfile.schema, 1);
    assert.equal(r.statusProfile.runs.length, 1);
    const [only] = r.statusProfile.runs;
    assert.equal(only.role, "collection");
    assert.equal(only.outcome, "complete");
    assert.deepEqual(only.profile, PROFILE, "the CLI's profile passes through unchanged");
    assert.ok(Number.isFinite(only.runMs) && only.runMs >= 0);
    assert.ok(Number.isFinite(only.queuedMs) && only.queuedMs >= 0);
    assert.equal(only.concurrent, 1);
    const host = r.statusProfile.gateway.host;
    assert.ok(host.cpuCount > 0);
    assert.ok(host.loadAverage === null || (host.loadAverage.length === 3 && host.loadAverage.every(Number.isFinite)));
    const text = JSON.stringify(r.statusProfile);
    for (const secret of ["9-x", "site", "/worktrees", "openclaw/", "agent:main"]) assert.ok(!text.includes(secret), secret);
  }
  assert.deepEqual([a.statusProfile.runs[0].how, b.statusProfile.runs[0].how].sort(), ["joined", "started"], "one read started the run, the other joined it");
  assert.equal(b.statusProfile.gateway.started, 1);
  assert.equal(b.statusProfile.gateway.joined, 1);
  assert.equal(b.statusProfile.gateway.inFlight, 0, "nothing is running once both settled");
});

test("a follow-up read that reuses a run says so, and a failed run carries no profile", async () => {
  let fail = false;
  const { collection } = register(one, async () => (fail ? { code: 124, stdout: "", stderr: "", termination: "timeout" } : { code: 0, stdout: profiled("9-x", "/worktrees/w1"), stderr: "" }));
  await collection("agent:main:c");
  const reused = await collection("agent:main:c", { follow: true });
  assert.equal(reused.statusProfile.runs[0].how, "reused");
  assert.equal(reused.statusProfile.gateway.reused, 1);
  fail = true;
  const failed = await collection("agent:main:c");
  const [r] = failed.statusProfile.runs;
  assert.equal(r.how, "started");
  assert.equal(r.outcome, "failed");
  assert.equal(r.profile, null, "a failed run does not borrow the last good run's profile");
  assert.ok(Number.isFinite(r.runMs));
});

test("status runs of different collections in flight at once are counted on each", async () => {
  const entries = [
    { sessionKey: "agent:main:a", entry: {} }, child("agent:main:a", "1-a", "wa"),
    { sessionKey: "agent:main:b", entry: {} }, child("agent:main:b", "2-b", "wb"),
    { sessionKey: "agent:main:c", entry: {} }, child("agent:main:c", "3-c", "wc"),
  ];
  const run = controlled();
  const { collection, statusCalls } = register(entries, run.status);
  const reads = ["agent:main:a", "agent:main:b", "agent:main:c"].map((k) => collection(k));
  while (statusCalls.length < 3) await turns(1);
  const names = statusCalls.map((c) => c.argv[2]);
  for (const name of names) run.answer({ code: 0, stdout: statusOf(name, `/worktrees/w${name.slice(-1)}`), stderr: "" });
  const results = await Promise.all(reads);
  for (const r of results) assert.equal(r.statusProfile.runs[0].concurrent, 3);
});

test("a worker's run queued behind the collection's says how long it queued, and one still going has no run time yet", async (t) => {
  const entries = [{ sessionKey: "agent:main:s", entry: {} }, child("agent:main:s", "9-x", "w3"), child("agent:main:s", "9-x--worker", "w4")];
  const run = controlled();
  const { collection, statusCalls } = register(entries, run.status);
  t.mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_000_000 });
  const read = collection("agent:main:s");
  await turns();
  assert.equal(statusCalls.length, 1);
  t.mock.timers.tick(2000);
  run.answer({ code: 0, stdout: statusOf("9-x", "/worktrees/w3"), stderr: "" });
  await turns();
  assert.equal(statusCalls.length, 2, "the worker's run starts once the collection's settles");
  t.mock.timers.tick(STATUS_WAIT_MS - 2000);
  const r = await read;
  const [own, worker] = r.statusProfile.runs;
  assert.deepEqual({ ...own, profile: undefined }, { role: "collection", how: "started", queuedMs: 0, outcome: "complete", runMs: 2000, concurrent: 1, profile: undefined });
  assert.deepEqual(worker, { role: "worker", how: "started", queuedMs: 2000, outcome: "refreshing", runMs: null, concurrent: 1, profile: null });
  assert.equal(r.statusProfile.gateway.inFlight, 1);
  run.answer({ code: 0, stdout: statusOf("9-x--worker", "/worktrees/w4"), stderr: "" });
  await turns();
});

test("a fresh recheck beside a run of the same command line counts both as in flight", async () => {
  let release;
  const held = new Promise((r) => { release = r; });
  const { collection, act, statusCalls } = register(one, async (argv) => { await held; return { code: 0, stdout: statusOf(argv[2], "/worktrees/w1"), stderr: "" }; });
  const refresh = collection("agent:main:c");
  await turns();
  const next = act("next", "agent:main:c", { ownerSessionKey: one[1].sessionKey, key: "none" });
  await turns();
  assert.equal(statusCalls.length, 2);
  release();
  const r = await refresh;
  await next;
  assert.equal(r.statusProfile.runs[0].concurrent, 2, "the recheck's run overlapped the refresh's");
  assert.equal(r.statusProfile.gateway.started, 2);
});

test("a read of a run still going carries the step its collector wrote last, and the run's file goes when it settles (#245)", async (t) => {
  const { appendFileSync, existsSync, mkdtempSync, rmSync } = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const stateDir = mkdtempSync(path.join(os.tmpdir(), "taba-status-progress-"));
  t.after(() => rmSync(stateDir, { recursive: true, force: true }));
  const run = controlled();
  let file;
  const { collection } = register(one, (argv, options) => {
    file = options.env.TABA_STATUS_PROGRESS_FILE;
    appendFileSync(file, '{"message":"Checking remote refs"}\n{"message":"Collected pull request facts 2/5"}\n{"mess');
    return run.status();
  }, undefined, stateDir);
  t.mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_000_000 });
  const slow = collection("agent:main:c");
  await turns();
  t.mock.timers.tick(STATUS_WAIT_MS);
  const early = await slow;
  assert.ok(file.startsWith(path.join(stateDir, "plugins") + path.sep));
  assert.deepEqual(early.statusRead.progress, { message: "Collected pull request facts 2/5", elapsedMs: STATUS_WAIT_MS });
  run.answer(ok());
  await turns();
  const later = await collection("agent:main:c", { follow: true });
  assert.equal(later.statusRead.state, "complete");
  assert.equal(later.statusRead.progress, undefined);
  assert.equal(existsSync(file), false);
});

test("a run without a progress file reports no progress while it goes (#245)", async (t) => {
  const run = controlled();
  const { collection, statusCalls } = register(one, run.status, undefined, "/dev/null/state");
  t.mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_000_000 });
  const slow = collection("agent:main:c");
  await turns();
  t.mock.timers.tick(STATUS_WAIT_MS);
  const early = await slow;
  assert.equal(statusCalls[0].options.env.TABA_STATUS_PROGRESS_FILE, undefined);
  assert.equal(early.statusRead.state, "refreshing");
  assert.equal(early.statusRead.progress, undefined);
  run.answer(ok());
});

test("a progress file that cannot be removed does not fail the status read (#245)", async (t) => {
  const { mkdirSync, mkdtempSync, rmSync } = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const stateDir = mkdtempSync(path.join(os.tmpdir(), "taba-status-progress-"));
  t.after(() => rmSync(stateDir, { recursive: true, force: true }));
  const { collection } = register(one, async (argv, options) => {
    mkdirSync(path.join(options.env.TABA_STATUS_PROGRESS_FILE, "blocked"), { recursive: true });
    return ok();
  }, undefined, stateDir);
  const read = await collection("agent:main:c");
  assert.equal(read.statusRead.state, "complete");
  assert.deepEqual(statusWarnings(read), []);
});
