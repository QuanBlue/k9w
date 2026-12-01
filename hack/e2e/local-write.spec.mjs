// Local mode with --read-only=false --feature-secret-reveal: the viewer's
// writes reach Kubernetes and are refused by RBAC (shown clearly); the admin
// needs a step-up after a recovery-code login and then succeeds.
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import { api, BASE, command, enroll, expectClean, kubectl, kubectlApply, loaded, nextTotp, NS, row, selectRow, serverLog, setYaml, signIn, signOut, title, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), secret: "", recovery: [] };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };

const OBJECTS = `
apiVersion: v1
kind: ConfigMap
metadata: {name: lw-edit, namespace: ${NS}}
data: {mode: original}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: lw-delete, namespace: ${NS}}
data: {a: b}
`;

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  kubectl("-n", NS, "delete", "configmap", "lw-edit", "lw-delete", "--ignore-not-found");
  kubectlApply(OBJECTS);
  kubectl("-n", NS, "scale", "deploy/scaler", "--replicas=1");
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

const dialog = () => page.locator("[data-modal]");
const flash = () => page.locator(".flash").first();
const writes = () => w.requests.filter((r) => /^(PUT|DELETE|POST) \/api\/(object|scale|restart)\//.test(r)).length;
const getJson = (...args) => JSON.parse(kubectl(...args, "-o", "json"));

async function goList(resource) {
  await page.goto(`${BASE}/ns/${NS}/${resource}`);
  await expect(title(page)).toContainText("(" + NS + ")");
  await loaded(page);
}

test("viewer: enrollment, then every write is sent and refused by RBAC with the 403 shown", async () => {
  test.setTimeout(120_000);
  await page.goto(`${BASE}/ns/${NS}/configmaps`);
  await signIn(page, viewer);
  await enroll(page, viewer);
  await expect(title(page)).toContainText(`(${NS})`);
  await command(page, "theme k9s");
  await expect(page.locator(".info")).toContainText(/\[RW\]/);
  await goList("configmaps");

  // Edit: the editor opens (get is allowed), the apply is refused.
  await selectRow(page, "lw-edit");
  await page.keyboard.press("e");
  await expect(page.locator(".editor-host .cm-editor")).toBeVisible();
  await setYaml(page, `apiVersion: v1\nkind: ConfigMap\nmetadata: {name: lw-edit, namespace: ${NS}}\ndata: {mode: viewer}\n`);
  await page.keyboard.press("Control+s");
  await expect(page.locator(".banner.err")).toContainText(/apply refused by Kubernetes \(403\)/);
  await expect(page.locator(".banner.err")).toContainText(/forbidden/);
  await xshot(page, "rbac-edit");
  expect(getJson("-n", NS, "get", "cm", "lw-edit").data.mode).toBe("original");
  await page.keyboard.press("Escape"); // vim's: nothing leaves
  await page.keyboard.type(":q"); // :q leaves, asking first
  await page.keyboard.press("Enter");
  await dialog().getByRole("button", { name: "<Discard>" }).click();

  // Delete.
  await goList("configmaps");
  await selectRow(page, "lw-delete");
  await page.keyboard.press("Control+d");
  await page.keyboard.type("lw-delete");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(/delete refused by Kubernetes \(403\).*forbidden/);
  await expect(row(page, "lw-delete")).toHaveCount(1);

  // Scale and restart.
  const RA = "kubectl.kubernetes.io/restartedAt";
  const ra0 = getJson("-n", NS, "get", "deploy", "scaler").spec.template.metadata.annotations?.[RA];
  await goList("deployments");
  await selectRow(page, "scaler");
  await page.keyboard.press("s");
  await page.fill("#scale-replicas", "2");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(/scale refused by Kubernetes \(403\).*forbidden/);
  await page.keyboard.press("r");
  await expect(dialog()).toContainText(`Restart Deployment ${NS}/scaler?`);
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(/restart refused by Kubernetes \(403\).*forbidden/);
  const dep = getJson("-n", NS, "get", "deploy", "scaler");
  expect(dep.spec.replicas).toBe(1);
  expect(dep.spec.template.metadata.annotations?.[RA]).toBe(ra0);

  // Decode: the view role has no Secrets.
  await page.goto(`${BASE}/ns/${NS}/secrets/db/decode`);
  // Wait for the reveal question: an Enter pressed before the view is up is lost.
  await expect(page.getByText(/Press <enter> to reveal them/)).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page.locator(".text-error")).toContainText(/403/);
  expect(writes()).toBe(4);

  // Helm: the view role has no Secrets, so the release list says so, and every
  // endpoint is refused by RBAC. Nothing changes in the cluster.
  await page.goto(`${BASE}/ns/${NS}/helm`);
  await expect(page.locator(".banner.err")).toContainText(/secrets/i);
  await expect(page.locator(".banner.err")).toContainText(/forbidden|cannot list/i);
  for (const [m, p, b] of [
    ["GET", `/api/helm/${NS}/k9w-hello/history`],
    ["GET", `/api/helm/${NS}/k9w-hello/manifest`],
    ["GET", `/api/helm/${NS}/k9w-hello/values`],
    ["POST", `/api/helm/${NS}/k9w-hello/rollback`, { revision: 1 }],
    ["DELETE", `/api/helm/${NS}/k9w-hello`],
  ]) {
    const r = await api(page, m, p, b);
    expect(r.status, `${m} ${p}`).toBe(403);
    expect(r.body.error.code).toBe("forbidden");
  }
  expect(execFileSync("helm", ["--kubeconfig", process.env.E2E_KUBECONFIG, "-n", NS, "history", "k9w-hello", "-o", "json"], { encoding: "utf8" })).toContain('"revision":2');
  expect(kubectl("-n", NS, "get", "deploy", "k9w-hello", "-o", "name").trim()).toBe("deployment.apps/k9w-hello");

  const log = serverLog();
  for (const a of ["helm_values", "helm_rollback", "helm_uninstall"]) {
    expect(log, a).toMatch(new RegExp(`"user":"${viewer.name}"[^\\n]*"action":"${a}"[^\\n]*"outcome":"denied"`));
  }
  for (const a of ["apply", "delete", "scale", "restart", "secret_reveal"]) {
    expect(log, a).toMatch(new RegExp(`"user":"${viewer.name}"[^\\n]*"action":"${a}"[^\\n]*"outcome":"denied"`));
  }
  await signOut(page);
});

