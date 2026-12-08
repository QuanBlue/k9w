// Dev mode with --rightsizing (off by default): :rsz opens the sizing report, 1-4 switch its
// tabs, and x exports the tab as a CSV file. Without a Prometheus the volumes and nodes tabs
// say what they need; the workloads come from k9w's own samples.
import { expect, test } from "@playwright/test";
import { BASE, NS, command, expectClean, title, trackCsp, watch, xshot } from "./lib.mjs";

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

test("the tabs of :rsz and the CSV export", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await command(page, "rsz");
  await expect(title(page)).toContainText("Right-sizing");
  for (const [key, name] of [["2", "Volumes"], ["3", "Nodes"], ["1", "Workloads"]]) {
    await page.keyboard.press(key);
    await expect(page.locator("li.menu-active").first()).toContainText(name);
  }
  await page.keyboard.press("4");
  await expect(page.getByText("The totals of the report scaled linearly")).toBeVisible();
  await page.keyboard.press("1");
  await page.keyboard.press("x");
  await expect(page.getByRole("dialog")).toContainText("Export");
  const download = page.waitForEvent("download");
  await page.keyboard.press("2");
  const file = await download;
  expect(file.suggestedFilename()).toMatch(/^k9w-sizing-.*-\d{8}\.csv$/);
  await xshot(page, "rightsizing");
  await expectClean(page, w);
});
