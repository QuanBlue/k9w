// Dev mode: the cluster diagnostic of the header. The fixtures have a pod that keeps
// crashing (crashy, CrashLoopBackOff), so the line under the charts must show a warning
// with CrashLoop, the panel must list the pod in its findings table and open it, and Esc must close it.
import { expect, test } from "@playwright/test";
import { api, BASE, command, expectClean, loaded, NS, title, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

/** @type {import("@playwright/test").Page} */
let page;
let w;
/** The query of every /api/diag request the page made: "?ns=k9w-e2e" for a namespace, "" for all. */
const diagQueries = [];

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.pathname.endsWith("/api/diag")) diagQueries.push(u.search);
  });
});
test.afterAll(async () => page?.close());

const line = () => page.locator(".diag-line");
const panel = () => page.locator("[data-modal] .diag");

/** crashy spends a few seconds of each cycle running: ask the API until a report catches it waiting in a back-off. */
async function waitForCrashLoop(ns) {
  await expect
    .poll(
      async () => {
        const r = await api(page, "GET", `/api/diag?ns=${ns}`);
        return r.status === 200 ? r.body.pods.counts.CrashLoopBackOff : -1;
      },
      { timeout: 90_000, intervals: [2000] },
    )
    .toBeGreaterThanOrEqual(1);
}

test("the line under the charts shows a warning with CrashLoop for the namespace of the view", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await loaded(page);
  await waitForCrashLoop(NS);
  await page.reload();
  await loaded(page);
  await expect(line()).toBeVisible({ timeout: 20_000 });
  await expect(line()).toHaveAttribute("data-diag", /^(warn|crit)$/);
  await expect(line()).toContainText(/\d+ pods? CrashLoop/);
  await expect(line()).toContainText("▲");
  // Under the charts, in the header's last row, and read for this namespace.
  const box = await line().boundingBox();
  const charts = await page.locator(".pulse").boundingBox();
  expect(box.y).toBeGreaterThanOrEqual(charts.y + charts.height - 1);
  expect(diagQueries).toContain(`?ns=${NS}`);
  // A background call: it must not keep a login alive.
  await xshot(page, "diag-line");
});

const sumRows = () => panel().locator('[data-diag-table="summary"] .dg-tr[data-cat]');
const findRows = () => panel().locator('[data-diag-table="findings"] .dg-body .dg-tr');
const crashy = () => findRows().filter({ has: page.locator('[data-col="name"]', { hasText: /^crashy$/ }) }).filter({ has: page.locator('[data-col="reason"]', { hasText: "CrashLoopBackOff" }) });

test("a click opens the panel: a summary table of four checks over a findings table; Enter on the pod opens it, Esc closes", async () => {
  await line().click();
  await expect(panel()).toBeVisible();
  await expect(panel().locator(".diag-head")).toContainText(`namespace ${NS}`);
  // Summary: a row per check.
  await expect(sumRows()).toHaveCount(4);
  await expect(sumRows().nth(0)).toContainText("Nodes");
  await expect(sumRows().nth(1)).toContainText("Pods");
  await expect(sumRows().nth(2)).toContainText("Events (15m)");
  await expect(sumRows().nth(3)).toContainText("Control plane & API");
  await expect(sumRows().nth(1)).toContainText(/\d+ read, \d+ failing/);
  // Findings: the crashing pod, with its reason and namespace.
  await expect(panel().locator('[data-diag-table="findings"] .dg-th')).toContainText("NAMESPACE");
  const row = crashy().first();
  await expect(row).toBeVisible();
  await expect(row.locator('[data-col="reason"]')).toHaveText("CrashLoopBackOff");
  await expect(row.locator('[data-col="namespace"]')).toHaveText(NS);
  // Dev mode has no assistant: no Ask button.
  await expect(panel().locator(".diag-ask")).toHaveCount(0);
  // The table has no horizontal scrollbar.
  expect(await panel().evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
  // j / k move the selected finding.
  const first = findRows().first();
  await expect(first).toHaveClass(/(^| )sel( |$)/);
  if ((await findRows().count()) > 1) {
    await page.keyboard.press("j");
    await expect(findRows().nth(1)).toHaveClass(/(^| )sel( |$)/);
    await page.keyboard.press("k");
    await expect(first).toHaveClass(/(^| )sel( |$)/);
  }
  // The full message is in the detail line under the table.
  await row.click();
  await expect(row).toHaveClass(/(^| )sel( |$)/);
  await expect(panel().locator("[data-diag-detail]")).toContainText("crashy");
  await xshot(page, "diag-panel");

  await page.keyboard.press("Escape");
  await expect(panel()).toHaveCount(0);

  await line().click();
  await crashy().first().click();
  await page.keyboard.press("Enter");
  await expect(panel()).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods/crashy/describe$`));
  await expect(page.locator(".text-view")).toContainText("crashy");
  // Esc goes back to the list the finding came from.
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));

  // A click on the name opens it too; Tab moves to the summary, where Enter opens the list.
  await line().click();
  await crashy().first().locator(".dg-obj").click();
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods/crashy/describe$`));
  await page.keyboard.press("Escape");
  await line().click();
  await page.keyboard.press("Tab");
  await expect(sumRows().first()).toHaveClass(/(^| )sel( |$)/);
  await page.keyboard.press("j");
  await expect(sumRows().nth(1)).toHaveClass(/(^| )sel( |$)/);
  await page.keyboard.press("Enter");
  await expect(panel()).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
});

