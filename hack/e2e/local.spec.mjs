// Local mode (local accounts + TOTP) with --feature-exec. The steps build on
// each other (enrollment, sessions), so this file runs serially.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync } from "node:fs";
import http from "node:http";
import { expect, test } from "@playwright/test";
import { atList, ADMIN_SECTIONS, api, BASE, choose, command, expectOptions, COOKIE, editUserRecord, exerciseSplitter, expectClean, expectTabKeepsSection, filter, headers, kubectl, loaded, names, nextTotp, NS, overviewShots, PREFIX, row, rows, selectRow, shot, title, themeShots, trackCsp, uiShot, waitTerm, watch, xshot } from "./lib.mjs";
import { applyNavFixtures, NAV, NAV_SECRET } from "./nav-fixtures.mjs";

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

async function signIn(u, pg = page) {
  await expect(pg.locator("#login-user")).toBeVisible();
  await pg.fill("#login-user", u.name);
  await pg.fill("#login-pass", u.pw);
  await pg.press("#login-pass", "Enter");
}

/** First login: enrollment with the secret shown on the page, then the recovery codes. */
async function enroll(u, screenshot, pg = page) {
  await expect(pg.locator(".auth-title")).toHaveText("Set up two-factor authentication");
  await expect(pg.locator("svg.qr")).toBeVisible();
  await expect(pg.locator(".secret")).not.toHaveText("…");
  const shown = await pg.locator(".secret").innerText();
  // Manual entry: the secret comes in blocks of four characters, with a copy button.
  expect(shown.trim()).toMatch(/^([A-Z2-7]{4} )+[A-Z2-7]{1,4}$/);
  await expect(pg.getByRole("button", { name: "Copy secret" })).toBeVisible();
  u.secret = shown.replace(/\s/g, "");
  expect(u.secret).toMatch(/^[A-Z2-7]{16,}$/);
  if (screenshot) await shot(pg, "enroll");
  await pg.fill("#enroll-code", await nextTotp(u.secret));
  await expect(pg.locator(".auth-title")).toHaveText("Recovery codes");
  const codes = await pg.locator(".codes li").allInnerTexts();
  expect(codes).toHaveLength(10);
  u.recovery = codes;
  await pg.check(".check input");
  await pg.getByRole("button", { name: "<Continue>" }).click();
}

async function signOut() {
  await command(page, "logout");
  await expect(page.locator("#login-user")).toBeVisible();
  await expect(page.locator(".auth-notice")).toContainText("Signed out.");
  // Nothing of the account stays for the next person at this browser.
  const kept = await page.evaluate(() => [localStorage.getItem("k9w.recentNamespaces"), sessionStorage.getItem("k9w.ai.conv"), sessionStorage.getItem("k9w.pulse")]);
  expect(kept).toEqual([null, null, null]);
}

async function checkRbacDialog(dlg, opts = {}) {
  const m = await dlg.evaluate((root) => {
    const box = root.querySelector(".dialog-confirm");
    const body = root.querySelector(".menu-dialog-body");
    const yaml = root.querySelector(".rbac-yaml");
    const btns = [...root.querySelectorAll(".rbac > .row button, .ce-rbac-acts button, .ce-savebar button")].map((b) => {
      const r = b.getBoundingClientRect();
      return { text: b.textContent?.trim() ?? "", top: r.top, bottom: r.bottom, left: r.left, right: r.right, inViewport: r.width > 0 && r.height > 0 && r.top >= 0 && r.left >= 0 && r.bottom <= window.innerHeight && r.right <= window.innerWidth };
    });
    return {
      box: box ? { sw: box.scrollWidth, cw: box.clientWidth, sh: box.scrollHeight, ch: box.clientHeight } : null,
      body: body ? { sw: body.scrollWidth, cw: body.clientWidth, sh: body.scrollHeight, ch: body.clientHeight } : null,
      yaml: yaml ? { sw: yaml.scrollWidth, cw: yaml.clientWidth, sh: yaml.scrollHeight, ch: yaml.clientHeight, com: yaml.querySelectorAll(".y-com").length, key: yaml.querySelectorAll(".y-key").length, val: yaml.querySelectorAll(".y-str").length, doc: yaml.querySelectorAll(".y-doc").length, dash: yaml.querySelectorAll(".y-dash").length, inCom: yaml.querySelectorAll(".y-com *").length } : null,
      btns,
    };
  });
  expect(m.box, "outer dialog box").not.toBeNull();
  expect(m.body, "dialog body").not.toBeNull();
  expect(m.yaml, "yaml box").not.toBeNull();
  // No horizontal overflow in the YAML box, and no outer dialog overflow.
  expect(m.yaml.sw).toBeLessThanOrEqual(m.yaml.cw);
  expect(m.body.sh).toBeLessThanOrEqual(m.body.ch);
  expect(m.body.sw).toBeLessThanOrEqual(m.body.cw);
  expect(m.box.sh).toBeLessThanOrEqual(m.box.ch);
  expect(m.box.sw).toBeLessThanOrEqual(m.box.cw);
  // Buttons are fully visible inside the viewport.
  expect(m.btns.length).toBeGreaterThanOrEqual(opts.tabbed ? 4 : 3);
  for (const b of m.btns) expect(b.inViewport, `button ${b.text} in viewport`).toBe(true);
  // Highlighting classes are present on comments, keys, values, separators, and list dashes.
  expect(m.yaml.com).toBeGreaterThan(0);
  expect(m.yaml.key).toBeGreaterThan(0);
  expect(m.yaml.val).toBeGreaterThan(0);
  expect(m.yaml.doc).toBeGreaterThan(0);
  expect(m.yaml.dash).toBeGreaterThan(0);
  // A comment is one colour, as in a terminal: nothing inside it is coloured apart.
  expect(m.yaml.inCom).toBe(0);
  return m;
}

function startStubCluster(uid) {
  const srv = http.createServer((req, res) => {
    req.resume();
    const path = (req.url || "/").split("?")[0];
    let body = { apiVersion: "v1", kind: "List", items: [] };
    if (path === "/version") {
      body = { major: "1", minor: "34", gitVersion: "v1.34.0-e2e" };
    } else if (path === "/api/v1/namespaces/kube-system") {
      body = { apiVersion: "v1", kind: "Namespace", metadata: { name: "kube-system", uid } };
    } else if (path === "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews") {
      body = { apiVersion: "authorization.k8s.io/v1", kind: "SelfSubjectAccessReview", status: { allowed: true } };
    } else if (path === "/api") {
      body = { kind: "APIVersions", versions: ["v1"] };
    } else if (path === "/apis") {
      body = { kind: "APIGroupList", apiVersion: "v1", groups: [] };
    } else if (path === "/api/v1") {
      body = { kind: "APIResourceList", groupVersion: "v1", resources: [] };
    }
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify(body));
  });
  return new Promise((resolve, reject) => {
    srv.once("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      resolve({
        url: `http://127.0.0.1:${addr.port}`,
        close: () => new Promise((r) => srv.close(() => r())),
      });
    });
  });
}

test("an unauthenticated deep link shows the login page and keeps the URL", async () => {
  const resp = await page.goto(`${BASE}/ns/${NS}/pods`);
  expect(resp.status()).toBe(200);
  await expect(page.locator("#login-user")).toBeVisible();
  await expect(page).toHaveURL(`${BASE}/ns/${NS}/pods`);
  // "Not signed in" is not an error: the console of the sign-in page stays empty.
  expect(w.console).toEqual([]);
  await shot(page, "login");
  // The window and the page behind it stay apart in every kind of theme.
  await page.setViewportSize({ width: 1600, height: 900 });
  for (const t of ["one-dark", "catppuccin-mocha", "k9s", "k9w-light"]) {
    await page.evaluate((id) => (document.documentElement.dataset.theme = id), t);
    await page.screenshot({ path: `/tmp/polish-login-${t}.png` });
  }
  await page.evaluate(() => delete document.documentElement.dataset.theme);
  await page.setViewportSize({ width: 1400, height: 820 });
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

test("at an IP address passkeys are off, and the UI says why", async () => {
  const r = await api(page, "GET", "/api/auth/webauthn/credentials");
  expect(r.status).toBe(200);
  expect(r.body.available).toBe(false);
  expect(r.body.reason).toMatch(/IP address/i);
  await command(page, "passkeys");
  const panel = page.locator("#profile-passkeys");
  await expect(panel).toContainText("Passkeys cannot be used here");
  await expect(panel.getByRole("button", { name: "<Add>" })).toBeDisabled();
  await page.keyboard.press("a");
  await expect(page.locator(".passkey-add")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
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
  await expect(page.locator(".frame .banner.err, .frame .view-problem.vp-err")).toContainText(/403.*forbidden|forbidden.*403/i);
  await expect(page.locator(".frame .banner.err, .frame .view-problem.vp-err")).toContainText("secrets");
});

test("the viewer's xray names the Secret a deployment uses, which it may not read", async () => {
  applyNavFixtures();
  await page.goto(`${BASE}/ns/${NAV}/deployments/nav-web/xray`);
  await expect(title(page)).toContainText(`XRay(${NAV}/nav-web)`);
  await expect(rows(page).filter({ hasText: "nav-secret" })).toContainText("Secret");
  await expect(rows(page).filter({ hasText: "Container" })).toContainText("main");
  const tree = await api(page, "GET", `/api/xray/apps/v1/deployments/${NAV}/nav-web`);
  expect(tree.status).toBe(200);
  expect(JSON.stringify(tree.body)).not.toContain(NAV_SECRET);
  expect((await api(page, "GET", `/api/object/_/v1/secrets/${NAV}/nav-secret`)).status).toBe(403);
  expect((await api(page, "GET", `/api/xray/_/v1/secrets/${NAV}/nav-secret`)).status).toBe(400);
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
  await expect(page).toHaveURL(atList(`/ns/${NS}/pods`));
});

test(":can-i: the viewer's own rights, one check, and no other account's", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "can-i");
  await expect(title(page)).toContainText(`Can I(${NS})`);
  await expect(page).toHaveURL(`${BASE}/ns/${NS}/can-i`);
  await loaded(page);
  await expect(page.locator(".cani-note")).toContainText(`Rights of ${viewer.name} in namespace ${NS}`);
  await expect(page.locator(".cani-note")).toContainText("This server is read-only");
  expect(await names(page)).toContain("pods");
  await command(page, "can-i get pods");
  await expect(page.locator(".flash").first()).toContainText(`yes - you: get pods in ${NS}`);
  await command(page, "can-i delete pods");
  await expect(page.locator(".flash").first()).toContainText(`no - you: delete pods in ${NS}`);
  const other = await api(page, "GET", `/api/cani?namespace=${NS}&user=${admin.name}`);
  expect(other.status).toBe(403);
  expect(other.body.error.code).toBe("admin_required");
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
  await expect(dialog).toHaveCount(0);
  await waitTerm(page, new RegExp(`@${pod}:.*#\\s*$`, "m"));
  // Ghost suggestion: prefix shows .term-ghost, Tab accepts without moving focus out of terminal.
  await page.keyboard.type("ls -");
  const ghost = page.locator(".term-ghost");
  await expect(ghost).toBeVisible();
  await expect(ghost).toHaveText("la");
  await page.keyboard.press("Tab");
  await expect(ghost).toBeHidden();
  await expect(page.locator(".xterm-helper-textarea")).toBeFocused();
  await page.keyboard.press("Enter");
  // "total" starts the listing. Wait for the shell to accept input again.
  await waitTerm(page, new RegExp(`total\\s+\\d+[\\s\\S]*@${pod}:.*#\\s*$`, "m"));
  // Esc dismisses an active ghost suggestion; ArrowRight accepts it.
  await page.keyboard.type("df -");
  await expect(ghost).toHaveText("h");
  await page.keyboard.press("Escape");
  await expect(ghost).toBeHidden();
  await page.keyboard.press("Control+u");
  await page.keyboard.type("df -");
  await expect(ghost).toHaveText("h");
  await page.keyboard.press("ArrowRight");
  await expect(ghost).toBeHidden();
  await page.keyboard.press("Enter");
  await waitTerm(page, /Filesystem/);
  await page.keyboard.type("echo admin-$((20+22))");
  await page.keyboard.press("Enter");
  await waitTerm(page, /^admin-42$/m);
  // A step-up rotates the session ID and revokes the old one (security audit run-1), so every
  // socket bound to the old session is replaced by one on the new cookie: the terminals have a
  // socket of their own (opened for this shell), and both it and the list's socket move over.
  expect(sockets, "the terminals' socket, then both sockets again on the rotated session").toBe(socketsBefore + 3);
  expect(w.sent.filter((s) => s.includes('"op":"exec"')).length - execsBefore, "exec sent, refused, sent again").toBe(2);
  // The shell starts at its final size: a resize while typing makes BusyBox ash drop the line.
  const lastExec = w.sent.findLastIndex((s) => s.includes('"op":"exec"'));
  expect(w.sent.slice(lastExec).filter((s) => s.includes('resize')), "no resize after the shell started").toEqual([]);
  await page.keyboard.type("exit");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(atList(`/ns/${NS}/pods`));
  await signOut();
});

test("admin: :can-i --as shows what the viewer's account may do", async () => {
  await totpLogin(admin);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, `can-i ${NS} --as ${viewer.name}`);
  await expect(title(page)).toContainText(`Can I(${viewer.name}@${NS})`);
  await loaded(page);
  await expect(page.locator(".cani-note")).toContainText(`Rights of ${viewer.name}`);
  await command(page, `can-i get secrets -n ${NS} --as ${viewer.name}`);
  await expect(page.locator(".flash").first()).toContainText(`no - ${viewer.name}: get secrets`);
  await command(page, `can-i get secrets -n ${NS}`);
  await expect(page.locator(".flash").first()).toContainText(`yes - you: get secrets`);
  await command(page, `can-i --as nobody-here`);
  await expect(page.locator(".frame .banner.err, .frame .view-problem.vp-err")).toContainText("no such account");
  // The next sign-in returns to the page left; leave the pods list.
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await signOut();
});

test("keep-alive: nothing while idle, one /api/me on activity after a minute; a disabled user returns to login", async () => {
  test.setTimeout(240_000);
  const me = () => w.requests.filter((r) => r === "GET /api/me").length;
  await signIn(viewer);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(viewer.secret));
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
  // The code field is six boxes over one input: letters are ignored, 3 digits fill 3 boxes, Enter does nothing yet.
  await page.locator("#totp-code").pressSequentially("a1b2c3");
  await expect(page.locator("#totp-code")).toHaveValue("123");
  await page.press("#totp-code", "Enter");
  await expect(page.locator(".auth-err")).toHaveText("enter the 6-digit code");
  await expect(page.getByRole("button", { name: "<Verify>" })).toBeDisabled();
  await shot(page, "totp-boxes");
  // ←/→ move the active box; a digit typed on a filled box replaces it and moves right.
  await page.locator("#totp-code").pressSequentially("45");
  await expect(page.locator("#totp-code")).toHaveValue("12345");
  await page.press("#totp-code", "ArrowLeft");
  await page.press("#totp-code", "ArrowLeft");
  await expect(page.locator(".code-box.cur")).toHaveText("4");
  await page.screenshot({ path: "/tmp/polish-totp-caret.png" });
  await page.press("#totp-code", "9");
  await expect(page.locator("#totp-code")).toHaveValue("12395");
  await expect(page.locator(".code-box.cur")).toHaveText("5");
  await page.press("#totp-code", "Home");
  await page.press("#totp-code", "Delete");
  await expect(page.locator("#totp-code")).toHaveValue("2395");
  await page.press("#totp-code", "End");
  await page.press("#totp-code", "Backspace");
  await expect(page.locator("#totp-code")).toHaveValue("239");
  // "Not you?" ends the half-authenticated session and returns to an empty login form; then sign in again.
  await page.getByRole("button", { name: "Switch account" }).click();
  await expect(page.locator("#login-user")).toBeFocused();
  await expect(page.locator("#login-user")).toHaveValue("");
  await expect(page.locator("#login-pass")).toHaveValue("");
  await signIn(u);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  // "Not you?" ends the half-authenticated session and returns to an empty login form; then sign in again.
  await page.getByRole("button", { name: "Switch account" }).click();
  await expect(page.locator("#login-user")).toBeFocused();
  await expect(page.locator("#login-user")).toHaveValue("");
  await expect(page.locator("#login-pass")).toHaveValue("");
  await signIn(u);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(u.secret));
  await expect(title(page)).toContainText(view);
}

