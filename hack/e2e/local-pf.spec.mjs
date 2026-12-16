// Port forwarding in local mode (--feature-port-forward): Kubernetes RBAC and a
// protected namespace refuse the viewer; the admin needs a step-up, opens the
// link in a new tab that runs in a sandbox without an origin, sees it in :pf,
// stops it, and the other forward ends with the session. The pod is
// fixtures-pf.yaml: port 8080 a small web page, port 8081 echoes the request.
import { expect, test } from "@playwright/test";
import { api, BASE, command, COOKIE, enroll, expectClean, expectOptions, loaded, nextTotp, ORIGIN, PREFIX, rows, selectRow, serverLog, signIn, signOut, title, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), secret: "", recovery: [] };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };

const PFNS = "k9w-e2e-pf";
const LOCKED = "k9w-e2e-pf-locked"; // --protected-namespaces in run.sh
const SANDBOX = "sandbox allow-scripts allow-forms allow-popups allow-downloads allow-modals";
const LINK = new RegExp(`^${(ORIGIN + PREFIX).replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}/_pf/[A-Za-z0-9_-]{43}/$`);
const body = (port) => ({ namespace: PFNS, pod: "pf-web", port });

/** @type {import("@playwright/test").Page} */
let page;
/** The tab that shows the forwarded page. @type {import("@playwright/test").Page} */
let tab;
let w;
const links = {};

/** A request of someone who has the link and nothing else: from Node, without cookies. */
const bare = (url) => fetch(url, { redirect: "manual" });

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.context().close());

const dialog = () => page.locator(".pf-dialog");

test("viewer: Kubernetes RBAC and a protected namespace refuse a port forward", async () => {
  test.setTimeout(120_000);
  await page.goto(`${BASE}/ns/${PFNS}/pods`);
  await signIn(page, viewer);
  await enroll(page, viewer);
  await expect(title(page)).toContainText(`(${PFNS})`);

  const r = await api(page, "POST", "/api/portforward", body(8080));
  expect(r.status).toBe(403);
  expect(r.body.error.code).toBe("forbidden");
  expect(r.body.error.message).toContain("pods/portforward");
  const locked = await api(page, "POST", "/api/portforward", { ...body(8080), namespace: LOCKED });
  expect(locked.status).toBe(403);
  expect(locked.body.error.code).toBe("namespace_protected");
  // Without the CSRF token nothing is looked at.
  const forged = await page.evaluate(async (json) => {
    const res = await fetch("api/portforward", { method: "POST", headers: { "Content-Type": "application/json" }, body: json });
    return { status: res.status, code: (await res.json()).error.code };
  }, JSON.stringify(body(8080)));
  expect(forged).toEqual({ status: 403, code: "csrf_failed" });

  await loaded(page);
  await selectRow(page, "pf-web");
  await page.keyboard.press("Shift+F");
  await expect(dialog().locator("#pf-port")).toHaveValue("8080");
  await page.keyboard.press("Enter");
  await expect(dialog().getByRole("alert")).toContainText(/forbidden|may not/);
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  await signOut(page);
});

test("admin: shift-f asks for a step-up and gives a link", async () => {
  test.setTimeout(150_000);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).toContainText("(");
  await signOut(page);
  // A login with a recovery code does not count as a step-up.
  await signIn(page, admin);
  await page.getByRole("button", { name: "Use a recovery code" }).click();
  await page.fill("#totp-recovery", admin.recovery[0]);
  await page.press("#totp-recovery", "Enter");
  await expect(title(page)).toContainText("(");

  const early = await api(page, "POST", "/api/portforward", body(8080));
  expect(early.status).toBe(401);
  expect(early.body.error.code).toBe("stepup_required");

  await page.goto(`${BASE}/ns/${PFNS}/pods`);
  await loaded(page);
  await selectRow(page, "pf-web");
  await expect(page.locator(".menu")).toContainText("Port-Forward");
  await page.keyboard.press("Shift+F");
  await expectOptions(dialog().locator("#pf-choice"), ["web: 8080 (http)", "echo: 8081 (echo)"]);
  await expect(dialog().locator("#pf-port")).toHaveValue("8080");
  await xshot(page, "pf-dialog");
  // On the port field: after the list was looked at, the focus may not be back in the form yet.
  await dialog().locator("#pf-port").press("Enter");
  await expect(page.getByRole("dialog").filter({ hasText: "Verify it's you" })).toBeVisible();
  await page.fill("#stepup-code", await nextTotp(admin.secret));
  await expect(dialog().locator(".pf-url")).toBeVisible();
  links.web = await dialog().locator(".pf-url").inputValue();
  expect(links.web).toMatch(LINK);
  await xshot(page, "pf-link");
});

