// Navigation between related objects (dev mode, read-only): the xray tree, jump to owner,
// the instances of a CRD and the Jobs of a CronJob.
import { expect, test } from "@playwright/test";
import { BASE, command, expectClean, grid, loaded, names, NS, row, rows, selectRow, title, trackCsp, watch, xshot } from "./lib.mjs";
import { applyNavFixtures, NAV, NAV_SECRET } from "./nav-fixtures.mjs";

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  applyNavFixtures();
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

const line = (text) => rows(page).filter({ hasText: text });
const selected = () => page.locator('#main-grid .tbody [role=row][aria-selected="true"]');

test("shift-x shows a deployment down to its containers and what it uses, by name only", async () => {
  await page.goto(`${BASE}/ns/${NAV}/deployments`);
  await loaded(page, 2);
  await selectRow(page, "nav-web");
  await page.keyboard.press("Shift+X");
  await expect(page).toHaveURL(new RegExp(`/ns/${NAV}/deployments/nav-web/xray$`));
  await expect(title(page)).toContainText(`XRay(${NAV}/nav-web)`);
  await expect(line("nav-conf")).toContainText("ConfigMap");
  await expect(line("nav-secret")).toContainText("Secret");
  await expect(line("nav-sa")).toContainText("ServiceAccount");
  await expect(line("ReplicaSet")).toHaveCount(1);
  await expect(line("└─ nav-web-").first()).toContainText("ReplicaSet");
  await expect(line("Container")).toContainText("main");
  await expect(line("Container")).toContainText("busybox:1.36");
  await expect(line("Node")).toContainText("Ready");
  await expect(line("nav-svc")).toContainText("Service");
  await expect(line("nav-svc")).toContainText("ClusterIP");
  // Healthy workloads stay normal (st-ok) and passive refs stay dim (st-done), never warning orange.
  await expect(line("Deployment").first()).toHaveClass(/\bst-ok\b/);
  await expect(line("ReplicaSet").first()).toHaveClass(/\bst-ok\b/);
  await expect(line("nav-sa")).toHaveClass(/\bst-done\b/);
  await expect(line("nav-conf")).toHaveClass(/\bst-done\b/);
  await xshot(page, "xray");

  // Enter on the Node line opens its describe; Esc returns.
  await line("Node").first().click();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/ns\/_\/nodes\/[^/]+\/describe$/);
  await page.keyboard.press("Escape");
  await expect(selected()).toContainText("Node");

  // Enter on the Service line opens its describe; Esc returns.
  await line("nav-svc").click();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NAV}/services/nav-svc/describe$`));
  await page.keyboard.press("Escape");
  await expect(selected()).toContainText("nav-svc");

  // Enter on the pod opens its containers; Esc comes back to the same line.
  await line("Pod").first().click();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/pods\/nav-web-[^/]+\/containers$/);
  await page.keyboard.press("Escape");
  await expect(selected()).toContainText("Pod");

  // The Secret's line opens its describe, which shows no value.
  await line("nav-secret").click();
  await page.keyboard.press("d");
  await expect(page).toHaveURL(new RegExp(`/ns/${NAV}/secrets/nav-secret/describe$`));
  await expect(page.locator("body")).toContainText("TOKEN");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText(`Deployments(${NAV})`);
  expect(w.received.some((t) => t.includes(NAV_SECRET))).toBe(false);
});

test(":xray deploy shows every deployment, and a workload without pods keeps what its template uses", async () => {
  await command(page, `xray deploy ${NAV}`);
  await expect(page).toHaveURL(new RegExp(`/ns/${NAV}/k9w-xray/deployments$`));
  await expect(line("nav-data")).toContainText("PersistentVolumeClaim");
  await expect(line("nav-web").first()).toContainText("Deployment");
  await expect(line("nav-idle")).toContainText("0/0 ready");
  // A header click cannot break the tree.
  const before = await names(page);
  await page.locator("#main-grid [role=columnheader]", { hasText: "KIND" }).click();
  expect(await names(page)).toEqual(before);
  await command(page, "xray secrets");
  await expect(page.locator(".flash")).toContainText("no xray for secrets");
});

test("shift-x on a pod shows its owner chain, Node, Service, image/restarts, and crashy failure details", async () => {
  await page.goto(`${BASE}/ns/${NAV}/pods?filter=nav-web`);
  await loaded(page);
  await grid(page).focus();
  await page.keyboard.press("Shift+X");
  await expect(page).toHaveURL(new RegExp(`/ns/${NAV}/pods/nav-web-[^/]+/xray$`));
  // Owner chain above the focused pod: Deployment -> ReplicaSet -> Pod.
  await expect(line("Deployment").first()).toContainText("nav-web");
  await expect(line("ReplicaSet").first()).toContainText("nav-web-");
  await expect(selected()).toContainText("Pod");
  await expect(line("Container")).toContainText("busybox:1.36");
  await expect(line("Container").locator("[role=gridcell]").nth(3)).toHaveText(/^\d+$/);
  await expect(line("Node")).toContainText("Ready");
  await expect(line("nav-svc")).toContainText("Service");

  // Enter on ancestor Deployment opens its describe; Esc returns.
  await line("Deployment").first().click();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NAV}/deployments/nav-web/describe$`));
  await page.keyboard.press("Escape");
  await expect(selected()).toContainText("Deployment");

  // Crash-looping pod shows its failure reason, image, and restart count (> 0).
  await page.goto(`${BASE}/ns/${NS}/pods/crashy/xray`);
  await expect(title(page)).toContainText(`XRay(${NS}/crashy)`);
  await expect(line("Container")).toContainText(/CrashLoopBackOff|Error/, { timeout: 30_000 });
  await expect(line("Container")).toContainText("busybox:1.36");
  await expect(line("Container").locator("[role=gridcell]").nth(3)).toHaveText(/^[1-9]\d*$/);
  await expect(line("Container")).toHaveClass(/\bst-err\b/);
  await expect(line("Node")).toContainText("Ready");
});

