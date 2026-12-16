// Local mode: the Backup section of the admin console, by keyboard. Export a backup, create an
// account, import the backup: the preview shows the difference and writes nothing; confirm with
// the typed word and a new step-up: the safety backup downloads, everyone is signed out, and after
// signing in again the account is gone. Its own mode (a restore replaces the whole state).
// The stored AI conversations (made with the scripted model provider) are left out of an export
// unless the admin includes them: a restore of a backup without them deletes the current ones,
// one with them keeps them.
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { dirname, join } from "node:path";
import { expect, test } from "@playwright/test";
import { ask, convId, gotoList, idle } from "./ai-lib.mjs";
import { api, BASE, command, enroll, expectClean, nextTotp, serverLog, signIn, signOut, title, trackCsp, watch, xshot } from "./lib.mjs";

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

const NO_CONV = "Stored AI conversations: not in this backup; the current ones will be deleted.";
const CONV_WHY = "Gives whoever holds the file and its passphrase every user's conversations.";
/** The IDs of the admin's stored conversations. */
const conversations = async () => ((await api(page, "GET", "/api/ai/conversations")).body.conversations ?? []).map((c) => c.id);
let conv1;

/** Asks the assistant one question in a new conversation; returns its ID once it is stored. */
async function newConversation(label) {
  await gotoList(page, "pods");
  await page.keyboard.press("a");
  await expect(page.locator(".ai-input")).toBeFocused();
  await ask(page, `[scenario:plain:${label}] a question`);
  await idle(page);
  await expect(page.locator(".ai-md").last()).toContainText(`Plain answer: ${label}.`);
  const id = await convId(page);
  expect(id).toMatch(/^[0-9a-f]{32}$/);
  await expect.poll(conversations).toContain(id);
  // A backup takes what is stored: wait for the (debounced) save to reach a shard file.
  const dir = join(dirname(USERS), "conversations");
  const onDisk = () => existsSync(dir) && readdirSync(dir).some((f) => /^conv-\d+\.json$/.test(f) && readFileSync(join(dir, f), "utf8").includes(id));
  await expect.poll(onDisk, { timeout: 15_000 }).toBe(true);
  return id;
}

/** The Backup section, focused. */
async function gotoBackup() {
  await page.goto(`${BASE}/ns/_/admin/backup`);
  await expect(page.locator("#settings-list")).toBeFocused();
}

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ acceptDownloads: true });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => {
  await page?.close();
});

test("a: the Backup section opens with 6 and :backup, and says what a backup and a restore do", async () => {
  await page.goto(BASE + "/");
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).toBeVisible();
  await page.goto(`${BASE}/ns/_/admin/users`);
  await expect(page.locator("#side-users")).toHaveClass(/active/);
  await page.keyboard.press("6");
  await expect(page.locator("#side-backup")).toHaveClass(/active/);
  await expect(page).toHaveURL(/\/ns\/_\/admin\/backup$/);
  await expect(page.locator("#settings-list")).toContainText("replaces everything");
  await expect(page.locator("#settings-list")).toContainText("local · data directory");
  await expect(page.locator("#settings-list")).toBeFocused();
  // SettingsView layout: no redundant ? keys hint, no top button bar, SaveBar has Save/Discard only.
  await expect(page.locator(".set-keyhint")).toHaveCount(0);
  await expect(page.locator(".bk-bar")).toHaveCount(0);
  await expect(page.locator(".bk-keys")).toHaveCount(0);
  await expect(page.locator(".savebar button")).toHaveText(["<s> Save", "<d> Discard"]);
  // The command opens it as well.
  await page.goto(`${BASE}/ns/_/admin/users`);
  await expect(page.locator("#side-users")).toHaveClass(/active/);
  await command(page, "backup");
  await expect(page.locator("#side-backup")).toHaveClass(/active/);
  await bothThemes("section");
});

test("a2: a stored AI conversation, which the export below leaves out", async () => {
  conv1 = await newConversation("before the export");
  await gotoBackup();
});

