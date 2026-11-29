// Local mode (local accounts + TOTP) with --feature-exec. The steps build on
// each other (enrollment, sessions), so this file runs serially.
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import { api, BASE, command, COOKIE, editUserRecord, expectClean, loaded, names, nextTotp, NS, PREFIX, row, selectRow, shot, title, trackCsp, waitTerm, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), secret: "" };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };

/** @type {import("@playwright/test").Page} */
let page;
let w;
let sockets = 0;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  page.on("websocket", () => sockets++);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

async function signIn(u) {
  await expect(page.locator("#login-user")).toBeVisible();
  await page.fill("#login-user", u.name);
  await page.fill("#login-pass", u.pw);
  await page.press("#login-pass", "Enter");
}

/** First login: enrollment with the secret shown on the page, then the recovery codes. */
async function enroll(u, screenshot) {
  await expect(page.locator(".auth-title")).toHaveText("Set up two-factor authentication");
  await expect(page.locator("svg.qr")).toBeVisible();
  await expect(page.locator(".secret")).not.toHaveText("…");
  u.secret = (await page.locator(".secret").innerText()).replace(/\s/g, "");
  expect(u.secret).toMatch(/^[A-Z2-7]{16,}$/);
  if (screenshot) await shot(page, "enroll");
  await page.fill("#enroll-code", await nextTotp(u.secret));
  await page.press("#enroll-code", "Enter");
  await expect(page.locator(".auth-title")).toHaveText("Recovery codes");
  const codes = await page.locator(".codes li").allInnerTexts();
  expect(codes).toHaveLength(10);
  u.recovery = codes;
  await page.check(".check input");
  await page.getByRole("button", { name: "<Continue>" }).click();
}

async function signOut() {
  await command(page, "logout");
  await expect(page.locator("#login-user")).toBeVisible();
  await expect(page.locator(".auth-notice")).toContainText("Signed out.");
}

test("an unauthenticated deep link shows the login page and keeps the URL", async () => {
  const resp = await page.goto(`${BASE}/ns/${NS}/pods`);
  expect(resp.status()).toBe(200);
  await expect(page.locator("#login-user")).toBeVisible();
  await expect(page).toHaveURL(`${BASE}/ns/${NS}/pods`);
  await shot(page, "login");
});

test("a wrong password gets a clear message", async () => {
  await signIn({ name: viewer.name, pw: "not-the-password-0" });
  await expect(page.locator(".auth-err")).toHaveText("invalid username or password");
  await expect(page.locator("#login-pass")).toHaveValue("");
});

test("first login of a viewer forces enrollment (QR, recovery codes), then opens the deep link", async () => {
  await signIn(viewer);
  await enroll(viewer, true);
  await expect(page).toHaveURL(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await loaded(page);
  await expect(page.locator(".info")).toContainText(new RegExp(`User:\\s*${viewer.name}`));
});

test("the viewer lists pods and nodes", async () => {
  expect(await names(page)).toContain("multi");
  await command(page, "no");
  await expect(title(page)).toContainText("Nodes[");
  await loaded(page);
});

test("the viewer sees the RBAC 403 for Secrets inside the frame", async () => {
  await command(page, `sec ${NS}`);
  await expect(title(page)).toContainText(`Secrets(${NS})`);
  await expect(page.locator(".frame .banner.err")).toContainText(/403.*forbidden|forbidden.*403/i);
  await expect(page.locator(".frame .banner.err")).toContainText("secrets");
});

test("the viewer's shell is refused by RBAC, clearly", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await selectRow(page, pod);
  await page.keyboard.press("s");
  // Refused: straight back to the list, the reason in the status line.
  await expect(page.locator(".flash-err")).toContainText(/403/);
  await expect(page.locator(".flash-err")).toContainText(/forbidden.*pods\/exec|pods\/exec.*forbidden|cannot create resource "pods\/exec"/i);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
});

test("read-only: writes are refused before Kubernetes with feature_disabled", async () => {
  await page.goto(`${BASE}/ns/${NS}/configmaps`);
  await loaded(page);
  await selectRow(page, "text-check");
  const before = w.requests.length;
  await page.keyboard.press("e");
  await expect(page.locator(".flash").first()).toContainText("editing is disabled on this server (read-only)");
  await page.keyboard.press("Control+d");
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  expect(w.requests.slice(before).filter((r) => /^(PUT|DELETE|POST) /.test(r))).toEqual([]);
  const r = await api(page, "DELETE", `/api/object/_/v1/configmaps/${NS}/text-check`);
  expect(r.status).toBe(403);
  expect(r.body.error.code).toBe("feature_disabled");
  const rv = await api(page, "GET", `/api/object/_/v1/secrets/${NS}/db?reveal=true`);
  expect(rv.status).toBe(403);
  expect(rv.body.error.code).toBe("feature_disabled");
  expect(execFileSync("kubectl", ["-n", NS, "get", "cm", "text-check", "-o", "name"], { encoding: "utf8", env: { ...process.env, KUBECONFIG: process.env.E2E_KUBECONFIG } }).trim()).toBe("configmap/text-check");
});

