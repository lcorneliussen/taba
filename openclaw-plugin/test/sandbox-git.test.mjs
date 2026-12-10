// The gateway's git service for sandboxes, without a gateway.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, rmSync, statSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { parseCgiHead, projectionWorktreeId, startSandboxGit, uploadPackConfig } from "../sandbox-git.js";

test("a sandbox's workspace names the managed worktree it projects", () => {
  assert.equal(projectionWorktreeId("/home/node/.openclaw/worktree-projections/ee0ae31d-cf9a/workspace"), "ee0ae31d-cf9a");
  assert.equal(projectionWorktreeId("/home/node/.openclaw/workspaces/dev"), null);
  assert.equal(projectionWorktreeId("/x/worktree-projections/../workspace"), null);
  assert.equal(projectionWorktreeId(undefined), null);
});

test("upload-pack shows origin, tags and the collection's branches, and nothing else", () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "wtc-sandbox-git-"));
  try {
    const git = (...args) => execFileSync("git", ["-C", dir, ...args], { encoding: "utf8", env: { ...process.env, GIT_CONFIG_GLOBAL: "/dev/null" } });
    git("init", "-q", "-b", "main");
    git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init");
    for (const ref of ["refs/heads/openclaw/ours", "refs/heads/openclaw/ours--a", "refs/heads/openclaw/theirs", "refs/remotes/origin/main", "refs/tags/v1", "refs/openclaw/snapshots/x"]) {
      git("update-ref", ref, "HEAD");
    }
    const env = { ...process.env, GIT_CONFIG_GLOBAL: "/dev/null", ...uploadPackConfig(new Set(["openclaw/ours"])) };
    // What http-backend runs. (A local ls-remote would drop the config.)
    const shown = execFileSync("git", ["upload-pack", "--advertise-refs", "--stateless-rpc", dir], { encoding: "utf8", env })
      .split("\n").map((l) => l.slice(4).split("\0")[0].split(" ")[1]).filter(Boolean).sort();
    assert.deepEqual(shown, ["refs/heads/openclaw/ours", "refs/remotes/origin/main", "refs/tags/v1"]);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("a CGI response's status, headers and body", () => {
  const head = parseCgiHead(Buffer.from("Status: 403 Forbidden\r\nContent-Type: text/plain\r\n\r\nno"));
  assert.deepEqual([head.status, head.headers["Content-Type"]], [403, "text/plain"]);
  assert.equal(parseCgiHead(Buffer.from("Content-Type: x\r\n")), null);
  const plain = parseCgiHead(Buffer.from("Content-Type: x\n\nbody"));
  assert.deepEqual([plain.status, plain.bodyStart], [200, 17]);
});

test("a connection from no sandbox container is refused", async () => {
  const asked = [];
  const server = startSandboxGit({
    host: "127.0.0.1",
    port: 0,
    run: async (argv) => {
      asked.push(argv.join(" "));
      return { code: 0, stdout: JSON.stringify({ containers: [] }), stderr: "" };
    },
    openclaw: ["openclaw"],
    listSessionEntries: () => [],
    collectionOf: () => ({ children: [] }),
    worktreeOf: () => null,
  });
  try {
    await new Promise((resolve) => server.once("listening", resolve));
    const { port } = server.address();
    const r = await fetch(`http://127.0.0.1:${port}/api/info/refs?service=git-upload-pack`);
    assert.equal(r.status, 403);
    assert.match((await r.json()).error, /no sandbox container/);
    assert.ok(asked.every((a) => a === "openclaw sandbox list --json"), asked.join("; "));
  } finally {
    server.close();
  }
});

test("a sandbox container is served its session, cannot push, and delivers its branch", async () => {
  const asked = [];
  let inspected = 0;
  const server = startSandboxGit({
    host: "127.0.0.1",
    port: 0,
    run: async (argv, options) => {
      asked.push({ argv: argv.join(" "), cwd: options?.cwd });
      if (argv[1] === "sandbox") {
        return { code: 0, stdout: JSON.stringify({ containers: [{ containerName: "sbx-1", backendId: "docker", running: true, sessionKey: "agent:dev:required-session:x", workspaceDir: "/state/worktree-projections/w1/workspace" }] }), stderr: "" };
      }
      if (argv[0] === "docker") {
        inspected += 1;
        return { code: 0, stdout: "/sbx-1 127.0.0.1\n", stderr: "" };
      }
      if (argv[2] === "sandbox-session") return { code: 0, stdout: JSON.stringify({ branch: "openclaw/x", base: "main", head: "h" }), stderr: "" };
      if (argv[2] === "sandbox-deliver") return { code: 0, stdout: JSON.stringify({ branch: "openclaw/x", head: "c", commits: 1, merges: 0 }), stderr: "" };
      return { code: 1, stdout: "", stderr: "unexpected" };
    },
    cli: async () => "wtc", // taba:allow-wtc: the fallback to the old command name
    openclaw: ["openclaw"],
    listSessionEntries: async ({ agentId }) => (agentId === "dev" ? [
      { sessionKey: "s1", entry: { worktree: { id: "w1", branch: "openclaw/x" }, projectId: "api", workspaceDir: "/wt/api" } },
      { sessionKey: "s2", entry: { worktree: { id: "w2", branch: "openclaw/y" }, projectId: "api", workspaceDir: "/wt/other" } },
    ] : []),
    collectionOf: async () => ({ children: [] }),
    worktreeOf: (entry) => entry?.workspaceDir ?? null,
  });
  try {
    await new Promise((resolve) => server.once("listening", resolve));
    const base = `http://127.0.0.1:${server.address().port}`;
    const session = await (await fetch(`${base}/wtc/session`)).json();
    assert.deepEqual([session.repo, session.branch, session.repos], ["api", "openclaw/x", ["api"]]);
    assert.equal(asked.find((a) => a.argv.includes("sandbox-session")).cwd, "/wt/api");
    assert.match(asked.find((a) => a.argv.includes("sandbox-session")).argv, /^wtc openclaw sandbox-session$/); // taba:allow-wtc: the fallback to the old command name

    const push = await fetch(`${base}/api/info/refs?service=git-receive-pack`);
    assert.equal(push.status, 403);
    assert.match((await push.json()).error, /read-only/);
    assert.equal((await fetch(`${base}/web/info/refs?service=git-upload-pack`)).status, 404);

    const before = inspected;
    const delivered = await fetch(`${base}/wtc/deliver?commit=${"a".repeat(40)}`, { method: "POST", body: Buffer.from("bundle") });
    assert.equal(delivered.status, 200);
    const deliver = asked.find((a) => a.argv.includes("sandbox-deliver"));
    assert.match(deliver.argv, new RegExp(`--commit ${"a".repeat(40)} --bundle \\S+branch\\.bundle$`));
    assert.equal(deliver.cwd, "/wt/api");
    assert.match(deliver.argv, /^wtc openclaw sandbox-deliver /); // taba:allow-wtc: the fallback to the old command name
    assert.ok(inspected > before, "a delivery did not ask Docker again who the address is");
  } finally {
    server.close();
  }
});

// Discovery must not turn possession of a gateway URL into session authority.
test("discovery and privileged routes refuse an unknown or ambiguous worktree owner", async (t) => {
  const owner = { sessionKey: "s1", entry: { worktree: { id: "w1" }, projectId: "api", workspaceDir: "/fixture/api" } };
  for (const [name, entries] of [["unknown", []], ["ambiguous", [owner, { ...owner, sessionKey: "s2" }]]]) {
    await t.test(name, async () => {
      const commands = [];
      const server = startSandboxGit({
        host: "127.0.0.1", port: 0,
        run: async (argv) => {
          commands.push(argv);
          if (argv[0] === "openclaw") return { code: 0, stdout: JSON.stringify({ containers: [{ containerName: "sbx-1", backendId: "docker", running: true, sessionKey: "agent:dev:session:x", workspaceDir: "/fixture/worktree-projections/w1/workspace" }] }), stderr: "" };
          if (argv[0] === "docker") return { code: 0, stdout: "/sbx-1 127.0.0.1\n", stderr: "" };
          throw new Error("unauthorized session reached gateway metadata");
        },
        openclaw: ["openclaw"],
        projectsByAgent: { dev: ["platform"] },
        listSessionEntries: () => entries,
        collectionOf: () => { throw new Error("no unique session owner"); },
        worktreeOf: (entry) => entry?.workspaceDir,
      });
      try {
        await new Promise((resolve) => server.once("listening", resolve));
        for (const [method, route] of [["GET", "/wtc/projects"], ["GET", "/wtc/session"], ["GET", "/api/info/refs?service=git-upload-pack"], ["POST", "/wtc/deliver?commit=0"]]) {
          const response = await fetch(`http://127.0.0.1:${server.address().port}${route}`, { method });
          assert.equal(response.status, 403, `${method} ${route}`);
          assert.deepEqual(await response.json(), { error: "no single session owns this sandbox's worktree" });
        }
        assert.ok(commands.every((argv) => ["openclaw", "docker"].includes(argv[0])));
      } finally {
        server.close();
      }
    });
  }
});

function projectService(t, options = {}) {
  const commands = [];
  let agent = "dev";
  let sessionKey;
  const workspaceDir = options.workspaceDir ?? "/fixture/worktree-projections/w1/workspace";
  const server = startSandboxGit({
    host: "127.0.0.1", port: 0,
    openclaw: ["openclaw"],
    run: async (argv, opts) => {
      commands.push({ argv, opts });
      if (argv[0] === "openclaw") return { code: 0, stdout: JSON.stringify({ containers: [{ containerName: "sbx", backendId: "docker", running: true, sessionKey: sessionKey ?? `agent:${agent}:session:x`, workspaceDir }] }), stderr: "" };
      if (argv[0] === "docker") return { code: 0, stdout: "/sbx 127.0.0.1\n", stderr: "" };
      if (argv[2] === "sandbox-projects") return typeof options.metadata === "function" ? options.metadata(opts) : options.metadata ?? { code: 0, stdout: JSON.stringify({ projects: [{ name: "platform", harness: "https://github.com/example/harness.git", ref: "main", repos: [{ name: "web", remote: "https://github.com/example/web.git" }] }] }), stderr: "" };
      throw new Error("unexpected command");
    },
    listSessionEntries: () => [{ sessionKey: "s1", entry: { worktree: { id: "w1" }, projectId: "api", workspaceDir: "/fixture/api" } }],
    collectionOf: () => ({ children: [] }),
    worktreeOf: (entry) => entry?.workspaceDir,
    ...options,
  });
  t.after(() => server.close());
  return {
    server, commands,
    setAgent: (value) => { agent = value; },
    setSessionKey: (value) => { sessionKey = value; },
    url: async () => {
      await new Promise((resolve) => server.once("listening", resolve));
      return `http://127.0.0.1:${server.address().port}`;
    },
  };
}

test("project discovery is closed by default and invalid policies fail closed", async (t) => {
  for (const projectsByAgent of [undefined, {}, { dev: [] }, { dev: ["*"] }, { dev: ["../platform"] }, { dev: "platform" }, { dev: ["none"] }, { other: ["platform"] }, Object.create({ dev: ["platform"] })]) {
    await t.test(JSON.stringify(projectsByAgent), async (t) => {
      const fixture = projectService(t, { projectsByAgent });
      const response = await fetch(`${await fixture.url()}/wtc/projects?agentId=other&project=platform`, { headers: { "x-agent-id": "other" } });
      assert.equal(response.status, 403);
      assert.deepEqual(await response.json(), { error: "project discovery is not enabled for this agent" });
      assert.equal(fixture.commands.filter(({ argv }) => argv[0] === "taba").length, 0);
    });
  }
});

test("discovery uses only authenticated agent policy, stays read-only, and refreshes identity", async (t) => {
  const fixture = projectService(t, { projectsByAgent: { dev: ["platform"], admin: ["hidden"] } });
  const base = await fixture.url();
  const response = await fetch(`${base}/wtc/projects?agentId=admin&project=hidden&path=/fixture/secret`, { headers: { "x-agent-id": "admin" } });
  assert.equal(response.status, 200);
  assert.equal(response.headers.get("cache-control"), "no-store");
  assert.deepEqual((await response.json()).projects.map((p) => p.name), ["platform"]);
  const load = fixture.commands.find(({ argv }) => argv[0] === "taba");
  assert.deepEqual(load.argv, ["taba", "openclaw", "sandbox-projects", "--project", "platform"]);
  assert.equal(load.opts.cwd, "/fixture/api");
  assert.deepEqual(load.opts.env, { WTC_GATEWAY_GIT: "" });
  assert.equal((await fetch(`${base}/web/info/refs?service=git-upload-pack`)).status, 404, "metadata granted Git access outside the collection");
  assert.equal((await fetch(`${base}/wtc/projects`, { method: "POST" })).status, 404);
  fixture.setAgent("unlisted");
  assert.equal((await fetch(`${base}/wtc/projects`)).status, 403, "discovery reused the previous container identity");
  assert.equal(fixture.commands.filter(({ argv }) => argv[0] === "taba").length, 1);
});

// A conversation looks for its project before it has a collection.
test("discovery without a worktree cannot borrow session authority", async (t) => {
  const result = { projects: [{ name: "platform", harness: "https://github.com/example/harness.git", ref: "main", repos: [] }] };
  const fixture = projectService(t, {
    projectsByAgent: { dev: ["platform"], admin: ["hidden"] },
    workspaceDir: "/fixture/sandboxes/workspace-1",
    listSessionEntries: () => { throw new Error("discovery without a worktree needs no session owner"); },
    collectionOf: () => { throw new Error("discovery cannot borrow another session's collection"); },
    metadata: (opts) => {
      assert.deepEqual(readdirSync(opts.cwd), []);
      assert.equal(statSync(opts.cwd).mode & 0o777, 0o700);
      return { code: 0, stdout: JSON.stringify(result), stderr: "" };
    },
  });
  const base = await fixture.url();
  const spoof = "agentId=admin&project=hidden&sessionKey=agent:admin:session:x&agentOnly=true&op=projects";
  const response = await fetch(`${base}/wtc/projects?${spoof}`, { headers: { "x-agent-id": "admin", "x-session-key": "agent:admin:session:x" } });
  assert.equal(response.status, 200);
  assert.equal(response.headers.get("cache-control"), "no-store");
  assert.deepEqual(await response.json(), result, "discovery changed the response protocol");
  const load = fixture.commands.find(({ argv }) => argv[0] === "taba");
  assert.deepEqual(load.argv, ["taba", "openclaw", "sandbox-projects", "--project", "platform"]);
  assert.deepEqual(load.opts.env, { WTC_GATEWAY_GIT: "" });
  assert.match(path.basename(load.opts.cwd), /^wtc-projects-/);
  assert.equal(existsSync(load.opts.cwd), false, "the neutral directory outlived the request");
  for (const [method, route] of [
    ["GET", "/wtc/session"],
    ["GET", "/web/info/refs?service=git-upload-pack"],
    ["POST", "/web/git-upload-pack"],
    ["POST", "/web/git-receive-pack"],
    ["POST", "/wtc/deliver?commit=0"],
    ["POST", "/wtc/projects"],
    ["GET", "/wtc/projects/"],
    ["GET", "/wtc/projects/../session"],
  ]) {
    const refused = await fetch(`${base}${route}${route.includes("?") ? "&" : "?"}${spoof}`, {
      method,
      headers: { "x-agent-id": "admin", "x-session-key": "agent:admin:session:x", "content-type": "application/json" },
      ...(method === "POST" ? { body: JSON.stringify({ agentOnly: true, op: "projects", agentId: "admin" }) } : {}),
    });
    assert.equal(refused.status, 403, `${method} ${route}`);
    assert.deepEqual(await refused.json(), { error: "this sandbox works on no managed worktree" });
  }
  fixture.setAgent("unlisted");
  const denied = await fetch(`${base}/wtc/projects?${spoof}`);
  assert.equal(denied.status, 403);
  assert.deepEqual(await denied.json(), { error: "project discovery is not enabled for this agent" });
  assert.equal(fixture.commands.filter(({ argv }) => argv[0] === "taba").length, 1);
  fixture.setAgent("dev");
  assert.equal((await fetch(`${base}/wtc/projects`)).status, 200);
  const loads = fixture.commands.filter(({ argv }) => argv[0] === "taba");
  assert.equal(loads.length, 2);
  assert.notEqual(loads[0].opts.cwd, loads[1].opts.cwd, "requests shared a neutral directory");
  assert.ok(loads.every(({ opts }) => !existsSync(opts.cwd)));
});

test("discovery without a worktree is denied by default", async (t) => {
  for (const projectsByAgent of [undefined, {}, { dev: [] }, { other: ["platform"] }, Object.create({ dev: ["platform"] })]) {
    await t.test(JSON.stringify(projectsByAgent), async (t) => {
      const fixture = projectService(t, { projectsByAgent, workspaceDir: "/fixture/sandboxes/workspace-1" });
      const response = await fetch(`${await fixture.url()}/wtc/projects?agentId=other`, { headers: { "x-agent-id": "other" } });
      assert.equal(response.status, 403);
      assert.deepEqual(await response.json(), { error: "project discovery is not enabled for this agent" });
      assert.equal(fixture.commands.filter(({ argv }) => argv[0] === "taba").length, 0);
    });
  }
});

test("discovery removes its neutral directory on every metadata failure", async (t) => {
  for (const [name, metadata] of [
    ["nonzero command", { code: 1, stdout: "", stderr: "credential=secret /fixture/private-config" }],
    ["thrown runner", () => { throw new Error("credential=secret /fixture/private-config"); }],
    ["invalid JSON", { code: 0, stdout: "not JSON /fixture/private-config", stderr: "" }],
    ["unallowed project", { code: 0, stdout: '{"projects":[{"name":"hidden"}]}', stderr: "" }],
    ["invalid projects", { code: 0, stdout: '{"projects":null}', stderr: "" }],
  ]) {
    await t.test(name, async (t) => {
      const fixture = projectService(t, { projectsByAgent: { dev: ["platform"] }, workspaceDir: "/fixture/sandboxes/workspace-1", metadata });
      const response = await fetch(`${await fixture.url()}/wtc/projects`);
      assert.equal(response.status, 503);
      assert.equal(response.headers.get("cache-control"), "no-store");
      assert.deepEqual(await response.json(), { error: "gateway project metadata unavailable" });
      const loads = fixture.commands.filter(({ argv }) => argv[0] === "taba");
      assert.equal(loads.length, 1);
      assert.match(path.basename(loads[0].opts.cwd), /^wtc-projects-/);
      assert.equal(existsSync(loads[0].opts.cwd), false, "failure left a neutral directory behind");
    });
  }
});

test("project command failures and malformed or unallowed results disclose no diagnostics", async (t) => {
  for (const metadata of [
    { code: 1, stdout: "", stderr: "credential=secret /fixture/private-config" },
    { code: 0, stdout: "not JSON /fixture/private-config", stderr: "" },
    { code: 0, stdout: '{"projects":[{"name":"hidden"}]}', stderr: "" },
    { code: 0, stdout: '{"projects":null}', stderr: "" },
  ]) {
    await t.test(metadata.stdout, async (t) => {
      const fixture = projectService(t, { projectsByAgent: { dev: ["platform"] }, metadata });
      const response = await fetch(`${await fixture.url()}/wtc/projects`);
      assert.equal(response.status, 503);
      assert.deepEqual(await response.json(), { error: "gateway project metadata unavailable" });
    });
  }
});

test("discovery refuses missing or malformed authenticated agent identities with or without a worktree", async (t) => {
  for (const workspaceDir of ["/fixture/worktree-projections/w1/workspace", "/fixture/sandboxes/workspace-1"]) {
    for (const sessionKey of ["", "agent::session:x", "dev", "agent:dev:", "session:dev:x"]) {
      await t.test(`${workspaceDir}: ${sessionKey}`, async (t) => {
        const fixture = projectService(t, { projectsByAgent: { dev: ["platform"], "": ["platform"] }, workspaceDir });
        fixture.setSessionKey(sessionKey);
        const response = await fetch(`${await fixture.url()}/wtc/projects?agentId=dev&sessionKey=agent:dev:session:x`, { headers: { "x-agent-id": "dev" } });
        assert.equal(response.status, 403);
        assert.deepEqual(await response.json(), { error: "this sandbox works on no managed worktree" });
        assert.equal(fixture.commands.filter(({ argv }) => argv[0] === "taba").length, 0);
      });
    }
  }
});

test("discovery hides identity-provider diagnostics", async (t) => {
  const fixture = projectService(t, { projectsByAgent: { dev: ["platform"] }, listSessionEntries: async () => { throw new Error("credential=secret /fixture/private-config"); } });
  const response = await fetch(`${await fixture.url()}/wtc/projects`);
  assert.equal(response.status, 503);
  assert.deepEqual(await response.json(), { error: "gateway project metadata unavailable" });
});

test("failed or ambiguous container lookup cannot authorize discovery", async (t) => {
  for (const mode of ["list failure", "inspect failure", "duplicate address"]) {
    await t.test(mode, async (t) => {
      const containers = ["one", "two"].map((containerName) => ({ containerName, backendId: "docker", running: true, sessionKey: "agent:dev:x", workspaceDir: "/fixture/sandboxes/workspace-1" }));
      const fixture = projectService(t, { projectsByAgent: { dev: ["platform"] }, run: async (argv) => {
        if (argv[0] === "openclaw") return { code: mode === "list failure" ? 1 : 0, stdout: JSON.stringify({ containers }), stderr: "" };
        if (argv[0] === "docker") return { code: mode === "inspect failure" ? 1 : 0, stdout: "/one 127.0.0.1\n/two 127.0.0.1\n", stderr: "" };
        throw new Error("identity failure reached metadata command");
      } });
      const response = await fetch(`${await fixture.url()}/wtc/projects`);
      assert.equal(response.status, 403);
      if (mode === "duplicate address") {
        assert.deepEqual(await response.json(), { error: "this address belongs to more than one sandbox container" });
      } else {
        assert.deepEqual(await response.json(), { error: "this address is no sandbox container of the gateway's" });
      }
    });
  }
});

test("a failed delivery returns the error without the command prefix", async () => {
  for (const cli of ["taba", "wtc"]) { // taba:allow-wtc: errors from the old command
    const server = startSandboxGit({
      host: "127.0.0.1",
      port: 0,
      cli: async () => cli,
      run: async (argv) => {
        if (argv[1] === "sandbox") return { code: 0, stdout: JSON.stringify({ containers: [{ containerName: "sbx-1", backendId: "docker", running: true, sessionKey: "agent:dev:required-session:x", workspaceDir: "/state/worktree-projections/w1/workspace" }] }), stderr: "" };
        if (argv[0] === "docker") return { code: 0, stdout: "/sbx-1 127.0.0.1\n", stderr: "" };
        if (argv[2] === "sandbox-deliver") return { code: 1, stdout: "", stderr: `${cli}: branch moved on\n` };
        return { code: 1, stdout: "", stderr: "unexpected" };
      },
      openclaw: ["openclaw"],
      listSessionEntries: async ({ agentId }) => (agentId === "dev" ? [{ sessionKey: "s1", entry: { worktree: { id: "w1", branch: "openclaw/x" }, projectId: "api", workspaceDir: "/wt/api" } }] : []),
      collectionOf: async () => ({ children: [] }),
      worktreeOf: (entry) => entry?.workspaceDir ?? null,
    });
    try {
      await new Promise((resolve) => server.once("listening", resolve));
      const base = `http://127.0.0.1:${server.address().port}`;
      const r = await fetch(`${base}/wtc/deliver?commit=${"a".repeat(40)}`, { method: "POST", body: Buffer.from("bundle") }); // taba:allow-wtc: the sandbox bridge's route
      assert.equal(r.status, 409);
      assert.equal((await r.json()).error, "branch moved on", cli);
    } finally {
      server.close();
    }
  }
});