test("admin: :users adds a user with an enrollment link, edits, enables, deletes; :passwd changes the own password", async () => {
  test.setTimeout(240_000);
  const fresh = { name: "e2e-fresh", pw: `walnut-ferry-${Date.now()}`, link: "", secret: "" };
  const flash = () => page.locator(".flash").first();
  const dialog = () => page.getByRole("dialog");
  await totpLogin(admin);
  await loaded(page);

  // The toolbar button and the command open the same view.
  await page.locator(".toolbar .tool", { hasText: "Admin" }).click();
  await expect(title(page)).toContainText("Users");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/users$/);
  await loaded(page, 2);
  await expect(row(page, `${admin.name}(*)`)).toHaveCount(1);
  // The keep-alive test disabled the viewer with the CLI.
  await expect(row(page, viewer.name)).toContainText("Disabled");
  await expect(page.locator(".menu")).toContainText("Add user");

  // Add: a one-time enrollment link, shown once. The group under the cursor is preselected.
  await page.locator("#main-grid .tbody [role=row]", { hasText: "k9w:viewer (" }).click();
  await page.keyboard.press("a");
  await expect(dialog()).toContainText("Add user");
  // One role: viewer by default, a radio (editor includes viewer's reading).
  await expect(dialog().getByRole("radio", { name: /k9w:super-admin/ })).not.toBeChecked();
  await page.fill("#acct-name", "Bad Name");
  await expect(dialog()).toContainText("only a-z");
  await page.fill("#acct-name", fresh.name);
  await expect(dialog().getByRole("radio", { name: /k9w:viewer/ })).toBeChecked();
  await dialog().getByRole("button", { name: "<Create>" }).click();
  await expect(dialog()).toContainText(`User ${fresh.name} created`);
  fresh.link = (await page.locator(".acct-password").innerText()).trim();
  expect(fresh.link).toContain(`${BASE}/#enroll=${fresh.name}.`);
  await shot(page, "users-created");
  await dialog().getByRole("button", { name: "<Done>" }).click();
  await expect(row(page, fresh.name)).toContainText("Link pending");

  // Groups: the dialog changes them; the row follows.
  await selectRow(page, fresh.name);
  await page.keyboard.press("e");
  await dialog().getByRole("radio", { name: /k9w:editor/ }).check();
  await dialog().getByRole("button", { name: "<Save>" }).click();
  await expect(flash()).toContainText(`${fresh.name}: groups k9w:editor`);
  await expect(flash()).not.toContainText("k9w:viewer");
  // The account gained rights before it enrolled: the first link is dead, here is the one to hand over.
  await expect(dialog()).toContainText(`New password link for ${fresh.name}`);
  await expect(dialog()).toContainText("gained rights");
  const oldLink = fresh.link;
  fresh.link = (await page.locator(".acct-password").innerText()).trim();
  expect(fresh.link).not.toBe(oldLink);
  await dialog().getByRole("button", { name: "<Done>" }).click();
  await expect(dialog()).toHaveCount(0);
  // One role: the tree lists the user once, under k9w:editor.
  await expect(row(page, fresh.name)).toHaveCount(1);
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

  // The new user opens the link and chooses a password; the token leaves the address bar at once.
  await signOut();
  await page.goto(fresh.link);
  await expect(page.locator(".auth-title")).toHaveText("Set up your account");
  await expect(page.locator(".auth-help")).toContainText(fresh.name);
  expect(page.url()).not.toContain("enroll");
  const choose = async (a, b) => {
    await page.fill("#link-new", a);
    await page.fill("#link-again", b);
    await page.press("#link-again", "Enter");
  };
  await choose(`${fresh.name}-password`, `${fresh.name}-password`);
  await expect(page.locator(".auth-err")).toContainText("username");
  await choose("passwordpassword", "passwordpassword");
  await expect(page.locator(".auth-err")).toContainText("common");
  await shot(page, "enroll-link");
  await choose(fresh.pw, fresh.pw);
  await expect(page.locator(".auth-title")).toHaveText("Set up two-factor authentication");
  // The link is used up.
  await page.context().clearCookies();
  await page.goto(`${BASE}/`);
  await page.goto(fresh.link);
  await expect(page.locator(".auth-err")).toContainText("already used");
  await page.getByRole("button", { name: "<Go to sign-in>" }).click();
  await expect(page.locator("#login-user")).toBeVisible();

  // Delete it: the name must be typed.
  await totpLogin(admin, "Overview"); // signed in at /, so on the overview
  // The overview of a super-admin on the primary, for the record (E2E_OVERVIEW_SHOTS_V2).
  await overviewShots(page, "admin", { themes: ["k9s", "k9w-light", "one-dark"], detail: "attention" });
  await command(page, "users");
  await loaded(page, 3);
  // fresh has one role: the filter leaves its one row.
  await filter(page, fresh.name);
  await expect(row(page, fresh.name)).toHaveCount(1);
  await row(page, fresh.name).first().click();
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


// A k9w cluster admin (a cluster-admin row of an access table; not the Kubernetes ClusterRole):
// a super-admin makes alice the cluster admin of the second cluster (E2E_SECOND_KUBECONFIG; the
// primary one without it), alice creates bob with editor in one namespace there, bob sees only
// that namespace, and alice is refused everything else, on the server whatever the page offers.
test("admin: a k9w cluster admin creates an editor of one namespace on its cluster and is refused the rest", async () => {
  test.setTimeout(300_000);
  const stamp = Date.now();
  const alice = { name: "e2e-alice", pw: `cedar-lantern-${stamp}`, secret: "", recovery: [] };
  const bob = { name: "e2e-bob", pw: `maple-harbor-${stamp}`, secret: "", recovery: [] };
  const cli = (args, input) => execFileSync(env("E2E_BIN"), ["user", ...args, "--users-file", env("E2E_USERS_FILE")], { input, stdio: "pipe" });
  const second = process.env.E2E_SECOND_KUBECONFIG;
  const target = second ? "e2e-lab" : "default";
  const other = second ? "default" : "e2e-none";
  const q = (path) => `${path}${path.includes("?") ? "&" : "?"}cluster=${target}`;
  const fresh = async () => {
    // Leave the app first: a socket that reconnects after the cookies went logs a 401.
    await page.goto("about:blank");
    await page.context().clearCookies();
    await page.goto(`${BASE}/ns/_/admin/users`);
  };
  const totp = async (u, view) => {
    await signIn(u);
    await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
    await page.fill("#totp-code", await nextTotp(u.secret));
    await expect(title(page)).toContainText(view);
  };
  // alice enrolls before she gets rights: a promotion replaces a password nobody has used.
  cli(["add", alice.name, "--group", "k9w:viewer", "--password"], `${alice.pw}\n`);
  let added = false;
  try {
    await fresh();
    await signIn(alice);
    await enroll(alice, false);
    await expect(page.locator(".auth-title")).toHaveCount(0);

    // The super-admin: the second cluster, and alice as its k9w cluster admin.
    await fresh();
    await totp(admin, "Users");
    if (second) {
      const r = await api(page, "POST", "/api/admin/clusters", { id: target, displayName: "Lab", kubeconfig: readFileSync(second, "utf8") });
      expect(r.status, JSON.stringify(r.body)).toBe(201);
      added = true;
    }
    const before = (await api(page, "GET", "/api/admin/clusters")).body.clusters.find((c) => c.id === target).access;
    const give = await api(page, "PUT", `/api/admin/clusters/${target}`, { access: [...before, { subject: "user", name: alice.name, role: "cluster-admin", namespaces: [] }] });
    expect(give.status, JSON.stringify(give.body)).toBe(200);

    // alice: her sections only, her cluster only.
    await fresh();
    await totp(alice, "Users");
    const me = (await api(page, "GET", "/api/me")).body;
    expect(me.superAdmin).toBe(false);
    expect(me.adminClusters).toEqual([target]);
    await expect(page.locator("#side-users")).toBeVisible();
    for (const s of ["security", "server", "ai", "backup"]) await expect(page.locator(`#side-${s}`)).toHaveCount(0);
    await expect(row(page, admin.name)).toHaveCount(0);
    await shot(page, "users-cluster-admin");
    // Her guide: the console with her five sections, none of the super-admin's.
    expect(me.topRole).toBe("cluster-admin");
    await command(page, "guide");
    const guide = page.locator(".dialog-guide");
    await guide.locator(".guide-toc-item", { hasText: "Admin console" }).click();
    await expect(guide.locator(".guide-toc-child")).toHaveText([/Users/, /Clusters/, /Cluster alerts/, /Statistics/, /Audit log/]);
    await expect(guide.locator(".guide-hidden")).toContainText("(k9w cluster admin)");
    await expect(guide.locator(".guide-body")).not.toContainText("k9w:app-admin");
    await page.emulateMedia({ colorScheme: "dark" });
    await xshot(page, "guide-cluster-admin-dark");
    await page.emulateMedia({ colorScheme: null });
    await page.keyboard.press("Escape");
    await expect(guide).toHaveCount(0);
    await page.goto(`${BASE}/ns/_/admin/backup`);
    await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText("a k9w cluster admin has Users, Clusters, Statistics and Audit log");

    // Alerts overview: alice sees only her cluster, with canManageBot false.
    const alList = await api(page, "GET", "/api/admin/alerts");
    expect(alList.status).toBe(200);
    expect(alList.body.superAdmin).toBe(false);
    expect(alList.body.clusters.map((c) => c.cluster)).toEqual([target]);
    const alView = await api(page, "GET", `/api/admin/clusters/${target}/alerts`);
    expect(alView.status).toBe(200);
    expect(alView.body.canManageBot).toBe(false);

    // The server refuses the rest, whatever the page offers.
    for (const [method, path, body, code] of [
      ["POST", `/api/admin/users/${admin.name}/reset-password`, {}, "cluster_admin_required"],
      ["PATCH", `/api/admin/users/${viewer.name}`, { groups: ["k9w:super-admin"] }, "cluster_admin_required"],
      ["POST", "/api/admin/users", { username: "e2e-sneak", groups: ["k9w:super-admin"] }, "cluster_admin_required"],
      ["POST", "/api/admin/users", { username: "e2e-sneak", access: { cluster: other, role: "viewer", namespaces: [NS] } }, "cluster_admin_required"],
      ["POST", "/api/admin/users", { username: "e2e-sneak", access: { cluster: target, role: "admin", namespaces: [NS] } }, "cluster_admin_required"],
      ["POST", "/api/admin/users", { username: "e2e-sneak", access: { cluster: target, role: "viewer", namespaces: ["kube-system"] } }, "cluster_admin_required"],
      ["PUT", "/api/admin/clusters/default", { label: "X" }, second ? "cluster_admin_required" : null],
      ["GET", "/api/admin/clusters/default/alerts", undefined, second ? "cluster_admin_required" : null],
      ["PUT", `/api/admin/clusters/${target}/alerts/token`, { token: "123456:ABCDEF-token" }, "admin_required"],
      ["DELETE", `/api/admin/clusters/${target}/alerts/token`, undefined, "admin_required"],
      ["POST", `/api/admin/clusters/${target}/alerts/link-code`, {}, "admin_required"],
      ["DELETE", `/api/admin/clusters/${target}/alerts/link`, undefined, "admin_required"],
      ["POST", "/api/admin/clusters", { id: "e2e-sneak", kubeconfig: "apiVersion: v1" }, "admin_required"],
      ["DELETE", `/api/admin/clusters/${target}`, undefined, "admin_required"],
      ["GET", "/api/admin/settings", undefined, "admin_required"],
      ["PUT", "/api/admin/settings", { values: { context: "e2e-sneak" } }, "admin_required"],
      ["GET", "/api/admin/backup", undefined, "admin_required"],
      ["GET", "/api/admin/ai", undefined, "admin_required"],
      ["GET", "/api/admin/groups", undefined, "admin_required"],
    ]) {
      if (code === null) continue;
      const r = await api(page, method, path, body);
      expect(r.status, `${method} ${path} ${JSON.stringify(body)}`).toBe(403);
      expect(r.body.error.code, `${method} ${path}`).toBe(code);
    }
    expect((await api(page, "GET", "/api/admin/users")).body.users.map((u) => u.username)).not.toContain("e2e-sneak");
    // Nor rights beyond viewer and editor in listed namespaces in its own table, itself included.
    const own = (await api(page, "GET", "/api/admin/clusters")).body.clusters;
    expect(own.map((c) => c.id)).toEqual([target]);
    for (const extra of [
      { subject: "user", name: alice.name, role: "admin", namespaces: [] },
      { subject: "user", name: viewer.name, role: "viewer", namespaces: [] },
      { subject: "user", name: viewer.name, role: "editor", namespaces: ["kube-system"] },
      { subject: "group", name: "k9w:viewer", role: "viewer", namespaces: [NS] },
    ]) {
      const r = await api(page, "PUT", `/api/admin/clusters/${target}`, { access: [...own[0].access, extra] });
      expect(r.status, JSON.stringify(extra)).toBe(403);
      expect(r.body.error.code).toBe("cluster_admin_required");
    }

    // bob: an editor of the test namespace on alice's cluster, made by alice.
    const made = await api(page, "POST", "/api/admin/users", { username: bob.name, access: { cluster: target, role: "editor", namespaces: [NS] } });
    expect(made.status, JSON.stringify(made.body)).toBe(201);
    expect(made.body.enroll.url).toContain(`/#enroll=${bob.name}.`);
    await page.goto(`${BASE}/ns/_/admin/users`);
    await expect(row(page, bob.name)).toBeVisible();
    // The audit log: alice's cluster only.
    const events = (await api(page, "GET", "/api/admin/audit?limit=1000")).body.events;
    expect(events.length).toBeGreaterThan(0);
    for (const ev of events) expect(`${ev.resource}/${ev.name} ${ev.detail ?? ""}`).toMatch(new RegExp(`clusters/${target}|cluster=${target}\\b`));
    await signOut();

    const ctx2 = await page.context().browser().newContext({ viewport: { width: 1400, height: 820 } });
    try {
      const p2 = await ctx2.newPage();
      await p2.goto(made.body.enroll.url);
      await expect(p2.locator(".auth-title")).toHaveText("Set up your account");
      await p2.fill("#link-new", bob.pw);
      await p2.fill("#link-again", bob.pw);
      await p2.press("#link-again", "Enter");
      await expect(p2.locator(".auth-title")).toHaveText("Set up two-factor authentication");
      await enroll(bob, false, p2);
      await expect(p2.locator(".auth-title")).toHaveCount(0);
      const ns = await api(p2, "GET", q("/api/namespaces"));
      expect(ns.status).toBe(200);
      expect(ns.body.namespaces).toEqual([NS]);
      const bm = (await api(p2, "GET", q("/api/me"))).body;
      expect(bm.access).toMatchObject({ role: "editor", all: false, namespaces: [NS] });
      expect(bm.superAdmin ?? false).toBe(false);
      expect(bm.adminClusters ?? []).toEqual([]);
      if (second) expect((await api(p2, "GET", "/api/namespaces?cluster=default")).status).toBe(403);
      expect((await api(p2, "GET", "/api/admin/users")).status).toBe(403);
    } finally {
      await ctx2.close();
    }
  } finally {
    // Deleting an account drops its rows.
    for (const u of [bob.name, alice.name]) {
      try {
        cli(["delete", u]);
      } catch {
        // not made
      }
    }
    if (added) {
      await fresh();
      await totp(admin, "Users");
      const r = await api(page, "DELETE", `/api/admin/clusters/${target}`);
      expect(r.status).toBe(204);
      await signOut();
    }
  }
});

// ---- admin console: navigation, audit log, settings ----

/**
 * Answers the step-up dialog if the server asks for one (a code is valid for 5 minutes). Returns
 * as soon as the dialog is answered or the next thing shows (the restart overlay, or what is given).
 */
async function stepUpIfAsked(next = page.locator("#restart-title")) {
  const code = page.locator("#stepup-code");
  // null: nothing reliable shows when no code is asked for, so give the dialog a few seconds.
  if (next === null) await code.waitFor({ state: "visible", timeout: 4000 }).catch(() => {});
  else await code.or(next).first().waitFor({ state: "visible", timeout: 15_000 });
  if (!(await code.isVisible())) return;
  await code.fill(await nextTotp(admin.secret));
  await expect(code).toHaveCount(0);
}

/** Edits a setting's input in the open section; the list gets the focus back. */
async function setSetting(key, value) {
  const input = page.locator(`#set-in-${key}`);
  await input.fill(value);
  await page.press(`#set-in-${key}`, "Enter");
  await expect(page.locator("#settings-list")).toBeFocused();
}

/** Sets the days, hours, minutes and seconds fields of a duration setting (the ones given); the list gets the focus back. */
async function setDuration(key, parts) {
  const field = (u) => page.locator(u === "d" ? `#set-in-${key}` : `#set-in-${key}-${u}`);
  for (const [u, v] of Object.entries(parts)) await field(u).fill(String(v));
  await field("s").press("Enter");
  await expect(page.locator("#settings-list")).toBeFocused();
}

/** s, the summary, "Save and restart", the step-up if asked. */
async function saveSettings(next) {
  await page.keyboard.press("s");
  await expect(page.getByRole("dialog")).toContainText("Save the settings");
  await page.getByRole("button", { name: "<Save and restart>" }).click();
  await stepUpIfAsked(next);
}

const settingRow = (key) => page.locator(`#set-row-${key}`);
const restartGone = () => expect(page.locator("#restart-title")).toHaveCount(0, { timeout: 90_000 });

test("admin creates a user with a link; session list; a temporary password must be changed; the session end is shown; sign-in again returns to the page; reset 2FA signs them out", async () => {
  test.setTimeout(420_000);
  const temp = { name: "e2e-temp", pw: "", link: "", secret: "", recovery: [] };
  const dialog = () => page.getByRole("dialog");
  const flash = () => page.locator(".flash").first();
  const chosen = `e2e-chosen-${Date.now()}-Zq9`;
  const hours12 = 12 * 3600_000;

  // The admin makes the user and gets a link, never a password.
  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await loaded(page);
  await command(page, "users");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/users$/);
  await loaded(page, 2);
  await page.locator("#main-grid .tbody [role=row]", { hasText: "k9w:viewer (" }).click();
  await page.keyboard.press("a");
  await expect(dialog()).toContainText("Add user");
  await page.fill("#acct-name", temp.name);
  await expect(page.locator("#acct-pw")).toHaveCount(0);
  await dialog().getByRole("button", { name: "<Create>" }).click();
  await stepUpIfAsked(page.locator(".acct-password"));
  await expect(dialog()).toContainText(`User ${temp.name} created`);
  await expect(dialog()).toContainText("only now");
  await expect(dialog().getByRole("button", { name: "<Copy>" })).toBeVisible();
  temp.link = (await page.locator(".acct-password").innerText()).trim();
  expect(temp.link).toContain(`/#enroll=${temp.name}.`);
  await dialog().getByRole("button", { name: "<Done>" }).click();
  await signOut();

  // The user, in a second browser: opens the link, chooses a password, then enrolls TOTP.
  const ctx2 = await page.context().browser().newContext({ viewport: { width: 1400, height: 820 } });
  const p2 = await ctx2.newPage();
  try {
    await p2.goto(temp.link);
    await expect(p2.locator(".auth-title")).toHaveText("Set up your account");
    await p2.fill("#link-new", chosen);
    await p2.fill("#link-again", `${chosen}x`);
    await p2.press("#link-again", "Enter");
    await expect(p2.locator(".auth-err")).toContainText("differ");
    await p2.fill("#link-again", chosen);
    await p2.press("#link-again", "Enter");
    await expect(p2.locator(".auth-title")).toHaveText("Set up two-factor authentication");
    temp.pw = chosen;
    await enroll(temp, false, p2);
    await expect(p2.locator(".frame-title").first()).toBeVisible();
    await p2.goto(`${BASE}/ns/${NS}/pods`);
    await expect(p2.locator(".frame-title").first()).toContainText(`Pods(${NS})`);
    await loaded(p2);

    // :sessions lists a second sign-in of the account and ends it.
    const ctx3 = await page.context().browser().newContext();
    try {
      const p3 = await ctx3.newPage();
      await p3.goto(`${BASE}/`);
      await signIn(temp, p3);
      await p3.fill("#totp-code", await nextTotp(temp.secret));
      await expect(p3.locator(".frame-title").first()).toBeVisible();
      await command(p2, "sessions");
      const list = p2.getByRole("listbox", { name: "Your sessions" });
      await expect(list.getByRole("option")).toHaveCount(2);
      await expect(list.getByRole("option").first()).toContainText("this session");
      await p2.keyboard.press("d");
      await expect(p2.locator(".flash-warn")).toContainText("the session you are using");
      await p2.keyboard.press("j");
      await p2.keyboard.press("d");
      await shot(p2, "sessions-end");
      await p2.getByRole("button", { name: "<End>" }).click();
      await expect(list.getByRole("option")).toHaveCount(1);
      await p2.keyboard.press("Escape");
      await expect(p2.locator("#profile-sessions")).toHaveCount(0);
      expect((await api(p3, "GET", "api/me")).status).toBe(401);
    } finally {
      await ctx3.close();
    }

    // /api/me says when the login ends (12 h) and when it would idle out (30 min); the header shows the earlier.
    const me = (await api(p2, "GET", "api/me")).body;
    const left = Date.parse(me.expiresAt) - Date.now();
    expect(left, "expiresAt about 12 h ahead").toBeGreaterThan(hours12 - 180_000);
    expect(left).toBeLessThanOrEqual(hours12 + 5_000);
    const idleLeft = Date.parse(me.idleExpiresAt) - Date.now();
    expect(idleLeft, "the idle timeout is 30 min by default").toBeGreaterThan(30 * 60_000 - 180_000);
    expect(idleLeft).toBeLessThanOrEqual(30 * 60_000 + 5_000);
    await expect(p2.locator(".logo-col .sess-end")).toContainText(/session ends in (2[789]|30):\d\d/);
    await expect(p2.locator("[data-session-warning]")).toHaveCount(0);

    // The session ends behind the page's back (the CLI sets a temporary password: every session ends).
    await p2.goto(`${BASE}/ns/${NS}/configmaps`);
    await loaded(p2);
    execFileSync(env("E2E_BIN"), ["user", "passwd", temp.name, "--temporary", "--users-file", env("E2E_USERS_FILE")], { input: `${chosen}\n`, stdio: ["pipe", "pipe", "pipe"] });
    await p2.waitForTimeout(6000); // the server reads the record again after 5 s
    // The next request the page makes (describe the selected row) is answered 401: back to sign-in.
    await p2.keyboard.press("d");
    await expect(p2.locator("#login-user")).toBeVisible({ timeout: 20_000 });
    await expect(p2.locator(".auth-notice")).toContainText("session ended");
    const endedAt = new URL(p2.url()).pathname;
    expect(endedAt).toMatch(/\/ns\//);
    // The address moves elsewhere while the sign-in screen shows; after sign-in the page is back where it ended.
    await p2.evaluate((p) => history.replaceState(null, "", p), `${PREFIX}/ns/default/services`);
    await signIn(temp, p2);
    // The temporary password must be replaced before anything else.
    await expect(p2.locator(".auth-title")).toHaveText("Choose a new password");
    await shot(p2, "change-password");
    const fill = async (cur, next, again) => {
      await p2.fill("#newpw-cur", cur);
      await p2.fill("#newpw-new", next);
      await p2.fill("#newpw-again", again);
      await p2.press("#newpw-again", "Enter");
    };
    const renewed = `${chosen}-renewed`;
    await fill("not-the-temporary-pw", renewed, renewed);
    await expect(p2.locator(".auth-err")).toContainText("the temporary password is not right");
    await fill(temp.pw, "tiny", "tiny");
    await expect(p2.locator(".auth-err")).toContainText("at least 12 characters");
    await fill(temp.pw, renewed, `${renewed}x`);
    await expect(p2.locator(".auth-err")).toContainText("differ");
    await fill(temp.pw, temp.pw, temp.pw);
    await expect(p2.locator(".auth-err")).toContainText("must differ from the temporary one");
    await fill(temp.pw, renewed, renewed);
    temp.pw = renewed;
    await expect(p2.locator(".auth-title")).toHaveText("Two-factor verification");
    await p2.fill("#totp-code", await nextTotp(temp.secret));
    await expect.poll(() => new URL(p2.url()).pathname).toBe(endedAt);
    await expect(p2.locator(".frame-title").first()).toContainText("Describe(");

    // The admin resets their 2FA: the user's session ends, and the next sign-in enrolls again.
    await signIn(admin);
    await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
    await page.fill("#totp-code", await nextTotp(admin.secret));
    await loaded(page);
    await command(page, "users");
    await loaded(page, 3);
    await row(page, temp.name).first().click();
    await page.keyboard.press("t");
    await expect(dialog()).toContainText("Reset two-factor");
    await dialog().getByRole("button", { name: "<Reset 2FA>" }).click();
    await stepUpIfAsked(flash());
    await expect(flash()).toContainText(`${temp.name}: two-factor removed`);
    await p2.waitForTimeout(6000);
    await p2.reload();
    await expect(p2.locator("#login-user")).toBeVisible();
    const oldSecret = temp.secret;
    await signIn(temp, p2);
    await expect(p2.locator(".auth-title")).toHaveText("Set up two-factor authentication");
    await enroll(temp, false, p2);
    expect(temp.secret, "a new authenticator secret").not.toBe(oldSecret);
    await expect(p2.locator(".frame-title").first()).toContainText("Describe(");
  } finally {
    await ctx2.close();
  }
  await page.goto(`${BASE}/ns/${NS}/pods`); // the next test signs in at this address
  await expect(title(page)).toContainText("Pods(");
  await signOut();
});

test("admin console: :admin opens the sidebar, 2/3/4/5 switch sections, Tab moves the focus, Esc goes back", async () => {
  test.setTimeout(180_000);
  await totpLogin(admin);
  await loaded(page);
  await command(page, "admin");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/users$/);
  await expect(page.locator(".admin-side")).toBeVisible();
  await expect(page.locator("#side-users")).toHaveClass(/active/);
  await expect(title(page)).toContainText("Users");
  await loaded(page, 2);

  for (const [key, id, text] of [
    ["2", "clusters", "Clusters"],
    ["3", "security", "Security"],
    ["4", "server", "Server"],
  ]) {
    await page.keyboard.press(key);
    await expect(page).toHaveURL(new RegExp(`/ns/_/admin/${id}$`));
    await expect(page.locator(`#side-${id}`)).toHaveClass(/active/);
    await expect(title(page)).toContainText(text);
  }
  await expect(page.locator("#settings-list")).toBeFocused();
  await shot(page, "admin-server");
  // The fifth section: without --feature-ai only the AI assistant switch and explanation are shown;
  // toggling it on and saving restarts k9w with the assistant enabled, and removing the web value turns it back off.
  await page.keyboard.press("5");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/ai$/);
  await expect(page.locator("#side-ai")).toHaveClass(/active/);
  await expect(title(page)).toContainText("AI");
  await expect(page.locator("#aia-row-enabled")).toBeVisible();
  await expect(page.locator("#aia-in-enabled")).toHaveText("[ ] off");
  await expect(page.locator("[data-ai-summary]")).toContainText("AI assistant is off");
  await expect(page.locator(".aia-status")).toHaveCount(0);
  await expect(page.locator(".aia-prov")).toHaveCount(0);
  await expect(page.locator(".aia-add-provider")).toHaveCount(0);
  await expect(page.locator(".aia-limits")).toHaveCount(0);
  await expect(page.locator(".aia-convs-sec")).toHaveCount(0);
  expect((await api(page, "PUT", "api/admin/ai/config", { providers: [] })).status).toBe(409);

  await page.locator("#aia-in-enabled").click();
  await expect(page.locator("#aia-in-enabled")).toHaveText("[x] on");
  await expect(page.locator("#aia-row-enabled")).toHaveClass(/set-dirty/);
  await expect(page.locator("[data-ai-save-to-enable]")).toBeVisible();
  await expect(page.locator(".aia-add-provider")).toHaveCount(0);
  await saveSettings();
  await restartGone();
  await expect(page.locator(".flash").first()).toContainText("settings saved: k9w restarted");
  await expect(page.locator(".aia-enabled")).toHaveText("on");
  await expect(page.locator(".aia-add-provider")).toBeVisible();
  await expect(page.locator(".aia-add-provider")).toBeEnabled();
  expect((await api(page, "GET", "api/me")).body.ai?.enabled).toBe(true);
  expect((await api(page, "GET", "api/admin/ai")).body.enabled).toBe(true);

  await page.locator('#aia-row-enabled [aria-label="Remove the web value of feature-ai"]').click();
  await expect(page.locator(".aia-prov")).toHaveCount(0);
  await saveSettings();
  await restartGone();
  await expect(page.locator("#aia-in-enabled")).toHaveText("[ ] off");
  await expect(page.locator("[data-switch-source]")).toHaveText("default");
  await expect(page.locator(".aia-add-provider")).toHaveCount(0);
  expect((await api(page, "GET", "api/me")).body.ai).toBeUndefined();
  expect((await api(page, "GET", "api/admin/ai")).body.enabled).toBe(false);
  await page.keyboard.press("3");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security$/);
  await expect(page.locator("#settings-list")).toBeVisible();
  await shot(page, "admin-security");

  // Tab: sidebar and content, back and forth; j/k move through the sections from the sidebar.
  await page.keyboard.press("Tab");
  await expect(page.locator("#admin-side")).toBeFocused();
  await page.keyboard.press("j");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/server$/);
  await expect(page.locator("#admin-side")).toBeFocused();
  await page.keyboard.press("k");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security$/);
  await page.keyboard.press("Tab");
  await expect(page.locator("#settings-list")).toBeFocused();

  // Esc leaves the console, from the content and from the sidebar.
  await page.keyboard.press("Escape");
  await expect(page).not.toHaveURL(/\/admin\//);
  await command(page, "admin");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/users$/);
  await page.keyboard.press("Tab");
  await expect(page.locator("#admin-side")).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(page).not.toHaveURL(/\/admin\//);

  // :audit and :settings are shortcuts into the console.
  await command(page, "audit");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/audit$/);
  await command(page, "settings");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security$/);
});

