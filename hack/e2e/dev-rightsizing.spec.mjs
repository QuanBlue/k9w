// Dev mode with --rightsizing (off by default): :rsz opens the sizing report, [ / ] switch its
// tabs, 0-9 switch namespaces, v groups rows, p cycles the period, o sets options, and x exports
// the tab as a CSV file. Without a Prometheus the volumes and nodes tabs say what they need; the
// workloads come from k9w's own samples.
import { expect, test } from "@playwright/test";
import { BASE, NS, command, expectClean, grid, loaded, title, trackCsp, watch, xshot } from "./lib.mjs";

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

/**
 * Waits until a table tab of :rsz has mounted (past the lazyView Loading… placeholder),
 * finished loading, registered the rightsizing key hints, and focused its grid.
 */
async function tabReady(page, name) {
  await expect(page.locator(".banner.info")).toHaveCount(0);
  await expect(page.locator(".view-spin")).toHaveCount(0);
  await expect(page.locator(".rs-tab.rs-tab-on")).toHaveText(name);
  await expect(page.locator(".menu")).toContainText("Period");
  await expect(page.locator(".menu")).toContainText("Options");
  await expect(page.locator(".menu")).toContainText("Export");
  await expect(grid(page)).toHaveAttribute("aria-label", `Right-sizing: ${name}`);
  await expect(grid(page)).toBeFocused();
}

/** Waits until the Projection tab is mounted, shows its hints and owns focus. */
async function projectionReady(page) {
  await expect(page.locator(".banner.info")).toHaveCount(0);
  await expect(page.locator(".view-spin")).toHaveCount(0);
  await expect(page.locator(".rs-tab.rs-tab-on")).toHaveText("Projection");
  await expect(page.locator(".menu")).toContainText("Export");
  await expect(page.getByText("The totals of the report scaled linearly")).toBeVisible();
  await expect(grid(page)).toHaveAttribute("aria-label", "Projection");
  await expect(grid(page)).toBeFocused();
}

/** Meta line inside the right-sizing card (period, headroom, group, source). */
const meta = (page) => page.locator(".rs-meta");
/** Toolbar export button inside the right-sizing card. */
const exportBtn = (page) => page.getByRole("button", { name: "export (x)", exact: true });

