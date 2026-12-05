// Dev mode with --read-only=false: marked rows and bulk actions (space, ctrl-space,
// ctrl-a, ctrl-\), the typed count, a row that fails while the others succeed, and
// the propagation choice of delete.
import { expect, test } from "@playwright/test";
import { BASE, choose, expectClean, filter, kubectl, kubectlApply, loaded, NS, row, rows, selectRow, serverLog, title, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const CMS = ["bulk-a", "bulk-b", "bulk-c", "bulk-d", "bulk-e", "bulk-f", "bulk-g"];
const DEPLOYS = ["bulk-dep-1", "bulk-dep-2"];
const deploy = (name) => `
apiVersion: apps/v1
kind: Deployment
metadata: {name: ${name}, namespace: ${NS}, labels: {k9w-bulk: "1"}}
spec:
  replicas: 1
  selector: {matchLabels: {app: ${name}}}
  template:
    metadata: {labels: {app: ${name}}}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
      - {name: main, image: busybox:1.36, command: ["sh", "-c", "sleep 1000000"]}
`;
const OBJECTS = [
  ...CMS.map((n) => `
apiVersion: v1
kind: ConfigMap
metadata: {name: ${n}, namespace: ${NS}, labels: {k9w-bulk: "1"}}
data: {a: b}
`),
  ...DEPLOYS.map(deploy),
  deploy("bulk-orphan"),
].join("---");

const cleanup = () => kubectl("-n", NS, "delete", "configmap,deployment,replicaset", "-l", "k9w-bulk=1", "--ignore-not-found", "--wait=false");
const exists = (kind) => (name) => kubectl("-n", NS, "get", kind, name, "--ignore-not-found", "-o", "name").trim() !== "";
const cmExists = exists("configmap");

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  cleanup();
  kubectl("-n", NS, "delete", "pod,replicaset", "-l", "app=bulk-orphan", "--ignore-not-found");
  kubectlApply(OBJECTS);
  // The orphan check needs the ReplicaSet of the deployment.
  kubectl("-n", NS, "rollout", "status", "deploy/bulk-orphan", "--timeout=120s");
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => {
  cleanup();
  kubectl("-n", NS, "delete", "replicaset", "-l", "app=bulk-orphan", "--ignore-not-found", "--wait=false");
  await page?.close();
});

const dialog = () => page.locator("[data-modal]");
const marked = () => page.locator("#main-grid .tbody [role=row][data-marked]");
const flash = () => page.locator(".flash").first();
const auditLines = (action, name) =>
  serverLog()
    .split("\n")
    .filter((l) => l.includes(`"action":"${action}"`) && l.includes(`"name":"${name}"`));

async function goList(resource, text) {
  await page.goto(`${BASE}/ns/${NS}/${resource}`);
  await expect(title(page)).toContainText(`(${NS})`);
  await loaded(page);
  if (text) await filter(page, text);
}

test("marking: space, ranges, all shown, clear; a filter keeps the marks", async () => {
  await goList("configmaps", "bulk-");
  await expect(rows(page)).toHaveCount(CMS.length);
  await row(page, "bulk-a").click();
  await page.keyboard.press(" ");
  await expect(marked()).toHaveCount(1);
  await expect(title(page)).toContainText("<1 marked>");
  await page.keyboard.press("j");
  await page.keyboard.press("j");
  await page.keyboard.press("Control+ ");
  await expect(marked()).toHaveCount(3);
  await page.keyboard.press("Control+\\");
  await expect(marked()).toHaveCount(0);
  await expect(title(page)).not.toContainText("marked");
  await page.keyboard.press("Control+a");
  await expect(marked()).toHaveCount(CMS.length);
  await filter(page, "bulk-a");
  await expect(title(page)).toContainText(`<${CMS.length} marked>`);
  await xshot(page, "bulk-marked");
  // Esc clears the filter first, then the marks, and does not leave the list.
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText(`<${CMS.length} marked>`);
  await page.keyboard.press("Escape");
  await expect(title(page)).not.toContainText("marked");
  await expect(title(page)).toContainText(`(${NS})`);
});

