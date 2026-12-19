// Systematic audit of keyboard shortcuts in local mode (super-admin):
// Admin console sections (1-8, Users, Clusters, Security, Server, AI, Backup, Statistics, Audit),
// Personal Profile sections (1-6, incl. Statistics with single <esc> hint and Preferences Select Esc),
// and Shell exit chord (Ctrl-Shift-X).
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import { BASE, NS, command, enroll, expectClean, loaded, rows, selectRow, signIn, title, trackCsp, waitTerm, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const BIN = env("E2E_BIN");
const USERS = env("E2E_USERS_FILE");
const admin = { name: "e2e-keys-admin", pw: `e2e-${Math.random().toString(36).slice(2)}${Date.now()}`, secret: "", recovery: [] };

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  execFileSync(BIN, ["user", "add", admin.name, "--group", "k9w:super-admin", "--password", "--users-file", USERS], {
    input: `${admin.pw}\n`,
    stdio: ["pipe", "pipe", "pipe"],
  });
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
  await page.goto(`${BASE}/`);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).toBeVisible({ timeout: 20_000 });
});

test.afterAll(async () => {
  try {
    execFileSync(BIN, ["user", "delete", admin.name, "--users-file", USERS], { input: "y\n", stdio: ["pipe", "pipe", "pipe"] });
  } catch (e) {
    console.error("could not delete", admin.name, String(e.stderr ?? e));
  }
  await page?.close();
});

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

async function expectModal(p, key, text) {
  await p.keyboard.press(key);
  await expect(p.locator("[data-modal]")).toContainText(text);
  await p.keyboard.press("Escape");
  await expect(p.locator("[data-modal]")).toHaveCount(0);
}

async function expectFlash(p, key, re) {
  await p.keyboard.press(key);
  await expect(p.locator(".flash").first()).toContainText(re);
}

test("admin console: all 8 sections and their hinted shortcuts", async () => {
  await command(page, "admin");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/users/);
  await loaded(page);

  // ---- 1. Users ----
  const uHints = await actionHints(page);
  expect(uHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<a>", "<n>", "<tab>", "<?>"]));
  await expectModal(page, "a", /Add user|Create user/i);
  await expectModal(page, "n", /group/i);
  // Switch to flat list (v) and select e2e-viewer to test user row keys
  await page.keyboard.press("v");
  await selectRow(page, "e2e-viewer");
  await expectModal(page, "Enter", /e2e-viewer/);
  await expectModal(page, "e", /group/i);
  await expectModal(page, "s", /Disable/i);
  await expectModal(page, "p", /Reset password/i);
  await expectModal(page, "t", /Reset two-factor/i);
  await expectModal(page, "x", /End sessions/i);
  await expectModal(page, "u", /Clear sign-in waits/i);
  await expectModal(page, "Control+d", /Delete user/i);
  await page.keyboard.press("Escape"); // clear filter
  await page.keyboard.press("v"); // back to tree
  // Role info (i)
  await expectModal(page, "i", /group|role/i);
  // Tab to sidebar and back
  await page.keyboard.press("Tab");
  await expect(page.locator("#admin-side")).toBeFocused();
  await actionHints(page);
  await page.keyboard.press("Enter");
  await expect(page.locator("#main-grid")).toBeFocused();

  // ---- 2. Clusters ----
  await page.keyboard.press("2");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/clusters/);
  await loaded(page);
  const clHints = await actionHints(page);
  expect(clHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<e>", "<t>", "<ctrl-d>", "<tab>"]));
  await expectModal(page, "a", /Add cluster/i);
  await expectModal(page, "e", /Edit cluster/i);
  await expectModal(page, "x", /Access/i);
  await expectModal(page, "p", /Metrics/i);
  await expectModal(page, "n", /Alerts/i);
  await expectModal(page, "y", /RBAC/i);
  await expectModal(page, "i", /Columns|Legend|Cluster/i);
  await expectFlash(page, "Control+d", /primary|cannot be deleted/i);

  // ---- 3. Security ----
  await page.keyboard.press("3");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security/);
  await expect(page.locator("#settings-list")).toBeVisible();
  const secHints = await actionHints(page);
  expect(secHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<enter>", "<r>", "<u>", "<s>", "<d>", "<h>", "<esc>"]));
  await expectFlash(page, "d", /no edits to discard/i);
  await expectFlash(page, "s", /no edits|nothing/i);
  await expectFlash(page, "u", /no edit to undo/i);
  await page.keyboard.press("h");
  // h opens the history dialog or flashes why it cannot; wait for one of them before branching
  // (checking the modal at once raced its mount and then waited on an emptied flash).
  const historyRe = /Secret history|object history/i;
  await expect
    .poll(
      async () =>
        (await page.locator("[data-modal]").count()) > 0 ||
        historyRe.test((await page.locator(".flash").first().textContent()) ?? ""),
      { timeout: 15_000 },
    )
    .toBe(true);
  if ((await page.locator("[data-modal]").count()) > 0) {
    await expect(page.locator("[data-modal]")).toContainText(/Secret history/i);
    await page.keyboard.press("Escape");
    await expect(page.locator("[data-modal]")).toHaveCount(0);
  }
  // otherwise the poll above already saw the history flash; it may have timed out since.

  // ---- 4. Server ----
  await page.keyboard.press("4");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/server/);
  await expect(page.locator("#settings-list")).toBeVisible();
  await actionHints(page);
  await expectFlash(page, "d", /no edits to discard/i);

  // ---- 5. AI ----
  await page.keyboard.press("5");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/ai/);
  await expect(page.locator("#aiadmin-list")).toBeVisible();
  await actionHints(page);
  // AI is off in local mode: pressing a, m, s produce clear flashes rather than silent no-ops;
  // Enter on the top AI assistant switch toggles it on (prompting to save before editing providers), and d discards.
  await expectFlash(page, "a", /off|read-only|--feature-ai|feature-ai/i);
  await expectFlash(page, "m", /off|read-only|--feature-ai|feature-ai/i);
  await expectFlash(page, "s", /off|read-only|--feature-ai|feature-ai/i);
  await expectFlash(page, "d", /no edits to discard/i);
  await page.keyboard.press("Enter");
  await expect(page.locator("#aia-in-enabled")).toHaveText("[x] on");
  await expect(page.locator("[data-ai-save-to-enable]")).toBeVisible();
  await expect(page.locator(".aia-add-provider")).toHaveCount(0);
  await expectFlash(page, "d", /edits discarded/i);
  await expect(page.locator("#aia-in-enabled")).toHaveText("[ ] off");
  await expect(page.locator("[data-ai-save-to-enable]")).toHaveCount(0);
  await expect(page.locator(".aia-add-provider")).toHaveCount(0);

  // ---- 6. Backup ----
  await page.keyboard.press("6");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/backup/);
  await expect(page.locator("#settings-list")).toBeVisible();
  const bkHints = await actionHints(page);
  expect(bkHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<e>", "<i>", "<n>", "<r>", "<c>", "<t>", "<s>", "<d>"]));
  await expectModal(page, "e", /Export/i);
  await expectModal(page, "i", /Import/i);
  await expectFlash(page, "n", /not configured/i);
  await expectFlash(page, "d", /no edits to discard/i);
  await page.keyboard.press("c");

  // ---- 7. Statistics ----
  await page.keyboard.press("7");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/stats/);
  await expect(page.locator("#stats-root")).toBeVisible();
  const stHints = await actionHints(page);
  expect(stHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<d>", "<w>", "<m>", "<r>", "<esc>"]));
  await page.keyboard.press("d");
  await expect(title(page)).toContainText("24h");
  await page.keyboard.press("m");
  await expect(title(page)).toContainText("30d");
  await page.keyboard.press("w");
  await expect(title(page)).toContainText("7d");

  // ---- 8. Audit log ----
  await page.keyboard.press("8");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/audit/);
  await loaded(page);
  const auHints = await actionHints(page);
  expect(auHints.map((h) => h.key)).toEqual(expect.arrayContaining(["<u>", "<c>", "<o>", "<x>", "<m>"]));
  await expectFlash(page, "u", /user:/i);
  await expectFlash(page, "c", /action:/i);
  await expectFlash(page, "o", /outcome:/i);
  await page.keyboard.press("x");
  await expect.poll(() => rows(page).count()).toBeGreaterThan(0);
  await expectModal(page, "Enter", /Audit event/);

  await expectClean(page, w);
});

