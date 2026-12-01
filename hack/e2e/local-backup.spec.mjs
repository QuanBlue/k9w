// Local mode: the Backup section of the admin console, by keyboard. Export a backup, create an
// account, import the backup: the preview shows the difference and writes nothing; confirm with
// the typed word and a new step-up: the safety backup downloads, everyone is signed out, and after
// signing in again the account is gone. Its own mode (a restore replaces the whole state).
import { existsSync, readFileSync, statSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import { api, BASE, command, enroll, expectClean, nextTotp, serverLog, signIn, title, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const USERS = env("E2E_USERS_FILE");
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW") };
const PASS = "e2e backup passphrase 4 tests";
const NEW_USER = "e2e-bk-added";

let page;
let w;
let backupFile;

const bothThemes = async (name) => {
  for (const [scheme, theme] of [["dark", "k9s"], ["light", "k9w-light"]]) {
    await page.evaluate((t) => (document.documentElement.dataset.theme = t), theme);
    await xshot(page, `backup-${name}-${scheme}`);
  }
  await page.evaluate(() => (document.documentElement.dataset.theme = "k9s"));
};

async function stepUpIfAsked(timeout = 4000) {
  const code = page.locator("#stepup-code");
  await code.waitFor({ state: "visible", timeout }).catch(() => {});
  if (await code.isVisible()) {
    await code.fill(await nextTotp(admin.secret));
    await expect(code).toHaveCount(0);
    return true;
  }
  return false;
}

const users = async () => (await api(page, "GET", "/api/admin/users")).body.users.map((u) => u.username);

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ acceptDownloads: true });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => {
  await page?.close();
});

test("a: the Backup section opens with 8 and :backup, and says what a backup and a restore do", async () => {
  await page.goto(BASE + "/");
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).toBeVisible();
  await page.goto(`${BASE}/ns/_/admin/users`);
  await expect(page.locator("#side-users")).toHaveClass(/active/);
  await page.keyboard.press("8");
  await expect(page.locator("#side-backup")).toHaveClass(/active/);
  await expect(page).toHaveURL(/\/ns\/_\/admin\/backup$/);
  await expect(page.locator("#backup-root")).toContainText("replaces everything");
  await expect(page.locator("#backup-root")).toContainText("local · data directory");
  await expect(page.locator("#backup-root")).toBeFocused();
  // The command opens it as well.
  await page.goto(`${BASE}/ns/_/admin/users`);
  await expect(page.locator("#side-users")).toHaveClass(/active/);
  await command(page, "backup");
  await expect(page.locator("#side-backup")).toHaveClass(/active/);
  await bothThemes("section");
});

