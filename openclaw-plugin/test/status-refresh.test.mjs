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
const register = (entries, status) => {
  const actions = new Map();
  const statusCalls = [];
  plugin.register({
    pluginConfig: { pullRequestPollMinutes: 0, pullRequestEvents: "off" },
    runtime: {
      state: { resolveStateDir: () => "/nonexistent" },
      agent: { session: { listSessionEntriesAsync: async () => entries, getSessionEntryAsync: async () => undefined } },
      system: {
        runCommandWithTimeout: async (argv, options) => {
          if (argv[1] !== "status") return { code: 0, stdout: "", stderr: "" };
          statusCalls.push({ argv, options });
          return status(argv, options);
        },
      },
    },
    session: { controls: { registerSessionAction: (a) => actions.set(a.id, a), registerControlUiDescriptor() {} } },
    registerHttpRoute() {},
    on() {},
    logger: {},
  });
  const collection = async (sessionKey) => (await actions.get("collection").handler({ sessionKey, agentId: "main", payload: {} })).result;
  return { collection, statusCalls };
};

const one = [{ sessionKey: "agent:main:c", entry: {} }, child("agent:main:c", "9-x", "w1")];
const statusOf = (name, path) => JSON.stringify({ [name]: { repos: [{ repo: "site", path, branch: `openclaw/${name}` }] } });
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
  const { collection, statusCalls } = register(one, async (argv) => { await held; return { code: 0, stdout: statusOf(argv[2], "/worktrees/w1"), stderr: "" }; });
  const first = collection("agent:main:c");
  const second = collection(one[1].sessionKey);
  while (statusCalls.length === 0) await new Promise(setImmediate);
  for (let i = 0; i < 5; i++) await new Promise(setImmediate);
  assert.equal(statusCalls.length, 1, "the second refresh waits for the run in flight");
  release();
  const results = await Promise.all([first, second]);
  for (const r of results) {
    assert.deepEqual(statusWarnings(r), []);
    assert.equal(r.repos[0].branch, "openclaw/9-x");
  }
  // Each refresh gets its own copy of what the run said.
  assert.notEqual(results[0].repos[0], results[1].repos[0]);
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