test("b: export: passphrase twice, Esc and an outside click close, then the download", async () => {
  await page.locator("#settings-list").focus();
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
  // The dialog takes the focus a tick after it opens: keys typed before that go to the page, and a
  // Tab would land on a button of the page (a space then presses it, e.g. <Run now>).
  await expect(page.locator("#bk-pass")).toBeFocused();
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
  // The stored AI conversations: left out unless checked, said what they give away, and the
  // next field after the passphrases (Tab). Left out here.
  await expect(page.locator("#bk-conv")).not.toBeChecked();
  await expect(dlg.locator("#bk-conv-why")).toHaveText(CONV_WHY);
  await page.locator("#bk-pass2").focus();
  await page.keyboard.press("Tab");
  await expect(page.locator("#bk-conv")).toBeFocused();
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
  await expect.poll(() => serverLog()).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"backup_export"[^\\n]*sha256=[^\\n]*conversations=excluded`));
});

test("c: a change after the export: a new account", async () => {
  execFileSync(env("E2E_BIN"), ["user", "add", NEW_USER, "--group", "k9w:viewer", "--password", "--users-file", USERS], { input: "walnut-ferry-signal-41\n", stdio: ["pipe", "pipe", "pipe"] });
  await expect.poll(users).toContain(NEW_USER);
});

test("d: import: a wrong passphrase is refused; the right one shows the preview and writes nothing", async () => {
  await page.goto(`${BASE}/ns/_/admin/backup`);
  await expect(page.locator("#settings-list")).toBeFocused();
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
  // Exported without the conversations: the one stored here goes.
  await expect(pv.locator(".bk-warn")).toContainText(NO_CONV);
  await expect(pv.locator('tr[data-row="AI conversations"] td')).toHaveText(["not in this backup", "1 (deleted)"]);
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
  // The backup had no conversations: the restore deleted the one stored here. (Asked outside the
  // page, with its cookies: the expected 404 stays out of the console the specs keep clean.)
  expect((await page.request.get(`${BASE}/api/ai/conversations/${conv1}`)).status()).toBe(404);
  expect(await conversations()).toEqual([]);
  const log = serverLog();
  expect(log).not.toContain(PASS);
  expect(log).not.toContain("not the right passphrase");
  expect(log).toMatch(/"action":"backup_preview"[^\n]*reason=wrong_passphrase/);
  // Expected refusals: the wrong passphrase (400), the step-ups (401), the servers while the
  // restore holds the lock (503).
  await expectClean(page, w, [/status of (400|401|503)/]);
});

// ---- Object storage: the scheduled backups (a scripted S3, hack/e2e/fake-s3.mjs) ----

const S3 = env("E2E_FAKE_S3");
const BUCKET = env("E2E_S3_BUCKET");
const IDENT = readFileSync(env("E2E_BACKUP_IDENTITY"), "utf8");
const WRONG = readFileSync(env("E2E_BACKUP_WRONG_IDENTITY"), "utf8");
const KEY_LINE = IDENT.split("\n").find((l) => l.startsWith("AGE-SECRET-KEY-1"));
const NEW_USER2 = "e2e-bk-after-bucket";

/** The scripted storage's side door: its objects, and the faults it plays. */
const s3 = async (method, path, body) => (await fetch(S3 + path, { method, body: body === undefined ? undefined : JSON.stringify(body) })).json();
const stored = () => s3("GET", "/_objects");
const dlg = () => page.locator("[data-modal]");
const rowsOf = () => page.locator("[data-bucket-objects] [data-bucket-obj]");
const runBanner = () => page.locator("[data-bucket-run] .banner");

async function signInWithRecovery(code) {
  await signIn(page, admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.getByRole("button", { name: "Use a recovery code" }).click();
  await page.fill("#totp-recovery", code);
  await page.press("#totp-recovery", "Enter");
  await expect(title(page)).toBeVisible();
}

test("g: Object storage: the status says where, when and to which keys; no secret on the page", async () => {
  await page.goto(`${BASE}/ns/_/admin/backup`);
  await expect(page.locator("#settings-list")).toBeFocused();
  const panel = page.locator("[data-bucket]");
  await expect(panel).toContainText("Scheduled backups");
  await expect(page.locator("[data-bucket-state]")).toContainText("on");
  await expect(page.locator("[data-bucket-storage]")).toContainText(S3);
  await expect(page.locator("[data-bucket-storage]")).toContainText(BUCKET);
  await expect(page.locator("[data-bucket-storage]")).toContainText("k9w/");
  await expect(page.locator("[data-bucket-schedule]")).toContainText("0 3 29 2 *");
  await expect(page.locator("[data-bucket-schedule]")).toContainText("keeps the newest 14");
  await expect(panel).toContainText("an access key from a mounted Secret");
  await expect(panel).toContainText("encrypted to 1 age public key");
  await expect(page.locator("[data-bucket-last]")).toHaveText("none yet");
  await expect(page.locator("[data-bucket-empty]")).toContainText(`No backup in s3://${BUCKET}/k9w/ yet`);
  // Row-level action icons: run now and refresh are enabled.
  await expect(panel.locator('[data-act="run"]')).toBeEnabled();
  await expect(panel.locator('[data-act="refresh"]')).toBeEnabled();
  await expect(rowsOf()).toHaveCount(0);
  const text = await page.locator("body").innerText();
  expect(text).not.toContain(env("E2E_S3_SECRET"));
  expect(text).not.toContain("AGE-SECRET-KEY");
  await bothThemes("bucket-status");
});