test("bulk delete: typed count, Esc and a click outside cancel, a failed row is reported and the others are deleted", async () => {
  await goList("configmaps", "bulk-");
  await expect(rows(page)).toHaveCount(CMS.length);
  for (const name of ["bulk-a", "bulk-b", "bulk-c"]) {
    await row(page, name).click();
    await page.keyboard.press(" ");
  }
  await page.keyboard.press("Control+d");
  await expect(dialog()).toContainText("Delete 3 configmaps");
  await expect(dialog()).toContainText(`1 namespace(s): ${NS} (3)`);
  await expect(dialog().locator(".bulk-list li")).toHaveText([`${NS}/bulk-a`, `${NS}/bulk-b`, `${NS}/bulk-c`]);
  const ok = dialog().getByRole("button", { name: "<Delete>" });
  await expect(ok).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  await page.keyboard.press("Control+d");
  await page.mouse.click(5, 400);
  await expect(dialog()).toHaveCount(0);
  expect(["bulk-a", "bulk-b", "bulk-c"].every(cmExists)).toBe(true);

  await page.keyboard.press("Control+d");
  await page.keyboard.type("2");
  await expect(ok).toBeDisabled();
  await page.keyboard.press("Backspace");
  await page.keyboard.type("3");
  await expect(ok).toBeEnabled();
  // One goes away behind the dialog: its row fails, the others go on.
  kubectl("-n", NS, "delete", "configmap", "bulk-b", "--wait=true");
  await xshot(page, "bulk-confirm");
  await page.keyboard.press("Enter");
  await expect(dialog()).toContainText("2 of 3 deleted, 1 failed");
  await expect(dialog().locator("li.bulk-done")).toHaveCount(2);
  await expect(dialog().locator("li.bulk-failed")).toContainText(`${NS}/bulk-b`);
  await xshot(page, "bulk-result");
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  await expect.poll(() => ["bulk-a", "bulk-c"].some(cmExists)).toBe(false);
  expect(cmExists("bulk-d")).toBe(true);
  await expect(marked()).toHaveCount(0);
  // One audit line per object, the failed one too.
  for (const name of ["bulk-a", "bulk-c"]) expect(auditLines("delete", name).filter((l) => l.includes('"outcome":"success"'))).toHaveLength(1);
  expect(auditLines("delete", "bulk-b").filter((l) => l.includes('"outcome":"failure"'))).toHaveLength(1);
});

test("bulk scale and restart act on every marked deployment", async () => {
  await goList("deployments", "bulk-dep");
  await expect(rows(page)).toHaveCount(DEPLOYS.length);
  await page.keyboard.press("Control+a");
  await page.keyboard.press("s");
  await expect(dialog()).toContainText("Scale 2 deployments");
  await expect(dialog().locator("#bulk-confirm")).toHaveCount(0); // two rows: no typing
  await page.keyboard.type("0");
  await page.keyboard.press("Enter");
  await expect(dialog()).toContainText("2 of 2 scaled");
  await page.keyboard.press("Escape");
  for (const d of DEPLOYS) await expect.poll(() => kubectl("-n", NS, "get", "deploy", d, "-o", "jsonpath={.spec.replicas}")).toBe("0");

  await expect(marked()).toHaveCount(0);
  await page.keyboard.press("Control+a");
  await page.keyboard.press("r");
  await expect(dialog()).toContainText("Restart 2 deployments");
  await expect(dialog().getByRole("button", { name: "<Cancel>" })).toBeFocused();
  await dialog().getByRole("button", { name: "<Restart>" }).click();
  await expect(dialog()).toContainText("2 of 2 restarted");
  await page.keyboard.press("Escape");
  for (const d of DEPLOYS) expect(kubectl("-n", NS, "get", "deploy", d, "-o", "jsonpath={.spec.template.metadata.annotations}")).toContain("restartedAt");

  // A key that acts on one object only says so.
  await page.keyboard.press("Control+a");
  await page.keyboard.press("i");
  await expect(flash()).toContainText("acts on one row");
  await expect(dialog()).toHaveCount(0);
});

test("a system namespace asks for the typed count", async () => {
  await page.goto(`${BASE}/ns/kube-system/configmaps`);
  await expect(title(page)).toContainText("(kube-system)");
  await loaded(page);
  await page.keyboard.press(" ");
  await page.keyboard.press("Control+d");
  await expect(dialog()).toContainText("System or protected namespaces: kube-system");
  await expect(dialog().getByRole("button", { name: "<Delete>" })).toBeDisabled();
  await page.keyboard.press("Escape");
});

test("delete with orphan propagation leaves the ReplicaSet; the audit line says so", async () => {
  await goList("deployments");
  await selectRow(page, "bulk-orphan");
  const rs = () => kubectl("-n", NS, "get", "replicaset", "-l", "app=bulk-orphan", "-o", "name").trim();
  expect(rs()).not.toBe("");
  await page.keyboard.press("Control+d");
  await expect(dialog()).toContainText("Dependents are deleted in the background.");
  // The propagation dropdown by the keyboard: Esc closes its list, not the dialog.
  const prop = dialog().locator("#propagation");
  await prop.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("listbox", { name: "Choices" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("listbox")).toHaveCount(0);
  await expect(dialog()).toContainText("Dependents are deleted in the background.");
  await expect(prop).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("j");
  await page.keyboard.press("j");
  await page.keyboard.press("Enter");
  await expect(prop).toHaveAttribute("data-value", "Orphan");
  await choose(prop, "Foreground");
  await choose(prop, "Orphan");
  await expect(dialog()).toContainText("left running, without an owner");
  await dialog().locator("#confirm-name").fill("bulk-orphan");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`deleted Deployment ${NS}/bulk-orphan`);
  await expect.poll(() => exists("deployment")("bulk-orphan")).toBe(false);
  await expect.poll(rs).not.toBe("");
  await expect.poll(() => kubectl("-n", NS, "get", "replicaset", "-l", "app=bulk-orphan", "-o", "jsonpath={.items[0].metadata.ownerReferences}")).toBe("");
  expect(auditLines("delete", "bulk-orphan").join("\n")).toContain("propagation=Orphan");
});

test("no console errors and no CSP violations", async () => {
  // The browser logs the refused row (404) by itself.
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of 404/]);
});