test("the session cookie is HttpOnly and nothing sensitive is in web storage", async () => {
  const docCookie = await page.evaluate(() => document.cookie);
  expect(docCookie).not.toContain("k9w");
  const cookies = await page.context().cookies();
  const c = cookies.find((x) => x.name === COOKIE);
  expect(c?.path).toBe(PREFIX || "/");
  expect(c?.secure).toBe(true);
  expect(c?.httpOnly).toBe(true);
  expect(c?.sameSite).toBe("Strict");
  const storage = await page.evaluate(() => JSON.stringify({ l: { ...localStorage }, s: { ...sessionStorage } }));
  for (const bad of [viewer.pw, viewer.secret, c.value]) expect(storage).not.toContain(bad);
  expect(storage).not.toMatch(/csrf|token|password|secret|totp/i);
});

test("logout returns to the login page and the old URL needs a login again", async () => {
  await signOut();
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(page.locator("#login-user")).toBeVisible();
});

test("admin: a recovery-code login is not a step-up; the shell asks for one and runs after it", async () => {
  await signIn(admin);
  await enroll(admin, false);
  await loaded(page);
  await signOut();

  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.getByRole("button", { name: "Use a recovery code" }).click();
  await page.fill("#totp-recovery", admin.recovery[0]);
  await page.press("#totp-recovery", "Enter");
  await expect(title(page)).toContainText("Pods(");
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await selectRow(page, pod);
  const socketsBefore = sockets;
  const execsBefore = w.sent.filter((s) => s.includes('"op":"exec"')).length;
  await page.keyboard.press("s");
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("Verify it's you");
  await expect(page.locator(".banner.warn")).toContainText("needs a recent two-factor verification");
  await shot(page, "stepup");
  await page.fill("#stepup-code", await nextTotp(admin.secret));
  await page.press("#stepup-code", "Enter");
  await expect(dialog).toHaveCount(0);
  await waitTerm(page, /[#$]\s*$/m);
  await page.keyboard.type("echo admin-$((20+22))");
  await page.keyboard.press("Enter");
  await waitTerm(page, /^admin-42$/m);
  // A step-up rotates the session ID and revokes the old one (security audit run-1), so the
  // socket bound to the old session is replaced by one on the new cookie.
  expect(sockets, "one new WebSocket, on the rotated session").toBe(socketsBefore + 1);
  expect(w.sent.filter((s) => s.includes('"op":"exec"')).length - execsBefore, "exec sent, refused, sent again").toBe(2);
  await page.keyboard.type("exit");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await signOut();
});

test("keep-alive: nothing while idle, one /api/me on activity after a minute; a disabled user returns to login", async () => {
  test.setTimeout(240_000);
  const me = () => w.requests.filter((r) => r === "GET /api/me").length;
  await signIn(viewer);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(viewer.secret));
  await page.press("#totp-code", "Enter");
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
  await page.locator("#main-grid").focus();

  // B.5: an idle tab sends nothing on a timer...
  const idleStart = me();
  await page.waitForTimeout(62_000);
  expect(me() - idleStart, "GET /api/me while idle").toBe(0);
  // ...and the first activity after a minute sends exactly one /api/me.
  await page.keyboard.press("j");
  await expect.poll(() => me() - idleStart).toBe(1);
  await page.keyboard.press("k");
  await page.keyboard.press("j");
  await page.waitForTimeout(1000);
  expect(me() - idleStart, "throttled to one per minute").toBe(1);

  const meBefore = me();
  const t0 = Date.now();
  execFileSync(env("E2E_BIN"), ["user", "disable", viewer.name, "--users-file", env("E2E_USERS_FILE")], { stdio: "pipe" });
  // The server re-checks sockets every 60 s; the idle tab sends nothing until then.
  await expect(page.locator("#login-user")).toBeVisible({ timeout: 75_000 });
  const took = Math.round((Date.now() - t0) / 1000);
  await expect(page.locator(".auth-notice")).toContainText("session ended");
  const meCalls = me() - meBefore;
  expect(meCalls, `GET /api/me while idle and after the close (took ${took} s)`).toBe(1);
});

async function totpLogin(u, view = "Pods(") {
  await signIn(u);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(u.secret));
  await page.press("#totp-code", "Enter");
  await expect(title(page)).toContainText(view);
}

