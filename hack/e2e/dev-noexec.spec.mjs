// Dev mode without --feature-exec: the shell key explains itself and sends nothing.
import { expect, test } from "@playwright/test";
import { BASE, command, expectClean, loaded, names, NS, selectRow, title, trackCsp, watch } from "./lib.mjs";

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

test("s shows the disabled message and sends no exec", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await loaded(page);
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await selectRow(page, pod);
  await page.keyboard.press("s");
  await expect(page.locator(".flash")).toContainText("shell is disabled");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));

  // A deep link to the shell view says the same and sends nothing either.
  await page.goto(`${BASE}/ns/${NS}/pods/${pod}/shell`);
  await expect(page.locator(".flash-err")).toContainText("shell is disabled");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await page.waitForTimeout(500);
  expect(w.sent.filter((s) => s.includes('"op":"exec"'))).toEqual([]);
});

test("user guide: :guide, sections, language, and back and forth with the key help", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  const guide = page.locator(".dialog-guide");
  const heading = guide.locator("#guide-h");

  await command(page, "guide");
  await expect(guide).toBeVisible();
  await expect(heading).toHaveText("1. Getting started");
  await page.keyboard.press("l");
  await expect(heading).toHaveText("2. Moving around");
  await page.keyboard.press("4");
  await expect(heading).toHaveText("4. Describe and YAML");
  await page.keyboard.press("j"); // scrolls the guide, does not move the table cursor
  // Tab moves the focus to CONTENTS: j then walks its rows, Enter opens one and returns to the text.
  await page.keyboard.press("Tab");
  await expect(guide.locator(".guide-toc.focus")).toHaveCount(1);
  await page.keyboard.press("j");
  await page.keyboard.press("Enter");
  await expect(heading).toHaveText("5. Logs and shell");
  await expect(guide.locator(".guide-body.focus")).toHaveCount(1);
  await page.keyboard.press("4");
  await expect(heading).toHaveText("4. Describe and YAML");
  await page.keyboard.press("Shift+L");
  await expect(heading).toHaveText("4. Describe và YAML");
  await expect(guide.locator(".guide-toc")).toContainText("Bắt đầu");
  await page.keyboard.press("Shift+L");
  await expect(heading).toHaveText("4. Describe and YAML");

  // ? swaps to the key help, g back to the guide, Esc closes it.
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help").first()).toContainText("NAVIGATION");
  await expect(guide).toHaveCount(0);
  await page.keyboard.press("g");
  await expect(guide).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".overlay")).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await expect(page.locator("#main-grid")).toBeFocused();
});

test(":about opens, shows the repo link, Esc closes", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "about");
  const about = page.locator(".about");
  await expect(about).toBeVisible();
  await expect(about.locator('a[href="https://github.com/QuanBlue/k9w"]').first()).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".overlay")).toHaveCount(0);
});

test("no console errors and no CSP violations", async () => {
  await expectClean(page, w);
});