test("shift-j walks from a pod to its ReplicaSet and Deployment, and Esc walks back", async () => {
  await page.goto(`${BASE}/ns/${NAV}/pods?filter=nav-web`);
  await loaded(page);
  await grid(page).focus();
  const pod = (await names(page)).find((n) => n.startsWith("nav-web-"));
  await page.keyboard.press("Shift+J");
  await expect(title(page)).toContainText(`ReplicaSets(${NAV})`);
  await expect(selected()).toContainText("nav-web-");
  await page.keyboard.press("Shift+J");
  await expect(title(page)).toContainText(`Deployments(${NAV})`);
  await expect(selected().locator("[role=gridcell]").first()).toHaveText("nav-web");
  await page.keyboard.press("Shift+J");
  await expect(page.locator(".flash")).toContainText("has no owner");
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText("ReplicaSets");
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText("Pods");
  await expect(selected()).toContainText(pod);
});

test("Enter on a CustomResourceDefinition lists its objects", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "crd");
  await loaded(page);
  await selectRow(page, "widgets.stable.example.com");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/widgets$`));
  await expect(row(page, "w1")).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText("CustomResourceDefinitions");
});

test("Enter on a CronJob lists the Jobs it controls, then their pods", async () => {
  await page.goto(`${BASE}/ns/${NAV}/cronjobs`);
  await loaded(page);
  await selectRow(page, "nav-cron");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NAV}/cronjobs/nav-cron/jobs$`));
  await expect(title(page)).toContainText("<cronjob:nav-cron>");
  await expect(row(page, "nav-run")).toHaveCount(1);
  await expect(row(page, "nav-other")).toHaveCount(0);
  await grid(page).focus();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NAV}/jobs/nav-run/pods$`));
  await expect(line("nav-run-")).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(row(page, "nav-run")).toHaveCount(1);

  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help").first()).toContainText("Jump to owner");
  await page.keyboard.press("Escape");
});

test("nothing on the console and no CSP violation", async () => {
  await expectClean(page, w);
});