test("admin console: the divider between the sidebar and the content drags, is kept after a reload, resets on a double click, and takes the arrows", async () => {
  test.setTimeout(180_000);
  await page.evaluate(() => localStorage.removeItem("k9w.adminSideWidth"));
  const open = async () => {
    await page.goto(`${BASE}/ns/_/admin/users`);
    await loaded(page, 2);
  };
  await open();
  await exerciseSplitter(page, {
    handle: ".admin > .splitter",
    pane: ".admin-side",
    key: "k9w.adminSideWidth",
    grows: 1,
    reopen: async () => {
      await page.reload();
      await loaded(page, 2);
    },
    name: "admin",
  });
  // Tab still goes sidebar, content: the divider is not a stop.
  await page.keyboard.press("Tab");
  await expect(page.locator("#admin-side")).toBeFocused();
});

test("overview: a click focuses in place, Enter or a double click opens; the borders between the cards drag, are kept, reset; a slot of the timeline says what it holds", async () => {
  test.setTimeout(240_000);
  const size = page.viewportSize();
  const v3 = process.env.E2E_OVERVIEW_SHOTS_V3;
  if (v3) mkdirSync(v3, { recursive: true });
  await page.setViewportSize({ width: 1920, height: 1080 });
  const card = (id) => page.locator(`.ov-card[data-block="${id}"]`);
  const ready = async () => {
    await expect(page.locator(".ov-kpis")).toBeVisible({ timeout: 30_000 });
    await expect(card("namespaces").locator(".ov-tr.ov-link").first()).toBeVisible({ timeout: 30_000 });
    await page.waitForTimeout(300); // the cards measure their rows
  };
  await page.goto(`${BASE}/ns/_/overview`);
  await page.evaluate(() => localStorage.removeItem("k9w.overview.sizes"));
  await page.reload();
  await ready();
  for (const id of ["attention", "namespaces", "cluster", "events"]) await expect(card(id)).toBeVisible();

  // A click on a row: the address stays, its card is focused and the row has the cursor.
  const nsRow = card("namespaces").locator(".ov-tr.ov-link").nth(1);
  const nsName = (await nsRow.locator(".ov-td").first().innerText()).trim();
  await nsRow.click();
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(page.locator('.ov-card.ov-active[data-block="namespaces"]')).toBeVisible();
  await expect(nsRow).toHaveClass(/\bsel\b/);
  // A click on another card's title: that card, still no navigation.
  await card("cluster").locator(".ov-title").click();
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(page.locator('.ov-card.ov-active[data-block="cluster"]')).toBeVisible();
  // Back on the namespaces: Enter opens it in full, the cursor on the row clicked; Esc comes back to the same card.
  await nsRow.click();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/ns\/_\/overview\/namespaces$/);
  await expect(page.locator(".ov-detail-block .ov-tr.sel")).toContainText(nsName);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(page.locator('.ov-card.ov-active[data-block="namespaces"]')).toBeVisible();
  // A double click opens a card too.
  await card("attention").locator(".ov-title").dblclick();
  await expect(page).toHaveURL(/\/ns\/_\/overview\/attention$/);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(page.locator('.ov-card.ov-active[data-block="attention"]')).toBeVisible();
  await ready();
  if (v3) for (const theme of ["k9s", "k9w-light"]) {
    await page.evaluate((t) => localStorage.setItem("k9w.theme", t), theme);
    await page.reload();
    await ready();
    await page.screenshot({ path: `${v3}/overview-default-${theme}-1920x1080.png` });
  }

  // The borders: one between the columns, one in each column.
  const col = page.locator(".ov-summary > .ov-split-col");
  const row1 = page.locator('.ov-col[data-col="1"] > .ov-split-row');
  await expect(col).toHaveCount(1);
  await expect(page.locator(".ov-split-row")).toHaveCount(2);
  await expect(col).toHaveAttribute("role", "separator");
  // Each row border sits between its column's cards, never above the first (a card's CSS order
  // once moved it to the top, over the title of the card below).
  const misplaced = await page.evaluate(() =>
    [...document.querySelectorAll(".ov-col")].flatMap((c) => {
      const kids = [...c.children].map((e) => ({ split: e.classList.contains("ov-split-row"), r: e.getBoundingClientRect() }));
      return kids.flatMap((k, i) => {
        if (!k.split) return [];
        const above = kids.slice(0, i).filter((x) => !x.split).at(-1);
        const below = kids.slice(i + 1).find((x) => !x.split);
        return above && below && above.r.bottom <= k.r.top + 1 && k.r.bottom <= below.r.top + 1 ? [] : [c.getAttribute("data-col")];
      });
    }),
  );
  expect(misplaced).toEqual([]);
  const box = async (id) => (await card(id).boundingBox());
  const drag = async (h, dx, dy) => {
    const b = await h.boundingBox();
    const [x, y] = [b.x + b.width / 2, b.y + b.height / 2];
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + dx / 2, y + dy / 2, { steps: 5 });
    await page.mouse.move(x + dx, y + dy, { steps: 5 });
    await page.mouse.up();
  };
  const nsShown = async () => card("namespaces").locator(".ov-tr:not(.ov-th)").count();
  const nsMore = async () => {
    const t = await card("namespaces").locator(".ov-more:not(.ov-note-line)").allInnerTexts();
    const m = t.join(" ").match(/\+(\d+) more/);
    return m ? Number(m[1]) : 0;
  };
  const total = Number((await card("namespaces").locator(".ov-title .t-count").innerText()).replace(/\D/g, ""));
  const a0 = await box("attention");
  const n0 = await box("namespaces");
  const shown0 = await nsShown();
  expect(shown0 + (await nsMore())).toBe(total);
  // Drag the column border right: Needs attention gets wider by as much.
  await drag(col, 200, 0);
  const a1 = await box("attention");
  expect(Math.abs(a1.width - a0.width - 200), `attention ${a0.width} -> ${a1.width}`).toBeLessThanOrEqual(4);
  expect(await page.evaluate(() => document.body.classList.contains("splitting"))).toBe(false);
  expect(await page.evaluate(() => String(getSelection()))).toBe("");
  // Drag the right column's border up: the namespaces card gets shorter and shows fewer rows, the rest in "+N more".
  await drag(row1, 0, -(n0.height - 160));
  const n1 = await box("namespaces");
  expect(n1.height).toBeLessThan(n0.height - 100);
  await expect.poll(nsShown).toBeLessThan(shown0);
  const shown1 = await nsShown();
  await expect.poll(nsMore).toBe(total - shown1);
  expect(await nsMore()).toBeGreaterThan(0);
  // No card below its title and a few rows, however far the border goes.
  await drag(row1, 0, -2000);
  expect((await box("namespaces")).height).toBeGreaterThanOrEqual(5 * 18);
  await drag(row1, 0, 2000);
  expect((await box("cluster")).height).toBeGreaterThanOrEqual(5 * 18);
  await drag(row1, 0, -2000);
  await drag(row1, 0, n1.height - (await box("namespaces")).height);
  const n2 = await box("namespaces");
  expect(Math.abs(n2.height - n1.height), `${n1.height} -> ${n2.height}`).toBeLessThanOrEqual(18); // back to about where it was (a row)
  expect(await page.evaluate(() => localStorage.getItem("k9w.overview.sizes"))).toMatch(/"col":0\.\d+.*"row1":0\.\d+/);
  // A click on a border takes no focus and opens nothing.
  await col.click();
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  // A reload keeps the sizes.
  await page.reload();
  await ready();
  expect(Math.abs((await box("attention")).width - a1.width)).toBeLessThanOrEqual(3);
  expect(Math.abs((await box("namespaces")).height - n2.height)).toBeLessThanOrEqual(3);
  if (v3) for (const theme of ["k9s", "k9w-light"]) {
    await page.evaluate((t) => localStorage.setItem("k9w.theme", t), theme);
    await page.reload();
    await ready();
    await row1.hover();
    await page.screenshot({ path: `${v3}/overview-resized-${theme}-1920x1080.png` });
  }
  await page.evaluate(() => localStorage.removeItem("k9w.theme"));
  await page.reload();
  await ready();
  // The keyboard: focus a border, the arrows move it.
  await col.focus();
  const before = (await box("attention")).width;
  await page.keyboard.press("ArrowLeft");
  expect((await box("attention")).width).toBeLessThan(before - 4);
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  // A double click puts each border back to its default.
  await col.dblclick();
  await row1.dblclick();
  expect(Math.abs((await box("attention")).width - a0.width)).toBeLessThanOrEqual(3);
  expect(Math.abs((await box("namespaces")).height - n0.height)).toBeLessThanOrEqual(3);
  await expect.poll(nsShown).toBe(shown0);
  expect(await page.evaluate(() => localStorage.getItem("k9w.overview.sizes"))).toBeNull();

  // The timeline: hovering a slot shows its time window and counts in a tooltip, kept in the window.
  const svg = card("events").locator(".ov-cols-svg").first();
  const s = await svg.boundingBox();
  await page.mouse.move(s.x + s.width * (11.5 / 12), s.y + s.height / 2);
  const tip = page.locator(".ov-tip");
  await expect(tip).toBeVisible();
  await expect(tip).toHaveAttribute("data-slot", "11");
  await expect(tip.locator(".ov-tip-when")).toHaveText(/^\d\d:\d\d–\d\d:\d\d \(5m ago–now\)$/);
  await expect(tip).toContainText(/\d+ (warnings?|changes?)/);
  await expect(card("events").locator('.ov-cols-slot.hi[data-slot="11"]')).toHaveCount(2); // the band across both rows
  const t = await tip.boundingBox();
  expect(t.x).toBeGreaterThanOrEqual(0);
  expect(t.x + t.width).toBeLessThanOrEqual(1920);
  if (v3) for (const theme of ["k9s", "k9w-light"]) {
    await page.evaluate((th) => localStorage.setItem("k9w.theme", th), theme);
    await page.reload();
    await ready();
    const sb = await card("events").locator(".ov-cols-svg").first().boundingBox();
    // A slot with warnings, if there is one: the newest with a bar.
    const slots = await card("events").locator(".ov-cols-chart").first().locator(".ov-cols-slot").evaluateAll((gs) => gs.map((g) => g.querySelectorAll(".ov-cols-bar").length));
    const i = Math.max(0, slots.lastIndexOf(1) >= 0 ? slots.lastIndexOf(1) : 11);
    await page.mouse.move(sb.x + sb.width * ((i + 0.5) / 12), sb.y + sb.height / 2);
    await expect(page.locator(".ov-tip")).toBeVisible();
    const cb = await card("events").boundingBox();
    await page.screenshot({ path: `${v3}/timeline-hover-${theme}.png`, clip: { x: Math.max(0, cb.x - 40), y: Math.max(0, cb.y - 160), width: Math.min(1920 - Math.max(0, cb.x - 40), cb.width + 80), height: Math.min(1080 - Math.max(0, cb.y - 160), cb.height + 200) } });
  }
  await page.evaluate(() => localStorage.removeItem("k9w.theme"));
  await page.reload();
  await ready();
  // ←/→ on the focused chart move between the slots, with the same tooltip.
  await card("events").locator(".ov-timeline").focus();
  await page.keyboard.press("ArrowLeft");
  await expect(page.locator(".ov-tip")).toHaveAttribute("data-slot", "11");
  await page.keyboard.press("ArrowLeft");
  await expect(page.locator(".ov-tip")).toHaveAttribute("data-slot", "10");
  await expect(page.locator(".ov-tip .ov-tip-when")).toHaveText(/\(10–5m ago\)$/);
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  // A click on a slot filters the card in place; again: every row.
  const sb = await card("events").locator(".ov-cols-svg").first().boundingBox();
  await page.mouse.click(sb.x + sb.width * (11.5 / 12), sb.y + sb.height / 2);
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(card("events").locator(".ov-title .t-filter")).toContainText("5m ago–now");
  await page.mouse.click(sb.x + sb.width * (11.5 / 12), sb.y + sb.height / 2);
  await expect(card("events").locator(".ov-title .t-filter")).toHaveCount(0);
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await page.mouse.move(5, 5);
  await page.setViewportSize(size);
});

test("admin console: Tab cycles sidebar and content in every section without changing the section or flickering", async () => {
  test.setTimeout(120_000);
  for (const id of ADMIN_SECTIONS) await expectTabKeepsSection(page, id);
});

