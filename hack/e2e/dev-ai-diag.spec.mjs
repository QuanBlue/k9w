// Dev mode with the assistant on: the cluster diagnostic's "Ask the assistant" opens the
// panel with a question about the findings in its input (not sent) and the context chip.
import { expect, test } from "@playwright/test";
import { gotoList, ui } from "./ai-lib.mjs";
import { api, expectClean, NS, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

/** @type {import("@playwright/test").Page} */
let page;
let w;
let U;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
  U = ui(page);
});
test.afterAll(async () => page?.close());

const panel = () => page.locator("[data-modal] .diag");

test("Ask the assistant puts the findings in the assistant's input, with the context chip, and sends nothing", async () => {
  await gotoList(page, "pods");
  await expect
    .poll(async () => (await api(page, "GET", `/api/diag?ns=${NS}`)).body?.pods?.counts?.CrashLoopBackOff ?? 0, { timeout: 90_000, intervals: [2000] })
    .toBeGreaterThanOrEqual(1);
  await page.keyboard.press("!");
  await expect(panel()).toBeVisible();
  await expect(page.locator("[data-modal] .diag-ask")).toBeVisible();
  await page.keyboard.press("a");
  await expect(panel()).toHaveCount(0);
  await expect(U.dock).toBeVisible();
  await expect(U.input).toHaveValue(/cluster diagnostic/i, { timeout: 20_000 });
  await expect(U.input).toHaveValue(/CrashLoopBackOff \(Pod k9w-e2e\/crashy\)/);
  await expect(U.input).toHaveValue(/what should I check first/i);
  await expect(page.locator(".ai-chip")).toBeVisible();
  await xshot(page, "diag-ask");
  // The person reads it and presses Enter: nothing was sent by itself.
  expect(w.sent.filter((s) => s.includes('"kind":"ask"'))).toEqual([]);
  await expectClean(page, w);
});
