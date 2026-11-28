// Dev mode with --read-only=false --feature-secret-reveal: the Helm release
// view (list, history, manifest, notes, values, rollback, uninstall), checked
// against the helm CLI. run.sh installs the releases w9s-hello (two revisions,
// the first one with a fake password) and w9s-second from hack/e2e/charts/hello.
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import { api, BASE, command, expectClean, headers, kubectl, loaded, NS, row, rows, selectRow, serverLog, SHOTS, title, trackCsp, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const PW = "e2e-helm-pw-Hx4Kp"; // set by run.sh; also in its LEAKS list
const helm = (...args) => execFileSync("helm", ["--kubeconfig", process.env.E2E_KUBECONFIG, "-n", NS, ...args], { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
const helmJson = (...args) => JSON.parse(helm(...args, "-o", "json"));
const hshot = (name) => page.screenshot({ path: `${SHOTS}/helm-${name}.png` });

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

const dialog = () => page.locator("[data-modal]");
const flash = () => page.locator(".flash").first();
const textView = () => page.locator(".text-view");

async function goList(min = 1) {
  await page.goto(`${BASE}/ns/${NS}/helm`);
  await expect(title(page)).toContainText("(" + NS + ")");
  await loaded(page, min);
}

test("the fixtures are what the specs expect", () => {
  const rel = Object.fromEntries(helmJson("list").map((r) => [r.name, r]));
  expect(rel["w9s-hello"].revision).toBe("2");
  expect(rel["w9s-second"].revision).toBe("1");
});

test(":helm lists the latest revision of each release; aliases work; hints show the Helm keys", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "theme k9s");
  await command(page, "charts");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/helm$`));
  await loaded(page, 2);
  await command(page, "chart");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/helm$`));
  await goList(2);
  await expect(title(page)).toContainText("Helm");
  expect(await headers(page)).toEqual(expect.arrayContaining(["NAME", "REVISION", "STATUS", "CHART", "APP VERSION", "AGE"]));
  const hello = row(page, "w9s-hello");
  await expect(hello).toHaveCount(1);
  for (const cell of ["2", "deployed", "hello-0.1.0", "1.0"]) await expect(hello).toContainText(cell);
  await expect(rows(page).filter({ hasText: "w9s-hello" })).toHaveCount(1); // one row for two revisions
  const hints = await page.locator(".menu .ml").allInnerTexts();
  for (const k of ["Values", "History", "Uninstall", "Notes", "Manifest"]) expect(hints).toContain(k);
  await hshot("list");
  const log = serverLog();
  expect(log).not.toContain("helm_values"); // nothing was revealed yet
});

test("the list follows the helm CLI live", async () => {
  await goList(2);
  helm("install", "w9s-live", "charts/hello");
  await expect(row(page, "w9s-live")).toHaveCount(1);
  helm("upgrade", "w9s-live", "charts/hello", "--set", "greeting=again");
  await expect(row(page, "w9s-live")).toContainText("2");
  helm("uninstall", "w9s-live");
  await expect(row(page, "w9s-live")).toHaveCount(0);
});

