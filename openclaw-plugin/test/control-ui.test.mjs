// Renders the Control UI's collection panel and composer card against a
// minimal DOM, so that a view which throws while rendering fails here rather
// than in someone's browser. Run with `node --test openclaw-plugin/test/`.
import { test, afterEach } from "node:test";
import assert from "node:assert/strict";
import gatewayPlugin from "../index.js";
import { mkdtempSync,mkdirSync,rmSync } from "node:fs";
import os from "node:os";
import path from "node:path";

// Just enough of the DOM for el(), css() and the views: elements with
// children, text, attributes and style; nothing is laid out.
class Node {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.children = [];
    this.parentNode = null;
    this.attributes = {};
    this.style = { cssText: "" };
    this.listeners = {};
  }
  get childNodes() { return this.children; }
  get scrollHeight() { return this.tagName === "PRE" ? 360 : 0; }
  get textContent() { return this.children.map((c) => (typeof c === "string" ? c : c.textContent)).join(""); }
  set textContent(text) { this.replaceChildren(String(text ?? "")); }
  get isConnected() {
    let n = this;
    while (n.parentNode) n = n.parentNode;
    return n.root === true;
  }
  #adopt(kids) {
    return kids.map((k) => {
      if (typeof k !== "object") return String(k);
      k.remove();
      k.parentNode = this;
      return k;
    });
  }
  append(...kids) { this.children.push(...this.#adopt(kids)); }
  insertBefore(node, next) { if (next && next.parentNode !== this) throw new DOMException("Reference node is not a child", "NotFoundError"); node.remove(); const at = next ? this.children.indexOf(next) : this.children.length; node.parentNode = this; this.children.splice(at, 0, node); return node; }
  prepend(...kids) { this.children.unshift(...this.#adopt(kids)); }
  replaceChildren(...kids) {
    for (const c of this.children) if (typeof c === "object") c.parentNode = null;
    this.children = [];
    this.append(...kids);
  }
  remove() {
    if (!this.parentNode) return;
    const siblings = this.parentNode.children;
    siblings.splice(siblings.indexOf(this), 1);
    this.parentNode = null;
  }
  focus() { document.activeElement = this; }
  getBoundingClientRect() { return this.role === "menu" ? { width:this.popoverShown ? 252 : 0,height:this.popoverShown ? 180 : 0 } : { left:280,top:700,right:304,bottom:724,width:24,height:24 }; }
  showPopover() { this.onbeforetoggle?.({ newState: "open" }); this.popoverShown = true; this.ontoggle?.({ newState: "open" }); }
  hidePopover() { this.onbeforetoggle?.({ newState: "closed" }); this.popoverShown = false; this.ontoggle?.({ newState: "closed" }); }
  click() {
    this.onclick?.({ preventDefault() {}, stopPropagation() {} });
    const target = this.popoverTargetElement;
    if (target) target.popoverShown ? target.hidePopover() : target.showPopover();
  }
  scrollIntoView() { this.scrolled = true; }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  getAttribute(name) { return this.attributes[name]; }
  querySelectorAll(selector) { return selector === "[data-repo-session]" ? [...this.all()].filter(n => n.attributes["data-repo-session"]) : []; }
  addEventListener(type, fn) { (this.listeners[type] ??= []).push(fn); }
  removeEventListener(type, fn) { this.listeners[type] = (this.listeners[type] ?? []).filter((f) => f !== fn); }
  // Every element below this one, depth first.
  *all() {
    for (const c of this.children) if (typeof c === "object") { yield c; yield* c.all(); }
  }
}

// A view whose test failed is never disposed; its refresh must not keep the
// run alive.
const setIntervalOf = globalThis.setInterval;
globalThis.setInterval = (fn, ms) => setIntervalOf(fn, ms).unref();

globalThis.document = {
  hidden: false,
  createElement: (tag) => new Node(tag),
  createElementNS: (_ns, tag) => new Node(tag),
  addEventListener() {},
  removeEventListener() {},
};

const { default: plugin } = await import("../dist/control-ui/v1/index.js");

// The plugin's panel and composer mounts, registered the way the Control UI
// registers them.
const mounts = {};
plugin.activate({
  request: async () => ({}),
  ui: {
    registerPanel: (p) => { mounts.panel = p.mount; },
    registerReplacement: (r) => { mounts.composer = r.mount; },
    registerAction: () => {},
    selectReplacement: () => {},
    openPanel: () => {},
  },
});

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));
const container = () => Object.assign(new Node("div"), { root: true });
const texts = (node) => [...node.all()].map((n) => n.textContent);
const buttons = (node) => [...node.all()].filter((n) => n.tagName === "BUTTON").map((n) => n.textContent);
const titled = (node, title) => [...node.all()].find((n) => n.tagName === "BUTTON" && n.title === title);

// Every collection request is answered from `collections`, by session;
// wtc svc requests are recorded in `calls` and answered with `svcResult`.
const collections = new Map();
let controlledCollection;
// What each session's chat.history answers.
const histories = new Map();
const calls = [];
let svcResult = { ok: true, result: { message: "done" } };
let serviceLogsResult = { ok: true, result: { logs: "" } };
// What sessions.delete says it kept, by session.
let preserved = {};
let catchUpResult = { ok: true, result: { code: 0, json: { summary: "merged" } } };
let nextResult;
let restoreResult;
let githubPublishResult = { status: "needs_confirmation", requestId: "req-1" };
let githubConfirmResult;
let githubStatusResult;
let controlledSend, controlledDelete;
let portals = [];
// The person's own GitHub connection, when a test gives them one.
let personal = null;
let controlledOptions;
// Methods a test makes fail.
const failing = new Set();
// The Bitbucket plugin: absent unless a test installs it with a login (or null).
let bitbucket;
let bitbucketRefusedAction;
let bitbucketConfirmResult;
let bitbucketPublishError;
let bitbucketDropDescription = false;
let systemInfo = {};
let systemInfoCalls = 0;
const hostRequest = async (method, params) => {
  if (failing.has(method)) throw new Error(`${method} failed`);
  if (method === "system.info") { systemInfoCalls++; return typeof systemInfo === "function" ? systemInfo() : systemInfo; }
  if (method === "plugins.sessionAction" && params.pluginId === "bitbucket") {
    if (bitbucket === undefined) throw new Error(`unknown plugin session action: bitbucket/${params.actionId}`);
    if (params.actionId === "publish-options") return { ok: true, result: { account: bitbucket } };
    calls.push({ method, ...params });
    if (params.actionId === bitbucketRefusedAction) return { ok: true, result: { status: "blocked", message: "The requested publication is no longer valid." } };
    if (params.actionId === "publish") {
      if (bitbucketPublishError) throw bitbucketPublishError;
      return { ok: true, result: bitbucket ? { status: "needs_confirmation", requestId: "bb-1", confirmation: { account: bitbucket.user, name: bitbucket.name, requestDigest: "bd1", branch: "openclaw/test", head: "abcdef0123", dest: "main", uncommitted: 0, title: params.payload?.title, description: bitbucketDropDescription ? undefined : params.payload?.description } } : { status: "not_connected" } };
    }
    if (params.actionId === "publish-confirm") return { ok: true, result: bitbucketConfirmResult ?? { status: "published", created: true, url: "https://bitbucket.org/ws/hooks/pull-requests/3" } };
    if (params.actionId === "pr-writes") return { ok: true, result: { status: "needs_confirmation", requestId: "w-1", confirmation: { account: bitbucket.user, name: bitbucket.name, requestDigest: "wd1", pr: 7, head: "abcdef0123", operations: [{ op: "comment.create", text: "Summary" }, { op: "comment.create", text: "x", inline: { path: "a.go", to: 3 } }, { op: "pr.ready" }] } } };
    if (params.actionId === "pr-writes-confirm") return { ok: true, result: { status: "done", receipt: { results: [{ status: "done" }, { status: "done" }, { status: "done" }] } } };
  }
  if (method === "wtc.bitbucket.confirm") {
    calls.push({method,...params});
    return bitbucketRefusedAction === "publish-confirm" ? {status:"blocked",message:"The requested publication is no longer valid."} : bitbucketConfirmResult ?? {status:"published",created:true,url:"https://bitbucket.org/ws/hooks/pull-requests/3"};
  }
  if (method === "sessions.github.options" && controlledOptions) return controlledOptions;
  if (method === "sessions.github.options") return { personal, shared: { source: "system-detected", login: "octo-bot" } };
  if (method === "sessions.github.status") return githubStatusResult ?? { confirmation: { generation: personal?.generation, account: personal?.account, requestDigest: "d1" } };
  if (method === "plugins.sessionAction" && params.actionId === "collection") {
    assert.equal(params.pluginId, "wtc", "visible branding must retain the installed plugin's action routing");
    if (controlledCollection) return controlledCollection(params);
    const data = collections.get(params.sessionKey);
    return data instanceof Error ? { ok: false, error: data.message } : { ok: true, result: data };
  }
  if (method === "portal.list") return { portals };
  if (method === "chat.history") return { messages: histories.get(params.sessionKey) ?? [] };
  if (method === "plugins.sessionAction" && params.actionId === "suggest") {
    calls.push({ method, ...params });
    return { ok: true, result: /site/.test(params.payload.text) ? { project: "wtc", repos: ["wtc-site"], source: "match" } : null };
  }
  calls.push({ method, ...params });
  if (method === "sessions.send" && controlledSend) return controlledSend;
  if (method === "plugins.sessionAction" && params.actionId === "svc") return typeof svcResult === "function" ? svcResult(params) : svcResult;
  if (method === "plugins.sessionAction" && params.actionId === "svc-logs") return typeof serviceLogsResult === "function" ? serviceLogsResult(params) : serviceLogsResult;
  if (method === "plugins.sessionAction" && params.actionId === "catch-up") return catchUpResult;
  if (method === "plugins.sessionAction" && params.actionId === "next") return typeof nextResult === "function" ? nextResult(params) : nextResult;
  if (method === "wtc.checkout.restore") return typeof restoreResult === "function" ? restoreResult(params) : restoreResult;
  if (method === "sessions.delete" && controlledDelete) return controlledDelete;
  if (method === "sessions.delete") return { ok: true, key: params.key, deleted: true, archived: [], ...(preserved[params.key] ? { worktreePreserved: preserved[params.key] } : {}) };
  if (method === "wtc.github.publish") return typeof githubPublishResult === "function" ? githubPublishResult(params) : githubPublishResult;
  if (method === "wtc.github.confirm") return typeof githubConfirmResult === "function" ? githubConfirmResult(params) : githubConfirmResult ?? { status: "published", url: "https://github.com/octo/api/pull/7" };
  return {};
};

let sessions = 0;
const openedPanels = [];
const contexts = new WeakMap();
const detailViews = [];
afterEach(() => { for (const view of detailViews.splice(0)) view.dispose(); });
// Include full outcome text from accessible status/details labels in feedback assertions.
const readable = node => [node.textContent, ...[...node.all()].filter(n => n.className?.includes("wtc-header-feedback") || n.className?.includes("wtc-batch-result") || n.className?.split(" ").includes("wtc-step-status")).map(n => n.ariaLabel ?? n.title ?? "")].join("\n");
async function reviewAction(host) {
  let action = [...host.all()].find(n => n.tagName === "BUTTON" && n.textContent === "Review PR text");
  if (action) return action;
  const trigger = [...host.all()].find(n => n.className?.includes("wtc-header-feedback"));
  assert.ok(trigger, "publication outcome renders its diagnostic control");
  titled(host, "More collection actions").click();
  [...host.all()].find(n => n.ariaLabel === "Activity" && n.role === "menuitem").click();
  const [, props] = openedPanels.at(-1);
  assert.equal(props.focus, "activity");
  const ctx = contexts.get(host);
  const details = await mount("panel", collections.get(ctx.props.sessionKey), undefined, ctx.props.sessionKey, { focus: "activity" });
  detailViews.push(details.view);
  action = [...details.host.all()].find(n => n.tagName === "BUTTON" && n.textContent === "Review PR text");
  assert.ok(action, "the full result retains its explicit follow-up action");
  return action;
}

async function mount(kind, data, history, key, props = {}) {
  const sessionKey = key ?? `agent:main:test:${++sessions}`;
  if (history) histories.set(sessionKey, history);
  collections.set(sessionKey, data);
  const host = container();
  const controller = new AbortController();
  const ctx = { props: { sessionKey, agentId: "main", ...props }, signal: controller.signal, presented: true, mountDefault: () => () => {} };
  ctx.host = { request: hostRequest, ui: { openPanel(...args) { openedPanels.push(args); } } };
  contexts.set(host, ctx);
  const view = mounts[kind](host, ctx);
  await settle();
  return { host, view, context: ctx, abort: () => controller.abort() };
}

const collection = (repos, services = []) => ({
  collection: { label: "test collection", folder: "/state/wtc-collections/test" },
  repos,
  services:services.map(s=>s.kind==="endpoint" && !s.managed_tunnel && !s.managedTunnel ? {definition_id:"c".repeat(64),...s} : s),
});
const repo = (name, fields = {}) => ({
  repo: name, owner: "octo", forge: "github", sessionKey: `agent:main:owner:${name}`,
  branch: "openclaw/test", base: "origin/main", ahead: 0, behind: 0, ...fields,
});
const busy = collection([
  repo("api", {
    ahead: 2, unpublished: 2, behind: 3,
    pullRequest: { number: 7, state: "open", title: "Add paging", url: "https://github.com/octo/api/pull/7",
      checks: "failure", passed: 1, failed: 1, running: 0, mergeable: "conflicting", review: "review_required" },
  }),
  repo("web", { dirty: 1 }),
  repo("hooks", { forge: "bitbucket", ahead: 1, unpublished: 1 }),
], [
  { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "ready", url: "http://127.0.0.1:42201" },
  { group: "api/web", path: "api/web/cloudflare", repo: "api", kind: "endpoint", provider: "cloudflare", state: "ready", url: "https://calm-river.trycloudflare.com" },
  { group: "api/worker", path: "api/worker", repo: "api", kind: "service", state: "exited", exit_code: 1 },
]);

// The card's cells, row by row: a table is a grid of a header and rows of
// as many cells.
const tables = (node) => [...node.all()].filter((n) => n.className === "wtc-table").map((t) => {
  const cells = t.children.filter(n => !n.attributes["data-service-tunnels"] && n.className !== "wtc-action-preview-wash");
  const width = Number(t.attributes["data-columns"]);
  const rows = [];
  for (let i = 0; i < cells.length; i += width) rows.push(cells.slice(i, i + width).map((c) => {
    // A choice reads as its prompt, not its options.
    const pick = [...c.all()].find((n) => n.tagName === "SELECT");
    if (pick) return pick.children[0].textContent;
    const action = [...c.all()].find(n => n.className?.split(" ").includes("wtc-next-step"));
    if (action) return action.children.find(n=>n.className?.includes("wtc-primary-action"))?.textContent ?? "";
    const tunnel = [...c.all()].find(n => n.className === "wtc-tunnel-trigger");
    return tunnel ? "+" : c.textContent;
  }));
  return rows;
});

test("panel: no collection yet says what one is, not the conversation's label", async () => {
  const { host, view } = await mount("panel", { ...collection([]), collection: { label: "[OpenClaw heartbeat poll]", sessionKey: "agent:main:dashboard:new" }, version: { plugin: "0.1.50-dev+g317ca2a.20261023.0912", wtc: "0.1.50-dev+g317ca2a.20261023.0912" } });
  const all = texts(host);
  assert.ok(all.includes("No collection yet"));
  assert.ok(all.some((t) => /^A collection is this conversation's worktrees of a taba project's repositories/.test(t ?? "")));
  assert.ok(all.includes("Add a repository"));
  assert.ok(!all.some((t) => /heartbeat poll|^null$|0 repositories|None running/.test(t ?? "")));
  assert.ok(all.includes("Taba 0.1.50-dev+g317ca2a.20261023.0912, plugin 0.1.50-dev+g317ca2a.20261023.0912"));
  view.dispose();
  // Without versions, no footer, and no "null" for it.
  const bare = await mount("panel", collection([]));
  assert.ok(!texts(bare.host).some((t) => t === "null" || /^(Taba |plugin )/.test(t ?? "")));
  assert.ok([...bare.host.all()].some(n => n.className === "wtc-brand-suffix" && n.textContent === "Collection"));
  bare.view.dispose();
});

test("service hover hints retain the readable stopped label in both views", async () => {
  for (const kind of ["composer", "panel"]) for (const state of ["idle", "absent"]) {
    const { host, view } = await mount(kind, collection([repo("api")], [{ group: "api/worker", path: "api/worker", repo: "api", kind: "service", label: "Worker", state }]));
    try { assert.ok([...host.all()].some(n => n.tagName === "SPAN" && n.textContent === "stopped" && n.title === "stopped")); }
    finally { view.dispose(); }
  }
});

test("the branded link names the plugin's and gateway's versions in both views", async () => {
  for (const kind of ["composer", "panel"]) {
    const { host, view } = await mount(kind, { ...busy, version: { plugin: "1.2.3", wtc: "1.2.4-dev+gabc1234" } });
    await settle();
    const brandLink = [...host.all()].find((n) => n.tagName === "A" && n.ariaLabel === "taba home");
    assert.equal(brandLink.href, "https://taba.sh/");
    assert.match(brandLink.title, /\nTaba 1\.2\.4-dev\+gabc1234, plugin 1\.2\.3$/);
    view.dispose();
  }
});

test("running gateway version is visible in both headers, including partial observations", async () => {
  for (const kind of ["composer", "panel"]) for (const [version, label] of [
    [{ plugin: "1.2.3", wtc: "1.2.4" }, "v1.2.4"],
    [{ plugin: "1.2.3", wtc: "v1.2.4" }, "v1.2.4"],
    [{ plugin: "1.2.3", wtc: "1.2.4-dev+gabc1234" }, "v1.2.4-dev+gabc1234"],
    [{ plugin: "1.2.3", wtc: "dev" }, "dev"],
    [{ plugin: "1.2.3", wtc: null }, "version ?"],
    [{ plugin: null, wtc: "1.2.4" }, "v1.2.4"],
  ]) {
    const { host, view } = await mount(kind, { ...busy, version });
    try {
      const badge = [...host.all()].find(n => n.className === "wtc-brand-version");
      assert.equal(badge?.textContent, label);
      assert.equal(badge.title, `Running gateway CLI: Taba ${version.wtc || "unknown"}\nLoaded plugin: ${version.plugin || "unknown"}`);
      assert.equal(badge.parentNode.className, "wtc-brand wtc-brand-versioned");
      assert.ok(![...host.all()].some(n => n.className === "wtc-brand-suffix"), "reported versions replace the Collection suffix");
    } finally { view.dispose(); }
  }
});

test("panel: the collection's taba project", async () => {
  for (const [project, want] of [["wtc", "taba project wtc"], ["ad-hoc", "ad-hoc taba project"]]) {
    const { host, view } = await mount("panel", { ...busy, collection: { ...busy.collection, project } });
    assert.ok(texts(host).includes(want), want);
    view.dispose();
  }
});

test("panel: a busy collection", async () => {
  const { host, view } = await mount("panel", busy);
  const all = texts(host);
  // The shared branch once in the header, every repository's in its row.
  assert.ok(all.includes("3 repositories · 1/2 services running"));
  const [repos, services, prs] = tables(host);
  assert.deepEqual(repos[1], ["api", "openclaw/test", "↑ 2↓ 3", "#7✗✗○", ""]);
  // wtc status's PRs: number, repository, state, C M R, title.
  assert.deepEqual(prs, [["PR", "Repo", "State", "C", "M", "R", "Title"], ["#7", "api", "open", "✗", "✗", "○", "Add paging"]]);
  assert.deepEqual(services[1].slice(1), ["preview", "api", "ready", ":42201", "calm-river✕", "+"]);
  assert.ok(titled(host, "preview is running. Stop it"));
  assert.ok(titled(host, "worker: exited (exit 1). Restart it"));
  assert.ok(titled(host, "Start all services"));
  assert.ok(titled(host, "Stop all services"));
  assert.ok(titled(host, "Close the cloudflare tunnel"));
  view.dispose();
});

test("panel: compact PR columns retain full names and numbers as hover text", async () => {
  const current={number:12345,state:"open",url:"https://example.invalid/pull/12345",title:"Preview changes"};
  const {host,view}=await mount("panel",collection([repo("extended-api-service",{pullRequest:current,pullRequests:[current]})]));
  try {
    const number=[...host.all()].find(n=>n.title === "Pull request #12345");
    assert.ok(number);
    assert.ok([...number.all()].some(n=>n.tagName === "A" && n.href === current.url));
    assert.ok([...host.all()].some(n=>n.tagName === "SPAN" && n.textContent === "extended-api-service" && n.title === "extended-api-service"));
  } finally {view.dispose();}
});

test("service names open read-only logs with refresh, empty, error and close states", async () => {
  const previous=serviceLogsResult;
  serviceLogsResult={ok:true,result:{logs:'missing PORT\n<script>untrusted</script>',truncated:true}};
  const {host,view}=await mount("panel",collection([repo("api")],[{group:"api/web",repo:"api",label:"Preview",kind:"service",state:"exited",exit_code:2}]));
  try {
    calls.length=0;await titled(host,"View logs for Preview").onclick();
    const log=[...host.all()].find(n=>n.className==="wtc-service-log");assert.ok(log);
    assert.ok(log.textContent.includes('<script>untrusted</script>'));assert.equal([...log.all()].some(n=>n.tagName==="SCRIPT"),false);
    assert.ok(log.textContent.includes("showing recent output only"));
    assert.deepEqual(calls.filter(c=>c.actionId==="svc-logs").map(c=>c.payload),[{group:"api/web"}]);
    assert.equal(calls.some(c=>c.actionId==="svc"),false);
    const services=[...host.all()].find(n=>n.className==="wtc-base-services");
    assert.ok(log.parentNode.children.indexOf(log)>services.parentNode.children.indexOf(services));
    serviceLogsResult={ok:false,error:"read refused"};await titled(host,"Refresh service logs").onclick();
    assert.match(host.textContent,/Could not read logs: read refused/);
    serviceLogsResult={ok:true,result:{logs:""}};await titled(host,"Refresh service logs").onclick();assert.match(host.textContent,/No logs recorded yet/);
    titled(host,"Close service logs").onclick();assert.equal([...host.all()].some(n=>n.className==="wtc-service-log"),false);
  } finally {view.dispose();serviceLogsResult=previous;}
});

test("service logs retain the same connected reading node across status rerenders and can select tasks", async () => {
  const previous=serviceLogsResult;serviceLogsResult={ok:true,result:{logs:"older\nlatest startup failure"}};
  const {host,view,context}=await mount("panel",collection([repo("api")],[
    {group:"api/web",path:"api/web/server",label:"Preview",kind:"service",state:"exited"},
    {group:"api/web",path:"api/web/job",label:"Prepare",kind:"job",state:"exited"},
    {group:"api/web",path:"api/web/tunnel",kind:"endpoint",state:"ready"},
  ]));
  try {
    await titled(host,"View logs for Preview").onclick();await settle();
    const pane=[...host.all()].find(n=>n.className==="wtc-service-log"),pre=[...pane.all()].find(n=>n.tagName==="PRE");
    assert.equal(calls.at(-1).payload.group,"api/web/server");
    assert.equal(pre.scrollTop,360,"new output opens at the tail");
    pre.scrollTop=78;let detached=false;const remove=pre.parentNode.remove.bind(pre.parentNode);pre.parentNode.remove=()=>{detached=true;remove();};
    view.update(context);
    assert.equal([...host.all()].find(n=>n.className==="wtc-service-log"),pane);assert.equal(pre.scrollTop,78);assert.equal(detached,false);
    assert.match(pane.textContent,/last 100 lines/);
    await titled(host,"Read logs for api/web/job").onclick();assert.equal(calls.at(-1).payload.group,"api/web/job");await settle();
    let latest=[...host.all()].find(n=>n.tagName==="PRE");assert.equal(latest.scrollTop,360);
    await titled(host,"Refresh service logs").onclick();await settle();latest=[...host.all()].find(n=>n.tagName==="PRE");assert.equal(latest.scrollTop,360,"Refresh opens new output at the tail");
    assert.equal(titled(host,"Read logs for api/web/tunnel"),undefined);
  } finally {view.dispose();serviceLogsResult=previous;}
});

test("flat service logs remain reachable and rows without a configured process do not offer log reads", async () => {
  const previous=serviceLogsResult;serviceLogsResult={ok:true,result:{logs:"main process output"}};
  const {host,view}=await mount("panel",collection([repo("api")],[
    {group:"api/web",path:"api/web",label:"Preview",kind:"service",state:"ready"},
    {group:"api/web",path:"api/web/migrate",label:"Migrate",kind:"job",state:"exited"},
    {group:"api/db",path:"api/@resources/db",label:"Database",kind:"resources",state:"ready"},
    {group:"api/new",path:"api/new/server",label:"New service",kind:"service",state:"unconfigured"},
    {group:"api",path:"api/@declarations",kind:"configuration",state:"unknown"},
  ]));
  try {
    await titled(host,"View logs for Preview").onclick();assert.equal(calls.at(-1).payload.group,"api/web");
    const main=titled(host,"Read logs for api/web");assert.ok(main);assert.equal(main.textContent,"main");
    await titled(host,"Read logs for api/web/migrate").onclick();await titled(host,"Read logs for api/web").onclick();assert.equal(calls.at(-1).payload.group,"api/web");
    const unavailable=[...host.all()].filter(n=>n.tagName==="BUTTON"&&n.title==="No process logs available yet");assert.equal(unavailable.length,3);
    const before=calls.length;for(const button of unavailable){assert.equal(button.disabled,true);await button.onclick();}assert.equal(calls.length,before);
  } finally {view.dispose();serviceLogsResult=previous;}
});

test("composer service names open logs in the sidebar, including an already mounted panel", async () => {
  const previous=serviceLogsResult;
  const data=collection([repo("api")],[{group:"api/web",label:"Preview",kind:"service",state:"ready"}]);
  serviceLogsResult={ok:true,result:{logs:"first log"}};
  const composer=await mount("composer",data);let panel;
  try {
    await titled(composer.host,"View logs for Preview").onclick();
    assert.equal(openedPanels.at(-1)[0],"collection");assert.equal(openedPanels.at(-1)[1].sessionKey,composer.context.props.sessionKey);
    assert.equal([...composer.host.all()].some(n=>n.className==="wtc-service-log"),false);
    panel=await mount("panel",data,undefined,composer.context.props.sessionKey);await settle();
    assert.match(panel.host.textContent,/first log/);
    serviceLogsResult={ok:true,result:{logs:"refreshed from composer"}};
    await titled(composer.host,"View logs for Preview").onclick();await settle();
    assert.match(panel.host.textContent,/refreshed from composer/);
    assert.equal([...composer.host.all()].some(n=>n.className==="wtc-service-log"),false);
  } finally {panel?.view.dispose();composer.view.dispose();serviceLogsResult=previous;}
});

test("closing service logs prevents an in-flight read from reopening them", async () => {
  const previous=serviceLogsResult;let finish;
  serviceLogsResult=new Promise(resolve=>{finish=resolve;});
  const {host,view}=await mount("panel",collection([repo("api")],[{group:"api/web",label:"Preview",kind:"service",state:"ready"}]));
  try {
    const pending=titled(host,"View logs for Preview").onclick();
    assert.match(host.textContent,/Loading logs/);assert.equal(titled(host,"Refresh service logs").disabled,true);
    titled(host,"Close service logs").onclick();finish({ok:true,result:{logs:"late output"}});await pending;
    assert.equal([...host.all()].some(n=>n.className==="wtc-service-log"),false);
  } finally {finish?.({ok:true,result:{logs:""}});view.dispose();serviceLogsResult=previous;}
});

test("service logs cannot arrive in another conversation or reopen after a round trip", async () => {
  const previous=serviceLogsResult;let finish;
  serviceLogsResult=new Promise(resolve=>{finish=resolve;});
  const data=collection([repo("api")],[{group:"api/web",label:"Preview",kind:"service",state:"ready"}]);
  const {host,view,context}=await mount("panel",data);const other="agent:main:logs-other";collections.set(other,data);
  try {
    const pending=titled(host,"View logs for Preview").onclick();
    view.update({...context,props:{sessionKey:other,agentId:"main"}});await settle();
    assert.equal([...host.all()].some(n=>n.className==="wtc-service-log"),false);
    view.update(context);await settle();finish({ok:true,result:{logs:"old conversation output"}});await pending;
    assert.equal([...host.all()].some(n=>n.className==="wtc-service-log"),false);
    assert.ok(!host.textContent.includes("old conversation output"));
  } finally {finish?.({ok:true,result:{logs:""}});view.dispose();collections.delete(other);serviceLogsResult=previous;}
});

test("panel: repositories on different branches", async () => {
  const { host, view } = await mount("panel", collection([
    repo("api", { ahead: 1 }), repo("web", { ahead: 1 }), repo("docs", { branch: "release", ahead: 1 }), repo("site"),
  ]));
  // One with nothing on its branch yet shows its base.
  assert.deepEqual(tables(host)[0].slice(1).map((r) => r[1]), ["openclaw/test", "openclaw/test", "release", "at main"]);
  view.dispose();
});

test("panel: a collection that cannot be loaded", async () => {
  const { host, view } = await mount("panel", new Error("wtc status failed"));
  assert.ok(texts(host).includes("The collection could not be loaded: wtc status failed"));
  view.dispose();
});

test("panel: a tunnel started as a service of its own", async () => {
  const { host, view } = await mount("panel", collection([repo("api")], [
    { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "ready", url: "http://127.0.0.1:42201" },
    { group: "api/share", path: "api/share/main", repo: "api", kind: "service", state: "ready", url: "https://calm-river.trycloudflare.com" },
  ]));
  const all = texts(host);
  assert.equal([...host.all()].filter((n) => n.title === "Started apart from the service it exposes").length, 1);
  assert.ok(buttons(host).includes("Consolidate"));
  view.dispose();
});

test("composer: no card for a session without repositories", async () => {
  const { host, view } = await mount("composer", collection([]));
  assert.equal([...host.all()].some((n) => n.className === "wtc-collection-card"), false);
  view.dispose();
});

test("next actions: run the rechecked step and hand judgment to the conversation", async () => {
  for (const kind of ["composer", "panel"]) for (const outcome of ["completed","lost","not-performed"]) {
    const step = { step: "return-to-tip", by: "wtc", reason: "The pull request merged", key: "tip:1", command: ["wtc", "catch-up"] };
    const r = repo("api", { next: step });
    const { host, view } = await mount(kind, collection([r]));
    try {
      const action = [...host.all()].find(n=>n.tagName==="BUTTON"&&n.title===step.reason);assert.ok(action);
      nextResult = outcome === "completed" ? {ok:true,result:{performed:true,repo:r,code:0,json:{summary:"returned to tip"}}}
        : outcome === "lost" ? {ok:false,error:"the next step changed"}
        : {ok:true,result:{performed:false,repo:{...r,next:{...step,step:"catch-up",approve:"agent"}}}};
      calls.length=0;await action.onclick({preventDefault(){},stopPropagation(){}});await settle();
      assert.deepEqual(calls.map(c=>c.actionId??c.method),["next"]);
      assert.deepEqual(calls[0].payload,{ownerSessionKey:r.sessionKey,key:step.key});
      assert.match(readable(host),outcome === "completed" ? /returned to tip/ : outcome === "lost" ? /unconfirmed/i : /did not execute this deterministic catch-up/);
    } finally {view.dispose();nextResult=undefined;}
  }
});

test("pending commits block captured publication callbacks before provider dispatch", async () => {
  for (const kind of ["composer", "panel"]) {
    const { host, view } = await mount(kind, collection([repo("harness"), repo("site", { dirty: 14, unpublished: 1 })]));
    const commit = [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Commit changes");
    assert.ok(commit, "a commit action is visible for pending files");
    calls.length = 0;
    commit.onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    assert.deepEqual(calls.map((c) => c.method), ["sessions.send"]);
    assert.match(calls[0].message, /^\/skill wtc site: review and commit/);
    assert.match(readable(host), /site: asked the conversation to save intended changes as local commits/);
    assert.match(readable(host), /Pushing and opening a PR are separate/);
    personal = { state: "connected", account: { id: 1, login: "octo" }, generation: "g1" };
    githubPublishResult = { status: "blocked", message: "The managed branch cannot publish yet. Review and commit its intended changes first." };
    const push = [...host.all()].find((n) => n.tagName === "BUTTON" && /^14 uncommitted files and 1 commit to publish/.test(n.title));
    assert.ok(push);
    calls.length = 0;
    await push.onclick();
    await settle();
    assert.equal(calls.some(c => c.method === "wtc.github.publish"), false);
    const currentPush = [...host.all()].find(n => n.tagName === "BUTTON" && /^14 uncommitted files and 1 commit to publish/.test(n.title));
    assert.ok(currentPush.disabled);
    assert.match(currentPush.title, /Wait for the current action/);
    personal = null;
    githubPublishResult = { status: "needs_confirmation", requestId: "req-1" };
    view.dispose();
  }
});

test("Bitbucket publication and confirmation refusals show a full alert without reporting a push", async () => {
  for (const kind of ["composer", "panel"]) for (const stage of ["publish", "publish-confirm"]) {
    bitbucket = { user: "ada@example.com", name: "Ada" };
    bitbucketRefusedAction = stage;
    const { host, view } = await mount(kind, collection([repo("hooks", { forge: "bitbucket", unpublished: 1 })]));
    try {
      const push = [...host.all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title));
      await push.onclick();
      await settle();
      if (stage === "publish-confirm") {
        const confirm = [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push");
        assert.ok(confirm);
        await confirm.onclick();
        await settle();
      }
      assert.ok([...host.all()].some((n) => (n.role ?? n.attributes.role) === "alert" && /hooks: blocked.*no longer valid/.test(n.ariaLabel ?? n.textContent)));
      assert.doesNotMatch(readable(host), /hooks: pushed/);
    } finally {
      view.dispose();
      bitbucket = undefined;
      bitbucketRefusedAction = undefined;
    }
  }
});

test("composer: the card for a busy collection", async () => {
  const { host, view } = await mount("composer", busy);
  const card = [...host.all()].find((n) => n.className === "wtc-collection-card");
  assert.ok(card, "the card is shown");
  assert.equal(host.children[0], card, "above the message box");
  const [repos, services] = tables(card);
  // The browser groups related facts in stable places, with the branch below its repository.
  assert.deepEqual(repos, [
    ["Repository", "Branch", "Changes", "Pull request", "Next"],
    ["api", "openclaw/test", "↑ 2↓ 3", "#7✗✗○", ""],
    ["web", "openclaw/test", "± 1", "", ""],
    ["hooks", "openclaw/test", "↑ 1", "", ""],
  ]);
  // A service and its tunnel are one row; the tunnel has its column.
  assert.deepEqual(services.map((r) => r.slice(1)), [
    ["Service", "Repo", "State", "URL", "cloudflare", ""],
    ["preview", "api", "ready", ":42201", "calm-river✕", "+"],
    ["worker", "api", "exited (exit 1)", "·", "·", "+"],
  ]);
  assert.ok(titled(card, "preview is running. Stop it"));
  assert.ok(titled(card, "Start all services"));
  assert.ok(titled(card, "Close the cloudflare tunnel"));
  view.dispose();
});

test("composer: the actions are on the facts they change", async () => {
  const { host, view } = await mount("composer", busy);
  const card = [...host.all()].find((n) => n.className === "wtc-collection-card");
  const named = (re) => [...card.all()].find((n) => n.tagName === "BUTTON" && re.test(n.title));
  calls.length = 0;
  await named(/^3 new on main\. Catch up/).onclick();
  assert.deepEqual(calls.map((c) => c.actionId), ["catch-up"]);
  // A catch-up that stops on a conflict goes to the conversation too.
  catchUpResult = { ok: true, result: { code: 1, json: null, message: "wtc: merging origin/main into openclaw/test conflicts in: README.md, go.mod. The merge was aborted and the checkout is as before. Merge by hand with `git merge origin/main`, resolve, commit — do not rebase\n" } };
  calls.length = 0;
  await named(/^3 new on main\. Catch up/).onclick();
  assert.deepEqual(calls.map((c) => c.actionId ?? c.method), ["catch-up", "sessions.send"]);
  assert.match(calls[1].message, /^\/skill taba-catch-up api: catching up with origin\/main conflicts in README\.md, go\.mod\./);
  assert.match(calls[1].message, /Before git merge, preserve dirty edits and their staging/);
  assert.match(calls[1].message, /then reconcile the saved staged, unstaged and untracked edits/);
  catchUpResult = { ok: true, result: { code: 0, json: { summary: "merged" } } };
  calls.length=0;await named(/^#7 conflicts with main\. Resolve/).onclick();
  assert.equal(calls.length,0,"a conflict handoff reserves the checkout across other commit-producing routes");
  const independent=await mount("composer",busy);
  try{await [...independent.host.all()].find(n=>n.tagName==="BUTTON"&&/^#7 conflicts with main\. Resolve/.test(n.title)).onclick();
    assert.equal(calls.at(-1).message,"/skill taba-catch-up api: pull request #7 conflicts with main.");
  }finally{independent.view.dispose();}
  // Without the Bitbucket plugin's publish, Bitbucket is not pushed from
  // here: pushing is never handed to the agent.
  assert.equal(named(/^1 commit to push/), undefined);
  view.dispose();
});

test("composer: Bitbucket is pushed by the Bitbucket plugin, with the person's own login, after they confirm", async () => {
  bitbucket = null;
  const { host, view } = await mount("composer", busy);
  await settle();
  const card = () => [...host.all()].find((n) => n.className === "wtc-collection-card");
  const push = () => [...card().all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title));
  calls.length = 0;
  await push().onclick();
  await settle();
  // Not connected: the card says where to connect, and nothing is pushed.
  const howTo = [...host.all()].find((n) => n.className === "wtc-connect");
  assert.match(howTo.textContent, /Pushing needs your own Bitbucket login/);
  assert.ok([...howTo.all()].some((n) => n.tagName === "A" && n.href === "/plugins/bitbucket/connect"));
  assert.equal(calls.some((c) => c.method === "wtc.bitbucket.confirm"), false);
  // Connected: asking names the commit and account, and confirming pushes.
  bitbucket = { user: "ada@example.com", name: "Ada" };
  await push().onclick();
  await settle();
  assert.deepEqual(calls.at(-1).payload, { draft: true, dest: "main" });
  const confirm = [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push");
  assert.equal(confirm.title, "Confirm the captured push of hooks as Ada (ada@example.com)");
  assert.match(readable(host), /1 commit/);
  await confirm.onclick();
  await settle();
  assert.deepEqual(calls.at(-1), { method: "wtc.bitbucket.confirm", sessionKey: "agent:main:owner:hooks", agentId: "main", requestId: "bb-1", requestDigest: "bd1" });
  bitbucket = undefined;
  view.dispose();
});

test("publication results distinguish new and existing Bitbucket PRs and offer text review in both views", async () => {
  for (const kind of ["composer", "panel"]) for (const created of [true, false]) {
    bitbucket = { user: "ada@example.com", name: "Ada" };
    bitbucketConfirmResult = { status: "published", created, url: "https://bitbucket.org/example/docs/pull-requests/8" };
    const { host, view } = await mount(kind, collection([repo("docs", { forge: "bitbucket", unpublished: 2, dirty: 1 })]));
    try {
      calls.length = 0;
      const push = [...host.all()].find((n) => n.tagName === "BUTTON" && /^2 commits to push/.test(n.title));
      assert.ok(push);
      assert.doesNotMatch(push.title, /Commit pending changes/);
      assert.match(push.title, /Uncommitted files stay behind/);
      await push.onclick();
      await settle();
      await [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push").onclick();
      await settle();
      assert.match(readable(host), created ? /pushed commits and created draft PR #8/ : /pushed commits to existing PR #8\. Its title and description are unchanged/);
      assert.equal(calls.some((c) => c.method === "sessions.send"), false, "publishing alone does not start text review");
      const review = await reviewAction(host);
      assert.ok(review, `${kind}: result keeps its follow-up after refresh`);
      review.onclick({ preventDefault() {}, stopPropagation() {} });
      await settle();
      const request = calls.find((c) => c.method === "sessions.send");
      assert.ok(request);
      assert.ok(request.key, "the handoff names the task conversation");
      assert.notEqual(request.key, "agent:main:owner:docs");
      assert.match(request.message, /\/skill wtc docs: review the title and description of https:\/\/bitbucket.org\/example\/docs\/pull-requests\/8/);
      assert.match(request.message, /full current PR diff/);
      assert.match(request.message, /Preserve useful human edits/);
      assert.match(request.message, /propose a revised title and description/);
      assert.match(request.message, /not a request for a code review/);
      assert.match(readable(host), /asked the conversation to review the PR title and description/);
      assert.equal([...host.all()].some((n) => n.tagName === "BUTTON" && n.textContent === "Review PR text"), false);
    } finally {
      view.dispose();
      bitbucket = undefined;
      bitbucketConfirmResult = undefined;
    }
  }
});

test("publication keeps the successful PR result and shows a local-status warning", async () => {
  for (const kind of ["composer", "panel"]) {
    bitbucket = { user: "ada@example.com", name: "Ada" };
    bitbucketConfirmResult = { status: "published", created: false, url: "https://bitbucket.org/example/docs/pull-requests/8", warning: "Local status could not be updated; fetch and prune origin, then refresh." };
    const { host, view } = await mount(kind, collection([repo("docs", { forge: "bitbucket", unpublished: 2 })]));
    try {
      await [...host.all()].find((n) => n.tagName === "BUTTON" && /^2 commits to push/.test(n.title)).onclick();
      await settle();
      await [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push").onclick();
      await settle();
      assert.match(readable(host), /pushed commits to existing PR #8/);
      assert.match(readable(host), /Warning: Local status could not be updated/);
      assert.doesNotMatch(readable(host), /Action failed/);
      assert.match(readable(host), /fetch and prune origin/);
      assert.ok(await reviewAction(host));
    } finally {
      view.dispose();
      bitbucket = undefined;
      bitbucketConfirmResult = undefined;
    }
  }
});

test("Bitbucket dirty files offer commits; push appears only as a disabled alternative", async () => {
  bitbucket = { user: "ada@example.com", name: "Ada" };
  for (const kind of ["composer", "panel"]) {
    const { host, view } = await mount(kind, collection([repo("docs", { forge: "bitbucket", dirty: 2, ahead: 3, unpublished: 0, published: true })]));
    try {
      assert.ok([...host.all()].some((n) => n.tagName === "BUTTON" && n.textContent === "Commit changes"));
      const pushes=[...host.all()].filter(n=>n.tagName==="BUTTON"&&/to push/.test(n.title));
      assert.ok(pushes.every(n=>n.disabled&&n.role==="menuitem"),"only disabled menu explanations may mention a push; no executable empty push");
    } finally { view.dispose(); }
  }
  bitbucket = undefined;
});

test("a PR text review handoff failure is visible and never claims the text was updated", async () => {
  for (const kind of ["composer", "panel"]) {
    bitbucket = { user: "ada@example.com", name: "Ada" };
    bitbucketConfirmResult = { status: "published", created: false, url: "https://bitbucket.org/example/docs/pull-requests/8" };
    const { host, view } = await mount(kind, collection([repo("docs", { forge: "bitbucket", unpublished: 1 })]));
    try {
      await [...host.all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
      await settle();
      await [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push").onclick();
      await settle();
      failing.add("sessions.send");
      (await reviewAction(host)).onclick({ preventDefault() {}, stopPropagation() {} });
      await settle();
      assert.ok([...host.all()].some((n) => (n.role ?? n.attributes.role) === "alert" && /sessions.send failed/.test(n.ariaLabel ?? n.textContent)));
      assert.doesNotMatch(readable(host), /asked the conversation|updated.*description/);
    } finally { failing.delete("sessions.send"); view.dispose(); bitbucket = undefined; bitbucketConfirmResult = undefined; }
  }
});

test("a GitHub URL alone does not claim a new PR was created", async () => {
  personal = { state: "connected", account: { id: 1, login: "octo" }, generation: "g1" };
  const previous = githubPublishResult;
  githubPublishResult = { status: "published", url: "https://github.com/example/docs/pull/8" };
  const { host, view } = await mount("composer", collection([repo("docs", { unpublished: 1 })]));
  try {
    await [...host.all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    await settle();
    assert.match(readable(host), /pushed branch commits\. Pull request: PR #8/);
    assert.doesNotMatch(readable(host), /created (draft )?PR/);
    assert.ok(await reviewAction(host));
  } finally { view.dispose(); personal = null; githubPublishResult = previous; }
});

test("PR text review never follows a publication into another conversation", async () => {
  for (const kind of ["composer", "panel"]) for (const delayed of [false, true]) {
    bitbucket = { user: "ada@example.com", name: "Ada" };
    let complete;
    const result = { status: "published", created: false, url: "https://bitbucket.org/example/docs/pull-requests/8" };
    bitbucketConfirmResult = delayed ? new Promise((resolve) => { complete = resolve; }) : result;
    const { host, view } = await mount(kind, collection([repo("docs", { forge: "bitbucket", unpublished: 1 })]));
    try {
      await [...host.all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
      await settle();
      const pending = [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push").onclick();
      await settle();
      const oldAction = delayed ? undefined : await reviewAction(host);
      if (!delayed) assert.ok(oldAction);
      const nextKey = `agent:main:other:${++sessions}`;
      collections.set(nextKey, { ...collection([repo("other")]), collection: { sessionKey: nextKey } });
      view.update({ props: { sessionKey: nextKey, agentId: "main" }, host: { request: hostRequest, ui: { openPanel() {} } }, signal: new AbortController().signal, presented: true, mountDefault: () => () => {} });
      if (delayed) complete(result);
      await pending;
      await settle();
      assert.equal([...host.all()].some((n) => n.tagName === "BUTTON" && n.textContent === "Review PR text"), false);
      assert.doesNotMatch(readable(host), /pushed commits to existing PR #8/);
      calls.length = 0;
      oldAction?.onclick({ preventDefault() {}, stopPropagation() {} });
      await settle();
      assert.equal(calls.some((c) => c.method === "sessions.send"), false);
    } finally { view.dispose(); bitbucket = undefined; bitbucketConfirmResult = undefined; }
  }
});

for (const kind of ["composer", "panel"]) test(`${kind}: a delayed PR text review failure stays in its original conversation`, async () => {
  bitbucket = { user: "ada@example.com", name: "Ada" };
  bitbucketConfirmResult = { status: "published", created: false, url: "https://bitbucket.org/example/docs/pull-requests/8" };
  const { host, view } = await mount(kind, collection([repo("docs", { forge: "bitbucket", unpublished: 1 })]));
  try {
    await [...host.all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    await settle();
    await [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push").onclick();
    await settle();
    let reject;
    controlledSend = new Promise((resolve, fail) => { reject = fail; });
    (await reviewAction(host)).onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    const nextKey = `agent:main:other:${++sessions}`;
    collections.set(nextKey, { ...collection([repo("other")]), collection: { sessionKey: nextKey } });
    view.update({ props: { sessionKey: nextKey, agentId: "main" }, host: { request: hostRequest, ui: { openPanel() {} } }, signal: new AbortController().signal, presented: true, mountDefault: () => () => {} });
    await settle();
    reject(new Error("The old PR text review failed"));
    await settle();
    assert.doesNotMatch(readable(host), /The old PR text review failed/);
    assert.equal([...host.all()].some((n) => (n.role ?? n.attributes.role) === "alert"), false);
  } finally { view.dispose(); controlledSend = undefined; bitbucket = undefined; bitbucketConfirmResult = undefined; }
});

for (const kind of ["composer", "panel"]) test(`${kind}: a delayed next-action check cannot publish into another conversation`, async () => {
  personal = { state: "connected", account: { id: 1, login: "octo" }, generation: "g1" };
  const step = { step: "push", by: "wtc", approve: "person", gateway: "github_publish", key: "docs:push:head1", reason: "One commit is ready to push" };
  const r = repo("docs", { unpublished: 1, next: step });
  const { host, view } = await mount(kind, collection([r]));
  try {
    let finish;
    nextResult = new Promise((resolve) => { finish = resolve; });
    calls.length = 0;
    titled(host, step.reason).onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    const nextKey = `agent:main:other:${++sessions}`;
    collections.set(nextKey, { ...collection([repo("other")]), collection: { sessionKey: nextKey } });
    view.update({ props: { sessionKey: nextKey, agentId: "main" }, host: { request: hostRequest, ui: { openPanel() {} } }, signal: new AbortController().signal, presented: true, mountDefault: () => () => {} });
    finish({ ok: true, result: { performed: false, repo: r } });
    await settle();
    assert.equal(calls.some((c) => c.method === "wtc.github.publish" || c.method === "sessions.send"), false);
    assert.doesNotMatch(readable(host), /Preparing to push docs|confirm to push/);
  } finally { view.dispose(); personal = null; nextResult = undefined; }
});

for (const phase of ["prepare", "confirm"]) for (const switchConversation of [false, true]) test(`composer: ${phase} batch ${switchConversation ? "stops after switching conversations" : "completes in its original conversation"}`, async () => {
  personal = { state: "connected", account: { id: 1, login: "octo" }, generation: "g1" };
  const previous = githubPublishResult;
  const prepared = { status: "needs_confirmation", requestId: "req-1" };
  githubPublishResult = prepared;
  const { host, view } = await mount("composer", collection([repo("api", { unpublished: 1 }), repo("docs", { unpublished: 1 })]));
  try {
    const push = () => titled(host, "Push all 2 eligible repositories; prepare each personal confirmation");
    if (phase === "confirm") { await push().onclick(); await settle(); }
    let finish;
    const delayed = new Promise((resolve) => { finish = resolve; });
    const published = (params) => ({ status: "published", url: `https://github.com/example/${params.sessionKey.endsWith(":api") ? "api" : "docs"}/pull/8` });
    if (phase === "prepare") githubPublishResult = (params) => params.sessionKey.endsWith(":api") ? delayed : prepared;
    else githubConfirmResult = (params) => params.sessionKey.endsWith(":api") ? delayed : published(params);
    calls.length = 0;
    const pending = phase === "prepare" ? push().onclick() : [...host.all()].find(n => n.tagName === "BUTTON" && n.title === "Confirm the captured push of api as @octo").onclick();
    await settle();
    if (switchConversation) {
      const nextKey = `agent:main:other:${++sessions}`;
      collections.set(nextKey, { ...collection([repo("other")]), collection: { sessionKey: nextKey } });
      view.update({ props: { sessionKey: nextKey, agentId: "main" }, host: { request: hostRequest, ui: { openPanel() {} } }, signal: new AbortController().signal, presented: true, mountDefault: () => () => {} });
    }
    finish(phase === "prepare" ? prepared : published({ sessionKey: "agent:main:owner:api" }));
    await pending;
    await settle();
    const method = phase === "prepare" ? "wtc.github.publish" : "wtc.github.confirm";
    assert.equal(calls.filter((c) => c.method === method).length, phase === "confirm" ? 1 : switchConversation ? 1 : 2);
    const review = phase === "confirm" && !switchConversation ? await reviewAction(host) : undefined;
    if (switchConversation) {
      assert.equal(review, undefined);
      assert.doesNotMatch(readable(host), /Preparing to push docs|docs: pushed/);
    } else if (phase === "confirm") {
      assert.ok(review);
      review.onclick({ preventDefault() {}, stopPropagation() {} });
      await settle();
      assert.match(calls.find((c) => c.method === "sessions.send").message, /api: review.*example\/api\/pull\/8/);
    }
  } finally { view.dispose(); personal = null; githubPublishResult = previous; githubConfirmResult = undefined; }
});

test("composer: a push is the person's, with their own account, after they confirm", async () => {
  const { host, view } = await mount("composer", busy);
  const card = () => [...host.all()].find((n) => n.className === "wtc-collection-card");
  const push = () => [...card().all()].find((n) => n.tagName === "BUTTON" && /^2 commits to push/.test(n.title));
  // Without their own connection, nothing is pushed: the shared account is
  // never used.
  calls.length = 0;
  personal = null;
  await push().onclick();
  assert.equal(calls.some((c) => c.method === "wtc.github.publish"), false);
  // The card says how to connect it, linking to the profile page.
  const howTo = [...host.all()].find((n) => n.className === "wtc-connect");
  assert.ok(howTo, "how to connect is shown");
  assert.ok([...howTo.all()].some((n) => n.tagName === "A" && n.href === "/settings/profile"));
  assert.match(howTo.textContent, /For me \(not For the system\)/);
  // With it, publishing asks for a confirmation, which the ↑ turns into.
  personal = { state: "connected", account: { id: 1, login: "octo" }, generation: "g1" };
  await push().onclick();
  await settle();
  assert.deepEqual(calls.find((c) => c.method === "wtc.github.publish").selection, { source: "personal", account: { id: 1, login: "octo" }, generation: "g1" });
  const confirm = [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push");
  assert.equal(confirm.title, "Confirm the captured push of api as @octo");
  assert.match(readable(host), /2 commits/);
  await confirm.onclick();
  await settle();
  assert.deepEqual(calls.find((c) => c.method === "wtc.github.confirm"),
    { method: "wtc.github.confirm", sessionKey: "agent:main:owner:api", agentId: "main", requestId: "req-1", generation: "g1", account: { id: 1, login: "octo" }, requestDigest: "d1" });
  personal = null;
  view.dispose();
});

test("composer: a new pull request opens with the title and description the agent proposed", async () => {
  personal = { state: "connected", account: { id: 1, login: "octo" }, generation: "g1" };
  bitbucket = { user: "ada@example.com", name: "Ada" };
  const proposal = { branch: "openclaw/test", title: "Add a web preview", body: "What, why, and how it was checked." };
  const data = collection([
    repo("web", { dirty: 1, unpublished: 1, proposal }),
    repo("hooks", { forge: "bitbucket", ahead: 1, unpublished: 1, proposal }),
    repo("docs", { ahead: 1 }),
    // An open pull request keeps its text: the gateway takes it only when it opens one.
    repo("api", { ahead: 1, unpublished: 1, proposal, pullRequest: { number: 7, state: "open", url: "https://github.com/octo/api/pull/7", checks: "none" } }),
  ]);
  const { host, view } = await mount("composer", data);
  await settle();
  const card = () => [...host.all()].find((n) => n.className === "wtc-collection-card");
  const push = (what) => [...card().all()].find((n) => n.tagName === "BUTTON" && n.title.startsWith(what));
  assert.match(push("1 uncommitted file and 1 commit to publish").title, /Title: "Add a web preview", with the agent's description\./);
  assert.match([...card().all()].find((n) => n.tagName === "BUTTON" && /Bitbucket/.test(n.title)).title, /Title: "Add a web preview", with the agent's description\.$/);
  assert.match(push("1 commit to push. Commit pending changes and push the branch; create a draft pull request if none exists, with your own GitHub").title, /proposed no title or description/);
  assert.doesNotMatch(push("1 commit to push. Commit pending changes and push the branch to PR #7").title, /Title|proposed/);
  calls.length = 0;
  await push("1 uncommitted file and 1 commit to publish").onclick();
  await settle();
  const published = calls.find((c) => c.method === "wtc.github.publish");
  assert.equal(published.title, "Add a web preview");
  assert.equal(published.body, "What, why, and how it was checked.");
  await push("1 commit to push. Commit pending changes and push the branch to PR #7").onclick();
  await settle();
  const again = calls.filter((c) => c.method === "wtc.github.publish").at(-1);
  assert.equal("title" in again || "body" in again, false);
  const bb = [...card().all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push.*Bitbucket/.test(n.title));
  await bb.onclick();
  await settle();
  assert.deepEqual(calls.at(-1).payload, { draft: true, dest: "main", title: "Add a web preview", description: proposal.body });
  bitbucket = undefined;
  personal = null;
  view.dispose();
});

test("Bitbucket descriptions reach the publisher and the captured confirmation in both views", async () => {
  for (const kind of ["composer", "panel"]) for (const title of ["Proposed title", undefined]) {
    bitbucket = { user: "ada@example.com", name: "Ada" };
    const body = "# Summary\n\n**Markdown** 🗂️\n\n<em>literal text</em>\n";
    const proposal = { branch: "openclaw/test", body, ...(title ? { title } : {}) };
    const { host, view } = await mount(kind, collection([repo("docs", { forge: "bitbucket", unpublished: 1, proposal })]));
    try {
      calls.length = 0;
      const push = [...host.all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push.*Bitbucket/.test(n.title));
      assert.match(push.title, /agent's description/);
      await push.onclick();
      await settle();
      const request = calls.find((c) => c.actionId === "publish");
      assert.equal(request.payload.description, body);
      assert.equal(request.payload.title, title);
      const confirm = [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push");
      assert.ok([...host.all()].some(n=>n.className==="wtc-pr-preview-source"&&n.textContent.includes(body)), "Source retains the exact captured description");
      assert.ok([...host.all()].some(n=>n.tagName==="STRONG"&&n.textContent==="Markdown"), "description is formatted");
      assert.match(readable(host), /existing PR text is kept/);
      assert.equal([...host.all()].some((n) => n.tagName === "EM"), false, "description is plain text in the tooltip");
      await confirm.onclick();
      await settle();
      assert.equal(calls.find((c) => c.method === "wtc.bitbucket.confirm").requestDigest, "bd1");
    } finally { view.dispose(); bitbucket = undefined; }
  }
});

test("an older Bitbucket publisher requests an upgrade instead of dropping the description", async () => {
  for (const kind of ["composer", "panel"]) for (const drops of [false, true]) {
    bitbucket = { user: "ada@example.com", name: "Ada" };
    bitbucketDropDescription = drops;
    bitbucketPublishError = drops ? undefined : new Error("plugin session action payload does not match schema: must NOT have additional properties");
    const { host, view } = await mount(kind, collection([repo("docs", { forge: "bitbucket", unpublished: 1, proposal: { branch: "openclaw/test", body: "A useful description." } })]));
    try {
      calls.length = 0;
      await [...host.all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push.*Bitbucket/.test(n.title)).onclick();
      await settle();
      assert.match(readable(host), /Bitbucket plugin 0\.3\.4 or later/);
      assert.match(readable(host), /nothing was published/);
      assert.equal(calls.filter((c) => c.actionId === "publish").length, 1, "no retry discards the body");
      assert.equal(calls.some((c) => c.method === "wtc.bitbucket.confirm" || c.method === "sessions.send"), false);
    } finally { view.dispose(); bitbucket = undefined; bitbucketPublishError = undefined; bitbucketDropDescription = false; }
  }
});

test("a title-only Bitbucket proposal says the description is absent and remains compatible", async () => {
  bitbucket = { user: "ada@example.com", name: "Ada" };
  const { host, view } = await mount("composer", collection([repo("docs", { forge: "bitbucket", unpublished: 1, proposal: { branch: "openclaw/test", title: "Title only" } })]));
  try {
    calls.length = 0;
    const push = [...host.all()].find((n) => n.tagName === "BUTTON" && /^1 commit to push.*Bitbucket/.test(n.title));
    assert.match(push.title, /without a proposed description/);
    await push.onclick();
    await settle();
    assert.deepEqual(calls.find((c) => c.actionId === "publish").payload, { draft: true, dest: "main", title: "Title only" });
    assert.ok([...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm push"));
  } finally { view.dispose(); bitbucket = undefined; }
});

test("composer: a repository without a branch yet", async () => {
  const { host, view } = await mount("composer", collection([repo("api", { branch: null })]));
  assert.ok(texts(host).includes("at main"));
  view.dispose();
});

test("panel: play, stop and start all run wtc svc", async () => {
  const { host, view } = await mount("panel", collection([repo("api")], [
    { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "absent" },
    { group: "api/docs", path: "api/docs/main", repo: "api", kind: "service", label: "docs", state: "ready", url: "http://127.0.0.1:42202" },
  ]));
  calls.length = 0;
  titled(host, "preview: absent. Start it").onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  titled(host, "docs is running. Stop it").onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  titled(host, "Start all services").onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  assert.deepEqual(calls.filter((c) => c.actionId === "svc").map((c) => c.payload),
    [{ op: "up", group: "api/web" }, { op: "down", group: "api/docs" }, { op: "up" }]);
  view.dispose();
});

test("panel: a new provider offers receiving-local configuration guidance", async () => {
  const { host, view } = await mount("panel", collection([repo("api")], [
    { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "ready", url: "http://127.0.0.1:42201" },
  ]));
  const pick = [...host.all()].find((n) => n.className === "wtc-tunnel-menu");
  // The gateway's portal first; without tunnel clients, the others are
  // installed first, and Tailscale is not offered on a personal tailnet.
  assert.deepEqual(pick.children.map((o) => o.value), ["gateway", "cloudflare", "ngrok", "devtunnel"]);
  assert.equal(pick.children[0].ariaLabel, "Gateway · OpenClaw portal");
  assert.equal(pick.children[1].ariaLabel, "Cloudflare · public link · configure first");
  // Only reachable on the gateway: the port, not a link.
  assert.ok(texts(host).includes(":42201"));
  calls.length = 0;
  svcResult = { ok: true, result: { setup:true,message:"Configure a collection override in .config/tunnels.toml with explicit scoped provider inputs first." } };
  await pick.children.find(o => o.value === "cloudflare").onclick({ preventDefault() {}, stopPropagation() {} });
  svcResult = { ok: true, result: { message: "done" } };
  assert.deepEqual(calls[0].payload, { op: "tunnel", group: "api/web", provider: "cloudflare", add: true });
  assert.equal(calls.some(c=>c.method==="sessions.send"),false,"setup guidance does not dispatch an installation or an agent task");
  assert.match(readable(host),/Configure a collection override/);
  view.dispose();
});

test("composer: start and stop all only with more than one service", async () => {
  const one = await mount("composer", collection([repo("api")], [
    { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "absent" },
  ]));
  assert.ok(titled(one.host, "preview: absent. Start it"));
  assert.equal(titled(one.host, "Start all services"), undefined);
  one.view.dispose();
});

test("panel: the ways to a service", async () => {
  const web = { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "ready", url: "http://127.0.0.1:42201" };
  const team = await mount("panel", { ...collection([repo("api")], [web]), tunnelProviders: ["tailscale", "cloudflare"], teamTailnet: true });
  const pick = [...team.host.all()].find((n) => n.className === "wtc-tunnel-menu");
  assert.deepEqual(pick.children.map((o) => o.ariaLabel),
    ["Gateway · OpenClaw portal", "Cloudflare · public link · configure first", "ngrok · public link · configure first", "Dev Tunnel · your account · configure first", "Tailscale · team tailnet · configure first"]);
  team.view.dispose();
  // Without portal ingress, the gateway's portal comes last, marked.
  const bare = await mount("panel", { ...collection([repo("api")], [web]), tunnelProviders: ["cloudflare"], portalIngress: false });
  const choice = [...bare.host.all()].find((n) => n.className === "wtc-tunnel-menu");
  assert.deepEqual(choice.children.map((o) => o.ariaLabel),
    ["Cloudflare · public link · configure first", "ngrok · public link · configure first", "Dev Tunnel · your account · configure first", "Gateway · OpenClaw portal · needs ingress"]);
  bare.view.dispose();
  // With every other way taken, the one left is named.
  const tunnels = ["cloudflare", "ngrok", "devtunnel"].map((p) => ({ group: "api/web", path: `api/web/${p}`, repo: "api", kind: "endpoint", provider: p, state: "idle" }));
  const last = await mount("panel", { ...collection([repo("api")], [web, ...tunnels]), tunnelProviders: [] });
  assert.ok([...last.host.all()].some((n) => n.tagName === "BUTTON" && n.title.startsWith("Open Gateway (OpenClaw portal)")), "one way left: no choice to make");
  last.view.dispose();
});

test("panel: a portal of the gateway beside its service", async () => {
  const web = { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "ready", url: "http://127.0.0.1:42201" };
  portals = [{ id: "p42201", title: "preview", port: 42201, listenPort: 41553, url: "http://172.30.0.2:41553/?openclaw_portal=t", publicUrl: "http://172.30.0.2:41553/", createdAtMs: 0 }];
  const open = await mount("panel", collection([repo("api")], [web]));
  const links = [...open.host.all()].filter((n) => n.tagName === "A").map((n) => n.textContent);
  // In the gateway column; a container's address, which a browser elsewhere
  // cannot reach, is marked.
  assert.ok(links.includes("open ⚠"));
  assert.ok(tables(open.host).at(-1)[0].includes("gateway"));
  // Listed without its URL, it opens again on a click.
  portals = [{ ...portals[0], url: undefined, id: "p42202" }];
  const listed = await mount("panel", collection([repo("api")], [web]));
  assert.ok(titled(listed.host, "Open the portal"));
  listed.view.dispose();
  portals = [{ ...portals[0], id: "p42201", url: "http://172.30.0.2:41553/?openclaw_portal=t" }];
  // Open already: not offered again.
  assert.equal([...open.host.all()].find((n) => n.className === "wtc-tunnel-menu").children.some((o) => o.value === "gateway"), false);
  calls.length = 0;
  titled(open.host, "Close the portal").onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  assert.deepEqual(calls.find((c) => c.method === "portal.close"), { method: "portal.close", id: "p42201" });
  portals = [];
  open.view.dispose();
});

test("panel: HTTP(S) service ports use scheme defaults for loopback display", async (t) => {
  for (const [url, port] of [
    ["http://localhost/", 80],
    ["http://localhost:80/", 80],
    ["https://localhost/", 443],
    ["https://localhost:443/", 443],
    ["http://127.0.0.1:8080/preview", 8080],
    ["https://127.0.0.1:9443/preview", 9443],
    ["http://[::1]/", 80],
    ["http://[::1]:80/", 80],
    ["https://[::1]/", 443],
    ["https://[::1]:443/", 443],
    ["https://[::1]:9443/preview", 9443],
  ]) await t.test(url, async () => {
    const web = { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "ready", url };
    const { host, view } = await mount("panel", collection([repo("api")], [web]));
    try {
      const hint = [...host.all()].find(n => n.title === `${url} on the gateway: open a tunnel to reach it from here`);
      assert.equal(hint?.textContent, `:${port}`);
    } finally { view.dispose(); }
  });
});

test("panel: HTTP(S) service ports associate only the matching gateway portal", async (t) => {
  for (const [url, port] of [
    ["http://localhost/", 80],
    ["http://localhost:80/", 80],
    ["https://localhost/", 443],
    ["https://localhost:443/", 443],
    ["https://localhost:9443/preview", 9443],
    ["http://[::1]/", 80],
    ["https://[::1]:443/", 443],
    ["https://[::1]:9443/preview", 9443],
    ["https://localhost:0/", null],
    ["http://localhost:99999/", null],
    ["not a URL", null],
    ["ftp://localhost:443/", null],
    ["ws://localhost:80/", null],
  ]) await t.test(url, async () => {
    portals = [80, 443, 9443].map(port => ({ id: `port-${port}`, port, publicUrl: `https://localhost:14443/preview/${port}`, url: `https://localhost:14443/preview/${port}` }));
    const web = { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "ready", url };
    const { host, view } = await mount("panel", collection([repo("api")], [web]));
    try {
      const links = [...host.all()].filter(n => n.tagName === "A" && n.href?.startsWith("https://localhost:14443/preview/"));
      assert.deepEqual(links.map(n => n.href), port ? [`https://localhost:14443/preview/${port}`] : []);
    } finally { view.dispose(); portals = []; }
  });
});

test("composer: collapsed, the same facts summed", async () => {
  const { host, view } = await mount("composer", busy);
  const card = [...host.all()].find((n) => n.className === "wtc-collection-card");
  const summary = card.children.find((n) => n.tagName === "SUMMARY");
  assert.equal([...summary.all()].find(n => n.className === "wtc-summary-facts").textContent, "±1↑ 2↓ 3PR1 ✗svc1/2");
  // ↑ pushes every repository, ↓ catches every one up.
  assert.ok(titled(summary, "Push api, each to its pull request or a new draft one"));
  assert.ok([...summary.all()].some((n) => n.tagName === "BUTTON" && /^Catch up api \(3\)/.test(n.title)));
  // Open, the tables have them and the summary does not repeat them.
  card.open = true;
  for (const fn of card.listeners.toggle) fn();
  assert.equal([...summary.all()].find(n => n.className === "wtc-summary-facts").textContent, "");
  view.dispose();
});

test("composer: collapsed, sub-session commits the collection lacks are not hidden", async () => {
  const facts = async (subSessions) => {
    const { host, view } = await mount("composer", { ...collection([repo("site"), repo("api")]), subSessions });
    const card = [...host.all()].find((n) => String(n.className).endsWith("-collection-card"));
    assert.equal(card.open, false);
    const summary = card.children.find((n) => n.tagName === "SUMMARY");
    const node = [...summary.all()].find(n => String(n.className).endsWith("-summary-facts"));
    view.dispose();
    return node;
  };
  const sub = (name, fields) => ({ name, collection: `beta--${name}`, repos: [repo("site", { branch: `openclaw/beta--${name}`, ...fields })] });
  // The collection's own repositories are clean: only the sub-sessions hold work.
  const ready = await facts([sub("docs", { toMerge: 2, behind: 1 }), { name: "nav", collection: "13-nav", repos: [repo("site", { branch: "openclaw/13-nav", toMerge: 1 }), repo("api", { branch: "openclaw/13-nav", toMerge: 0 })] }]);
  assert.equal(ready.textContent, "±·↑·↓·⑂3PR·");
  const fork = [...ready.all()].find((n) => n.title?.startsWith("3 commits of sub-sessions not merged"));
  assert.ok(fork, "the fact names what waits");
  assert.match(fork.title, /docs \(site openclaw\/beta--docs\): 2 commits/);
  assert.match(fork.title, /nav \(site openclaw\/13-nav\): 1 commit\n/);
  assert.doesNotMatch(fork.title, /api openclaw\/13-nav/, "a merged checkout is not listed");
  assert.match(fork.title, /taba catch-up --from <branch>/);
  // In the attention tone, as ± and ↑ are.
  assert.ok([...ready.all()].some((n) => n.textContent === "3" && n.style.cssText === "color:var(--warn, #bf8700)"));
  // Nothing to merge stays quiet: the header is the one without sub-sessions.
  assert.equal((await facts([sub("docs", { toMerge: 0, behind: 2, dirty: 1 })])).textContent, "±·↑·↓·PR·");
  assert.equal((await facts([sub("docs", { toMerge: null })])).textContent, "±·↑·↓·PR·");
  assert.equal((await facts([])).textContent, "±·↑·↓·PR·");
  assert.equal((await facts(undefined)).textContent, "±·↑·↓·PR·");
  // When the collection could not compare a checkout, nobody knows what is merged.
  const unknown = await facts([sub("docs", { toMerge: null, mergeError: "status failed" })]);
  assert.equal(unknown.textContent, "±·↑·↓·⑂?PR·");
  assert.ok([...unknown.all()].some((n) => n.textContent === "?" && n.style.cssText === "color:var(--danger, #cf222e)"));
});

test("composer: after a merge, ↓ leaves the finished branch even at the tip", async () => {
  const merged = (mergedIn) => ({ number: 2, state: "merged", url: "https://github.com/octo/site/pull/2", checks: "success", mergedIn });
  const { host, view } = await mount("composer", collection([repo("site", { pullRequest: merged(false) }), repo("docs", { pullRequest: merged(true) })]));
  await settle();
  const card = [...host.all()].find((n) => n.className === "wtc-collection-card");
  const downs = [...card.all()].filter((n) => n.tagName === "BUTTON" && n.textContent === "↓");
  // A bare glyph takes the same icon/value cell as a counted one, so it lines up.
  const bare = downs.find((n) => n.title.startsWith("#2 was merged."));
  assert.ok(bare.className.includes("wtc-count-control")); // taba:allow-wtc: existing control-UI class names
  assert.deepEqual(bare.children.map((n) => [n.className, n.textContent]), [["wtc-count-icon", "↓"], ["wtc-count-value", ""]]); // taba:allow-wtc: existing control-UI class names
  assert.ok(downs.some((n) => n.title === "#2 was merged. Return to main's tip, detached; keep it in the pull request list. The next change starts a new branch"));
  // Collapsed, both completed branches still need to be left.
  assert.ok(downs.some((n) => n.title.startsWith("Catch up site (#2 merged)")));
  assert.ok(downs.some((n) => /docs/.test(n.title)));
  calls.length = 0;
  await downs.find((n) => n.title.startsWith("#2 was merged")).onclick();
  await settle();
  assert.ok(calls.some((c) => c.actionId === "catch-up" && c.sessionKey === "agent:main:owner:site"));
  view.dispose();
});

test("completed rounds leave the repository row and remain in the PR list", async () => {
  const old = { number: 2, state: "merged", title: "First round", url: "https://github.com/octo/site/pull/2", checks: "success" };
  const current = repo("site", { branch: undefined, pullRequests: [old] });
  for (const kind of ["composer", "panel"]) {
    const { host, view } = await mount(kind, collection([current]));
    const [repos, prs] = tables(host);
    assert.equal(repos[1][0], "site");
    assert.equal(repos[1][1], "at main");
    assert.equal(repos[1][3], "1 archived PR");
    if (kind === "panel") assert.deepEqual(prs[1].slice(0, 3), ["#2", "site", "merged"]);
    else assert.equal(prs, undefined, "the conversation card keeps history in the sidebar");
    assert.ok(![...host.all()].some(n => n.tagName === "BUTTON" && !n.disabled && /^[↑↓]/.test(n.textContent)), "finished repositories keep disabled bulk slots without an executable push/catch-up");
    view.dispose();
  }
  // A following round keeps the earlier one; the same PR recorded during a
  // retry appears only once.
  const next = { ...old, number: 3, state: "open", title: "Next round" };
  const { host, view } = await mount("panel", collection([repo("site", { pullRequest: next, pullRequests: [old, next] })]));
  assert.deepEqual(tables(host)[1].slice(1).map((r) => r[0]), ["#2", "#3"]);
  view.dispose();
});

test("narrow: repository facts fold together and next steps retain their position", async () => {
  // A ResizeObserver whose width the test sets.
  const observers = [];
  globalThis.ResizeObserver = class { constructor(fn) { this.fn = fn; observers.push(this); } observe() {} disconnect() {} };
  try {
    const { host, view } = await mount("panel", busy);
    for (const o of observers) o.fn([{ contentRect: { width: 360 } }]);
    const [repos, services] = tables(host);
    assert.deepEqual(repos[0], ["Repository", "Next"]);
    assert.deepEqual(repos[1], ["apiopenclaw/test↑ 2↓ 3#7✗✗○", ""]);
    assert.deepEqual(services[1].slice(1), ["previewapi", "ready", ":42201", "calm-river✕", "+"]);
    view.dispose();
  } finally {
    delete globalThis.ResizeObserver;
  }
});

test("composer: without a collection, the card suggests where the latest message asks to work", async () => {
  const { latestUserText, startMessage } = await import("../dist/control-ui/v1/index.js");
  assert.equal(latestUserText([{ role: "user", content: "lets work on the site" }, { role: "assistant", content: "ok" }, { role: "user", content: [{ type: "text", text: "[OpenClaw heartbeat poll]" }] }]), "lets work on the site");
  assert.equal(latestUserText([]), "");
  // What Start sent was acted on: nothing to suggest until the person writes again.
  assert.equal(latestUserText([{ role: "user", content: "the site" }, { role: "user", content: "(wtc) Start this conversation's collection in taba project wtc with wtc-site: …" }]), "");
  assert.equal(latestUserText([{ role: "user", content: "lets work on the site\n\n(wtc) Start a new conversation …" }, { role: "user", content: "and the footer" }]), "and the footer");
  const { host, view } = await mount("composer", collection([]), [{ role: "user", content: [{ type: "text", text: "lets work on the site" }] }]);
  await settle();
  const card = () => [...host.all()].find((n) => n.className === "wtc-collection-card");
  assert.ok(card(), "a suggestion card");
  assert.ok(texts(card()).some((t) => /^Work in taba project /.test(t ?? "")));
  const ask = calls.find((c) => c.actionId === "suggest");
  assert.deepEqual(ask.payload, { text: "lets work on the site" });
  calls.length = 0;
  await [...card().all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Start").onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  assert.deepEqual(calls.find((c) => c.method === "sessions.send"), { method: "sessions.send", key: ask.sessionKey, message: `(wtc) ${startMessage({ project: "wtc", repos: ["wtc-site"] })}` });
  assert.match(startMessage({ project: "wtc", repos: ["wtc-site"] }), /wtc add-repo wtc-site --project wtc --worktree/);
  assert.equal(card(), undefined, "gone once started");
  view.dispose();
  // ✕ dismisses it until the card is mounted again; Change… is offered.
  const again = await mount("composer", collection([]), [{ role: "user", content: "the site" }]);
  await settle();
  const card2 = () => [...again.host.all()].find((n) => n.className === "wtc-collection-card");
  assert.ok(card2());
  const change = [...card2().all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Change…");
  assert.ok(change, "Change… is offered");
  await [...card2().all()].find((n) => n.tagName === "BUTTON" && n.title === "Not now").onclick({ preventDefault() {}, stopPropagation() {} });
  assert.equal(card2(), undefined);
  again.view.dispose();
  // A Start that fails puts the card back, saying why.
  failing.add("sessions.send");
  const retry = await mount("composer", collection([]), [{ role: "user", content: "the site" }]);
  await settle();
  const card3 = () => [...retry.host.all()].find((n) => n.className === "wtc-collection-card");
  await [...card3().all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Start").onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  failing.clear();
  assert.ok(card3(), "back after a failed Start");
  // A failure reads as one.
  assert.ok(texts(card3()).includes("⚠ sessions.send failed"));
  retry.view.dispose();
  // A failed load is no empty collection: nothing is suggested.
  const broken = await mount("composer", new Error("down"), [{ role: "user", content: "the site" }]);
  await settle();
  assert.equal([...broken.host.all()].find((n) => n.className === "wtc-collection-card"), undefined);
  broken.view.dispose();
  // Nothing to suggest: no card.
  const quiet = await mount("composer", collection([]), [{ role: "user", content: "hello" }]);
  await settle();
  assert.equal([...quiet.host.all()].find((n) => n.className === "wtc-collection-card"), undefined);
  quiet.view.dispose();
});

test("composer: the suggestion is asked again only for a new message, and not more than every ten seconds", async () => {
  const { mock } = await import("node:test");
  mock.timers.enable({ apis: ["Date"], now: 1_000_000 });
  try {
    const history = [{ role: "user", content: "lets work on the site" }];
    const { host, view } = await mount("composer", collection([]), history);
    await settle();
    const asked = () => calls.filter((c) => c.actionId === "suggest").length;
    const before = asked();
    const sessionKey = [...collections.keys()].at(-1);
    const again = async () => {
      view.update({ props: { sessionKey, agentId: "main" }, host: { request: hostRequest, ui: { openPanel() {} } }, signal: new AbortController().signal, presented: true, mountDefault: () => () => {} });
      await settle();
    };
    // Within ten seconds: not asked again, whatever the text.
    mock.timers.tick(5_000);
    history.push({ role: "user", content: "the invoices" });
    await again();
    assert.equal(asked(), before);
    // Later, with the same text as last time asked: not asked again either.
    history.pop();
    mock.timers.tick(11_000);
    await again();
    assert.equal(asked(), before);
    // A new message after ten seconds: asked.
    history.push({ role: "user", content: "and the site footer" });
    mock.timers.tick(11_000);
    await again();
    assert.equal(asked(), before + 1);
    view.dispose();
  } finally {
    mock.timers.reset();
  }
});

test("composer: the draft is suggested about once typing pauses, and Start sends it along", async () => {
  const { isMainSession, startMessage } = await import("../dist/control-ui/v1/index.js");
  assert.equal(isMainSession("agent:main:main"), true);
  assert.equal(isMainSession("agent:main:dashboard:abc"), false);
  assert.match(startMessage({ project: "wtc", repos: ["wtc-site"] }, true), /^Start a new conversation .*sessions_spawn with visible: true.*wtc add-repo wtc-site --project wtc/);
  const { mock } = await import("node:test");
  // settle() waits on setTimeout, which this test fakes.
  const flush = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r)); };
  const { host, view } = await mount("composer", collection([]));
  await settle();
  mock.timers.enable({ apis: ["setTimeout"] });
  try {
    const sessionKey = [...collections.keys()].at(-1);
    let draft = "";
    const sent = [];
    const props = () => ({ sessionKey, agentId: "main", draft, setDraft: (d) => { draft = d; }, send: async () => { sent.push(draft); return true; } });
    const type = async (text) => {
      draft = text;
      view.update({ props: props(), host: { request: hostRequest, ui: { openPanel() {} } }, signal: new AbortController().signal, presented: true, mountDefault: () => () => {} });
      await flush();
    };
    calls.length = 0;
    await type("lets work on the site");
    assert.equal(calls.filter((c) => c.actionId === "suggest").length, 0, "not while typing");
    mock.timers.tick(800);
    await flush();
    await flush();
    assert.deepEqual(calls.find((c) => c.actionId === "suggest")?.payload, { text: "lets work on the site", draft: true });
    const card = () => [...host.all()].find((n) => n.className === "wtc-collection-card");
    assert.ok(card(), "suggested from the draft");
    await [...card().all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Start").onclick({ preventDefault() {}, stopPropagation() {} });
    await flush();
    assert.equal(sent.length, 1);
    assert.ok(sent[0].startsWith("lets work on the site\n\n(wtc) Start this conversation's collection in taba project wtc"));
    assert.equal(calls.some((c) => c.method === "sessions.send"), false, "through the composer's own send");
    view.dispose();
  } finally {
    mock.timers.reset();
  }
});

test("composer: in Home, Start asks for a conversation of its own; a refused send gives the draft back", async () => {
  const { startMessage } = await import("../dist/control-ui/v1/index.js");
  const { mock } = await import("node:test");
  const flush = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r)); };
  const { host, view } = await mount("composer", collection([]), [], "agent:main:main");
  await settle();
  mock.timers.enable({ apis: ["setTimeout"] });
  try {
    let draft = "";
    let accept = false;
    const sent = [];
    const props = () => ({ sessionKey: "agent:main:main", agentId: "main", draft, setDraft: (d) => { draft = d; }, send: async () => { sent.push(draft); return accept; } });
    const type = async (text) => { draft = text; view.update({ props: props(), host: { request: hostRequest, ui: { openPanel() {} } }, signal: new AbortController().signal, presented: true, mountDefault: () => () => {} }); await flush(); };
    await type("lets work on the site");
    mock.timers.tick(800);
    await flush();
    const card = () => [...host.all()].find((n) => n.className === "wtc-collection-card");
    assert.ok(texts(card()).some((t) => /^Start a conversation in taba project /.test(t ?? "")));
    // Refused: the draft as written comes back, and the card with it.
    await [...card().all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Start").onclick({ preventDefault() {}, stopPropagation() {} });
    await flush();
    assert.equal(sent[0], `lets work on the site\n\n(wtc) ${startMessage({ project: "wtc", repos: ["wtc-site"] }, true)}`);
    assert.equal(draft, "lets work on the site");
    assert.ok(card(), "the card is back after a refused send");
    // Sent: Home stays open to further suggestions.
    accept = true;
    await type("lets work on the site footer");
    mock.timers.tick(800);
    await flush();
    await [...card().all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Start").onclick({ preventDefault() {}, stopPropagation() {} });
    await flush();
    await type("and the site header too");
    mock.timers.tick(800);
    await flush();
    assert.ok(card(), "Home is suggested to again");
    view.dispose();
  } finally {
    mock.timers.reset();
  }
});

test("the plugin registers the panel, the composer and a session-menu action, and no header bar", async () => {
  const { default: ui } = await import("../dist/control-ui/v1/index.js");
  const actions = [];
  const noop = () => () => {};
  ui.activate({ ui: { registerPanel: noop, registerReplacement: noop, registerAction: (a) => { actions.push(a); return () => {}; }, selectReplacement() {} } });
  assert.deepEqual(actions.map((a) => [a.id, a.placement]), [["open-collection-session", "session"]]);
});

test("panel: a ready service that doesn't answer, and a tunnel whose provider needs a login", async () => {
  const web = { group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "ready", url: "http://127.0.0.1:42201", answering: "no", answer_detail: "HTTP 502" };
  const tunnel = { group: "api/web", path: "api/web/tailscale", repo: "api", kind: "endpoint", provider: "tailscale", state: "ready", url: "https://host.example.ts.net:42201", login: "Tailscale needs a login: tailscale up" };
  const { host, view } = await mount("panel", { ...collection([repo("api")], [web, tunnel]), tunnelProviders: ["tailscale"] });
  const all = [...host.all()];
  assert.ok(all.some((n) => n.textContent !== "⚠" && /^ready, not answering now \(HTTP 502\)/.test(n.title ?? n.textContent ?? "")), "the service says it isn't answering");
  assert.ok(all.some((n) => n.textContent === "Sign in" && /Tunnel health:.*Tailscale needs a login: tailscale up/.test(n.title)), "the tunnel names its login error separately from access");
  view.dispose();
  // A closed tunnel's provider login leaves a healthy service healthy; the
  // button that opens it again says what to do first.
  const fine = { ...web, answering: "yes", answer_detail: undefined };
  const closed = { ...tunnel, state: "idle" };
  const quiet = await mount("panel", { ...collection([repo("api")], [fine, closed]), tunnelProviders: ["tailscale"] });
  const nodes = [...quiet.host.all()];
  assert.ok(!nodes.some((n) => /not answering|⚠|^Sign in$/.test(n.textContent ?? "") || /^ready: /.test(n.title ?? "")), "nothing marked as failing");
  assert.ok(nodes.some((n) => n.tagName === "BUTTON" && /Open the tailscale tunnel again .*First: Tailscale needs a login: tailscale up/.test(n.title)));
  quiet.view.dispose();
});

test("composer: a repository with nothing on its branch shows its base", async () => {
  const { host, view } = await mount("composer", collection([
    repo("wtc-site"),
    repo("wtc-cli", { ahead: 1, unpublished: 1 }),
  ]));
  await settle();
  const card = [...host.all()].find((n) => n.className === "wtc-collection-card");
  card.open = true;
  for (const fn of card.listeners.toggle) fn();
  const codes = [...card.all()].filter((n) => n.tagName === "CODE");
  const site = codes.find((n) => n.textContent === "at main");
  assert.ok(site, "the untouched one shows its base");
  assert.match(site.title, /Checked out on branch openclaw\/test/);
  assert.ok(codes.some((n) => n.textContent === "openclaw/test"), "the one with a commit shows its branch");
  view.dispose();
});

test("composer: a sub-session has its own rows, merges into the task's checkout, and is discarded after asking again", async () => {
  const data = {
    ...collection([repo("site")]),
    subSessions: [{ name: "docs", collection: "test--docs", repos: [
      repo("site", { sessionKey: "agent:main:owner:site-docs", branch: "openclaw/test--docs", dirty: 13, toMerge: 2, taskSessionKey: "agent:main:owner:site" }),
    ] }],
  };
  const { host, view } = await mount("composer", data);
  const card = [...host.all()].find((n) => n.className === "wtc-collection-card");
  const [repos] = tables(card);
  // site once for the task; the worker's site is a sub-row under it, with the
  // same columns against the task: ± its files, ↑ into the task, no PR.
  assert.deepEqual(repos.slice(1), [
    ["site", "at main", "", ""],
    ["↳docs✕", "openclaw/test--docs", "± 13↑ 2", ""],
  ]);
  const named = (re) => [...card.all()].find((n) => n.tagName === "BUTTON" && re.test(n.title));

  calls.length = 0;
  await named(/^2 commits on openclaw\/test--docs not in the collection's site/).onclick();
  assert.deepEqual(calls.map((c) => [c.actionId, c.sessionKey, c.payload?.from]), [["catch-up", "agent:main:owner:site", "openclaw/test--docs"]]);

  // ✕ asks again, naming what would go; the second click deletes the sessions.
  calls.length = 0;
  named(/^Discard sub-session docs/).onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  assert.equal(calls.length, 0);
  const again = named(/^Click again to discard sub-session docs\. It has 13 uncommitted files and 2 commits not merged\.$/);
  assert.ok(again);
  await again.onclick();
  assert.deepEqual(calls.map((c) => [c.method, c.key]), [["sessions.delete", "agent:main:owner:site-docs"]]);
  view.dispose();
});

test("composer: a sub-session's merge conflict goes to the conversation; an unknown merge state is said before discarding", async () => {
  const data = {
    ...collection([repo("site")]),
    subSessions: [{ name: "docs", collection: "test--docs", repos: [
      repo("site", { sessionKey: "agent:main:owner:site-docs", branch: "openclaw/test--docs", toMerge: 1, taskSessionKey: "agent:main:owner:site" }),
      repo("harness", { sessionKey: "agent:main:owner:harness-docs", branch: "openclaw/test--docs", toMerge: null, taskSessionKey: null }),
    ] }],
  };
  let { host, view } = await mount("composer", data);
  let card = [...host.all()].find((n) => n.className === "wtc-collection-card");
  const named = (re) => [...card.all()].find((n) => n.tagName === "BUTTON" && re.test(n.title));
  const stop = { preventDefault() {}, stopPropagation() {} };

  catchUpResult = { ok: true, result: { code: 1, json: null, message: "wtc: merging openclaw/test--docs into openclaw/test conflicts in: index.md. The merge was aborted and the checkout is as before. Merge by hand with `git merge openclaw/test--docs`, resolve, commit — do not rebase\n" } };
  calls.length = 0;
  await named(/^1 commit on openclaw\/test--docs not in the collection's site/).onclick();
  assert.deepEqual(calls.map((c) => c.actionId ?? c.method), ["catch-up", "sessions.send"]);
  assert.equal(calls[1].message, "/skill taba-catch-up site: merging sub-session docs's openclaw/test--docs (wtc catch-up --from openclaw/test--docs) conflicts in index.md.");
  catchUpResult = { ok: true, result: { code: 0, json: { summary: "merged" } } };

  assert.equal(named(/^Discard sub-session docs/),undefined,"a worker with an outstanding resolution cannot be discarded");
  view.dispose();({host,view}=await mount("composer",data));card=[...host.all()].find(n=>n.className==="wtc-collection-card");
  // The task has no checkout of the harness: nothing says what is merged.
  assert.ok(named(/^Discard sub-session docs, in all its 2 repositories: .*Whether its commits in harness are merged is not known\.$/));
  named(/^Discard sub-session docs/).onclick(stop);
  await settle();
  calls.length = 0;
  preserved = { "agent:main:owner:harness-docs": { id: "w9", branch: "openclaw/test--docs", path: "/worktrees/w9", reason: "busy" } };
  await named(/^Click again to discard sub-session docs/).onclick();
  preserved = {};
  assert.deepEqual(calls.map((c) => c.key), ["agent:main:owner:site-docs", "agent:main:owner:harness-docs"]);
  await settle();
  assert.match(readable(card), /Sub-session docs discarded; OpenClaw kept the worktree of harness \(busy, at \/worktrees\/w9\)\./);
  view.dispose();
});

test("composer: a catch-up that fails reads as a failure, without wtc's prefix", async () => {
  const { host, view } = await mount("composer", busy);
  const card = [...host.all()].find((n) => n.className === "wtc-collection-card");
  catchUpResult = { ok: true, result: { code: 1, json: null, message: "wtc: cannot fetch main from origin: exit status 128\n" } };
  await [...card.all()].find((n) => n.tagName === "BUTTON" && /^3 new on main\. Catch up/.test(n.title)).onclick();
  catchUpResult = { ok: true, result: { code: 0, json: { summary: "merged" } } };
  const note = [...card.all()].find(n => n.className?.includes("wtc-header-feedback"));
  assert.equal(note.tagName, "BUTTON");
  assert.match(note.ariaLabel, /api: cannot fetch main from origin: exit status 128/);
  assert.match(note.style.color, /var\(--danger/);
  assert.match([...host.all()].find(n => n.className?.startsWith("wtc-toolbar-primary")).textContent, /Failed/, "failure remains visible in the fixed primary slot at narrow widths");
  view.dispose();
});

test("panel: a failure stays one across a refresh; a sub-session merge that fails reads as one too", async () => {
  const data = {
    ...busy,
    subSessions: [{ name: "docs", collection: "test--docs", repos: [
      repo("web", { sessionKey: "agent:main:owner:web-docs", branch: "openclaw/test--docs", toMerge: 1, taskSessionKey: "agent:main:owner:web" }),
    ] }],
  };
  const { host, view } = await mount("panel", data);
  const button = (re) => [...host.all()].find((n) => n.tagName === "BUTTON" && re.test(n.title));
  const log = () => [...host.all()].find(n => n.className === "wtc-activity-item" && n.role === "alert");
  catchUpResult = { ok: true, result: { code: 1, json: null, message: "wtc: cannot fetch main from origin\n" } };
  await button(/^3 new on main\. Catch up/).onclick();
  assert.match(readable(host), /api: cannot fetch main from origin/);
  assert.equal(log().role, "alert");
  // The refresh after it renders the panel again; the failure stays.
  await settle();
  assert.match(readable(host), /api: cannot fetch main from origin/);

  catchUpResult = { ok: true, result: { code: 1, json: null, message: "wtc: web has no branch openclaw/test--docs\n" } };
  await button(/^1 commit on openclaw\/test--docs not in the collection's web/).onclick();
  assert.match(readable(host), /web: web has no branch openclaw\/test--docs/);
  catchUpResult = { ok: true, result: { code: 0, json: { summary: "merged" } } };
  view.dispose();
});

test("composer: a sub-session with uncommitted files is reviewed by the conversation; a clean one's ↓ merges the collection's branch", async () => {
  const sub = (fields) => ({
    ...collection([repo("site", { branch: "openclaw/test", ahead: 1 })]),
    subSessions: [{ name: "nav", collection: "13-docs-nav", repos: [
      repo("site", { sessionKey: "agent:main:owner:site-nav", branch: "openclaw/13-docs-nav", path: "/worktrees/w5", toMerge: 0, behind: 2,
        taskSessionKey: "agent:main:owner:site", taskBranch: "openclaw/test", ...fields }),
    ] }],
  });
  const dirty = await mount("composer", sub({ dirty: 3,
    uncommitted: [{ path: "a.md", state: "same" }, { path: "b.md", state: "differs" }, { path: "c.mjs", state: "only" }] }));
  let card = [...dirty.host.all()].find((n) => n.className === "wtc-collection-card");
  assert.deepEqual(tables(card)[0][2], ["↳nav✕", "openclaw/13-docs-nav", "± 3↓ 2", ""]);
  const buttons = () => [...card.all()].filter((n) => n.tagName === "BUTTON");
  // With uncommitted files there is no catch-up to click: it would refuse.
  assert.equal(buttons().find((n) => /^2 commits of the collection's site/.test(n.title)), undefined);
  const review = buttons().find((n) => /^3 uncommitted files, compared with the collection's site:/.test(n.title));
  assert.match(review.title, /^3 uncommitted files, compared with the collection's site:\ndiffers: b.md\nonly here: c.mjs\nthe same in the collection: a.md\n\nAsk the conversation/);
  calls.length = 0;
  await review.onclick();
  assert.equal(calls.at(-1).method, "sessions.send");
  assert.match(calls.at(-1).message, /^Sub-session nav left 3 uncommitted files in its checkout of site \(\/worktrees\/w5\)\. These differ from yours or only it has them: b\.md, c\.mjs\..*Don't commit in its checkout/);
  dirty.view.dispose();

  // Clean, ↓ merges the collection's branch by its name, in the sub-session's checkout.
  const clean = await mount("composer", sub({}));
  card = [...clean.host.all()].find((n) => n.className === "wtc-collection-card");
  calls.length = 0;
  await buttons().find((n) => /^2 commits of the collection's site not on openclaw\/13-docs-nav/.test(n.title)).onclick();
  assert.deepEqual(calls.map((c) => [c.actionId, c.sessionKey, c.payload]), [["catch-up", "agent:main:owner:site-nav", { from: "openclaw/test" }]]);
  clean.view.dispose();
});


const withChoices = (name, kind = "fix-checks") => {
  const step = { repo: name, step: kind, by: "agent", skill: "wtc-follow", key: `${name}:${kind}:head1`, reason: `${name} needs ${kind}` };
  const alternative = { ...step, step: "follow-pr", key: `${name}:follow-pr:head1`, reason: `Check ${name}'s current PR` };
  return repo(name, { next: step, choices: { recommended: step.key, actions: [{ ...step, available: true }, { ...alternative, available: true }, { ...step, step: "review", key: `${name}:review`, available: false, blocked: "No review adapter" }] } });
};
const clickText = async (host, text) => {
  const b = [...host.all()].find((n) => n.tagName === "BUTTON" && (n.textContent === text || text === "Catch up 2 repos →" && n.textContent === "Catch up 2" || text === "Choose steps…" && n.ariaLabel === "Choose steps…" || text === "Cancel queued" && n.title === "Stop queued dispatches; active work continues" || text === "Allow retry" && n.title === "Check the conversation before retrying unchanged work"));
  assert.ok(b, text); b.onclick({ preventDefault() {}, stopPropagation() {} });
  for (let i = 0; i < 6; i++) await settle();
};

const chooseSteps = async (host) => {
  if (!buttons(host).includes("Exit selection")) await clickText(host, "Choose steps…");
};

test("selected mixed actions retain alternatives and combine author handoffs", async () => {
  for (const kind of ["composer", "panel"]) {
    const api = withChoices("api"), web = withChoices("web", "address-review");
    const clock=requestClock();
    const { host, view, context } = await mount(kind, collection([api, web]));
    let sidebar;
    try {
      await chooseSteps(host);
      const select = [...host.all()].find((n) => n.tagName === "SELECT" && n.ariaLabel === "Action for web");
      select.value = web.choices.actions[1].key; select.onchange();
      await chooseSteps(host); await clickText(host, "Select suggested");
      calls.length = 0;
      assert.equal(calls.length, 0, "selection must not dispatch");
      nextResult = ({ payload }) => {
        const r = payload.ownerSessionKey === api.sessionKey ? api : web;
        return { ok: true, result: { performed: false, repo: { ...r, next: r.choices.actions.find((a) => a.key === payload.key) } } };
      };
      await clickText(host, "Run selected (2)");
      const sends = calls.filter((c) => c.method === "sessions.send");
      assert.equal(sends.length, 1, "one author conversation gets one prompt");
      assert.match(sends[0].message, /api needs fix-checks/);
      assert.match(sends[0].message, /Check web's current PR/);
      assert.doesNotMatch(sends[0].message, /web needs address-review/);
      assert.match(readable(host), /Sent to agent|completion pending/);
      await chooseSteps(host); await clickText(host, "Select suggested");
      assert.ok(buttons(host).includes("Run selected"), "unchanged handoffs cannot be immediately resent");
      assert.equal(buttons(host).includes("Allow retry"),false,"unknown work cannot be released by a per-view retry flag");
      await expireRequests(clock.expirations);
      sidebar=kind==="panel"?{host}:await mount("panel",collection([api,web]),undefined,context.props.sessionKey,{focus:"activity"});
      await acknowledgeRequests(sidebar.host);
      const rowActions = [...host.all()].filter(n => n.className === "wtc-next-step");
      assert.ok(rowActions.some(n => [...n.all()].some(b => b.tagName === "SELECT" && !b.disabled)), "retry restores selectable row alternatives");
      await chooseSteps(host); await clickText(host, "Select suggested");
      assert.ok(buttons(host).includes("Run selected (2)"), "explicit retry recovers an unchanged failed handoff");
    } finally { if(kind!=="panel")sidebar?.view.dispose();view.dispose();nextResult=undefined;clock.restore(); }
  }
});

test("batch stale targets fail independently and an unselected new repository stays excluded", async () => {
  for (const kind of ["composer", "panel"]) {
    const api = withChoices("api"), web = withChoices("web");
    const sessionKey = `agent:main:batch:${++sessions}`;
    const { host, view } = await mount(kind, collection([api, web]), undefined, sessionKey);
    try {
      await chooseSteps(host); await clickText(host, "Select suggested");
      const tools = withChoices("tools");
      collections.set(sessionKey, collection([api, web, tools]));
      await [...host.all()].find(n => n.tagName === "BUTTON" && (n.title === "Refresh" || /\. Refresh$/.test(n.title))).onclick({ preventDefault() {}, stopPropagation() {} });
      assert.match(readable(host), /tools/);
      calls.length = 0;
      nextResult = ({ payload }) => payload.ownerSessionKey === api.sessionKey ? { ok: false, error: "Head changed" } : { ok: true, result: { performed: false, repo: web } };
      await clickText(host, "Run selected (2)");
      assert.ok([...host.all()].some(n => n.title === "Failed or stale: Head changed"));
      const sends = calls.filter((c) => c.method === "sessions.send");
      assert.equal(sends.length, 1);
      assert.match(sends[0].message, /web needs/); assert.doesNotMatch(sends[0].message, /api needs|tools/);
      assert.equal(calls.filter((c) => c.actionId === "next" && c.payload.ownerSessionKey === tools.sessionKey).length, 0);
    } finally { view.dispose(); nextResult = undefined; }
  }
});

test("cancelling a batch or switching conversations prevents queued handoffs", async () => {
  for (const kind of ["composer", "panel"]) for (const switchView of [false, true]) {
    const r = withChoices("api"); const { host, view } = await mount(kind, collection([r]));
    let release;
    try {
      await chooseSteps(host); await clickText(host, "Select suggested");
      nextResult = () => new Promise((resolve) => { release = resolve; }); calls.length = 0;
      await clickText(host, "Run selected (1)");
      assert.ok(release);
      if (switchView) {
        const key = `agent:main:other:${++sessions}`; collections.set(key, collection([repo("other")]));
        view.update({ props: { sessionKey: key, agentId: "main" }, host: { request: hostRequest, ui: { openPanel() {} } }, signal: new AbortController().signal, presented: true, mountDefault: () => () => {} }); await settle();
      } else await clickText(host, "Cancel queued");
      release({ ok: true, result: { performed: false, repo: r } });
      for (let i=0;i<6;i++) await settle();
      assert.equal(calls.filter((c) => c.method === "sessions.send").length, 0);
      if (switchView) assert.doesNotMatch(readable(host), /api needs|completion pending/);
      else assert.match(readable(host), /Cancelled|Stopped/);
    } finally { view.dispose(); nextResult = undefined; }
  }
});


test("closing or aborting a view cancels selected work before handoff", async () => {
 for(const kind of ["composer","panel"])for(const lifecycle of ["dispose","abort"]){
  const r=withChoices("api");const {host,view,abort}=await mount(kind,collection([r]));let release;
  try{
   await chooseSteps(host); await clickText(host,"Select suggested");
   nextResult=()=>new Promise(resolve=>{release=resolve});calls.length=0;
   await clickText(host,"Run selected (1)");assert.ok(release);
   if(lifecycle==="dispose")view.dispose();else abort();
   release({ok:true,result:{performed:false,repo:r}});
   for(let i=0;i<6;i++)await settle();
   assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,`${kind}/${lifecycle}`);
   assert.equal(calls.filter(c=>c.actionId==="next").length,1,"no queued recheck after exit");
  }finally{view.dispose();nextResult=undefined;}
 }
});

test("a captured batch cannot duplicate an in-flight individual author handoff", async () => {
 for(const kind of ["composer","panel"]){
  const r=withChoices("api");const {host,view}=await mount(kind,collection([r]));let finish;
  try{
   nextResult={ok:true,result:{performed:false,repo:r}};
   await chooseSteps(host); await clickText(host,"Select suggested");
   controlledSend=new Promise(resolve=>{finish=resolve});calls.length=0;
   await clickText(host,"Exit selection"); await clickText(host,"Fix checks");
   assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
   await clickText(host,"Run chosen (1) →");
   assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"batch reused an in-flight reservation");
   finish({});for(let i=0;i<6;i++)await settle();
  }finally{finish?.({});view.dispose();nextResult=undefined;controlledSend=undefined;}
 }
});


test("publication preparation checks cancellation after revalidation and account lookup", async () => {
 for(const kind of ["composer","panel"])for(const boundary of ["revalidation","options"])for(const cli of ["taba","wtc"]){ // taba:allow-wtc: steps from a CLI before the rename
  const step={step:"push",by:cli,approve:"person",gateway:"github_publish",key:"push:h1",reason:"Push exact commits"};
  const r=repo("api",{ahead:1,unpublished:1,next:step,choices:{recommended:step.key,actions:[{...step,available:true}]}});
  personal={state:"connected",account:{login:"demo"},generation:"g1"};
  const {host,view}=await mount(kind,collection([r]));let release;
  try{
   await chooseSteps(host); await clickText(host,"Select suggested");await clickText(host,"Run selected (1)");
   nextResult=boundary==="revalidation"?()=>new Promise(resolve=>{release=resolve}):{ok:true,result:{performed:false,repo:r}};
   if(boundary==="options")controlledOptions=new Promise(resolve=>{release=resolve});
   calls.length=0;await clickText(host,"Confirm 1 actions");assert.ok(release);
   await clickText(host,"Cancel queued");
   release(boundary==="revalidation"?{ok:true,result:{performed:false,repo:r}}:{personal});
   for(let i=0;i<6;i++)await settle();
   assert.equal(calls.filter(c=>c.method==="wtc.github.publish"||c.method==="wtc.github.confirm").length,0,`${kind}/${boundary}`);
   assert.match(readable(host),/Cancelled/);
  }finally{view.dispose();nextResult=undefined;controlledOptions=undefined;personal=null;}
 }
});

test("publication preparation stops after abort or disposal during account lookup", async () => {
 for(const kind of ["composer","panel"])for(const lifecycle of ["abort","dispose"]){
  const step={step:"push",by:"wtc",approve:"person",gateway:"github_publish",key:"push:h1",reason:"Push exact commits"};
  const r=repo("api",{ahead:1,unpublished:1,next:step,choices:{recommended:step.key,actions:[{...step,available:true}]}});
  personal={state:"connected",account:{login:"demo"},generation:"g1"};
  const {host,view,abort}=await mount(kind,collection([r]));let release;
  try{
   await chooseSteps(host); await clickText(host,"Select suggested");await clickText(host,"Run selected (1)");
   nextResult={ok:true,result:{performed:false,repo:r}};controlledOptions=new Promise(resolve=>{release=resolve});calls.length=0;
   await clickText(host,"Confirm 1 actions");assert.ok(release);
   if(lifecycle==="abort")abort();else view.dispose();
   release({personal});for(let i=0;i<6;i++)await settle();
   assert.equal(calls.filter(c=>c.method==="wtc.github.publish"||c.method==="wtc.github.confirm").length,0,`${kind}/${lifecycle}`);
  }finally{view.dispose();nextResult=undefined;controlledOptions=undefined;personal=null;}
 }
});

test("catch-up selections dispatch on one click without redundant single-choice menus", async () => {
 for(const kind of ["composer","panel"]){
  const rows=["api","docs"].map((name,i)=>{const next={step:"catch-up",by:"wtc",...(i===0?{approve:"agent"}:{}),command:["wtc","catch-up"],key:`${name}:catchup`,reason:`${i+1} new on main`};return repo(name,{next,choices:{recommended:next.key,actions:[{...next,available:true}]}})});
  const {host,view}=await mount(kind,collection(rows));
  try{
   assert.equal([...host.all()].filter(n=>n.tagName==="SELECT").length,0);
   nextResult=({payload})=>({ok:true,result:{performed:true,repo:rows.find(r=>r.sessionKey===payload.ownerSessionKey),code:0}});
   await chooseSteps(host); await clickText(host,"Select suggested");calls.length=0;await clickText(host,"Run selected (2)");
   const nextCalls=calls.filter(c=>c.actionId==="next");assert.equal(nextCalls.length,2);assert.equal(nextCalls[0].payload.approveCatchUp,true);
   assert.equal(buttons(host).some(b=>/^Confirm /.test(b)),false);
   assert.match(readable(host),/✓ Caught up/);
   assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,"a person's catch-up click can run the mechanical action directly");
  }finally{view.dispose();nextResult=undefined;}
 }
});


test("manual catch-up with alternatives promises Run rather than an agent handoff", async () => {
 for(const kind of ["composer","panel"])for(const cli of ["taba","wtc"]){ // taba:allow-wtc: steps from a CLI before the rename
  const step={step:"catch-up",by:cli,approve:"agent",command:[cli,"catch-up"],key:"catchup:h1",reason:"Merge the current base cleanly"};
  const r=repo("api",{next:step,choices:{recommended:step.key,actions:[{...step,available:true},{step:"follow-pr",by:"agent",skill:"wtc-follow",key:"follow:h1",available:true}]}});
  const {host,view}=await mount(kind,collection([r]));
  try{
   await chooseSteps(host); await clickText(host, "Select suggested");
   assert.ok(buttons(host).includes("Run selected (1)"));assert.equal(buttons(host).includes("Ask agent"),false);
   nextResult={ok:true,result:{performed:true,repo:r,code:0}};calls.length=0;await clickText(host,"Run selected (1)");
   assert.equal(calls.find(c=>c.actionId==="next").payload.approveCatchUp,true);
   assert.equal(calls.some(c=>c.method==="sessions.send"),false);
  }finally{view.dispose();nextResult=undefined;}
 }
});

test("compact recommendations run directly and keep selection controls on demand", async () => {
 for (const kind of ["composer", "panel"]) {
  const rows = ["api", "docs"].map(name => {
   const next = { step: "catch-up", by: "wtc", approve: "agent", command: ["wtc", "catch-up"], key: `${name}:catchup:h1`, reason: "Behind main; merges cleanly" };
   return repo(name, { behind: 3, next, choices: { recommended: next.key, actions: [{ ...next, available: true }] } });
  });
  const { host, view } = await mount(kind, collection(rows));
  let release;
  try {
   assert.equal([...host.all()].some(n => n.type === "checkbox" || n.tagName === "SELECT"), false);
   assert.equal(buttons(host).includes("Select suggested"), false);
   assert.equal(buttons(host).includes("Run selected"), false);
   assert.equal([...host.all()].filter(n => n.className === "wtc-next-step").length, 2);
   nextResult = () => new Promise(resolve => { release = resolve; }); calls.length = 0;
   await clickText(host, "Catch up 2 repos →");
   assert.match(readable(host), /Catching up…/); assert.match(readable(host), /Queued/);
   assert.equal(calls.filter(c => c.actionId === "next").length, 1);
   await clickText(host, "Cancel queued");
   release({ ok: true, result: { performed: true, repo: rows[0], code: 0 } });
   for (let i = 0; i < 6; i++) await settle();
   assert.equal(calls.filter(c => c.actionId === "next").length, 1);
   assert.equal(buttons(host).some(b => /^Confirm/.test(b)), false);
   assert.match(readable(host), /Cancelled|Stopped/);
  } finally { view.dispose(); nextResult = undefined; }
 }
});

test("compact mixed recommendations preserve publication preview and exact captured targets", async () => {
 for (const kind of ["composer", "panel"]) {
  const api = withChoices("api");
  const step = { step: "push", by: "wtc", approve: "person", gateway: "github_publish", key: "docs:push:h1", reason: "Push exact commits" };
  const docs = repo("docs", { next: step, choices: { recommended: step.key, actions: [{ ...step, available: true }] } });
  const key = `agent:main:compact:${++sessions}`;
  const { host, view } = await mount(kind, collection([api, docs]), undefined, key);
  try {
   calls.length = 0;
   await clickText(host, "Do next (2) →");
   assert.ok(buttons(host).includes("Confirm 2 actions"));
   assert.equal(calls.some(c => c.actionId === "next" || c.method === "sessions.send" || c.method === "wtc.github.publish"), false);
   collections.set(key, collection([api, docs, withChoices("extra")]));
   await [...host.all()].find(n => n.tagName === "BUTTON" && (n.title === "Refresh" || /\. Refresh$/.test(n.title))).onclick({ preventDefault() {}, stopPropagation() {} });
   assert.ok(buttons(host).includes("Confirm 2 actions"));
   await clickText(host, "Back");
   await clickText(host, "Exit selection");
   assert.ok(buttons(host).includes("Run chosen (2) →"), "closing the chooser retains the captured selection and excludes new repositories");
  } finally { view.dispose(); }
 }
});


test("repository folding has its own breakpoint on both surfaces", async () => {
 const observers = [];
 globalThis.ResizeObserver = class { constructor(fn) { this.fn = fn; observers.push(this); } observe() {} disconnect() {} };
 try {
  for (const kind of ["composer", "panel"]) {
   const start = observers.length;
   const { host, view } = await mount(kind, busy);
   try {
    for (const width of [560, 660, 360]) {
     for (const o of observers.slice(start)) o.fn([{ contentRect: { width } }]);
     const rows = tables(host), repos = rows[0], services = rows[1];
     assert.deepEqual(repos[0], width < 480 ? ["Repository", "Next"] : ["Repository", "Branch", "Changes", "Pull request", "Next"]);
     assert.equal(services[0].includes("Repo"), width >= 520, `${kind}/${width}: service layout follows its own breakpoint`);
    }
   } finally { view.dispose(); }
  }
 } finally { delete globalThis.ResizeObserver; }
});

test("layout observations before the first collection response do not throw on either surface", async () => {
 const observers = [], pending = [];
 globalThis.ResizeObserver = class { constructor(fn) { this.fn = fn; observers.push(this); } observe() {} disconnect() {} };
 controlledCollection = () => new Promise(resolve => pending.push(resolve));
 try {
  for (const kind of ["composer", "panel"]) {
   const start = observers.length;
   const { host, view } = await mount(kind, busy);
   try {
    assert.ok(observers.length > start, `${kind}: observes its width`);
    assert.equal(pending.length, 1, `${kind}: the first collection read is still outstanding`);
    // Collection data is still null here.
    for (const width of [360, 660]) for (const o of observers.slice(start)) assert.doesNotThrow(() => o.fn([{ contentRect: { width } }]), `${kind}/${width}: observation before data`);
    pending.splice(0).forEach(resolve => resolve({ ok: true, result: busy }));
    await settle();
    // Populated data keeps the usual service layout at each width.
    for (const width of [560, 360, 660]) {
     for (const o of observers.slice(start)) o.fn([{ contentRect: { width } }]);
     const services = tables(host)[1];
     assert.equal(services[0].includes("Repo"), width >= 520, `${kind}/${width}: service layout after data arrives`);
    }
   } finally { pending.splice(0).forEach(resolve => resolve({ ok: true, result: busy })); view.dispose(); }
  }
 } finally { controlledCollection = undefined; delete globalThis.ResizeObserver; }
});

test("running compact batch controls show disabled state while cancellation stays available", async () => {
 for (const kind of ["composer", "panel"]) {
  const api = withChoices("api");
  const local = ["docs", "tools"].map(name => {
   const next = { step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], key: `${name}:catchup:h1`, reason: "Behind main" };
   return repo(name, { next, choices: { recommended: next.key, actions: [{ ...next, available: true }] } });
  });
  const { host, view } = await mount(kind, collection([api, ...local]));
  let release;
  try {
   nextResult = { ok: true, result: { performed: false, repo: api } };
   await clickText(host, "Fix checks");
   await chooseSteps(host); await clickText(host, "Select suggested"); await clickText(host, "Exit selection");
   nextResult = () => new Promise(resolve => { release = resolve; });
   await clickText(host, "Run chosen (2) →");
   const button = text => [...host.all()].find(n => n.tagName === "BUTTON" && (n.textContent === text || text === "Allow retry" && n.title === "Check the conversation before retrying unchanged work" || text === "Cancel queued" && n.title === "Stop queued dispatches; active work continues"));
   assert.equal([...host.all()].find(n => n.tagName === "BUTTON" && /0\/2$/.test(n.textContent)).disabled, true);
   assert.equal(button("Allow retry"), undefined, "retry is hidden while a batch is running");
   assert.equal(button("Cancel queued").disabled, false);
   await clickText(host, "Cancel queued"); release({ ok: true, result: { performed: true, repo: local[0], code: 0 } });
   for (let i = 0; i < 6; i++) await settle();
  } finally { view.dispose(); nextResult = undefined; }
 }
});

test("collapsed card exposes the top action without expanding for local work", async () => {
 const rows = ["api", "docs"].map(name => {
  const next = { step: "catch-up", by: "taba", command: ["taba", "catch-up"], key: `${name}:catchup:h1`, reason: "Behind main" };
  return repo(name, { next, choices: { recommended: next.key, actions: [{ ...next, available: true }] } });
 });
 const { host, view } = await mount("composer", collection(rows));
 let release;
 try {
  const card = [...host.all()].find(n => n.className === "wtc-collection-card");
  card.open = false; for (const fn of card.listeners.toggle) fn();
  const summary = card.children.find(n => n.tagName === "SUMMARY");
  assert.equal([...summary.all()].filter(n => n.className === "wtc-action-toolbar").length, 1);
  assert.equal([...host.all()].filter(n => n.className === "wtc-action-toolbar").length, 1, "the controls are not repeated below the table");
  nextResult = () => new Promise(resolve => { release = resolve; }); calls.length = 0;
  await clickText(summary, "Catch up 2");
  assert.equal(card.open, false, "local execution keeps the one-line card collapsed");
  assert.equal(calls.filter(c => c.actionId === "next").length, 1);
  controlledCollection = () => ({ ok:false, error:"Synthetic batch refresh failure" });
  await [...summary.all()].find(n => n.className === "wtc-refresh-control").onclick({ preventDefault() {}, stopPropagation() {} });
  assert.equal(titled(host, "More collection actions"), undefined, "batch cancellation occupies the menu slot");
  titled(host, "Open Activity in the taba Collection panel").click();
  assert.equal(openedPanels.at(-1)[1].focus, "activity", "Activity stays reachable during a batch diagnostic");
  controlledCollection = undefined;
  await clickText(summary, "Cancel queued");
  release({ ok: true, result: { performed: true, repo: rows[0], code: 0 } });
  for (let i = 0; i < 6; i++) await settle();
  assert.equal(card.open, false);
  await clickText(summary, "Choose steps…");
  assert.equal(card.open, true, "opening the chooser reveals its controls");
 } finally { controlledCollection = undefined; view.dispose(); nextResult = undefined; }
});

test("collapsed PR update uses the existing personal preparation and confirmation", async () => {
 const next = { step: "push", by: "wtc", approve: "person", gateway: "github_publish", key: "api:push:h1", reason: "Send local commits to the PR" };
 const r = repo("api", { ahead: 1, unpublished: 1, pullRequest: { number: 7, state: "open", url: "https://github.com/octo/api/pull/7" }, next, choices: { recommended: next.key, actions: [{ ...next, available: true }] } });
 personal = { state: "connected", account: { login: "demo" }, generation: "g1" };
 const { host, view } = await mount("composer", collection([r]));
 try {
  const card = [...host.all()].find(n => n.className === "wtc-collection-card"); card.open = false;
  for (const fn of card.listeners.toggle) fn();
  const toolbar = () => [...card.all()].find(n => n.className === "wtc-action-toolbar");
  nextResult = { ok: true, result: { performed: false, repo: r } }; calls.length = 0;
  await clickText(toolbar(), "Update PR");
  assert.equal(card.open, false, "publication keeps the collapsed bar in place");
  assert.ok([...host.all()].some(n => n.className === "wtc-publication-confirmations"), "the separate personal preview is visible above the collapsed bar");
  assert.equal(calls.filter(c => c.method === "wtc.github.publish").length, 1);
  assert.equal(calls.filter(c => c.method === "wtc.github.confirm").length, 0);
  await clickText(host, "Confirm push");
  assert.equal(calls.filter(c => c.method === "wtc.github.confirm").length, 1);
  assert.equal(card.open, false, "confirmed publication also preserves the collapsed bar");
 } finally { view.dispose(); nextResult = undefined; personal = null; }
});

test("a collapsed legacy snapshot exposes publication without clipping it into summary facts", async () => {
 personal = { state: "connected", account: { login: "demo" }, generation: "g1" };
 const { host, view } = await mount("composer", collection([repo("api", { ahead: 2, unpublished: 2 })]));
 try {
  const card = [...host.all()].find(n => n.className === "wtc-collection-card"); card.open = false;
  for (const fn of card.listeners.toggle) fn();
  const toolbar = [...card.all()].find(n => n.className === "wtc-action-toolbar");
  calls.length = 0;
  await clickText(toolbar, "Push");
  assert.equal(card.open, false);
  assert.equal(calls.filter(c => c.method === "wtc.github.publish").length, 1);
  assert.equal(calls.filter(c => c.method === "wtc.github.confirm").length, 0);
  assert.ok([...host.all()].some(n => n.className === "wtc-publication-confirmations"));
  await clickText(host, "Confirm push");
  assert.equal(calls.filter(c => c.method === "wtc.github.confirm").length, 1);
  assert.equal(card.open, false);
 } finally { view.dispose(); personal = null; }
});


test("PR hints distinguish current, other active and completed PRs and open sidebar history", async () => {
 const pr = (number, state) => ({ number, state, title: `Change ${number}`, url: `https://github.com/octo/api/pull/${number}` });
 const current = pr(7, "open");
 const r = repo("api", { pullRequest: current, pullRequests: [current, pr(8, "open"), pr(2, "merged"), pr(2, "merged"), pr(3, "closed"), pr(4, "merged")] });
 const { host, view } = await mount("composer", collection([r]));
 try {
  assert.equal(tables(host).length, 1, "no second PR list occupies the conversation");
  assert.equal(tables(host)[0][1][3], "#74 other PRs");
  const active = [...host.all()].find(n => n.tagName === "A" && n.textContent === "#8");
  assert.equal(active, undefined, "the fixed row summarizes additional PRs rather than growing another inline list");
  const before = openedPanels.length;
  const history = [...host.all()].find(n => n.tagName === "BUTTON" && n.textContent === "4 other PRs" && /1 open, 3 archived/.test(n.title));
  assert.ok(history, "the summary names open and archived counts accessibly");
  history.onclick({ preventDefault() {}, stopPropagation() {} });
  assert.equal(openedPanels.length, before + 1);
  assert.equal(openedPanels.at(-1)[0], "collection");
  assert.equal(openedPanels.at(-1)[1].focus, "pull-requests");
  const { host: panel, view: sidebar, context } = await mount("panel", collection([r]));
  try {
   assert.notEqual([...panel.all()].find(n => n.className === "wtc-pr-history").scrolled, true);
   sidebar.update({ ...context, props: { ...context.props, focus: "pull-requests" } });
   assert.equal([...panel.all()].find(n => n.className === "wtc-pr-history").scrolled, true);
   assert.equal(tables(panel)[1].length, 6, "sidebar retains all five distinct PRs");
   assert.equal([...panel.all()].find(n => n.tagName === "A" && n.textContent === "#8").href, "https://github.com/octo/api/pull/8");
  } finally { sidebar.dispose(); }
 } finally { view.dispose(); }
});


test("a fetched catch-up conflict hands only the fresh resolution step to its named skill", async () => {
 // taba-catch-up is what next reports now; wtc-catch-up comes from collections
 // pinned before the rename. Both go to the skill the plugin installs.
 const cases = ["taba-catch-up", "wtc-catch-up"].flatMap(skillName => ["composer", "panel"].map(kind => [skillName, kind]));
 for (const [skillName, kind] of cases) {
  const key = `agent:main:conflict:${++sessions}`;
  const next = { step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], key: "api:catchup:h1", reason: "Merges cleanly" };
  const r = repo("api", { next, choices: { recommended: next.key, actions: [{ ...next, available: true }] } });
  const merge = { step: "merge", by: "agent", skill: skillName, key: "api:merge:h2", reason: "Merge conflicts in README.md" };
  const fresh = repo("api", { next: merge, choices: { recommended: merge.key, actions: [{ ...merge, available: true }] } });
  const snapshot = (repos) => ({ ...collection(repos), collection: { ...collection(repos).collection, sessionKey: key } });
  const { host, view } = await mount(kind, snapshot([r]), undefined, key);
  try {
   await chooseSteps(host); await clickText(host, "Select suggested"); calls.length = 0;
   nextResult = ({ payload }) => {
    if (payload.key === next.key) {
     collections.set(key, snapshot([fresh]));
     return { ok: true, result: { performed: true, repo: r, code: 1, message: "merging origin/main conflicts in: README.md. The merge was aborted" } };
    }
    return { ok: true, result: { performed: false, repo: fresh } };
   };
   await clickText(host, "Run selected (1)");
   const sends = calls.filter(c => c.method === "sessions.send");
   assert.equal(sends.length, 1); assert.match(sends[0].message, /^\/skill taba-catch-up api: Merge conflicts/);
   assert.doesNotMatch(sends[0].message, /Carry out only these selected single steps|Merges cleanly/);
   assert.equal(calls.filter(c => c.actionId === "next")[0].payload.key, next.key);
   assert.equal(calls.filter(c => c.actionId === "next")[1].payload.key, merge.key);
  } finally { view.dispose(); nextResult = undefined; }
 }
});


test("batch completion stays compact and its shared sidebar log retains the details", async () => {
 const key = `agent:main:activity:${++sessions}`;
 const rows = ["api", "docs"].map(name => {
  const next = { step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], key: `${name}:catchup:h1`, reason: "Behind main" };
  return repo(name, { next, choices: { recommended: next.key, actions: [{ ...next, available: true }] } });
 });
 const { host, view } = await mount("composer", collection(rows), undefined, key);
 const releases = [];
 try {
  nextResult = () => new Promise(resolve => releases.push(resolve));
  await chooseSteps(host); await clickText(host, "Select suggested"); await clickText(host, "Run selected (2)");
  releases[0]({ ok: true, result: { performed: true, repo: rows[0], code: 0 } });
  for(let i=0;i<6;i++) await settle();
  assert.equal(releases.length, 2);
  assert.match(readable(host), /✓ Caught up/); assert.match(readable(host), /Catching up…/);
  assert.doesNotMatch(readable(host), /Working…Completed/);
  const fresh = collection([repo("api", { branch: null }), repo("docs", { branch: null })]);
  collections.set(key, fresh);
  releases[1]({ ok: true, result: { performed: true, repo: rows[1], code: 0 } });
  for(let i=0;i<6;i++) await settle();
  assert.ok(buttons(host).includes("✓ Caught up 2"));
  assert.equal(buttons(host).some(text => /^Results/.test(text) || text === "Done choosing"), false);
  assert.doesNotMatch(host.textContent, /api: Completed|docs: Completed/, "full details stay out of the visible card body");
  await clickText(host, "✓ Caught up 2");
  assert.equal(openedPanels.at(-1)[1].focus, "activity");
  const sidebar = await mount("panel", fresh, undefined, key, { focus: "activity" });
  try {
   const log = [...sidebar.host.all()].find(n => n.className === "wtc-activity-log");
   assert.ok(log?.scrolled); assert.match(log.textContent, /api · Catch up/); assert.match(log.textContent, /docs · Catch up/);
   assert.equal((log.textContent.match(/Completed/g) ?? []).length, 2);
   const services = [...sidebar.host.all()].find(n => n.tagName === "H3" && n.textContent === "Services").parentNode.parentNode;
   assert.ok(log.parentNode.children.indexOf(services) < log.parentNode.children.indexOf(log), "services precede the action log");
  } finally { sidebar.view.dispose(); }
  const unrelated = await mount("panel", collection([repo("other")]));
  try { assert.equal([...unrelated.host.all()].some(n => n.className === "wtc-activity-log"), false); }
  finally { unrelated.view.dispose(); }
 } finally { view.dispose(); nextResult = undefined; }
});


test("a fetched conflict never hands off a changed or unreadable resolution step", async () => {
 for (const failure of ["changed", "unreadable"]) {
  const key = `agent:main:conflict-refusal:${++sessions}`;
  const next = { step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], key: "api:catchup:h1", reason: "Merges cleanly" };
  const r = repo("api", { next, choices: { recommended: next.key, actions: [{ ...next, available: true }] } });
  const { host, view } = await mount("composer", collection([r]), undefined, key);
  try {
   await chooseSteps(host); await clickText(host, "Select suggested"); calls.length = 0;
   nextResult = () => {
    collections.set(key, failure === "unreadable" ? new Error("Collection unavailable") : collection([repo("api")]));
    return { ok: true, result: { performed: true, repo: r, code: 1, message: "merging origin/main conflicts in: README.md. The merge was aborted" } };
   };
   await clickText(host, "Run selected (1)");
   assert.equal(calls.filter(c => c.method === "sessions.send").length, 0);
   await chooseSteps(host);
   if(failure === "unreadable") {
    assert.match(readable(host),/Refresh failed: Collection unavailable/);
    const details=await mount("panel",collections.get(key),undefined,key,{focus:"activity"});
    try{assert.match(readable(details.host),/Cannot recheck conflict resolution: Collection unavailable/);assert.ok(buttons(details.host).includes("Ask agent for help"));}finally{details.view.dispose();}
   } else assert.match(readable(host),/Catch-up stopped; its current resolution step changed/);
  } finally { view.dispose(); nextResult = undefined; }
 }
});


test("a finished mixed batch restores PR navigation instead of claiming it is running", async () => {
 for (const kind of ["composer", "panel"]) {
  const catchup = { step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], key: "api:catchup:h1", reason: "Behind main" };
  const navigate = { step: "merge-pr", by: "person", approve: "person", key: "web:merge:h1", reason: "Review merge requirements" };
  const rows = [["api", catchup], ["web", navigate]].map(([name, next]) => repo(name, { next, choices: { recommended: next.key, actions: [{ ...next, available: true }] }, ...(name === "web" ? { pullRequest: { number: 7, state: "open", url: "https://github.com/octo/web/pull/7" } } : {}) }));
  const { host, view } = await mount(kind, collection(rows));
  try {
   nextResult = ({ payload }) => {
    const r = rows.find(r => r.sessionKey === payload.ownerSessionKey);
    return { ok: true, result: { performed: r === rows[0], repo: r, code: 0 } };
   };
   calls.length = 0;
   await clickText(host, "Do next (2) →");
   await clickText(host, "Confirm 2 actions");
   assert.equal(calls.filter(c => c.actionId === "next").length, 2, "the test must dispatch the batch rather than stop at its preview");
   const action = [...host.all()].find(n => n.className === "wtc-next-step" && [...n.all()].some(a => a.tagName === "A" && a.href === rows[1].pullRequest.url));
   assert.ok(action, "the repository retains its PR navigation action");
   assert.match(action.textContent, /Open pull request/);
   assert.doesNotMatch(readable(host), /Running…|Catching up…/);
   assert.equal(calls.filter(c => c.method === "sessions.send").length, 0);
  } finally { view.dispose(); nextResult = undefined; }
 }
});


test("baseline labels agree while hover text identifies actual branch versus detached HEAD", async () => {
 const { host, view } = await mount("composer", collection([
  repo("untouched", { branch: "openclaw/task", ahead: 0 }), repo("detached", { branch: null }), repo("working", { branch: "main", dirty: 1 }),
 ]));
 try {
  assert.deepEqual(tables(host)[0].slice(1).map(r => r[1]), ["at main", "at main", "main"]);
  assert.ok([...host.all()].some(n => n.title === "Checked out on branch openclaw/task; no task commits ahead of main"));
  assert.ok([...host.all()].some(n => n.title === "Detached HEAD at main; no branch is checked out"));
 } finally { view.dispose(); }
});

test("repository names retain full text and hover disclosure over the whole identity", async () => {
 for (const kind of ["composer", "panel"]) {
  const name = "component-library-with-a-long-name";
  const path = `/demo/collections/task/${name}`;
  const { host, view } = await mount(kind, collection([repo(name, { path })]));
  try {
   const label = [...host.all()].find(n => n.className === "wtc-repo-label");
   assert.equal(label.textContent, name);
   assert.equal(label.title, `octo/${name}\n${path}`);
   assert.equal(label.parentNode.title, label.title, "the icon and clipped label share the full-name hint");
   assert.equal(label.href, `https://github.com/octo/${name}`);
  } finally { view.dispose(); }
 }
});


test("publication discards a pre-action refresh and stays busy until a fresh status returns", async () => {
  const r = repo("api", { unpublished: 1 });
  personal = { state: "connected", account: { login: "demo" }, generation: "g1" };
  const { host, view, context } = await mount("composer", collection([r]));
  let oldResponse, freshResponse;
  try {
    await [...host.all()].find(n => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    const confirm = [...host.all()].find(n => n.tagName === "BUTTON" && n.textContent === "Confirm push");
    assert.ok(confirm);
    let reads = 0;
    controlledCollection = () => new Promise(resolve => { if (++reads === 1) oldResponse = resolve; else freshResponse = resolve; });
    [...host.all()].find(n => n.tagName === "BUTTON" && /Updated .*Refresh/.test(n.title)).onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    const publication = confirm.onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    assert.equal(reads, 1, "the post-publication refresh waits for the existing request");
    oldResponse({ ok: true, result: collection([repo("api", { unpublished: 1, branch: "stale-response" })]) });
    for (let i = 0; i < 4; i++) await settle();
    assert.equal(reads, 2, "a fresh request follows the invalidated one");
    assert.doesNotMatch(readable(host), /stale-response/, "the pre-action response was never applied");
    const counts = [...host.all()].filter(n => n.tagName === "BUTTON" && n.textContent === "↑ 1");
    assert.ok(counts.length, "the captured count remains visible during the fresh-status check");
    assert.ok(counts.every(n=>n.disabled), "retaining a count must not offer another publication");
    const fresh = collection([repo("api", { unpublished: 0, branch: "after-push", pullRequest: { number: 7, state: "open", url: "https://github.com/octo/api/pull/7" } })]);
    collections.set(context.props.sessionKey, fresh);
    freshResponse({ ok: true, result: fresh });
    await publication;
    assert.match(readable(host), /after-push/);
    assert.equal([...host.all()].some(n => n.tagName === "BUTTON" && n.textContent === "↑ 1"), false);
  } finally { controlledCollection = undefined; oldResponse?.({ ok: true, result: collection([r]) }); freshResponse?.({ ok: true, result: collection([r]) }); view.dispose(); personal = null; }
});

for (const kind of ["composer", "panel"]) test(`${kind}: repeated preparation targets never publish and Cancel invalidates their confirmation`, async () => {
  personal = { state: "connected", account: { login: "demo" }, generation: "g1" };
  const { host, view } = await mount(kind, collection([repo("api", { unpublished: 1 })]));
  try {
    calls.length = 0;
    await [...host.all()].find(n => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    const confirm = [...host.all()].find(n => n.tagName === "BUTTON" && n.textContent === "Confirm push");
    const review = [...host.all()].find(n => n.tagName === "BUTTON" && /prepared publication before confirming/.test(n.title));
    assert.ok(confirm); assert.ok(review);
    await review.onclick({ preventDefault() {}, stopPropagation() {} });
    await review.onclick({ preventDefault() {}, stopPropagation() {} });
    assert.equal(calls.filter(c => c.method === "wtc.github.confirm").length, 0);
    assert.match(readable(host), /@demo/);
    await [...host.all()].find(n => n.tagName === "BUTTON" && /^Cancel preparation/.test(n.title)).onclick();
    assert.equal([...host.all()].some(n => n.tagName === "BUTTON" && n.textContent === "Confirm push"), false);
    await confirm.onclick();
    assert.equal(calls.filter(c => c.method === "wtc.github.confirm").length, 0, "a stale confirmation cannot execute after cancellation");
    await [...host.all()].find(n => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    await confirm.onclick();
    assert.equal(calls.filter(c => c.method === "wtc.github.confirm").length, 0, "a stale button cannot confirm a newly prepared request");
  } finally { view.dispose(); personal = null; }
});

for (const kind of ["composer", "panel"]) test(`${kind}: old confirmation cannot publish after navigation to another conversation`, async () => {
 personal={state:"connected",account:{login:"demo"},generation:"g1"};
 const {host,view}=await mount(kind,collection([repo("api",{unpublished:1})]));
 try{
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^1 commit to push/.test(n.title)).onclick();
  const confirm=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Confirm push");assert.ok(confirm);
  const nextKey=`agent:main:other:${++sessions}`;collections.set(nextKey,collection([repo("other")]));
  view.update({props:{sessionKey:nextKey,agentId:"main"},host:{request:hostRequest,ui:{openPanel(){}}},signal:new AbortController().signal,presented:true,mountDefault:()=>()=>{}});
  await settle();calls.length=0;await confirm.onclick();
  assert.equal(calls.filter(c=>c.method==="wtc.github.confirm").length,0);
 }finally{view.dispose();personal=null;}
});

test("settled header feedback yields to the next action while its result remains in history", async t => {
  const next = { step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], key: "api:catchup:h1", reason: "Behind main" };
  const { host, view } = await mount("composer", collection([repo("api", { behind: 2, next, choices: { recommended: next.key, actions: [{ ...next, available: true }] } })]));
  try {
    t.mock.timers.enable({ apis: ["setTimeout"] });
    await [...host.all()].find(n => n.tagName === "BUTTON" && /Updated .*Refresh/.test(n.title)).onclick({ preventDefault() {}, stopPropagation() {} });
    assert.ok([...host.all()].some(n => n.className?.includes("wtc-header-feedback") && n.textContent === "Refreshed · no changes"));
    t.mock.timers.tick(8001);
    assert.equal([...host.all()].some(n => n.className?.includes("wtc-header-feedback")), false);
    assert.ok([...host.all()].some(n => n.tagName === "BUTTON" && n.textContent === "Catch up" && n.title.includes("api:")), "the primary next action returns");
    t.mock.timers.reset();
    const panel = await mount("panel", collection([repo("api")]), undefined, contexts.get(host).props.sessionKey);
    try { assert.match(readable(panel.host), /Collection status refreshed/); } finally { panel.view.dispose(); }
  } finally { t.mock.timers.reset(); view.dispose(); }
});


test("panel: failed repository addition remains visible before a collection exists", async () => {
  const { host, view } = await mount("panel", collection([]));
  try {
    const input = [...host.all()].find(n => n.tagName === "INPUT" && n.placeholder === "Find or add a repository");
    input.value = "https://github.com/example/demo";
    input.onkeydown({ key: "Enter", preventDefault() {} });
    await settle();
    failing.add("projects.add");
    await [...host.all()].find(n => n.tagName === "BUTTON" && n.textContent === "Add").onclick();
    const alert = [...host.all()].find(n => n.attributes?.role === "alert" || n.role === "alert");
    assert.ok(alert, "failed addition exposes an alert in the empty panel");
    assert.match(alert.textContent, /projects.add failed/);
  } finally { failing.delete("projects.add"); view.dispose(); }
});

test("composer: repository-session service results appear in the owning collection history", async () => {
  const collectionKey = `agent:main:collection:${++sessions}`;
  const data = { ...collection([repo("api")], [{ group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "absent" }]), collection: { sessionKey: collectionKey, label: "Demo" } };
  const { host, view, context } = await mount("composer", data);
  try {
    calls.length = 0;
    await titled(host, "preview: absent. Start it").onclick({ preventDefault() {}, stopPropagation() {} });
    const rpc = calls.find(c => c.actionId === "svc");
    assert.equal(rpc.sessionKey, context.props.sessionKey, "service dispatch retains its original conversation");
    const panel = await mount("panel", data, undefined, collectionKey);
    try {
      const log = [...panel.host.all()].find(n => n.className === "wtc-activity-log");
      assert.ok(log); assert.match(log.textContent, /api\/web/); assert.match(log.textContent, /Start/);
    } finally { panel.view.dispose(); }
  } finally { view.dispose(); }
});

test("a preparation returned after navigation is cancelled in its original history", async () => {
  personal = { state: "connected", account: { login: "demo" }, generation: "g1" };
  const previous = githubPublishResult;
  let finish;
  githubPublishResult = new Promise(resolve => { finish = resolve; });
  const data = collection([repo("api", { unpublished: 1 })]);
  const { host, view, context } = await mount("composer", data);
  try {
    const pending = [...host.all()].find(n => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    await settle();
    const nextKey = `agent:main:other:${++sessions}`;
    collections.set(nextKey, collection([repo("other")]));
    view.update({ ...context, props: { sessionKey: nextKey, agentId: "main" } });
    finish({ status: "needs_confirmation", requestId: "delayed" });
    await pending;
    const panel = await mount("panel", data, undefined, context.props.sessionKey);
    try {
      assert.match(readable(panel.host), /Cancelled/);
      assert.match(readable(panel.host), /nothing was pushed/);
    } finally { panel.view.dispose(); }
  } finally { finish?.({ status: "needs_confirmation", requestId: "delayed" }); view.dispose(); personal = null; githubPublishResult = previous; }
});

test("a failed push offers Retry only for a matching next action", async () => {
  const step = { step: "push", by: "wtc", approve: "person", gateway: "github_publish", key: "api:push:h1", reason: "Send local commits" };
  const r = repo("api", { unpublished: 1, next: step, choices: { actions: [{ ...step, available: true }] } });
  personal = { state: "connected", account: { login: "demo" }, generation: "g1" };
  const { host, view, context } = await mount("composer", collection([r]));
  try {
    failing.add("wtc.github.publish");
    await [...host.all()].find(n => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    assert.ok([...host.all()].some(n => n.tagName === "BUTTON" && n.textContent === "Retry"));
    assert.ok([...host.all()].some(n => n.tagName === "BUTTON" && n.textContent === "⚠"));
    const next = { step: "catch-up", by: "wtc", command: ["wtc", "catch-up"], key: "api:catchup:h2", reason: "Behind main" };
    collections.set(context.props.sessionKey, collection([repo("api", { behind: 1, next, choices: { actions: [{ ...next, available: true }] } })]));
    failing.delete("wtc.github.publish");
    await [...host.all()].find(n => n.tagName === "BUTTON" && /Updated .*Refresh/.test(n.title)).onclick({ preventDefault() {}, stopPropagation() {} });
    assert.equal([...host.all()].some(n => n.className === "wtc-next-step" && n.textContent === "Retry"), false);
  } finally { failing.delete("wtc.github.publish"); view.dispose(); personal = null; }
});


test("direct catch-up is labelled Running in the action log until it completes", async () => {
  const previous = catchUpResult;
  let finish;
  catchUpResult = new Promise(resolve => { finish = resolve; });
  const { host, view } = await mount("panel", collection([repo("api", { behind: 2 })]));
  try {
    const pending = [...host.all()].find(n => n.tagName === "BUTTON" && /^2 new on main/.test(n.title)).onclick();
    const log = [...host.all()].find(n => n.className === "wtc-activity-log");
    assert.ok(log); assert.match(log.textContent, /Running/);
    finish({ ok: true, result: { code: 0, json: { summary: "merged" } } });
    await pending;
    assert.match([...host.all()].find(n => n.className === "wtc-activity-log").textContent, /Done/);
  } finally { finish?.(previous); catchUpResult = previous; view.dispose(); }
});


test("temporary controls extend above the composer base and below sidebar services", async () => {
  personal = { state: "connected", account: { login: "demo" }, generation: "g1" };
  for (const kind of ["composer", "panel"]) {
    const { host, view } = await mount(kind, collection([repo("api", { unpublished: 1 })]));
    try {
      await [...host.all()].find(n => n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
      const extra = [...host.all()].find(n => n.className === "wtc-transient-actions");
      const base = [...host.all()].find(n => n.className === "wtc-collection-card");
      assert.ok(extra);assert.match(extra.textContent, /Confirm push/);
      if(kind === "composer") {
        assert.ok(host.children.indexOf(extra) < host.children.indexOf(base));
        assert.ok([...base.all()].some(n => n.className === "wtc-repositories"));
        assert.equal([...base.all()].some(n => n.textContent === "Confirm push"), false);
      } else {
        const services = [...host.all()].find(n => n.className === "wtc-base-services");
        const extraIndex = extra.parentNode.children.indexOf(extra), serviceIndex = extra.parentNode.children.indexOf(services);
        assert.ok(extraIndex >= 0 && serviceIndex >= 0);
        assert.ok(extraIndex > serviceIndex);
      }
    } finally {view.dispose();}
  }
  personal = null;
});

test("bulk changes control stays disabled and unused push/catch-up columns are absent", async () => {
  for(const kind of ["composer", "panel"]) {
    const {host, view}=await mount(kind, collection([repo("api")]));
    try {
      const bulk=[...host.all()].find(n=>n.className === "wtc-bulk-actions");assert.ok(bulk);
      const controls=[...bulk.all()].filter(n=>n.tagName === "BUTTON");assert.equal(controls.length,1);assert.ok(controls.every(n=>n.disabled));
    } finally {view.dispose();}
  }
});


test("sidebar Review push explicitly reveals the temporary section without automatic scrolling", async () => {
  personal = { state: "connected", account: { login: "demo" }, generation: "g1" };
  const previous = Node.prototype.scrollIntoView;
  const scrolled=[]; Node.prototype.scrollIntoView=function(options){scrolled.push({node:this,options});};
  const step={step:"push",by:"wtc",approve:"person",gateway:"github_publish",key:"api:push:h1",reason:"Push local commits"};
  const {host,view}=await mount("panel",collection([repo("api",{unpublished:1,next:step,choices:{actions:[{...step,available:true}]}})]));
  try {
    await [...host.all()].find(n=>n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    assert.equal(scrolled.length,0,"preparing does not move the fixed base out of view");
    await [...host.all()].find(n=>n.tagName === "BUTTON" && n.textContent === "Review push").onclick();
    assert.equal(scrolled.length,1);
    assert.equal(scrolled[0].node.className,"wtc-transient-actions");
    assert.equal(scrolled[0].options.block,"nearest");
    scrolled.length=0;
    await [...host.all()].find(n=>n.tagName === "BUTTON" && n.ariaLabel === "Choose steps…").onclick();
    assert.equal(scrolled.length,1,"explicit selection also reveals its controls");
    assert.equal(scrolled[0].node.className,"wtc-transient-actions");
  } finally {view.dispose();personal=null;if(previous)Node.prototype.scrollIntoView=previous;else delete Node.prototype.scrollIntoView;}
});

test("a settled single-repository push resolves the fixed header slot", async () => {
  personal={state:"connected",account:{login:"demo"},generation:"g1"};
  const {host,view,context}=await mount("composer",collection([repo("api",{unpublished:1})]));
  try {
    await [...host.all()].find(n=>n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    collections.set(context.props.sessionKey,collection([repo("api",{unpublished:0,pullRequest:{number:7,state:"open",url:"https://github.com/octo/api/pull/7"}})]));
    await [...host.all()].find(n=>n.tagName === "BUTTON" && n.textContent === "Confirm push").onclick();
    const slot=[...host.all()].find(n=>n.className?.startsWith("wtc-toolbar-primary"));
    assert.match(slot.textContent,/Pushed/);
    assert.doesNotMatch(readable(host),/Publishing…/);
  } finally {view.dispose();personal=null;}
});


test("a tracked push has one shared log row through confirmation, publication and completion", async () => {
  personal={state:"connected",account:{login:"demo"},generation:"g1"};
  const data=collection([repo("api",{unpublished:1})]);
  const first=await mount("composer",data),second=await mount("panel",data,undefined,first.context.props.sessionKey);
  let finish;
  const observerPush=[...second.host.all()].find(n=>n.tagName === "BUTTON" && /^1 commit to push/.test(n.title));
  try {
    await [...first.host.all()].find(n=>n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    const rows=()=>[...second.host.all()].filter(n=>n.className === "wtc-activity-item");
    assert.equal(rows().length,1);
    githubConfirmResult=new Promise(resolve=>{finish=resolve;});
    const pending=[...first.host.all()].find(n=>n.tagName === "BUTTON" && n.textContent === "Confirm push").onclick();
    await settle();
    assert.equal(rows().length,1,"publishing must not add a generic Latest action duplicate");
    assert.doesNotMatch(rows()[0].textContent,/Latest action/);
    assert.match(rows()[0].textContent,/Running/);
    assert.equal([...second.host.all()].filter(n=>n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).length,0,"observer arrow must show working while publishing");
    assert.ok([...second.host.all()].find(n=>n.tagName === "BUTTON" && /^Push all/.test(n.title)).disabled,"observer bulk push must be disabled");
    const prepares=calls.filter(c=>c.method === "wtc.github.publish").length;
    await observerPush.onclick();
    assert.equal(calls.filter(c=>c.method === "wtc.github.publish").length,prepares,"captured observer control cannot prepare another push");
    finish({status:"published",url:"https://github.com/octo/api/pull/7"});await pending;
    assert.equal(rows().length,1);assert.match(rows()[0].textContent,/Done/);
    assert.equal([...second.host.all()].find(n=>n.tagName === "BUTTON" && /^Push all/.test(n.title)).disabled,false,"observer reservation releases after refresh");
  } finally {finish?.({status:"published",url:"https://github.com/octo/api/pull/7"});githubConfirmResult=undefined;personal=null;first.view.dispose();second.view.dispose();}
});

test("an unreadable pending confirmation never reports a successful push", async () => {
  personal={state:"connected",account:{login:"demo"},generation:"g1"};
  failing.add("sessions.github.status");
  const {host,view}=await mount("panel",collection([repo("api",{unpublished:1})]));
  try {
    calls.length=0;
    await [...host.all()].find(n=>n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    const log=[...host.all()].find(n=>n.className === "wtc-activity-log");
    assert.ok(log);assert.match(log.textContent,/Needs attention/);
    assert.doesNotMatch(log.textContent,/Done|Pushed/);
    assert.match(log.textContent,/gateway waits for a confirmation/);
    assert.equal(calls.filter(c=>c.method === "wtc.github.confirm").length,0);
  } finally {failing.delete("sessions.github.status");personal=null;view.dispose();}
});

test("publication headers distinguish preparation from a personally confirmed push", async () => {
  const previous=githubPublishResult;
  personal={state:"connected",account:{login:"demo"},generation:"g1"};
  let releasePreparation,releasePublication,preparation,publication;
  githubPublishResult=()=>new Promise(resolve=>{releasePreparation=resolve;});
  const data=collection([repo("api",{unpublished:1})]);
  const first=await mount("composer",data),second=await mount("panel",data,undefined,first.context.props.sessionKey);
  const header=host=>[...host.all()].find(n=>n.className === "wtc-action-toolbar").textContent;
  try {
    calls.length=0;
    preparation=[...first.host.all()].find(n=>n.tagName === "BUTTON" && /^1 commit to push/.test(n.title)).onclick();
    await settle();
    for(const host of [first.host,second.host]) {assert.match(header(host),/Preparing…/);assert.doesNotMatch(header(host),/Publishing/);}
    assert.equal(calls.filter(c=>c.method === "wtc.github.confirm").length,0);
    releasePreparation({status:"needs_confirmation",requestId:"req-1"});await preparation;
    githubConfirmResult=()=>new Promise(resolve=>{releasePublication=resolve;});
    publication=[...first.host.all()].find(n=>n.tagName === "BUTTON" && n.textContent === "Confirm push").onclick();
    await settle();
    for(const host of [first.host,second.host])assert.match(header(host),/Publishing…/);
    releasePublication({status:"published",url:"https://github.com/octo/api/pull/7"});await publication;
  } finally {
    releasePreparation?.({status:"needs_confirmation",requestId:"req-1"});releasePublication?.({status:"published",url:"https://github.com/octo/api/pull/7"});
    await Promise.allSettled([preparation,publication].filter(Boolean));
    githubPublishResult=previous;githubConfirmResult=undefined;personal=null;first.view.dispose();second.view.dispose();
  }
});

test("a concurrent preparation is not named as the repository currently publishing", async () => {
  const previous=githubPublishResult;personal={state:"connected",account:{login:"demo"},generation:"g1"};
  let releasePreparation,releasePublication,preparation,publication;
  githubPublishResult=params=>params.sessionKey.endsWith(":web")?new Promise(resolve=>{releasePreparation=resolve;}):{status:"needs_confirmation",requestId:"req-1"};
  const {host,view}=await mount("composer",collection([repo("api",{unpublished:1}),repo("web",{unpublished:2})]));
  try {
    await [...host.all()].find(n=>n.tagName === "BUTTON"&&/^1 commit to push/.test(n.title)).onclick();
    githubConfirmResult=()=>new Promise(resolve=>{releasePublication=resolve;});
    publication=[...host.all()].find(n=>n.tagName === "BUTTON"&&n.textContent === "Confirm push").onclick();await settle();
    preparation=[...host.all()].find(n=>n.tagName === "BUTTON"&&/^2 commits to push/.test(n.title)).onclick();await settle();
    const context=[...host.all()].find(n=>n.className === "wtc-header-feedback wtc-action-control");
    assert.ok(context);assert.doesNotMatch(context.textContent,/web/,"the unconfirmed repository must not be paired with the collection's Publishing label");
    assert.match([...host.all()].find(n=>n.className === "wtc-action-toolbar").textContent,/Publishing…/);
  } finally {
    releasePreparation?.({status:"needs_confirmation",requestId:"req-web"});releasePublication?.({status:"published",url:"https://github.com/octo/api/pull/7"});
    await Promise.allSettled([preparation,publication].filter(Boolean));githubPublishResult=previous;githubConfirmResult=undefined;personal=null;view.dispose();
  }
});

test("compact rows omit empty facts and do not reserve a PR lane for catch-up only", async () => {
  const observers=[];
  globalThis.ResizeObserver=class { constructor(fn){this.fn=fn;observers.push(this);} observe(){} disconnect(){} };
  const {host,view}=await mount("panel",collection([repo("api"),repo("web",{behind:3})]));
  try {
    observers.forEach(o=>o.fn([{contentRect:{width:240}}]));
    const identities=[...host.all()].filter(n=>n.className==="wtc-repo-identity");
    assert.equal(identities.length,2);
    assert.equal([...identities[0].parentNode.all()].some(n=>n.className==="wtc-repo-facts"),false);
    const facts=[...identities[1].parentNode.all()].find(n=>n.className==="wtc-repo-facts");
    assert.ok(facts); assert.match(facts.textContent,/↓ 3/);
    assert.equal([...facts.all()].some(n=>n.className==="wtc-repo-pr-slots"),false);
  } finally {view.dispose();delete globalThis.ResizeObserver;}
});

test("an opened action-log result survives an unrelated refresh", async () => {
  const {host,view,context}=await mount("panel",collection([repo("api",{behind:3})]));
  const previous=catchUpResult;
  try {
    catchUpResult={ok:true,result:{code:1,message:"Cannot fetch the remote"}};
    await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^3 new on main/.test(n.title)).onclick();
    const opened=[...host.all()].find(n=>n.className==="wtc-activity-item");
    opened.open=true;opened.ontoggle();
    view.update(context);await settle();
    const restored=[...host.all()].find(n=>n.className==="wtc-activity-item"&&n.ariaLabel===opened.ariaLabel);
    assert.equal(restored,opened,"unchanged updates keep the disclosure connected");assert.equal(restored.open,true);
  } finally {view.dispose();catchUpResult=previous;}
});

test("publication disclosures survive rerender and navigation cancels their preparation record", async () => {
  const previous=githubPublishResult;
  githubPublishResult={status:"needs_confirmation",requestId:"disclosure-demo"};
  githubStatusResult={confirmation:{account:{login:"demo"},commits:["Synthetic commit"]}};
  personal={state:"connected",account:{login:"demo"},generation:"g1"};
  const data=collection([repo("api",{unpublished:1,proposal:{title:"Synthetic change",body:"Synthetic description"}})]);
  const {host,view,context}=await mount("composer",data);
  try {
    await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^1 commit to push/.test(n.title)).onclick();
    const disclosures=()=>[...host.all()].filter(n=>n.tagName==="DETAILS"&&/^Inspect|^Proposed PR text/.test(n.textContent));
    assert.equal(disclosures().length,2);
    for(const n of disclosures()){n.open=true;n.ontoggle();}
    view.update(context);await settle();
    assert.ok(disclosures().every(n=>n.open));
    const nextKey=`agent:main:other:${++sessions}`;collections.set(nextKey,collection([repo("other")]));
    view.update({...context,props:{sessionKey:nextKey,agentId:"main"}});await settle();
    const panel=await mount("panel",data,undefined,context.props.sessionKey);
    try {assert.match(readable(panel.host),/Cancelled/);assert.doesNotMatch(readable(panel.host),/Awaiting confirm/);assert.match(readable(panel.host),/nothing was pushed/);}
    finally {panel.view.dispose();}
  } finally {view.dispose();githubPublishResult=previous;githubStatusResult=undefined;personal=null;}
});


test("a new current PR keeps the archived-history wording and its trailing rail", async () => {
  const archived={number:2,state:"merged",title:"Earlier task",url:"https://example.invalid/pr/2"};
  for(const current of [null,{number:8,state:"open",url:"https://example.invalid/pr/8"}]) {
    const {host,view}=await mount("panel",collection([repo("web",{pullRequest:current,pullRequests:[archived]})]));
    try {const hint=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="1 archived PR");assert.ok(hint);assert.match(hint.style.cssText,/justify-content:flex-end/);}
    finally {view.dispose();}
  }
});

for (const kind of ["composer", "panel"]) test(`${kind}: Next publication has one outcome record through failure and Cancel`, async () => {
 const step={step:"push",by:"wtc",approve:"person",gateway:"github_publish",key:"api:push:owner-test",reason:"Publish the captured commits"};
 const r=repo("api",{unpublished:1,next:step,choices:{recommended:step.key,actions:[{...step,available:true}]}}),data=collection([r]);
 personal={state:"connected",account:{login:"demo"},generation:"g1"};
 nextResult={ok:true,result:{performed:false,repo:r}};
 const {host,view,context}=await mount(kind,data);
 let panel;
 try {
  failing.add("wtc.github.publish");
  await clickText(host,"Push");
  assert.ok([...host.all()].some(n=>n.tagName==="BUTTON"&&n.textContent==="Retry"),"failed Next preparation must leave a retry affordance");
  const failureDetails=await mount("panel",data,undefined,context.props.sessionKey);
  try {assert.match([...failureDetails.host.all()].find(n=>n.className==="wtc-activity-item").ariaLabel,/wtc.github.publish failed/,"the publisher error must replace generic route progress in details");}
  finally {failureDetails.view.dispose();}
  failing.delete("wtc.github.publish");
  await clickText(host,"Retry");
  await clickText(host,"Cancel");
  panel=await mount("panel",data,undefined,context.props.sessionKey);
  const records=[...panel.host.all()].filter(n=>n.className==="wtc-activity-item");
  assert.equal(records.length,2,"one record for each of the failed and cancelled attempts");
  assert.match(readable(panel.host),/Failed/);assert.match(readable(panel.host),/Cancelled/);
  assert.ok(records.some(n=>/publication cancelled/.test(n.ariaLabel)),"cancel details must not retain the initial Push progress");
  assert.doesNotMatch(readable(panel.host),/Awaiting confirm|Publication response received/);
 } finally {failing.delete("wtc.github.publish");panel?.view.dispose();view.dispose();personal=null;nextResult=undefined;}
});

for(const kind of ["composer","panel"]) test(`${kind}: closing a prepared view cancels its original confirmation record`,async()=>{
 personal={state:"connected",account:{login:"demo"},generation:"g1"};
 const data=collection([repo("api",{unpublished:1})]);
 const {host,view,context}=await mount(kind,data);
 let panel;
 try {
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^1 commit to push/.test(n.title)).onclick();
  assert.ok([...host.all()].some(n=>n.className?.includes("wtc-confirm-publication")));
  view.dispose();
  panel=await mount("panel",data,undefined,context.props.sessionKey);
  assert.match(readable(panel.host),/Cancelled/);assert.match(readable(panel.host),/view closed/);
  assert.doesNotMatch(readable(panel.host),/Awaiting confirm|confirm to push as/);
 }finally{panel?.view.dispose();view.dispose();personal=null;}
});

test("a pending individual handoff keeps Sent and does not replace another repository's action",async()=>{
 const a={step:"fix-checks",by:"agent",skill:"wtc",key:"api:fix:h1",reason:"Repair failing checks"};
 const b={step:"push",by:"wtc",approve:"person",gateway:"github_publish",key:"web:push:h1",reason:"Publish web commits"};
 const api=repo("api",{next:a,choices:{actions:[{...a,available:true}]}}),web=repo("web",{unpublished:1,next:b,choices:{actions:[{...b,available:true}]}});
 const {host,view,context}=await mount("composer",collection([api]));
 const primary=()=>[...host.all()].find(n=>n.className?.startsWith("wtc-toolbar-primary"));
 try {
  nextResult={ok:true,result:{performed:false,repo:api}};
  await clickText(host,"Fix checks");
  assert.match(primary().textContent,/Sent/);assert.doesNotMatch(primary().textContent,/Retry/);
  collections.set(context.props.sessionKey,collection([api,web]));
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&/Updated .*Refresh/.test(n.title)).onclick({preventDefault(){},stopPropagation(){}});
  assert.equal(primary().textContent,"Push","a real target keeps priority over a retry escape hatch");
  assert.equal([...host.all()].some(n=>n.tagName==="BUTTON"&&n.textContent==="Allow retry"),false);
  await clickText(host,"Choose steps…");assert.equal([...host.all()].some(n=>n.tagName==="BUTTON"&&n.textContent==="Allow retry"),false,"only the shared checked-finished acknowledgement releases a request");
 }finally{view.dispose();nextResult=undefined;}
});


test("a selected publication shares its outcome record rather than leaving a batch confirmation duplicate",async()=>{
 const step={step:"push",by:"wtc",approve:"person",gateway:"github_publish",key:"api:push:batch-owner",reason:"Publish captured commits"};
 const r=repo("api",{unpublished:1,next:step,choices:{recommended:step.key,actions:[{...step,available:true}]}}),data=collection([r]);
 personal={state:"connected",account:{login:"demo"},generation:"g1"};nextResult={ok:true,result:{performed:false,repo:r}};
 const {host,view,context}=await mount("composer",data);let panel;
 try{
  await chooseSteps(host);await clickText(host,"Select suggested");await clickText(host,"Run selected (1)");await clickText(host,"Confirm 1 actions");
  for(let i=0;i<12;i++)await settle();
  await clickText(host,"Cancel");
  panel=await mount("panel",data,undefined,context.props.sessionKey);
  assert.equal([...panel.host.all()].filter(n=>n.className==="wtc-activity-item").length,1);
  assert.match(readable(panel.host),/Cancelled/);assert.doesNotMatch(readable(panel.host),/Awaiting confirm/);
 }finally{panel?.view.dispose();view.dispose();personal=null;nextResult=undefined;}
});

test("a Next publication keeps its single activity through a personally confirmed success",async()=>{
 const step={step:"push",by:"wtc",approve:"person",gateway:"github_publish",key:"api:push:confirm-owner",reason:"Publish captured commits"};
 const r=repo("api",{unpublished:1,next:step,choices:{actions:[{...step,available:true}]}}),data=collection([r]);
 const previous=githubConfirmResult;
 personal={state:"connected",account:{login:"demo"},generation:"g1"};nextResult={ok:true,result:{performed:false,repo:r}};
 const {host,view,context}=await mount("composer",data);let panel;
 try{
  githubConfirmResult=()=>{
   collections.set(context.props.sessionKey,collection([repo("api",{unpublished:0,pullRequest:{number:7,state:"open",url:"https://example.invalid/pr/7"}})]));
   return {status:"published",created:true,url:"https://example.invalid/pr/7"};
  };
  await clickText(host,"Push");await clickText(host,"Confirm push");
  panel=await mount("panel",collections.get(context.props.sessionKey),undefined,context.props.sessionKey);
  assert.equal([...panel.host.all()].filter(n=>n.className==="wtc-activity-item").length,1);
  assert.match(readable(panel.host),/Done/);assert.doesNotMatch(readable(panel.host),/Awaiting confirm|Publication response received/);
 }finally{panel?.view.dispose();view.dispose();githubConfirmResult=previous;personal=null;nextResult=undefined;}
});

test("tunnel menu keys navigate without starting a tunnel, and Escape restores its trigger", async () => {
  const {host,view}=await mount("composer", collection([repo("api")],[{group:"api/web",repo:"api",kind:"service",label:"preview",state:"ready",url:"http://127.0.0.1:42201"}]));
  const oldWidth=globalThis.innerWidth; globalThis.innerWidth=320;
  try {
    const trigger=[...host.all()].find(n=>n.className==="wtc-tunnel-trigger");
    const menu=[...host.all()].find(n=>n.className==="wtc-tunnel-menu");
    const key=key=>({key,preventDefault(){},stopPropagation(){}});
    calls.length=0;
    trigger.onkeydown(key("ArrowUp")); await settle();
    assert.equal(trigger.ariaExpanded,"true");
    assert.ok(Number.parseFloat(menu.style.left)+252<=308,"placement uses the shown menu width and fits the viewport");
    assert.ok(Number.parseFloat(menu.style.top)+180<=756,"the menu fits above a trigger near the bottom");
    assert.equal(document.activeElement.value,"devtunnel");
    menu.onkeydown(key("ArrowDown")); assert.equal(document.activeElement.value,"gateway");
    menu.onkeydown(key("End")); assert.equal(document.activeElement.value,"devtunnel");
    menu.onkeydown(key("Home")); assert.equal(document.activeElement.value,"gateway");
    menu.onkeydown(key("Escape"));
    assert.equal(trigger.ariaExpanded,"false"); assert.equal(document.activeElement,trigger);
    assert.equal(calls.length,0,"opening, navigation and dismissal never start a provider");
  } finally {globalThis.innerWidth=oldWidth;view.dispose();}
});

test("unchanged composer updates preserve the focused suggestion and its current action", async () => {
 const data=collection([]),key="agent:main:dashboard:hover-start";
 histories.set(key,[{role:"user",content:"Work on the site documentation"}]);
 const {host,view,context}=await mount("composer",data,undefined,key);
 try {
  await settle();
  const start=titled(host,"Ask the conversation to start this collection");assert.ok(start);start.focus();
  for(let i=0;i<30;i++)view.update({...context,props:{...context.props}});
  assert.equal(titled(host,"Ask the conversation to start this collection"),start);
  assert.equal(start.isConnected,true);assert.equal(document.activeElement,start);
  calls.length=0;await start.onclick({preventDefault(){},stopPropagation(){}});await settle();
  assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
  assert.equal(calls.find(c=>c.method==="sessions.send").key,key);
 }finally{view.dispose();histories.delete(key);}
});

for(const kind of ["composer","panel"])test(`${kind}: unchanged context preserves focused service controls but real status changes update them`,async()=>{
 const data=collection([repo("api")],[{group:"api/web",repo:"api",kind:"service",label:"Preview",state:"idle"}]);
 const {host,view,context}=await mount(kind,data);
 try{
  const starter=()=>[...host.all()].find(n=>n.tagName==="BUTTON"&&/^(Start Preview|Preview: idle\. Start it)$/.test(n.title));
  const start=starter();assert.ok(start);start.focus();
  for(let i=0;i<30;i++)view.update({...context,props:{...context.props}});
  assert.equal(starter(),start);assert.equal(document.activeElement,start);
  data.services[0].state="ready";view.update(context);
  assert.equal(starter(),undefined);assert.ok([...host.all()].some(n=>n.tagName==="BUTTON"&&/Preview.*Stop it/.test(n.title)));
 }finally{view.dispose();}
});

test("a panel focus intent retained in host props does not rebuild its controls",async()=>{
 const {host,view,context}=await mount("panel",collection([repo("api")]),undefined,undefined,{focus:"activity"});
 try{
  const refresh=titled(host,"Refresh");assert.ok(refresh);refresh.focus();
  for(let i=0;i<20;i++)view.update({...context,props:{...context.props}});
  assert.equal(titled(host,"Refresh"),refresh);assert.equal(document.activeElement,refresh);
 }finally{view.dispose();}
});


for(const kind of ["composer","panel"])test(`${kind}: unchanged status still rechecks a newly connected account on its existing cadence`,async()=>{
 const realNow=Date.now;let now=realNow();Date.now=()=>now;personal=null;
 const {view,context}=await mount(kind,collection([repo("api",{unpublished:1})]));
 let options=0;const request=context.host.request;
 context.host.request=(method,params)=>{if(method==="sessions.github.options")options++;return request(method,params);};
 try{
  await settle();personal={state:"connected",account:{login:"demo"},generation:"new"};now+=31000;
  view.update(context);await settle();assert.equal(options,1);
  for(let i=0;i<20;i++)view.update({...context,props:{...context.props}});
  await settle();assert.equal(options,1,"host updates must not bypass the account-check throttle");
 }finally{Date.now=realNow;personal=null;view.dispose();}
});

for(const mode of ["hidden","aborted","workers"])test(`unchanged ${mode} composer updates do not start suggestion reads`,async()=>{
 const realNow=Date.now;let now=realNow();Date.now=()=>now;
 const data=mode==="workers"?{...collection([]),subSessions:[{name:"helper",collection:"test--helper",repos:[repo("api")]}]}:collection([]);
 const {view,context,abort}=await mount("composer",data);
 let history=0;const request=context.host.request;
 context.host.request=(method,params)=>{if(method==="chat.history")history++;return request(method,params);};
 try{
  const next=mode==="hidden"?{...context,presented:false}:context;if(mode==="aborted")abort();
  view.update(next);now+=11000;
  for(let i=0;i<20;i++)view.update(next);
  await settle();assert.equal(history,0);
 }finally{Date.now=realNow;view.dispose();}
});


const cancelledRefreshRow = host => {
 const row=[...host.all()].find(n=>n.className==="wtc-activity-item"&&n.children[0].textContent.includes("Collection · Refresh"));
 assert.ok(row,"the read observation remains in activity history");
 assert.match(row.children[0].textContent,/Cancelled/);
 assert.doesNotMatch(row.children[0].textContent,/Unconfirmed|Done/);
 assert.ok(!buttons(row).includes("Ask agent for help"),"ended read observations do not escalate to an agent");
 return row;
};

for (const failure of [false, true]) test(`manual refresh coalesces card/panel reads and activity (${failure ? "failure" : "success"})`, async () => {
 const data=collection([repo("api")]),card=await mount("composer",data);
 const panelHost=container(),panel=mounts.panel(panelHost,card.context);
 const click=host=>[...host.all()].find(n=>n.className==="wtc-refresh-control").onclick({preventDefault(){},stopPropagation(){}});
 let reads=0;const pending=[];
 controlledCollection=()=>{reads++;return new Promise(resolve=>pending.push(resolve));};
 try {
  const clicks=[click(card.host),click(card.host),click(panelHost)];await settle();
  assert.equal(reads,1);
  assert.equal(panelHost.textContent.split("Collection · Refresh").length-1,1,"one shared activity");
  pending.shift()({ok:!failure,...(failure?{error:"Synthetic refresh failure"}:{result:data})});
  for(let i=0;i<4;i++)await settle();
  assert.equal(reads,1,"manual clicks never queue a second read");
  await Promise.all(clicks);
  assert.match(readable(card.host),failure?/Refresh failed/:/Collection status refreshed/);
  assert.match(readable(panelHost),failure?/Synthetic refresh failure/:/Collection status refreshed/);
  const next=click(panelHost);await settle();assert.equal(reads,2,"settled operation permits a fresh manual read");
  pending.shift()({ok:true,result:data});await next;
 } finally {controlledCollection=undefined;for(const resolve of pending)resolve({ok:true,result:data});panel.dispose();card.view.dispose();}
});

test("manual refresh joins a background read without queuing another",async t=>{
 const timers=[],original=globalThis.setInterval;
 t.mock.method(globalThis,"setInterval",(fn,ms,...args)=>{if(ms===30000)timers.push(fn);return original(fn,ms,...args);});
 const data=collection([repo("api")]),panel=await mount("panel",data);let reads=0,release;
 controlledCollection=()=>{reads++;return new Promise(resolve=>release=resolve);};
 try{
  timers[0]();await settle();
  const refresh=[...panel.host.all()].find(n=>n.className==="wtc-refresh-control").onclick({preventDefault(){},stopPropagation(){}});
  await settle();assert.equal(reads,1);release({ok:true,result:data});
  for(let i=0;i<4;i++)await settle();assert.equal(reads,1);await refresh;
 }finally{controlledCollection=undefined;release?.({ok:true,result:data});panel.view.dispose();}
});

for(const transition of ["one-view-dispose","last-view-remount","session-change","aborted"])test(`manual refresh late failure is safe after ${transition}`,async()=>{
 const data=collection([repo("api")]),card=await mount("composer",data);
 const panelHost=container(),panel=mounts.panel(panelHost,card.context);let release;
 controlledCollection=()=>new Promise(resolve=>release=resolve);
 let remount;
 try{
  const refresh=[...card.host.all()].find(n=>n.className==="wtc-refresh-control").onclick({preventDefault(){},stopPropagation(){}});await settle();
  if(transition==="one-view-dispose")card.view.dispose();
  if(transition==="last-view-remount"){card.view.dispose();panel.dispose();controlledCollection=undefined;remount=await mount("panel",data,undefined,card.context.props.sessionKey);}
  if(transition==="session-change"){
   controlledCollection=undefined;const key=`agent:main:changed:${++sessions}`;collections.set(key,collection([repo("other")]));
   const ctx={...card.context,props:{...card.context.props,sessionKey:key}};card.view.update(ctx);panel.update(ctx);await settle();
  }
  if(transition==="aborted")card.abort();
  release({ok:false,error:"Late synthetic failure"});await refresh;await settle();
  if(transition==="one-view-dispose")assert.match(readable(panelHost),/Late synthetic failure/);
  if(transition==="last-view-remount"){assert.doesNotMatch(readable(remount.host),/Late synthetic failure|Collection status refreshed/);assert.match(cancelledRefreshRow(remount.host).textContent,/Refresh observation ended when the collection view closed/);}
  if(transition==="session-change")assert.doesNotMatch(readable(card.host)+readable(panelHost),/Late synthetic failure|Collection status refreshed/);
  if(transition==="aborted")assert.doesNotMatch(readable(card.host),/Refresh failed|Collection status refreshed/);
 }finally{controlledCollection=undefined;release?.({ok:true,result:data});remount?.view.dispose();panel.dispose();card.view.dispose();}
});

for(const result of [undefined,{cancelled:true}])test(`manual refresh cannot complete an absent or cancelled result (${result ? "cancelled" : "absent"})`,async()=>{
 const panel=await mount("panel",collection([repo("api")]));controlledCollection=()=>({ok:true,result});
 try{await [...panel.host.all()].find(n=>n.className==="wtc-refresh-control").onclick({preventDefault(){},stopPropagation(){}});await settle();assert.doesNotMatch(readable(panel.host),/Collection status refreshed/);}
 finally{controlledCollection=undefined;panel.view.dispose();}
});

test("manual refresh does not consume the forced reload after a service action",async()=>{
 const data=collection([repo("api")],[{group:"api/web",path:"api/web/main",repo:"api",kind:"service",label:"preview",state:"absent"}]);
 const panel=await mount("panel",data);let reads=0;const pending=[];
 controlledCollection=()=>{reads++;return new Promise(resolve=>pending.push(resolve));};
 try{
  const refresh=[...panel.host.all()].find(n=>n.className==="wtc-refresh-control").onclick({preventDefault(){},stopPropagation(){}});await settle();
  const action=titled(panel.host,"preview: absent. Start it").onclick({preventDefault(){},stopPropagation(){}});await settle();
  assert.equal(reads,1);pending.shift()({ok:true,result:data});
  for(let i=0;i<4;i++)await settle();assert.equal(reads,2,"service completion still forces a post-action read");
  assert.doesNotMatch(readable(panel.host),/Collection status refreshed/,"old read cannot announce completion while forced read is pending");
  assert.match(readable(panel.host),/Refresh was superseded by a collection action or a newer status read/);
  assert.doesNotMatch(readable(panel.host),/Refreshing collection status…/);
  cancelledRefreshRow(panel.host);
  assert.equal(pending.length,1,"the forced host read remains pending");
  pending.shift()({ok:true,result:data});await action;await refresh;
 }finally{controlledCollection=undefined;for(const resolve of pending)resolve({ok:true,result:data});panel.view.dispose();}
});

for(const mismatch of ["host","agent"])for(const source of ["manual","background"])test(`manual refresh reports ${mismatch} mismatch during ${source} read`,async t=>{
 const timers=[],original=globalThis.setInterval;
 t.mock.method(globalThis,"setInterval",(fn,ms,...args)=>{if(ms===30000)timers.push(fn);return original(fn,ms,...args);});
 const data=collection([repo("api")]),card=await mount("composer",data),panelHost=container();
 const ctx={...card.context,...(mismatch==="host"?{host:{...card.context.host}}:{props:{...card.context.props,agentId:"other"}})};
 const panel=mounts.panel(panelHost,ctx);let reads=0,release;
 controlledCollection=()=>{reads++;return new Promise(resolve=>release=resolve);};
 const click=host=>[...host.all()].find(n=>n.className==="wtc-refresh-control").onclick({preventDefault(){},stopPropagation(){}});let first;
 try{
  if(source==="manual")first=click(card.host);else timers[0]();await settle();
  await click(panelHost);assert.equal(reads,1);assert.match(readable(panelHost),/Refresh was not started: another host or agent context/);
  assert.doesNotMatch(readable(panelHost),/Collection status refreshed/);
  assert.equal(panelHost.textContent.split("Collection · Refresh").length-1,source==="manual"?1:0);
  release({ok:true,result:data});await first;await settle();assert.equal(reads,1);
 }finally{controlledCollection=undefined;release?.({ok:true,result:data});panel.dispose();card.view.dispose();}
});

test("manual refresh during publication reads but cannot complete the paused generation",async()=>{
 const data=collection([repo("api",{unpublished:1})]);personal={state:"connected",account:{login:"demo"},generation:"g1"};
 const card=await mount("composer",data),panelHost=container(),panel=mounts.panel(panelHost,card.context);let finishPublish,reads=0;const pending=[];
 try{
  await [...card.host.all()].find(n=>n.tagName==="BUTTON"&&/^1 commit to push/.test(n.title)).onclick();
  githubConfirmResult=()=>new Promise(resolve=>finishPublish=resolve);
  const publication=[...card.host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Confirm push").onclick({preventDefault(){},stopPropagation(){}});await settle();assert.ok(finishPublish);
  controlledCollection=()=>{reads++;return new Promise(resolve=>pending.push(resolve));};
  const refresh=[...card.host.all()].find(n=>n.className==="wtc-refresh-control").onclick({preventDefault(){},stopPropagation(){}});await settle();
  assert.equal(reads,1,"manual click remains admitted while publication is paused");
  pending.shift()({ok:true,result:data});await refresh;assert.doesNotMatch(readable(card.host),/Collection status refreshed/);
  assert.match(readable(panelHost),/Refresh was superseded by a collection action or a newer status read/);
  assert.doesNotMatch(readable(panelHost),/Refreshing collection status…/);
  cancelledRefreshRow(panelHost);
  finishPublish({status:"published",created:false,url:"https://github.com/octo/api/pull/7"});
  for(let i=0;i<4;i++)await settle();assert.equal(reads,2,"publication still requires a fresh read");
  pending.shift()({ok:true,result:data});await publication;assert.equal(reads,2);
 }finally{controlledCollection=undefined;for(const resolve of pending)resolve({ok:true,result:data});finishPublish?.({status:"blocked"});githubConfirmResult=undefined;personal=null;panel.dispose();card.view.dispose();}
});

for(const result of [undefined,{cancelled:true}])test(`background refresh rejects missing or cancelled status (${result ? "cancelled" : "missing"})`,async t=>{
 const timers=[],original=globalThis.setInterval;
 t.mock.method(globalThis,"setInterval",(fn,ms,...args)=>{if(ms===30000)timers.push(fn);return original(fn,ms,...args);});
 const card=await mount("composer",collection([repo("api")]));controlledCollection=()=>({ok:true,result});
 try{timers[0]();await settle();assert.match(readable(card.host),/Refresh failed: Collection status refresh did not return a result/);assert.doesNotMatch(readable(card.host),/Collection status refreshed/);}
 finally{controlledCollection=undefined;card.view.dispose();}
});

test("ended refresh observations leave ordinary unconfirmed action help intact",async()=>{
 const data=collection([repo("site",{dirty:1})]),card=await mount("composer",data),panelHost=container(),panel=mounts.panel(panelHost,card.context);
 try{
  calls.length=0;failing.add("sessions.send");await localChangeButton(card.host).onclick();await settle();failing.delete("sessions.send");
  const row=[...panelHost.all()].find(n=>n.className==="wtc-activity-item"&&n.children[0].textContent.includes("site"));
  assert.ok(row);assert.match(row.children[0].textContent,/Unconfirmed/);assert.ok(buttons(row).includes("Ask agent for help"));
  assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,"the synthetic failed handoff sends no real notification");
 }finally{failing.delete("sessions.send");panel.dispose();card.view.dispose();}
});

test("panel feedback renders once and keeps its refreshed stamp for later host updates",async()=>{
 const {host,view,context}=await mount("panel",collection([repo("api")]));
 try{
  const input=[...host.all()].find(n=>n.tagName==="INPUT"&&n.placeholder==="Find or add a repository");
  input.value="";input.onkeydown({key:"Enter",preventDefault(){}});
  assert.match(readable(host),/Pick a repository from the list/);
  const refresh=titled(host,"Refresh");refresh.focus();
  for(let i=0;i<20;i++)view.update({...context,props:{...context.props}});
  assert.equal(titled(host,"Refresh"),refresh);assert.equal(refresh.isConnected,true);assert.equal(document.activeElement,refresh);
 }finally{view.dispose();}
});


for (const kind of ["composer", "panel"]) test(`${kind}: an action refresh from a previous conversation keeps the new controls connected`, async () => {
  const data = collection([repo("api", { behind: 3 })]);
  const { host, view, context } = await mount(kind, data);
  let release;
  const pending = new Promise(resolve => { release = resolve; });
  controlledCollection = params => params.sessionKey === context.props.sessionKey
    ? pending : { ok: true, result: collections.get(params.sessionKey) };
  try {
    const action = [...host.all()].find(n => n.tagName === "BUTTON" && /^3 new on main/.test(n.title)).onclick();
    await settle();
    const nextKey = `agent:main:other:${++sessions}`;
    collections.set(nextKey, collection([repo("web")]));
    view.update({ ...context, props: { sessionKey: nextKey, agentId: "main" } });
    await settle();
    const refreshControl = () => [...host.all()].find(n => n.className === "wtc-refresh-control");
    const refresh = refreshControl();
    refresh.focus();
    release({ ok: true, result: data });
    await action;
    await settle();
    assert.equal(refreshControl(), refresh);
    assert.equal(refresh.isConnected, true);
    assert.equal(document.activeElement, refresh);
  } finally { release({ ok: true, result: data }); controlledCollection = undefined; view.dispose(); }
});

for (const kind of ["composer", "panel"]) test(`native checkout recovery from ${kind} logs errors and refreshes successes`, async () => {
  const r=repo("api",{error:"checkout unavailable",recovery:{state:"restorable",key:"recovery-key",removedAt:1000}});
  const key=`agent:main:restore-${kind}`;
  const {host,view}=await mount(kind,collection([r]),undefined,key);
  try {
    assert.ok(texts(host).some(t=>t.includes("Evicted")));
    const button=()=>[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Restore"&&n.title.startsWith("Restore api from"));
    assert.ok(button());
    let fail;restoreResult=new Promise((resolve,reject)=>{fail=reject});
    button().click();await settle();
    assert.ok(buttons(host).includes("Restoring…"));
    const sent=calls.at(-1);
    assert.equal(sent.method,"wtc.checkout.restore","restore is an authenticated gateway method, not a session action");
    assert.deepEqual({sessionKey:sent.sessionKey,ownerSessionKey:sent.ownerSessionKey,key:sent.key},{sessionKey:key,ownerSessionKey:r.sessionKey,key:"recovery-key"});
    fail(Object.assign(new Error("missing scope: operator.admin"),{gatewayCode:"FORBIDDEN",details:{code:"MISSING_SCOPE"}}));await settle();await settle();
    assert.ok(readable(host).includes("requires gateway admin permission"),"permission denial is named as such");
    {const log=await mount("panel",collections.get(key),undefined,key,{focus:"activity"});
    try{assert.ok(readable(log.host).includes("operator.admin"),"permission failure remains accessible in result details");}finally{log.view.dispose();}}
    restoreResult=()=>{collections.set(key,collection([repo("api")]));return {status:"restored",message:"Checkout restored from its saved snapshot",mutation:"applied"}};
    button().click();await settle();await settle();
    assert.ok(!texts(host).some(t=>t==="Evicted"));
    assert.ok(!button(),"the refreshed row no longer offers recovery");
  } finally {view.dispose();restoreResult=undefined;}
});

test("recovery without a recorded snapshot never offers Restore", async () => {
  const {host,view}=await mount("panel",collection([repo("api",{error:"checkout unavailable",recovery:{state:"unavailable",reason:"No recovery snapshot is recorded"}})]));
  try{assert.ok(!buttons(host).includes("Restore"));assert.ok(texts(host).some(t=>t.includes("Snapshot unavailable")));}finally{view.dispose();}
});

test("collapsed restore-all stays sequential, records partial failure and cancels queued work on switch", async () => {
  const missing=name=>repo(name,{error:"checkout unavailable",recovery:{state:"restorable",key:name}});
  const key="agent:main:restore-queue";
  const {host,view}=await mount("composer",collection([missing("api"),missing("web")]),undefined,key);
  const requests=[];let finish;
  restoreResult=params=>{requests.push(params);return new Promise(resolve=>{finish=resolve})};
  try {
    const all=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Restore all");assert.ok(all,"collapsed toolbar exposes recovery");
    all.click();await settle();assert.equal(requests.length,1);
    const primary=[...host.all()].find(n=>n.className?.startsWith("wtc-toolbar-primary"));
    assert.ok(primary.textContent.includes("Restoring 1/2"));
    const queued=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Queued");
    assert.ok(queued?.disabled,"waiting target is visibly queued and disabled");
    await all.onclick();assert.equal(requests.length,1,"stale second click dispatches nothing");
    assert.ok(readable(host).includes("already running"));
    finish({status:"failed",kind:"snapshot",message:"The saved snapshot is no longer available; the checkout was not restored",mutation:"none"});await settle();await settle();
    assert.equal(requests.length,2,"second target starts only after first result and refresh");
    assert.equal(requests[1].ownerSessionKey,"agent:main:owner:web");
    finish({status:"restored",message:"restored",mutation:"applied"});await settle();await settle();
    assert.ok(!readable(host).includes("Restoring…"));
    const log=await mount("panel",collections.get(key),undefined,key,{focus:"activity"});
    try{assert.ok(readable(log.host).includes("api: not restored — The saved snapshot is no longer available"));assert.ok(readable(log.host).includes("web: restored"));}finally{log.view.dispose();}
  }finally{view.dispose();restoreResult=undefined;}
  const other=await mount("composer",collection([missing("api"),missing("web")]),undefined,"agent:main:restore-switch");
  requests.length=0;
  restoreResult=params=>{requests.push(params);return new Promise(resolve=>{finish=resolve})};
  try{
    [...other.host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Restore all").click();await settle();
    collections.set("agent:main:replacement",collection([repo("docs")]));
    other.context.props.sessionKey="agent:main:replacement";other.view.update(other.context);await settle();
    finish({status:"restored",message:"restored",mutation:"applied"});await settle();await settle();
    assert.equal(requests.length,1,"switch cancels the second captured target");
    assert.ok(!readable(other.host).includes("api: restored"),"old result cannot appear in new conversation");
  }finally{other.view.dispose();restoreResult=undefined;}
});

test("a recorded snapshot the gateway cannot restore is not offered as Restore", async () => {
  const reason="A recovery snapshot is recorded. This gateway cannot restore checkouts from Collection: this OpenClaw has no plugin Gateway methods.";
  const key="agent:main:restore-snapshot-only";
  const {host,view}=await mount("panel",collection([repo("api",{error:"checkout unavailable",recovery:{state:"snapshot-only",reason,removedAt:1000}})]),undefined,key);
  try{
    for (const b of [...host.all()].filter(n=>n.tagName==="BUTTON"&&/^Restore/.test(n.textContent))) b.click();
    await settle();
    assert.ok(![...host.all()].some(n=>n.tagName==="BUTTON"&&!n.disabled&&/^Restore/.test(n.textContent)),"no enabled Restore promises recovery");
    assert.ok([...host.all()].some(n=>(n.title??"").includes("cannot restore checkouts from Collection")),"the row says why");
    assert.ok(texts(host).some(t=>t.includes("Snapshot saved")),"a saved snapshot is not labelled as a missing checkout");
    assert.ok(!texts(host).some(t=>t==="No checkout"));
    assert.ok(!calls.some(c=>c.method==="wtc.checkout.restore"&&c.sessionKey===key),"nothing is dispatched");
  }finally{view.dispose();}
});

for (const [name,outcome,expect,state] of [
  ["missing capability",()=>{throw Object.assign(new Error("unknown method: wtc.checkout.restore"),{gatewayCode:"INVALID_REQUEST"});},"cannot restore checkouts from Collection","failed"],
  ["connection authentication",()=>{throw Object.assign(new Error("unauthorized"),{gatewayCode:"INVALID_REQUEST",details:{code:"AUTH_UNAUTHORIZED"}});},"connection authentication failed","failed"],
  ["lost reply",()=>{throw new Error("gateway request timed out");},"restore unconfirmed","unknown"],
  ["ambiguous native result",()=>({status:"failed",kind:"unknown",message:"Restore outcome unknown; inspect the checkout and refresh before retrying",mutation:"unknown"}),"restore unconfirmed","unknown"],
  ["occupied destination",()=>({status:"refused",kind:"occupied",message:"The restore destination /work/api is not empty and holds no checkout; nothing changed and the saved snapshot is preserved. Move it aside, then restore again",mutation:"none"}),"not restored — The restore destination /work/api is not empty","failed"],
]) test(`checkout restore reports ${name} distinctly`, async () => {
  const key=`agent:main:restore-class-${name.replace(/\W+/g,"-")}`;
  const {host,view}=await mount("panel",collection([repo("api",{error:"checkout unavailable",recovery:{state:"restorable",key:"k"}})]),undefined,key);
  restoreResult=outcome;
  try{
    [...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Restore").click();await settle();await settle();
    assert.ok(readable(host).includes(expect),`${name}: ${readable(host).replace(/[^]*\}\s*/,"").slice(-600)}`);
    const log=await mount("panel",collections.get(key),undefined,key,{focus:"activity"});
    try{assert.ok(readable(log.host).includes(expect));}finally{log.view.dispose();}
    assert.equal(calls.filter(c=>c.method==="wtc.checkout.restore"&&c.sessionKey===key).length,1,"never retried automatically");
  }finally{view.dispose();restoreResult=undefined;}
});

test("evicted rows do not hide a prepared publication in the header", async () => {
  personal={state:"connected",account:{login:"demo"},generation:"g1"};
  const step={step:"push",by:"wtc",approve:"person",gateway:"github_publish",key:"api:push:h1",reason:"Push local commits"};
  const {host,view}=await mount("composer",collection([repo("api",{unpublished:1,next:step,choices:{actions:[{...step,available:true}]}}),repo("web",{error:"checkout unavailable",recovery:{state:"restorable",key:"web"}})]));
  try{
    await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^1 commit to push/.test(n.title)).onclick();
    const primary=[...host.all()].find(n=>n.className?.startsWith("wtc-toolbar-primary"));
    assert.ok(primary.textContent.includes("Review push"),"prepared confirmation takes precedence over recovery");
  }finally{view.dispose();personal=null;}
});

for (const kind of ["composer", "panel"]) test(`mixed recovery and checkout actions stay available in ${kind} menus`, async () => {
  const step={step:"catch-up",by:"wtc",approve:"agent",command:["wtc","catch-up"],key:"api:catch-up:head",reason:"12 new on main"};
  const follow={step:"follow-pr",by:"agent",skill:"wtc-follow",key:"api:follow:head",reason:"Inspect PR progress",available:true};
  const clean=repo("api",{behind:12,next:step,choices:{actions:[{...step,available:true},follow]}});
  const commit={step:"commit",by:"agent",skill:"wtc",key:"web:commit:head",reason:"Save local changes"};
  const dirty=repo("web",{dirty:2,behind:7,next:commit,choices:{actions:[{...commit,available:true}]}});
  const missing=repo("docs",{error:"checkout unavailable",recovery:{state:"restorable",key:"docs"}});
  const {host,view}=await mount(kind,collection([clean,dirty,missing]));
  try{
    const menus=[...host.all()].filter(n=>n.className==="wtc-context-menu");
    const header=menus.find(n=>n.ariaLabel==="Collection actions");
    const item=(menu,label)=>menu.children.find(n=>n.ariaLabel===label);
    assert.ok(!item(header,"Catch up (1)").disabled,"one clean checkout remains eligible beside recovery");
    assert.equal(item(header,"Restore (1)"),undefined,"primary recovery is not duplicated in overflow");
    assert.ok(buttons(host).includes("Restore"));
    const web=menus.find(n=>n.ariaLabel==="Actions for web");
    assert.ok(item(web,"Catch up").disabled);
    assert.match(item(web,"Catch up").textContent,/Save or stash/);
    const api=menus.find(n=>n.ariaLabel==="Actions for api");
    assert.ok(!item(api,"Check PR progress").disabled);
    const trigger=[...host.all()].find(n=>n.ariaLabel==="More actions for api");
    const event=key=>({key,preventDefault(){},stopPropagation(){}});
    calls.length=0;trigger.onkeydown(event("ArrowDown"));
    assert.equal(trigger.ariaExpanded,"true");
    assert.equal(document.activeElement,item(api,"Check PR progress"));
    api.onkeydown(event("Escape"));assert.equal(document.activeElement,trigger);
    assert.equal(calls.length,0,"opening and navigating menus dispatches nothing");
    nextResult={ok:true,result:{performed:true,repo:clean,code:0,json:{summary:"caught up"}}};
    await item(header,"Catch up (1)").onclick(event());for(let i=0;i<6;i++)await settle();
    const invoked=calls.filter(c=>c.actionId==="next");assert.equal(invoked.length,1);
    assert.equal(invoked[0].payload.ownerSessionKey,clean.sessionKey);
    assert.equal(invoked[0].payload.approveCatchUp,true);
    assert.ok(!calls.some(c=>c.actionId==="restore-checkout"),"choosing catch-up does not restore another row");
  }finally{view.dispose();nextResult=undefined;}
});

test("blocked repository alternatives remain visible and cannot dispatch", async()=>{
 const step={step:"follow-pr",by:"agent",skill:"wtc-follow",key:"api:follow:head",reason:"Inspect PR progress",available:true};
 const r=repo("api",{next:step,choices:{actions:[step,{step:"review",by:"agent",skill:"wtc-local-review",key:"api:review:head",available:false,blocked:"Independent review adapter unavailable"}]}});
 const {host,view}=await mount("panel",collection([r]));
 try{const menu=[...host.all()].find(n=>n.ariaLabel==="Actions for api");const blocked=menu.children.find(n=>n.ariaLabel==="Run independent review");assert.ok(blocked.disabled);assert.match(blocked.textContent,/adapter unavailable/);calls.length=0;await blocked.onclick();assert.equal(calls.length,0);}finally{view.dispose();}
});

test("already dispatched repository steps are disabled in the alternative menu", async()=>{
 const step={step:"follow-pr",by:"agent",skill:"wtc-follow",key:"api:follow:head",reason:"Inspect PR progress",available:true};
 const r=repo("api",{next:step,choices:{actions:[step]}});
 const {host,view}=await mount("panel",collection([r]));
 try{
   nextResult={ok:true,result:{performed:false,repo:r}};
   let menu=[...host.all()].find(n=>n.ariaLabel==="Actions for api");
   const main=[...host.all()].find(n=>n.className?.includes("wtc-primary-action")&&n.textContent==="Check PR progress");
   await main.onclick();for(let i=0;i<6;i++)await settle();
   menu=[...host.all()].find(n=>n.ariaLabel==="Actions for api");const sent=menu.children.find(n=>n.ariaLabel==="Check PR progress");
   assert.ok(sent.disabled);assert.match(sent.textContent,/Already sent/);
   calls.length=0;await sent.onclick();assert.equal(calls.length,0);
 }finally{view.dispose();nextResult=undefined;}
});

for(const kind of ["composer","panel"]) test(`responsive ${kind} actions surface available choices and keep overflow left`,async()=>{
 const observers=[];globalThis.ResizeObserver=class{constructor(fn){this.fn=fn;observers.push(this)}observe(){}disconnect(){}};
 const primary={step:"follow-pr",by:"agent",skill:"wtc-follow",key:"api:follow",reason:"Inspect current PR",available:true};
 const fix={step:"fix-checks",by:"agent",skill:"wtc",key:"api:fix",reason:"Fix checks",available:true};
 const review={step:"address-review",by:"agent",skill:"wtc",key:"api:review",reason:"Address review",available:true};
 const blocked={step:"merge-pr",by:"person",key:"api:merge",available:false,blocked:"Approval required"};
 let view;
 try{
  const mounted=await mount(kind,collection([repo("api",{next:primary,choices:{actions:[primary,fix,review,blocked]}})]));view=mounted.view;const host=mounted.host;
  const resize=width=>{for(const o of observers)o.fn([{contentRect:{width}}])};
  resize(320);let row=[...host.all()].find(n=>n.className==="wtc-next-step");assert.equal(row.children[0].className,"wtc-action-menu");assert.equal(row.children.at(-1).textContent,"Check PR progress");assert.equal(row.children.filter(n=>n.className?.includes("wtc-inline-action")).length,0);
  resize(520);row=[...host.all()].find(n=>n.className==="wtc-next-step");assert.equal(row.children.filter(n=>n.className?.includes("wtc-inline-action")).length,1);assert.equal(row.children.at(-2).textContent,"Fix checks");
  resize(1100);row=[...host.all()].find(n=>n.className==="wtc-next-step");assert.equal(row.children.filter(n=>n.className?.includes("wtc-inline-action")).length,2);assert.deepEqual(row.children.slice(1,-1).map(n=>n.textContent),["Address review","Fix checks"]);assert.equal(row.children.at(-1).textContent,"Check PR progress");
  const menu=row.children[0].children.find(n=>n.role==="menu");assert.deepEqual(menu.children.map(n=>n.ariaLabel),["Open pull request"]);assert.ok(menu.children[0].disabled);
  calls.length=0;resize(320);assert.equal(calls.length,0,"resizing never dispatches an action");
 }finally{view?.dispose();delete globalThis.ResizeObserver;}
});

const localChangeButton = host => [...host.all()].find(n => n.tagName === "BUTTON" && n.className?.includes("wtc-local-change") && !n.className.includes("wtc-column-commit"));
const commitColumnButton = host => [...host.all()].find(n => n.className?.includes("wtc-column-commit"));

test("changed-files cells share pending feedback, reject duplicates and require observed commits for success", async () => {
  const r = repo("site", {dirty:1,unpublished:0});
  const card = await mount("composer", collection([r]));
  const panel = await mount("panel", collection([r]), undefined, card.context.props.sessionKey);
  let release;
  try {
    controlledSend = new Promise(resolve => {release=resolve;});calls.length=0;
    const work = localChangeButton(card.host).onclick({preventDefault(){},stopPropagation(){}});
    await settle();
    assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
    assert.equal(localChangeButton(panel.host).attributes["aria-busy"],"true","other surface sees the same pending cell");
    await localChangeButton(panel.host).onclick({preventDefault(){},stopPropagation(){}});
    assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"pending click does not resend");
    release({runId:"commit-run"});await work;await settle();
    assert.match(localChangeButton(card.host).title,/Sent to conversation/);
    assert.doesNotMatch(localChangeButton(card.host).textContent,/✓/,"handoff receipt is not success");
    collections.set(card.context.props.sessionKey,collection([repo("site",{dirty:0,unpublished:1,ahead:1})]));
    await [...card.host.all()].find(n=>n.tagName==="BUTTON"&&(n.title==="Refresh"||/^Updated .*Refresh/.test(n.title))).onclick({preventDefault(){},stopPropagation(){}});await settle();
    assert.match(localChangeButton(card.host).textContent,/✓/);
    assert.match(localChangeButton(panel.host).textContent,/✓/);
    assert.equal(calls.some(c=>/publish|confirm/.test(c.method??"")),false,"commit does not publish");
  } finally {release?.({runId:"cleanup"});controlledSend=undefined;card.view.dispose();panel.view.dispose();}
});

test("a cleared working tree without new local commits does not earn a commit checkmark", async () => {
 const r=repo("site",{dirty:1,unpublished:0});const {host,view,context}=await mount("panel",collection([r]));
 try {
  await localChangeButton(host).onclick();
  collections.set(context.props.sessionKey,collection([repo("site",{dirty:0,unpublished:0})]));
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&(n.title==="Refresh"||/^Updated .*Refresh/.test(n.title))).onclick({preventDefault(){},stopPropagation(){}});await settle();
  assert.match(localChangeButton(host).textContent,/\?/);
  assert.doesNotMatch(localChangeButton(host).textContent,/✓/);
 }finally{view.dispose();}
});

test("the changes-column control sends one bounded group request and excludes clean repositories", async () => {
 const {host,view}=await mount("panel",collection([repo("api",{dirty:2}),repo("site",{dirty:1}),repo("clean")]));
 try {
  calls.length=0;await commitColumnButton(host).onclick();await settle();
  const sent=calls.filter(c=>c.method==="sessions.send");assert.equal(sent.length,1);
  assert.match(sent[0].message,/eligible repositories only: api, site/);
  assert.doesNotMatch(sent[0].message,/clean/);
  assert.match(sent[0].message,/Publication and follow-up actions are separate/);
  assert.equal(commitColumnButton(host).disabled,true);
 }finally{view.dispose();}
});

test("a blocked commit stays a read-only fact and a failed request offers a retry in the same cell", async () => {
 const step={step:"commit",by:"agent",key:"blocked-commit",reason:"Save changes",available:false,blocked:"Owner is busy"};
 const blocked=await mount("panel",collection([repo("blocked",{dirty:1,next:step,choices:{actions:[step]}})]));
 try {calls.length=0;assert.equal(localChangeButton(blocked.host).disabled,true);await localChangeButton(blocked.host).onclick();assert.equal(calls.length,0);assert.match(localChangeButton(blocked.host).title,/Owner is busy/);}finally{blocked.view.dispose();}
 const active=await mount("panel",collection([repo("site",{dirty:1})]));
 try {
  failing.add("plugins.sessionAction");await localChangeButton(active.host).onclick();await settle();
  assert.match(localChangeButton(active.host).title,/Commit request failed/);assert.equal(localChangeButton(active.host).disabled,false);
  failing.delete("plugins.sessionAction");calls.length=0;await localChangeButton(active.host).onclick();await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
 }finally{failing.delete("plugins.sessionAction");active.view.dispose();}
});

test("partial commit progress keeps the dirty count with unconfirmed feedback", async () => {
 const {host,view,context}=await mount("panel",collection([repo("site",{dirty:3,unpublished:0})]));
 try {
  await localChangeButton(host).onclick();
  collections.set(context.props.sessionKey,collection([repo("site",{dirty:1,unpublished:1})]));
  await titled(host,"Refresh").onclick({preventDefault(){},stopPropagation(){}});await settle();
  assert.doesNotMatch(localChangeButton(host).textContent,/✓/);
  assert.match(localChangeButton(host).textContent,/1/);
  assert.match(localChangeButton(host).textContent,/\?/);
  assert.match(localChangeButton(host).title,/Some local commits observed; request outcome unconfirmed/);
  assert.equal(localChangeButton(host).attributes["aria-busy"],undefined);
  assert.equal(localChangeButton(host).disabled,false);
 }finally{view.dispose();}
});

test("a pending commit times out to an honest unknown result instead of spinning forever", async () => {
 const set=globalThis.setTimeout;let expire;
 globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expire=fn,{unref(){}}):set(fn,delay,...args);
 const {host,view}=await mount("panel",collection([repo("site",{dirty:1})]));
 try {
  await localChangeButton(host).onclick();assert.ok(expire);
  expire();await settle();
  assert.match(localChangeButton(host).textContent,/\?/);
  assert.match(localChangeButton(host).title,/No commit observed yet/i);
  calls.length=0;await localChangeButton(host).onclick();await settle();
  assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,"unknown result opens details rather than blindly resending");
 }finally{globalThis.setTimeout=set;view.dispose();}
});

test("sparse facts use one line at intermediate widths and observed columns stay reserved", async () => {
 const observers=[];globalThis.ResizeObserver=class{constructor(fn){this.fn=fn;observers.push(this)}observe(){}disconnect(){}};
 try { for(const kind of ["composer","panel"]) {
  const start=observers.length;const data=collection([repo("agent-harness"),repo("site",{dirty:1})]);
  const {host,view,context}=await mount(kind,data);
  const resize=width=>observers.slice(start).forEach(o=>o.fn([{contentRect:{width}}]));
  const refresh=async()=>{await [...host.all()].find(n=>n.tagName==="BUTTON"&&(n.title==="Refresh"||/^Updated .*Refresh/.test(n.title))).onclick({preventDefault(){},stopPropagation(){}});await settle();};
  try {
   resize(360);assert.deepEqual(tables(host)[0][0],["Repository","Next"],"a 13-character name folds the table rather than being cut");
   resize(440);assert.deepEqual(tables(host)[0][0],["Repository","Branch","Changes","Next"]);
   assert.equal([...host.all()].some(n=>n.className==="wtc-repo-facts"),false);
   const tracks=[...host.all()].find(n=>n.className==="wtc-change-slots").style.cssText;
   collections.set(context.props.sessionKey,collection([repo("agent-harness"),repo("site",{dirty:0})]));await refresh();
   assert.equal([...host.all()].find(n=>n.className==="wtc-change-slots").style.cssText,tracks,"clearing facts does not collapse the observed columns");
   collections.set(context.props.sessionKey,busy);await refresh();
   assert.deepEqual(tables(host)[0][0],["Repository","Next"],"a PR and more facts need folding at the same width");
   resize(560);assert.deepEqual(tables(host)[0][0],["Repository","Branch","Changes","Pull request","Next"]);
   calls.length=0;resize(440);resize(560);assert.equal(calls.length,0,"layout changes never dispatch actions");
  }finally{view.dispose();}
 }}finally{delete globalThis.ResizeObserver;}
});

test("pending commit choices do not create a second disabled action menu", async () => {
 const step={step:"commit",by:"agent",skill:"wtc",key:"site:commit",reason:"Save changes",available:true};
 const r=repo("site",{dirty:1,next:step,choices:{actions:[step]}});const {host,view}=await mount("panel",collection([r]));
 let release;try {
  calls.length=0;nextResult={ok:true,result:{performed:false,repo:r}};controlledSend=new Promise(resolve=>release=resolve);
  const running=localChangeButton(host).onclick();await settle();
  assert.equal([...host.all()].filter(n=>n.className==="wtc-action-menu"&&/Actions for site/.test(n.textContent)).length,0);
  release({runId:"commit"});await running;
 }finally{release?.({runId:"cleanup"});controlledSend=undefined;nextResult=undefined;view.dispose();}
});

test("a planner-routed commit can open its unconfirmed result even though redispatch is blocked", async () => {
 const set=globalThis.setTimeout;let expire;
 globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expire=fn,{unref(){}}):set(fn,delay,...args);
 const step={step:"commit",by:"agent",skill:"wtc",key:"site:commit",reason:"Save changes",available:true};
 const r=repo("site",{dirty:1,next:step,choices:{actions:[step]}});const {host,view}=await mount("panel",collection([r]));
 try {
  nextResult={ok:true,result:{performed:false,repo:r}};
  await localChangeButton(host).onclick();expire();await settle();
  assert.equal(localChangeButton(host).disabled,false,"reading an outcome is distinct from redispatching");
  calls.length=0;await localChangeButton(host).onclick();await settle();
  assert.equal(calls.some(c=>c.method==="sessions.send"||c.actionId==="next"),false);
 }finally{nextResult=undefined;globalThis.setTimeout=set;view.dispose();}
});

for (const kind of ["composer", "panel"]) test(`${kind} catch-up focus previews only eligible rows without dispatch`, async () => {
  const step = {step:"catch-up",by:"wtc",approve:"agent",command:["wtc","catch-up"],key:"preview-catch",reason:"Preserve edits",available:true};
  const data = collection([repo("api",{behind:2,next:step,choices:{actions:[step]}}),repo("site",{behind:5,dirty:1,next:step,choices:{actions:[step,{step:"commit",by:"agent",key:"preview-commit",available:true}]}}),repo("blocked",{behind:3,dirty:1,next:{step:"commit",by:"agent",key:"blocked-commit"},choices:{actions:[{step:"commit",by:"agent",key:"blocked-commit",available:true}]}})]);
  const {host,view} = await mount(kind,data);
  try {
    const button = [...host.all()].find(n=>n.tagName==="BUTTON"&&/^Catch up all 2 eligible/.test(n.title));
    assert.ok(button);calls.length=0;
    for(const fn of button.listeners.focus??[])fn();
    const cells=[...host.all()].filter(n=>n.attributes["data-repo-session"]);
    assert.ok(cells.length>0);
    for(const cell of cells)assert.equal(cell.attributes["data-action-preview"],String(cell.attributes["data-repo-session"]!==data.repos[2].sessionKey));
    assert.equal(calls.length,0,"preview is read-only");
    for(const fn of button.listeners.blur??[])fn();
    assert.ok(cells.every(n=>n.attributes["data-action-preview"]==="false"));
  }finally{view.dispose();}
});

test("unconfirmed action details offer one diagnostic handoff without retrying", async()=>{
  const set=globalThis.setTimeout;let expire;
  globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expire=fn,{unref(){}}):set(fn,delay,...args);
  const {host,view}=await mount("panel",collection([repo("site",{dirty:1})]));
  try {
    await localChangeButton(host).onclick();expire();await settle();calls.length=0;
    const help=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Ask agent for help");assert.ok(help);
    await help.onclick();await settle();
    const sent=calls.filter(c=>c.method==="sessions.send");assert.equal(sent.length,1);assert.match(sent[0].message,/diagnosis, not a retry/);assert.match(sent[0].message,/gateway worktree or the sandbox/);
    assert.equal(calls.some(c=>c.actionId==="catch-up"||c.actionId==="next"),false);
    const requested=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Help requested");assert.ok(requested?.disabled);
  }finally{globalThis.setTimeout=set;view.dispose();}
});

for (const message of [
  "local changes need recovery after catch-up; their complete copy is retained",
  "local changes still need recovery from a saved copy",
  "a merge still in progress; local changes are safe in a saved copy",
  "cannot fetch main from origin",
]) test(`direct catch-up recovery routing: ${message}`,async()=>{
  const old=catchUpResult;
  const {host,view,context}=await mount("panel",collection([repo("api",{behind:1})]));
  try {
    catchUpResult={ok:true,result:{code:1,message}};calls.length=0;
    const button=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.title?.startsWith("1 new on main. Catch up locally"));assert.ok(button);
    await button.onclick();await settle();
    const sent=calls.filter(c=>c.method==="sessions.send");
    if(message.startsWith("cannot fetch"))assert.equal(sent.length,0,"transport failures are not recovery tasks");
    else {assert.equal(sent.length,1);assert.equal(sent[0].key,context.props.sessionKey);assert.match(sent[0].message,/could not restore|recover/);assert.match(sent[0].message,/Do not reapply/);assert.doesNotMatch(readable(host),/api.*Completed/);}
  }finally{catchUpResult=old;view.dispose();}
});

for (const route of ["direct", "batch", "resolve"]) for (const kind of ["composer", "panel"]) for (const phase of ["pending", "unconfirmed"]) test(`${route}/${kind}/${phase} recovery settles only from its exact native receipt`, async () => {
  const nativeSet=globalThis.setTimeout,expirations=[];globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expirations.push(fn),{unref(){}}):nativeSet(fn,delay,...args);
  const original = catchUpResult;
  const ref = `refs/wtc-catch-up/${"a".repeat(40)}-123`;
  const step = {step:route === "resolve" ? "resolve" : "catch-up",by:route === "resolve" ? "agent" : "wtc",...(route === "resolve" ? {skill:"wtc-catch-up"} : {command:["wtc","catch-up"]}),key:"api:recovery:1",reason:"Recover local edits"};
  const r = repo("api",{path:"/state/worktrees/api/test",behind:1,...(route === "direct" ? {} : {next:step,choices:{actions:[{...step,available:true}]}}),...(route === "resolve" ? {catchUpRecovery:ref} : {})});
  const {host,view,context}=await mount(kind,collection([r]),undefined,undefined,{focus:"activity"});
  const key=context.props.sessionKey;
  const other=await mount(kind==="panel"?"composer":"panel",collection([r]),undefined,key,{focus:"activity"});
  const refresh=async()=>{await [...host.all()].find(n=>n.tagName==="BUTTON"&&(n.title==="Refresh"||/^Updated .*Refresh/.test(n.title))).onclick({preventDefault(){},stopPropagation(){}});await settle();};
  const detailHost=kind==="panel"?host:other.host;
  const log=()=>[...detailHost.all()].find(n=>n.className==="wtc-activity-log");
  const expand=async()=>{const b=[...detailHost.all()].find(n=>n.tagName==="BUTTON"&&/^Earlier activity/.test(n.textContent));if(b){await b.onclick();await settle();}};
  try {
    calls.length=0;
    if(route==="direct") {
      catchUpResult={ok:true,result:{code:1,message:"restoration stopped",json:{ok:false,data:{recoveryRequired:true,recoveryRef:ref}}}};
      await [...host.all()].find(n=>n.tagName==="BUTTON"&&n.title?.startsWith("1 new on main. Catch up locally")).onclick();await settle();
    } else if(route==="batch") {
      const resolve={...step,step:"resolve",by:"agent",skill:"wtc-catch-up",key:"api:recovery:2"};
      const fresh={...r,next:resolve,catchUpRecovery:ref,choices:{actions:[{...resolve,available:true}]}};
      nextResult=({payload})=>{
        if(payload.key===step.key){collections.set(key,collection([fresh]));return {ok:true,result:{performed:true,repo:r,code:1,message:"restoration stopped",json:{ok:false,data:{recoveryRequired:true,recoveryRef:ref}}}};}
        return {ok:true,result:{repo:fresh}};
      };
      await chooseSteps(host);await clickText(host,"Select suggested");await clickText(host,"Run selected (1)");
    } else {
      nextResult={ok:true,result:{repo:r}};
      await [...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Resolve conflicts").onclick();await settle();
    }
    const sends=calls.filter(c=>c.method==="sessions.send");assert.equal(sends.length,1);assert.match(sends[0].message,/openclaw-recovery\.md/);assert.ok(sends[0].message.includes(ref));
    if(phase==="unconfirmed")await expireRequests(expirations);
    assert.doesNotMatch(log().textContent,/· (Catch up|Resolve conflicts)Done/);
    const receipt={kind:"taba.catch-up-recovery-completed/v1",recoveryRef:ref,head:"b".repeat(40),indexTree:"c".repeat(40),completedAt:new Date().toISOString()};
    for(const changed of [
      {catchUpRecoveryCompleted:undefined},
      {catchUpRecoveryCompleted:{...receipt,kind:"unverified"}},
      {catchUpRecoveryCompleted:{...receipt,head:"not-a-head"}},
      {error:"checkout unavailable"},
      {catchUpRecoveryCompleted:{...receipt,recoveryRef:ref+"9"}},
      {path:"/state/worktrees/api/other"},
      {sessionKey:"agent:main:owner:different"},
      {catchUpRecovery:ref},
      {catchUpRecoveryError:"unreadable active marker"},
    ]) {
      collections.set(key,collection([{...r,behind:0,catchUpRecovery:undefined,catchUpRecoveryCompleted:receipt,...changed}]));await refresh();await expand();
      assert.doesNotMatch(log().textContent,/· (Catch up|Resolve conflicts)Done/,"a different operation/copy or absent evidence must remain pending");
    }
    const commit={step:"commit",by:"agent",skill:"wtc",key:"api:after-recovery",available:true};
    collections.set(key,collection([{...r,behind:0,dirty:1,catchUpRecovery:undefined,catchUpRecoveryCompleted:receipt,next:commit,choices:{actions:[commit]}}]));await refresh();await expand();
    assert.match(log().textContent,/local edits recovered; backup retained/);
    assert.match(log().textContent,/Changes remain uncommitted/);
    assert.match(log().textContent,/· (Catch up|Resolve conflicts)Done/);
    assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"completion neither retries nor dispatches another step");
    for(const surface of [host,other.host]) assert.equal(localChangeButton(surface).disabled,false,"exact receipt releases the matching reservation on both surfaces");
    await expireRequests(expirations);await expand();
    assert.match(log().textContent,/local edits recovered; backup retained/);
    assert.doesNotMatch(log().textContent,/Action outcome unconfirmed/,"the old timer cannot regress verified completion");
    for(const surface of [host,other.host]) assert.equal(localChangeButton(surface).disabled,false);
  } finally {catchUpResult=original;nextResult=undefined;view.dispose();other.view.dispose();globalThis.setTimeout=nativeSet;}
});

for (const kind of ["composer","panel"]) test(`${kind} catch-up and group commit cannot race an unresolved local commit`,async()=>{
 const set=globalThis.setTimeout;let expire,release;
 globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expire=fn,{unref(){}}):set(fn,delay,...args);
 const step={step:"catch-up",by:"wtc",key:"race:catch",available:true};
 const commit={step:"commit",by:"agent",skill:"wtc",key:"race:commit",available:true};
 const r=repo("site",{dirty:1,behind:3,next:step,choices:{actions:[step,commit]}});
 const {host,view}=await mount(kind,collection([r]));
 try {
  nextResult={ok:true,result:{performed:false,repo:{...r,next:commit}}};
  controlledSend=new Promise(resolve=>release=resolve);calls.length=0;
  const running=localChangeButton(host).onclick();await settle();
  const down=()=>[...host.all()].find(n=>n.tagName==="BUTTON"&&/^3 new on/.test(n.title));
  assert.ok(down()?.disabled,"per-row catch-up disabled while commit dispatches");
  release({runId:"commit"});await running;await settle();
  assert.ok(down()?.disabled,"per-row catch-up disabled while awaiting commit");
  expire();await settle();
  assert.ok(down()?.disabled,"a timeout does not cancel the outstanding commit");
  assert.ok(commitColumnButton(host).disabled,"group commit cannot resend an unconfirmed request");
  calls.length=0;await localChangeButton(host).onclick();await settle();
  assert.equal(calls.some(c=>c.method==="sessions.send"||c.actionId==="catch-up"||c.actionId==="next"),false,"outcome inspection is read-only");
 }finally{release?.({runId:"cleanup"});controlledSend=undefined;nextResult=undefined;globalThis.setTimeout=set;view.dispose();}
});

test("a person can release an unconfirmed no-commit request without retrying or claiming success",async()=>{
 const set=globalThis.setTimeout;let expire;
 globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expire=fn,{unref(){}}):set(fn,delay,...args);
 const commit={step:"commit",by:"agent",skill:"wtc",key:"release:commit",available:true};
 const catchup={step:"catch-up",by:"wtc",key:"release:catch",available:true};
 const r=repo("site",{dirty:1,behind:3,next:commit,choices:{actions:[commit,catchup]}});
 const {host,view}=await mount("panel",collection([r]));
 try {
  nextResult={ok:true,result:{performed:false,repo:r}};
  await localChangeButton(host).onclick();expire();await settle();calls.length=0;
  const release=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="I checked: request has finished");assert.ok(release);
  await release.onclick();await settle();assert.equal(calls.length,0,"acknowledgement dispatches nothing");
  assert.doesNotMatch(localChangeButton(host).textContent,/✓/);
  assert.equal(localChangeButton(host).disabled,false);
  assert.equal([...host.all()].find(n=>n.tagName==="BUTTON"&&/^3 new on/.test(n.title)).disabled,false);
  await localChangeButton(host).onclick();await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"new explicit request can be sent after release");
 }finally{nextResult=undefined;globalThis.setTimeout=set;view.dispose();}
});

for (const kind of ["composer", "panel"]) test(`${kind} recovery and planner guards cover every commit control`, async () => {
  const commit = {step:"commit",by:"agent",skill:"wtc",key:"guard:commit",available:true};
  const resolve = {step:"resolve",by:"agent",skill:"wtc",key:"guard:resolve",available:true,reason:"Verify local changes recovery"};
  for (const fields of [
    {catchUpRecovery:"refs/wtc-catch-up/"+"a".repeat(40)+"-1"},
    {catchUpRecoveryError:"invalid marker"}, {inProgress:"merge"}, {conflicted:1},
    {choices:{actions:[]}}, {next:resolve},
    {next:resolve,choices:{actions:[resolve,{...commit,available:false,blocked:"Recovery is unfinished"}]}},
    {next:commit,choices:{actions:[{...commit,available:false,blocked:"Recovery is unfinished"}]}},
    {next:commit,choices:{actions:[commit]},catchUpRecoveryError:"invalid marker"},
  ]) {
    const {host,view}=await mount(kind,collection([repo("site",{dirty:1,...fields})]));
    try {
      const cell=localChangeButton(host);
      assert.ok(cell.disabled,JSON.stringify(fields));
      assert.ok(commitColumnButton(host).disabled,"group excludes blocked repository");
      const menu=[...host.all()].find(n=>n.ariaLabel==="Actions for site");
      const option=menu&&[...menu.all()].find(n=>n.ariaLabel==="Commit changes");
      if(option) assert.ok(option.disabled,"menu shows commit as unavailable");
      assert.equal([...host.all()].some(n=>n.tagName==="BUTTON"&&n.textContent==="Commit changes"&&!n.disabled),false,"header/inline do not enable commit");
      calls.length=0;
      // Even retained callbacks cannot bypass the dispatch guard.
      await cell.onclick();await option?.onclick();await commitColumnButton(host).onclick();
      assert.equal(calls.some(c=>c.method==="sessions.send"||c.actionId==="next"),false);
      if(fields.next===resolve) assert.ok([...host.all()].some(n=>n.tagName==="BUTTON"&&n.textContent==="Resolve conflicts"&&!n.disabled),"recovery help remains available");
    } finally {view.dispose();}
  }
});

for (const kind of ["composer", "panel"]) for (const group of [false,true]) test(`${kind} ${group?"group":"single"} commit rechecks recovery before a handoff`,async()=>{
  const r=repo("site",{dirty:1,path:"/state/worktrees/site/task"});
  const {host,view,context}=await mount(kind,collection([r]));
  try {
    const oldControl=group?commitColumnButton(host):localChangeButton(host);
    collections.set(context.props.sessionKey,collection([{...r,catchUpRecoveryError:"marker appeared after rendering"}]));
    calls.length=0;await oldControl.onclick();await settle();
    assert.equal(calls.some(c=>c.method==="sessions.send"||c.actionId==="next"),false,"fresh refusal sends no mutation request");
    assert.match(localChangeButton(host).title,/recovery/i);
  }finally{view.dispose();}
});

test("pending commit reservations survive A to B to A and remain shared with the sidebar",async()=>{
  const a=`agent:main:navigation-a:${++sessions}`, b=`agent:main:navigation-b:${++sessions}`;
  const ownerA=`agent:main:collection-a:${sessions}`,ownerB=`agent:main:collection-b:${sessions}`;
  const r=repo("site",{dirty:1,path:"/state/worktrees/site/a"});
  const dataA={...collection([r]),collection:{sessionKey:ownerA,label:"Task A"}};
  const dataB={...collection([{...r,path:"/state/worktrees/site/b"}]),collection:{sessionKey:ownerB,label:"Task B"}};
  const card=await mount("composer",dataA,undefined,a);
  const panel=await mount("panel",dataA,undefined,ownerA);
  collections.set(b,dataB);
  let release;
  try {
    controlledSend=new Promise(resolve=>release=resolve);calls.length=0;
    const running=localChangeButton(card.host).onclick();await settle();
    assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
    assert.equal(localChangeButton(panel.host).attributes["aria-busy"],"true","sidebar shares the active request");
    release({runId:"commit-a"});await running;await settle();
    card.view.update({...card.context,props:{...card.context.props,sessionKey:b}});await settle();
    assert.equal(localChangeButton(card.host).attributes["aria-busy"],undefined,"B with the same repo session key is not reserved by A");
    assert.equal(localChangeButton(card.host).disabled,false);
    assert.equal(localChangeButton(panel.host).attributes["aria-busy"],"true","A remains visibly pending in its sidebar");
    assert.ok(commitColumnButton(panel.host).disabled);
    await localChangeButton(panel.host).onclick();await settle();
    assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"switching a surface cannot release another surface's reservation");
    card.view.update(card.context);await settle();
    assert.equal(localChangeButton(card.host).attributes["aria-busy"],"true","returning to A restores pending feedback");
    assert.match(localChangeButton(card.host).title,/reserved across views/);
    await localChangeButton(card.host).onclick();await settle();
    assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"returning opens details without resending");
  }finally{release?.({runId:"cleanup"});controlledSend=undefined;card.view.dispose();panel.view.dispose();}
});


test("pending commit remains reserved after partial progress",async()=>{
 const {host,view,context}=await mount("panel",collection([repo("site",{dirty:3,unpublished:0})]));
 try{
  await localChangeButton(host).onclick();
  collections.set(context.props.sessionKey,collection([repo("site",{dirty:1,unpublished:1})]));
  await titled(host,"Refresh").onclick({preventDefault(){},stopPropagation(){}});await settle();
  calls.length=0;await localChangeButton(host).onclick();await settle();
  assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,"partial progress does not prove the first request has finished");
  const release=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="I checked: request has finished");assert.ok(release);
  await release.onclick();await settle();
  assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,"acknowledgement alone never retries");
  await localChangeButton(host).onclick();await settle();
  assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"a new explicit request is possible after checking completion");
 }finally{view.dispose();}
});

test("a provider publication refusal remains visible when no commit request is pending",async()=>{
 for(const kind of ["composer","panel"]){
  personal={state:"connected",account:{id:1,login:"octo"},generation:"g1"};
  const previous=githubPublishResult;
  githubPublishResult={status:"blocked",message:"The managed branch cannot publish yet. Review and commit its intended changes first."};
  const {host,view}=await mount(kind,collection([repo("site",{dirty:14,unpublished:1})]));
  try{
   calls.length=0;
   await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^14 uncommitted files and 1 commit to publish/.test(n.title)).onclick();await settle();
   assert.equal(calls.find(c=>c.method==="wtc.github.publish").sessionKey,"agent:main:owner:site");
   assert.ok([...host.all()].some(n=>(n.role??n.attributes.role)==="alert"&&/site: blocked/.test(n.ariaLabel??n.textContent)));
   assert.match(readable(host),/Review and commit its intended changes first/);
  }finally{view.dispose();personal=null;githubPublishResult=previous;}
 }
});
test("captured publication confirmation respects a pending commit",async()=>{
 bitbucket={user:"ada@example.com",name:"Ada"};
 const {host,view}=await mount("panel",collection([repo("site",{forge:"bitbucket",dirty:1,unpublished:1})]));
 try{
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^1 commit.*to push/.test(n.title)).onclick();await settle();
  const confirm=[...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Confirm push");assert.ok(confirm);
  await localChangeButton(host).onclick();await settle();calls.length=0;
  await confirm.onclick();await settle();
  assert.equal(calls.filter(c=>c.actionId==="publish-confirm").length,0,"stale publication callback cannot race unresolved commit");
 }finally{view.dispose();bitbucket=undefined;}
});


test("an awaited publication cannot race a commit started from the other surface",async()=>{
 personal={state:"connected",account:{id:1,login:"octo"},generation:"g1"};
 const push={step:"push",by:"wtc",approve:"person",gateway:"github_publish",key:"race:push",available:true,reason:"Publish work"};
 const commit={step:"commit",by:"agent",skill:"wtc",key:"race:commit",available:true,reason:"Save changes"};
 const r=repo("site",{dirty:1,unpublished:1,next:push,choices:{actions:[push,commit]}});
 const card=await mount("composer",collection([r]));const panel=await mount("panel",collection([r]),undefined,card.context.props.sessionKey,{focus:"activity"});
 let release;
 try{
  nextResult=({payload})=>payload.key===push.key?new Promise(resolve=>release=resolve):{ok:true,result:{performed:false,repo:{...r,next:commit}}};
  const button=[...card.host.all()].find(n=>n.tagName==="BUTTON"&&n.className?.includes("wtc-action-control")&&n.textContent==="Push");assert.ok(button);
  const running=button.onclick();await settle();assert.ok(release);
  await localChangeButton(panel.host).onclick();await settle();calls.length=0;
  release({ok:true,result:{performed:false,repo:r}});await running;await settle();
  assert.equal(calls.some(c=>c.method==="wtc.github.publish"||c.method==="wtc.github.confirm"),false);
  assert.match(readable(panel.host),/repository action is unresolved/);
 }finally{release?.({ok:false,error:"cleanup"});card.view.dispose();panel.view.dispose();personal=null;nextResult=undefined;}
});


for(const kind of ["composer","panel"]) test(`${kind} chosen commit shares its outstanding reservation`,async()=>{
 const commit={step:"commit",by:"agent",skill:"wtc",key:"lifecycle:commit",available:true,reason:"Save intended changes"};
 const r=repo("site",{dirty:1,next:commit,choices:{actions:[commit]}});
 const first=await mount(kind,collection([r]));const second=await mount(kind==="composer"?"panel":"composer",collection([r]),undefined,first.context.props.sessionKey);
 try{
  nextResult={ok:true,result:{performed:false,repo:r}};
  await chooseSteps(first.host);await clickText(first.host,"Select suggested");await clickText(first.host,"Run selected (1)");await settle();calls.length=0;
  await localChangeButton(second.host).onclick();await settle();
  assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,"chosen commits must reserve the repository in the other surface");
 }finally{first.view.dispose();second.view.dispose();nextResult=undefined;}
});
test("acknowledgement in sidebar releases the original card too",async()=>{
 const original=globalThis.setTimeout;let expire;
 globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expire=fn,{unref(){}}):original(fn,delay,...args);
 const commit={step:"commit",by:"agent",skill:"wtc",key:"lifecycle:ack",available:true,reason:"Save intended changes"};
 const r=repo("site",{dirty:1,next:commit,choices:{actions:[commit]}});
 const card=await mount("composer",collection([r]));const panel=await mount("panel",collection([r]),undefined,card.context.props.sessionKey,{focus:"activity"});
 try{
  nextResult={ok:true,result:{performed:false,repo:r}};
  await localChangeButton(card.host).onclick();expire();await settle();
  const release=[...panel.host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="I checked: request has finished");assert.ok(release);await release.onclick();await settle();
  assert.equal(localChangeButton(card.host).disabled,false,"acknowledging from the other view cannot leave a local dispatch tombstone");
  calls.length=0;await localChangeButton(card.host).onclick();await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
 }finally{card.view.dispose();panel.view.dispose();nextResult=undefined;globalThis.setTimeout=original;}
});


for(const route of ["fact","group","selected"]) test(`${route} late validation cannot dispatch after shared acknowledgement`,async()=>{
 const original=globalThis.setTimeout;let expire,releaseRPC,firstRead=true;
 globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expire=fn,{unref(){}}):original(fn,delay,...args);
 const commit={step:"commit",by:"agent",skill:"wtc",key:"late:"+route,available:true,reason:"Save changes"};
 const r=repo("site",{dirty:1,next:commit,choices:{actions:[commit]}}),data=collection([r]);
 const card=await mount("composer",data);const panel=await mount("panel",data,undefined,card.context.props.sessionKey,{focus:"activity"});
 try{
  if(route==="selected"){
   nextResult=()=>firstRead?(firstRead=false,new Promise(resolve=>releaseRPC=resolve)):{ok:true,result:{performed:false,repo:r}};
   await chooseSteps(card.host);await clickText(card.host,"Select suggested");await clickText(card.host,"Run selected (1)");
  }else{
   controlledCollection=()=>firstRead?(firstRead=false,new Promise(resolve=>releaseRPC=resolve)):{ok:true,result:data};
   (route==="group"?commitColumnButton(card.host):localChangeButton(card.host)).onclick();await settle();
  }
  assert.ok(releaseRPC,"validation is held before dispatch");assert.equal(localChangeButton(panel.host).attributes["aria-busy"],"true","all routes reserve before awaiting validation");
  expire();await settle();
  const release=[...panel.host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="I checked: request has finished");assert.ok(release);await release.onclick();await settle();calls.length=0;
  releaseRPC({ok:true,result:route==="selected"?{performed:false,repo:r}:data});
  for(let i=0;i<8;i++)await settle();
  assert.equal(calls.some(c=>c.method==="sessions.send"),false,"late validation cannot revive an acknowledged request");
  assert.equal(localChangeButton(card.host).disabled,false);
 }finally{releaseRPC?.({ok:false,error:"cleanup"});for(let i=0;i<3;i++)await settle();controlledCollection=undefined;nextResult=undefined;card.view.dispose();panel.view.dispose();globalThis.setTimeout=original;}
});


test("inventory native catch-up must serialize with a commit from the other surface",async()=>{
 const prior=catchUpResult;let release;
 const commit={step:"commit",by:"agent",skill:"wtc",key:"native:commit",available:true,reason:"Save changes"};
 const down={step:"catch-up",by:"wtc",key:"native:catch",available:true,reason:"Merge base"};
 const r=repo("site",{dirty:1,behind:3,next:down,choices:{actions:[down,commit]}});
 const card=await mount("composer",collection([r]));const panel=await mount("panel",collection([r]),undefined,card.context.props.sessionKey);
 try{
  catchUpResult=new Promise(resolve=>release=resolve);nextResult={ok:true,result:{performed:false,repo:{...r,next:commit}}};
  const button=[...card.host.all()].find(n=>n.tagName==="BUTTON"&&/^3 new on/.test(n.title));assert.ok(button);button.onclick();await settle();
  calls.length=0;await localChangeButton(panel.host).onclick();await settle();
  assert.equal(calls.some(c=>c.method==="sessions.send"),false,"native Git mutation and explicit commit request cannot race across surfaces");
 }finally{release?.({ok:true,result:{code:0,json:{summary:"done"}}});for(let i=0;i<6;i++)await settle();card.view.dispose();panel.view.dispose();catchUpResult=prior;nextResult=undefined;}
});


test("a lost commit handoff response is unconfirmed and never an automatic retry",async()=>{
 const card=await mount("composer",collection([repo("site",{dirty:1})]));const panel=await mount("panel",collection([repo("site",{dirty:1})]),undefined,card.context.props.sessionKey,{focus:"activity"});
 try{
  failing.add("sessions.send");await localChangeButton(card.host).onclick();await settle();failing.delete("sessions.send");
  assert.match(localChangeButton(card.host).textContent,/\?/);assert.match(readable(panel.host),/outcome unconfirmed/);
  calls.length=0;await localChangeButton(panel.host).onclick();await localChangeButton(card.host).onclick();await settle();
  assert.equal(calls.some(c=>c.method==="sessions.send"),false);assert.ok([...panel.host.all()].some(n=>n.tagName==="BUTTON"&&n.textContent==="Ask agent for help"));
 }finally{failing.delete("sessions.send");card.view.dispose();panel.view.dispose();}
});


const chooseRenderedCommitSelection = async host => {
 await chooseSteps(host);
 const pickers=[...host.all()].filter(n=>n.tagName==="SELECT"&&n.children.some(o=>o.textContent==="Commit changes"));
 if(pickers.length){for(const picker of pickers){picker.value=picker.children.find(o=>o.textContent==="Commit changes").value;picker.onchange();await settle();}}
 else await clickText(host,"Select suggested");
 const run=[...host.all()].find(n=>n.tagName==="BUTTON"&&/^Run selected \(\d+\)$/.test(n.textContent));assert.ok(run,"selection is built from real offered commit steps");return run;
};
const renderedCommitControls = host => [...host.all()].filter(n=>n.tagName==="BUTTON"&&(n.className?.includes("wtc-local-change")||/^Commit changes(?: \d+)?$/.test(n.textContent)||n.ariaLabel==="Commit changes"));
test("rendered commit builders obey one lifecycle across surfaces and orderings",async t=>{
 const step={step:"commit",by:"agent",skill:"wtc",key:"matrix:commit",available:true,reason:"Save intended changes"};
 for(const mode of ["legacy","primary","secondary"])for(const count of [1,2])for(const kind of ["composer","panel"]){
  const planned=mode!=="legacy";
  const rows=Array.from({length:count},(_,i)=>{const commit={...step,key:step.key+i};const down={step:"catch-up",by:"wtc",key:"matrix:catch"+i,available:true,reason:"Merge base"};return repo("repo"+i,{dirty:3,unpublished:0,...(planned?{next:mode==="secondary"?down:commit,choices:{actions:mode==="secondary"?[down,commit]:[commit]}}:{})});});
  const probe=await mount(kind,collection(rows));const discovered=renderedCommitControls(probe.host).map(n=>({text:n.textContent,title:n.title,cls:n.className,aria:n.ariaLabel}));if(planned){const n=await chooseRenderedCommitSelection(probe.host);discovered.push({text:n.textContent,title:n.title,cls:n.className,aria:n.ariaLabel,selected:true});}probe.view.dispose();assert.ok(discovered.length>=3,"production builders expose their row/header/column/selection controls");
  for(const origin of count===1?(planned?["fact","group","selected"]:["fact","group"]):["group"])for(const descriptor of discovered)for(const phase of ["pending","accepted","partial","clean","unconfirmed","acknowledged","canceled"])for(const other of [false,true])await t.test(`${kind}/${mode}/${count}/${origin}/${descriptor.text}/${phase}/${other?"other":"same"}`,async()=>{
   const nativeSet=globalThis.setTimeout,expirations=[];globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expirations.push(fn),{unref(){}}):nativeSet(fn,delay,...args);
   const data=collection(rows),first=await mount(kind,data),second=await mount(kind==="composer"?"panel":"composer",data,undefined,first.context.props.sessionKey,{focus:"activity"});
   const key=first.context.props.sessionKey,target=other?second:first;
   let callback=descriptor.selected?await chooseRenderedCommitSelection(target.host):renderedCommitControls(target.host).find(n=>n.textContent===descriptor.text&&n.title===descriptor.title&&n.className===descriptor.cls&&n.ariaLabel===descriptor.aria);assert.ok(callback,"discovered production route exists on target surface");
   let release,operation;
   try{
    nextResult=({payload})=>{const r=collections.get(key).repos.find(r=>r.sessionKey===payload.ownerSessionKey),next=r?.choices?.actions.find(a=>a.available&&a.key===payload.key)??r?.next;return next&&next.key===payload.key?{ok:true,result:{performed:false,repo:{...r,next}}}:{ok:false,error:"Selection changed"};};
    if(phase==="pending")controlledSend=new Promise(resolve=>release=resolve);
    if(phase==="canceled"){
     if(origin==="selected"){const previous=nextResult;let read=true;nextResult=params=>read?(read=false,new Promise(resolve=>release=resolve)):previous(params);}
     else controlledCollection=()=>new Promise(resolve=>release=resolve);
    }
    operation=(origin==="selected"?await chooseRenderedCommitSelection(first.host):origin==="fact"?localChangeButton(first.host):commitColumnButton(first.host)).onclick();for(let i=0;i<4;i++)await settle();
    if(phase!=="pending"&&phase!=="canceled")await operation;
    if(phase==="partial"||phase==="clean"){
     collections.set(key,collection(rows.map(r=>({...r,dirty:phase==="partial"?1:0,unpublished:1,...(phase==="clean"?{next:undefined,choices:{actions:[]}}:{})}))));
     await [...first.host.all()].find(n=>n.tagName==="BUTTON"&&(n.title==="Refresh"||/^Updated .*Refresh/.test(n.title))).onclick({preventDefault(){},stopPropagation(){}});await settle();
    }
    if(phase==="unconfirmed"||phase==="acknowledged"){for(const expire of expirations)expire();await settle();}
    if(phase==="acknowledged"){
     // Every request in the original group is checked, from the other surface.
     const sidebar=kind==="panel"?first:second;const releases=[...sidebar.host.all()].filter(n=>n.tagName==="BUTTON"&&n.textContent==="I checked: request has finished");assert.equal(releases.length,count,"acknowledgement uses the production sidebar controls");for(const button of releases)await button.onclick();await settle();
    }
    if(phase==="canceled"){
     const resolve=release;controlledCollection=undefined;const away=`agent:main:matrix-away:${++sessions}`;collections.set(away,collection([repo("other")]));first.view.update({...first.context,props:{...first.context.props,sessionKey:away}});await settle();
     resolve({ok:true,result:origin==="selected"?{performed:false,repo:rows[0]}:data});await operation;for(let i=0;i<4;i++)await settle();first.view.update(first.context);await settle();
    }
    if(descriptor.selected&&["acknowledged","canceled"].includes(phase))callback=await chooseRenderedCommitSelection(target.host);
    calls.length=0;await callback.onclick();for(let i=0;i<6;i++)await settle();
    const sends=calls.filter(c=>c.method==="sessions.send");
    assert.equal(sends.length,["acknowledged","canceled"].includes(phase)?1:0,"only a new explicit request after a checked/known-unsent finish may dispatch");
    if(["pending","accepted","partial","unconfirmed"].includes(phase)){
     assert.ok(commitColumnButton(target.host).disabled,"all unresolved routes share the same reservation");
     assert.ok(localChangeButton(target.host).title.match(/conversation|unconfirmed|observed/i),"the fact retains diagnostic affordances");
    }
   }finally{controlledCollection=undefined;release?.({runId:"cleanup"});await operation;controlledSend=undefined;nextResult=undefined;first.view.dispose();second.view.dispose();globalThis.setTimeout=nativeSet;}
  });
 }
});

const expireRequests = async expirations => { for(const expire of expirations)expire();await settle(); };
const acknowledgeRequests = async host => {
 const buttons=[...host.all()].filter(n=>n.tagName==="BUTTON"&&n.textContent==="I checked: request has finished");
 assert.ok(buttons.length,"the actual Action log offers explicit acknowledgement");for(const b of buttons)await b.onclick();await settle();
};
for(const route of ["fact","group","selected"])for(const kind of ["composer","panel"])test(`${route}/${kind} acknowledgement while transport is pending releases original controls without reviving stale callbacks`,async()=>{
 const nativeSet=globalThis.setTimeout,expirations=[];globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expirations.push(fn),{unref(){}}):nativeSet(fn,delay,...args);
 const commit={step:"commit",by:"agent",skill:"wtc",key:"transport:"+route,available:true,reason:"Save changes"},r=repo("site",{dirty:1,next:commit,choices:{actions:[commit]}});
 const first=await mount(kind,collection([r])),second=await mount(kind==="panel"?"composer":"panel",collection([r]),undefined,first.context.props.sessionKey,{focus:"activity"});
 let release,running;
 try{
  calls.length=0;nextResult={ok:true,result:{performed:false,repo:r}};controlledSend=new Promise(resolve=>release=resolve);
  if(route==="selected"){const b=await chooseRenderedCommitSelection(first.host);running=b.onclick();}else running=(route==="fact"?localChangeButton(first.host):commitColumnButton(first.host)).onclick();
  for(let i=0;i<8;i++)await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
  await expireRequests(expirations);await acknowledgeRequests((kind==="panel"?first:second).host);
  controlledSend=undefined;calls.length=0;
  assert.equal(localChangeButton(first.host).disabled,false,"no local sending/batch flag can outlive shared acknowledgement");
  await localChangeButton(first.host).onclick();await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
  release({runId:"old-accepted"});await running;for(let i=0;i<8;i++)await settle();
  calls.length=0;await localChangeButton(second.host).onclick();await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,"old completion cannot release the newer owner's request");
 }finally{controlledSend=undefined;release?.({});await running;first.view.dispose();second.view.dispose();nextResult=undefined;globalThis.setTimeout=nativeSet;}
});

test("a branch or checkout observation never silently deletes a dispatched commit reservation",async()=>{
 const r=repo("site",{dirty:2,path:"/state/task/site",branch:"main"});const data=collection([r]);
 const card=await mount("composer",data),panel=await mount("panel",data,undefined,card.context.props.sessionKey,{focus:"activity"});
 try{
  await localChangeButton(card.host).onclick();
  for(const change of [{branch:"feature/task"},{path:"/state/replaced/site"}]){
   collections.set(card.context.props.sessionKey,collection([{...r,...change}]));await refreshButton(card.host).onclick({preventDefault(){},stopPropagation(){}});await settle();calls.length=0;
   await localChangeButton(panel.host).onclick();await settle();assert.equal(calls.some(c=>c.method==="sessions.send"),false,"new observations do not cancel real agent work");
  }
 }finally{card.view.dispose();panel.view.dispose();}
});

for(const kind of ["composer","panel"])for(const route of ["catch-up","worker-merge","worker-catch-up","worker-takeover","worker-discard"])for(const order of ["native-first","commit-first"])test(`${kind}/${route}/${order} shares admission across views and stale controls`,async()=>{
 const oldCatch=catchUpResult,nativeSet=globalThis.setTimeout,expirations=[];globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expirations.push(fn),{unref(){}}):nativeSet(fn,delay,...args);
 const down={step:"catch-up",by:"wtc",key:"ordering:catch",available:true,reason:"Merge base"},commit={step:"commit",by:"agent",skill:"wtc",key:"ordering:commit",available:true,reason:"Save changes"};
 const parent=repo("site",{dirty:1,behind:3,path:"/state/task/site",next:down,choices:{actions:[down,commit]}}),worker=repo("site",{sessionKey:"agent:main:owner:worker",path:"/state/worker/site",branch:"feature/worker",taskSessionKey:parent.sessionKey,taskBranch:parent.branch,toMerge:1,behind:2,dirty:route==="worker-takeover"?1:0,uncommitted:[{state:"only",path:"worker.md"}]});
 const data={...collection([parent]),subSessions:[{name:"helper",collection:"task--helper",repos:[worker]}]},first=await mount(kind,data),second=await mount(kind==="panel"?"composer":"panel",data,undefined,first.context.props.sessionKey,{focus:"activity"});
 let release,running,probe;
 try{
  nextResult=({payload})=>({ok:true,result:{performed:false,repo:{...parent,next:commit}}});
  const matcher=route==="catch-up"?/^3 new on/:route==="worker-merge"?/^1 commit on feature\/worker/:route==="worker-catch-up"?/^2 commits of the collection's/:route==="worker-takeover"?/^1 uncommitted file, compared/:/^Discard sub-session helper/;
  let button=[...first.host.all()].find(n=>n.tagName==="BUTTON"&&matcher.test(n.title));assert.ok(button,"route is discovered from the production worker/repository builders");
  if(route==="worker-discard"){
   await button.onclick();await settle();button=[...first.host.all()].find(n=>n.tagName==="BUTTON"&&/^Click again to discard/.test(n.title));assert.ok(button);
   // Discard reserves its worker checkout; probe commit on that exact owner.
   collections.set(first.context.props.sessionKey,{...data,repos:[{...worker,dirty:1}]});await refreshButton(second.host).onclick({preventDefault(){},stopPropagation(){}});await settle();
  }
  if(order==="commit-first"){
   await localChangeButton(second.host).onclick();calls.length=0;await button.onclick();await settle();
   assert.equal(calls.some(c=>c.actionId==="catch-up"||c.method==="sessions.delete"||c.method==="sessions.send"),false,"captured worker/native controls cannot bypass an outstanding commit");
  }else{
   if(route==="worker-takeover")controlledSend=new Promise(resolve=>release=resolve);
   else if(route==="worker-discard")controlledDelete=new Promise(resolve=>release=resolve);
   else catchUpResult=new Promise(resolve=>release=resolve);
   running=button.onclick();for(let i=0;i<4;i++)await settle();calls.length=0;
   probe=localChangeButton(second.host).onclick();await settle();assert.equal(calls.some(c=>c.method==="sessions.send"),false,"a native/worker mutation reserves the same checkout in the other view");
  }
 }finally{controlledSend=undefined;controlledDelete=undefined;nextResult=undefined;release?.({ok:true,result:{code:0,json:{summary:"done"}}});await running;await probe;for(let i=0;i<4;i++)await settle();first.view.dispose();second.view.dispose();catchUpResult=oldCatch;globalThis.setTimeout=nativeSet;}
});

const refreshButton = host => [...host.all()].find(n=>n.tagName==="BUTTON"&&(n.title==="Refresh"||/^Updated .*Refresh/.test(n.title)));

const requestClock = () => {
 const native=globalThis.setTimeout,expirations=[];
 globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expirations.push(fn),{unref(){}}):native(fn,delay,...args);
 return {expirations,restore:()=>{globalThis.setTimeout=native;}};
};

for(const kind of ["composer","panel"])for(const route of ["catch-up","selected","worker-merge"])test(`${kind}/${route} late native conflict cannot hand off after acknowledgement or release a new request`,async()=>{
 const clock=requestClock(),oldCatch=catchUpResult;
 const commit={step:"commit",by:"agent",skill:"wtc",key:"late-native:commit",available:true,reason:"Save changes"},down={step:"catch-up",by:"wtc",command:["wtc","catch-up"],key:"late-native:catch",available:true,reason:"Merge base"};
 const r=repo("site",{dirty:1,behind:3,next:down,choices:{actions:[down,commit]}}),worker=repo("site",{sessionKey:"agent:main:worker:site",branch:"feature/worker",toMerge:1,taskSessionKey:r.sessionKey});
 const data={...collection([r]),subSessions:[{name:"helper",collection:"task--helper",repos:[worker]}]},first=await mount(kind,data),second=await mount(kind==="panel"?"composer":"panel",data,undefined,first.context.props.sessionKey,{focus:"activity"});
 let release,running,read=true;
 try{
  nextResult=({payload})=>route==="selected"&&read&&payload.key===down.key?(read=false,new Promise(resolve=>release=resolve)):{ok:true,result:{performed:false,repo:{...r,next:commit}}};
  if(route==="selected"){await chooseSteps(first.host);await clickText(first.host,"Select suggested");await clickText(first.host,"Run selected (1)");}
  else{catchUpResult=new Promise(resolve=>release=resolve);const matcher=route==="catch-up"?/^3 new on/:/^1 commit on feature\/worker/;running=[...first.host.all()].find(n=>n.tagName==="BUTTON"&&matcher.test(n.title)).onclick();}
  for(let i=0;i<5;i++)await settle();assert.ok(release);await expireRequests(clock.expirations);await acknowledgeRequests((kind==="panel"?first:second).host);
  calls.length=0;await localChangeButton(second.host).onclick();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"new explicit request owns the released repository");
  calls.length=0;release({ok:true,result:{performed:true,repo:r,code:1,message:"merging base conflicts in: task.md. The merge was aborted"}});await running;for(let i=0;i<10;i++)await settle();
  assert.equal(calls.some(c=>c.method==="sessions.send"),false,"an obsolete native response cannot initiate conflict resolution");
  await localChangeButton(first.host).onclick();await settle();assert.equal(calls.some(c=>c.method==="sessions.send"),false,"old finalizers cannot release the new request");
 }finally{release?.({ok:true,result:{code:0,repo:r}});await running;for(let i=0;i<4;i++)await settle();first.view.dispose();second.view.dispose();clock.restore();nextResult=undefined;catchUpResult=oldCatch;}
});

test("an old selected handoff cannot clear a newer running selection after cross-surface acknowledgement",async()=>{
 const clock=requestClock(),commit={step:"commit",by:"agent",skill:"wtc",key:"batch-owner:commit",available:true,reason:"Save changes"},r=repo("site",{dirty:1,next:commit,choices:{actions:[commit]}});
 const first=await mount("composer",collection([r])),second=await mount("panel",collection([r]),undefined,first.context.props.sessionKey,{focus:"activity"});
 let releaseOld,releaseNew;
 try{
  nextResult={ok:true,result:{performed:false,repo:r}};controlledSend=new Promise(resolve=>releaseOld=resolve);await (await chooseRenderedCommitSelection(first.host)).onclick();for(let i=0;i<5;i++)await settle();
  await expireRequests(clock.expirations);await acknowledgeRequests(second.host);
  controlledSend=new Promise(resolve=>releaseNew=resolve);calls.length=0;await (await chooseRenderedCommitSelection(first.host)).onclick();for(let i=0;i<5;i++)await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
  releaseOld({runId:"old"});for(let i=0;i<8;i++)await settle();
  assert.ok([...first.host.all()].some(n=>n.tagName==="BUTTON"&&/Stop queued dispatches/.test(n.title)),"only the current batch owns its controls");
  assert.ok(commitColumnButton(second.host).disabled,"the newer request remains reserved");
 }finally{controlledSend=undefined;releaseOld?.({});releaseNew?.({});for(let i=0;i<8;i++)await settle();first.view.dispose();second.view.dispose();clock.restore();nextResult=undefined;}
});

for(const route of ["direct","planned"])for(const reason of ["conflict","recovery"])test(`${route}/${reason} a lost native follow-up response retains its reservation`,async()=>{
 const previous=catchUpResult,step={step:"catch-up",by:"wtc",command:["wtc","catch-up"],available:true,key:"unknown-native:catch",reason:"Merge base"},commit={step:"commit",by:"agent",skill:"wtc",available:true,key:"unknown-native:commit",reason:"Save edits"};
 const r=repo("site",{dirty:1,behind:3,next:step,choices:{actions:[step,commit]}}),data=collection([r]),card=await mount("composer",data),panel=await mount("panel",data,undefined,card.context.props.sessionKey,{focus:"activity"});
 try{
  const out={performed:true,repo:r,code:1,message:reason==="conflict"?"merging base conflicts in: task.md. The merge was aborted":"local changes need recovery",...(reason==="recovery"?{json:{data:{recoveryRequired:true,recoveryRef:"refs/taba/recovery/example"}}}:{})};
  catchUpResult={ok:true,result:out};nextResult={ok:true,result:out};failing.add("sessions.send");
  if(route==="direct")await [...card.host.all()].find(n=>n.tagName==="BUTTON"&&/^3 new on/.test(n.title)).onclick();
  else await [...card.host.all()].find(n=>n.tagName==="BUTTON"&&n.title.includes("Merge base")&&n.textContent==="Catch up").onclick();
  await settle();failing.delete("sessions.send");assert.ok(commitColumnButton(panel.host).disabled,"lost follow-up delivery is not a finished mutation");assert.match(readable(panel.host),/unconfirmed/i);
  calls.length=0;await localChangeButton(panel.host).onclick();await settle();assert.equal(calls.some(c=>c.method==="sessions.send"),false);
 }finally{failing.delete("sessions.send");card.view.dispose();panel.view.dispose();nextResult=undefined;catchUpResult=previous;}
});

for(const route of ["direct","batch","resolve"])for(const kind of ["composer","panel"])for(const response of ["accepted","lost"])test(`${route}/${kind}/${response} early recovery receipt survives late transport and preserves newer reservations`,async()=>{
 const nativeSet=globalThis.setTimeout,expirations=[];globalThis.setTimeout=(fn,delay,...args)=>delay===90000?(expirations.push(fn),{unref(){}}):nativeSet(fn,delay,...args);
 const ref=`refs/wtc-catch-up/${"d".repeat(40)}-456`,resolve={step:"resolve",by:"agent",skill:"wtc-catch-up",key:"early:resolve",available:true,reason:"Recover edits"},step=route==="resolve"?resolve:{step:"catch-up",by:"wtc",command:["wtc","catch-up"],key:"early:catch",available:true};
 const r=repo("api",{path:"/state/worktrees/api/test",behind:1,...(route==="direct"?{}:{next:step,choices:{actions:[step]}}),...(route==="resolve"?{catchUpRecovery:ref}:{})}),data=collection([r]);
 const first=await mount(kind,data),key=first.context.props.sessionKey,second=await mount(kind==="panel"?"composer":"panel",data,undefined,key,{focus:"activity"});
 const details=kind==="panel"?first.host:second.host;let release,running;
 const savedCatch=catchUpResult;
 try{
  calls.length=0;controlledSend=new Promise(done=>release=done);
  const recovering={...r,catchUpRecovery:ref,next:resolve,choices:{actions:[resolve]}};
  catchUpResult={ok:true,result:{code:1,message:"restoration stopped",json:{ok:false,data:{recoveryRequired:true,recoveryRef:ref}}}};
  nextResult=({payload})=>payload.key===step.key&&route==="batch"?(collections.set(key,collection([recovering])),{ok:true,result:{performed:true,repo:r,...catchUpResult.result}}):{ok:true,result:{performed:false,repo:recovering}};
  if(route==="batch"){await chooseSteps(first.host);await clickText(first.host,"Select suggested");running=[...first.host.all()].find(n=>n.tagName==="BUTTON"&&/^Run selected \(/.test(n.textContent)).onclick();}
  else running=[...first.host.all()].find(n=>n.tagName==="BUTTON"&&(route==="resolve"?n.textContent==="Resolve conflicts":n.title?.startsWith("1 new on main. Catch up locally"))).onclick();
  for(let i=0;i<10;i++)await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1);
  const receipt={kind:"taba.catch-up-recovery-completed/v1",recoveryRef:ref,head:"e".repeat(40),indexTree:"f".repeat(40),completedAt:new Date().toISOString()},commit={step:"commit",by:"agent",skill:"wtc",key:"early:commit",available:true};
  const recovered={...r,behind:0,dirty:1,catchUpRecovery:undefined,catchUpRecoveryCompleted:receipt,next:commit,choices:{actions:[commit]}};
  collections.set(key,collection([recovered]));await refreshButton(second.host).onclick({preventDefault(){},stopPropagation(){}});await settle();
  for(const surface of [first.host,second.host])assert.equal(localChangeButton(surface).disabled,false,"native completion releases admission even before the old send returns");
  controlledSend=undefined;release(response==="lost"?Promise.reject(new Error("old response lost")):{runId:"old-accepted"});await running;for(let i=0;i<6;i++)await settle();
  await expireRequests(expirations);assert.match(readable(details),/local edits recovered; backup retained/);assert.doesNotMatch(readable(details),/Action outcome unconfirmed/);
  calls.length=0;nextResult={ok:true,result:{performed:false,repo:recovered}};await localChangeButton(first.host).onclick();await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,1,"a new explicit commit is now admitted");
  await refreshButton(second.host).onclick({preventDefault(){},stopPropagation(){}});await settle();calls.length=0;await localChangeButton(second.host).onclick();await settle();assert.equal(calls.filter(c=>c.method==="sessions.send").length,0,"the old receipt must not release a newer commit request");
  await expireRequests(expirations);const earlier=[...details.all()].find(n=>n.tagName==="BUTTON"&&/^Earlier activity/.test(n.textContent));if(earlier){await earlier.onclick();await settle();}assert.ok([...details.all()].some(n=>n.className==="wtc-activity-item"&&/local edits recovered; backup retained/.test(n.ariaLabel)),"old completion survives newer request timeout");
 }finally{controlledSend=undefined;release?.({});await running;nextResult=undefined;catchUpResult=savedCatch;first.view.dispose();second.view.dispose();globalThis.setTimeout=nativeSet;}
});

for(const kind of ["composer","panel"])test(`${kind} recovery receipt notifies another subscription to the same collection`,async()=>{
 const nativeInterval=globalThis.setInterval,polls=[];globalThis.setInterval=(fn,delay,...args)=>delay===30000?(polls.push(fn),{unref(){}}):nativeInterval(fn,delay,...args);
 const r=repo("api",{path:"/state/worktrees/api/test",behind:1}),data=collection([r]);
 const canonical=`agent:main:receipt-shared:${++sessions}`;data.collection.sessionKey=canonical;
 const first=await mount(kind,data,undefined,canonical);let second;
 const previous=catchUpResult,ref=`refs/wtc-catch-up/${"1".repeat(40)}-789`;
 try{
  catchUpResult={ok:true,result:{code:1,message:"restoration stopped",json:{ok:false,data:{recoveryRequired:true,recoveryRef:ref}}}};
  await [...first.host.all()].find(n=>n.tagName==="BUTTON"&&n.title?.startsWith("1 new on main. Catch up locally")).onclick();await settle();
  const receipt={kind:"taba.catch-up-recovery-completed/v1",recoveryRef:ref,head:"2".repeat(40)},commit={step:"commit",by:"agent",skill:"wtc",key:"shared:commit",available:true};
  const ready={...data,repos:[{...r,dirty:1,behind:0,next:commit,choices:{actions:[commit]}}]};
  second=await mount(kind==="panel"?"composer":"panel",ready,undefined,undefined,{focus:"activity"});
  assert.equal(localChangeButton(second.host).disabled,true,"the shared handoff reserved the other subscription");
  collections.set(canonical,{...ready,repos:[{...ready.repos[0],catchUpRecoveryCompleted:receipt}]});
  polls[0]();for(let i=0;i<6;i++)await settle();
  assert.equal(localChangeButton(second.host).disabled,false,"the native receipt must notify the other collection subscription without waiting for its timer");
 }finally{catchUpResult=previous;first.view.dispose();second?.view.dispose();globalThis.setInterval=nativeInterval;}
});

for(const kind of ["composer","panel"]) test(`${kind} formatted publication preview opens on the correct side of stable controls and respects collapse`,async()=>{
 personal={state:"connected",account:{id:1,login:"octo"},generation:"g1"};
 const body="# Summary\n\n**Reviewed** details.\n\n- One\n- Two",proposal={branch:"openclaw/test",title:"Update preview",body};
 const {host,view,context}=await mount(kind,collection([repo("api",{unpublished:1,proposal})]));
 try {
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^1 commit to push/.test(n.title)).onclick();await settle();
  const preview=()=>[...host.all()].find(n=>n.className==="wtc-pr-preview");
  const section=[...host.all()].find(n=>n.className==="wtc-publication-confirmation");
  assert.equal(preview().open,true);
  assert.equal(section.children[kind==="composer"?0:2],preview());
  assert.equal(section.children[kind==="composer"?3:1].className,"wtc-publication-controls");
  assert.ok([...preview().all()].some(n=>n.tagName==="STRONG"&&n.textContent==="Reviewed"));
  preview().open=false;preview().ontoggle();
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&(n.title==="Refresh"||/^Updated .*Refresh/.test(n.title))).onclick({preventDefault(){},stopPropagation(){}});await settle();
  assert.equal(preview().open,false,"refresh preserves explicit collapse");
  const published=calls.find(c=>c.method==="wtc.github.publish");assert.equal(published.body,body,"formatting never rewrites publication text");
 }finally{view.dispose();personal=null;}
});

for(const kind of ["composer","panel"]) test(`${kind} tracking pending preserves successful publication and exposes its URL and warning`,async()=>{
 personal={state:"connected",account:{id:1,login:"octo"},generation:"g1"};
 githubConfirmResult={status:"published",url:"https://github.com/octo/api/pull/7",tracking:{state:"pending",message:"Refresh to retry tracking; do not publish again."}};
 const {host,view}=await mount(kind,collection([repo("api",{unpublished:1})]));
 try {
  calls.length=0;
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&/^1 commit to push/.test(n.title)).onclick();await settle();
  await [...host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent==="Confirm push").onclick();await settle();
  const details=[...host.all()].map(n=>n.title??n.ariaLabel??n.textContent).join(" ");
  assert.match(details,/pushed branch commits/);assert.match(details,/https:\/\/github\.com\/octo\/api\/pull\/7/);assert.match(details,/Tracking pending: Refresh to retry tracking/);
  assert.equal(calls.filter(c=>c.method==="wtc.github.confirm").length,1);
  assert.ok(![...host.all()].some(n=>(n.role??n.attributes.role)==="alert"&&/Tracking pending/.test(n.textContent)),"tracking failure is not a failed publication");
 }finally{githubConfirmResult=undefined;personal=null;view.dispose();}
});

