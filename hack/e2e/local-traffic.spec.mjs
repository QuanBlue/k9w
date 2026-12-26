// The traffic map (:traffic) in local mode, from the service graph series of fake-prom.mjs
// (FAKE_PROM_TRAFFIC=1). It is off until a super-admin turns it on in Admin > Clusters. The viewer
// reads every namespace; the scoped account reads only k9w-e2e, and nothing it receives may name
// what is in k9w-e2e-ops: that is checked on the raw answers, not only on the page.
import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { api, BASE, command, enroll, expectClean, grid, kubectl, loaded, NS, selectRow, signIn, signOut, title, trackCsp, uiShot, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh local-traffic`);
  return v;
};
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), secret: "", recovery: [] };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };
const scoped = { name: env("E2E_SCOPED"), pw: env("E2E_SCOPED_PW"), secret: "", recovery: [] };
const OPS = "k9w-e2e-ops";
const HIDDEN = /ops-web|ops-sts|k9w-e2e-ops/;

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

const cells = () => page.locator("#main-grid .tbody [role=row]").allInnerTexts();
const edgeRow = (from, to) => page.locator("#main-grid .tbody [role=row]").filter({ hasText: from }).filter({ hasText: to }).first();
const map = (q) => api(page, "GET", `/api/traffic?${q}`);
const edges = (m) => m.edges.map((e) => `${e.from} > ${e.to}`).sort();

async function openTraffic(ns) {
  await command(page, `traffic ${ns}`);
  await expect(title(page)).toContainText("Traffic");
  await shown();
}

/** The graph, or the table once it was chosen. */
async function shown() {
  await expect(page.locator(".tm-node, #main-grid .tbody [role=row]").first()).toBeVisible({ timeout: 20_000 });
}

/** The map opens on the graph; the choice of the table is remembered. */
async function toTable() {
  await expect(page.locator(".tm-node").first()).toBeVisible();
  await page.keyboard.press("v");
  await expect(page.locator(".tm-node")).toHaveCount(0);
  await expect(grid(page)).toBeVisible();
}

test("off by default: the command and the API say so", async () => {
  await page.goto(BASE);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(page.locator(".frame-title").first()).toBeVisible();
  const r = await map(`namespace=${NS}&window=15m`);
  expect(r.status).toBe(403);
  expect(JSON.stringify(r.body)).toContain("feature_disabled");
  const me = await api(page, "GET", "/api/me");
  expect(me.body.features.trafficmap ?? false).toBe(false);
});

test("a super-admin turns it on; the source is detected", async () => {
  const was = await api(page, "GET", "/api/admin/clusters/default/traffic");
  expect(was.status).toBe(200);
  expect(was.body).toMatchObject({ enabled: false, source: "auto", writable: true });
  expect(was.body.detected).toMatchObject({ otel: true, obi: false, labels: true });
  const bad = await api(page, "PUT", "/api/admin/clusters/default/traffic", { source: "jaeger" });
  expect(bad.status).toBe(400);
  const on = await api(page, "PUT", "/api/admin/clusters/default/traffic", { enabled: true });
  expect(on.status).toBe(200);
  expect(on.body).toMatchObject({ enabled: true, enabledSource: "web" });
  await page.reload();
  await expect(page.locator(".frame-title").first()).toBeVisible();
});

test("the admin sees every edge: table, detail, graph and focus", async () => {
  await openTraffic("all");
  const all = await map("window=15m");
  expect(all.body.supported).toBe(true);
  expect(edges(all.body)).toEqual(
    [
      `Deployment/${NS}/chatter > Deployment/${NS}/web`,
      `Deployment/${NS}/web > External`,
      `Deployment/${OPS}/ops-web > Deployment/${NS}/web`,
      `StatefulSet/${OPS}/ops-sts > Deployment/${OPS}/ops-web`,
      `UntracedCaller > Deployment/${NS}/web`,
    ].sort(),
  );
  await toTable();
  await expect(page.locator("[data-traffic-disclaimer]")).toHaveText("No arrow means not seen, not unused.");
  await expect(edgeRow("chatter", "web")).toContainText("50.0% fail");
  await uiShot(page, "traffic-table");

  await edgeRow("chatter", "web").click();
  await page.keyboard.press("Enter");
  const detail = page.locator("[data-modal]");
  await expect(detail).toContainText("p95");
  await expect(detail).toContainText("250.0 ms");
  await expect(detail).toContainText("50.0% of the calls fail");
  // Pointing at the trend tells the time and the values there; nothing makes the dialog scroll sideways.
  await detail.locator(".tm-chart-plot").hover();
  await expect(detail.locator("[data-traffic-tip]")).toContainText(/\d\d:\d\d:\d\d[\s\S]*rps/);
  expect(await detail.evaluate((el) => [el, ...el.querySelectorAll("div")].some((e) => e.clientWidth > 0 && e.scrollWidth > e.clientWidth + 1))).toBe(false);
  await uiShot(page, "traffic-detail");
  await page.keyboard.press("Escape");
  await expect(detail).toHaveCount(0);

  await page.keyboard.press("v");
  await expect(page.locator(".tm-node")).toHaveCount(all.body.nodes.length);
  await expect(page.locator(".tm-edge-line")).toHaveCount(5);
  // Cards lie in zones, tell their pods, and mark the failing callee; pointing at one dims the rest.
  await expect(page.locator('.tm-zone[data-zone="outside"]')).toContainText("CALLERS");
  await expect(page.locator('.tm-zone[data-zone="external"]')).toContainText("DEPENDENCIES");
  const card = (name) => page.locator(`.tm-node[aria-label^="${name},"]`);
  await expect(card(`${NS}/web`)).toHaveAttribute("aria-label", /\d+\/\d+ ready.*of calls fail/);
  await card(`${NS}/chatter`).hover();
  await expect(card(`${OPS}/ops-sts`)).toHaveClass(/tm-node-away/);
  await expect(card(`${NS}/web`)).not.toHaveClass(/tm-node-away/);
  await page.mouse.move(2, 2);
  await expect(page.locator(".tm-node-away")).toHaveCount(0);
  await uiShot(page, "traffic-graph");

  // One panel per namespace; a panel can be dragged, the others stay, and it is still there after a reload.
  const panel = (ns) => page.locator(`.tm-zone[data-zone="ns:${ns}"]`);
  const at = (ns) => panel(ns).locator(".tm-zone-box").evaluate((e) => [e.getAttribute("x"), e.getAttribute("y")].join());
  const [web0, ops0] = [await at(NS), await at(OPS)];
  const top = page.locator(`[data-zone-head="ns:${OPS}"]`);
  const head = await top.locator(".tm-zone-head").boundingBox();
  await page.mouse.move(head.x + 20, head.y + 8);
  await page.mouse.down();
  await page.mouse.move(head.x + 40, head.y + 80, { steps: 5 });
  await page.mouse.move(head.x + 50, head.y + 190, { steps: 5 });
  await page.mouse.up();
  await expect.poll(() => at(OPS)).not.toBe(ops0);
  expect(await at(NS)).toBe(web0);
  const ops1 = await at(OPS);
  await page.reload();
  await shown();
  await expect(panel(OPS)).toBeVisible();
  expect(await at(OPS)).toBe(ops1);
  await page.locator("#main-grid").focus();
  await page.keyboard.press("u");
  await expect.poll(() => at(OPS)).toBe(ops0);

  // A chosen card dims what it has no arrow with; Esc lets go of it and stays in the graph.
  await card(`${NS}/chatter`).click();
  await page.mouse.move(2, 2);
  await expect(card(`${OPS}/ops-sts`)).toHaveClass(/tm-node-away/);
  // Its details open beside the graph and follow the keys; an arrow in them opens its own detail.
  const side = page.locator("[data-traffic-side]");
  await expect(side).toContainText("chatter");
  await expect(side.getByRole("button", { name: /web.*50\.0% fail/ })).toBeVisible();
  await page.keyboard.press("ArrowRight");
  await expect(side).toContainText(/Called by\s*\[3\]/);
  // The details and the map start on one line.
  const [stage, aside] = await Promise.all([page.locator("#main-grid"), side].map((l) => l.boundingBox()));
  expect(Math.abs(stage.y - aside.y)).toBeLessThan(1);
  expect(Math.abs(stage.y + stage.height - aside.y - aside.height)).toBeLessThan(1);
  // The arrows whose dashes run are in a layer of their own.
  // Each takes its own clicks there, so an arrow under it does not get them.
  const lit = await page.locator(".tm-edges-lit .tm-edge-line").count();
  expect(lit).toBeGreaterThan(0);
  await expect(page.locator(".tm-edges-lit .tm-edge-hit")).toHaveCount(lit);
  await uiShot(page, "traffic-side");
  await side.getByRole("button", { name: /chatter/ }).click();
  await expect(detail).toContainText("50.0% of the calls fail");
  await page.keyboard.press("Escape");
  await expect(detail).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(side).toHaveCount(0);
  // The panel covered a card: with the pointer still there, that card would light up and dim others.
  await page.mouse.move(2, 2);
  await expect(page.locator(".tm-node-away")).toHaveCount(0);

  // Describe, pods and logs open in the details; the map, the address and the graph stay.
  const mapUrl = page.url();
  await card(`${NS}/chatter`).click();
  const tab = (name) => side.getByRole("button", { name, exact: true });
  await tab("Describe").click();
  await expect(side.locator(".text-view")).toContainText(/Name:\s+chatter/);
  await expect(page.locator(".tm-node").first()).toBeVisible();
  await uiShot(page, "traffic-side-describe");
  await tab("Pods").click();
  const podRow = side.locator("#main-grid .tbody [role=row]").first();
  await expect(podRow).toContainText("chatter-");
  // The keys go to the list: a filter, Enter to the containers, Esc back up.
  await page.keyboard.press("/");
  await page.keyboard.type("chatter-");
  await page.keyboard.press("Enter");
  await expect(side.locator(".frame-title")).toContainText("</chatter->");
  await page.keyboard.press("Escape");
  await expect(side.locator(".frame-title")).not.toContainText("</");
  await uiShot(page, "traffic-side-pods");
  await page.keyboard.press("Enter");
  await expect(side.locator(".frame-title")).toContainText("Containers");
  await page.keyboard.press("Escape");
  await expect(podRow).toContainText("chatter-");
  expect(page.url()).toBe(mapUrl);
  await tab("Logs").click();
  await expect(side.locator(".log-view")).toBeVisible();
  await uiShot(page, "traffic-side-logs");
  // As a page, and back to the graph with the same view open.
  await side.getByRole("button", { name: "Full page" }).click();
  await expect(page).toHaveURL(/\/deployments\/chatter\/logs/);
  await expect(side).toHaveCount(0);
  await page.goBack();
  await expect(page.locator(".tm-node").first()).toBeVisible();
  await expect(side.locator(".log-view")).toBeVisible();
  await expect(tab("Logs")).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("Escape");
  await expect(side.locator(".log-view")).toHaveCount(0);
  await expect(side).toContainText("Called by");
  await page.keyboard.press("Escape");
  await expect(side).toHaveCount(0);
  await page.mouse.move(2, 2);

  // Hide a namespace, take the picture, and show it again.
  await top.locator(".tm-zone-btn").click();
  await expect(panel(OPS)).toHaveCount(0);
  await expect(card(`${OPS}/ops-web`)).toHaveCount(0);
  const [png] = await Promise.all([page.waitForEvent("download"), page.getByRole("button", { name: "Save the whole graph as an image (i)" }).click()]);
  expect(png.suggestedFilename()).toMatch(/^k9w-traffic-default-all-.*\.png$/);
  expect(readFileSync(await png.path()).subarray(1, 4).toString()).toBe("PNG");
  await page.getByRole("button", { name: `Show namespace ${OPS}` }).click();
  await expect(panel(OPS)).toBeVisible();
  await top.locator(".tm-zone-btn").click();
  await expect(panel(OPS)).toHaveCount(0);
  await page.locator("#main-grid").focus();
  await page.keyboard.press("n");
  await page.keyboard.press("a");
  await page.keyboard.press("Escape");
  await expect(panel(OPS)).toBeVisible();
  await page.keyboard.press("b");
  await expect(page.locator('.tm-zone[data-zone="services"]')).toBeVisible();
  await page.keyboard.press("b");
  await page.keyboard.press("v");
  await expect(grid(page)).toBeVisible();

  // Shift-V on a Deployment opens the map around it.
  await page.goto(`${BASE}/ns/${NS}/deployments`);
  await loaded(page);
  await selectRow(page, "chatter");
  await page.keyboard.press("Shift+V");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/deployments/chatter/traffic`));
  await expect(edgeRow("chatter", "web")).toBeVisible();
  expect((await cells()).join("\n")).not.toContain("ops-web");
});

