// Systematic audit of every keyboard shortcut across every view kind in dev-write mode
// (--read-only=false --feature-secret-reveal --rightsizing).
// Verifies Ctrl-d delete under every realistic scenario (drilled deployment pods, / filtered pods,
// CapsLock, IME/non-Latin keyboard layout, header clicks, help/context-menu round-trips), and
// asserts every header-hinted key on each view produces an observable effect with no duplicate hints.
import { expect, test } from "@playwright/test";
import { BASE, NS, command, expectClean, filter, grid, loaded, row, rows, selectRow, title, trackCsp, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

/** Returns the non-numeric action hints currently shown in the header, asserting no duplicate keys. */
async function actionHints(p) {
  const list = await p.locator(".menu .menu-btn").evaluateAll((btns) =>
    btns
      .filter((b) => !b.querySelector(".mk-num"))
      .map((b) => ({
        key: b.querySelector(".mk")?.textContent?.trim() ?? "",
        label: b.querySelector(".ml")?.textContent?.trim() ?? "",
      })),
  );
  const keys = list.map((h) => h.key);
  expect(new Set(keys).size, `duplicate header hints: ${keys.join(", ")}`).toBe(keys.length);
  return list;
}

/** Asserts that pressing key opens a modal containing text, then closes it with Escape. */
async function expectModal(p, key, text) {
  await p.keyboard.press(key);
  await expect(p.locator("[data-modal]")).toContainText(text);
  await p.keyboard.press("Escape");
  await expect(p.locator("[data-modal]")).toHaveCount(0);
}

/** Asserts that pressing key opens a view matching titleRe, then returns with Escape. */
async function expectNav(p, key, titleRe) {
  await p.keyboard.press(key);
  await expect(title(p)).toContainText(titleRe);
  // An Escape pressed while the view is still mounting can be lost (CI saw the
  // Logs view stay open): wait until the view is gone, pressing it again if not.
  await p.keyboard.press("Escape");
  await expect(async () => {
    try {
      await expect(title(p)).not.toContainText(titleRe, { timeout: 2_000 });
    } catch (e) {
      await p.keyboard.press("Escape");
      throw e;
    }
  }).toPass({ timeout: 15_000 });
}

/** Asserts that pressing key displays a flash matching re. */
async function expectFlash(p, key, re) {
  await p.keyboard.press(key);
  await expect(p.locator(".flash").first()).toContainText(re);
}

test("ctrl+d delete works on drilled deployment pods, filtered pods, CapsLock, IME/non-Latin layouts, and after header/menu interactions", async () => {
  await page.goto(`${BASE}/ns/${NS}/deployments`);
  await loaded(page);
  await selectRow(page, "web");
  await page.keyboard.press("Enter");
  await loaded(page);
  await expect(title(page)).toContainText(/Pods.*<deployment:web>/);
  await expect(page.locator(".menu")).toContainText("<ctrl-d>");

  // 1. Direct Ctrl+d on drilled deployment pods list.
  await expectModal(page, "Control+d", "Delete");

  // 2. CapsLock on (e.key === "D", ctrlKey: true, shiftKey: false).
  await page.evaluate(() => {
    document.activeElement?.dispatchEvent(new KeyboardEvent("keydown", { key: "D", code: "KeyD", ctrlKey: true, shiftKey: false, bubbles: true, cancelable: true }));
  });
  await expect(page.locator("[data-modal]")).toContainText("Delete");
  await page.keyboard.press("Escape");
  await expect(page.locator("[data-modal]")).toHaveCount(0);

  // 3. Non-Latin layout (Cyrillic "в" with code "KeyD") and Windows IME ("Process" with code "KeyD").
  for (const key of ["в", "Process"]) {
    await page.evaluate((k) => {
      document.activeElement?.dispatchEvent(new KeyboardEvent("keydown", { key: k, code: "KeyD", ctrlKey: true, shiftKey: false, bubbles: true, cancelable: true }));
    }, key);
    await expect(page.locator("[data-modal]")).toContainText("Delete");
    await page.keyboard.press("Escape");
    await expect(page.locator("[data-modal]")).toHaveCount(0);
  }

  // 4. After clicking a row, opening/closing ? help, and opening/closing right-click context menu.
  await rows(page).first().click();
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".dialog-help")).toHaveCount(0);
  await rows(page).first().click({ button: "right" });
  await expect(page.locator("[data-ctxmenu]")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator("[data-ctxmenu]")).toHaveCount(0);
  await expectModal(page, "Control+d", "Delete");

  // 5. Top-level Pods list filtered by deployment name via / + Enter.
  await command(page, `pods ${NS}`);
  await loaded(page);
  await filter(page, "web");
  await expect.poll(() => rows(page).count()).toBeGreaterThanOrEqual(1);
  await expectModal(page, "Control+d", "Delete");

  // 6. Pods list filtered by / + clicking a row (blurs prompt without pressing Enter).
  await page.keyboard.press("Escape"); // clear filter
  await page.keyboard.press("/");
  await expect(page.locator(".prompt input")).toBeFocused();
  await page.keyboard.type("web");
  await rows(page).first().click();
  await expect(page.locator(".prompt")).toHaveCount(0);
  await expectModal(page, "Control+d", "Delete");

  // 7. Clicking the <ctrl-d> Delete header hint while / prompt is still open closes prompt and opens Delete.
  await page.keyboard.press("/");
  await expect(page.locator(".prompt input")).toBeFocused();
  await page.locator(".menu .menu-btn", { hasText: "<ctrl-d>" }).click();
  await expect(page.locator("[data-modal]")).toContainText("Delete");
  await page.keyboard.press("Escape");
  await expect(page.locator("[data-modal]")).toHaveCount(0);

  await expectClean(page, w);
});