test("admin console: the users table fits its pane, has no fold button, and a sort keeps every member under its group", async () => {
  test.setTimeout(120_000);
  await page.goto(`${BASE}/ns/_/admin/users`);
  await loaded(page, 2);
  const grid = page.locator("#main-grid");
  const fits = async (what) => {
    const m = await grid.evaluate((el) => ({ sw: el.scrollWidth, cw: el.clientWidth, left: el.scrollLeft }));
    expect(m.sw, `the users table is wider than its pane (${what})`).toBeLessThanOrEqual(m.cw);
    expect(m.left).toBe(0);
  };
  const table = () =>
    page.locator("#main-grid .tbody [role=row]").evaluateAll((rs) =>
      rs.map((r) => ({ key: r.dataset.key, cells: [...r.querySelectorAll("[role=gridcell]")].map((c) => c.innerText) })),
    );
  // Every member row sits directly under its own group row (data-key u:<group>/<user>, g:<group>).
  const expectTree = (rs, what) => {
    expect(rs.length, what).toBeGreaterThan(2);
    let group = null;
    for (const r of rs) {
      expect(r.cells[0].trim(), `${what}: empty NAME cell of ${r.key}`).not.toBe("");
      if (r.key.startsWith("g:")) {
        expect(r.cells[0], what).toMatch(/^[▾▸] /);
        expect(rs.filter((x) => x.key === r.key), `${what}: ${r.key} twice`).toHaveLength(1);
        group = r.key.slice(2);
      } else {
        expect(r.key.startsWith("u:" + group + "/"), `${what}: ${r.key} under the group ${group}`).toBe(true);
        expect(r.cells[0], what).not.toMatch(/^[▾▸]/);
      }
    }
  };

  await fits("loaded");
  // Drawn as a tree: ├─ on every member but the last of its group, └─ on the last; the glyph is not in the text.
  const glyphs = await grid.evaluate((g) =>
    [...g.querySelectorAll(".tbody [role=row]")].map((r) => {
      const c = r.querySelector("[role=gridcell]");
      return { group: /^[▾▸]/.test(c.textContent), glyph: getComputedStyle(c, "::before").content.replace(/"/g, ""), text: c.textContent };
    }),
  );
  let members = 0;
  glyphs.forEach((r, i) => {
    if (r.group) return;
    members++;
    const lastOfGroup = i === glyphs.length - 1 || glyphs[i + 1].group;
    expect(r.glyph, `${r.text}: ${lastOfGroup ? "last" : "middle"} member`).toBe(lastOfGroup ? "└─ " : "├─ ");
    expect(r.text).not.toMatch(/[├└]/);
  });
  expect(members).toBeGreaterThan(1);
  await uiShot(page, "users-tree");
  // The buttons of a group row: add member and delete, no fold or unfold; they stay clear of the STATUS cell.
  await grid.locator(".tbody [role=row]", { hasText: "k9w:viewer (" }).click();
  await expect(page.locator(".tr.sel .adm-row-acts")).toBeVisible();
  await expect(page.locator(".adm-ra", { hasText: /^(fold|unfold)$/ })).toHaveCount(0);
  const clear = await page.evaluate(() => {
    const row = document.querySelector(".tr.sel");
    const acts = row.querySelector(".adm-row-acts").getBoundingClientRect();
    const status = row.querySelector("[role=gridcell]:nth-child(5)").getBoundingClientRect();
    const g = document.querySelector("#main-grid");
    return { actsLeft: acts.left, statusRight: status.right, vis: g.style.getPropertyValue("--vis-right"), sw: g.scrollWidth, cw: g.clientWidth };
  });
  expect(clear.actsLeft, JSON.stringify(clear)).toBeGreaterThanOrEqual(clear.statusRight - 1);
  // A user row has one button, edit: it fits too.
  await grid.locator(".tbody [role=row]", { hasText: viewer.name }).first().click();
  await fits("a user row selected");
  await expect(page.locator(".tr.sel .adm-row-acts")).toBeVisible();

  const header = (name) => grid.locator("[role=columnheader]", { hasText: new RegExp("^" + name) });
  const base = await table();
  expectTree(base, "default order");
  for (const col of ["NAME", "ACCESS", "2FA", "RECOVERY CODES", "STATUS"]) {
    for (const dir of ["ascending", "descending"]) {
      await header(col).click();
      await expect(header(col)).toHaveAttribute("aria-sort", dir);
      const rs = await table();
      expectTree(rs, `${col} ${dir}`);
      expect(rs.map((r) => r.key).sort()).toEqual(base.map((r) => r.key).sort());
      await fits(`${col} ${dir}`);
    }
  }
  // By name the groups are in name order, and so are the members of each group.
  await header("NAME").click();
  await expect(header("NAME")).toHaveAttribute("aria-sort", "ascending");
  const named = await table();
  const groups = named.filter((r) => r.key.startsWith("g:")).map((r) => r.key.slice(2));
  expect(groups).toEqual([...groups].sort((a, b) => a.localeCompare(b, "en", { numeric: true })));
  for (const g of groups) {
    const members = named.filter((r) => r.key.startsWith("u:" + g + "/")).map((r) => r.key.slice(("u:" + g + "/").length));
    expect(members).toEqual([...members].sort((a, b) => a.localeCompare(b, "en", { numeric: true })));
  }
  // The keys sort too (shift-n), and a refresh of the table (every 5 s) keeps the sort and the tree.
  await grid.focus();
  await page.keyboard.press("Shift+N");
  await expect(header("NAME")).toHaveAttribute("aria-sort", "descending");
  await page.waitForTimeout(6000);
  await expect(header("NAME")).toHaveAttribute("aria-sort", "descending");
  expectTree(await table(), "after a refresh");
  await fits("after a refresh");
  // The periodic refresh may replace the row while it is scrolled to.
  await expect(() => page.locator(".tr.sel").first().scrollIntoViewIfNeeded({ timeout: 2000 })).toPass({ timeout: 15000 });
  await xshot(page, "users-sorted-dark");
  await page.evaluate(() => (document.documentElement.dataset.theme = "solarized-light"));
  await xshot(page, "users-sorted-solarized-light");
  await page.evaluate(() => delete document.documentElement.dataset.theme);
  // The address jumps above left the remembered namespace: the later tests list namespaced objects.
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
});

test("admin console: the audit log lists earlier events newest first; search and the outcome filter narrow it", async () => {
  await command(page, "audit");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/audit$/);
  await loaded(page, 5);
  const cells = () => page.locator("#main-grid .tbody [role=row]").evaluateAll((rs) => rs.map((r) => [...r.querySelectorAll("[role=gridcell]")].map((c) => c.innerText)));
  const col = (r, name) => r[["TIME", "USER", "ACTION", "RESOURCE", "NAMESPACE", "NAME", "OUTCOME", "SOURCE"].indexOf(name)];
  const all = await cells();
  const actions = all.map((r) => col(r, "ACTION"));
  expect(actions).toContain("user_add");
  expect(actions).toContain("login");
  expect(all.map((r) => col(r, "USER"))).toContain(admin.name);
  // Newest first: the times (MM-DD HH:MM:SS) never go up the list.
  const times = all.map((r) => col(r, "TIME"));
  expect(times).toEqual([...times].sort().reverse());
  await shot(page, "admin-audit");

  // `/` is the server-side substring search.
  await filter(page, "user_add");
  await expect.poll(async () => (await cells()).length).toBeGreaterThan(0);
  await expect.poll(async () => (await cells()).every((r) => col(r, "ACTION") === "user_add")).toBe(true);
  await page.keyboard.press("Escape");
  await expect.poll(async () => (await cells()).some((r) => col(r, "ACTION") === "login")).toBe(true);

  // The outcome picker: the wrong password of the second test is a failure.
  await choose(page.getByRole("combobox", { name: "Filter by outcome" }), "failure");
  await expect.poll(async () => (await cells()).length).toBeGreaterThan(0);
  await expect.poll(async () => (await cells()).every((r) => col(r, "OUTCOME") === "failure")).toBe(true);
  await choose(page.getByRole("combobox", { name: "Filter by outcome" }), "");
  await expect.poll(async () => (await cells()).some((r) => col(r, "OUTCOME") === "success")).toBe(true);

  // Enter opens the event's details.
  await page.locator("#main-grid .tbody [role=row]").first().click();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toContainText("Audit event");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
});

test("admin console: a setting that needs no confirmation (session-idle-timeout) is saved, restarts k9w, shows source web, is audited, and resets", async () => {
  test.setTimeout(240_000);
  await command(page, "settings");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security$/);
  const input = page.locator("#set-in-session-idle-timeout-m"); // the minutes field
  await expect(input).toBeVisible();
  // The default is 12 h (the absolute timeout), so the edit is 11 h and some minutes: never above the absolute one.
  const before = await input.inputValue();
  const beforeH = await page.locator("#set-in-session-idle-timeout-h").inputValue();
  const human = (h, m) => [Number(h) ? `${h} h` : "", Number(m) ? `${m} min` : ""].filter(Boolean).join(" ") || "0 s";
  const next = before === "45" ? "50" : "45";
  const src = settingRow("session-idle-timeout").locator(".set-src");
  const sourceBefore = (await src.innerText()).trim();
  expect(sourceBefore).not.toBe("web");
  const startedAt = (await api(page, "GET", "api/admin/settings")).body.restartedAt;

  await setDuration("session-idle-timeout", { h: 11, m: next });
  await expect(page.locator(".set-count")).toContainText("1 change");
  await expect(settingRow("session-idle-timeout")).toHaveClass(/set-dirty/);
  await page.setViewportSize({ width: 1600, height: 900 });
  for (const t of ["one-dark", "k9w-light"]) {
    await page.evaluate((id) => (document.documentElement.dataset.theme = id), t);
    await page.screenshot({ path: `/tmp/polish-settings-${t}.png` });
  }
  await page.evaluate(() => delete document.documentElement.dataset.theme);
  await page.setViewportSize({ width: 1400, height: 820 });
  await page.keyboard.press("s");
  const summary = page.getByRole("dialog");
  await expect(summary).toContainText("Save the settings");
  await expect(summary).toContainText(`session-idle-timeout: ${human(beforeH, before)} → 11 h ${next} min`);
  await page.getByRole("button", { name: "<Save and restart>" }).click();
  await stepUpIfAsked();
  await restartGone();
  await expect(page.locator(".flash").first()).toContainText("settings saved: k9w restarted");
  await expect(input).toHaveValue(next);
  await expect(src).toHaveText("web");
  expect((await api(page, "GET", "api/admin/settings")).body.restartedAt).not.toBe(startedAt);
  await expect(page.locator(".set-pending")).toHaveCount(0);

  // The session survives the restart and the audit log has the change.
  await command(page, "audit");
  await filter(page, "settings_change");
  await expect(page.locator("#main-grid .tbody [role=row]", { hasText: "session-idle-timeout" }).first()).toBeVisible();
  await command(page, "settings");

  // r removes the web value; saving puts the old source back.
  await settingRow("session-idle-timeout").locator(".set-meta").click();
  await page.keyboard.press("r");
  await expect(input).toBeDisabled();
  await saveSettings();
  await restartGone();
  await expect(src).toHaveText(sourceBefore);
  await expect(input).toHaveValue(before);
  await expect(page.locator("#set-in-session-idle-timeout-h")).toHaveValue(beforeH);
});

test("admin console: log-level is a dropdown (the pop-up menu look); a pick is saved, takes effect, and resets", async () => {
  test.setTimeout(240_000);
  await command(page, "settings");
  await page.keyboard.press("4");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/server$/);
  const btn = page.locator("#set-in-log-level");
  await expect(btn).toBeVisible();
  expect(await page.locator("input#set-in-log-level").count()).toBe(0); // no free text
  const api0 = (await api(page, "GET", "api/admin/settings")).body.settings.find((s) => s.key === "log-level");
  expect(api0.options).toEqual(["debug", "info", "warn", "error"]);
  const src = settingRow("log-level").locator(".set-src");
  const sourceBefore = (await src.innerText()).trim();
  const before = api0.value;
  const target = before === "error" ? "warn" : "error";
  const rowEl = settingRow("log-level");
  const menu = rowEl.locator(".k-pop");
  const options = menu.locator('[role="option"]');
  await rowEl.locator(".set-meta").click(); // selects the row
  // Enter opens the dropdown; j/k move, Esc/outside click close.
  await page.keyboard.press("Enter");
  await expect(menu).toBeVisible();
  await expect(options).toHaveText([/\*?debug/, /\*?info/, /\*?warn/, /\*?error/]);
  await expect(menu.locator('[role="option"][aria-selected="true"]')).toContainText(before); // starts on the current value
  await page.screenshot({ path: "/tmp/log-level-menu.png" });
  // Esc closes without a change; so does a click outside; Space opens too.
  await page.keyboard.press("Escape");
  await expect(menu).toHaveCount(0);
  await expect(page.locator(".set-count")).toHaveText("no changes");
  await expect(page.locator("#settings-list")).toBeFocused();
  await page.keyboard.press("Space");
  await expect(menu).toBeVisible();
  await page.mouse.click(3, 400);
  await expect(menu).toHaveCount(0);
  await expect(page.locator(".set-count")).toHaveText("no changes");
  // j/k move, Enter picks.
  await page.keyboard.press("Enter");
  await expect(menu).toBeVisible();
  await page.keyboard.press("G"); // error
  if (target === "warn") await page.keyboard.press("k");
  await expect(menu.locator(".k-opt.k-opt-hi")).toContainText(target);
  await page.keyboard.press("Enter");
  await expect(menu).toHaveCount(0);
  await expect(btn).toContainText(target);
  await expect(page.locator(".set-count")).toContainText("1 change");
  await expect(settingRow("log-level")).toHaveClass(/set-dirty/);
  await saveSettings();
  await restartGone();
  await expect(btn).toContainText(target);
  await expect(src).toHaveText("web");
  expect((await api(page, "GET", "api/admin/settings")).body.settings.find((s) => s.key === "log-level").value).toBe(target);
  // The server refuses a value outside the options.
  const bad = await api(page, "PUT", "api/admin/settings", { values: { "log-level": "loud" } });
  expect(bad.status).toBe(400);
  // Reset: r removes the web value; saving puts the old source and value back.
  await settingRow("log-level").locator(".set-meta").click();
  await page.keyboard.press("r");
  await saveSettings();
  await restartGone();
  await expect(btn).toContainText(before);
  await expect(src).toHaveText(sourceBefore);
  expect((await api(page, "GET", "api/admin/settings")).body.settings.find((s) => s.key === "log-level").value).toBe(before);
});

test("admin console: a network setting (trusted-proxies) needs the confirmation, which keeps it; an unconfirmed one rolls back", async () => {
  test.setTimeout(420_000);
  await page.keyboard.press("4");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/server$/);
  const input = page.locator("#set-in-trusted-proxies");
  const src = settingRow("trusted-proxies").locator(".set-src");
  await expect(input).toBeVisible();
  const original = await input.inputValue();
  const sourceBefore = (await src.innerText()).trim();
  const pending = page.locator(".set-pending");
  const confirm = async () => {
    await pending.getByRole("button", { name: "<Confirm>" }).click();
    await stepUpIfAsked(null);
    await expect(pending).toHaveCount(0);
    await expect(page.locator(".flash").first()).toContainText("settings confirmed");
  };

  // Kept: restart, countdown banner, Confirm.
  await setSetting("trusted-proxies", "10.1.2.0/24");
  await page.keyboard.press("s");
  await expect(page.getByRole("dialog")).toContainText("you have 60 s to confirm");
  await page.getByRole("button", { name: "<Save and restart>" }).click();
  await stepUpIfAsked();
  await restartGone();
  await expect(pending).toBeVisible();
  await expect(pending).toContainText("trusted-proxies");
  await expect(pending.locator(".set-secs")).toHaveText(/^\d+ s$/);
  await shot(page, "admin-pending");
  // The banner shows on every section.
  await page.keyboard.press("3");
  await expect(pending).toBeVisible();
  await page.keyboard.press("4");
  await confirm();
  await expect(input).toHaveValue("10.1.2.0/24");
  await expect(src).toHaveText("web");
  await page.reload();
  await expect(page.locator("#set-in-trusted-proxies")).toHaveValue("10.1.2.0/24");
  await expect(pending).toHaveCount(0);

  // Not confirmed: after 60 s k9w restarts with the value from before.
  await setSetting("trusted-proxies", "10.9.0.0/16");
  await saveSettings();
  await restartGone();
  await expect(pending).toBeVisible();
  await expect(pending).toHaveCount(0, { timeout: 150_000 });
  await restartGone();
  await expect(page.locator("#set-in-trusted-proxies")).toHaveValue("10.1.2.0/24");
  await expect(page.locator(".flash").first()).toContainText("not confirmed in time");

  // Removing the override is a network change too: confirm it, and the state is as before.
  await settingRow("trusted-proxies").locator(".set-meta").click();
  await page.keyboard.press("r");
  await saveSettings();
  await restartGone();
  await expect(pending).toBeVisible();
  await confirm();
  await expect(page.locator("#set-in-trusted-proxies")).toHaveValue(original);
  await expect(src).toHaveText(sourceBefore);

  // The audit log recorded all of it.
  await command(page, "audit");
  await filter(page, "settings_");
  for (const a of ["settings_change", "settings_confirm", "settings_rollback"]) {
    await expect(page.locator("#main-grid .tbody [role=row]", { hasText: a }).first()).toBeVisible();
  }
});

test("admin console: the Save and Discard buttons do what the keys do, and the sections are captured", async () => {
  test.setTimeout(120_000);
  await command(page, "settings");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security$/);
  const bar = page.getByRole("toolbar", { name: "Save actions" });
  await expect(bar.getByRole("button", { name: /Discard/ })).toBeDisabled();
  // require-2fa is gone: TOTP is always required, so the Security page has no such row.
  await expect(settingRow("require-2fa")).toHaveCount(0);
  // A click on a row selects it; the key u drops that row's edit.
  const row = settingRow("session-idle-timeout");
  await row.locator(".set-meta").click();
  await expect(row).toHaveClass(/set-sel/);
  await setDuration("session-idle-timeout", { h: 5, m: 41 });
  await expect(row).toHaveClass(/set-dirty/);
  await expect(page.locator(".set-count")).toContainText("1 change");
  await row.locator(".set-meta").click();
  await page.keyboard.press("u");
  await expect(page.locator(".set-count")).toHaveText("no changes");
  // The absolute timeout is capped at 12 h: the form says so before the server does.
  await setDuration("session-absolute-timeout", { h: 13 });
  await expect(settingRow("session-absolute-timeout").locator(".set-problem")).toContainText("at most 12 h");
  await page.keyboard.press("d");
  await expect(page.locator(".set-count")).toHaveText("no changes");
  // Edit a duration, then Discard from the bar.
  await setDuration("session-idle-timeout", { h: 5, m: 41 });
  await expect(page.locator(".set-count")).toContainText("1 change");
  await expect(bar.getByRole("button", { name: /Save/ })).toBeEnabled();
  await bar.getByRole("button", { name: /Discard/ }).click();
  await expect(page.locator(".set-count")).toHaveText("no changes");
  await expect(page.locator("#settings-list")).toBeFocused();

  await page.setViewportSize({ width: 1800, height: 1000 });
  await page.evaluate(() => (document.documentElement.dataset.theme = "one-dark"));
  await page.screenshot({ path: "/tmp/settings-security-dark.png" });
  await page.evaluate(() => (document.documentElement.dataset.theme = "k9w-light"));
  await page.screenshot({ path: "/tmp/settings-security-light.png" });
  await page.keyboard.press("4");
  await page.evaluate(() => (document.documentElement.dataset.theme = "one-dark"));
  await expect(page).toHaveURL(/\/ns\/_\/admin\/server$/);
  await expect(page.locator("#settings-list")).toBeVisible();
  await page.screenshot({ path: "/tmp/settings-server-dark.png" });
  await page.evaluate(() => delete document.documentElement.dataset.theme);
  await page.setViewportSize({ width: 1400, height: 820 });
  await page.keyboard.press("Escape");
});

test("admin console: turning read-only off applies at once, without a reload: the header says RW and e edits", async () => {
  test.setTimeout(240_000);
  await command(page, "settings");
  await page.keyboard.press("4");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/server$/);
  await settingRow("read-only").locator(".set-meta").click();
  await page.keyboard.press("Enter");
  await expect(page.locator(".set-count")).toContainText("1 change");
  await saveSettings();
  await restartGone();
  await expect(page.locator(".flash").first()).toContainText("settings saved: k9w restarted");
  // No reload: the app follows the restarted server's features.
  await expect(page.locator(".info")).toContainText(/\[RW/);
  await command(page, "configmaps");
  await loaded(page);
  await selectRow(page, "text-check");
  await page.keyboard.press("e");
  await expect(page.locator(".cm-editor, [data-editor]").first()).toBeVisible();
  await page.keyboard.press("Escape"); // vim's: it does not leave
  await expect(page).toHaveURL(/\/edit$/);
  await page.keyboard.type(":q"); // :q does
  await page.keyboard.press("Enter");
  // Back to the default (read-only) for the tests after this one.
  await command(page, "settings");
  await page.keyboard.press("4");
  await settingRow("read-only").locator(".set-meta").click();
  await page.keyboard.press("r");
  await saveSettings();
  await restartGone();
  await expect(page.locator(".info")).toContainText(/\[RO/);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
});

test("admin console: refused settings show their message inline", async () => {
  test.setTimeout(120_000);
  await command(page, "settings");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security$/);
  const err = page.locator(".set-error");

  // groups: k9w:super-admin cannot be unchecked (the dropdown shows it checked and disabled), so the allowlist always keeps it.
  await settingRow("groups").locator(".set-meta").click();
  await page.keyboard.press("Enter");
  const adminOpt = page.getByRole("option", { name: /k9w:super-admin/ });
  await expect(adminOpt).toHaveAttribute("aria-selected", "true");
  await expect(adminOpt).toHaveAttribute("aria-disabled", "true");
  await expect(adminOpt).toContainText("required");
  await page.waitForTimeout(400); // the pop-up fades in: let it settle before a forced click
  await adminOpt.click({ force: true }); // aria-disabled: Playwright would wait for it to be enabled
  await expect(adminOpt).toHaveAttribute("aria-selected", "true");
  await expect(page.locator(".set-count")).toHaveText("no changes");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("option", { name: /k9w:super-admin/ })).toHaveCount(0);
  await expect(page.locator("#settings-list")).toBeFocused();

  // Client validation blocks saving an invalid form value (idle timeout under a minute).
  await setDuration("session-idle-timeout", { d: 0, h: 0, m: 0, s: 5 });
  await expect(settingRow("session-idle-timeout").locator(".set-problem")).toContainText("at least 1 min");
  await expect(page.locator(".savebar").getByRole("button", { name: "<s> Save" })).toBeDisabled();
  await page.keyboard.press("s");
  await expect(page.locator(".flash").first()).toContainText("session-idle-timeout");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.keyboard.press("d");
  await expect(page.locator(".set-count")).toHaveText("no changes");

  // A value the form allows (query string in external-url) is refused by the server inline: invalid_setting.
  await page.keyboard.press("4");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/server$/);
  // external-url comes from a flag (run.sh): disabled, with no override step, so the server's own
  // refusal of a query string is covered by the Go tests instead.
  await expect(page.locator("#set-in-external-url")).toBeDisabled();
  await expect(settingRow("external-url").getByText("Override in console")).toHaveCount(0);
  await page.keyboard.press("3");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security$/);

  // Not a whole number: the form says so before saving.
  await setDuration("session-idle-timeout", { m: "banana" });
  await expect(settingRow("session-idle-timeout").locator(".set-problem")).toContainText("whole numbers");
  await page.keyboard.press("d");
  await expect(page.locator(".set-count")).toHaveText("no changes");

  // Leaving with an unsaved edit asks first: Cancel stays, Discard moves on.
  await setDuration("session-idle-timeout", { h: 5, m: 40 });
  await expect(page.locator(".set-count")).toContainText("1 change");
  await page.keyboard.press("4");
  const leave = page.getByRole("dialog");
  await expect(leave).toContainText("Unsaved changes in Security: 1 change");
  await leave.getByRole("button", { name: "<Cancel>" }).click();
  await expect(leave).toHaveCount(0);
  await expect(page).toHaveURL(/\/ns\/_\/admin\/security$/);
  await expect(page.locator(".set-count")).toContainText("1 change");
  await page.keyboard.press("4");
  await leave.getByRole("button", { name: "<Discard>" }).click();
  await expect(page).toHaveURL(/\/ns\/_\/admin\/server$/);
  await expect(page.locator(".set-pending, .set-dirty")).toHaveCount(0);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
  await signOut();
});