test("the Delete dialog says who still calls the workload", async () => {
  await page.goto(`${BASE}/ns/${NS}/deployments`);
  await loaded(page);
  await selectRow(page, "web");
  await page.keyboard.press("Control+d");
  await expect(page.locator("[data-traffic-callers]")).toContainText("chatter");
  await expect(page.locator("[data-traffic-callers]")).toContainText("in the last 24 h");
  await page.keyboard.press("Escape");
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  expect(kubectl("-n", NS, "get", "deploy", "web", "-o", "name")).toContain("web");
  await signOut(page);
});

test("the scoped account never receives a name of the other namespace", async () => {
  await signIn(page, scoped);
  await enroll(page, scoped);
  await expect(page.locator(".frame-title").first()).toBeVisible();

  const raw = [];
  page.on("response", async (r) => {
    // An edge answer repeats the two names of the question; the pair check below compares it instead.
    if (r.url().includes("/api/traffic") && !r.url().includes("/api/traffic/edge")) raw.push(await r.text().catch(() => ""));
  });
  await openTraffic(NS);
  await toTable();
  // One namespace: its calls with the others come on request.
  await expect(edgeRow("chatter", "web")).toBeVisible();
  await expect(edgeRow("Other namespaces", "web")).toHaveCount(0);
  await page.keyboard.press("o");
  await expect(edgeRow("Other namespaces", "web")).toBeVisible();
  await uiShot(page, "traffic-scoped");

  const web = `kind=Deployment&namespace=${NS}&name=web`;
  const ask = {
    map: await map(`namespace=${NS}&window=15m`),
    all: await map("window=15m"),
    focus: await api(page, "GET", `/api/traffic/focus?${web}&hops=2&window=15m`),
    callers: await api(page, "GET", `/api/traffic/callers?${web}`),
  };
  for (const [k, r] of Object.entries(ask)) {
    expect(r.status, k).toBe(200);
    expect(JSON.stringify(r.body), k).not.toMatch(HIDDEN);
  }
  expect(edges(ask.map.body)).toEqual(
    [`Deployment/${NS}/chatter > Deployment/${NS}/web`, `Deployment/${NS}/web > External`, `OtherNamespaces > Deployment/${NS}/web`, `UntracedCaller > Deployment/${NS}/web`].sort(),
  );
  expect(ask.callers.body.otherNamespaces).toBe(true);
  // Neither the database's address nor the number of hidden callers is told.
  expect(JSON.stringify(ask.map.body)).not.toContain("db.outside.example");

  // A hidden pair answers as one that does not exist.
  const pair = (from, to) => api(page, "GET", `/api/traffic/edge?window=15m&from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`);
  const hidden = await pair(`StatefulSet/${OPS}/ops-sts`, `Deployment/${OPS}/ops-web`);
  const absent = await pair(`StatefulSet/${OPS}/nothing`, `Deployment/${OPS}/nowhere`);
  expect(hidden.status).toBe(absent.status);
  const mask = (r) => JSON.stringify(r.body).replaceAll(/ops-sts|ops-web|nothing|nowhere/g, "X");
  expect(mask(hidden)).toBe(mask(absent));

  // The other namespace by name: refused or empty, never its edges.
  const ops = await map(`namespace=${OPS}&window=15m`);
  expect(ops.body?.edges ?? []).toEqual([]);
  expect(JSON.stringify(ops.body)).not.toMatch(/ops-web|ops-sts/);
  expect(raw.join("\n")).not.toMatch(HIDDEN);
  expect((await api(page, "PUT", "/api/admin/clusters/default/traffic", { enabled: false })).status).toBe(403);
  await signOut(page);
});

test("a viewer of every namespace gets the full map right after", async () => {
  await signIn(page, viewer);
  await enroll(page, viewer);
  await expect(page.locator(".frame-title").first()).toBeVisible();
  const r = await map("window=15m");
  expect(edges(r.body)).toContain(`StatefulSet/${OPS}/ops-sts > Deployment/${OPS}/ops-web`);
  await expectClean(page, w, [/403/, /400/]);
});
