import { loadControlUIFixtureAssets, serveControlUIFixtureAsset } from "./control-ui-fixture-assets.mjs";
// Synthetic card/sidebar geometry checks; no gateway or account is contacted.
// Usage: node openclaw-plugin/tools/check-repository-widths.mjs <playwright module> <output directory> [renderer file]
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { readFile, writeFile, mkdir } from "node:fs/promises";
import assert from "node:assert/strict";

const [playwrightPath, outputPath, rendererPath] = process.argv.slice(2);
if (!playwrightPath || !outputPath) throw Error("Pass a Playwright module and output directory");
const { chromium } = await import(pathToFileURL(resolve(playwrightPath)).href);
const out = resolve(outputPath);
await mkdir(out, { recursive: true });
const assets = await loadControlUIFixtureAssets(rendererPath);
const template = await readFile(new URL("tunnel-menu-fixture.html", import.meta.url), "utf8");
const names = ["component-library-workbench", "system-overview-documentation"];
const scenarios = {
  idle: names.map(name => ({ repo: name, owner: "example-org", forge: "bitbucket", sessionKey: `demo:${name}`, branch: "main", base: "origin/main", ahead: 0, behind: 0 })),
  facts: names.map((name, i) => ({ repo: name, owner: "example-org", forge: "bitbucket", sessionKey: `demo:${name}`, branch: "feature/improve-search", base: "origin/main", ahead: 2, unpublished: 2, behind: i + 1, dirty: i + 1 })),
  catchup: names.map((name, i) => ({ repo: name, owner: "example-org", forge: "bitbucket", sessionKey: `demo:${name}`, branch: "feature/improve-search", base: "origin/main", ahead: 0, behind: i + 1 })),
  subsession: names.map(name => ({ repo: name, owner: "example-org", forge: "bitbucket", sessionKey: `demo:${name}`, branch: "main", base: "origin/main", ahead: 0, behind: 0 })),
  extreme: [{ repo: `component-${"x".repeat(70)}`, owner: "example-org", forge: "bitbucket", sessionKey: "demo:long", branch: "feature/improve-search", base: "origin/main", ahead: 0, behind: 0 }],
};
// A sub-session row shows its own name, clipped to the Repository cell with its discard button kept in view.
const subSession = { name: `retained-task-${"y".repeat(60)}`, collection: "retained-task", repos: [{ repo: names[0], owner: "example-org", forge: "bitbucket", sessionKey: "demo:sub", branch: "retained-task", base: "origin/main", ahead: 0, behind: 0, toMerge: 1 }] };
const browser = await chromium.launch({ headless: true });
const results = [];
try {
  for (const [scenario, repos] of Object.entries(scenarios)) for (const view of ["card", "panel"]) for (const width of [320, 390, 760, 1037, 1440]) {
    const html = template.replace(/ repos:\[.*\],/, ` repos:${JSON.stringify(repos)},`)
      .replace(/ services:\[.*\]/, scenario === "subsession" ? ` services:[],subSessions:${JSON.stringify([subSession])}` : " services:[]")
      .replace("</style>", ":root{--bg:#0e1015;--card:#161920;--text:#bcbcc0;--text-strong:#f4f4f5;--muted:#8b8b94;--border:#252830}body{padding:16px;font:14px/1.55 system-ui,sans-serif}#stage>h1,#stage>p,#stage>footer,.composer{display:none}#panel{min-height:0}</style>");
    const page = await browser.newPage({ viewport: { width, height: 1000 }, deviceScaleFactor: 2 });
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.route("**/*", route => route.request().url() === "https://demo.invalid/"
      ? route.fulfill({ contentType: "text/html", body: html })
      : serveControlUIFixtureAsset(route, assets));
    await page.goto("https://demo.invalid/");
    await page.locator("#card details").waitFor();
    if (view === "card") await page.locator("#card details").evaluate(node => node.open = true);
    else await page.getByRole("button", { name: "Open the taba Collection panel", exact: true }).click();
    const root = page.locator(view === "card" ? "#card details" : "#panel");
    const labels = root.locator(".wtc-repo-label");
    await labels.first().waitFor();
    await page.evaluate(() => document.fonts.ready);
    await page.waitForTimeout(100);
    const metrics = await labels.evaluateAll(nodes => nodes.map(node => {
      const text = document.createRange();
      text.selectNodeContents(node);
      return { text: node.textContent, title: node.title, width: node.getBoundingClientRect().width, textWidth: text.getBoundingClientRect().width, parentTitle: node.parentElement.title };
    }));
    await root.screenshot({ path: `${out}/${scenario}-${view}-${width}.png` });
    assert.deepEqual(metrics.map(row => row.text), repos.map(repo => repo.repo));
    if (width >= 1037 && scenario !== "extreme") for (const row of metrics) assert(row.width + 1 >= row.textWidth, `${scenario}/${view}/${width}: ${row.text} needlessly clipped (${row.width}/${row.textWidth})`);
    if (width >= 1037 && scenario === "extreme") {
      assert(metrics[0].width < metrics[0].textWidth, "extreme names truncate instead of taking the whole row");
      assert(await root.locator(".wtc-repo-branch").evaluate(node => node.getBoundingClientRect().width > 100), "extreme names leave usable branch space");
    }
    for (let i = 0; i < metrics.length; i++) {
      const label = labels.nth(i);
      await label.waitFor({ state: "visible" });
      const before = await label.boundingBox();
      await label.hover();
      // The revealed name stops at the table's edge rather than widening the view.
      const reveal = await label.evaluate(node => ({ right: node.firstElementChild.getBoundingClientRect().right, edge: node.closest(".wtc-table").getBoundingClientRect().right })); // taba:allow-wtc: existing control-UI class names
      assert(reveal.right <= reveal.edge + 1, `${scenario}/${view}/${width}: hover reveal passes the table edge (${reveal.right} > ${reveal.edge})`);
      // The reveal only paints: the label's own box opens the repository, the rest reaches the controls beneath.
      const hits = await label.evaluate(node => {
        const own = node.getBoundingClientRect(), shown = node.firstElementChild.getBoundingClientRect(), y = own.top + own.height / 2;
        const inside = document.elementFromPoint(own.left + Math.min(4, own.width / 2), y);
        const past = shown.right > own.right + 6 ? document.elementFromPoint(own.right + 4, y) : null;
        return { inside: node.contains(inside), past: past ? node.contains(past) : null };
      });
      assert(hits.inside, `${scenario}/${view}/${width}: the label itself stays clickable`);
      assert.notEqual(hits.past, true, `${scenario}/${view}/${width}: hover reveal swallows clicks meant for the row`);
      assert.equal(await label.getAttribute("title"), `example-org/${repos[i].repo}`);
      assert.deepEqual(await label.boundingBox(), before, "hover must not change layout");
      await label.focus();
      assert.deepEqual(await label.boundingBox(), before, "focus must not change layout");
    }
    if (scenario === "subsession") {
      const sub = await root.locator(`[title^="Sub-session ${subSession.name}:"]`).evaluate(node => {
        const cell = node.parentElement.getBoundingClientRect(), name = node.children[1], discard = node.querySelector("button");
        return { cell: cell.right, wrapper: node.getBoundingClientRect().right, discard: discard?.getBoundingClientRect().right, clipped: name.scrollWidth > name.clientWidth };
      });
      assert(sub.wrapper <= sub.cell + 1, `${scenario}/${view}/${width}: sub-session name leaves its cell (${sub.wrapper} > ${sub.cell})`);
      assert(sub.discard !== undefined && sub.discard <= sub.cell + 1, `${scenario}/${view}/${width}: sub-session discard button is pushed out of its cell`);
      assert(sub.clipped, `${scenario}/${view}/${width}: a 74-character sub-session name is clipped, not laid out in full`);
    }
    assert.equal(await root.evaluate(node => node.scrollWidth > node.clientWidth + 1), false, `${scenario}/${view}/${width}: view overflow`);
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
    if (scenario === "catchup") {
      const branches = root.locator(".wtc-repo-branch");
      const before = await branches.evaluateAll(nodes => nodes.map(node => node.getBoundingClientRect().x));
      await root.locator('button[title^="2 new on main."]').click();
      await root.locator('.wtc-repo-warning button').waitFor();
      const after = await branches.evaluateAll(nodes => nodes.map(node => node.getBoundingClientRect().x));
      if (width >= 760) assert.deepEqual(after, before, "an action error must not shift shared branch columns");
      await root.screenshot({ path: `${out}/${scenario}-${view}-${width}-failure.png` });
    }
    assert.deepEqual(errors, []);
    await page.evaluate(() => document.activeElement?.blur());
    await page.mouse.move(0, 0);
    results.push({ scenario, view, width, metrics });
    await page.close();
  }
  await writeFile(`${out}/results.json`, JSON.stringify(results, null, 2));
  console.log(`${results.length} repository width/hover scenarios passed`);
} finally { await browser.close(); }