test("g2: Enter on a focused button presses that button (it is not the row activation)", async () => {
  await page.goto(`${BASE}/ns/_/admin/backup`);
  await expect(page.locator("#settings-list")).toBeFocused();
  const panel = page.locator("[data-bucket]");
  // Focusing the refresh icon and pressing Enter reads the status again.
  await panel.locator('[data-act="refresh"]').focus();
  const read = page.waitForRequest((r) => r.method() === "GET" && new URL(r.url()).pathname.endsWith("/api/admin/backup/bucket"));
  await page.keyboard.press("Enter");
  await read;
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  // Focusing the export row icon and pressing Enter opens the export dialog.
  await page.locator('[data-act="export"]').focus();
  await page.keyboard.press("Enter");
  await expect(page.locator("[data-modal]")).toContainText("Export backup");
  await page.keyboard.press("Escape");
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  // Focus back on the list (row 0 = Installation, plain info row): Enter opens no dialog.
  await page.locator("#settings-list").focus();
  await page.keyboard.press("g");
  await page.keyboard.press("Enter");
  await expect(page.locator("[data-modal]")).toHaveCount(0);
});

test("h: run now (n): a step-up, the upload, the new backup in the list, encrypted and audited", async () => {
  // A session made with a recovery code has no step-up yet: the first write asks for one.
  await signOut(page);
  await signInWithRecovery(admin.recovery[0]);
  await page.goto(`${BASE}/ns/_/admin/backup`);
  await expect(page.locator("[data-bucket-state]")).toContainText("on");
  await page.locator("#settings-list").focus();
  await s3("POST", "/_fault", { putDelayMs: 1500 });
  await page.keyboard.press("n");
  expect(await stepUpIfAsked(10_000)).toBe(true);
  await expect(runBanner()).toContainText(/queued|running/);
  await bothThemes("bucket-running");
  await expect(runBanner()).toContainText("Backup done", { timeout: 60_000 });
  await s3("POST", "/_reset");
  await expect(rowsOf()).toHaveCount(1);
  await expect(rowsOf().first()).toHaveAttribute("data-kind", "scheduled");
  await expect(rowsOf().first().locator(".set-key")).toHaveText(/^k9w-backup-\d{8}-\d{6}\.k9wb$/);
  await expect(page.locator("[data-bucket-last]")).toContainText("uploaded k9w/k9w-backup-");
  await expect(page.locator("[data-bucket-last]")).toContainText("run now");
  await expect(page.locator("[data-bucket-empty]")).toHaveCount(0);
  await expect(rowsOf().first().locator('[data-act="restore"]')).toBeEnabled();
  // On the storage: one object under the prefix, encrypted (not a backup readable as it is), with its version.
  const objs = await stored();
  expect(objs).toHaveLength(1);
  expect(objs[0].key).toMatch(/^k9w\/k9w-backup-\d{8}-\d{6}\.k9wb$/);
  expect(objs[0].size).toBeGreaterThan(200);
  expect(objs[0].magic).not.toMatch(/^[{<]/);
  expect(objs[0].meta["k9w-version"]).toBeTruthy();
  await expect(rowsOf().first()).toContainText(objs[0].meta["k9w-version"]);
  await expect.poll(() => serverLog()).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"backup_upload"[^\\n]*trigger=manual[^\\n]*bytes=`));
  await bothThemes("bucket-list");
});

test("i: while a backup runs: a second run is refused, and the check of a restore answers busy in the server's words", async () => {
  const before = (await stored()).length;
  await s3("POST", "/_fault", { putDelayMs: 9000 });
  await page.locator("#settings-list").focus();
  await page.keyboard.press("n");
  await stepUpIfAsked();
  await expect(runBanner()).toContainText(/queued|running/);
  const second = await api(page, "POST", "/api/admin/backup/bucket/run");
  expect(second.status).toBe(429);
  expect(second.body.error.code).toBe("backup_running");
  expect(second.cacheControl).toContain("no-store");
  // The restore check needs the slot the upload holds: select the bucket row and press Enter.
  await rowsOf().first().click();
  await page.keyboard.press("Enter");
  await expect(dlg()).toContainText("Restore from the bucket");
  await expect(page.locator("#bk-identity")).toBeFocused();
  // A masked textarea, not a password field: no offer to save the key in the browser.
  await expect(page.locator("#bk-identity")).toHaveJSProperty("tagName", "TEXTAREA");
  await expect(dlg().locator("input[type=password]")).toHaveCount(0);
  await expect(page.locator("#bk-identity")).toHaveAttribute("autocomplete", "off");
  await expect(page.locator("#bk-identity")).toHaveCSS("-webkit-text-security", "disc");
  await page.fill("#bk-identity", KEY_LINE);
  await page.locator("#bk-identity").press("Enter");
  await stepUpIfAsked();
  await expect(dlg().locator(".auth-err")).toContainText("another backup is being exported, uploaded, checked or restored on this server; try again in a few seconds");
  // The key stays for the next try.
  await expect(page.locator("#bk-identity")).toHaveValue(KEY_LINE);
  await bothThemes("bucket-busy");
  await page.keyboard.press("Escape");
  await expect(dlg()).toHaveCount(0);
  await expect(runBanner()).toContainText("Backup done", { timeout: 60_000 });
  await s3("POST", "/_reset");
  expect((await stored()).length).toBe(before + 1);
  await expect(rowsOf()).toHaveCount(before + 1);
});

test("j: a failed upload is shown with the storage's error and the warning; the next good run clears it", async () => {
  await s3("POST", "/_fault", { putStatus: 403 });
  await page.locator("#settings-list").focus();
  await page.keyboard.press("n");
  await stepUpIfAsked();
  await expect(runBanner()).toContainText("The backup failed", { timeout: 60_000 });
  await expect(runBanner()).toContainText("AccessDenied");
  await expect(page.locator("[data-bucket-last]")).toContainText("failed:");
  await expect(page.locator("[data-bucket-last]")).toHaveClass(/bk-bad/);
  await expect(page.locator("[data-bucket-warning]")).toContainText("the last backup to object storage failed");
  await bothThemes("bucket-failed");
  await expect.poll(() => serverLog()).toMatch(/"action":"backup_upload"[^\n]*"outcome":"failure"/);
  // A 403 is not asked again.
  expect((await s3("GET", "/_requests")).filter((r) => r.method === "PUT")).toHaveLength(1);
  await s3("POST", "/_reset");
  const n = (await stored()).length;
  // The storage cuts the connection of the next upload once: k9w sends it again, with a warning.
  await s3("POST", "/_fault", { putReset: 1 });
  await page.keyboard.press("n");
  await stepUpIfAsked();
  await expect(runBanner()).toContainText("Backup done", { timeout: 60_000 });
  await expect(page.locator("[data-bucket-warning]")).toHaveCount(0);
  expect((await stored()).length).toBe(n + 1);
  const puts = (await s3("GET", "/_requests")).filter((r) => r.method === "PUT");
  expect(puts.map((r) => r.status)).toEqual(["reset", 200]);
  expect(puts[1].key).toBe(puts[0].key);
  await expect.poll(() => serverLog()).toMatch(/"msg":"object storage: retrying"[^\n]*"op":"put"[^\n]*"attempt":2/);
  expect(serverLog()).not.toContain(env("E2E_S3_SECRET"));
  await s3("POST", "/_reset");
});

test("k: preview of a backup in the bucket: the cursor, a wrong key, the right key; nothing is written", async () => {
  execFileSync(env("E2E_BIN"), ["user", "add", NEW_USER2, "--group", "k9w:viewer", "--password", "--users-file", USERS], { input: "walnut-ferry-signal-42\n", stdio: ["pipe", "pipe", "pipe"] });
  await expect.poll(users).toContain(NEW_USER2);
  // A new session by recovery code again: the check of a restore asks for the step-up.
  await signOut(page);
  await signInWithRecovery(admin.recovery[1]);
  await page.goto(`${BASE}/ns/_/admin/backup`);
  await expect(rowsOf()).toHaveCount(3);
  // Click the first bucket row; j/k move the unified cursor across bucket rows; Enter opens the restore for the row.
  await rowsOf().first().click();
  await expect(rowsOf().first()).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("j");
  await expect(rowsOf().nth(1)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("j");
  await expect(rowsOf().nth(2)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("k");
  await page.keyboard.press("k");
  await expect(rowsOf().first()).toHaveAttribute("aria-selected", "true");
  const name = await rowsOf().first().locator(".set-key").innerText();
  await page.keyboard.press("Enter");
  await expect(dlg()).toContainText("Restore from the bucket");
  await expect(dlg()).toContainText(name);
  // Esc and an outside click close it.
  await page.keyboard.press("Escape");
  await expect(dlg()).toHaveCount(0);
  await page.keyboard.press("Enter");
  await expect(dlg()).toBeVisible();
  await page.mouse.click(5, 5);
  await expect(dlg()).toHaveCount(0);

  await page.keyboard.press("Enter");
  // No key: nothing is sent.
  await page.locator("#bk-identity").press("Enter");
  await expect(dlg().locator(".auth-err")).toContainText("no age secret key");
  // A key the backups are not encrypted to.
  await page.fill("#bk-identity", WRONG);
  await page.locator("#bk-identity").press("Enter");
  expect(await stepUpIfAsked(10_000)).toBe(true);
  await expect(dlg().locator(".auth-err")).toContainText("not encrypted to this key");
  await expect(page.locator("#bk-identity")).toHaveValue("");
  // The right one: the whole identity file pasted (a password field takes it as one line).
  await page.fill("#bk-identity", IDENT);
  await bothThemes("bucket-key");
  await page.locator("#bk-identity").press("Enter");
  await stepUpIfAsked();
  const pv = page.locator("[data-backup-preview]");
  await expect(pv).toBeVisible();
  await expect(page.locator(".dialog-title")).toContainText("nothing written yet");
  await expect(pv.locator("[data-origin]")).toHaveAttribute("data-origin", "same");
  await expect(pv.locator("[data-bucket-source]")).toContainText(`s3://${BUCKET}/k9w/${name}`);
  const row = pv.locator('tr[data-row="users (admins)"]');
  await expect(row).toHaveClass(/bk-diff/);
  const [bk, cur] = await row.locator("td").allInnerTexts();
  expect(Number(cur.split(" ")[0])).toBe(Number(bk.split(" ")[0]) + 1);
  await expect(pv.locator(".bk-warn")).toContainText("everyone signs in again");
  await bothThemes("bucket-preview");
  // Nothing written.
  expect(await users()).toContain(NEW_USER2);
  await expect.poll(() => serverLog()).toMatch(/"action":"backup_bucket_preview"[^\n]*"outcome":"success"[^\n]*sha256=/);
  await expect.poll(() => serverLog()).toMatch(/"action":"backup_bucket_preview"[^\n]*"outcome":"failure"[^\n]*reason=wrong_identity/);
});

test("l: restore from the bucket: typed word, the safety backup goes to the bucket, everyone is signed out, the state is the backup's", async () => {
  let downloads = 0;
  page.on("download", () => downloads++);
  const before = (await stored()).filter((o) => o.key.startsWith("k9w/safety/")).length;
  await page.keyboard.press("Enter"); // <Restore…> of the preview
  await expect(dlg()).toContainText("Restore: replace everything");
  await expect(dlg().locator("[data-bucket-safety]")).toContainText("k9w/safety/");
  await expect(dlg().locator("[data-bucket-safety]")).toContainText("does not come down to this browser");
  await expect(page.locator("#bk-word")).toBeFocused();
  await page.keyboard.type("restor");
  await expect(dlg().getByRole("button", { name: "<Restore>" })).toBeDisabled();
  await page.keyboard.type("e");
  await bothThemes("bucket-confirm");
  await page.keyboard.press("Enter");
  // The restore is bound to its preview: it asks for a step-up made after the check.
  expect(await stepUpIfAsked(10_000)).toBe(true);
  const res = page.locator("[data-restore-phase]");
  await expect(res).toHaveAttribute("data-restore-phase", "done", { timeout: 90_000 });
  await expect(res).toContainText("Everyone is signed out");
  await expect(page.locator("[data-safety-file]")).toHaveText(/^k9w-safety-\d{8}-\d{6}\.k9wb$/);
  expect(downloads).toBe(0);
  const safety = (await stored()).filter((o) => o.key.startsWith("k9w/safety/"));
  expect(safety).toHaveLength(before + 1);
  expect(safety.at(-1).key).toContain(await page.locator("[data-safety-file]").innerText());
  expect(safety.at(-1).magic).not.toMatch(/^[{<]/);
  await bothThemes("bucket-restored");
  const signInBtn = page.locator("[data-signin]");
  await expect(signInBtn).toBeEnabled({ timeout: 60_000 });
  await expect(signInBtn).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator("#login-user")).toBeVisible({ timeout: 30_000 });
  await expect.poll(() => serverLog()).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"backup_restore"[^\\n]*"outcome":"success"[^\\n]*source=s3`));
});

test("m: signed in again, the account added after the backup is gone; no secret anywhere; a clean console", async () => {
  await signIn(page, admin);
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await expect(title(page)).toBeVisible();
  await expect.poll(users).not.toContain(NEW_USER2);
  expect(await users()).toContain(admin.name);
  // The safety backup is a restorable object of its own: the list shows it.
  await page.goto(`${BASE}/ns/_/admin/backup`);
  await expect(page.locator('[data-bucket-objects] [data-bucket-obj][data-kind="safety"]')).toHaveCount(1);
  await expect(page.locator("[data-bucket-state]")).toContainText("on");
  const log = serverLog();
  for (const secret of [env("E2E_S3_SECRET"), KEY_LINE, WRONG.split("\n").find((l) => l.startsWith("AGE-SECRET-KEY-1"))]) {
    expect(log).not.toContain(secret);
    expect(w.received.join("\n")).not.toContain(secret);
  }
  // Expected refusals: the wrong key (400), the step-ups (401), a second run (429), a busy server (429),
  // the servers while the restore holds the lock (503).
  await expectClean(page, w, [/status of (400|401|409|429|503)/]);
});

test("n: an export with the stored AI conversations (checked by keyboard): they survive its restore", async () => {
  test.setTimeout(180_000);
  const conv2 = await newConversation("kept by the backup");
  await gotoBackup();
  await page.keyboard.press("e");
  await expect(dlg()).toContainText("Export backup");
  await expect(page.locator("#bk-pass")).toBeFocused();
  await page.keyboard.type(PASS);
  await page.keyboard.press("Tab");
  await page.keyboard.type(PASS);
  await page.keyboard.press("Tab");
  await expect(page.locator("#bk-conv")).toBeFocused();
  await page.keyboard.press("Space");
  await expect(page.locator("#bk-conv")).toBeChecked();
  const download = page.waitForEvent("download");
  await page.locator("#bk-pass2").press("Enter");
  await stepUpIfAsked();
  const dl = await download;
  const file = test.info().outputPath("with-conversations-" + dl.suggestedFilename());
  await dl.saveAs(file);
  await expect(dlg()).toContainText("sha256");
  await page.keyboard.press("Enter");
  await expect(dlg()).toHaveCount(0);
  await expect.poll(() => serverLog()).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"backup_export"[^\\n]*conversations=included`));

  // Its preview counts the conversation on both sides and deletes nothing.
  await gotoBackup();
  await page.keyboard.press("i");
  await expect(page.locator("#bk-file")).toBeFocused();
  await page.setInputFiles("#bk-file", file);
  await page.fill("#bk-ipass", PASS);
  await page.locator("#bk-ipass").press("Enter");
  await stepUpIfAsked();
  const pv = page.locator("[data-backup-preview]");
  await expect(pv).toBeVisible();
  await expect(pv.locator('tr[data-row="AI conversations"] td')).toHaveText(["1", "1"]);
  await expect(pv).not.toContainText("not in this backup");

  await page.keyboard.press("Enter"); // <Restore…>
  await expect(dlg()).toContainText("Restore: replace everything");
  await expect(page.locator("#bk-word")).toBeFocused();
  await page.keyboard.type("restore");
  const safety = page.waitForEvent("download");
  await page.keyboard.press("Enter");
  expect(await stepUpIfAsked(10_000)).toBe(true);
  await safety;
  await expect(page.locator("[data-restore-phase]")).toHaveAttribute("data-restore-phase", "done", { timeout: 60_000 });
  const signInBtn = page.locator("[data-signin]");
  await expect(signInBtn).toBeEnabled({ timeout: 60_000 });
  await page.keyboard.press("Enter");
  await expect(page.locator("#login-user")).toBeVisible({ timeout: 30_000 });
  await signIn(page, admin);
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await expect(title(page)).toBeVisible();
  expect((await api(page, "GET", `/api/ai/conversations/${conv2}`)).status).toBe(200);
  expect(await conversations()).toEqual([conv2]);
  await expectClean(page, w, [/status of (400|401|409|429|503)/]);
});