for (const kind of ["composer", "panel"]) for (const [exposure, label] of [
  ["public", "Public access — anyone with the link"], ["tailnet", "Tailnet access"],
  ["account", "Account access"], ["protected", "Protected access"],
  ["unknown", "Access unknown"], [undefined, "Access unknown"], ["future", "Access unknown"], ["toString", "Access unknown"],
]) test(`${kind}: tunnel access follows reported exposure (${exposure ?? "missing"})`, async () => {
  const url = "https://synthetic-preview.example.invalid";
  const services = [
    {group:"api/web",repo:"api",kind:"service",state:"ready",url:"http://127.0.0.1:42201"},
    {group:"api/web",repo:"api",kind:"endpoint",provider:exposure === "public" ? "tailscale" : "cloudflare",state:"ready",url,exposure},
  ];
  const {host, view} = await mount(kind, collection([repo("api")], services));
  try {
    const access = [...host.all()].find(n => n.className?.includes("wtc-tunnel-access"));
    assert.ok(access); assert.equal(access.role, "img"); assert.equal(access.ariaLabel, label);
    const route = [...host.all()].find(n => n.tagName === "A" && n.href === url);
    assert.equal(route.title, `${url} — ${label}`, "hover retains the full address and access description");
    assert.ok(titled(host, `Close the ${services[1].provider} tunnel`), "access status does not replace the close action");
  } finally {view.dispose();}
});