test("the ! key opens and closes the panel from the list, and r reads again", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await page.keyboard.press("!");
  await expect(panel()).toBeVisible();
  const before = w.requests.filter((r) => r.startsWith("GET /api/diag")).length;
  await page.keyboard.press("r");
  await expect.poll(() => w.requests.filter((r) => r.startsWith("GET /api/diag")).length).toBeGreaterThan(before);
  await page.keyboard.press("!");
  await expect(panel()).toHaveCount(0);
  // The key is in the help.
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help")).toContainText("Cluster diagnostic");
  await page.keyboard.press("Escape");
  // A filter prompt still takes "!" as text (it inverts the match).
  await page.keyboard.press("/");
  await page.keyboard.type("!zzz");
  await expect(panel()).toHaveCount(0);
  await page.keyboard.press("Escape");
});

test("all namespaces and cluster-wide lists read the whole cluster; nodes and events are listed", async () => {
  await page.goto(`${BASE}/ns/_all/pods`);
  await loaded(page);
  await expect(line()).toBeVisible();
  await expect.poll(() => diagQueries.at(-1)).toBe("");
  const r = await api(page, "GET", "/api/diag");
  expect(r.status).toBe(200);
  expect(r.cacheControl).toContain("no-store");
  expect(r.body.namespace).toBe("");
  expect(r.body.nodes.status).toBe("ok");
  expect(r.body.nodes.counts.total).toBeGreaterThan(0);
  expect(r.body.api.status).toBe("ok");
  expect(r.body.pods.counts.total).toBeGreaterThan(0);
  expect(["ok", "no_access"]).toContain(r.body.events.status);
  // Reading as the dev (kubeconfig) user: the report names no protected namespaces and has no logs.
  expect(JSON.stringify(r.body)).not.toMatch(/"logs"/);

  await page.keyboard.press("!");
  await expect(sumRows().nth(0)).toContainText(/\d+ total/);
  // A young crashy is running for a good part of each cycle, and a report is shared for 15 s: read
  // again until one catches it waiting in a back-off.
  await expect(async () => {
    await page.keyboard.press("r");
    await expect(crashy().first()).toBeVisible({ timeout: 2_000 });
  }).toPass({ timeout: 60_000 });
  // "open" goes to the pods of all namespaces.
  await sumRows().nth(1).locator(".diag-open").click();
  await expect(page).toHaveURL(/\/ns\/_all\/pods$/);

  // A bad scope is refused, a method other than GET too.
  expect((await api(page, "GET", "/api/diag?ns=Bad_NS")).status).toBe(400);
  expect((await api(page, "POST", "/api/diag", {})).status).toBe(405);
});

test("a narrow window hides the line like the charts", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await expect(line()).toBeVisible();
  await page.setViewportSize({ width: 900, height: 700 });
  await expect(line()).toBeHidden();
  await expect(page.locator(".pulse")).toBeHidden();
  await page.setViewportSize({ width: 1400, height: 820 });
  await expect(line()).toBeVisible();
});

test("screenshots: k9s dark and solarized light", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  for (const t of ["k9s", "solarized-light"]) {
    await command(page, `theme ${t}`);
    await expect(line()).toBeVisible();
    await page.keyboard.press("Escape");
    await xshot(page, `diag-line-${t}`);
    await page.keyboard.press("!");
    await expect(panel()).toBeVisible();
    await page.waitForTimeout(500); // the backdrop fades in
    await xshot(page, `diag-panel-${t}`);
    await page.keyboard.press("Escape");
    await expect(panel()).toHaveCount(0);
  }
  await command(page, "theme k9s");
  // The refused scope and method of the API checks show as failed requests in the console.
  await expectClean(page, w, [/Failed to load resource/]);
});