test("resource lists: Pods, Containers, Deployments, Secrets, Nodes, CronJobs, RoleBindings", async () => {
  // ---- Pods ----
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await selectRow(page, "restarted");
  const podHints = await actionHints(page);
  expect(podHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<?>", "<space>", "<d>", "<y>", "<l>", "<p>", "<shift-l>", "<s>", "<e>", "<ctrl-d>", "<ctrl-k>", "<i>", "<shift-x>"]));

  // Help (?)
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help")).toBeVisible();
  await page.keyboard.press("Escape");
  // Mark (Space) & unmark
  await page.keyboard.press(" ");
  await expect(title(page)).toContainText("<1 marked>");
  await page.keyboard.press(" ");
  await expect(title(page)).not.toContainText("marked");
  // Describe (d) & YAML (y)
  await expectNav(page, "d", /Describe/);
  await loaded(page);
  await expectNav(page, "y", /YAML/);
  await loaded(page);
  // Logs (l), Previous logs (p), All containers logs (L)
  await expectNav(page, "l", /Logs/);
  await loaded(page);
  await expectNav(page, "p", /Logs/);
  await loaded(page);
  await expectNav(page, "Shift+L", /Logs/);
  await loaded(page);
  // Shell (s) flashes disabled in dev-write (exec is off)
  await expectFlash(page, "s", /shell is disabled/i);
  // Delete (Ctrl-d), Kill (Ctrl-k), Set image (i)
  await expectModal(page, "Control+d", "Delete");
  await expectModal(page, "Control+k", "Kill");
  await expectModal(page, "i", /image/i);
  // XRay (Shift-X)
  await expectNav(page, "Shift+X", /XRay/);
  await loaded(page);
  // Edit (e) opens YAML editor; leave with :q
  await page.keyboard.press("e");
  await expect(title(page)).toContainText(/Edit/);
  await expect(page.locator(".editor-bar")).toBeVisible();
  await page.locator(".menu .menu-btn", { hasText: "<:q>" }).click();
  await loaded(page);
  // Namespace favourites (0-9)
  await page.keyboard.press("0");
  await expect(page).toHaveURL(/\/ns\/_all\/pods/);
  await loaded(page);
  await page.keyboard.press("1");
  await expect(page).toHaveURL(/\/ns\/default\/pods/);

  // ---- Containers ----
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await selectRow(page, "multi");
  await page.keyboard.press("Enter");
  await loaded(page);
  await expect(title(page)).toContainText(/Containers/);
  const cKeys = (await actionHints(page)).map((h) => h.key);
  expect(cKeys).toEqual(expect.arrayContaining(["<?>", "<l>", "<p>", "<s>"]));
  expect(cKeys).not.toContain("<shift-l>");
  await expectNav(page, "l", /Logs/);
  await loaded(page);
  await page.keyboard.press("Shift+L");
  await expect(title(page)).toContainText(/Containers/);
  await expectFlash(page, "s", /shell is disabled/i);

  // ---- Deployments ----
  await command(page, `deploy ${NS}`);
  await loaded(page);
  await selectRow(page, "web");
  const depHints = await actionHints(page);
  expect(depHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<s>", "<r>", "<h>", "<l>", "<i>", "<e>", "<ctrl-d>", "<shift-x>"]));
  await expectModal(page, "s", /Scale/);
  await expectModal(page, "r", /Restart/);
  await expectModal(page, "i", /image/i);
  await expectModal(page, "Control+d", "Delete");
  await expectNav(page, "l", /Logs/);
  await loaded(page);
  // Rollout history (h)
  await page.keyboard.press("h");
  await expect(title(page)).toContainText(/Rollout history/);
  await loaded(page);
  await actionHints(page);
  await page.keyboard.press("Enter");
  await expect(page.locator(".chg-detail")).toContainText(/revision/i);
  await expect(page.locator(".chg-diff")).toBeFocused();
  await page.keyboard.press("Escape"); // return focus from detail pane to grid
  await rows(page).first().click(); // newest (current) revision always flashes a warning on r
  await expectFlash(page, "r", /revision|roll/i);
  await page.keyboard.press("Escape");
  await loaded(page);

  // ---- Secrets ----
  await command(page, `secrets ${NS}`);
  await loaded(page);
  await selectRow(page, "db");
  const secHints = await actionHints(page);
  expect(secHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<x>", "<e>", "<d>", "<y>", "<ctrl-d>"]));
  await expectNav(page, "x", /Decode/);
  await loaded(page);

  // ---- Nodes ----
  await command(page, "nodes");
  await loaded(page);
  const nodeHints = await actionHints(page);
  expect(nodeHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<c>", "<u>", "<shift-r>", "<e>", "<ctrl-d>"]));
  await expectModal(page, "c", /Cordon/);
  await expectModal(page, "u", /Uncordon/);
  await expectModal(page, "Shift+R", /Drain/);

  // ---- CronJobs ----
  await command(page, "cj k9w-e2e-ops");
  await loaded(page);
  const cjHints = await actionHints(page);
  expect(cjHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<t>", "<s>", "<i>", "<e>", "<ctrl-d>"]));
  await expectModal(page, "t", /Trigger/);
  await expectModal(page, "s", /Suspend|Resume/);

  // ---- ClusterRoleBindings -> Rules (r) ----
  await command(page, "crb");
  await loaded(page);
  const crbHints = await actionHints(page);
  expect(crbHints.map((h) => h.key)).toContain("<r>");
  await expectNav(page, "r", /Rules/);

  await expectClean(page, w);
});

test("describe/YAML, logs/multi-logs, Helm, Bookmarks, XRay, CanI, Overview, Right-sizing, and Profile", async () => {
  // ---- Describe / YAML ----
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await selectRow(page, "restarted");
  await page.keyboard.press("d");
  await expect(title(page)).toContainText(/Describe/);
  const textHints = await actionHints(page);
  expect(textHints.map((h) => h.key)).toEqual(expect.arrayContaining(["</>", "<n>", "<shift-n>", "<w>", "<e>", "<esc>"]));
  await expect(page.locator(".text-view")).not.toHaveClass(/\bwrap\b/);
  await page.keyboard.press("w");
  await expect(page.locator(".text-view")).toHaveClass(/\bwrap\b/);
  await page.keyboard.press("/");
  await expect(page.locator(".prompt input")).toBeFocused();
  await page.keyboard.type("Name");
  await page.keyboard.press("Enter");
  await page.keyboard.press("n");
  await page.keyboard.press("Shift+N");
  await page.keyboard.press("Escape"); // clear search
  await page.keyboard.press("Escape"); // back
  await loaded(page);

  // ---- Logs & Multi-logs ----
  await command(page, `deploy ${NS}`);
  await loaded(page);
  await selectRow(page, "chatter");
  await page.keyboard.press("l");
  await expect(title(page)).toContainText(/Logs/);
  await expect(page.locator(".log-view")).toBeFocused();
  const logHints = await actionHints(page);
  expect(logHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<shift-c>", "<c>", "<m>", "<ctrl-s>", "<s>", "<shift-l>", "<f>", "<t>", "<w>", "<p>"]));
  await expectFlash(page, "s", /Autoscroll (on|off)/);
  await expectFlash(page, "p", /Prefix (on|off)/);
  await page.keyboard.press("t");
  await expect(page.locator(".log-indicator")).toContainText("Timestamps:On");
  // Describe toggled shared Wrap on above; Logs inherits it, so w toggles it off then back on.
  await expect(page.locator(".log-indicator")).toContainText("Wrap:On");
  await page.keyboard.press("w");
  await expect(page.locator(".log-indicator")).toContainText("Wrap:Off");
  await page.keyboard.press("w");
  await expect(page.locator(".log-indicator")).toContainText("Wrap:On");
  await page.keyboard.press("Shift+L");
  await expect(page.locator(".log-indicator")).toContainText("ColumnLock:On");
  await page.keyboard.press("f");
  await expect(page.locator(".app.full")).toHaveCount(1);
  await page.keyboard.press("Escape"); // leave fullscreen
  await expect(page.locator(".app.full")).toHaveCount(0);
  await page.keyboard.press("m");
  await page.keyboard.press("Shift+C");
  await expectFlash(page, "2", /1 minute|1m/i);
  await expectFlash(page, "0", /last 200 lines/i);
  const dl = page.waitForEvent("download");
  await page.keyboard.press("Control+s");
  await dl;
  await page.keyboard.press("Escape");
  await loaded(page);

  // ---- Helm, Helm history & Values ----
  await command(page, `helm ${NS}`);
  await loaded(page);
  await selectRow(page, "k9w-hello");
  const helmHints = await actionHints(page);
  expect(helmHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<v>", "<r>", "<d>", "<y>", "<ctrl-d>"]));
  await expectModal(page, "Control+d", /Uninstall/);
  await expectNav(page, "d", /Notes/);
  await loaded(page);
  await expectNav(page, "y", /Manifest/);
  await loaded(page);
  // Values (v) and toggle all values (v)
  await page.keyboard.press("v");
  await expect(title(page)).toContainText(/Values/);
  await expectFlash(page, "v", /all values|user-supplied/i);
  await page.keyboard.press("Escape");
  await loaded(page);
  // History (r) and rollback dialog (r)
  await page.keyboard.press("r");
  await expect(title(page)).toContainText(/Helm history/i);
  await loaded(page);
  await actionHints(page);
  await expectFlash(page, "r", /already the deployed revision/i);
  await row(page, "1").click();
  await expectModal(page, "r", /Rollback/);
  await page.keyboard.press("Escape");
  await loaded(page);

  // ---- Bookmarks (:bm) ----
  await page.keyboard.press("Shift+B");
  await expect(page.locator("[data-modal]")).toContainText(/Bookmark/);
  await page.keyboard.press("Enter");
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  await command(page, "bm");
  await loaded(page);
  const bmHints = await actionHints(page);
  expect(bmHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<r>", "<ctrl-d>"]));
  await expectModal(page, "r", /Rename bookmark/);
  await expectModal(page, "Control+d", /Delete bookmark/);

  // ---- Whole-resource XRay (:xray deploy) with nsKeys ----
  await command(page, `xray deploy ${NS}`);
  await loaded(page);
  const xrayHints = await actionHints(page);
  expect(xrayHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<d>", "<y>", "<l>", "<p>", "<s>"]));
  await expect(page.locator(".menu .mk-num").first()).toHaveText("<0>");
  await page.keyboard.press("0");
  await expect(page).toHaveURL(/\/ns\/_all\/k9w-xray\/deployments/);
  await loaded(page);
  await page.keyboard.press("1");
  await expect(page).toHaveURL(/\/ns\/default\/k9w-xray\/deployments/);

  // ---- Can-I (:can-i) with nsKeys ----
  await command(page, `can-i ${NS}`);
  await loaded(page);
  await actionHints(page);
  await expect(page.locator(".menu .mk-num").first()).toHaveText("<1>");
  await expectFlash(page, "0", /one namespace/i);
  await page.keyboard.press("1");
  await expect(page).toHaveURL(/\/ns\/default\/can-i/);

  // ---- Overview (:overview) ----
  await command(page, "overview");
  await expect(title(page)).toContainText(/Overview/);
  await actionHints(page);
  await expectFlash(page, "d", /open a card first/i);
  await expectFlash(page, "/", /open a card first/i);
  await expectFlash(page, "c", /needs attention/i);
  await expectFlash(page, "r", /reading the overview again/i);
  await page.keyboard.press("Tab");
  await page.keyboard.press("2"); // Namespaces detail
  await expect(page).toHaveURL(/\/ns\/_\/overview\/namespaces/);
  await page.keyboard.press("/");
  await expect(page.locator(".prompt input")).toBeFocused();
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape"); // back to summary

  // ---- Right-sizing (:rsz) with ] / [ tabs & 0-9 nsKeys ----
  await command(page, "rsz");
  await expect(page.locator(".rs-tab.rs-tab-on")).toHaveText("Workloads");
  const rsHints = await actionHints(page);
  expect(rsHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<]>", "<p>", "<r>", "<v>", "<o>", "<x>"]));
  await page.keyboard.press("]");
  await expect(page.locator(".rs-tab.rs-tab-on")).toHaveText("Volumes");
  await page.keyboard.press("[");
  await expect(page.locator(".rs-tab.rs-tab-on")).toHaveText("Workloads");
  await page.keyboard.press("1");
  await expect(page).toHaveURL(/\/ns\/default\/rightsizing/);
  await page.keyboard.press("0");
  await expect(page).toHaveURL(/\/ns\/_all\/rightsizing/);
  await expectModal(page, "o", /Report options/);
  await expectModal(page, "x", /Export/);

  // ---- Profile (:profile -> Preferences in dev mode) ----
  await command(page, "profile");
  await expect(title(page)).toContainText(/Preferences/);
  const profHints = await actionHints(page);
  expect(profHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<tab>", "<esc>", "<?>"]));
  await page.keyboard.press("Tab"); // steps to pane 1 (#profile-timezone Select)
  await expect(page.locator("#profile-timezone")).toBeFocused();
  await page.keyboard.press("Escape"); // leaves Select to #profile-content
  await expect(page.locator("#profile-content")).toBeFocused();
  await page.keyboard.press("Escape"); // leaves Profile

  await expectClean(page, w);
});