for (const kind of ["composer", "panel"]) test(`${kind}: service tunnel columns refold on resize without a data refresh`, async () => {
 const observers=[];globalThis.ResizeObserver=class {constructor(fn){this.fn=fn;observers.push(this);}observe(){}disconnect(){}};
 let view;
 try {
  const services=[{group:"api/web",repo:"api",kind:"service",state:"ready",url:"http://127.0.0.1:42201"}, ...["cloudflare","ngrok","custom"].map(provider=>({group:"api/web",repo:"api",kind:"endpoint",provider,state:"ready",exposure:"public",url:`https://${provider}.example.invalid`}))];
  const mounted=await mount(kind,collection([repo("api")],services));view=mounted.view;
  const resize=width=>observers.forEach(o=>o.fn([{contentRect:{width}}]));
  const folded=()=>[...mounted.host.all()].filter(n=>n.attributes["data-service-tunnels"]);
  resize(801);assert.equal(folded().length,0);
  calls.length=0;resize(799);assert.equal(folded().length,1,"crossing the provider threshold alone folds tunnels immediately");
  resize(801);assert.equal(folded().length,0,"growing restores provider columns immediately");
  assert.equal(calls.length,0,"resizing never dispatches an action or refresh");
 } finally {view?.dispose();delete globalThis.ResizeObserver;}
});

