// Local mode: the cluster diagnostic is read as the signed-in user. A user in a group with
// no RBAC (k9w:editor has no binding in the fixtures) may read nothing: the categories say
// "no access" instead of failing, and the line does not turn red. A viewer (view role and
// nodes) sees the nodes and the crashing pod. The accounts are made here and deleted after, so the
// other local specs find the users file as run.sh made it.
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import { api, BASE, enroll, expectClean, loaded, NS, signIn, signOut, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const BIN = env("E2E_BIN");
const USERS = env("E2E_USERS_FILE");
const pw = () => `e2e-${Math.random().toString(36).slice(2)}${Date.now()}`;
const limited = { name: "e2e-diag-limited", group: "k9w:editor", pw: pw(), secret: "", recovery: [] };
const reader = { name: "e2e-diag-reader", group: "k9w:viewer", pw: pw(), secret: "", recovery: [] };
const accounts = [limited, reader];
const addAccount = (u) => execFileSync(BIN, ["user", "add", u.name, "--group", u.group, "--password", "--users-file", USERS], { input: `${u.pw}\n`, stdio: ["pipe", "pipe", "pipe"] });

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  addAccount(limited);
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => {
  // The Users section of the other specs counts the accounts: leave none behind.
  for (const u of accounts) {
    try {
      execFileSync(BIN, ["user", "delete", u.name, "--users-file", USERS], { input: "y\n", stdio: ["pipe", "pipe", "pipe"] });
    } catch (e) {
      console.error("could not delete", u.name, String(e.stderr ?? e));
    }
  }
  await page?.close();
});

const line = () => page.locator(".diag-line");
const panel = () => page.locator("[data-modal] .diag");

test("a user who may read nothing sees no access, not an error, and a calm line", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await signIn(page, limited);
  await enroll(page, limited);
  await expect(page.locator("dl.info")).toContainText(limited.name);
  await expect(line()).toBeVisible({ timeout: 20_000 });
  await expect(line()).toHaveAttribute("data-diag", "ok");
  await expect(line()).toContainText("nodes: no access");
  await expect(line()).toContainText("pods: no access");

  const r = await api(page, "GET", `/api/diag?ns=${NS}`);
  expect(r.status).toBe(200);
  for (const c of ["nodes", "pods", "events"]) {
    expect(r.body[c].status, c).toBe("no_access");
    expect(r.body[c].findings).toEqual([]);
    expect(r.body[c].counts ?? {}).toEqual({});
  }
  // The API server's own words about the refusal (user and verb) are not passed on.
  expect(JSON.stringify(r.body)).not.toContain("cannot list resource");
  expect(JSON.stringify(r.body)).not.toContain(limited.name);

  await line().click();
  await expect(panel()).toBeVisible();
  await expect(panel().locator('[data-cat="nodes"]')).toContainText("no access");
  await expect(panel().locator('[data-cat="pods"]')).toContainText("no access");
  await expect(panel().locator('[data-cat="events"]')).toContainText("no access");
  await expect(panel().locator('[data-cat="api"]')).toContainText("Control plane & API");
  await xshot(page, "diag-noaccess");
  await page.keyboard.press("Escape");
  await expect(panel()).toHaveCount(0);
  await signOut(page);
});

test("a viewer sees the failing pod and the nodes, read with the viewer's own permissions", async ({ browser }) => {
  // Made now, after the first account was used and the server wrote the users file.
  addAccount(reader);
  // A fresh page: no form state left from the first account.
  await page.close();
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await signIn(page, reader);
  await enroll(page, reader);
  await loaded(page);
  await expect
    .poll(async () => (await api(page, "GET", `/api/diag?ns=${NS}`)).body?.pods?.counts?.CrashLoopBackOff ?? 0, { timeout: 90_000, intervals: [2000] })
    .toBeGreaterThanOrEqual(1);
  await page.reload();
  await expect(line()).toContainText(/CrashLoop/, { timeout: 20_000 });
  await line().click();
  await expect(panel().locator('[data-diag-table="findings"] .dg-obj', { hasText: "crashy" }).first()).toBeVisible();
  await expect(panel().locator('[data-cat="nodes"]')).toContainText(/\d+ total/);
  await page.keyboard.press("Escape");
  await expectClean(page, w, [/Failed to load resource/]);
  await signOut(page);
});