test("admin: the groups tree creates a group with its RBAC binding, adds and removes a member, folds, and deletes the group", async () => {
  test.setTimeout(240_000);
  const flash = () => page.locator(".flash").first();
  const dialog = () => page.getByRole("dialog");
  const group = "e2e:team";
  const bindingName = "k9w-group-e2e-team";
  kubectl("delete", "rolebinding", bindingName, "-n", NS, "--ignore-not-found"); // left by a run that failed half way
  const grp = (name) => page.locator("#main-grid .tbody [role=row]", { has: page.locator(`[role=gridcell]:text-matches("^[▾▸] ${name} \\\\(")`) });
  if (await page.locator("#login-user").isVisible()) {
    await signIn(admin);
    await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
    await page.fill("#totp-code", await nextTotp(admin.secret));
  }
  await expect(page.locator(".frame-title").first()).toBeVisible();
  await command(page, "users");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/users$/);
  await loaded(page, 4);

  // The tree: a row per group, its users under it; built-in groups are marked; k9w:viewer has the viewer.
  await expect(grp("k9w:super-admin")).toContainText("[built-in]");
  // k9w:super-admin has no binding of its own name: k9w impersonates k9w:admin for it, which the fixtures bind.
  await expect(grp("k9w:super-admin")).toContainText("Bound");
  await expect(grp("k9w:super-admin")).not.toContainText("no RBAC binding");
  await expect(grp("k9w:viewer")).toContainText("Bound");
  await expect(page.locator(".menu")).toContainText("Add group");
  await expect(row(page, viewer.name)).toHaveCount(1);
  await expect(row(page, `${admin.name}(*)`)).toHaveCount(1);

  // Built-in groups stay.
  await grp("k9w:viewer").click();
  await page.keyboard.press("D");
  await expect(flash()).toContainText("built into k9w");

  // Add a group: the dialog checks the name and shows what it will create.
  await page.keyboard.press("n");
  await expect(dialog()).toContainText("Add group");
  await page.fill("#grp-name", "Bad Name");
  await expect(dialog()).toContainText("only a-z");
  await page.fill("#grp-name", group);
  await dialog().getByRole("radio", { name: /^namespaces/ }).check();
  await page.fill("#grp-ns", NS);
  await expect(dialog().locator(".acct-preview")).toContainText(`RoleBinding ${bindingName} in ${NS} → ClusterRole view`);
  await shot(page, "admin-group-add");
  await dialog().getByRole("button", { name: "<Create>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`group ${group} created`);
  await expect(grp(group)).toContainText(`view · ns ${NS}`);
  await expect(grp(group)).toContainText("(0)");
  expect(kubectl("get", "rolebinding", bindingName, "-n", NS, "-o", "jsonpath={.roleRef.name}")).toBe("view");

  // The cursor is on the new group: a is "add user" with the group preselected.
  await expect(grp(group)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("a");
  await expect(dialog().getByRole("checkbox", { name: new RegExp(group) })).toBeChecked();
  await expect(dialog().getByRole("radio", { name: /k9w:viewer/ })).not.toBeChecked();
  await page.keyboard.press("Escape");

  // Add the viewer as a member.
  await page.keyboard.press("m");
  await expect(dialog()).toContainText(`Add members to ${group}`);
  await dialog().getByRole("checkbox", { name: new RegExp(viewer.name) }).check();
  await dialog().getByRole("button", { name: "<Add>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`${viewer.name} added to ${group}`);
  await expect(grp(group)).toContainText("(1)");
  await expect(row(page, viewer.name)).toHaveCount(2);
  await shot(page, "admin-groups-tree");

  // A group with members is not deleted.
  await grp(group).click();
  await page.keyboard.press("D");
  await expect(flash()).toContainText("still has 1 member");
  await expect(dialog()).toHaveCount(0);

  // Fold and unfold with h and l; the fold survives the 5 s refresh.
  await page.keyboard.press("h");
  await expect(row(page, viewer.name)).toHaveCount(1);
  await expect(grp(group)).toContainText("▸");
  await page.waitForTimeout(6000);
  await expect(row(page, viewer.name)).toHaveCount(1);
  await page.keyboard.press("l");
  await expect(row(page, viewer.name)).toHaveCount(2);

  // v: the flat list (one row per account, a GROUPS column) and back.
  await page.keyboard.press("v");
  await expect(page.locator("#main-grid [role=columnheader]", { hasText: "GROUPS" })).toBeVisible();
  await expect(row(page, viewer.name)).toHaveCount(1);
  await expect(row(page, viewer.name)).toContainText(group);
  await expect(row(page, viewer.name)).toContainText("k9w:viewer");
  await page.keyboard.press("v");
  await expect(row(page, viewer.name)).toHaveCount(2);

  // The right-click menu: a user row has Edit, End sessions and Delete (the rest is in the edit modal), a group
  // row the group's actions; tree / flat is a button.
  const menu = page.locator(".ctx-box");
  await page.locator(`#main-grid .tbody [role=row][data-key="u:${group}/${viewer.name}"]`).click({ button: "right" });
  await expect(menu).toContainText("Edit");
  await expect(menu).toContainText("End sessions");
  await expect(menu).toContainText("Delete");
  for (const t of ["Reset password", `Remove from ${group}`, "Add user", "Add group", "Delete group", "Tree / flat", "What a group can do"])
    await expect(menu).not.toContainText(t);
  await shot(page, "admin-user-menu");
  // Edit opens the user's edit modal, which has the other actions.
  await menu.getByText("Edit", { exact: true }).click();
  await expect(menu).toHaveCount(0);
  const userModal = page.locator(".dialog-edit");
  await expect(userModal).toContainText(`Edit user ${viewer.name}`);
  await expect(userModal).toContainText(/reset password/i);
  await expect(userModal).toContainText(new RegExp(`remove from ${group}`, "i"));
  await page.keyboard.press("Escape");
  await expect(userModal).toHaveCount(0);
  await grp(group).click({ button: "right" });
  await expect(menu).toContainText("Delete group");
  await expect(menu).not.toContainText("Reset password");
  await shot(page, "admin-group-menu");
  await page.keyboard.press("Escape");
  await expect(menu).toHaveCount(0);
  await page.getByRole("button", { name: "view: tree (v)" }).click();
  await expect(page.locator("#main-grid [role=columnheader]", { hasText: "GROUPS" })).toBeVisible();
  await page.getByRole("button", { name: "view: flat (v)" }).click();
  await expect(row(page, viewer.name)).toHaveCount(2);

  // Remove the member from the group: its row there, not the one under k9w:viewer.
  await page.locator(`#main-grid .tbody [role=row][data-key="u:${group}/${viewer.name}"]`).click();
  await page.keyboard.press("-");
  await expect(dialog()).toContainText(`Remove ${viewer.name} from ${group}`);
  await dialog().getByRole("button", { name: "<Remove>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`${viewer.name} removed from ${group}`);
  await expect(grp(group)).toContainText("(0)");
  await expect(row(page, viewer.name)).toHaveCount(1);

  // The last group of a user stays: k9w refuses with a message.
  await row(page, viewer.name).first().click();
  await page.keyboard.press("-");
  await dialog().getByRole("button", { name: "<Remove>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText("no group");

  // A new user from the members dialog: the group is ticked, the link is shown once, the dialog lists them.
  const made = "e2e-member";
  await grp(group).click();
  await page.keyboard.press("m");
  await expect(dialog()).toContainText(`Add members to ${group}`);
  await dialog().getByRole("button", { name: "<New user>" }).click();
  await expect(dialog()).toHaveCount(2);
  await expect(dialog().last().getByRole("checkbox", { name: new RegExp(group) })).toBeChecked();
  // Esc in the nested dialog goes back to the members dialog.
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(1);
  await expect(dialog()).toContainText(`Add members to ${group}`);
  await page.keyboard.press("a");
  await page.fill("#acct-name", made);
  await dialog().last().getByRole("button", { name: "<Create>" }).click();
  await stepUpIfAsked(page.locator(".acct-password"));
  await expect(dialog().last()).toContainText(`User ${made} created`);
  expect((await page.locator(".acct-password").innerText()).trim()).toContain(`/#enroll=${made}.`);
  await dialog().last().getByRole("button", { name: "<Done>" }).click();
  await expect(dialog()).toHaveCount(1);
  await expect(dialog().getByRole("checkbox", { name: new RegExp(`${made} ?new, added`) })).toBeChecked();
  await shot(page, "admin-members-new-user");
  await dialog().getByRole("button", { name: "<Close>" }).click();
  await expect(dialog()).toHaveCount(0);
  await expect(grp(group)).toContainText("(1)");
  expect((await api(page, "DELETE", `/api/admin/users/${made}`)).status).toBeLessThan(300);
  await expect(grp(group)).toContainText("(0)");

  // Delete the empty group: its name must be typed; the RoleBinding goes with it.
  await grp(group).click();
  await page.keyboard.press("D");
  await expect(dialog()).toContainText(`Delete the group ${group}?`);
  await page.fill("#confirm-name", group);
  await page.keyboard.press("Enter");
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`group ${group} deleted`);
  await expect(grp(group)).toHaveCount(0);
  expect(() => kubectl("get", "rolebinding", bindingName, "-n", NS)).toThrow();

  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
  await signOut();
});

test("admin: the Users and Audit keys (no toolbar): New user, New group, Add member, row buttons with their confirms, Details", async () => {
  test.setTimeout(240_000);
  const flash = () => page.locator(".flash").first();
  const dialog = () => page.getByRole("dialog");
  const user = "e2e-click";
  const group = "e2e:click";
  const bindingName = "k9w-group-e2e-click";
  const grp = (name) => page.locator("#main-grid .tbody [role=row]", { has: page.locator(`[role=gridcell]:text-matches("^[▾▸] ${name} \\\\(")`) });
  const btn = (r, name) => r.getByRole("button", { name, exact: true });
  await totpLogin(admin);
  await loaded(page);
  await command(page, "users");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/users$/);
  await loaded(page, 4);
  await expect(page.locator(".set-keyhint")).toHaveCount(0);
  await expect(page.getByRole("toolbar", { name: "Users actions" })).toHaveCount(0); // no toolbar: the keys and the row buttons

  // The own account has no row buttons (the server refuses every change on it).
  await row(page, `${admin.name}(*)`).first().click();
  await expect(row(page, `${admin.name}(*)`).first().locator(".adm-row-acts button")).toHaveCount(0);

  // New user, with the key: the group under the cursor is preselected.
  await grp("k9w:viewer").click();
  await page.keyboard.press("a");
  await expect(dialog()).toContainText("Add user");
  await page.fill("#acct-name", user);
  await expect(dialog().getByRole("radio", { name: /k9w:viewer/ })).toBeChecked();
  await dialog().getByRole("button", { name: "<Create>" }).click();
  await stepUpIfAsked(page.locator(".acct-password"));
  await expect(dialog()).toContainText(`User ${user} created`);
  await dialog().getByRole("button", { name: "<Done>" }).click();
  await expect(row(page, user)).toContainText("Link pending");

  // Double click opens the default action of a user row: its edit modal; e opens its groups.
  await row(page, user).first().click();
  await shot(page, "admin-actions-users");
  await row(page, user).dblclick();
  await expect(page.locator(".dialog-edit")).toContainText(`Edit user ${user}`);
  await page.keyboard.press("Escape");
  await expect(page.locator(".dialog-edit")).toHaveCount(0);
  await page.keyboard.press("e");
  await expect(dialog()).toContainText(`Groups of ${user}`);
  await dialog().getByRole("button", { name: "<Cancel>" }).click(); // nothing changed: closes at once
  await expect(dialog()).toHaveCount(0);
  await page.keyboard.press("e");
  await dialog().getByRole("radio", { name: /k9w:editor/ }).check();
  await dialog().getByRole("button", { name: "<Cancel>" }).click(); // changed: asks
  await expect(dialog().last()).toContainText("Discard the changes?");
  await dialog().last().getByRole("button", { name: "<Keep editing>" }).click();
  await expect(dialog()).toHaveCount(1);
  await expect(dialog().getByRole("radio", { name: /k9w:editor/ })).toBeChecked();
  await page.keyboard.press("Escape");
  await dialog().last().getByRole("button", { name: "<Discard>" }).click();
  await expect(dialog()).toHaveCount(0);

  // New group, with the key, then the row buttons of the group.
  await page.keyboard.press("n");
  await expect(dialog()).toContainText("Add group");
  await page.fill("#grp-name", group);
  await dialog().getByRole("radio", { name: /^namespaces/ }).check();
  await page.fill("#grp-ns", NS);
  await dialog().getByRole("button", { name: "<Create>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`group ${group} created`);
  await expect(grp(group)).toHaveAttribute("aria-selected", "true");
  expect(kubectl("get", "rolebinding", bindingName, "-n", NS, "-o", "jsonpath={.roleRef.name}")).toBe("view");

  // Fold and unfold with the keys (there is no fold button).
  await expect(btn(grp(group), "fold")).toHaveCount(0);
  await page.keyboard.press("h");
  await expect(grp(group)).toContainText("▸");
  await page.keyboard.press("l");
  await expect(grp(group)).toContainText("▾");

  // Add member, with the key and from the row: the same dialog; cancel.
  await page.keyboard.press("m");
  await expect(dialog()).toContainText(`Add members to ${group}`);
  await dialog().getByRole("button", { name: "<Cancel>" }).click();
  await btn(grp(group), "add member").click();
  await expect(dialog()).toContainText(`Add members to ${group}`);
  await dialog().getByRole("button", { name: "<Cancel>" }).click();

  // Delete the group with its row button: the name must be typed.
  await btn(grp(group), "delete").click();
  await expect(dialog()).toContainText(`Delete the group ${group}?`);
  await page.fill("#confirm-name", group);
  await dialog().getByRole("button", { name: "<Delete>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`group ${group} deleted`);
  await expect(grp(group)).toHaveCount(0);
  expect(() => kubectl("get", "rolebinding", bindingName, "-n", NS)).toThrow();

  // A user row has one button, edit: it opens Edit user with the facts and every action and its key.
  await row(page, user).first().click();
  const userRow = row(page, user).first();
  await expect(userRow.locator(".adm-row-acts button")).toHaveCount(1);
  const editModal = page.locator(".dialog-edit");
  await btn(userRow, "edit").click();
  await expect(editModal).toContainText(`Edit user ${user}`);
  await expect(editModal.locator(".edit-head")).toContainText("k9w:viewer");
  await expect(editModal.locator(".edit-head")).toContainText("not set up");
  await expect(editModal.locator(".edit-head")).toContainText("Link pending");
  // In the tree: remove from its group; no clear sign-in waits (it has none); disable (it is enabled).
  // A k9s menu: one row per action, the key in angle brackets, the dangerous ones last.
  expect((await editModal.locator(".edit-act[data-action]").allInnerTexts()).map((t) => t.replace(/\s+/g, " ").trim())).toEqual([
    "<e> Edit groups",
    "<p> Reset password",
    "<t> Reset 2FA",
    "<x> End sessions",
    "<s> Disable",
    "<-> Remove from k9w:viewer",
    "<ctrl-d> Delete",
  ]);
  await expect(editModal.locator(".edit-act.danger")).toHaveCount(2);
  // The menu has the focus and the cursor is on the first row; j and Tab move it, k moves back.
  await expect(editModal.locator(".edit-menu")).toBeFocused();
  await expect(editModal.locator(".edit-act.sel")).toHaveAttribute("data-action", "e");
  await page.keyboard.press("j");
  await expect(editModal.locator(".edit-act.sel")).toHaveAttribute("data-action", "p");
  await page.keyboard.press("Tab");
  await expect(editModal.locator(".edit-act.sel")).toHaveAttribute("data-action", "t");
  await page.keyboard.press("k");
  await page.keyboard.press("k");
  await uiShot(page, "users-edit-modal");
  await themeShots(page, "users-edit-modal");
  // Esc closes it; so does a click outside.
  await page.keyboard.press("Escape");
  await expect(editModal).toHaveCount(0);
  await btn(userRow, "edit").click();
  await expect(editModal).toBeVisible();
  await page.mouse.click(5, 5);
  await expect(editModal).toHaveCount(0);
  // A key inside the modal runs the table's action: x asks to end the sessions.
  await btn(userRow, "edit").click();
  await page.keyboard.press("x");
  await expect(editModal).toHaveCount(0);
  await expect(dialog()).toContainText("End sessions");
  await dialog().getByRole("button", { name: "<Cancel>" }).click();
  await expect(dialog()).toHaveCount(0);

  // Delete the user from its edit modal: Cancel keeps it, the typed name deletes it.
  await btn(userRow, "edit").click();
  await editModal.locator('.edit-act[data-action="^d"]').click();
  await expect(dialog()).toContainText("Delete user");
  await dialog().getByRole("button", { name: "<Cancel>" }).click();
  await expect(row(page, user)).toHaveCount(1);
  await btn(row(page, user).first(), "edit").click();
  await page.keyboard.press("Control+d");
  await expect(dialog()).toContainText("Delete user");
  await page.fill("#confirm-name", user);
  await dialog().getByRole("button", { name: "<Delete>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`user ${user} deleted`);
  await expect(row(page, user)).toHaveCount(0);

  // The roles dialog: k9s-style tables; Compare marks the viewed group's column; Columns lists each column's values.
  await page.getByRole("button", { name: "ⓘ Roles (i)" }).click();
  const roles = dialog();
  await expect(roles).toContainText("Roles: ");
  await choose(roles.getByRole("combobox", { name: "Group" }), "k9w:viewer");
  await expect(roles).toContainText("Roles: k9w:viewer");
  await roles.locator(".role-tabs button").first().focus();
  await page.keyboard.press("2");
  await expect(roles.locator(".role-tabs button", { hasText: "Access roles" })).toHaveAttribute("aria-pressed", "true");
  await themeShots(page, "roles-access-roles");
  await page.keyboard.press("3");
  await expect(roles.locator(".role-compare thead th.role-mine")).toHaveCount(1);
  await expect(roles.locator(".role-compare td.role-yes").first()).toHaveText("✓");
  await themeShots(page, "roles-compare");
  await page.keyboard.press("4");
  const status = roles.locator('.gl-col[aria-label="STATUS"]');
  await expect(status.locator(".gl-sub")).toHaveText(["User rows:", "Group rows:"]);
  await expect(status.locator(".gl-chip", { hasText: "sign-in wait" })).toHaveText("sign-in wait");
  await themeShots(page, "users-glossary-columns");
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);

  // Audit: Enter opens the details of the selected event, x clears a filter.
  await command(page, "audit");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/audit$/);
  await loaded(page);
  await expect(page.locator(".set-keyhint")).toHaveCount(0);
  await expect(page.getByRole("toolbar", { name: "Audit actions" })).toHaveCount(0);
  await rows(page).first().click();
  await shot(page, "admin-actions-audit");
  await page.keyboard.press("Enter");
  await expect(dialog()).toContainText("Audit event");
  await shot(page, "admin-actions-audit-dialog");
  await dialog().getByRole("button", { name: "<Close>" }).click();
  await choose(page.getByRole("combobox", { name: "Filter by outcome" }), "success");
  await page.keyboard.press("x");
  await expect(page.getByRole("combobox", { name: "Filter by outcome" })).toHaveAttribute("data-value", "");

  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
  await signOut();
});

// The cluster k9w runs against cannot be added again under an alias (it would escape the
// protection of its namespaces), so the rest of the flow needs a second cluster:
// E2E_SECOND_KUBECONFIG, a kind cluster that run.sh gives the same fixtures. Without it only
// the refusal is checked.
test("admin: the primary cluster is refused under an alias; a second cluster (E2E_SECOND_KUBECONFIG) is added, tested, switched to with :ctx, back with the picker, and deleted", async () => {
  test.setTimeout(360_000);
  const flash = () => page.locator(".flash").first();
  const dialog = () => page.getByRole("dialog");
  const id = "e2e-same";
  const primaryKubeconfig = readFileSync(env("E2E_KUBECONFIG"), "utf8");
  const second = process.env.E2E_SECOND_KUBECONFIG;
  const kubeconfig = second ? readFileSync(second, "utf8") : primaryKubeconfig;
  // The backend refuses an exec plugin; the kind kubeconfig has a client certificate in the file itself.
  expect(kubeconfig).not.toMatch(/^\s*exec:/m);
  const ctxName = /^current-context:\s*(\S+)/m.exec(kubeconfig)[1];
  const keyData = /client-key-data:\s*(\S+)/.exec(kubeconfig)?.[1];
  const sockets = [];
  page.on("websocket", (ws) => sockets.push(ws.url()));

  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await loaded(page);
  await expect(page.locator("dl.info")).toContainText(/Cluster:\s*\S+\s*⇄(?:\s*▾)?\s*\[ok\]/); // name (opens the overview), ⇄ (the picker), status

  // Section 6: the primary cluster first, marked, and not editable.
  await command(page, "admin clusters");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/clusters$/);
  await expect(page.locator("#side-clusters")).toHaveClass(/active/);
  await expect(title(page)).toContainText("Clusters");
  await loaded(page, 1);
  expect((await headers(page)).join(" ").replace(/\s+/g, " ")).toMatch(/ID.*NAME.*SERVER.*STATUS.*VERSION.*NODES.*CPU.*MEM.*LATENCY.*LAST ERROR/);
  await expect(rows(page).first()).toContainText("default (primary)");
  await expect(page.locator(".set-keyhint")).toHaveCount(0);
  // The toolbar has a visible Add button (the "a" key); the primary row has test and edit.
  const addBtn = page.getByRole("button", { name: "add cluster (a)" });
  await expect(addBtn).toBeVisible();
  await expect(addBtn).toBeEnabled();
  await addBtn.click();
  await expect(dialog()).toContainText("Add cluster");
  await dialog().getByRole("button", { name: "<Cancel>" }).click();
  await expect(dialog()).toHaveCount(0);
  const primaryRow = rows(page).first();
  await primaryRow.click();
  // One button on the row, edit: it opens the unified tabbed Edit cluster modal (the primary one has no delete).
  await expect(primaryRow.locator(".adm-row-acts button")).toHaveCount(1);
  await primaryRow.getByRole("button", { name: "edit", exact: true }).click();
  const clEdit = page.locator(".dialog-cluster-edit");
  await expect(clEdit).toContainText("Edit cluster default (primary)");
  const editTabs = clEdit.locator('.ce-tabs [role="tab"]');
  expect((await editTabs.allInnerTexts()).map((t) => t.replace(/\s+/g, " ").trim())).toEqual([
    "1 General",
    "2 Access",
    "3 Metrics source",
    "4 Debug",
    "5 Alerts",
  ]);
  await expect(clEdit.getByRole("button", { name: "<s> Save" })).toBeDisabled();
  await expect(clEdit.getByRole("button", { name: "<d> Discard" })).toBeDisabled();
  // Tab switching via number keys; General holds the right-sizing switch of this cluster; dirty mark + Discard works.
  await page.keyboard.press("5");
  await expect(editTabs.nth(4)).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("1");
  await expect(editTabs.nth(0)).toHaveAttribute("aria-selected", "true");
  await expect(clEdit).toContainText("Right-sizing");
  // General shows one section at a time (its sidebar): the label is under Label & colour.
  await clEdit.getByRole("option", { name: "Label & colour" }).click();
  await page.fill("#lk-label", "TMP");
  await expect(editTabs.nth(0)).toContainText("*");
  await expect(clEdit.getByRole("button", { name: "<s> Save" })).toBeEnabled();
  await clEdit.getByRole("button", { name: "<d> Discard" }).click();
  await expect(editTabs.nth(0)).not.toContainText("*");
  await expect(clEdit.getByRole("button", { name: "<s> Save" })).toBeDisabled();
  await page.keyboard.press("1");
  await themeShots(page, "clusters-edit-modal");
  await page.keyboard.press("Escape");
  await expect(clEdit).toHaveCount(0);
  // Right-click action menu: shortened to the core row actions; no ⓘ marker (the info shows by itself), hover & keyboard tooltip inside the viewport.
  const rowBox = await primaryRow.boundingBox();
  await page.mouse.click(rowBox.x + 120, rowBox.y + rowBox.height / 2, { button: "right" });
  const ctxMenu = page.locator('[data-ctxmenu] [role="menu"]');
  await expect(ctxMenu).toBeVisible();
  const ctxItems = ctxMenu.locator('[role="menuitem"]');
  const ctxLabels = await ctxItems.locator(".ctx-label").allInnerTexts();
  expect(ctxLabels).toEqual(["Open", "Edit", "Test connection", "Delete"]);
  for (const l of ctxLabels) expect(l.trim().split(/\s+/).length).toBeLessThanOrEqual(3);
  // No ⓘ marker on the rows: the info shows by itself on hover or selection.
  await expect(ctxItems.locator(".ctx-info")).toHaveCount(0);
  const menuBoxBefore = await ctxMenu.boundingBox();
  const editItem = ctxItems.filter({ hasText: "Edit" });
  await editItem.hover();
  const tip = page.locator('[data-ctxmenu] [role="tooltip"]');
  await expect(tip).toBeVisible();
  await expect(tip).toContainText("General");
  await expect(tip).toContainText("Right-sizing");
  await expect(tip).toContainText("RBAC YAML");
  const tipId = await tip.getAttribute("id");
  await expect(editItem).toHaveAttribute("aria-describedby", tipId);
  const menuBoxAfter = await ctxMenu.boundingBox();
  expect(Math.abs(menuBoxAfter.width - menuBoxBefore.width)).toBeLessThan(1);
  expect(Math.abs(menuBoxAfter.height - menuBoxBefore.height)).toBeLessThan(1);
  const vp = page.viewportSize();
  const tipBox = await tip.boundingBox();
  expect(tipBox.x).toBeGreaterThanOrEqual(0);
  expect(tipBox.y).toBeGreaterThanOrEqual(0);
  expect(tipBox.x + tipBox.width).toBeLessThanOrEqual(vp.width);
  expect(tipBox.y + tipBox.height).toBeLessThanOrEqual(vp.height);
  // Keyboard parity: j moves to Test connection and updates the tooltip and aria-describedby.
  await page.keyboard.press("j");
  await expect(tip).toContainText("Probe the cluster API server");
  await expect(ctxItems.filter({ hasText: "Test connection" })).toHaveAttribute("aria-describedby", tipId);
  // Leaving the menu hides the tooltip; Esc closes the whole menu.
  await page.mouse.move(5, 5);
  await expect(tip).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(ctxMenu).toHaveCount(0);
  // Near the right edge, the tooltip flips left and stays inside the viewport.
  await page.mouse.click(vp.width - 40, rowBox.y + rowBox.height / 2, { button: "right" });
  await expect(ctxMenu).toBeVisible();
  await ctxItems.filter({ hasText: "Edit" }).hover();
  await expect(tip).toBeVisible();
  await expect(tip).toHaveAttribute("data-side", "left");
  const flipBox = await tip.boundingBox();
  expect(flipBox.x).toBeGreaterThanOrEqual(0);
  expect(flipBox.x + flipBox.width).toBeLessThanOrEqual(vp.width);
  await page.keyboard.press("Escape");
  await expect(ctxMenu).toHaveCount(0);
  // The glossary: pages with number keys, one fixed height; the bar button opens the overview.
  await page.getByRole("button", { name: "ⓘ Columns (i)" }).click();
  await expect(dialog()).toContainText("Clusters: columns and terms");
  const tab = (name) => dialog().locator(".role-tabs button", { hasText: name });
  const body = dialog().locator(".gl-body");
  await expect(tab("Overview")).toHaveAttribute("aria-pressed", "true");
  const height = (await body.boundingBox()).height;
  const pages = [
    ["1", "Overview", []],
    ["2", "Connection", ["MODE", "STATUS", "LATENCY", "LAST ERROR", "AUTH", "SERVER"]],
    ["3", "Capacity", ["VERSION", "NODES", "CPU, MEM"]],
    ["4", "Access", ["ACCESS", "RBAC", "ALERTS", "MARK", "ID", "NAME", "UPDATED"]],
    ["5", "Terms", []],
  ];
  for (const [key, name, cols] of pages) {
    await page.keyboard.press(key);
    await expect(tab(name)).toHaveAttribute("aria-pressed", "true");
    if (cols.length) expect(await body.locator(".gl-name").allInnerTexts()).toEqual(cols);
    expect((await body.boundingBox()).height).toBe(height);
    await themeShots(page, `clusters-glossary-${key}-${name.toLowerCase()}`);
  }
  await expect(body.locator(".gl-terms dt", { hasText: "Save anyway" })).toBeVisible();
  // The values are chips in the table's colours: RBAC out of date is a warning.
  await page.keyboard.press("4");
  await expect(body.locator('.gl-col[aria-label="RBAC"] .gl-chip.gl-warn')).toHaveText("out of date");
  // / filters across the pages; Esc drops the filter, then closes.
  await page.keyboard.press("/");
  await page.keyboard.type("kubectl");
  await expect(body.locator(".gl-name")).toHaveText(["RBAC"]);
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(1);
  await expect(tab("Access")).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  // The key i with the mouse over a column opens that column's page; a click outside closes it.
  await page.locator('[role="columnheader"]', { hasText: /^LATENCY/ }).hover();
  await page.keyboard.press("i");
  await expect(dialog()).toContainText("Clusters: columns and terms");
  await expect(tab("Connection")).toHaveAttribute("aria-pressed", "true");
  await page.mouse.click(5, 5);
  await expect(dialog()).toHaveCount(0);
  // Edit opens the primary's General tab directly: the kubeconfig path k9w runs with (nothing is saved here).
  await primaryRow.getByRole("button", { name: "edit", exact: true }).click();
  await expect(dialog()).toContainText("Edit cluster default (primary)");
  expect((await page.locator("#pc-kubeconfig").inputValue()).length).toBeGreaterThan(0);
  await expect(page.locator("#pc-context")).toBeVisible();
  for (const theme of ["k9s", "solarized-light"]) {
    await page.evaluate((t) => (document.documentElement.dataset.theme = t), theme);
    await page.screenshot({ path: process.env.E2E_SHOTS ? process.env.E2E_SHOTS + "/clusters-primary-edit-" + theme + ".png" : "/tmp/clusters-primary-edit-" + theme + ".png" });
  }
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  // Test on the primary answers with the same connection test as the other clusters.
  await page.keyboard.press("t");
  await expect(flash()).toContainText("default: ok", { timeout: 15_000 });
  for (const theme of ["k9s", "solarized-light"]) {
    await page.evaluate((t) => (document.documentElement.dataset.theme = t), theme);
    await page.screenshot({ path: process.env.E2E_SHOTS ? process.env.E2E_SHOTS + "/clusters-add-button-" + theme + ".png" : "/tmp/clusters-add-button-" + theme + ".png" });
  }
  // The Server section no longer lists the connection settings: they are edited here.
  await page.locator("#side-server").click();
  await expect(page.locator("#set-row-listen")).toBeVisible();
  await expect(page.locator("#set-row-kubeconfig")).toHaveCount(0);
  await expect(page.locator("#set-row-context")).toHaveCount(0);
  await page.locator("#side-clusters").click();
  await loaded(page, 1);
  await rows(page).first().click();

  // RBAC YAML: the key opens the Edit modal on the RBAC YAML tab; it can be copied and scrolled by keyboard.
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.keyboard.press("y");
  await expect(dialog()).toContainText("Edit cluster default");
  await expect(dialog().getByRole("tab", { name: /Access/ })).toHaveAttribute("aria-selected", "true");
  await expect(dialog().locator(".rbac-yaml")).toContainText("kind: ClusterRole", { timeout: 10_000 });
  await expect(dialog().locator(".rbac-yaml")).toContainText("impersonate");
  await checkRbacDialog(dialog(), { tabbed: true });
  // Keyboard scroll inside the YAML box (G/g/j) and no overflow at 1280x720 either.
  await page.keyboard.press("G");
  expect(await dialog().locator(".rbac-yaml").evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  await page.keyboard.press("g");
  expect(await dialog().locator(".rbac-yaml").evaluate((el) => el.scrollTop)).toBe(0);
  await page.keyboard.press("j");
  expect(await dialog().locator(".rbac-yaml").evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  await page.setViewportSize({ width: 1280, height: 720 });
  await checkRbacDialog(dialog(), { tabbed: true });
  await page.setViewportSize({ width: 1400, height: 820 });
  await dialog().getByRole("button", { name: "<Copy>" }).click();
  await expect(flash()).toContainText("copied the RBAC manifest");
  expect(await page.evaluate(() => navigator.clipboard.readText())).toContain("kind: ClusterRole");
  await page.screenshot({ path: "/tmp/clusters-rbac.png" });
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);

  // Add: a server in the cloud metadata range is refused before anything is dialled.
  await page.keyboard.press("a");
  await page.fill("#cl-id", "ssrf");
  await dialog().getByText("token", { exact: true }).click();
  await page.fill("#cl-server", "https://169.254.169.254");
  await page.fill("#cl-token", "x");
  await dialog().getByRole("button", { name: "<Test>" }).click();
  await expect(dialog()).toContainText(/SSRF protection/, { timeout: 15_000 });
  await dialog().getByRole("button", { name: "<RBAC YAML>" }).click(); // the manifest opens over the form
  await expect(dialog().last().locator(".rbac-yaml")).toContainText("kind: ClusterRole", { timeout: 10_000 });
  await checkRbacDialog(dialog().last());
  await dialog().last().getByRole("button", { name: "<Close>" }).click();
  // The form has typed input: Esc asks before throwing it away, over the form; "Keep editing" gives the focus back to it.
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(2);
  await expect(dialog().last()).toContainText("Discard the changes?");
  await page.keyboard.press("Escape"); // Esc in the question keeps editing
  await expect(dialog()).toHaveCount(1);
  await expect(dialog()).toContainText("Add cluster");
  await expect(dialog().locator("input:focus, textarea:focus, button:focus")).toHaveCount(1);
  await expect(page.locator("#cl-id")).toHaveValue("ssrf");
  await dialog().getByRole("button", { name: "<Cancel>" }).click(); // the button asks as well
  await expect(dialog().last()).toContainText("Discard the changes?");
  await page.keyboard.press("ArrowRight"); // the arrow keys move between the question's buttons
  await expect(dialog().last().getByRole("button", { name: "<Discard>" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(dialog()).toHaveCount(0);

  // A form nothing was typed in closes at once.
  await page.keyboard.press("a");
  await expect(dialog()).toContainText("Add cluster");
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);

  // Add: the cluster k9w itself uses, under another id, is refused (its namespaces would lose their protection).
  await page.keyboard.press("a");
  await page.fill("#cl-id", "alias");
  await page.fill("#cl-kc", primaryKubeconfig);
  await dialog().getByRole("button", { name: "<Add>" }).click();
  // The refusal shows in the dialog, not in a flash: wait for that (a flash seen here would be a stale one).
  await stepUpIfAsked(dialog().getByText(/already the primary cluster/));
  await expect(dialog()).toContainText(/already the primary cluster/, { timeout: 15_000 });
  await page.keyboard.press("Escape"); // typed input: asks first
  await expect(dialog().last()).toContainText("Discard the changes?");
  await dialog().last().getByRole("button", { name: "<Discard>" }).click();
  await expect(dialog()).toHaveCount(0);
  await expect(row(page, "alias")).toHaveCount(0);
  if (!second) {
    test.info().annotations.push({ type: "skipped-rest", description: "E2E_SECOND_KUBECONFIG is not set" });
    await signOut();
    return;
  }

  // Add: the kubeconfig is pasted, its context offered from the paste, the connection tested; who may use the cluster is set afterwards.
  await page.keyboard.press("a");
  await expect(dialog()).toContainText("Add cluster");
  await page.fill("#cl-id", "Bad_Id");
  await dialog().getByRole("button", { name: "<Add>" }).click();
  await expect(dialog().locator("#cl-err-id")).toBeVisible();
  await page.fill("#cl-id", id);
  await page.fill("#cl-name", "Same kind");
  await page.fill("#cl-kc", kubeconfig);
  await expect(page.locator("#cl-ctx")).toHaveAttribute("data-value", ctxName);
  // Its list, drawn by the app: one context, the current one; Esc closes the list, not the dialog.
  await expectOptions(page.locator("#cl-ctx"), [`${ctxName} (current)`]);
  await expect(dialog()).toContainText("Add cluster");
  await expect(dialog()).toContainText("set who may use it with the access action (x) after adding it");
  await page.screenshot({ path: "/tmp/clusters-dialog.png" });
  await dialog().getByRole("button", { name: "<Test>" }).click();
  await expect(dialog().locator(".cl-test")).toContainText("ok");
  await expect(dialog().locator(".cl-test")).toContainText("canImpersonate yes");
  await expect(dialog().locator(".cl-test")).toContainText(/v\d+\.\d+/);
  // Save: the step-up if asked, then the row.
  await dialog().getByRole("button", { name: "<Add>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`cluster ${id} added`);
  await expect(dialog()).toHaveCount(0);
  await expect(row(page, id)).toHaveCount(1);
  await expect(row(page, id)).toContainText("Same kind");
  await page.keyboard.press("w"); // wide: AUTH, ACCESS and UPDATED
  expect((await headers(page)).join(" ").replace(/\s+/g, " ")).toMatch(/SERVER.*AUTH.*STATUS.*ACCESS.*RBAC.*UPDATED.*LAST ERROR/);
  await expect(row(page, id)).toContainText("kubeconfig (cert)");
  await expect(row(page, id)).toContainText("admins only");
  await page.keyboard.press("w");
  await expect(row(page, id)).toContainText("https://127.0.0.1");
  await row(page, id).click();
  await page.keyboard.press("r"); // read the clusters again
  await expect(row(page, id)).toContainText("ok", { timeout: 20_000 });
  // The monitor's snapshot: the kind cluster has one node, ready.
  await expect(row(page, id).getByRole("gridcell", { name: "1/1", exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(row(page, id).getByRole("gridcell", { name: /^\d+ms$/ })).toBeVisible();
  await page.screenshot({ path: "/tmp/clusters-admin.png" });
  await page.screenshot({ path: "/tmp/clusters-monitor.png" });

  // Access: k9w:viewer as a viewer on all namespaces (row 2: row 1 is the implicit k9w:super-admin row); the row says so, and the manifest is out of date.
  await page.keyboard.press("x");
  await expect(dialog()).toContainText(`Edit cluster ${id}`);
  await expect(dialog().getByRole("tab", { name: /Access/ })).toHaveAttribute("aria-selected", "true");
  await dialog().getByRole("button", { name: "<Add entry>" }).click();
  await choose(page.getByRole("combobox", { name: "row 2 subject" }), "group");
  await page.fill('[aria-label="row 2 name"]', "k9w:viewer");
  await dialog().getByLabel("row 2 scope: no namespace").click();
  await expect(dialog().getByLabel("row 2 scope: all namespaces")).toBeVisible();
  // The longest role, "k9w cluster admin", shows whole in its column, at 1920×1080 and 1366×768.
  const role2 = page.getByRole("combobox", { name: "row 2 role" });
  const size = page.viewportSize();
  await choose(role2, "cluster-admin");
  for (const [width, height] of [[1920, 1080], [1366, 768]]) {
    await page.setViewportSize({ width, height });
    await expect(role2).toHaveText(/k9w cluster admin/);
    const fit = await role2.locator(".k-sel-text").evaluate((el) => el.scrollWidth <= el.clientWidth);
    expect(fit, `role cut at ${width}x${height}`).toBe(true);
    await xshot(page, `access-role-${width}`);
  }
  await page.setViewportSize(size);
  // Back to viewer: the row stays on all namespaces (a cluster admin row cleared none).
  await choose(role2, "viewer");
  await expect(dialog().getByLabel("row 2 scope: all namespaces")).toBeVisible();
  await dialog().getByRole("button", { name: "<s> Save" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`access to ${id} saved`);
  // Members of k9w:viewer that have not enrolled gained a cluster: a new link each, shown once, before the manifest tab.
  for (let i = 0; i < 10; i++) {
    await expect(dialog().last()).toContainText(/RBAC manifest is out of date|New password link for/);
    if (!/New password link for/.test(await dialog().last().innerText())) break;
    await dialog().last().getByRole("button", { name: "<Done>" }).click();
  }
  await expect(dialog()).toContainText("RBAC manifest is out of date"); // switches to the RBAC YAML tab
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  await page.keyboard.press("w"); // ACCESS is a wide column
  await expect(row(page, id)).toContainText("2 entries"); // with the implicit k9w:super-admin row
  await page.keyboard.press("w");
  await expect(row(page, id)).toContainText("out of date");

  // Test again from the table (the key), and an edit leaves the credentials empty.
  // The test, the add and the alias above spent the 5 connection attempts a minute of an administrator: wait if needed.
  await expect(async () => {
    await page.keyboard.press("t");
    await expect(flash()).toContainText(`${id}: ok`, { timeout: 5_000 });
  }).toPass({ timeout: 90_000, intervals: [15_000] });
  await page.keyboard.press("e");
  await expect(dialog()).toContainText(`Edit cluster ${id}`);
  await expect(page.locator("#cl-id")).toBeDisabled();
  await expect(dialog().locator(".sec-masked")).toContainText("••••••••••••");
  await dialog().getByRole("button", { name: "edit kubeconfig" }).click();
  await expect(page.locator("#cl-kc")).toHaveValue("");
  await expect(page.locator("#cl-kc")).toHaveAttribute("placeholder", /unchanged, leave empty to keep/);
  await page.fill("#cl-name", "Same kind (edited)");
  await dialog().getByRole("button", { name: "<s> Save" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`cluster ${id} saved`);
  await expect(row(page, id)).toContainText("Same kind (edited)");

  // :ctx <id>: the address, the header, the socket and the overview are those of the new cluster.
  const before = sockets.length;
  await command(page, `ctx ${id}`);
  await expect(page).toHaveURL(`${BASE}/c/${id}/ns/_/overview`);
  await expect(page.locator("dl.info")).toContainText("Same kind (edited)");
  await expect.poll(() => sockets.length).toBeGreaterThan(before);
  expect(sockets[sockets.length - 1]).toMatch(new RegExp(`/ws\\?cluster=${id}$`));
  await expect(page.locator(".ov-kpis")).toBeVisible({ timeout: 20_000 });
  await command(page, `pods ${NS}`);
  await expect(page).toHaveURL(`${BASE}/c/${id}/ns/${NS}/pods`);
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await loaded(page);
  expect(await names(page)).toContain("multi");
  // Navigation keeps the cluster: a describe view and Esc, and the console.
  await selectRow(page, "multi");
  await page.keyboard.press("d");
  await expect(page).toHaveURL(`${BASE}/c/${id}/ns/${NS}/pods/multi/describe`);
  await expect(page.locator(".text-view")).toContainText("multi");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(atList(`${BASE}/c/${id}/ns/${NS}/pods`));
  await page.reload();
  await expect(page).toHaveURL(atList(`${BASE}/c/${id}/ns/${NS}/pods`));
  await loaded(page);
  expect(await names(page)).toContain("multi");

  // The picker, with the mouse: both clusters with their status and version; a click on a row switches back.
  await command(page, "ctx");
  const picker = page.getByRole("dialog", { name: "Clusters" });
  await expect(picker).toBeVisible();
  await expect(picker.locator(".cp-row[role=option]")).toHaveCount(2);
  await expect(picker.locator(`#cluster-opt-${id}`)).toContainText("ok");
  await expect(picker.locator("#cluster-opt-default")).toContainText(/v\d+\.\d+/);
  await expect(picker.locator(`#cluster-opt-${id}`)).toHaveAttribute("aria-selected", "true"); // the one in use
  await page.screenshot({ path: "/tmp/clusters-picker.png" });
  await picker.locator("#cluster-opt-default").click();
  await expect(page).toHaveURL(`${BASE}/ns/_/overview`);
  await expect(picker).toHaveCount(0);
  await expect(page.locator("dl.info")).not.toContainText("Same kind");
  // The keyboard: j/k and /, Enter. The switch reloads the view, and a ":" pressed while it does is
  // lost: press it again until the prompt opens.
  await expect(async () => {
    await page.keyboard.press(":");
    await expect(page.locator(".prompt input")).toBeFocused({ timeout: 2_000 });
  }).toPass({ timeout: 20_000 });
  await page.keyboard.type("ctx");
  await page.keyboard.press("Enter");
  await expect(picker).toBeVisible();
  await page.keyboard.press("/");
  await page.keyboard.type("same");
  await expect(picker.locator(".cp-row[role=option]")).toHaveCount(1);
  await page.keyboard.press("Enter"); // Enter in the filter switches to the highlighted row
  await expect(page).toHaveURL(`${BASE}/c/${id}/ns/_/overview`);
  await expect(title(page)).toContainText("Overview"); // the switch reloads the view: a key pressed meanwhile is lost
  await command(page, "ctx default");
  await expect(page).toHaveURL(`${BASE}/ns/_/overview`);
  // The switch reloads the view again: retry the ":" as above.
  await expect(async () => {
    await page.keyboard.press(":");
    await expect(page.locator(".prompt input")).toBeFocused({ timeout: 2_000 });
  }).toPass({ timeout: 20_000 });
  await page.keyboard.type("ctx nope");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText('unknown cluster "nope"');

  // Delete: the id is typed; the console keeps the cluster of the URL.
  await command(page, "admin clusters");
  await expect(page).toHaveURL(/\/ns\/_\/admin\/clusters$/);
  await loaded(page, 2);
  await row(page, id).click();
  await page.keyboard.press("Control+d");
  await expect(dialog()).toContainText("Delete cluster");
  await expect(dialog().getByRole("button", { name: "<Delete>" })).toBeDisabled();
  await page.fill("#confirm-name", id);
  await dialog().getByRole("button", { name: "<Delete>" }).click();
  await stepUpIfAsked(flash());
  await expect(flash()).toContainText(`cluster ${id} deleted`);
  await expect(row(page, id)).toHaveCount(0);

  // A deep link to the deleted cluster says so, and the button leads back to the default one.
  await page.goto(`${BASE}/c/${id}/ns/default/pods`);
  await expect(page.locator(".cluster-missing")).toContainText(`Unknown cluster "${id}"`);
  await shot(page, "cluster-missing");
  await page.getByRole("button", { name: "<Back to the default cluster>" }).click();
  await expect(page).toHaveURL(`${BASE}/ns/_/overview`);
  await expect(title(page)).toContainText("Overview");
  // The next test signs in again and expects the fixtures' namespace.
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);

  // No credential came out of the API.
  if (keyData) expect(w.received.some((t) => t.includes(keyData)), "the client key in an answer").toBe(false);
  expect(w.received.some((t) => t.includes("BEGIN"))).toBe(false);
  await signOut();
});

test("admin: a cluster's label and colour show in the header, in :ctx and in :about, and the add form sets them", async () => {
  test.setTimeout(240_000);
  const flash = () => page.locator(".flash").first();
  const dialog = () => page.getByRole("dialog");
  const picker = page.getByRole("dialog", { name: "Clusters" });
  const mark = page.locator("dl.info .cl-mark");
  const id = "e2e-look";

  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await loaded(page);
  await expect(mark).toHaveCount(0);

  /** The mark of the primary cluster, set from its row (m -> Label & colour tab). */
  async function markPrimary(label, color) {
    await command(page, "admin clusters");
    await expect(title(page)).toContainText("Clusters");
    await loaded(page, 1);
    await rows(page).first().click();
    await page.keyboard.press("m");
    await expect(dialog()).toContainText("Edit cluster default");
    await expect(dialog().getByRole("tab", { name: /General/ })).toHaveAttribute("aria-selected", "true");
    await page.fill("#lk-label", label);
    await choose(page.locator("#lk-color"), color);
    await dialog().getByRole("button", { name: "<s> Save" }).click();
    await stepUpIfAsked(flash().filter({ hasText: "header label of default saved" }));
    await expect(flash()).toContainText("header label of default saved");
    await expect(dialog()).toHaveCount(0);
  }
  await markPrimary("PROD", "red");
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(mark).toHaveText("PROD");
  await expect(page.locator("header.header")).toHaveClass(/look-red/);
  await command(page, "ctx");
  await expect(picker.locator("#cluster-opt-default .cl-mark")).toHaveText("PROD");
  await expect(picker.locator("#cluster-opt-default .cl-mark")).toHaveClass(/look-red/);
  await page.keyboard.press("Escape");
  await expect(picker).toHaveCount(0);
  await command(page, "about");
  await expect(dialog().locator(".about-rows .cl-mark")).toHaveText("PROD");
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  // The overview's cluster block shows it too.
  await command(page, "overview");
  const ovMark = page.locator('.ov-block[data-block="cluster"] .ov-title .cl-mark');
  await expect(ovMark).toHaveText("PROD");
  await expect(ovMark).toHaveClass(/look-red/);
  await uiShot(page, "overview-card-mark");
  // And the MARK column of Admin > Clusters, in its colour, and the row's edit modal.
  await command(page, "admin clusters");
  await loaded(page, 1);
  const markCell = rows(page).first().locator(".td.cl-markc");
  await expect(markCell).toHaveText("PROD");
  await expect(markCell).toHaveClass(/look-red/);
  await rows(page).first().getByRole("button", { name: "edit", exact: true }).click();
  // General opens on its first section; the preview is under Label & colour.
  await page.locator(".dialog-cluster-edit").getByRole("option", { name: "Label & colour" }).click();
  await expect(page.locator(".dialog-cluster-edit .ce-preview .cl-mark")).toHaveText("PROD");
  await uiShot(page, "clusters-edit-modal");
  await page.keyboard.press("Escape");
  await expect(page.locator(".dialog-cluster-edit")).toHaveCount(0);
  // Every role that sees the cluster gets the mark: a viewer's /api/clusters, header and overview.
  await signOut();
  await signIn(viewer);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(viewer.secret));
  await expect(page.locator(".auth-title")).toHaveCount(0);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  const seen = (await api(page, "GET", "/api/clusters")).body.clusters.find((c) => c.id === "default");
  expect(seen).toMatchObject({ label: "PROD", color: "red" });
  await expect(mark).toHaveText("PROD");
  await command(page, "overview");
  await expect(page.locator(".ov-block").first()).toBeVisible();
  if (await page.locator('.ov-block[data-block="cluster"]').count()) await expect(ovMark).toHaveText("PROD");
  await signOut();
  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await expect(page.locator(".auth-title")).toHaveCount(0);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);

  // The add form takes them too: an unreachable server is refused without Save anyway, then fixed and added.
  const stub = await startStubCluster("e2e-stub-look");
  try {
    await command(page, "admin clusters");
    await loaded(page, 1);
    await page.keyboard.press("a");
    await expect(dialog()).toContainText("Add cluster");
    await page.fill("#cl-id", id);
    await page.fill("#cl-look-label", "STAGE");
    await choose(page.locator("#cl-look-color"), "yellow");
    await dialog().getByText("token", { exact: true }).click();
    await page.fill("#cl-server", "https://10.255.255.1:6443");
    await page.fill("#cl-token", "x");
    await dialog().getByRole("button", { name: "<Add>" }).click();
    const unreachHint = dialog().getByText("The cluster did not answer with these credentials.");
    await stepUpIfAsked(unreachHint);
    await expect(unreachHint).toBeVisible({ timeout: 30_000 });
    await expect(dialog().getByRole("button", { name: "<Save anyway>" })).toHaveCount(0);
    await page.fill("#cl-server", stub.url);
    await dialog().getByRole("checkbox", { name: /insecure/ }).check();
    await dialog().getByRole("button", { name: "<Add>" }).click();
    await stepUpIfAsked(flash().filter({ hasText: `cluster ${id} added` }));
    await expect(flash()).toContainText(`cluster ${id} added`);
    await row(page, id).click();
    await page.keyboard.press("m");
    await expect(page.locator("#lk-label")).toHaveValue("STAGE");
    await expect(page.locator("#lk-color")).toHaveAttribute("data-value", "yellow");
    await page.keyboard.press("Escape");
    await expect(dialog()).toHaveCount(0);
    await command(page, "ctx");
    await expect(picker.locator(`#cluster-opt-${id} .cl-mark`)).toHaveText("STAGE");
    await expect(picker.locator(`#cluster-opt-${id} .cl-mark`)).toHaveClass(/look-yellow/);
    await page.screenshot({ path: "/tmp/clusters-look.png" });
    await page.keyboard.press("Escape");
    await expect(picker).toHaveCount(0);

    // Leave things as they were.
    await row(page, id).click();
    await page.keyboard.press("Control+d");
    await page.fill("#confirm-name", id);
    await dialog().getByRole("button", { name: "<Delete>" }).click();
    await stepUpIfAsked(flash().filter({ hasText: `cluster ${id} deleted` }));
    await expect(row(page, id)).toHaveCount(0);
    await markPrimary("", "");
    await page.goto(`${BASE}/ns/${NS}/pods`);
    await loaded(page);
    await expect(mark).toHaveCount(0);
    await signOut();
  } finally {
    await stub.close();
  }
});

// A kubeconfig that may not impersonate (a ServiceAccount of the second cluster with edit in the test
// namespace, view in a namespace of its own, the namespace list, nothing else) is served with a shared
// identity: the list and the test say so, the access dialog greys out the roles the kubeconfig cannot
// back, the server refuses a row above it, and a viewer there reads a config map but no Secret.
test("admin: a kubeconfig that cannot impersonate gets a shared identity, capped by what it may do", async () => {
  const second = process.env.E2E_SECOND_KUBECONFIG;
  test.skip(!second, "E2E_SECOND_KUBECONFIG is not set");
  test.setTimeout(300_000);
  const dialog = () => page.getByRole("dialog");
  const id = "e2e-shared";
  const ro = "k9w-e2e-ro";
  const sa = "k9w-e2e-lowpriv";
  const q = (path) => `${path}${path.includes("?") ? "&" : "?"}cluster=${id}`;
  const k2 = (args, input) => execFileSync("kubectl", args, { input, encoding: "utf8", stdio: ["pipe", "pipe", "pipe"], env: { ...process.env, KUBECONFIG: second } });
  const binding = (kind, name, ns, role) => `apiVersion: rbac.authorization.k8s.io/v1
kind: ${kind}
metadata: {name: ${name}${ns ? `, namespace: ${ns}` : ""}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: ${role}}
subjects: [{kind: ServiceAccount, name: ${sa}, namespace: ${NS}}]`;
  const objects = [
    `apiVersion: v1\nkind: Namespace\nmetadata: {name: ${ro}}`,
    `apiVersion: v1\nkind: ServiceAccount\nmetadata: {name: ${sa}, namespace: ${NS}}`,
    `apiVersion: v1\nkind: ConfigMap\nmetadata: {name: e2e-ro-cm, namespace: ${ro}}\ndata: {a: b}`,
    `apiVersion: v1\nkind: Secret\nmetadata: {name: e2e-ro-secret, namespace: ${ro}}\nstringData: {a: b}`,
    `apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: ${sa}-ns}\nrules: [{apiGroups: [""], resources: [namespaces], verbs: [get, list, watch]}]`,
    binding("RoleBinding", `${sa}-edit`, NS, "edit"),
    binding("RoleBinding", `${sa}-view`, ro, "view"),
    binding("ClusterRoleBinding", `${sa}-ns`, "", `${sa}-ns`),
  ].join("\n---\n");
  const totp = async (u) => {
    await page.goto("about:blank");
    await page.context().clearCookies();
    await page.goto(`${BASE}/ns/_/admin/clusters`);
    await signIn(u);
    await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
    await page.fill("#totp-code", await nextTotp(u.secret));
    await expect(page.locator(".auth-title")).toHaveCount(0);
  };
  // Tests, adds and updates share 5 a minute per administrator: wait out a 429.
  const call = async (method, path, body) => {
    for (;;) {
      const r = await api(page, method, path, body);
      if (r.status !== 429) return r;
      const wait = Number(/in (\d+) s/.exec(r.body.error.message)?.[1] ?? 30);
      await page.waitForTimeout((wait + 1) * 1000);
    }
  };
  let added = false;
  try {
    k2(["apply", "-f", "-"], objects);
    const jp = (p) => k2(["config", "view", "--raw", "--minify", "-o", `jsonpath={${p}}`]);
    const token = k2(["-n", NS, "create", "token", sa, "--duration=1h"]).trim();
    const kubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: lab
  cluster:
    server: ${jp(".clusters[0].cluster.server")}
    certificate-authority-data: ${jp(".clusters[0].cluster.certificate-authority-data")}
contexts:
- name: lowpriv
  context: {cluster: lab, user: lowpriv, namespace: ${NS}}
current-context: lowpriv
users:
- name: lowpriv
  user: {token: ${token}}
`;
    await totp(admin);

    // The test, before anything is saved, tells the mode and the ceiling.
    const t = await call("POST", "/api/admin/clusters/test", { id, kubeconfig });
    expect(t.status, JSON.stringify(t.body)).toBe(200);
    expect(t.body).toMatchObject({ ok: true, canImpersonate: false, mode: "shared" });
    expect(t.body.warnings.join(" ")).toContain("Kubernetes audit log shows only the kubeconfig's name");
    expect(t.body.warnings.join(" ")).not.toMatch(/may not impersonate/);

    const add = await call("POST", "/api/admin/clusters", { id, displayName: "Low privilege", kubeconfig });
    expect(add.status, JSON.stringify(add.body)).toBe(201);
    added = true;
    const info = () => api(page, "GET", "/api/admin/clusters").then((r) => r.body.clusters.find((c) => c.id === id));
    const c = await info();
    expect(c.mode).toBe("shared");
    expect(c.rbacStale).toBe(false);
    expect(c.ceiling).toMatchObject({ known: true, identity: `system:serviceaccount:${NS}:${sa}`, wide: "none", listed: true });
    const max = Object.fromEntries(c.ceiling.namespaces.map((n) => [n.name, n.max]));
    expect(max).toEqual({ [NS]: "editor", [ro]: "viewer" });
    expect(c.ceiling.hidden).toBeGreaterThan(0); // kube-system and the others: not offered
    // The implicit super-admin row (admin on all namespaces) is above it: kept, marked.
    expect(c.access[0]).toMatchObject({ name: "k9w:super-admin", role: "admin", namespaces: [] });
    expect(c.accessExceeds[0]).toContain("all namespaces");

    // A row above the ceiling is refused, whoever asks; one within it is saved.
    for (const extra of [
      { subject: "user", name: viewer.name, role: "editor", namespaces: [ro] },
      { subject: "user", name: viewer.name, role: "admin", namespaces: [NS] },
      { subject: "user", name: viewer.name, role: "viewer", namespaces: [] },
      { subject: "user", name: viewer.name, role: "viewer", namespaces: ["kube-system"] },
    ]) {
      const r = await call("PUT", `/api/admin/clusters/${id}`, { access: [...c.access, extra] });
      expect(r.status, JSON.stringify(extra)).toBe(400);
      expect(r.body.error.code).toBe("access_above_ceiling");
    }
    const ok = await call("PUT", `/api/admin/clusters/${id}`, { access: [...c.access, { subject: "user", name: viewer.name, role: "viewer", namespaces: [ro] }] });
    expect(ok.status, JSON.stringify(ok.body)).toBe(200);

    // The list: MODE says shared identity (a wide column), with the audit warning.
    await command(page, "admin clusters");
    await expect(title(page)).toContainText("Clusters");
    await loaded(page, 1);
    await page.keyboard.press("r"); // the page opened on Clusters before the add: read again
    await expect(row(page, id)).toBeVisible();
    await page.keyboard.press("w");
    await expect(row(page, id)).toContainText("shared identity");
    await expect(rows(page).first()).toContainText("impersonation");
    // The notice is one short line that leads with the clusters; a click on a chip moves the cursor there.
    const sharedNote = page.getByRole("status", { name: "Shared identity" });
    await expect(sharedNote).toContainText("shared identity — Kubernetes audits them as the kubeconfig, not per user");
    await expect(sharedNote.locator(".cl-chip", { hasText: id })).toBeVisible();
    await expect(sharedNote.getByRole("button", { name: "(i) more" })).toBeVisible();
    await rows(page).first().click();
    await sharedNote.locator(".cl-chip", { hasText: id }).click();
    await expect(row(page, id)).toHaveAttribute("aria-selected", "true");
    await uiShot(page, "clusters-notices");
    await sharedNote.getByRole("button", { name: "(i) more" }).click();
    await expect(dialog()).toContainText("Clusters: columns and terms");
    await uiShot(page, "clusters-glossary");
    await page.keyboard.press("Escape");
    await expect(dialog()).toHaveCount(0);
    await row(page, id).click();
    for (const theme of ["k9s", "k9w-light"]) {
      await page.evaluate((th) => (document.documentElement.dataset.theme = th), theme);
      await page.screenshot({ path: `${process.env.E2E_SHOTS || "/tmp"}/clusters-shared-identity-${theme}.png` });
    }

    // The access dialog: the roles the kubeconfig cannot back in the row's namespace are greyed out, with the reason.
    await page.keyboard.press("x");
    await expect(dialog()).toContainText("Shared identity");
    await expect(dialog()).toContainText("Exceeds the kubeconfig's rights");
    await dialog().getByRole("button", { name: "edit row 2", exact: true }).click();
    await dialog().getByRole("combobox", { name: "row 2 role" }).click();
    const off = page.locator('[aria-disabled="true"]');
    await expect(off.filter({ hasText: "editor" }).first()).toBeVisible();
    await expect(off.filter({ hasText: `the kubeconfig can only read in ${ro}` }).first()).toBeVisible();
    for (const theme of ["k9s", "k9w-light"]) {
      await page.evaluate((th) => (document.documentElement.dataset.theme = th), theme);
      await page.screenshot({ path: `${process.env.E2E_SHOTS || "/tmp"}/access-shared-ceiling-${theme}.png` });
    }
    // A greyed role cannot be picked: the row keeps viewer.
    await off.filter({ hasText: "editor" }).first().click({ force: true });
    await page.keyboard.press("Escape");
    await expect(dialog().getByRole("combobox", { name: "row 2 role" })).toContainText("viewer");
    await page.keyboard.press("Escape");
    await expect(dialog()).toHaveCount(0);

    // RBAC YAML for a shared-identity cluster: warning banner + long comments wrap without overflow.
    await row(page, id).click();
    await page.keyboard.press("y");
    await expect(dialog()).toContainText(`Edit cluster ${id}`);
    await expect(dialog().getByRole("tab", { name: /Access/ })).toHaveAttribute("aria-selected", "true");
    await expect(dialog().locator(".rbac-yaml")).toContainText("SHARED-IDENTITY", { timeout: 10_000 });
    await page.setViewportSize({ width: 1280, height: 720 });
    await checkRbacDialog(dialog(), { shared: true, tabbed: true });
    await page.setViewportSize({ width: 1400, height: 820 });
    await page.keyboard.press("Escape");
    await expect(dialog()).toHaveCount(0);
    await signOut();

    // The viewer, on that cluster: its namespace only, a config map yes, a Secret no; k9w refuses it.
    await totp(viewer);
    const ns = await api(page, "GET", q("/api/namespaces"));
    expect(ns.body.namespaces).toEqual([ro]);
    const clusters = (await api(page, "GET", "/api/clusters")).body.clusters;
    expect(clusters.find((x) => x.id === id)).toMatchObject({ sharedIdentity: true, role: "viewer" });
    expect((await api(page, "GET", q(`/api/object/_/v1/configmaps/${ro}/e2e-ro-cm`))).status).toBe(200);
    const sec = await api(page, "GET", q(`/api/object/_/v1/secrets/${ro}/e2e-ro-secret`));
    expect(sec.status).toBe(403);
    expect((await api(page, "GET", q(`/api/object/_/v1/configmaps/${NS}/e2e-ro-cm`))).status).toBe(403);
    const cani = await api(page, "GET", q(`/api/cani?namespace=${ro}`));
    expect(cani.status).toBe(200);
    expect(JSON.stringify(cani.body.resourceRules)).not.toContain("secrets");
    await signOut();
  } finally {
    if (added) {
      await totp(admin);
      expect((await api(page, "DELETE", `/api/admin/clusters/${id}`)).status).toBe(204);
      await signOut();
    }
    try {
      k2(["delete", "--ignore-not-found", "-f", "-"], objects);
    } catch {
      // best effort
    }
  }
});

test("admin: per-cluster alert channels overview and settings dialog from Clusters (n) and Alerts (Enter)", async () => {
  test.setTimeout(240_000);
  const flash = () => page.locator(".flash").first();
  const dialog = () => page.getByRole("dialog");
  const al2 = "e2e-al2";
  const fakeToken = "987654321:E2E_FAKE_ALERTS_TOKEN_DO_NOT_LEAK_7x";
  const shotsDir = process.env.E2E_ALERTS_SHOTS;
  const stub = await startStubCluster("e2e-stub-alerts");
  let added = false;

  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await loaded(page);

  try {
    // Add a second cluster so we configure two clusters independently.
    await command(page, "admin clusters");
    await loaded(page, 1);
    await page.keyboard.press("a");
    await expect(dialog()).toContainText("Add cluster");
    await page.fill("#cl-id", al2);
    await page.fill("#cl-name", "Alerts Stage");
    await dialog().getByText("token", { exact: true }).click();
    await page.fill("#cl-server", stub.url);
    await page.fill("#cl-token", "x");
    await dialog().getByRole("checkbox", { name: /insecure/ }).check();
    await dialog().getByRole("button", { name: "<Add>" }).click();
    // The tests before this one may have used up the cluster changes of this minute (5).
    const limited = dialog().getByText(/try again in \d+ s/);
    await stepUpIfAsked(flash().filter({ hasText: `cluster ${al2} added` }).or(limited));
    if (await limited.isVisible().catch(() => false)) {
      await page.waitForTimeout(1000 * (Number(/in (\d+) s/.exec(await limited.textContent())[1]) + 1));
      await dialog().getByRole("button", { name: "<Add>" }).click();
      await stepUpIfAsked(flash().filter({ hasText: `cluster ${al2} added` }));
    }
    await expect(flash()).toContainText(`cluster ${al2} added`);
    added = true;

    // 1) Open second cluster's Alerts dialog from Admin > Clusters with key 'n'.
    // Verify Alerts is NOT added as a separate row-menu item (opens via shortcut key 'n').
    await row(page, al2).click();
    const al2Box = await row(page, al2).boundingBox();
    await page.mouse.click(al2Box.x + 120, al2Box.y + al2Box.height / 2, { button: "right" });
    const ctxMenu = page.locator('[data-ctxmenu] [role="menu"]');
    await expect(ctxMenu).toBeVisible();
    await expect(ctxMenu.locator('[role="menuitem"]', { hasText: "Alerts" })).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(ctxMenu).toHaveCount(0);

    await page.keyboard.press("n");
    const ce = page.locator(".dialog-cluster-edit");
    await expect(ce).toBeVisible();
    await expect(ce).toContainText(`Edit cluster ${al2}`);
    await expect(ce.locator('.ce-tabs [role="tab"]', { hasText: "Alerts" })).toHaveAttribute("aria-selected", "true");
    // The Alerts tab shows one section at a time, picked in its sidebar (SectionNav).
    const nav = ce.getByRole("listbox", { name: "Alerts sections" });
    const navNames = () => nav.locator(".side-name");
    const pick = async (name) => {
      await nav.getByRole("option", { name }).click();
      await expect(nav.getByRole("option", { name })).toHaveAttribute("aria-selected", "true");
    };
    // Off state: the sidebar has only Alerts; the section shows only the ALERTS switch + one-line explanation; no ? keys hint and no ⓘ icon.
    await expect(navNames()).toHaveText(["Alerts"]);
    await expect(ce.locator(".al-dlg-wrap .set-group-title")).toHaveText(["ALERTS"]);
    await expect(ce.locator(".al-dlg-wrap .set-keyhint")).toHaveCount(0);
    await expect(ce.locator(".al-chan")).toHaveCount(0);
    await expect(ce.locator('[data-act="add-channel"]')).toHaveCount(0);
    await expect(ce.locator(".savebar")).toHaveCount(1);
    await expect(ce.locator(".savebar button")).toHaveText(["<s> Save", "<d> Discard"]);

    // Turn Alerts on -> the channel list is empty; <Add channel> adds a Telegram row by default.
    const defaultAlerts = await api(page, "GET", `/api/admin/clusters/${al2}/alerts`);
    expect(defaultAlerts.status).toBe(200);
    const primaryOnly = new Set(["cluster-unreachable", "backup-failed"]);
    const defaultRulesOn = Object.entries(defaultAlerts.body.settings.rules)
      .filter(([kind, rule]) => rule.enabled && !primaryOnly.has(kind)).length;
    await ce.locator("#al-in-enabled").click();
    // On: every section gets its entry; each shows its own heading.
    await expect(navNames()).toHaveText(["Alerts", "Sources", "Channels (0)", "Rules", "Limits", "Routing", "Assistant in the group", "Silences", "History", "Delivery log (0)"]);
    for (const [name, heading] of [
      [/^Sources/, "SOURCES"],
      [/^Channels/, "CHANNELS (0)"],
      [/^Rules/, `RULES (${defaultRulesOn} ON · 0 ALERTS OPEN)`],
      [/^Limits/, "LIMITS"],
      [/^Routing/, "ROUTING"],
      [/^Assistant in the group/, "ASSISTANT IN THE GROUP"],
      [/^Silences/, ["SILENCES (0)", "MUTED (0)"]],
      [/^History/, "HISTORY (0)"],
      [/^Delivery log/, "DELIVERY LOG (0)"],
    ]) {
      await pick(name);
      // A heading may end with its ⓘ tip, whose text is in the element too.
      const startsWith = (h) => new RegExp("^" + h.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "(ⓘ|$)");
      await expect(ce.locator(".al-dlg-wrap .set-group-title")).toHaveText([heading].flat().map(startsWith));
    }
    await pick(/^Channels/);
    await expect(ce.locator(".al-chan")).toHaveCount(0);
    await ce.locator('[data-act="add-channel"]').click();
    // The new channel gets its own entry under Channels, and the tab shows it.
    await expect(navNames()).toHaveText(["Alerts", "Sources", "Channels (1)", "Telegram", "Rules", "Limits", "Routing", "Assistant in the group", "Silences", "History", "Delivery log (0)"]);
    await expect(nav.getByRole("option", { name: /^Telegram/ })).toHaveAttribute("aria-selected", "true");
    await expect(ce.locator(".al-chan")).toHaveCount(1);
    await expect(ce.locator(".al-dlg-wrap .set-group-title")).toHaveText(["CHANNELS (1)"]);
    const chan = ce.locator(".al-chan").first();
    await expect(chan).toHaveAttribute("data-channel-type", "telegram");
    await expect(chan).toContainText("● new");
    // <Add channel> puts the caret in Name but leaves its ⓘ tip closed.
    await expect(chan.locator(".al-ch-name")).toBeFocused();
    await page.waitForTimeout(300);
    await expect(ce.locator(".info-tip-open")).toHaveCount(0);
    // A second channel of the other type can sit next to it (Channels overview lists both); opening and removing it before Save drops it.
    await ce.locator('[data-act="add-channel"]').click();
    await pick(/^Channels \(2\)/);
    await expect(ce.locator("[data-channel-overview]")).toHaveCount(2);
    await ce.locator("[data-channel-overview]").nth(1).click();
    await expect(ce.locator(".al-chan")).toHaveCount(1);
    await choose(ce.locator(".al-chan").first().locator(".al-ch-type"), "mattermost");
    await expect(ce.locator(".al-chan").first()).toHaveAttribute("data-channel-type", "mattermost");
    await ce.locator(".al-chan").first().locator('[data-act="remove-channel"]').click();
    await pick(/^Channels \(1\)/);
    await expect(ce.locator("[data-channel-overview]")).toHaveCount(1);
    await expect(navNames()).toHaveText(["Alerts", "Sources", "Channels (1)", "Telegram", "Rules", "Limits", "Routing", "Assistant in the group", "Silences", "History", "Delivery log (0)"]);

    if (shotsDir) {
      mkdirSync(shotsDir, { recursive: true });
      for (const [w, h] of [
        [1920, 1080],
        [1280, 720],
      ]) {
        await page.setViewportSize({ width: w, height: h });
        await page.waitForTimeout(150);
        await page.screenshot({ path: `${shotsDir}/alerts-tab-${w}x${h}.png` });
      }
      await page.setViewportSize({ width: 1400, height: 820 });
    }

    // Modal-level ? shortcuts modal opens and closes via ?.
    await page.keyboard.press("?");
    await expect(page.locator("[data-keys-panel]")).toBeVisible();
    await page.keyboard.press("?");
    await expect(page.locator("[data-keys-panel]")).toHaveCount(0);

    // The save tests a new bot token first; answer that test here so no request reaches Telegram.
    await page.route(`**/api/admin/clusters/${al2}/alerts/token/test`, (route) =>
      route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ ok: true, botName: "e2e_bot", ms: 5 }) }),
    );
    // Configure the channel (name + write-only bot token) and distinct limits, then turn the switch back OFF before Save.
    // No chat ID: Save checks a typed chat ID against Telegram with the bot token, which a fake token cannot pass.
    await pick(/^Telegram/);
    await chan.locator(".al-ch-name").fill("E2E group");
    await chan.locator(".al-token-in").fill(fakeToken);
    // The channel's entry follows its name and marks the unsaved change.
    await expect(nav.getByRole("option", { name: /^E2E group/ })).toHaveClass(/ce-subnav-dirty/);
    await pick(/^Limits/);
    await ce.locator("#al-in-repeat").fill("2");
    await ce.locator("#al-in-max").fill("30");
    await ce.locator("#al-in-max").press("Enter");
    await expect(nav.getByRole("option", { name: /^Limits/ })).toHaveClass(/ce-subnav-dirty/);
    await pick(/^Alerts/);
    await ce.locator("#al-in-enabled").click();
    await expect(navNames()).toHaveText(["Alerts"]);
    await expect(ce.locator(".savebar")).toContainText("1 tab changed");
    await expect(ce.locator('.ce-tabs [role="tab"]', { hasText: "Alerts" })).toContainText("*");
    await ce.getByRole("button", { name: "<s> Save" }).click();
    await stepUpIfAsked(flash().filter({ hasText: `cluster ${al2} saved (Alerts)` }));
    await expect(flash()).toContainText(`cluster ${al2} saved (Alerts)`);
    await expect(ce).toHaveCount(0);

    // Reopen via 'n', switch on: the saved channel shows a masked token (Replace/Clear, no input), the saved chat ID, and the persisted limits; discard and close.
    await row(page, al2).click();
    await page.keyboard.press("n");
    await expect(ce).toBeVisible();
    await ce.locator("#al-in-enabled").click();
    await expect(navNames()).toHaveText(["Alerts", "Sources", "Channels (1)", "E2E group", "Rules", "Limits", "Routing", "Assistant in the group", "Silences", "History", "Delivery log (0)"]);
    await pick(/^E2E group/);
    await expect(ce.locator(".al-chan")).toHaveCount(1);
    await expect(chan.locator(".al-ch-name")).toHaveValue("E2E group");
    await expect(chan.locator('[aria-label="Telegram chat ID"]')).toHaveValue("");
    await expect(chan).toContainText("not linked");
    await expect(chan).toContainText("console");
    await expect(chan.locator(".al-token-masked")).toBeVisible();
    await expect(chan.locator('[data-act="token-replace"]')).toBeVisible();
    await expect(chan.locator(".al-token-in")).toHaveCount(0);
    await pick(/^Limits/);
    await expect(ce.locator("#al-in-repeat")).toHaveValue("2");
    await expect(ce.locator("#al-in-max")).toHaveValue("30");
    await ce.getByRole("button", { name: "<d> Discard" }).click();
    await page.keyboard.press("Escape");
    await expect(ce).toHaveCount(0);

    // 2) Configure primary cluster ('default') via Admin > Clusters (`n`) and verify the ALERTS column updates.
    await expect(row(page, al2)).toContainText("off");
    const primaryRow = row(page, "default (primary)");
    await primaryRow.click();
    await page.keyboard.press("n");
    await expect(ce).toBeVisible();
    // Turn switch ON on 'default' with no channel (zero Telegram calls), change repeatHours=6, maxPerHour=15, disable oomkilled.
    await ce.locator("#al-in-enabled").click();
    await pick(/^Channels \(0\)/);
    await expect(ce.locator(".al-chan")).toHaveCount(0);
    await pick(/^Rules/);
    await ce.locator("#al-on-oomkilled").click();
    await pick(/^Limits/);
    await ce.locator("#al-in-repeat").fill("6");
    await ce.locator("#al-in-max").fill("15");
    await ce.locator("#al-in-max").press("Enter");
    await ce.getByRole("button", { name: "<s> Save" }).click();
    await stepUpIfAsked(flash().filter({ hasText: "cluster default saved (Alerts)" }));
    await expect(ce).toHaveCount(0);

    // Clusters table ALERTS column now reflects both clusters' distinct states (default ON without a bot, e2e-al2 OFF).
    await expect(primaryRow.getByRole("gridcell", { name: "on", exact: true })).toBeVisible();
    await expect(row(page, al2)).toContainText("off");
    if (shotsDir) {
      mkdirSync(shotsDir, { recursive: true });
      for (const [w, h] of [
        [1920, 1080],
        [1280, 720],
      ]) {
        await page.setViewportSize({ width: w, height: h });
        await page.waitForTimeout(150);
        await page.screenshot({ path: `${shotsDir}/clusters-alerts-${w}x${h}.png` });
      }
      await page.setViewportSize({ width: 1400, height: 820 });
    }

    // Verify independent persistence across both clusters via API, and zero token leak.
    const vDef = (await api(page, "GET", "/api/admin/clusters/default/alerts")).body;
    const vAl2 = (await api(page, "GET", `/api/admin/clusters/${al2}/alerts`)).body;
    expect(vDef.enabled).toBe(true);
    expect(vDef.channels).toEqual([]);
    expect(vDef.settings.repeatHours).toBe(6);
    expect(vDef.settings.maxPerHour).toBe(15);
    expect(vDef.settings.rules.oomkilled.enabled).toBe(false);
    expect(vAl2.enabled).toBe(false);
    expect(vAl2.channels).toHaveLength(1);
    expect(vAl2.channels[0].type).toBe("telegram");
    expect(vAl2.channels[0].name).toBe("E2E group");
    expect(vAl2.channels[0].tokenSet).toBe(true);
    expect(vAl2.channels[0].tokenSource).toBe("web");
    expect(vAl2.channels[0].linked ?? false).toBe(false);
    expect(vAl2.channels[0].chatId).toBeUndefined();
    expect(vAl2.settings.repeatHours).toBe(2);
    expect(vAl2.settings.maxPerHour).toBe(30);
    expect(vAl2.settings.rules.oomkilled.enabled).toBe(true);
    expect(JSON.stringify(vAl2)).not.toContain(fakeToken);

    // Clear the channel's bot token on the second cluster + Save.
    await row(page, al2).click();
    await page.keyboard.press("n");
    await expect(ce).toBeVisible();
    await ce.locator("#al-in-enabled").click();
    await pick(/^E2E group/);
    await chan.locator('[data-act="token-clear"]').click();
    await expect(chan).toContainText("cleared on Save");
    await pick(/^Alerts/);
    await ce.locator("#al-in-enabled").click();
    await ce.getByRole("button", { name: "<s> Save" }).click();
    await stepUpIfAsked(flash().filter({ hasText: `cluster ${al2} saved (Alerts)` }));
    await expect(ce).toHaveCount(0);
    const vAl2b = (await api(page, "GET", `/api/admin/clusters/${al2}/alerts`)).body;
    expect(vAl2b.channels).toHaveLength(1);
    expect(vAl2b.channels[0].tokenSet ?? false).toBe(false);
    expect(vAl2b.channels[0].linked ?? false).toBe(false);
    expect(vAl2b.channels[0].chatId).toBeUndefined();
    await row(page, al2).click();
    await page.keyboard.press("n");
    await expect(ce).toBeVisible();
    await ce.locator("#al-in-enabled").click();
    await pick(/^E2E group/);
    await expect(chan).toContainText("not set");
    await expect(chan).toContainText("not linked");
    await expect(chan.locator('[aria-label="Telegram chat ID"]')).toHaveValue("");
    await expect(chan.locator(".al-token-in")).toBeVisible();
    await ce.getByRole("button", { name: "<d> Discard" }).click();
    await page.keyboard.press("Escape");
    await expect(ce).toHaveCount(0);
  } finally {
    await page.unroute(`**/api/admin/clusters/${al2}/alerts/token/test`).catch(() => {});
    await page.setViewportSize({ width: 1400, height: 820 }).catch(() => {});
    for (let i = 0; i < 6 && (await page.locator("[data-modal]").count().catch(() => 0)) > 0; i++) {
      const discard = page.getByRole("button", { name: /<d> Discard|<Discard>/ }).first();
      if (await discard.isVisible().catch(() => false)) await discard.click().catch(() => {});
      await page.keyboard.press("Escape").catch(() => {});
      await page.waitForTimeout(100);
    }
    await api(page, "PUT", "/api/admin/clusters/default/alerts/enabled", { enabled: false }).catch(() => {});
    if (added) {
      await api(page, "DELETE", `/api/admin/clusters/${al2}`).catch(() => {});
    }
    await stub.close();
    // Leave on pods (not Admin > Alerts) so the following test returns to a table view after sign-in.
    await page.goto(`${BASE}/ns/${NS}/pods`).catch(() => {});
    await loaded(page).catch(() => {});
    await signOut().catch(() => {});
  }
});

test("alerts: the routing editor switches between Form and YAML, and :alerts shows the empty state", async () => {
  // Needs the Alertmanager routes of the server (config, v2 API): without them Routing says "not available".
  test.setTimeout(180_000);
  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await loaded(page);
  try {
    const on = await api(page, "PUT", "/api/admin/clusters/default/alerts/enabled", { enabled: true });
    expect(on.status).toBe(200);
    await command(page, "admin clusters");
    await loaded(page, 1);
    await row(page, "default (primary)").click();
    await page.keyboard.press("n");
    const ce = page.locator(".dialog-cluster-edit");
    await expect(ce).toBeVisible();
    const nav = ce.getByRole("listbox", { name: "Alerts sections" });
    await nav.getByRole("option", { name: /^Routing/ }).click();
    const routing = ce.getByRole("region", { name: "Routing" });
    await expect(routing).toBeVisible();
    const editor = routing.getByRole("group", { name: "Routing editor" });
    await expect(editor.getByRole("button", { name: "<Form>" })).toHaveAttribute("aria-pressed", "true");
    await editor.getByRole("button", { name: "<YAML>" }).click();
    await expect(editor.getByRole("button", { name: "<YAML>" })).toHaveAttribute("aria-pressed", "true");
    await expect(routing.locator("#am-yaml")).toBeVisible();
    await expect(routing.locator("#am-yaml")).toHaveValue(/route:/);
    await editor.getByRole("button", { name: "<Form>" }).click();
    await expect(editor.getByRole("button", { name: "<Form>" })).toHaveAttribute("aria-pressed", "true");
    await expect(routing.locator("#am-yaml")).toHaveCount(0);
    // Nothing was changed: nothing to save.
    await page.keyboard.press("Escape");
    await expect(ce).toHaveCount(0);

    // :alerts with no alert: the empty state, not an error.
    await command(page, "alerts");
    await expect(page.locator(".empty-text")).toHaveText("No alerts");
    await expect(page.locator(".view-problem, .problem")).toHaveCount(0);
  } finally {
    await page.keyboard.press("Escape").catch(() => {});
    await api(page, "PUT", "/api/admin/clusters/default/alerts/enabled", { enabled: false }).catch(() => {});
    await page.goto(`${BASE}/ns/${NS}/pods`).catch(() => {});
    await loaded(page).catch(() => {});
    await signOut().catch(() => {});
  }
});

test("personal timezone syncs across browsers and Profile Activity shows the user's own events", async () => {
  test.setTimeout(150_000);
  const ctx2 = await page.context().browser().newContext({ viewport: { width: 1400, height: 820 } });
  const p2 = await ctx2.newPage();
  try {
    // Browser A: sign in, set personal timezone to Asia/Tokyo, and check :activity.
    await page.goto(`${BASE}/ns/${NS}/pods`);
    await signIn(admin);
    await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
    await page.fill("#totp-code", await nextTotp(admin.secret));
    await loaded(page);

    await command(page, "profile preferences");
    await expect(page).toHaveURL(/\/ns\/_\/k9w-profile\/preferences$/);
    const putPrefs = page.waitForResponse((r) => r.url().includes("/api/me/prefs") && r.request().method() === "PUT" && r.ok());
    await choose(page.locator("#profile-timezone"), "Asia/Tokyo");
    await page.locator(".savebar .btn-save").click();
    await putPrefs;

    // Profile > Activity (:activity) shows the user's own events and supports client-side filters.
    await page.locator("#side-overview").click(); // an open dropdown keeps the letters, ":" included
    await command(page, "activity");
    await expect(page).toHaveURL(/\/ns\/_\/k9w-profile\/activity$/);
    const actTable = page.locator("#profile-activity .prof-act-table tbody tr");
    await expect.poll(() => actTable.count(), { timeout: 15_000 }).toBeGreaterThan(0);
    await expect(page.locator("#profile-activity")).toContainText("Signed in (authenticator)");
    await page.locator("#profile-activity").getByRole("button", { name: "Sign-in & security", exact: true }).click();
    await expect(page.locator("#profile-activity")).toContainText("Signed in (authenticator)");

    // Browser B (fresh context, empty localStorage): signs in as the same user and receives Asia/Tokyo.
    await p2.goto(`${BASE}/ns/${NS}/pods`);
    await signIn(admin, p2);
    await expect(p2.locator(".auth-title")).toHaveText("Two-factor verification");
    await p2.fill("#totp-code", await nextTotp(admin.secret));
    await loaded(p2);
    await command(p2, "profile preferences");
    await expect(p2).toHaveURL(/\/ns\/_\/k9w-profile\/preferences$/);
    await expect(p2.locator("#profile-timezone")).toHaveAttribute("data-value", "Asia/Tokyo", { timeout: 15_000 });
  } finally {
    // Restore default timezone so later tests keep the clean state.
    await command(page, "profile preferences").catch(() => {});
    const resetPut = page.waitForResponse((r) => r.url().includes("/api/me/prefs") && r.request().method() === "PUT", { timeout: 5_000 }).catch(() => null);
    await choose(page.locator("#profile-timezone"), "").catch(() => {});
    await page.locator(".savebar .btn-save").click().catch(() => {});
    await resetPut;
    await ctx2.close().catch(() => {});
    await page.goto(`${BASE}/ns/${NS}/pods`).catch(() => {});
    await loaded(page).catch(() => {});
    await signOut().catch(() => {});
  }
});

test("an account whose groups left the allowlist gets an access-denied message, not the login form", async () => {
  test.setTimeout(150_000);
  await signIn(admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(admin.secret));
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
  // The browser logs refused requests (401 at the login page, RBAC 403s, the 400/409 of refused settings) by itself.
  // 404: the deep link to a deleted cluster (the clusters test) answers unknown_cluster.
  // 502: the cluster nothing answers for (the label test), refused before fixing credentials.
  // ERR_...: a request on its way when a settings test restarted the server.
  // 429: the clusters test waits out the limit of connection attempts a minute.
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (400|401|403|404|409|429|502)/, /net::ERR_(EMPTY_RESPONSE|CONNECTION_RESET|CONNECTION_REFUSED)/]);
});
