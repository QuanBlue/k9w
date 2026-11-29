// Dev mode without --feature-exec: the shell key explains itself and sends nothing.
import { expect, test } from "@playwright/test";
import { api, BASE, command, expectClean, loaded, names, NS, PREFIX, selectRow, title, trackCsp, watch } from "./lib.mjs";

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

test("the assistant is off without --feature-ai: no hint, no key, no :ai, and the endpoints refuse", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  expect(await page.locator(".menu .ml").allInnerTexts()).not.toContain("Assistant");
  await expect(page.locator(".toolbar")).not.toContainText("Assistant");
  await page.keyboard.press("a");
  await page.waitForTimeout(300);
  await expect(page.locator(".ai-dock")).toHaveCount(0);
  await expect(page.locator("#main-grid")).toBeVisible();
  await command(page, "ai");
  await expect(page.locator(".flash")).toContainText("unknown command: ai");
  await expect(page.locator(".ai-dock")).toHaveCount(0);
  expect((await api(page, "GET", "/api/me")).body.features.ai).toBeFalsy();
  const cfg = await api(page, "GET", "/api/ai/config");
  expect(cfg.status).toBe(403);
  expect(cfg.body.error.code).toBe("feature_disabled");
  expect((await api(page, "GET", "/api/ai/conversations")).status).toBe(403);
  // The socket op is refused too, and no assistant code was fetched.
  const frame = await page.evaluate(
    (path) =>
      new Promise((resolve, reject) => {
        const ws = new WebSocket(`ws://${location.host}${path}/ws`);
        ws.onopen = () => ws.send(JSON.stringify({ op: "ai", id: "9", ai: { conv: "", model: "x/y", kind: "ask", text: "hi" } }));
        ws.onmessage = (m) => {
          const f = JSON.parse(m.data);
          if (f.id === "9") (ws.close(), resolve(f));
        };
        ws.onerror = () => reject(new Error("socket error"));
      }),
    PREFIX,
  );
  expect(frame).toMatchObject({ t: "err", code: 403, reason: "feature_disabled" });
  expect(w.requests.some((r) => /assets\/Host-/.test(r))).toBe(false);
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
  // The browser logs the refused assistant endpoints (403) by itself.
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of 403/]);
});