// The object storage settings on the web (Admin > Backup, c): a super-admin moves the scheduled
// backups to another prefix with an access key typed on the page, tests the values (a wrong key
// fails at the write, the right one passes and leaves no probe), saves (k9w restarts in-process),
// runs a backup now and finds it under the new prefix. The secret is never shown, logged or audited.
test("o: storage settings on the web: test, save, run now under the new prefix", async () => {
  test.setTimeout(180_000);
  const SECRET = env("E2E_S3_SECRET");
  await gotoBackup();
  // c jumps the cursor to the first inline Object storage setting row (same page, no sub-page).
  await page.keyboard.press("c");
  const list = page.locator("#settings-list");
  await expect(list).toBeFocused();
  await expect(page.locator("#set-row-backup-enabled")).toHaveAttribute("aria-selected", "true");
  await expect(page.locator("#set-row-backup-s3-bucket")).toContainText("flag");
  await expect(page.locator("#set-row-backup-s3-secret-access-key")).toContainText("read from the files");
  await expect(page.locator("#set-in-backup-s3-bucket")).toHaveValue(BUCKET);
  await expect(page.locator("#set-row-backup-s3-secret-access-key .sec-masked")).toBeVisible();
  await expect(page.locator("#set-in-backup-s3-secret-access-key")).toHaveCount(0);
  // The key pair comes from --backup-s3-credentials-dir (a flag): read-only until Override in console.
  await expect(page.locator("#set-in-backup-s3-access-key-id")).not.toBeEditable();
  await expect(page.getByRole("button", { name: "Edit backup-s3-secret-access-key" })).toBeDisabled();
  await page.locator("#set-row-backup-s3-access-key-id [data-override-unlock]").click();
  await page.locator("#set-row-backup-s3-secret-access-key [data-override-unlock]").click();
  await expect(page.locator("#set-row-backup-s3-access-key-id [data-override-notice]")).toContainText("Web override: after Save");
  await expect(page.locator("#set-in-backup-s3-access-key-id")).toBeEditable();
  await page.getByRole("button", { name: "Edit backup-s3-secret-access-key" }).click();
  await expect(page.locator("#set-in-backup-s3-secret-access-key")).toHaveAttribute("type", "password");
  await expect(page.locator("#set-in-backup-s3-secret-access-key")).toHaveValue("");

  // A wrong access key: the test stops at the write, with the storage's words.
  await page.fill("#set-in-backup-s3-prefix", "web/");
  await page.fill("#set-in-backup-s3-access-key-id", "wrong-access-key");
  await page.fill("#set-in-backup-s3-secret-access-key", SECRET);
  await page.locator("#set-in-backup-s3-secret-access-key").press("Enter");
  await expect(list).toBeFocused();
  await s3("POST", "/_reset");
  await page.keyboard.press("t");
  await stepUpIfAsked();
  const result = page.locator("[data-storage-test]");
  await expect(result.locator("[data-test-ok]")).toHaveAttribute("data-test-ok", "false", { timeout: 30_000 });
  await expect(result.locator('[data-step="write"]')).toContainText(/403|AccessDenied/);
  // The right key: write, list and delete pass; no probe is left in the bucket.
  await page.fill("#set-in-backup-s3-access-key-id", "e2e-access-key");
  await page.locator("#set-in-backup-s3-access-key-id").press("Enter");
  await page.keyboard.press("t");
  await stepUpIfAsked();
  await expect(result.locator("[data-test-ok]")).toHaveAttribute("data-test-ok", "true", { timeout: 30_000 });
  for (const step of ["settings", "write", "list", "delete"]) await expect(result.locator(`[data-step="${step}"]`)).toContainText("✓");
  expect((await stored()).filter((o) => o.key.includes("k9w-storage-test"))).toHaveLength(0);
  const reqs = await s3("GET", "/_requests");
  expect(reqs.some((r) => r.method === "DELETE" && r.key.startsWith("web/.k9w-storage-test-"))).toBe(true);
  expect(await page.locator("body").innerText()).not.toContain(SECRET);
  await bothThemes("storage-local-edit");

  // Save: the summary masks the secret; k9w restarts; the rows say web.
  await page.keyboard.press("s");
  await expect(dlg()).toContainText("backup-s3-prefix");
  await expect(dlg()).toContainText("••••••••");
  await expect(dlg()).not.toContainText(SECRET);
  await page.keyboard.press("Enter");
  await stepUpIfAsked();
  await expect(page.getByText("settings saved: k9w restarted")).toBeVisible({ timeout: 90_000 });
  await expect(page.locator("#set-row-backup-s3-prefix")).toContainText("web");
  await expect(page.locator("#set-row-backup-s3-secret-access-key")).toContainText("stored encrypted");
  await expect(page.locator("#set-in-backup-s3-access-key-id")).toHaveValue("e2e-access-key");
  await bothThemes("storage-local-saved");
  const creds = readFileSync(join(dirname(USERS), "backup-s3-credentials.json"), "utf8");
  expect(creds).toContain("e2e-access-key");
  expect(creds).not.toContain(SECRET);

  // Same page: bucket status updates after restart; run now goes to the new prefix with the stored key.
  await expect(page.locator("[data-bucket-storage]")).toContainText("web/", { timeout: 30_000 });
  await page.keyboard.press("n");
  await stepUpIfAsked(10_000);
  await expect(runBanner()).toContainText("Backup done", { timeout: 60_000 });
  await expect(rowsOf().first().locator(".set-key")).toHaveText(/^k9w-backup-\d{8}-\d{6}\.k9wb$/);
  expect((await stored()).some((o) => /^web\/k9w-backup-\d{8}-\d{6}\.k9wb$/.test(o.key))).toBe(true);
  await bothThemes("storage-local-run");

  // Audited without the secret; the server output never holds it.
  await expect.poll(() => serverLog()).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"backup_settings"[^\\n]*backup-s3-prefix=web/`));
  expect(serverLog()).toMatch(/"action":"backup_settings"[^\n]*credentials=changed/);
  expect(serverLog()).toMatch(/"action":"backup_storage_test"[^\n]*failed=write/);
  expect(serverLog()).toMatch(/"action":"backup_storage_test"[^\n]*result=ok/);
  expect(serverLog()).not.toContain(SECRET);
  expect(w.received.join("\n")).not.toContain(SECRET);
});

// How the page looks in a cluster, where the chart owns the values: the answer of a server in a
// cluster (readOnly, the source helm, no secret, the Helm values), played to this page.
test("p: storage settings in a cluster: read-only, source helm, the Helm values to copy", async () => {
  const helm = [
    "backup:",
    "  objectStorage:",
    "    enabled: true",
    '    endpoint: "https://s3.eu-west-1.amazonaws.com"',
    '    bucket: "acme-k9w-backups"',
    '    prefix: "k9w/"',
    "    recipients:",
    '      - "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"',
    "    credentials:",
    '      existingSecret: "k9w-backup-s3"',
    "networkPolicy:",
    "  objectStorage:",
    "    to: []",
    "    ports: []",
    "    stsTo: []",
    "",
  ].join("\n");
  const row = (key, value, kind = "string", over = {}) => ({ key, group: "backup", value, default: "", source: value ? "helm" : "default", confirm: false, kind, help: `scheduled backups: ${key}`, ...over });
  const state = {
    settings: [
      row("backup-enabled", "true", "bool", { default: "true" }),
      row("backup-s3-endpoint", "https://s3.eu-west-1.amazonaws.com"),
      row("backup-s3-bucket", "acme-k9w-backups"),
      row("backup-schedule", "0 2 * * *", "string", { default: "0 2 * * *", source: "default" }),
      row("backup-recipients", "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p", "list"),
      row("backup-s3-access-key-id", "", "string", { source: "helm", note: "from the Secret of backup.objectStorage.credentials.existingSecret" }),
      row("backup-s3-secret-access-key", "", "secret", { source: "helm", set: true, note: "from the Secret of backup.objectStorage.credentials.existingSecret" }),
    ],
    pending: null,
    file: "",
    restartedAt: new Date().toISOString(),
    readOnly: true,
    hint: "In a cluster these settings come from the Helm chart values (backup.objectStorage), so the app and Helm never disagree: change them with helm upgrade. The snippet below holds the values in use.",
    helm,
  };
  await page.route("**/api/admin/backup/settings", (r) => (r.request().method() === "GET" ? r.fulfill({ json: state }) : r.continue()));
  await gotoBackup();
  await page.keyboard.press("c");
  await expect(page.locator("#settings-list")).toBeFocused();
  await expect(page.locator("#set-row-backup-s3-bucket")).toContainText(/helm/i);
  await expect(page.locator("#set-in-backup-s3-bucket")).toHaveCount(0);
  await expect(page.locator("[data-helm-snippet]")).toContainText("existingSecret");
  await expect(page.locator('[data-act="test"]')).toHaveCount(0);
  await page.keyboard.press("t");
  await expect(page.getByText(/come from the Helm chart values/).first()).toBeVisible();
  await bothThemes("storage-cluster-readonly");
  await page.unroute("**/api/admin/backup/settings");
});
