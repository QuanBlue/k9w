// The parts of the app that are chunks of their own (web/src/components/Lazy.tsx): the first
// table never asks for them, and a chunk that is slow or gone leaves the keys working.
import { expect, test } from "@playwright/test";
import { BASE, command, loaded, NS, title } from "./lib.mjs";

/** Chunks that must not be fetched to show a table. */
const LAZY = /\/assets\/(AdminView|AdminAI|PulsesView|RulesView|HelmHistory|DiagPanel|ThemePicker|ClusterPicker|ChangePasswordDialog|About|Guide|Help|Host|KeysDialog|RolloutHistory|MultiLogsView|BookmarksView|PortForwardsView|CanIView)-[\w-]+\.js$/;
const chunk = (name) => new RegExp(`/assets/${name}-[\\w-]+\\.js$`);

/** A fresh page (no chunk cached) on the pods of the e2e namespace, with the chunks it asks for. */
async function pods(browser, before) {
  const page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  const asked = [];
  page.on("request", (r) => LAZY.test(r.url()) && asked.push(r.url()));
  await before?.(page);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await loaded(page);
  return { page, asked };
}

test("the first table fetches no lazy chunk; opening a view or a dialog fetches its own", async ({ browser }) => {
  const { page, asked } = await pods(browser);
  expect(asked).toEqual([]);

  await command(page, "theme");
  await expect(page.locator(".theme-picker")).toBeVisible();
  expect(asked.filter((u) => chunk("ThemePicker").test(u))).toHaveLength(1);
  await page.keyboard.press("Escape");
  await expect(page.locator(".overlay")).toHaveCount(0);

  await command(page, "pulses");
  await expect(title(page)).toContainText(`Pulses(${NS})`);
  await expect(page.locator("#main-grid")).toBeFocused();
  expect(asked.filter((u) => chunk("PulsesView").test(u))).toHaveLength(1);
  await page.close();
});

test("a slow chunk: the view says it is loading and Esc goes back; a dialog dims and closes on Esc", async ({ browser }) => {
  let release;
  const held = new Promise((r) => (release = r));
  const { page } = await pods(browser, async (p) => {
    for (const name of ["PulsesView", "ThemePicker"]) {
      await p.route(chunk(name), async (route) => {
        await held;
        await route.continue();
      });
    }
  });

  await command(page, "pulses");
  await expect(page.locator(".banner.info")).toHaveText("Loading…");
  // The keys reach the placeholder: a view opened with ":" has nothing to go back to, and says so.
  await page.keyboard.press("Escape");
  await expect(page.locator(".flash")).toContainText("top level");
  await command(page, "pods");
  await expect(title(page)).toContainText(`Pods(${NS})`);

  await command(page, "theme");
  const loading = page.locator(".menu-backdrop[data-loading]");
  await expect(loading).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(loading).toHaveCount(0);
  await command(page, "theme");
  await page.mouse.click(3, 400);
  await expect(loading).toHaveCount(0);

  release();
  // Closed while loading: the late chunk opens nothing.
  await page.waitForTimeout(500);
  await expect(page.locator(".overlay")).toHaveCount(0);
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await command(page, "theme");
  await expect(page.locator(".theme-picker")).toBeVisible();
  await page.close();
});

test("the help's keys work while its chunk loads: g opens the guide, ? and Esc close, others do nothing", async ({ browser }) => {
  let release;
  const held = new Promise((r) => (release = r));
  const { page } = await pods(browser, (p) =>
    p.route(chunk("Help"), async (route) => {
      await held;
      await route.continue();
    }),
  );
  const url = page.url();
  const loading = page.locator(".menu-backdrop[data-loading]");
  for (const close of ["?", "q", "Escape"]) {
    await page.keyboard.press("?");
    await expect(loading).toBeFocused();
    // Describe, delete and Enter would act on the pod behind.
    for (const key of ["d", "Control+d", "Enter"]) await page.keyboard.press(key);
    await expect(loading).toHaveCount(1);
    expect(page.url()).toBe(url);
    await page.keyboard.press(close);
    await expect(page.locator(".overlay")).toHaveCount(0);
    await expect(page.locator("#main-grid")).toBeFocused();
  }
  await page.keyboard.press("?");
  await page.keyboard.press("g");
  await expect(page.locator("#guide-h")).toHaveText("3. Resource lists");
  await page.keyboard.press("Escape");
  await expect(page.locator(".overlay")).toHaveCount(0);

  await page.keyboard.press("?");
  await expect(loading).toBeFocused();
  release();
  await expect(page.locator(".dialog-help")).toContainText("NAVIGATION");
  await page.keyboard.press("?");
  await expect(page.locator(".overlay")).toHaveCount(0);
  await page.close();
});

test("a chunk that cannot be fetched says so, and the page keeps working", async ({ browser }) => {
  const { page } = await pods(browser, async (p) => {
    for (const name of ["PulsesView", "ThemePicker", "DiagPanel"]) await p.route(chunk(name), (route) => route.abort());
  });

  await command(page, "pulses");
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText("Cannot load the Pulses dashboard");
  await expect(page.locator(".banner.err button")).toHaveText("reload");
  await page.keyboard.press("Escape");
  await expect(page.locator(".flash")).toContainText("top level");
  await command(page, "pods");
  await expect(title(page)).toContainText(`Pods(${NS})`);

  for (const [open, what] of [
    [() => command(page, "theme"), "the theme picker"],
    [() => page.keyboard.press("!"), "the diagnostic panel"],
  ]) {
    await open();
    const dialog = page.locator("[data-modal]");
    await expect(dialog).toContainText(`Cannot load ${what}`);
    await expect(dialog.locator("button", { hasText: "Reload" })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
  }

  // The keys still drive the table.
  await command(page, "deployments");
  await expect(title(page)).toContainText(`Deployments(${NS})`);
  await page.close();
});

test("keys typed while a view's chunk loads never act on the list that was there; Esc goes back", async ({ browser }) => {
  let release;
  const held = new Promise((r) => (release = r));
  const { page } = await pods(browser, (p) =>
    p.route(chunk("RolloutHistory"), async (route) => {
      await held;
      await route.continue();
    }),
  );
  await command(page, "deployments");
  await expect(title(page)).toContainText(`Deployments(${NS})`);
  await loaded(page);
  const list = page.url();

  await page.keyboard.press("h");
  await expect(page.locator(".banner.info")).toHaveText("Loading…");
  const loading = page.url();
  // Describe, YAML, delete, scale, down and Enter: each would act on the deployment under the old cursor.
  for (const key of ["j", "d", "y", "Control+d", "s", "e", "Enter"]) await page.keyboard.press(key);
  await expect(page.locator(".banner.info")).toHaveText("Loading…");
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  expect(page.url()).toBe(loading);

  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText(`Deployments(${NS})`);
  expect(page.url()).toBe(list);

  release();
  // The list reads its rows again after Esc: `h` needs the row under the cursor.
  await loaded(page);
  await page.keyboard.press("h");
  await expect(title(page)).toContainText("Rollout history");
  await page.close();
});