for (const kind of ["composer", "panel"]) test(`${kind}: a running tunnel names an unanswered health probe separately from access`, async () => {
 const services=[{group:"api/web",repo:"api",kind:"service",state:"ready"},{group:"api/web",repo:"api",kind:"endpoint",provider:"custom",state:"ready",url:"https://preview.example.invalid",exposure:"unknown",answering:"no",answer_detail:"synthetic probe failure"}];
 const {host,view}=await mount(kind,collection([repo("api")],services));
 try {
  assert.ok([...host.all()].some(n=>n.textContent==="No response"&&/Tunnel health:.*synthetic probe failure/.test(n.title)));
  assert.ok([...host.all()].some(n=>n.role==="img"&&n.ariaLabel==="Access unknown"));
  assert.ok([...host.all()].some(n=>n.tagName==="A"&&n.href==="https://preview.example.invalid"));
 } finally {view.dispose();}
});

test("offered provider setup and named/declared controls reach the scoped gateway contract", async()=>{
 const state=mkdtempSync(path.join(os.tmpdir(),"taba-tunnel-ui-"));
 const folder=path.join(state,"wtc/platform/ui-tunnels");mkdirSync(folder,{recursive:true});
 const actions=new Map(),commands=[];
 const sessionKey="agent:main:collection:ui-tunnels";
 const entries=[{sessionKey:"agent:main:repo:api",entry:{parentSessionKey:sessionKey,projectId:"api",worktree:{branch:"openclaw/ui-tunnels"},workspaceDir:"/synthetic/api"}}];
 gatewayPlugin.register({pluginConfig:{},runtime:{state:{resolveStateDir:()=>state},agent:{session:{listSessionEntries:()=>entries,getSessionEntry:async()=>undefined}},system:{runCommandWithTimeout:async(argv,options)=>{commands.push({argv,options});return {code:0,stdout:"",stderr:""};}}},session:{controls:{registerSessionAction:a=>actions.set(a.id,a),registerControlUiDescriptor(){}}},registerHttpRoute(){},on(){},logger:{}});
 const previous=svcResult;
 svcResult=params=>actions.get("svc").handler({sessionKey:params.sessionKey,agentId:params.agentId,payload:params.payload});
 const web={group:"api/web",path:"api/web/main",repo:"api",kind:"service",label:"preview",state:"ready",url:"http://127.0.0.1:42201"};
 const click=()=>({preventDefault(){},stopPropagation(){}});
 try{
  // Every offered provider setup item uses the real gateway handler. Portals
  // retain their existing direct host route and are covered by existing tests.
  for(const provider of ["cloudflare","ngrok","devtunnel","tailscale"]){
   const mounted=await mount("panel",{...collection([repo("api")],[web]),teamTailnet:true},undefined,sessionKey);
   try{const menu=[...mounted.host.all()].find(n=>n.className==="wtc-tunnel-menu");await menu.children.find(n=>n.value===provider).onclick(click());
    assert.match(readable(mounted.host),/Configure a collection-local/);assert.match(readable(mounted.host),/--action configure --definition/);
    assert.equal(commands.length,0,"setup guidance cannot launch providers or write policy");
   }finally{mounted.view.dispose()}
  }
  const desired="a".repeat(64),retained="b".repeat(64);
  for(const [state,registered,action,label] of [["idle",false,"register","Register"],["idle",false,"start","▶"],["registered",true,"unregister","Unregister"],["ready",true,"stop","✕"],["pending",true,"reconcile","Reconcile"]]){
   const named={group:"api/web",path:"api/web/tunnel-preview",repo:"api",kind:"endpoint",provider:"ngrok",managed_tunnel:true,tunnel_name:"preview",tunnel_mode:"domain",state,registered,desired_definition_id:desired,definition_id:retained,...(state==="ready"?{url:"https://web.example.test"}:{})};
   const mounted=await mount("panel",collection([repo("api")],[web,named]),undefined,sessionKey);
   try{await [...mounted.host.all()].find(n=>n.tagName==="BUTTON"&&n.textContent===label).onclick(click());const call=commands.at(-1);assert.equal(call.options.cwd,folder);
    const starting=["start","register"].includes(action);
    assert.deepEqual(call.argv,["taba","svc","tunnel","api/web","ngrok","--name","preview","--action",action,"--expected-definition",starting?desired:retained,...(starting?["--public"]:[])]);
   }finally{mounted.view.dispose()}
  }
  const legacy={group:"api/web",path:"api/web/temporary",repo:"api",kind:"endpoint",provider:"cloudflare",state:"idle"};
  const mounted=await mount("panel",collection([repo("api")],[web,legacy]),undefined,sessionKey);
  try{await titled(mounted.host,"Open the cloudflare tunnel again: anyone with the link can use it (idle)").onclick(click());assert.deepEqual(commands.at(-1).argv,["taba","svc","tunnel","api/web","cloudflare","--declared","--action","start","--expected-definition","c".repeat(64),"--public"])}finally{mounted.view.dispose()}

  const count=commands.length;
  const unnamed=await actions.get("svc").handler({sessionKey,agentId:"main",payload:{op:"tunnel",group:"api/web",provider:"ngrok",public:true}});
  assert.equal(unnamed.ok,false);assert.equal(commands.length,count,"unnamed public approval cannot select current named policy");
  const forged=await actions.get("svc").handler({sessionKey,agentId:"main",payload:{op:"tunnel",group:"api/web",provider:"ngrok",name:"preview",action:"start",public:true,project:true,expectedDefinition:desired}});
  assert.equal(forged.ok,false);assert.equal(commands.length,count);
 }finally{svcResult=previous;rmSync(state,{recursive:true,force:true})}
});

