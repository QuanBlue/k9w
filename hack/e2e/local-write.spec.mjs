// Local mode with --read-only=false --feature-secret-reveal: the viewer's
// writes reach Kubernetes and are refused by RBAC (shown clearly); the admin
// needs a step-up after a recovery-code login and then succeeds.
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import { api, BASE, command, enroll, expectClean, filter, kubectl, kubectlApply, loaded, nextTotp, NS, overviewShots, row, rows, selectRow, serverLog, SHOTS, setYaml, signIn, signOut, title, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), secret: "", recovery: [] };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };
const scoped = { name: env("E2E_SCOPED"), pw: env("E2E_SCOPED_PW"), secret: "", recovery: [] };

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
  kubectl("-n", NS, "delete", "configmap", "lw-edit", "lw-delete", "lw-bulk-1", "lw-bulk-2", "lw-bulk-3", "--ignore-not-found"); // lw-bulk-*: left by a failed run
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
  // A viewer: read-only in the header, and no write hints (the keys still work, and are refused).
  await expect(page.locator(".info")).toContainText(/\[RO\]/);
  await goList("configmaps");
  await expect(page.locator(".menu .ml").filter({ hasText: /^(Edit|Delete)$/ })).toHaveCount(0);

  // Edit: the editor opens (get is allowed), the apply is refused.
  await selectRow(page, "lw-edit");
  await page.keyboard.press("e");
  await expect(page.locator(".editor-host .cm-editor")).toBeVisible();
  // The live object, so that the save carries its resourceVersion.
  const live = (await api(page, "GET", `/api/object/_/v1/configmaps/${NS}/lw-edit?format=yaml`)).body.yaml;
  await setYaml(page, live.replace("mode: original", "mode: viewer"));
  await page.keyboard.press("Control+s");
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText(/apply refused by Kubernetes \(403\)/);
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText(/forbidden/);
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
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText(/secrets/i);
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText(/forbidden|cannot list/i);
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

const OPS = "k9w-e2e-ops"; // fixtures.yaml
const nodeName = () => kubectl("get", "nodes", "-o", "jsonpath={.items[0].metadata.name}").trim();
const unschedulable = (node) => getJson("get", "node", node).spec.unschedulable === true;

test("viewer: a bulk delete is refused row by row, each audited", async () => {
  await page.goto(`${BASE}/ns/${NS}/configmaps`);
  await signIn(page, viewer);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(viewer.secret));
  await loaded(page);
  await filter(page, "lw-");
  await expect(rows(page)).toHaveCount(2);
  const denied = () => serverLog().split("\n").filter((l) => l.includes(`"user":"${viewer.name}"`) && l.includes('"action":"delete"') && l.includes('"outcome":"denied"')).length;
  const before = denied();
  await page.keyboard.press("Control+a");
  await page.keyboard.press("Control+d");
  await expect(dialog()).toContainText("Delete 2 configmaps");
  await page.keyboard.type("2");
  await page.keyboard.press("Enter");
  await expect(dialog()).toContainText("0 of 2 deleted, 2 failed");
  await expect(dialog().locator("li.bulk-failed").first()).toContainText(/refused by Kubernetes \(403\)/);
  await page.keyboard.press("Escape");
  // The refused rows stay marked.
  await expect(title(page)).toContainText("<2 marked>");
  expect(denied() - before).toBe(2);
  expect(kubectl("-n", NS, "get", "cm", "lw-delete", "lw-edit", "-o", "name")).toContain("configmap/lw-delete");
  await signOut(page);
});