test("admin: :users adds a user with a one-time password, edits, enables, deletes; :passwd changes the own password", async () => {
  test.setTimeout(240_000);
  const fresh = { name: "e2e-fresh", pw: "", secret: "" };
  const flash = () => page.locator(".flash").first();
  const dialog = () => page.getByRole("dialog");
  await totpLogin(admin);
  await loaded(page);

  // The toolbar button and the command open the same view.
  await page.locator(".toolbar .tool", { hasText: "Users" }).click();
  await expect(title(page)).toContainText("Users");
  await expect(page).toHaveURL(/\/ns\/_\/users$/);
  await loaded(page, 2);
  await expect(row(page, `${admin.name}(*)`)).toHaveCount(1);
  // The keep-alive test disabled the viewer with the CLI.
  await expect(row(page, viewer.name)).toContainText("Disabled");
  await expect(page.locator(".menu")).toContainText("Add user");

  // Add: a one-time password, shown once.
  await page.keyboard.press("a");
  await expect(dialog()).toContainText("Add user");
  await page.fill("#acct-name", "Bad Name");
  await expect(dialog()).toContainText("only a-z");
  await page.fill("#acct-name", fresh.name);
  await expect(dialog().getByRole("checkbox", { name: /k9w:viewer/ })).toBeChecked();
  await dialog().getByRole("button", { name: "<Create>" }).click();
  await expect(dialog()).toContainText(`User ${fresh.name} created`);
  fresh.pw = (await page.locator(".acct-password").innerText()).trim();
  expect(fresh.pw).toMatch(/^[a-zA-Z2-9]{5}(-[a-zA-Z2-9]{5}){3}$/);
  await shot(page, "users-created");
  await dialog().getByRole("button", { name: "<Done>" }).click();
  await expect(row(page, fresh.name)).toContainText("Pending 2FA");

  // Groups: the dialog changes them; the row follows.
  await selectRow(page, fresh.name);
  await page.keyboard.press("e");
  await dialog().getByRole("checkbox", { name: /k9w:editor/ }).check();
  await dialog().getByRole("button", { name: "<Save>" }).click();
  await expect(flash()).toContainText(`${fresh.name}: groups k9w:editor, k9w:viewer`);
  await expect(row(page, fresh.name)).toContainText("k9w:editor,k9w:viewer");
  await page.keyboard.press("Escape");

  // Enable the viewer the CLI disabled: no confirmation needed to give access back.
  await selectRow(page, viewer.name);
  await page.keyboard.press("s");
  await expect(flash()).toContainText(`${viewer.name} enabled`);
  await expect(row(page, viewer.name)).toContainText("Active");
  await page.keyboard.press("Escape");

  // The own account is off limits.
  await row(page, `${admin.name}(*)`).click();
  await expect(row(page, `${admin.name}(*)`)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("Control+d");
  await expect(flash()).toContainText("not on your own account");
  await expect(dialog()).toHaveCount(0);
  await shot(page, "users");

  // The new user signs in with the one-time password and must set up two-factor.
  await signOut();
  await signIn(fresh);
  await expect(page.locator(".auth-title")).toHaveText("Set up two-factor authentication");
  await page.context().clearCookies();
  await page.goto(`${BASE}/`);

  // Delete it: the name must be typed.
  await totpLogin(admin);
  await command(page, "users");
  await loaded(page, 3);
  await selectRow(page, fresh.name);
  await page.keyboard.press("Control+d");
  await expect(dialog()).toContainText(`Delete the account ${fresh.name}?`);
  await page.fill("#confirm-name", fresh.name);
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`user ${fresh.name} deleted`);
  await expect(row(page, fresh.name)).toHaveCount(0);

  // :passwd: the current password, then every session ends.
  await command(page, "passwd");
  await expect(dialog()).toContainText("Change your password");
  const next = `${admin.pw}-renewed`;
  await page.fill("#pw-current", "not-the-password");
  await page.fill("#pw-new", next);
  await page.fill("#pw-again", next);
  await page.keyboard.press("Enter");
  await expect(dialog()).toContainText("the current password is not right");
  await page.fill("#pw-current", admin.pw);
  await page.keyboard.press("Enter");
  await expect(page.locator("#login-user")).toBeVisible();
  admin.pw = next;
  // The login keeps the URL: back on the users list.
  await totpLogin(admin, "Users");
  await loaded(page, 2);
  // Leave on the pods of the test namespace, where the next test signs in.
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
  await signOut();
});

test("an account whose groups left the allowlist gets an access-denied message, not the login form", async () => {
  test.setTimeout(150_000);
  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await page.press("#totp-code", "Enter");
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
  editUserRecord(env("E2E_USERS_FILE"), admin.name, (u) => u.groups.push("e2e:not-allowed"));
  // The socket re-check closes the socket; /api/me then answers 403 forbidden.
  await expect(page.locator(".auth-title")).toHaveText("Access denied", { timeout: 75_000 });
  await expect(page.locator(".auth-err")).toContainText("groups that are not allowed");
  await expect(page.locator("#login-user")).toHaveCount(0);
  await page.reload();
  await expect(page.locator(".auth-title")).toHaveText("Access denied");
  await shot(page, "denied");
});

test("no console errors and no CSP violations", async () => {
  // The browser logs refused requests (401 at the login page, RBAC 403s) by itself.
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (401|403)/]);
});