test("admin: after a recovery-code login a write asks for a step-up, then succeeds", async () => {
  test.setTimeout(120_000);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(page.locator(".frame-title").first()).not.toHaveText("k9w");
  await signOut(page);

  await signIn(page, admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.getByRole("button", { name: "Use a recovery code" }).click();
  await page.fill("#totp-recovery", admin.recovery[0]);
  await page.press("#totp-recovery", "Enter");
  await expect(title(page)).toContainText("(");
  await command(page, "theme k9s");

  // The API alone: no step-up, no Kubernetes call.
  const r = await api(page, "DELETE", `/api/object/_/v1/configmaps/${NS}/lw-delete`);
  expect(r.status).toBe(401);
  expect(r.body.error.code).toBe("stepup_required");
  expect(kubectl("-n", NS, "get", "cm", "lw-delete", "-o", "name").trim()).toBe("configmap/lw-delete");

  await goList("configmaps");
  await selectRow(page, "lw-delete");
  await page.keyboard.press("Control+d");
  await page.keyboard.type("lw-delete");
  await page.keyboard.press("Enter");
  const su = page.getByRole("dialog").filter({ hasText: "Verify it's you" });
  await expect(su).toBeVisible();
  await xshot(page, "stepup");
  await page.fill("#stepup-code", await nextTotp(admin.secret));
  await expect(flash()).toContainText(`deleted ConfigMap ${NS}/lw-delete`);
  await expect(row(page, "lw-delete")).toHaveCount(0);

  // Within the step-up window the next write goes straight through.
  await goList("deployments");
  await selectRow(page, "scaler");
  await page.keyboard.press("s");
  await page.fill("#scale-replicas", "2");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`scaled Deployment ${NS}/scaler to 2`);
  await expect(page.getByRole("dialog").filter({ hasText: "Verify it's you" })).toHaveCount(0);
  expect(getJson("-n", NS, "get", "deploy", "scaler").spec.replicas).toBe(2);
  kubectl("-n", NS, "scale", "deploy/scaler", "--replicas=1");

  // Helm: the admin sees the releases; a rollback and an uninstall go through
  // within the step-up window, and the helm CLI agrees.
  await goList("helm");
  await expect(row(page, "k9w-hello")).toHaveCount(1);
  const hr = await api(page, "POST", `/api/helm/${NS}/k9w-hello/rollback`, { revision: 1 });
  expect(hr.status).toBe(200);
  expect(hr.body).toEqual({ revision: 3 });
  await expect(row(page, "k9w-hello")).toContainText("3");
  const hist = JSON.parse(execFileSync("helm", ["--kubeconfig", process.env.E2E_KUBECONFIG, "-n", NS, "history", "k9w-hello", "-o", "json"], { encoding: "utf8" }));
  expect(hist.map((r) => r.revision)).toEqual([1, 2, 3]);
  await selectRow(page, "k9w-second");
  await page.keyboard.press("Control+d");
  await page.keyboard.type("k9w-second");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`uninstalled release ${NS}/k9w-second`);
  await expect(row(page, "k9w-second")).toHaveCount(0);

  const log = serverLog();
  for (const a of ["helm_rollback", "helm_uninstall"]) {
    expect(log, a).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"${a}"[^\\n]*"outcome":"success"`));
  }
  expect(log).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"delete"[^\\n]*"outcome":"denied"`)); // stepup_required
  expect(log).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"delete"[^\\n]*"name":"lw-delete","outcome":"success"`));
  await signOut(page);
});

test("no console errors and no CSP violations", async () => {
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (401|403)/]);
});