test("r opens the history, newest first; the table has the helm history columns", async () => {
  await goList();
  await selectRow(page, "w9s-hello");
  await page.keyboard.press("r");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/helm/w9s-hello/history$`));
  await expect(title(page)).toContainText("History");
  await loaded(page, 2);
  const cols = (await headers(page)).map((h) => h.replace(/[↑↓]/g, "").trim());
  expect(cols).toEqual(["REVISION", "UPDATED", "STATUS", "CHART", "APP VERSION", "DESCRIPTION"]);
  const first = rows(page).first();
  await expect(first).toContainText("deployed");
  await expect(first).toContainText("Upgrade complete");
  await expect(rows(page).nth(1)).toContainText("superseded");
  await expect(rows(page).nth(1)).toContainText("Install complete");
  const cli = helmJson("history", "w9s-hello");
  expect(cli.map((r) => r.revision)).toEqual([1, 2]);
  await hshot("history");
});

test("y shows the manifest with the Secret masked; d shows the notes; neither shows values", async () => {
  await goList();
  await selectRow(page, "w9s-hello");
  await page.keyboard.press("y");
  await expect(title(page)).toContainText("Manifest");
  await expect(textView()).toContainText("kind: ConfigMap");
  await expect(textView()).toContainText("kind: Secret");
  await expect(textView()).toContainText("********");
  await expect(textView()).not.toContainText(PW);
  await page.keyboard.press("Escape");
  await selectRow(page, "w9s-hello");
  await page.keyboard.press("d");
  await expect(title(page)).toContainText("Notes");
  await expect(textView()).toContainText("w9s-hello says hello-again (e2e-helm-notes).");
  expect(w.received.join("\n")).not.toContain(PW);
});

test("Enter asks before values; v on the list is the confirmation; v toggles all values", async () => {
  await goList();
  await selectRow(page, "w9s-hello");
  const before = w.requests.filter((r) => r.includes("/values")).length;
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/helm/w9s-hello/values$`));
  await expect(page.locator(".banner.warn")).toContainText("Press <enter> to reveal them");
  await hshot("values-prompt");
  await page.waitForTimeout(300);
  expect(w.requests.filter((r) => r.includes("/values")).length).toBe(before);
  expect(w.received.join("\n")).not.toContain(PW);
  await page.keyboard.press("Enter");
  await expect(textView()).toContainText(`password: ${PW}`);
  await expect(textView()).toContainText("greeting: hello-again");
  await expect(textView()).not.toContainText("replicas:");
  await expect(page.locator(".banner.warn")).toContainText("not stored");
  await page.keyboard.press("v");
  await expect(title(page)).toContainText("Values (all)");
  await expect(textView()).toContainText("replicas: 1");
  await page.keyboard.press("v");
  await expect(textView()).not.toContainText("replicas:");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/helm$`));
  expect(await page.content()).not.toContain(PW);

  // v on the list is the confirmation: no prompt.
  await selectRow(page, "w9s-hello");
  await page.keyboard.press("v");
  await expect(textView()).toContainText(`password: ${PW}`);
  await page.keyboard.press("Escape");

  const r = await api(page, "GET", `/api/helm/${NS}/w9s-hello/values?revision=1`);
  expect(r.status).toBe(200);
  expect(r.cacheControl).toBe("no-store");
  expect(r.body.yaml).toContain(`password: ${PW}`);
  expect(r.body.yaml).not.toContain("greeting");

  const log = serverLog();
  expect(log).toMatch(new RegExp(`"action":"helm_values","resource":"helm.w9s.io/v1/helm","namespace":"${NS}","name":"w9s-hello","outcome":"success"`));
  expect(log).not.toContain(PW);
});

test("rollback: r in the history confirms, then a new revision copies the target; helm agrees", async () => {
  await page.goto(`${BASE}/ns/${NS}/helm/w9s-hello/history`);
  await loaded(page, 2);
  await row(page, "1").click();
  await page.keyboard.press("r");
  await expect(dialog()).toContainText("Roll w9s-hello back to revision 1?");
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  expect(w.requests.filter((r) => r.includes("/rollback")).length).toBe(0);
  await page.keyboard.press("r");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText("rolled w9s-hello back to revision 1 (new revision 3)");
  await expect(rows(page)).toHaveCount(3);
  await expect(rows(page).first()).toContainText("Rollback to 1");
  await expect(rows(page).first()).toContainText("deployed");

  const hist = helmJson("history", "w9s-hello");
  expect(hist.map((r) => [r.revision, r.status])).toEqual([
    [1, "superseded"],
    [2, "superseded"],
    [3, "deployed"],
  ]);
  expect(hist[2].description).toBe("Rollback to 1");
  expect(helmJson("list").find((r) => r.name === "w9s-hello")).toMatchObject({ revision: "3", status: "deployed" });
  expect(JSON.parse(kubectl("-n", NS, "get", "cm", "w9s-hello-config", "-o", "json")).data.greeting).toBe("hello");
  // The helm CLI can go on from here.
  expect(helm("get", "values", "w9s-hello")).toContain(PW);
  helm("upgrade", "w9s-hello", "charts/hello", "--reuse-values", "--set", "greeting=cli");
  expect(helmJson("history", "w9s-hello").map((r) => r.revision)).toEqual([1, 2, 3, 4]);
  expect(JSON.parse(kubectl("-n", NS, "get", "cm", "w9s-hello-config", "-o", "json")).data.greeting).toBe("cli");

  expect(serverLog()).toMatch(new RegExp(`"action":"helm_rollback","resource":"helm.w9s.io/v1/helm","namespace":"${NS}","name":"w9s-hello","outcome":"success"`));
});

test("the API refuses a bad rollback and a bad name", async () => {
  await goList();
  let r = await api(page, "POST", `/api/helm/${NS}/w9s-hello/rollback`, { revision: 99 });
  expect(r.status).toBe(404);
  r = await api(page, "POST", `/api/helm/${NS}/w9s-hello/rollback`, {});
  expect(r.status).toBe(400);
  r = await api(page, "DELETE", `/api/helm/${NS}/Bad_Name`);
  expect(r.status).toBe(400);
  r = await api(page, "DELETE", `/api/helm/${NS}/not-installed`);
  expect(r.status).toBe(404);
  expect(helmJson("history", "w9s-hello").length).toBe(4);
});

test("Ctrl-d uninstalls after the name is typed; helm and the cluster agree", async () => {
  await goList(2);
  await selectRow(page, "w9s-second");
  const deletes = () => w.requests.filter((r) => r.startsWith("DELETE /api/helm")).length;
  const before = deletes();
  await page.keyboard.press("Control+d");
  const d = dialog();
  await expect(d).toContainText("Uninstall release");
  await expect(d).toContainText(`${NS}/w9s-second`);
  const btn = d.getByRole("button", { name: "<Uninstall>" });
  await expect(btn).toBeDisabled();
  await page.keyboard.type("w9s-secon");
  await expect(btn).toBeDisabled();
  await page.keyboard.press("Enter");
  await expect(d).toBeVisible();
  expect(deletes()).toBe(before);
  await page.keyboard.type("d");
  await expect(btn).toBeEnabled();
  await hshot("uninstall");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`uninstalled release ${NS}/w9s-second`);
  await expect(row(page, "w9s-second")).toHaveCount(0);

  expect(helmJson("list").map((r) => r.name)).not.toContain("w9s-second");
  expect(() => helm("history", "w9s-second")).toThrow(/not found/);
  expect(() => kubectl("-n", NS, "get", "deploy", "w9s-second")).toThrow(/NotFound|not found/);
  expect(() => kubectl("-n", NS, "get", "secret", "sh.helm.release.v1.w9s-second.v1")).toThrow(/NotFound|not found/);
  // The other release is untouched.
  expect(kubectl("-n", NS, "get", "deploy", "w9s-hello", "-o", "name").trim()).toBe("deployment.apps/w9s-hello");
  // The same name can be installed again with the CLI.
  helm("install", "w9s-second", "charts/hello");
  expect(helmJson("history", "w9s-second").map((r) => r.revision)).toEqual([1]);

  const log = serverLog();
  expect(log).toMatch(new RegExp(`"action":"helm_uninstall","resource":"helm.w9s.io/v1/helm","namespace":"${NS}","name":"w9s-second","outcome":"success"`));
  expect(log).not.toContain(PW);
});

test("no console errors and no CSP violations", async () => {
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (400|404)/]);
});