test("b: export: passphrase twice, Esc and an outside click close, then the download", async () => {
  await page.locator("#backup-root").focus();
  await page.keyboard.press("e");
  const dlg = page.locator("[data-modal]");
  await expect(dlg).toContainText("Export backup");
  await expect(page.locator("#bk-pass")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(dlg).toHaveCount(0);
  await page.keyboard.press("e");
  await expect(dlg).toBeVisible();
  await page.mouse.click(5, 5);
  await expect(dlg).toHaveCount(0);

  await page.keyboard.press("e");
  await page.keyboard.type("too short");
  await page.keyboard.press("Tab");
  await page.keyboard.type("too short");
  await page.keyboard.press("Enter");
  await expect(dlg.locator(".auth-err")).toContainText("at least 16 characters");
  await page.fill("#bk-pass", PASS);
  await expect(dlg.locator(".bk-strength")).toContainText(/fair|strong/);
  await page.fill("#bk-pass2", PASS + "x");
  await page.keyboard.press("Enter");
  await expect(dlg.locator(".auth-err")).toContainText("differ");
  await page.fill("#bk-pass2", PASS);
  await expect(page.locator("#bk-conv")).toBeChecked();
  await bothThemes("export");
  const download = page.waitForEvent("download");
  await page.locator("#bk-pass2").press("Enter");
  await stepUpIfAsked();
  const dl = await download;
  expect(dl.suggestedFilename()).toMatch(/^k9w-backup-\d{8}-\d{6}\.k9wb$/);
  backupFile = test.info().outputPath(dl.suggestedFilename());
  await dl.saveAs(backupFile);
  expect(statSync(backupFile).size).toBeGreaterThan(200);
  expect(readFileSync(backupFile).subarray(0, 5).toString("latin1")).toBe("\x89K9WB");
  await expect(dlg).toContainText(dl.suggestedFilename());
  await expect(dlg).toContainText("sha256");
  await page.keyboard.press("Enter");
  await expect(dlg).toHaveCount(0);
  await expect.poll(() => serverLog()).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"backup_export"[^\\n]*sha256=`));
});

test("c: a change after the export: a new account", async () => {
  execFileSync(env("E2E_BIN"), ["user", "add", NEW_USER, "--group", "k9w:viewer", "--users-file", USERS], { input: "e2e-bk-added-password-1\n", stdio: ["pipe", "pipe", "pipe"] });
  await expect.poll(users).toContain(NEW_USER);
});

test("d: import: a wrong passphrase is refused; the right one shows the preview and writes nothing", async () => {
  await page.goto(`${BASE}/ns/_/admin/backup`);
  await expect(page.locator("#backup-root")).toBeFocused();
  await page.keyboard.press("i");
  const dlg = page.locator("[data-modal]");
  await expect(dlg).toContainText("Import backup");
  await expect(page.locator("#bk-file")).toBeFocused();
  await page.setInputFiles("#bk-file", backupFile);
  await page.fill("#bk-ipass", "not the right passphrase!!");
  await page.locator("#bk-ipass").press("Enter");
  await stepUpIfAsked();
  await expect(dlg.locator(".auth-err")).toContainText("wrong passphrase");
  await page.fill("#bk-ipass", PASS);
  await page.locator("#bk-ipass").press("Enter");
  await stepUpIfAsked();
  const pv = page.locator("[data-backup-preview]");
  await expect(pv).toBeVisible();
  await expect(page.locator(".dialog-title")).toContainText("nothing written yet");
  // Exported here: the preview says it comes from this installation (no red warning).
  await expect(pv.locator("[data-origin]")).toHaveAttribute("data-origin", "same");
  await expect(pv.locator("[data-origin]")).toContainText("made by this installation");
  // The backup has the accounts of before; here there is one more.
  const row = pv.locator('tr[data-row="users (admins)"]');
  await expect(row).toHaveClass(/bk-diff/);
  const [bk, cur] = await row.locator("td").allInnerTexts();
  expect(Number(cur.split(" ")[0])).toBe(Number(bk.split(" ")[0]) + 1);
  await expect(pv.locator(".bk-warn")).toContainText("everyone signs in again");
  await bothThemes("preview");
  // Nothing written: the account is still here.
  expect(await users()).toContain(NEW_USER);
});

test("e: confirm with the typed word and a new step-up; the safety backup downloads; everyone is signed out", async () => {
  const dlg = page.locator("[data-modal]");
  // The preview's first button is <Restore…>.
  await page.keyboard.press("Enter");
  await expect(dlg).toContainText("Restore: replace everything");
  await expect(page.locator("#bk-word")).toBeFocused();
  await page.keyboard.type("restor");
  await expect(dlg.getByRole("button", { name: "<Restore>" })).toBeDisabled();
  await page.keyboard.type("e");
  await bothThemes("confirm");
  const safety = page.waitForEvent("download");
  await page.keyboard.press("Enter");
  // The confirmation needs a step-up made after the preview: always asked here.
  expect(await stepUpIfAsked(10_000)).toBe(true);
  const dl = await safety;
  expect(dl.suggestedFilename()).toMatch(/^k9w-safety-\d{8}-\d{6}\.k9wb$/);
  const saved = test.info().outputPath(dl.suggestedFilename());
  await dl.saveAs(saved);
  expect(readFileSync(saved).subarray(0, 5).toString("latin1")).toBe("\x89K9WB");
  const res = page.locator("[data-restore-phase]");
  await expect(res).toHaveAttribute("data-restore-phase", "done", { timeout: 60_000 });
  await expect(res).toContainText("Everyone is signed out");
  await expect(res).toContainText(dl.suggestedFilename());
  // Local mode keeps the safety backup next to the users file too.
  const kept = USERS.replace(/users\.json$/, dl.suggestedFilename());
  expect(existsSync(kept)).toBe(true);
  expect((statSync(kept).mode & 0o777).toString(8)).toBe("600");
  await bothThemes("restored");
  const signInBtn = page.locator("[data-signin]");
  await expect(signInBtn).toBeEnabled({ timeout: 60_000 });
  await expect(signInBtn).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator("#login-user")).toBeVisible({ timeout: 30_000 });
  await expect.poll(() => serverLog()).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"backup_restore"[^\\n]*"outcome":"success"`));
});

test("f: signed in again, the account made after the export is gone; no passphrase in the server output", async () => {
  await signIn(page, admin);
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await expect(title(page)).toBeVisible();
  await expect.poll(users).not.toContain(NEW_USER);
  expect(await users()).toContain(admin.name);
  const log = serverLog();
  expect(log).not.toContain(PASS);
  expect(log).not.toContain("not the right passphrase");
  expect(log).toMatch(/"action":"backup_preview"[^\n]*reason=wrong_passphrase/);
  // Expected refusals: the wrong passphrase (400), the step-ups (401), the servers while the
  // restore holds the lock (503).
  await expectClean(page, w, [/status of (400|401|503)/]);
});
