// The security check (:security) in local mode, on the case it was made for: an authorization
// service with an open /uaa/actuator/env behind a gateway (fixtures-security.yaml). It is found
// with its public path and the Secret to rotate, closed, and then shown as resolved.
import { expect, test } from "@playwright/test";
import { api, BASE, command, enroll, expectClean, kubectl, loaded, serverLog, signIn, signOut, title, trackCsp, uiShot, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh local-security`);
  return v;
};
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), secret: "", recovery: [] };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };
const NS = "k9w-e2e-sec";
const VALUE = "e2e-sec-db-4Hn2"; // what the open endpoint gives away

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

const report = async () => (await api(page, "GET", "/api/security")).body;
const inNs = (list, rule) => (list ?? []).filter((f) => f.rule === rule && f.object.namespace === NS);

/** Starts a scan (at most one a minute) and waits until it is done. */
async function scan() {
  await expect
    .poll(async () => (await api(page, "POST", "/api/security/scan")).status, { timeout: 90_000, intervals: [1000, 5000] })
    .toBe(202);
  await expect.poll(async () => (await report()).state, { timeout: 120_000, intervals: [1000] }).toBe("ok");
  return report();
}

test("off by default; a super-admin turns it on", async () => {
  await page.goto(BASE);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).toBeVisible();
  expect((await api(page, "GET", "/api/security")).status).toBe(404);
  const on = await api(page, "PUT", "/api/admin/clusters/default/security", { enabled: true });
  expect(on.status).toBe(200);
  await page.reload();
  await expect(title(page)).toBeVisible();
  expect((await report()).state).toBe("never");
});

test("finds the open actuator, its public path and what to rotate", async () => {
  test.setTimeout(240_000);
  const r = await scan();
  const [open, ...more] = inNs(r.findings, "actuator-env");
  expect(more).toEqual([]);
  expect(open).toMatchObject({ severity: "critical", confirmed: true, exposure: "public", object: { kind: "Deployment", name: "auth" } });
  expect(open.endpoint).toMatchObject({ service: "auth", port: 8080, path: "/uaa/actuator/env", publicPath: "/uaa/actuator/env", status: 200 });
  expect(open.endpoint.via.map((v) => v.name)).toContain("gateway");
  expect(open.rotate.map((v) => `${v.kind}/${v.name}`)).toContain("Secret/auth-db");
  expect(r.advice["actuator-env"].fix).toBeTruthy();
  // The heap dump is named from the index and never requested.
  expect(inNs(r.findings, "actuator-heapdump")[0]).toMatchObject({ confirmed: false });
  // Nothing of the answer is kept.
  expect(JSON.stringify(r)).not.toContain(VALUE);
  expect(serverLog()).not.toContain(VALUE);
});

test("the workload saw only the fixed GET requests", async () => {
  for (const app of ["auth", "gateway"]) {
    const seen = kubectl("-n", NS, "exec", `deploy/${app}`, "--", "cat", "/tmp/requests").toString().trim().split("\n");
    expect(seen.length).toBeGreaterThan(5);
    expect(seen.length).toBeLessThan(80);
    for (const line of seen) {
      expect(line).toMatch(/^GET \//);
      expect(line).not.toMatch(/heapdump|threaddump|logfile|shutdown|restart|refresh/i);
    }
  }
});

test("the page shows it first, with the fix", async () => {
  await command(page, "security");
  await expect(title(page)).toContainText("Security");
  await loaded(page);
  const row = page.locator("#main-grid .tbody [role=row]").filter({ hasText: `${NS}/auth` }).filter({ hasText: "CRIT" }).first();
  await expect(row).toBeVisible();
  await uiShot(page, "security");
  await row.dblclick();
  const detail = page.getByRole("dialog");
  await expect(detail).toContainText("/uaa/actuator/env");
  await expect(detail).toContainText("auth-db");
  await expect(detail).toContainText("not tested from outside");
  await uiShot(page, "security-detail");
  await page.keyboard.press("Escape");
  await expect(detail).toBeHidden();
});

test("closed and scanned again: resolved", async () => {
  test.setTimeout(240_000);
  kubectl("-n", NS, "exec", "deploy/auth", "--", "touch", "/tmp/fixed");
  const r = await scan();
  expect(inNs(r.findings, "actuator-env")).toEqual([]);
  expect(inNs(r.findings, "actuator-heapdump")).toEqual([]);
  expect(inNs(r.resolved, "actuator-env")).toHaveLength(1);
});

test("a viewer sees neither the command nor the report", async () => {
  await signOut(page);
  await signIn(page, viewer);
  await enroll(page, viewer);
  await expect(title(page)).toBeVisible();
  expect((await api(page, "GET", "/api/security")).status).toBe(403);
  expect((await api(page, "POST", "/api/security/scan")).status).toBe(403);
  await expectClean(page, w, [/40[34]|429/]);
});