test("viewer: node, image, CronJob and rollback writes are refused by RBAC; the rollout history is readable", async () => {
  test.setTimeout(120_000);
  // Two revisions to look at.
  for (const image of ["registry.example.test/k9w/e2e:lw", "busybox:1.36"]) kubectl("-n", OPS, "set", "image", "deploy/ops-web", `main=${image}`);
  const node = nodeName();
  const template = () => JSON.stringify(getJson("-n", OPS, "get", "deploy", "ops-web").spec.template);
  const before = template();
  try {
    await page.goto(`${BASE}/ns/${OPS}/deployments`);
    await signIn(page, viewer);
    await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
    await page.fill("#totp-code", await nextTotp(viewer.secret));
    await loaded(page);
    await expect
      .poll(async () => (await api(page, "GET", `/api/rollout/apps/v1/deployments/${OPS}/ops-web`)).body.revisions?.length ?? 0, { timeout: 30_000 })
      .toBeGreaterThanOrEqual(2);
    await selectRow(page, "ops-web");
    await page.keyboard.press("h");
    await expect(title(page)).toContainText("Rollout history");
    await loaded(page, 2);
    await page.keyboard.press("r");
    await dialog().getByRole("button", { name: "<Rollback>" }).click();
    await expect(flash()).toContainText(/rollback refused by Kubernetes \(403\).*forbidden/);

    for (const [verb, path, body] of [
      ["cordon", `_/v1/nodes/_/${node}`],
      ["image", `apps/v1/deployments/${OPS}/ops-web`, { containers: [{ name: "main", image: "viewer:1" }] }],
      ["trigger", `batch/v1/cronjobs/${OPS}/ops-cron`],
      ["suspend", `batch/v1/cronjobs/${OPS}/ops-cron`],
    ]) {
      const r = await api(page, "POST", `/api/${verb}/${path}`, body ?? {});
      expect(r.status, verb).toBe(403);
      expect(r.body.error.code, verb).toBe("forbidden");
    }
    // A viewer may look at a drain. It is sent only because the plan refuses pods (and a
    // viewer may not cordon either).
    const plan = await api(page, "POST", `/api/drain/_/v1/nodes/_/${node}`, { dryRun: true });
    expect(plan.status).toBe(200);
    expect(plan.body.pods.some((p) => p.action === "refuse")).toBe(true);
    const drain = await api(page, "POST", `/api/drain/_/v1/nodes/_/${node}`, {});
    expect(drain.status).toBe(409);

    expect(unschedulable(node)).toBe(false);
    expect(template()).toBe(before);
    expect(getJson("-n", OPS, "get", "cronjob", "ops-cron").spec.suspend).toBe(false);
    expect(getJson("-n", OPS, "get", "jobs").items).toEqual([]);
    const log = serverLog();
    for (const a of ["rollout_undo", "node_cordon", "set_image", "cronjob_trigger", "cronjob_suspend"]) {
      expect(log, a).toMatch(new RegExp(`"user":"${viewer.name}"[^\\n]*"action":"${a}"[^\\n]*"outcome":"denied"`));
    }
  } finally {
    kubectl("uncordon", node);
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
  const node = nodeName();
  const early = await api(page, "POST", `/api/cordon/_/v1/nodes/_/${node}`, {});
  expect(early.status).toBe(401);
  expect(early.body.error.code).toBe("stepup_required");
  expect(unschedulable(node)).toBe(false);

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

  // The admin may cordon and uncordon, within the same step-up.
  try {
    for (const [verb, want] of [
      ["cordon", true],
      ["uncordon", false],
    ]) {
      const r = await api(page, "POST", `/api/${verb}/_/v1/nodes/_/${node}`, {});
      expect(r.status, verb).toBe(200);
      expect(unschedulable(node), verb).toBe(want);
    }
  } finally {
    kubectl("uncordon", node);
  }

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

// ---- the access table of the primary cluster: a user who is a viewer in one namespace only ----

/** The manifest of the primary cluster's table, as the admin API generates it. */
const manifestOf = (p) => p.evaluate(() => fetch("api/admin/clusters/default/rbac.yaml").then((r) => r.text()));

/** Applies the namespace bindings of a generated manifest (and k9w-edit), as the cluster's administrator would; not the impersonator or the cluster-wide ones. */
function applyAccess(yaml) {
  const docs = yaml.split("\n---\n").filter((d) => /^kind: (RoleBinding|ClusterRole)$/m.test(d) && !/^\s+name: k9w-impersonator$/m.test(d));
  if (docs.length > 0) kubectlApply(docs.join("\n---\n"));
}

async function stepUpIfAsked(p, u) {
  const code = p.locator("#stepup-code");
  await code.waitFor({ state: "visible", timeout: 4000 }).catch(() => {});
  if (await code.isVisible()) {
    await code.fill(await nextTotp(u.secret));
    await expect(code).toHaveCount(0);
  }
}

const accessShot = async (p, name) => {
  for (const [scheme, theme] of [["dark", "k9s"], ["light", "k9w-light"]]) {
    await p.evaluate((t) => (document.documentElement.dataset.theme = t), theme);
    await p.screenshot({ path: `${SHOTS}/access-${name}-${scheme}.png` });
  }
  await p.evaluate(() => (document.documentElement.dataset.theme = "k9s"));
};

test("admin: a bulk delete asks for one step-up over its dialog, then writes every row", async () => {
  test.setTimeout(120_000);
  kubectlApply(["lw-bulk-1", "lw-bulk-2", "lw-bulk-3"].map((n) => `apiVersion: v1\nkind: ConfigMap\nmetadata: {name: ${n}, namespace: ${NS}}`).join("\n---\n"));
  await page.goto(`${BASE}/ns/${NS}/configmaps`);
  await signIn(page, admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  // A recovery code is no step-up.
  await page.getByRole("button", { name: "Use a recovery code" }).click();
  await page.fill("#totp-recovery", admin.recovery[1]);
  await page.press("#totp-recovery", "Enter");
  await loaded(page);
  await filter(page, "lw-bulk-");
  await expect(rows(page)).toHaveCount(3);
  await page.keyboard.press("Control+a");
  await page.keyboard.press("Control+d");
  // The dialog is a chunk of its own, fetched now (keys typed meanwhile are held for it).
  await expect(page.locator("#bulk-confirm")).toBeFocused();
  await page.keyboard.type("3");
  await page.keyboard.press("Enter");
  const su = page.getByRole("dialog").filter({ hasText: "Verify it's you" });
  await expect(su).toBeVisible();
  // The last digit submits the code.
  await page.fill("#stepup-code", await nextTotp(admin.secret));
  await expect(dialog()).toContainText("3 of 3 deleted");
  await expect(su).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(rows(page)).toHaveCount(0);
  for (const n of ["lw-bulk-1", "lw-bulk-2", "lw-bulk-3"]) {
    expect(serverLog()).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"delete"[^\\n]*"name":"${n}"[^\\n]*"outcome":"success"`));
  }
  await signOut(page);
});

test("access table: a viewer in one namespace sees and does only that, an editor writes there, a removed user is refused", async ({ browser }) => {
  test.setTimeout(300_000);
  kubectl("-n", NS, "delete", "configmap", "lw-delete", "lw-delete2", "--ignore-not-found");
  kubectlApply(`apiVersion: v1\nkind: ConfigMap\nmetadata: {name: lw-delete, namespace: ${NS}}\ndata: {a: b}\n---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: lw-delete2, namespace: ${NS}}\ndata: {a: b}\n`);
  const sp = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  const dlg = () => page.locator("[data-modal]");
  let original = null;

  const putTable = async (access) => {
    const r = await api(page, "PUT", "/api/admin/clusters/default", { access });
    expect(r.status, JSON.stringify(r.body)).toBe(200);
    return r.body.cluster;
  };

  try {
    // The admin opens the table of the primary cluster: what the old allowlist gave is there.
    await page.goto(`${BASE}/ns/${NS}/pods`);
    await signIn(page, admin);
    await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
    await page.fill("#totp-code", await nextTotp(admin.secret));
    await loaded(page);
    await command(page, "admin clusters");
    await expect(page).toHaveURL(/\/ns\/_\/admin\/clusters$/);
    await loaded(page, 1);
    original = (await api(page, "GET", "/api/admin/clusters")).body.clusters.find((c) => c.id === "default").access;
    expect(original.map((e) => `${e.subject}:${e.name}:${e.role}:${e.namespaces.length}`)).toEqual(expect.arrayContaining(["group:k9w:viewer:viewer:0", "group:k9w:editor:editor:0"]));
    await row(page, "default (primary)").click();
    await expect(rows(page).first().getByRole("button", { name: "edit", exact: true })).toBeVisible();
    await page.keyboard.press("x");
    await expect(dlg()).toContainText("Edit cluster default");
    await expect(dlg().getByRole("tab", { name: /Access/ })).toHaveAttribute("aria-selected", "true");
    const acRows = dlg().locator("fieldset.ac-row");
    // assess-1 D4: the k9w:super-admin row is the first, editable but not removable (without it k9w:super-admin is admin everywhere).
    await expect(acRows.first()).toContainText("k9w:super-admin");
    await expect(dlg().getByRole("button", { name: "edit row 1", exact: true })).toBeVisible();
    await expect(dlg().getByRole("button", { name: "remove row 1", exact: true })).toHaveCount(0);
    // assess-1 D3: a row on all namespaces is warned about.
    await expect(dlg().locator('.cl-warn[role="note"]')).toContainText("k9w:editor (editor)");

    // k9w:viewer no longer grants anything: remove its row. Add the scoped user as a viewer of the e2e namespace only.
    const n = await acRows.count();
    await acRows.filter({ hasText: "k9w:viewer" }).getByRole("button", { name: /^remove row / }).click();
    await dlg().getByRole("button", { name: "<Add entry>" }).click();
    const last = n; // rows are n-1 after the removal, the new one is the last: row n
    await expect(acRows).toHaveCount(n);
    // A new row has no namespace until some are given (assess-1 D3).
    await expect(dlg().getByLabel(`row ${last} scope: no namespace`)).toBeVisible();
    await dlg().getByLabel(`row ${last} name`).fill(scoped.name);
    await dlg().getByLabel(`row ${last} add namespace`).fill(NS);
    // The namespaces are suggested in k9w's own list (not the browser's); Esc closes it, not the dialog.
    const suggest = page.getByRole("listbox", { name: "Suggestions" });
    await expect(suggest.getByRole("option", { name: NS, exact: true })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(suggest).toHaveCount(0);
    await expect(dlg()).toContainText("Edit cluster default");
    await page.keyboard.press("Enter");
    await expect(dlg().locator(".ac-chip")).toContainText(NS);
    await accessShot(page, "dialog");
    // A bad namespace is refused before it is sent.
    await dlg().getByLabel(`row ${last} add namespace`).fill("Bad_NS");
    await dlg().getByRole("button", { name: "<s> Save" }).click();
    await expect(dlg().locator(".cl-err")).toContainText(/namespace "Bad_NS"/);
    await dlg().getByLabel(`row ${last} add namespace`).fill("");
    await dlg().getByRole("button", { name: "<s> Save" }).click();
    await stepUpIfAsked(page, admin);
    await expect(page.locator(".flash").first()).toContainText("access to default saved");

    // The manifest is out of date: it opens over the table, with the instruction and the generated bindings.
    await expect(dlg()).toContainText("RBAC manifest is out of date");
    await expect(dlg().locator(".rbac-yaml")).toContainText("k9w:ns:" + NS + ":viewer", { timeout: 10_000 });
    await expect(dlg()).toContainText("kubectl apply -f k9w-rbac-default.yaml");
    await accessShot(page, "manifest-out-of-date");
    const y = await manifestOf(page);
    expect(y).toContain("name: k9w-ns-viewer");
    expect(y).toContain(`namespace: ${NS}`);
    expect(y).toContain("k9w:ns:" + NS + ":viewer");
    applyAccess(y);
    await dlg().getByRole("button", { name: "<Applied>" }).click();
    await stepUpIfAsked(page, admin);
    await expect(dlg()).toHaveCount(0);
    await expect(rows(page).first()).toContainText("ok");
    await expect(page.locator(".cl-stale")).toHaveCount(0);

    // The scoped user: first login, then only the one namespace.
    await sp.goto(`${BASE}/`);
    await signIn(sp, scoped);
    await enroll(sp, scoped);
    // It opens on the overview, counted over its namespace only: no other namespace, no nodes block (no RBAC on nodes).
    await expect(sp).toHaveURL(/\/ns\/_\/overview$/);
    await expect(title(sp)).toContainText("your namespaces");
    await expect(sp.locator("dl.info")).toContainText(`viewer in ${NS}`);
    const ovBlock = (id) => sp.locator(`[data-block="${id}"]`);
    await expect(ovBlock("namespaces")).toContainText(NS, { timeout: 30_000 });
    await expect(ovBlock("cluster")).toHaveCount(0);
    // The tiles count its pods; no node, CPU or memory tile without the nodes.
    await expect(sp.locator(".ov-kpis [data-kpi=pods]")).toBeVisible();
    await expect(sp.locator(".ov-kpis [data-kpi=nodes], .ov-kpis [data-kpi=cpu], .ov-kpis [data-kpi=mem]")).toHaveCount(0);
    expect(await sp.locator("#main-grid").innerText()).not.toMatch(/kube-system|local-path-storage/);
    const ov = await api(sp, "GET", "/api/overview");
    expect(ov.status).toBe(200);
    expect(ov.body.limited).toBe(true);
    expect(ov.body.cluster ?? null).toBeNull();
    expect([...new Set((ov.body.namespaces ?? []).map((r) => r.name))]).toEqual([NS]);
    for (const it of ov.body.attention ?? []) expect(it.namespace).toBe(NS);
    for (const g of ov.body.events ?? []) expect(g.object?.namespace ?? NS).toBe(NS);
    for (const c of ov.body.changes ?? []) expect(c.namespace).toBe(NS);
    // The pod counts are those of its namespace: as many as the namespace row's.
    expect(ov.body.pods.total).toBeGreaterThanOrEqual(ov.body.namespaces[0].pods);
    expect(ov.body.warningTimeline).toHaveLength(12);
    // No nodes: three cards, Needs attention at full height on the left, no empty slot.
    const [att, nsb, ev] = [await ovBlock("attention").boundingBox(), await ovBlock("namespaces").boundingBox(), await ovBlock("events").boundingBox()];
    expect(att.height).toBeGreaterThan(nsb.height + ev.height);
    expect(ev.y).toBeGreaterThan(nsb.y + nsb.height - 1);
    await overviewShots(sp, "viewer-namespace", { detail: "namespaces" });
    // Its pods, by the namespaces block.
    await sp.keyboard.press("2");
    await filter(sp, `^${NS}\\s`); // the filter matches the row's cells joined by spaces
    await sp.keyboard.press("Enter");
    await expect(sp).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
    await expect(title(sp)).toContainText(`(${NS})`);
    await loaded(sp);
    expect(await sp.locator("#main-grid .tbody [role=row] [role=gridcell]:first-child").allInnerTexts()).toContain("multi");
    const nsList = await api(sp, "GET", "/api/namespaces");
    expect(nsList.body.namespaces).toEqual([NS]);
    // The Namespaces page lists its namespaces too: the cluster refuses the list, k9w reads each one.
    await command(sp, "ns");
    await expect(sp).toHaveURL(/\/namespaces$/);
    await expect(sp.locator("#main-grid .tbody [role=row] [role=gridcell]:first-child")).toHaveText([NS]);
    await xshot(sp, "access-own-namespaces");
    const me = await api(sp, "GET", "/api/me");
    expect(me.body.access).toMatchObject({ role: "viewer", all: false, namespaces: [NS] });
    expect(me.body.groups).toEqual(["k9w:viewer"]); // the account's own groups; none of them is impersonated
    // Another namespace is refused by the cluster, and the picker does not offer it (nor "all").
    await command(sp, "pods kube-system");
    await expect(sp.locator(".banner.err, .view-problem.vp-err, .flash").first()).toContainText(/403|forbidden/i, { timeout: 15_000 });
    await xshot(sp, "access-other-namespace");
    await command(sp, `pulses`);
    // The dashboard is a chunk of its own: a key pressed before it is on the screen does nothing.
    await expect(sp.locator("#main-grid.pulses-grid")).toBeFocused();
    await sp.keyboard.press("n");
    const picker = sp.locator("[data-modal], .menu-backdrop").last();
    await expect(picker).toContainText(NS);
    await expect(picker).not.toContainText("kube-system");
    await expect(picker).not.toContainText("all namespaces");
    await sp.keyboard.press("Escape");
    // A write in its own namespace is sent and refused: a viewer.
    await sp.goto(`${BASE}/ns/${NS}/configmaps`);
    await expect(title(sp)).toContainText(`(${NS})`);
    await loaded(sp);
    await selectRow(sp, "lw-delete");
    await sp.keyboard.press("Control+d");
    await sp.keyboard.type("lw-delete");
    await sp.keyboard.press("Enter");
    await expect(sp.locator(".flash").first()).toContainText(/delete refused by Kubernetes \(403\).*forbidden/);
    expect(kubectl("-n", NS, "get", "cm", "lw-delete", "-o", "name").trim()).toBe("configmap/lw-delete");

    // Editor in the namespace: the table changes, the new manifest is applied, and the same write goes through.
    const keep = original.filter((e) => !(e.subject === "group" && e.name === "k9w:viewer"));
    const asEditor = [...keep, { subject: "user", name: scoped.name, role: "editor", namespaces: [NS] }];
    const c1 = await putTable(asEditor);
    expect(c1.rbacStale).toBe(true);
    const y2 = await manifestOf(page);
    expect(y2).toContain("name: k9w-ns-editor-edit");
    applyAccess(y2);
    expect((await api(page, "POST", "/api/admin/clusters/default/rbac-applied", {})).status).toBe(200);
    // Gaining rights ended the user's session: signing in again shows them.
    await sp.reload();
    await signIn(sp, scoped);
    await expect(sp.locator(".auth-title")).toHaveText("Two-factor verification");
    await sp.fill("#totp-code", await nextTotp(scoped.secret));
    await expect(sp.locator("dl.info")).toContainText(`editor in ${NS}`);
    await loaded(sp);
    await selectRow(sp, "lw-delete");
    await sp.keyboard.press("Control+d");
    await sp.keyboard.type("lw-delete");
    await sp.keyboard.press("Enter");
    await expect(sp.locator(".flash").first()).toContainText(`deleted ConfigMap ${NS}/lw-delete`);
    expect(kubectl("-n", NS, "get", "cm", "lw-delete", "--ignore-not-found", "-o", "name").trim()).toBe("");
    // ... but only there: another namespace is still refused.
    const other = await api(sp, "DELETE", "/api/object/_/v1/configmaps/kube-system/kube-proxy");
    expect(other.status).toBe(403);

    // The admin sees everything, always.
    await command(page, "pods kube-system");
    await expect(title(page)).toContainText("(kube-system)");
    await loaded(page);

    // Removed from the table: the cluster is refused, not offered, and the page says so.
    await putTable(keep);
    const gone = await api(sp, "GET", "/api/namespaces");
    expect(gone.status).toBe(403);
    expect(gone.body.error.code).toBe("cluster_forbidden");
    expect((await api(sp, "GET", "/api/clusters")).body.clusters).toEqual([]);
    await sp.reload();
    await expect(sp.locator(".cluster-missing")).toContainText(`${scoped.name}: you have no access to cluster "default"`);
    await xshot(sp, "access-none");
    // The admin still sees every namespace, and the listed table has no entry of the removed user.
    const adm = await api(page, "GET", "/api/clusters");
    expect(adm.body.clusters.find((c) => c.id === "default")).toMatchObject({ role: "admin", all: true });
    const log = serverLog();
    expect(log).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"cluster_access_update"[^\\n]*"outcome":"success"`));
    expect(log).toMatch(new RegExp(`"action":"cluster_access_update"[^\\n]*user:${scoped.name}=editor/${NS}`));
    expect(log).toMatch(new RegExp(`"action":"cluster_rbac_applied"`));
  } finally {
    // Back to what it was: the table, the bindings the test applied, the config maps.
    if (original) {
      const r = await api(page, "PUT", "/api/admin/clusters/default", { access: original }).catch(() => null);
      if (r?.status === 200) await api(page, "POST", "/api/admin/clusters/default/rbac-applied", {}).catch(() => null);
    }
    kubectl("-n", NS, "delete", "rolebinding", "-l", "app.kubernetes.io/managed-by=k9w-access", "--ignore-not-found");
    kubectl("delete", "clusterrole", "k9w-edit", "--ignore-not-found");
    kubectl("-n", NS, "delete", "configmap", "lw-delete", "lw-delete2", "--ignore-not-found");
    await sp.close();
  }
  const back = (await api(page, "GET", "/api/admin/clusters")).body.clusters.find((c) => c.id === "default");
  expect(back.access).toEqual(original);
  expect(back.rbacStale).toBe(false);
  await signOut(page);
});

test("user guide by role: a viewer, an editor and a super-admin see different contents (screenshots, dark)", async ({ browser }) => {
  test.setTimeout(240_000);
  // An editor of its own: the k9w:editor row of the primary cluster gives all namespaces.
  const editor = { name: "e2e-guide-editor", pw: `birch-meadow-${Date.now()}`, secret: "", recovery: [] };
  const cli = (args, input) => execFileSync(env("E2E_BIN"), ["user", ...args, "--users-file", env("E2E_USERS_FILE")], { input, stdio: "pipe" });
  cli(["add", editor.name, "--group", "k9w:editor", "--password"], `${editor.pw}\n`);
  const open = async (u, first) => {
    const pg = await browser.newPage({ viewport: { width: 1400, height: 820 }, colorScheme: "dark" });
    await pg.goto(`${BASE}/ns/${NS}/pods`);
    await signIn(pg, u);
    if (first) await enroll(pg, u);
    else {
      await expect(pg.locator(".auth-title")).toHaveText("Two-factor verification");
      await pg.fill("#totp-code", await nextTotp(u.secret));
    }
    // Signed in: the list need not load (the access-table test may have left the viewer no namespace).
    await expect(pg.locator(".auth-title")).toHaveCount(0);
    await expect(title(pg)).toBeVisible();
    // The page may still be settling after the sign-in and miss a key: ask again until the prompt opens.
    await expect(async () => {
      await pg.keyboard.press(":");
      await expect(pg.locator(".prompt input")).toBeFocused({ timeout: 2000 });
    }).toPass({ timeout: 30_000 });
    await pg.keyboard.type("guide");
    await pg.keyboard.press("Enter");
    const guide = pg.locator(".dialog-guide");
    await expect(guide).toBeVisible();
    const titles = await guide.locator(".guide-toc-item:not(.guide-toc-child) .guide-toc-title").allInnerTexts();
    return { pg, guide, titles };
  };
  const shown = {};
  try {
    for (const [who, u, first] of [["viewer", viewer, false], ["editor", editor, true], ["super-admin", admin, false]]) {
      const { pg, guide, titles } = await open(u, first);
      shown[who] = { pg, guide, titles };
      await xshot(pg, `guide-${who}-dark`);
    }
    const { viewer: v, editor: e, "super-admin": s } = shown;
    // The console is in the super-admin's contents only; sections are numbered as shown.
    expect(s.titles).toContain("Admin console");
    expect(v.titles).not.toContain("Admin console");
    expect(e.titles).not.toContain("Admin console");
    expect(v.titles.length).toBeLessThan(s.titles.length);
    // The note names the role; this server has the shell and port forwarding off.
    await expect(v.guide.locator(".guide-hidden")).toContainText("(viewer)");
    await expect(e.guide.locator(".guide-hidden")).toContainText("(editor)");
    await expect(s.guide.locator(".guide-hidden")).toHaveText("Some parts are hidden: they are off on this server.");
    // Key rows: the scale row of Lists for those who write only.
    for (const x of [v, e, s]) await x.pg.keyboard.press("3");
    await expect(v.guide.locator(".guide-body")).not.toContainText("Workloads: scale");
    await expect(e.guide.locator(".guide-body")).toContainText("Workloads: scale");
    await expect(s.guide.locator(".guide-body")).toContainText("Workloads: scale");
    // The search finds only what is shown: Helm uninstall needs Secrets and writes.
    for (const x of [v, s]) {
      await x.pg.keyboard.press("/");
      await x.pg.keyboard.type("uninstall");
    }
    await expect(v.guide.locator(".guide-count")).toHaveText("no match");
    await expect(s.guide.locator(".guide-count")).toHaveText(/^0\/\d+$/);
  } finally {
    for (const x of Object.values(shown)) await x.pg.close();
    try {
      cli(["delete", editor.name]);
    } catch {
      // already gone
    }
  }
});

test("no console errors and no CSP violations", async () => {
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (401|403|409)/]);
});
