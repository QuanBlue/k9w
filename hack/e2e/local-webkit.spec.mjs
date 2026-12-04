// Sign-in in WebKit (local mode over plain http), assess-1 r2web-6. WebKit does not keep a Secure
// cookie that came over http://, loopback included, so nobody can sign in to this server with it:
// k9w has to say so, at whichever step finds the cookie missing, and keeps `Secure`.
import { expect, test } from "@playwright/test";
import { BASE, expectClean, NS, ORIGIN, nextTotp, trackCsp, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW") };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "" };
const LOST = "The sign-in cookie did not come back";

/** A page of its own on a deep link, signed out, with what it logs. */
async function open(browser) {
  const page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  const w = watch(page);
  await trackCsp(page);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(page.locator("#login-user")).toBeVisible();
  return { page, w };
}

async function signIn(page, u, pw = u.pw) {
  await page.fill("#login-user", u.name);
  await page.fill("#login-pass", pw);
  await page.press("#login-pass", "Enter");
}

/** The browser logs the refused requests of a signed-out page by itself. */
const clean = (page, w) => expectClean(page, w, [/Failed to load resource: the server responded with a status of 401/]);

async function toldAboutTheCookie(page) {
  await expect(page.locator(".auth-notice")).toContainText(LOST);
  await expect(page.locator(".auth-notice")).toContainText("open k9w over https, or use Chrome or Firefox");
  await expect(page.locator("#login-user")).toBeVisible();
  await expect(page).toHaveURL(`${BASE}/ns/${NS}/pods`);
  expect(await page.context().cookies()).toEqual([]);
}

/** Enrolls the second factor outside the browser, carrying the cookie by hand, as another browser would have. */
async function enrollOutside(u) {
  let cookie = "";
  const post = async (path, body) => {
    const r = await fetch(`${BASE}${path}`, { method: "POST", headers: { Origin: ORIGIN, "Content-Type": "application/json", Cookie: cookie }, body: JSON.stringify(body) });
    const set = r.headers.getSetCookie()[0];
    if (set) cookie = set.split(";")[0];
    expect(r.status, `${path}`).toBe(200);
    return r.json();
  };
  expect((await post("/api/auth/login", { username: u.name, password: u.pw })).next).toBe("enroll_totp");
  u.secret = (await post("/api/auth/totp/enroll", {})).secret;
  await post("/api/auth/totp/enroll", { code: await nextTotp(u.secret) });
}

test("a page that loads signed out says nothing about cookies, and a wrong password is a wrong password", async ({ browser }) => {
  const { page, w } = await open(browser);
  await expect(page.locator(".auth-notice", { hasText: LOST })).toHaveCount(0);
  await signIn(page, viewer, "not-the-password");
  await expect(page.locator(".auth-err")).toContainText("invalid username or password");
  await expect(page.locator(".auth-notice", { hasText: LOST })).toHaveCount(0);
  await clean(page, w);
  await page.close();
});

test("first sign-in: the enrollment step finds the cookie gone, and the page says why", async ({ browser }) => {
  const { page, w } = await open(browser);
  const answered = page.waitForResponse((r) => r.url().endsWith("/api/auth/login"));
  await signIn(page, viewer);
  const res = await answered;
  expect(res.status()).toBe(200);
  // The cookie is still Secure: k9w does not weaken it for this browser.
  expect(await res.headerValue("set-cookie")).toMatch(/; Secure/);
  await toldAboutTheCookie(page);
  await clean(page, w);
  await page.close();
});

test("an account that has its second factor: the code step says why too", async ({ browser }) => {
  await enrollOutside(admin);
  const { page, w } = await open(browser);
  await signIn(page, admin);
  // The notice may come at once, or when the code is sent.
  await expect(page.locator("#totp-code, .auth-notice").first()).toBeVisible();
  if (await page.locator("#totp-code").isVisible()) await page.fill("#totp-code", await nextTotp(admin.secret));
  await toldAboutTheCookie(page);
  await clean(page, w);
  await page.close();
});