test("the link opens the pod's page in a sandbox that cannot reach k9w", async () => {
  const context = page.context();
  const errors = [];
  const record = (m) => m.page() !== page && m.type() === "error" && errors.push(m.text());
  context.on("console", record);
  // A cookie that a script on k9w's origin could read.
  await page.evaluate(() => (document.cookie = "e2e_marker=visible; Path=/"));

  const open = dialog().getByRole("link", { name: "<Open>" });
  await expect(open).toHaveAttribute("rel", "noopener noreferrer");
  await expect(open).toHaveAttribute("target", "_blank");
  await expect(open).toBeFocused();
  [tab] = await Promise.all([context.waitForEvent("page"), page.keyboard.press("Enter")]);
  await tab.waitForLoadState("load");
  const res = await tab.reload();
  expect(res.status()).toBe(200);
  const h = res.headers();
  expect(h["content-security-policy"]).toBe(SANDBOX);
  expect(h["referrer-policy"]).toBe("no-referrer");
  expect(h["x-content-type-options"]).toBe("nosniff");
  expect(h["cache-control"]).toBe("no-store");
  expect(h["cross-origin-resource-policy"]).toBe("same-origin");
  expect(h["cross-origin-opener-policy"]).toBeUndefined();
  expect(h["set-cookie"]).toBeUndefined();

  // The page works: its style sheet, image, scripts and its own requests.
  await expect(tab.locator("#hello")).toHaveText("hello from the pod");
  await expect(tab.locator("#classic")).toHaveText("classic script ran");
  await expect(tab.locator("#module")).toHaveText("module script ran");
  await expect(tab.locator("#data")).toHaveText("fetched from the pod");
  await expect.poll(() => tab.locator("#dot").evaluate((i) => i.naturalWidth)).toBe(12);
  await expect(tab.locator("body")).toHaveCSS("background-color", "rgb(1, 2, 3)");
  await xshot(tab, "pf-page");

  // A redirect of the pod's server stays below the link.
  await tab.click("#to-sub");
  await expect(tab.locator("#sub")).toHaveText("the sub page");
  expect(tab.url()).toBe(`${links.web}sub/`);
  await tab.goBack();
  await expect(tab.locator("#data")).toHaveText("fetched from the pod");
  expect(errors, "console errors of the forwarded page").toEqual([]);
  context.off("console", record);

  // The sandbox: no origin, no cookies, no storage, no way to the k9w API.
  const inside = await tab.evaluate(async (app) => {
    const read = (f) => {
      try {
        return `read: ${f()}`;
      } catch (e) {
        return e.name;
      }
    };
    const call = async (init) => {
      try {
        return (await fetch(`${app}/api/me`, init)).status;
      } catch {
        return "blocked";
      }
    };
    return {
      origin: self.origin,
      opener: window.opener === null,
      cookie: read(() => document.cookie),
      storage: read(() => localStorage.length),
      withCookies: await call({ credentials: "include" }),
      without: await call({}),
    };
  }, BASE);
  expect(inside).toEqual({ origin: "null", opener: true, cookie: "SecurityError", storage: "SecurityError", withCookies: "blocked", without: "blocked" });
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
});