const diagnosticControl = host => [...host.all()].find(n => n.className?.split(" ").includes("wtc-header-feedback"));
const diagnosticError = "Synthetic transport failure: <img src=x onerror=alert(1)>\n" + "complete diagnostic detail ".repeat(200) + "END";
async function failedDiagnostic() {
  const mounted = await mount("composer", collection([repo("api")]));
  controlledCollection = () => ({ ok: false, error: diagnosticError });
  await titled(mounted.host, "Updated just now. Refresh").onclick({ preventDefault() {}, stopPropagation() {} });
  await settle();
  return mounted;
}

test("diagnostic click copies the full synthetic error without opening Activity", async () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  const copied = [];
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { clipboard: { writeText: async text => copied.push(text) } } });
  const { host, view } = await failedDiagnostic();
  try {
    const opened = openedPanels.length;
    await diagnosticControl(host).onclick({ preventDefault() {}, stopPropagation() {} });
    assert.deepEqual(copied, ["Refresh failed: " + diagnosticError]);
    assert.equal(openedPanels.length, opened);
    assert.match(host.textContent, /Copied/);
  } finally {
    controlledCollection = undefined; view.dispose();
    if (previous) Object.defineProperty(globalThis, "navigator", previous); else delete globalThis.navigator;
  }
});