test("personal profile: all sections, single Esc hint in Statistics, and Select Esc", async () => {
  await command(page, "profile");
  await expect(page).toHaveURL(/\/ns\/_\/k9w-profile\/overview/);
  // The router updates the URL before the lazy profile view registers its shortcuts.
  await expect(page.locator('#profile-content[aria-label="Overview"]')).toBeVisible();
  await actionHints(page);

  // Switch across all sections with digits (AI is hidden when --feature-ai is off -> 6 sections)
  for (const [digit, sec] of [
    ["2", "security"],
    ["3", "telegram"],
    ["4", "preferences"],
    ["5", "activity"],
    ["6", "stats"],
  ]) {
    await page.keyboard.press(digit);
    await expect(page).toHaveURL(new RegExp(`/ns/_/k9w-profile/${sec}`));
    const hints = await actionHints(page);
    expect(hints.filter((h) => h.key === "<esc>").length, `duplicate <esc> in profile/${sec}`).toBe(1);
  }

  // Profile > Statistics period keys (d / w / m)
  await page.keyboard.press("d");
  await expect(title(page)).toContainText("24h");
  await page.keyboard.press("m");
  await expect(title(page)).toContainText("30d");

  // Profile > Preferences: focusing the Select shows its InfoTip; one Esc hides it and returns
  // focus to the content (no extra Esc for the tip), the next leaves Profile
  await page.keyboard.press("4");
  await expect(page).toHaveURL(/\/ns\/_\/k9w-profile\/preferences/);
  await page.locator("#profile-timezone").focus();
  await expect(page.locator("#profile-timezone")).toBeFocused();
  await expect(page.locator("#profile-pref-timezone-help")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator("#profile-pref-timezone-help")).toBeHidden();
  await expect(page.locator("#profile-content")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(page).not.toHaveURL(/k9w-profile/);

  await expectClean(page, w);
});

test("shell back chord (Ctrl-Shift-X) leaves a running shell in its tab; alt-w closes it", async () => {
  await command(page, `pods ${NS}`);
  await loaded(page);
  await selectRow(page, "restarted");
  await page.keyboard.press("s");
  await expect(title(page)).toContainText(/Terminals\(/);
  await expect(title(page)).toContainText("<ctrl-shift-x> back");
  await waitTerm(page, /[$#]\s*$/);
  await page.keyboard.press("Control+Shift+X");
  await expect(title(page)).toContainText(/Pods/);
  // Still running: the header leads back to it.
  await expect(page.locator("[data-hdr-terms]")).toContainText(/\d+ terminals?/);
  await page.locator("[data-hdr-terms]").click();
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-live/);
  await page.keyboard.press("Alt+KeyW");
  await page.locator(".dialog-confirm").getByRole("button", { name: "<Close>" }).click();
  await expect(page.locator(".term-tab-live")).toHaveCount(0);
  await expectClean(page, w);
});