test("the tabs of :rsz and the CSV export", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "rsz");
  // The title names what one row stands for (its grouping), not the namespace scope.
  await expect(title(page)).toContainText(/Right-sizing\((workload|namespace)\)/);
  await tabReady(page, "Workloads");
  await expect(title(page)).not.toContainText("headroom");
  await expect(title(page)).not.toContainText("metrics-server");

  // Namespace favourites (0-9) live in the header; 1 switches to default and 0 returns to all.
  await expect(page.locator(".menu .mk-num").first()).toHaveText("<0>");
  await page.keyboard.press("1");
  await expect(page).toHaveURL(/\/ns\/default\/rightsizing$/);
  await tabReady(page, "Workloads");
  await page.keyboard.press("0");
  await expect(page).toHaveURL(/\/ns\/_all\/rightsizing$/);
  await tabReady(page, "Workloads");

  for (const [key, name] of [["]", "Volumes"], ["]", "Nodes"], ["[", "Volumes"], ["[", "Workloads"]]) {
    await page.keyboard.press(key);
    await tabReady(page, name);
    await expect(exportBtn(page)).toBeVisible();
  }

  // v cycles grouping on Workloads (rows <-> by namespace).
  await page.keyboard.press("v");
  await expect(meta(page)).toContainText("group by namespace");
  await expect(title(page)).not.toContainText("by namespace");
  await expect(page.getByRole("columnheader", { name: "CONTAINERS", exact: true })).toBeVisible();
  await expect(grid(page)).toBeFocused();
  await page.keyboard.press("v");
  await expect(meta(page)).not.toContainText("by namespace");
  await expect(page.getByRole("columnheader", { name: "CONTAINER", exact: true })).toBeVisible();
  await expect(grid(page)).toBeFocused();

  // p cycles the report period (7d -> 30d -> 1d -> 7d without Prometheus).
  await expect(meta(page)).toContainText("7d");
  await expect(meta(page)).toContainText("headroom 20%");
  await expect(title(page)).not.toContainText("headroom 20%");
  await expect(title(page)).not.toContainText("7d");
  for (const next of ["30d", "1d", "7d"]) {
    const resp = page.waitForResponse((r) => r.url().includes("/api/rightsizing/report") && r.url().includes(`period=${next}`) && r.ok());
    await page.keyboard.press("p");
    await resp;
    await expect(meta(page)).toContainText(next);
    await expect(meta(page)).toContainText("headroom 20%");
    await expect(title(page)).not.toContainText("headroom 20%");
    await tabReady(page, "Workloads");
  }

  // o opens the options dialog: apply a headroom override, cancel with Esc, then restore defaults.
  await page.keyboard.press("o");
  await expect(page.locator("[data-modal]")).toContainText("Report options");
  await expect(page.locator("#rs-opt-headroom")).toBeFocused();
  await page.locator("#rs-opt-headroom").fill("25");
  const applyResp = page.waitForResponse((r) => r.url().includes("/api/rightsizing/report") && r.url().includes("headroom=25") && r.ok());
  await page.keyboard.press("Enter");
  await applyResp;
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  await expect(meta(page)).toContainText("headroom 25%");
  await expect(title(page)).not.toContainText("headroom");
  await tabReady(page, "Workloads");

  await page.keyboard.press("o");
  await expect(page.locator("[data-modal]")).toContainText("Report options");
  await expect(page.locator("#rs-opt-headroom")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  await expect(meta(page)).toContainText("headroom 25%");
  await tabReady(page, "Workloads");

  await page.keyboard.press("o");
  await expect(page.locator("[data-modal]")).toContainText("Report options");
  await expect(page.locator("#rs-opt-headroom")).toBeFocused();
  await page.getByRole("button", { name: "<Defaults>", exact: true }).click();
  await expect(page.locator("#rs-opt-headroom")).toHaveValue("");
  const resetResp = page.waitForResponse((r) => r.url().includes("/api/rightsizing/report") && !r.url().includes("headroom=") && r.ok());
  await page.getByRole("button", { name: "<OK>", exact: true }).click();
  await resetResp;
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  await expect(meta(page)).toContainText("headroom 20%");
  await expect(title(page)).not.toContainText("headroom");
  await tabReady(page, "Workloads");

  // Projection tab ([ wraps from Workloads): Enter focuses its first input, Escape leaves it back to the page, then ] ] goes to Volumes.
  await page.keyboard.press("[");
  await projectionReady(page);
  await expect(title(page)).toHaveText("Right-sizing(all)");
  await expect(exportBtn(page)).toBeVisible();
  await expect(meta(page)).toContainText("period 7d");
  await expect(meta(page)).toContainText("headroom 20%");
  await page.keyboard.press("Enter");
  await expect(page.getByLabel("users now")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(grid(page)).toBeFocused();
  await page.keyboard.press("]");
  await tabReady(page, "Workloads");
  await page.keyboard.press("]");
  await tabReady(page, "Volumes");

  // v cycles grouping on Volumes (rows -> by namespace -> by StorageClass -> rows).
  await page.keyboard.press("v");
  await expect(meta(page)).toContainText("group by namespace");
  await expect(title(page)).not.toContainText("by namespace");
  await expect(page.getByRole("columnheader", { name: "COUNT", exact: true })).toBeVisible();
  await expect(grid(page)).toBeFocused();
  await page.keyboard.press("v");
  await expect(meta(page)).toContainText("group by StorageClass");
  await expect(title(page)).not.toContainText("by StorageClass");
  await expect(grid(page)).toBeFocused();
  await page.keyboard.press("v");
  await expect(meta(page)).not.toContainText("by StorageClass");
  await expect(page.getByRole("columnheader", { name: "STORAGECLASS", exact: true })).toBeVisible();
  await expect(grid(page)).toBeFocused();

  // x opens the Export picker; wait for its list to take focus before ArrowDown + Enter.
  await page.keyboard.press("x");
  await expect(page.locator("[data-modal]")).toContainText("Export");
  await expect(page.locator(".picker-list")).toBeFocused();
  await expect(page.getByText("CSV of this tab")).toBeVisible();
  await page.keyboard.press("ArrowDown");
  await expect(page.locator(".picker-item.sel")).toContainText("CSV of this tab");
  const download = page.waitForEvent("download");
  await page.keyboard.press("Enter");
  const file = await download;
  expect(file.suggestedFilename()).toMatch(/^k9w-sizing-.*-\d{8}\.csv$/);
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  await expect(grid(page)).toBeFocused();

  // Clicking the toolbar "export (x)" button opens the same picker, downloads, and returns focus to #main-grid.
  await exportBtn(page).click();
  await expect(page.locator("[data-modal]")).toContainText("Export");
  await expect(page.locator(".picker-list")).toBeFocused();
  const btnDownload = page.waitForEvent("download");
  await page.getByRole("option", { name: /CSV of this tab/ }).click();
  const btnFile = await btnDownload;
  expect(btnFile.suggestedFilename()).toMatch(/^k9w-sizing-.*-\d{8}\.csv$/);
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  await expect(grid(page)).toBeFocused();
  await xshot(page, "rightsizing");
  await expectClean(page, w);
});

test("keys work after a slow :rsz chunk finishes loading", async ({ browser }) => {
  // Fresh page so the RightSizingView chunk is not cached; hold it until the Loading… placeholder shows.
  const p = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  const pw = watch(p);
  await trackCsp(p);
  let release;
  const held = new Promise((r) => (release = r));
  await p.route(/\/assets\/RightSizingView-[\w-]+\.js$/, async (route) => {
    await held;
    await route.continue();
  });
  await p.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(p);
  await command(p, "rsz");
  await expect(title(p)).toContainText("Right-sizing");
  await expect(p.locator(".banner.info")).toHaveText("Loading…");
  release();
  await tabReady(p, "Workloads");
  await p.keyboard.press("]");
  await tabReady(p, "Volumes");
  await expectClean(p, pw);
  await p.close();
});