test("k9w's cookie and credentials never reach the pod, the pod cannot set any, WebSockets pass", async () => {
  const made = await api(page, "POST", "/api/portforward", body(8081));
  expect(made.status, JSON.stringify(made.body)).toBe(201);
  links.echo = made.body.url;
  // From k9w's own page this is a same-origin request: the browser does send the session cookie.
  const [req, got] = await Promise.all([
    page.waitForRequest((r) => r.url().startsWith(links.echo)),
    page.evaluate(async (url) => {
      const r = await fetch(`${url}echo?x=1`, { headers: { Authorization: "Bearer e2e-leak", "X-CSRF-Token": "e2e-leak", "X-Forwarded-User": "e2e-leak" } });
      return { status: r.status, head: await r.text(), headers: Object.fromEntries(r.headers) };
    }, links.echo),
  ]);
  const sent = await req.allHeaders();
  expect(sent.cookie).toContain(COOKIE);
  expect(sent.cookie).toContain("e2e_marker=visible");
  expect(got.status).toBe(200);
  expect(got.head).toContain("GET /echo?x=1 HTTP/1.1");
  expect(got.head).toMatch(/^Host: localhost:8081$/m);
  expect(got.head.toLowerCase()).not.toMatch(/cookie|authorization|csrf|x-forwarded|referer|e2e-leak|e2e_marker|_pf/);
  expect(got.headers["content-security-policy"]).toBe(SANDBOX);
  expect(got.headers["content-security-policy-report-only"]).toBeUndefined();
  expect(got.headers["x-pod-header"]).toBeUndefined();
  expect((await page.context().cookies()).map((c) => c.name)).not.toContain("podcookie");

  // A WebSocket from the sandboxed page, to the forward of the other port.
  const message = await tab.evaluate(
    (url) =>
      new Promise((resolve) => {
        const ws = new WebSocket(`${url.replace(/^http/, "ws")}socket`);
        ws.onmessage = (m) => (ws.close(), resolve(m.data));
        ws.onerror = () => resolve("socket error");
      }),
    links.echo,
  );
  expect(message).toBe("hello over ws!");
});

test(":pf lists the forwards, enter shows a link again, ctrl-d stops one", async () => {
  await command(page, "pf");
  await expect(page).toHaveURL(/\/ns\/_\/portforwards$/);
  await expect(title(page)).toContainText("Port forwards");
  await expect(rows(page)).toHaveCount(2);
  const byPort = (port) => rows(page).filter({ has: page.locator(`[role=gridcell]:text-is("${port}")`) });
  await expect(byPort(8080)).toContainText("pf-web");
  await xshot(page, "pf-list");

  // The link of the forward this tab made with the dialog is still known; the other one was made without it.
  await byPort(8080).click();
  await page.keyboard.press("Enter");
  await expect(dialog().locator(".pf-url")).toHaveValue(links.web);
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  await byPort(8081).click();
  await page.keyboard.press("Enter");
  await expect(page.locator(".flash").first()).toContainText("the link is shown only when a forward is started");

  await byPort(8080).click();
  await page.keyboard.press("Control+d");
  const confirm = page.getByRole("dialog").filter({ hasText: "Stop port forward" });
  await expect(confirm).toContainText(`${PFNS}/pf-web:8080`);
  await page.keyboard.press("Enter");
  await expect(page.locator(".flash").first()).toContainText(`stopped the port forward to ${PFNS}/pf-web:8080`);
  await expect(rows(page)).toHaveCount(1);

  const res = await tab.reload();
  expect(res.status()).toBe(404);
  expect(res.headers()["content-security-policy"]).toBe(SANDBOX);
  expect((await bare(links.web)).status).toBe(404);
});

test("the link needs no cookie, and ends when its owner signs out", async () => {
  const alive = await bare(`${links.echo}echo`);
  expect(alive.status).toBe(200);
  expect(alive.headers.get("content-security-policy")).toBe(SANDBOX);
  await signOut(page);
  expect((await bare(`${links.echo}echo`)).status).toBe(404);

  const lines = serverLog()
    .split("\n")
    .filter((l) => l.includes('"action":"port_forward"'));
  const has = (...parts) => lines.some((l) => parts.every((p) => (p instanceof RegExp ? p.test(l) : l.includes(p))));
  expect(has(`"user":"${admin.name}"`, "op=start id=", '"outcome":"success"')).toBe(true);
  expect(has(`"user":"${viewer.name}"`, '"outcome":"denied"')).toBe(true);
  expect(has("op=stop id=", "end=stopped")).toBe(true);
  expect(has("op=stop id=", /end=(logout|session-ended)/)).toBe(true);
  // The token is in no line of the server's output.
  for (const url of Object.values(links)) {
    const token = url.split("/_pf/")[1].replace(/\/$/, "");
    expect(token).toHaveLength(43);
    expect(serverLog()).not.toContain(token);
  }
});

test("no console errors and no CSP violations in k9w", async () => {
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (401|403)/]);
});