test("diagnostic keeps its connected focused node through a delayed repeated failure", async () => {
  const { host, view } = await failedDiagnostic();
  let release;
  try {
    const note = diagnosticControl(host); note.focus();
    controlledCollection = () => new Promise(resolve => { release = resolve; });
    const refresh = [...host.all()].find(n => n.className === "wtc-refresh-control");
    const pending = refresh.onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    assert.equal(diagnosticControl(host), note);
    release({ ok: false, error: diagnosticError }); await pending; await settle();
    assert.equal(diagnosticControl(host), note);
    assert.equal(note.isConnected, true);
    assert.equal(document.activeElement, note);
  } finally { release?.({ ok: false, error: diagnosticError }); controlledCollection = undefined; view.dispose(); }
});

for (const clipboard of [undefined, { writeText: async () => { throw new Error("denied"); } }]) test(`diagnostic ${clipboard ? "denied" : "unavailable"} clipboard exposes full manual-copy text`, async () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  Object.defineProperty(globalThis, "navigator", { configurable:true, value:{ clipboard } });
  const { host, view } = await failedDiagnostic();
  try {
    const note = diagnosticControl(host); note.focus();
    const status = [...host.all()].find(n => n.role === "status" && n.ariaLive === "polite");
    const exposed = () => { for (let n = status; n; n = n.parentNode) if (n.hidden) return false; return status.isConnected; };
    const initiallyExposed = exposed(), mutations = [];
    const text = Object.getOwnPropertyDescriptor(Node.prototype, "textContent");
    Object.defineProperty(status, "textContent", { get() { return text.get.call(this); }, set(value) {
      if (value) mutations.push({ text:value, exposed:exposed() });
      text.set.call(this, value);
    } });
    await note.onclick({ preventDefault() {}, stopPropagation() {} });
    const manual = [...host.all()].find(n => n.tagName === "TEXTAREA");
    assert.equal(manual.value, "Refresh failed: " + diagnosticError);
    assert.equal(manual.readOnly, true); assert.equal(manual.parentNode.hidden, false);
    assert.match(host.textContent, /Could not copy/); assert.doesNotMatch(host.textContent, /Copied/);
    assert.equal(document.activeElement, note);
    assert.deepEqual(mutations, [{ text:"Could not copy. Select the full diagnostic below and copy it manually.", exposed:true }], "failure is written into an already exposed live region");
    assert.equal(initiallyExposed, true, "empty live status is exposed before the clipboard attempt");
    view.update(contexts.get(host));
    assert.equal(manual.value, "Refresh failed: " + diagnosticError);
    assert.equal([...host.all()].find(n => n.role === "status" && n.ariaLive === "polite"), status);
  } finally {
    controlledCollection = undefined; view.dispose();
    if (previous) Object.defineProperty(globalThis, "navigator", previous); else delete globalThis.navigator;
  }
});

for (const change of ["message", "session", "hidden", "abort", "dispose"]) for (const denied of [false, true]) test(`diagnostic ignores late ${denied ? "failure" : "success"} after ${change}`, async () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  let resolve, reject;
  Object.defineProperty(globalThis, "navigator", { configurable:true, value:{ clipboard:{ writeText: () => new Promise((yes, no) => { resolve = yes; reject = no; }) } } });
  const { host, view, context, abort } = await failedDiagnostic();
  try {
    const note = diagnosticControl(host); note.focus();
    const status = [...host.all()].find(n => n.role === "status" && n.ariaLive === "polite");
    const pending = note.onclick({ preventDefault() {}, stopPropagation() {} });
    if (change === "message") {
      controlledCollection = () => ({ ok:false, error:"Different synthetic failure" });
      await [...host.all()].find(n => n.className === "wtc-refresh-control").onclick({ preventDefault() {}, stopPropagation() {} });
      assert.equal(diagnosticControl(host), note);
      assert.match(note.title, /Different synthetic failure/);
      assert.equal(document.activeElement, note);
    } else if (change === "session") {
      controlledCollection = undefined;
      const nextKey = `agent:main:diagnostic:${++sessions}`;
      collections.set(nextKey, collection([repo("web")]));
      view.update({ ...context, props:{ ...context.props, sessionKey:nextKey } }); await settle();
    } else if (change === "hidden") view.update({ ...context, presented:false });
    else if (change === "abort") abort();
    else view.dispose();
    const focused = document.activeElement;
    denied ? reject(new Error("denied")) : resolve(); await pending;
    assert.equal(document.activeElement, focused, "stale completion cannot steal focus");
    if (change === "dispose") assert.equal(status.isConnected, false, "persistent live status is disposed too");
    assert.doesNotMatch(host.textContent, /Copied|Could not copy/);
    const manual = [...host.all()].find(n => n.tagName === "TEXTAREA");
    if (manual) assert.equal(manual.parentNode.hidden, true);
  } finally {
    controlledCollection = undefined; view.dispose();
    if (previous) Object.defineProperty(globalThis, "navigator", previous); else delete globalThis.navigator;
  }
});

test("composer restores diagnostic header controls after a suggestion in the same mount", async () => {
  const { host, view, context } = await mount("composer", collection([]), [{ role:"user", content:"work on the site" }]);
  await settle();
  try {
    assert.ok([...host.all()].some(n => n.tagName === "BUTTON" && n.textContent === "Start"));
    const nextKey = `agent:main:diagnostic:${++sessions}`;
    collections.set(nextKey, collection([repo("api")]));
    view.update({ ...context, props:{ ...context.props, sessionKey:nextKey } }); await settle();
    assert.ok([...host.all()].some(n => n.className === "wtc-refresh-control"), "collection refresh control is connected again");
    assert.ok(titled(host, "Open the taba Collection panel"));
    controlledCollection = () => ({ ok:false, error:diagnosticError });
    await [...host.all()].find(n => n.className === "wtc-refresh-control").onclick({ preventDefault() {}, stopPropagation() {} });
    assert.ok(diagnosticControl(host));
    assert.ok(titled(host, "Open Activity in the taba Collection panel"));
  } finally { controlledCollection = undefined; view.dispose(); }
});

test("a Bitbucket checkout's waiting pull request writes are shown and confirmed through the plugin (#471)", async () => {
  const before = bitbucket;
  bitbucket = { user: "ada@example.com", name: "Ada" };
  const { host, view } = await mount("panel", collection([repo("hooks", { forge: "bitbucket", bitbucketWrites: "pending" }), repo("site", { forge: "bitbucket" })]));
  try {
    const options = [...host.all()].filter((n) => n.tagName === "BUTTON" && n.textContent === "Confirm Bitbucket writes…");
    assert.equal(options.length, 1, "only the checkout with waiting writes offers them");
    calls.length = 0;
    await options[0].onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    assert.deepEqual(calls.map((c) => c.actionId), ["pr-writes"]);
    assert.match(readable(host), /hooks: confirm to write to pull request #7 \(abcdef0\) as Ada \(ada@example.com\): 2× comment, mark ready for review\./);
    const confirm = [...host.all()].find((n) => n.tagName === "BUTTON" && n.textContent === "Confirm writes");
    assert.ok(confirm, "the confirmation offers to confirm");
    calls.length = 0;
    await confirm.onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    assert.deepEqual(calls.map((c) => [c.actionId, c.payload?.requestId, c.payload?.requestDigest]), [["pr-writes-confirm", "w-1", "wd1"]]);
    assert.match(readable(host), /hooks: 3 of 3 writes made\. Ask the conversation to run its command again to record them\./);
  } finally { view.dispose(); bitbucket = before; }
});

test("a refused Bitbucket pull request read is shown on the row, not as no pull request (#471)", async () => {
  const refusal = { cause: "not-visible", status: 404, access: true, message: "Bitbucket read refused (404): the host's API token cannot see this repository; grant it read access" };
  const { host, view } = await mount("panel", collection([repo("hooks", { forge: "bitbucket", pullRequestRefusal: refusal }), repo("site", { forge: "bitbucket", pullRequestRefusal: { cause: "network", access: false, message: "Bitbucket could not be reached" } })]));
  try {
    const nodes = [...host.all()];
    assert.ok(nodes.some((n) => n.textContent === "⚠ PR read refused" && n.title === refusal.message), "the access refusal is visible with its cause");
    assert.ok(nodes.some((n) => n.textContent === "PR read failed" && n.title === "Bitbucket could not be reached"), "a transient failure is shown as such");
  } finally { view.dispose(); }
});

// What was known stays on screen while status is read
// again or after a read failed; pull request state that was not read is
// marked unknown, not taken for none.
test("panel: a failed status read keeps the known checkout and marks its pull request state unknown", async () => {
  const pr = { number: 7, state: "open", title: "Add paging", url: "https://github.com/octo/api/pull/7", checks: "failure", passed: 1, failed: 1, running: 0, mergeable: "conflicting", review: "review_required" };
  const data = { ...collection([repo("api", { ahead: 2, unpublished: 2, pullRequest: pr, pullRequestUnknown: "wtc status timed out after 60 s" })]),
    // The gateway's clock is an hour off this one: the age counts.
    statusRead: { state: "failed", at: Date.now() + 3600000, ageMs: 120000, refreshing: false }, warnings: ["wtc status timed out after 60 s"] };
  const { host, view } = await mount("panel", data);
  try {
    const [repos] = tables(host);
    assert.deepEqual(repos[1].slice(0, 4), ["api", "openclaw/test", "↑ 2", "#7?"], "the last known PR, without its stale checks, merge state or review");
    const cell = [...host.all()].find((n) => n.title?.startsWith("PR state unknown"));
    assert.match(cell.title, /wtc status timed out after 60 s\. Last known: #7 open, Add paging/);
    assert.ok(texts(host).includes("Updated 2m ago"), "the age of what is shown");
    assert.ok(texts(host).includes("wtc status timed out after 60 s"));
  } finally { view.dispose(); }
});

test("panel: a checkout whose status is still being read shows Loading, then its status from the follow-up read", async () => {
  const params = [];
  const pending = collection([repo("api", { error: "status pending" })]);
  pending.statusRead = { state: "refreshing", at: null };
  const filled = collection([repo("api", { ahead: 1, unpublished: 1, pullRequest: { number: 7, state: "open", url: "https://github.com/octo/api/pull/7" } })]);
  filled.statusRead = { state: "complete", at: Date.now() };
  controlledCollection = (p) => { params.push(p.payload); return { ok: true, result: params.length === 1 ? pending : filled }; };
  try {
    const { host, view } = await mount("panel", pending);
    try {
      assert.deepEqual(tables(host)[0][1].slice(0, 2), ["api", "Loading…"]);
      assert.ok(texts(host).some((t) => t.startsWith("Refreshing… updated")));
      assert.deepEqual(params, [undefined]);
      await new Promise((resolve) => setTimeout(resolve, 1100));
      await settle();
      assert.deepEqual(params, [undefined, { follow: true }], "one follow-up read, which joins the runs in flight");
      assert.deepEqual(tables(host)[0][1].slice(0, 4), ["api", "openclaw/test", "↑ 1", "#7"]);
      assert.ok(!texts(host).some((t) => t.startsWith("Refreshing…")));
      await new Promise((resolve) => setTimeout(resolve, 1100));
      assert.equal(params.length, 2, "a complete read is not followed up");
    } finally { view.dispose(); }
  } finally { controlledCollection = undefined; }
});

test("composer: an unknown pull request does not set the card's PR tone and says its state is unknown", async () => {
  const failing = { number: 7, state: "open", title: "Add paging", url: "https://github.com/octo/api/pull/7", checks: "failure", passed: 0, failed: 1, running: 0 };
  const data = { ...collection([repo("api", { pullRequest: failing, pullRequestUnknown: "wtc status timed out after 60 s" })]), statusRead: { state: "failed", at: Date.now() } };
  const { host, view } = await mount("composer", data);
  try {
    const slot = [...host.all()].find((n) => n.title?.startsWith("api #7:"));
    assert.ok(slot, "the card lists the open PR");
    assert.equal(slot.title, "api #7: Add paging, state unknown");
    assert.equal(slot.textContent, "1", "no ✗ from checks that were not read");
  } finally { view.dispose(); }
});

test("panel: a read with a failed run and one still going is followed up", async () => {
  const params = [];
  const partial = collection([repo("api", { error: "status pending" })]);
  partial.statusRead = { state: "failed", at: null, ageMs: null, refreshing: true };
  const filled = collection([repo("api", { ahead: 1, unpublished: 1 })]);
  filled.statusRead = { state: "failed", at: Date.now(), ageMs: 0, refreshing: false };
  controlledCollection = (p) => { params.push(p.payload); return { ok: true, result: params.length === 1 ? partial : filled }; };
  try {
    const { host, view } = await mount("panel", partial);
    try {
      assert.ok(texts(host).some((t) => t.startsWith("Refreshing… updated")), "says a run is still going");
      await new Promise((resolve) => setTimeout(resolve, 1100));
      await settle();
      assert.deepEqual(params, [undefined, { follow: true }]);
      assert.ok(!texts(host).some((t) => t.startsWith("Refreshing…")));
      await new Promise((resolve) => setTimeout(resolve, 1100));
      assert.equal(params.length, 2, "a read with nothing still going is not followed up");
    } finally { view.dispose(); }
  } finally { controlledCollection = undefined; }
});

test("a manual refresh is done only when the reads it started are no longer still going", async () => {
  const params = [];
  const answer = (statusRead, fields = {}) => ({ ...collection([repo("api", fields)]), statusRead });
  const answers = [
    answer({ state: "complete", at: 0, ageMs: 0, refreshing: false }),
    answer({ state: "refreshing", at: 0, ageMs: 5000, refreshing: true }),
    answer({ state: "complete", at: 0, ageMs: 0, refreshing: false }, { ahead: 1, unpublished: 1 }),
  ];
  controlledCollection = (p) => { params.push(p.payload); return { ok: true, result: answers[Math.min(params.length - 1, answers.length - 1)] }; };
  try {
    const { host, view } = await mount("panel", answers[0]);
    try {
      const refreshing = [...host.all()].find(n => n.tagName === "BUTTON" && /Refresh$/.test(n.title ?? "")).onclick({ preventDefault() {}, stopPropagation() {} });
      await new Promise((resolve) => setTimeout(resolve, 300));
      assert.doesNotMatch(readable(host), /Collection status refreshed/, "not while a follow-up is due");
      await refreshing;
      assert.deepEqual(params, [undefined, undefined, { follow: true }]);
      assert.match(readable(host), /Collection status refreshed/);
    } finally { view.dispose(); }
  } finally { controlledCollection = undefined; }
});

test("a follow-up read whose facts did not change leaves the panel's controls in place", async () => {
  const params = [];
  const answer = (ageMs, refreshing) => ({ ...collection([repo("api", { ahead: 2, unpublished: 2 })]), statusRead: { state: refreshing ? "refreshing" : "complete", at: 0, ageMs, refreshing } });
  controlledCollection = (p) => { params.push(p.payload); return { ok: true, result: params.length === 1 ? answer(5000, true) : params.length === 2 ? answer(11000, true) : answer(0, false) }; };
  try {
    const { host, view } = await mount("panel", null);
    try {
      const control = [...host.all()].find(n => n.tagName === "BUTTON" && /Refresh$/.test(n.title ?? ""));
      assert.ok(control?.isConnected);
      await new Promise((resolve) => setTimeout(resolve, 1100));
      await settle();
      assert.equal(params.length, 2);
      assert.ok(control.isConnected, "only the age changed: no re-render");
    } finally { view.dispose(); }
  } finally { controlledCollection = undefined; }
});

test("a second view shares a load that just finished, however old what it shows is", async () => {
  const params = [];
  const old = { ...collection([repo("api")]), statusRead: { state: "failed", at: 0, ageMs: 600000, refreshing: false } };
  controlledCollection = (p) => { params.push(p.payload); return { ok: true, result: old }; };
  try {
    const panel = await mount("panel", old);
    const card = await mount("composer", old, undefined, contexts.get(panel.host).props.sessionKey);
    try {
      assert.equal(params.length, 1, "the card reads what the panel just loaded");
      assert.ok(texts(panel.host).includes("Updated 10m ago"));
    } finally { card.view.dispose(); panel.view.dispose(); }
  } finally { controlledCollection = undefined; }
});

test("a read that finds nothing still going cancels a follow-up that was due", async () => {
  const params = [];
  const pending = { ...collection([repo("api", { error: "status pending" })]), statusRead: { state: "refreshing", at: null, ageMs: null, refreshing: true } };
  const done = { ...collection([repo("api", { ahead: 1, unpublished: 1 })]), statusRead: { state: "complete", at: 0, ageMs: 0, refreshing: false } };
  controlledCollection = (p) => { params.push(p.payload); return { ok: true, result: params.length === 1 ? pending : done }; };
  try {
    const { host, view } = await mount("panel", pending);
    try {
      // A follow-up is due; a manual refresh reads everything first.
      const started = Date.now();
      await [...host.all()].find(n => n.tagName === "BUTTON" && /Refresh$/.test(n.title ?? "")).onclick({ preventDefault() {}, stopPropagation() {} });
      assert.ok(Date.now() - started < 500, "the refresh does not wait for the cancelled follow-up");
      assert.match(readable(host), /Collection status refreshed/);
      await new Promise((resolve) => setTimeout(resolve, 1100));
      assert.deepEqual(params, [undefined, undefined], "no follow-up after a complete read");
    } finally { view.dispose(); }
  } finally { controlledCollection = undefined; }
});

test("a read that fails leaves a follow-up that was due in place", async () => {
  const params = [];
  const pending = { ...collection([repo("api", { error: "status pending" })]), statusRead: { state: "refreshing", at: null, ageMs: null, refreshing: true } };
  const done = { ...collection([repo("api", { ahead: 1, unpublished: 1 })]), statusRead: { state: "complete", at: 0, ageMs: 0, refreshing: false } };
  controlledCollection = (p) => {
    params.push(p.payload);
    if (params.length === 2) return { ok: false, error: "Synthetic transient failure" };
    return { ok: true, result: params.length === 1 ? pending : done };
  };
  try {
    const { host, view } = await mount("panel", pending);
    try {
      await [...host.all()].find(n => n.tagName === "BUTTON" && /Refresh$/.test(n.title ?? "")).onclick({ preventDefault() {}, stopPropagation() {} });
      await new Promise((resolve) => setTimeout(resolve, 1100));
      await settle();
      assert.deepEqual(params, [undefined, undefined, { follow: true }], "the follow-up still joins the run in flight");
      assert.deepEqual(tables(host)[0][1].slice(0, 3), ["api", "openclaw/test", "↑ 1"]);
    } finally { view.dispose(); }
  } finally { controlledCollection = undefined; }
});

const PROFILE_623 = { schema: 1, outcome: "complete", wall_ms: 58000, phases: { git_ms: 6000, forge_ms: 49000, services_ms: 3000 }, forge_calls: [{ kind: "pr", client: "gh", count: 23, failed: 0, total_ms: 48000, max_ms: 7000 }], budget: {}, waits: {} };
const profiledCollection = ({ warnings = [], inFlight = 1, concurrent = 1, host = { cpuCount: 4, loadAverage: [0.5, 0.5, 0.5] }, outcome = "complete" } = {}) => ({
  ...collection([repo("api")]), warnings,
  statusProfile: { schema: 1, runs: [{ role: "collection", how: "started", queuedMs: 0, outcome, runMs: 58000, concurrent, profile: PROFILE_623 }], gateway: { inFlight, started: 1, joined: 0, reused: 0, host } },
});
const refreshCard = async (data) => {
  const card = await mount("composer", data);
  await [...card.host.all()].find(n => n.tagName === "BUTTON" && /Updated .*Refresh/.test(n.title)).onclick({ preventDefault() {}, stopPropagation() {} });
  for (let i = 0; i < 4; i++) await settle();
  const panel = await mount("panel", data, undefined, card.context.props.sessionKey, { focus: "activity" });
  detailViews.push(panel.view, card.view);
  return { card, log: () => [...panel.host.all()].filter(n => n.className === "taba-activity-diagnostics").map(n => n.children.map(c => c.textContent)) };
};

test("a manual refresh records when its first data came, how long it took and the status profile", async () => {
  systemInfoCalls = 0;
  const { log } = await refreshCard(profiledCollection());
  const [lines] = log();
  assert.match(lines[0], /^Refresh: first data after \d+ ms, done after \d+ ms$/);
  assert.equal(lines[1], "Status: started; took 58 s; profile 58 s: forge 49 s (23 gh calls, max 7 s), git 6 s, services 3 s");
  assert.equal(lines.length, 2, "a quick refresh says nothing about the host");
  assert.equal(systemInfoCalls, 0, "a quick refresh does not ask for the host's state");
});

for (const [label, info, host, expected] of [
  ["system.info answers", { cpuCount: 2, loadAverage: [8, 6, 4], eventLoop: { cpuCoreRatio: 1.9, delayP99Ms: 120 } }, undefined, "Host: host at 4× load (8 on 2 cores), gateway CPU 1.9 cores, event-loop p99 120 ms"],
  ["system.info is refused", new Error("missing scope: operator.read"), undefined, "Host: host load 0.5 on 4 cores (not saturated)"],
  ["nothing is known", new Error("unknown method"), null, "Host: host busyness unavailable"],
]) test(`a refresh that timed out shows the host's busyness when ${label}`, async () => {
  systemInfoCalls = 0;
  systemInfo = info instanceof Error ? () => { throw info; } : info;
  try {
    const { log } = await refreshCard(profiledCollection({ warnings: ["taba status timed out after 60 s"], outcome: "failed", ...(host === undefined ? {} : { host }) }));
    const [lines] = log();
    assert.equal(systemInfoCalls, 1);
    assert.equal(lines.at(-1), expected);
    assert.equal(lines[1], "Status: started; failed after 58 s", "a failed run shows no profile");
  } finally { systemInfo = {}; }
});

test("a slow or timed-out service action is shown with the host's busyness", async () => {
  systemInfoCalls = 0;
  systemInfo = { cpuCount: 2, loadAverage: [4, 3, 2] };
  svcResult = { ok: true, result: { message: "taba svc timed out after 30 s" } };
  const data = { ...profiledCollection(), services: [{ group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "absent" }] };
  const { host, view } = await mount("panel", data);
  try {
    titled(host, "preview: absent. Start it").onclick({ preventDefault() {}, stopPropagation() {} });
    for (let i = 0; i < 4; i++) await settle();
    assert.equal(systemInfoCalls, 1);
    const lines = [...host.all()].filter(n => n.className === "taba-activity-diagnostics").map(n => n.textContent);
    assert.deepEqual(lines, ["Host: host at 2× load (4 on 2 cores)"]);
  } finally { svcResult = { ok: true, result: { message: "done" } }; systemInfo = {}; view.dispose(); }
});

test("a quick service action does not ask for the host's state", async () => {
  systemInfoCalls = 0;
  const data = { ...profiledCollection(), services: [{ group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "absent" }] };
  const { host, view } = await mount("panel", data);
  try {
    titled(host, "preview: absent. Start it").onclick({ preventDefault() {}, stopPropagation() {} });
    for (let i = 0; i < 4; i++) await settle();
    assert.equal(systemInfoCalls, 0);
    assert.equal([...host.all()].some(n => n.className === "taba-activity-diagnostics"), false);
  } finally { view.dispose(); }
});

for (const [label, fields, shown] of [
  ["several status runs are in flight", { inFlight: 3 }, /3 status runs at once on this gateway/],
  ["a run overlapped with others", { concurrent: 4 }, /4 status runs at once/],
  ["the host stays loaded above its cores", { host: { cpuCount: 2, loadAverage: [3, 2.5, 2] } }, /host load 2\.5 on 2 cores over 5 minutes/],
  ["the gateway is quiet", {}, null],
]) test(`the card shows a busy badge only when ${label === "the gateway is quiet" ? "busy" : label}`, async () => {
  const { host, view } = await mount("composer", profiledCollection(fields));
  try {
    const badge = [...host.all()].find(n => n.className === "taba-busy-badge");
    if (!shown) { assert.equal(badge, undefined); return; }
    assert.equal(badge.textContent, "Busy");
    assert.match(badge.title, shown);
    assert.equal(badge.ariaLabel, badge.title);
    assert.match(badge.title, /closing idle conversations' collection panels/);
  } finally { view.dispose(); }
});

test("a refresh that fails does not report the previous read's runs as its own", async () => {
  const data = profiledCollection();
  const card = await mount("composer", data);
  detailViews.push(card.view);
  collections.set(card.context.props.sessionKey, new Error("taba status timed out after 60 s"));
  systemInfoCalls = 0;
  await [...card.host.all()].find(n => n.tagName === "BUTTON" && /Updated .*Refresh/.test(n.title)).onclick({ preventDefault() {}, stopPropagation() {} });
  for (let i = 0; i < 4; i++) await settle();
  collections.set(card.context.props.sessionKey, data);
  const panel = await mount("panel", data, undefined, card.context.props.sessionKey, { focus: "activity" });
  detailViews.push(panel.view);
  const [lines] = [...panel.host.all()].filter(n => n.className === "taba-activity-diagnostics").map(n => n.children.map(c => c.textContent));
  assert.equal(lines.some(l => l.startsWith("Status:")), false);
  assert.equal(systemInfoCalls, 1, "a timed-out refresh still asks for the host's state");
  assert.equal(lines.at(-1), "Host: host load 0.5 on 4 cores (not saturated)");
});

test("a service action slow by its duration alone is shown with the host's busyness", async (t) => {
  systemInfoCalls = 0;
  systemInfo = { cpuCount: 8, loadAverage: [2, 2, 2] };
  t.mock.timers.enable({ apis: ["Date"], now: 5_000_000 });
  svcResult = () => { t.mock.timers.tick(11000); return { ok: true, result: { message: "started" } }; };
  const data = { ...profiledCollection(), services: [{ group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "absent" }] };
  const { host, view } = await mount("panel", data);
  try {
    titled(host, "preview: absent. Start it").onclick({ preventDefault() {}, stopPropagation() {} });
    for (let i = 0; i < 4; i++) await settle();
    assert.equal(systemInfoCalls, 1);
    assert.deepEqual([...host.all()].filter(n => n.className === "taba-activity-diagnostics").map(n => n.textContent), ["Host: host load 2 on 8 cores (not saturated)"]);
  } finally { t.mock.timers.reset(); svcResult = { ok: true, result: { message: "done" } }; systemInfo = {}; view.dispose(); }
});

test("system.info that never answers holds up neither the action nor its result, and the gateway's load stands in after 3 s", async (t) => {
  systemInfoCalls = 0;
  systemInfo = () => new Promise(() => {});
  svcResult = { ok: true, result: { message: "taba svc timed out after 30 s" } };
  const data = { ...profiledCollection(), services: [{ group: "api/web", path: "api/web/main", repo: "api", kind: "service", label: "preview", state: "absent" }] };
  const { host, view } = await mount("panel", data);
  const turns = async () => { for (let i = 0; i < 20; i++) await new Promise(setImmediate); };
  try {
    t.mock.timers.enable({ apis: ["setTimeout"] });
    titled(host, "preview: absent. Start it").onclick({ preventDefault() {}, stopPropagation() {} });
    await turns();
    assert.equal(systemInfoCalls, 1);
    assert.match(readable(host), /taba svc timed out after 30 s/, "the result is shown while system.info is pending");
    assert.equal([...host.all()].some(n => n.className === "taba-activity-diagnostics"), false);
    t.mock.timers.tick(2999);
    await turns();
    assert.equal([...host.all()].some(n => n.className === "taba-activity-diagnostics"), false);
    t.mock.timers.tick(1);
    await turns();
    assert.deepEqual([...host.all()].filter(n => n.className === "taba-activity-diagnostics").map(n => n.textContent), ["Host: host load 0.5 on 4 cores (not saturated)"]);
  } finally { t.mock.timers.reset(); svcResult = { ok: true, result: { message: "done" } }; systemInfo = {}; view.dispose(); }
});

test("a poll whose only change is the status profile does not change what the card shows; a change of badge does", async () => {
  const { collectionStamp } = await import("../dist/control-ui/v1/index.js");
  const entry = (statusProfile) => ({ data: { ...collection([repo("api")]), statusProfile }, error: null });
  const quiet = profiledCollection().statusProfile;
  const later = { ...quiet, runs: quiet.runs.map(r => ({ ...r, runMs: 12345, queuedMs: 17 })), gateway: { ...quiet.gateway, started: 9, host: { cpuCount: 4, loadAverage: [0.7, 0.6, 0.5] } } };
  assert.equal(collectionStamp(entry(quiet), "k-623"), collectionStamp(entry(later), "k-623"));
  assert.notEqual(collectionStamp(entry(quiet), "k-623"), collectionStamp(entry({ ...quiet, gateway: { ...quiet.gateway, inFlight: 3 } }), "k-623"));
});

test("time spent outside running, such as awaiting a person's confirmation, does not count towards a slow action", async (t) => {
  const { recordActivity } = await import("../dist/control-ui/v1/index.js");
  t.mock.timers.enable({ apis: ["Date"], now: 9_000_000 });
  try {
    const first = recordActivity("k-623-push", "p1", { repo: "api", action: "push", state: "running", status: "Preparing…" });
    assert.equal(first.startedAt, 9_000_000);
    t.mock.timers.tick(1000);
    assert.equal(recordActivity("k-623-push", "p1", { state: "running", status: "Still preparing…" }).startedAt, 9_000_000, "a running update keeps its start");
    recordActivity("k-623-push", "p1", { state: "confirmation", status: "Awaiting confirm" });
    t.mock.timers.tick(120000);
    const publishing = recordActivity("k-623-push", "p1", { state: "running", status: "Publishing…" });
    assert.equal(publishing.startedAt, 9_121_000, "running again starts the clock again");
  } finally { t.mock.timers.reset(); }
});

test("a refresh that got data and then failed on its follow-up still shows the runs behind that data", async () => {
  const data = profiledCollection();
  const card = await mount("composer", data);
  detailViews.push(card.view);
  let reads = 0;
  controlledCollection = () => (++reads === 1 ? { ok: true, result: { ...data, statusRead: { state: "refreshing", refreshing: true, at: null, ageMs: null } } } : { ok: false, error: "Synthetic follow-up failure" });
  try {
    await [...card.host.all()].find(n => n.tagName === "BUTTON" && /Updated .*Refresh/.test(n.title)).onclick({ preventDefault() {}, stopPropagation() {} });
    assert.equal(reads, 2, "the follow-up ran");
  } finally { controlledCollection = undefined; }
  const panel = await mount("panel", data, undefined, card.context.props.sessionKey, { focus: "activity" });
  detailViews.push(panel.view);
  const [lines] = [...panel.host.all()].filter(n => n.className === "taba-activity-diagnostics").map(n => n.children.map(c => c.textContent));
  assert.match(lines[0], /^Refresh: first data after /);
  assert.ok(lines.some(l => l.startsWith("Status: started; took 58 s")), lines.join("\n"));
});

test("a clicked refresh shows its status run's step and elapsed time in card and panel alike, and says when nothing changed (#245)", async () => {
  const data = collection([repo("api")]);
  const going = (message) => ({ ...collection([repo("api")]), statusRead: { state: "refreshing", at: 0, ageMs: 5000, refreshing: true, progress: { message, elapsedMs: 5000 } } });
  const card = await mount("composer", data);
  const panelHost = container(), panel = mounts.panel(panelHost, card.context);
  await settle();
  const control = (host) => [...host.all()].find(n => n.tagName === "BUTTON" && /Refresh$/.test(n.title ?? ""));
  const click = (host) => control(host).onclick({ preventDefault() {}, stopPropagation() {} });
  const progress = (host) => [...host.all()].filter(n => n.className === "taba-refresh-progress").map(n => n.textContent);
  const pending = [];
  controlledCollection = () => new Promise(resolve => pending.push(resolve));
  try {
    const refresh = click(card.host);
    await settle();
    assert.deepEqual([progress(card.host), progress(panelHost)], [["Refreshing… · 0s"], ["Refreshing… · 0s"]], "acknowledged before any answer");
    assert.equal(control(card.host).getAttribute("aria-busy"), "true");
    assert.equal(control(panelHost).getAttribute("aria-busy"), "true");
    for (const until = Date.now() + 3000; progress(card.host)[0] === "Refreshing… · 0s" && Date.now() < until;) await new Promise(resolve => setTimeout(resolve, 50));
    assert.match(progress(card.host)[0], /^Refreshing… · [1-9]\d*s$/, "elapsed time moves on while no answer comes");
    assert.deepEqual(progress(panelHost), progress(card.host));
    pending.shift()({ ok: true, result: going("Checking remote refs") });
    await settle(); await settle();
    const steady = control(card.host);
    assert.match(progress(card.host)[0], /^Refreshing: Checking remote refs · \d+s$/);
    assert.deepEqual(progress(panelHost), progress(card.host), "both views show the same refresh");
    await new Promise(resolve => setTimeout(resolve, 1100));
    pending.shift()({ ok: true, result: going("Collected pull request facts 2/5") });
    await settle(); await settle();
    assert.match(progress(card.host)[0], /^Refreshing: Collected pull request facts 2\/5 · \d+s$/);
    assert.equal(control(card.host), steady, "a new step changes the text, not the controls");
    void click(panelHost);
    await settle();
    assert.match(progress(panelHost)[0], /^Already refreshing: Collected pull request facts 2\/5 · \d+s$/);
    assert.equal(pending.length, 0, "a click while refreshing starts no read of its own");
    await new Promise(resolve => setTimeout(resolve, 1100));
    pending.shift()({ ok: true, result: { ...data, statusRead: { state: "complete", at: 0, ageMs: 0, refreshing: false } } });
    await refresh;
    await settle();
    assert.deepEqual(progress(card.host), []);
    assert.equal(control(card.host).getAttribute("aria-busy"), "false");
    assert.ok([...card.host.all()].some(n => n.className?.includes("header-feedback") && n.textContent === "Refreshed · no changes"));
    assert.match(panelHost.textContent, /Collection status refreshed in \d+s; nothing changed\./);
  } finally { controlledCollection = undefined; panel.dispose(); card.view.dispose(); }
});

test("a clicked refresh whose collection changed says it updated (#245)", async () => {
  const { host, view } = await mount("panel", collection([repo("api")]));
  controlledCollection = () => ({ ok: true, result: collection([repo("api", { ahead: 1, unpublished: 1 })]) });
  try {
    await [...host.all()].find(n => n.tagName === "BUTTON" && /Refresh$/.test(n.title ?? "")).onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    assert.match(host.textContent, /Collection status refreshed in \d+s; updated\./);
  } finally { controlledCollection = undefined; view.dispose(); }
});

test("a refresh clicked after a failed one shows its progress in the card beside the old failure (#245)", async () => {
  const card = await mount("composer", collection([repo("api")]));
  const click = () => [...card.host.all()].find(n => n.tagName === "BUTTON" && /Refresh$/.test(n.title ?? "")).onclick({ preventDefault() {}, stopPropagation() {} });
  const progress = () => [...card.host.all()].filter(n => n.className === "taba-refresh-progress").map(n => n.textContent);
  const pending = [];
  controlledCollection = () => ({ ok: false, error: "Synthetic refresh failure" });
  try {
    await click();
    await settle();
    assert.match(readable(card.host), /Refresh failed/);
    controlledCollection = () => new Promise(resolve => pending.push(resolve));
    const retry = click();
    await settle();
    assert.deepEqual(progress(), ["Refreshing… · 0s"]);
    pending.shift()({ ok: true, result: collection([repo("api")]) });
    await retry;
  } finally { controlledCollection = undefined; card.view.dispose(); }
});

test("a clicked refresh that only read its pull requests again says nothing changed (#245)", async () => {
  const read = (observedAt) => collection([repo("api", { pullRequestRead: { state: "complete", observedAt } })]);
  const { host, view } = await mount("panel", read("2026-12-08T00:00:00Z"));
  controlledCollection = () => ({ ok: true, result: read("2026-12-08T00:00:30Z") });
  try {
    await [...host.all()].find(n => n.tagName === "BUTTON" && /Refresh$/.test(n.title ?? "")).onclick({ preventDefault() {}, stopPropagation() {} });
    await settle();
    assert.match(host.textContent, /Collection status refreshed in \d+s; nothing changed\./);
  } finally { controlledCollection = undefined; view.dispose(); }
});
