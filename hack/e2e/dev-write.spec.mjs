// Dev mode with --read-only=false --feature-secret-reveal: edit (server-side
// apply, conflicts, masked Secrets), delete, kill, scale, restart and decode.
// The steps change cluster objects, so this file runs serially.
import { expect, test } from "@playwright/test";
import {
  api,
  BASE,
  command,
  expectClean,
  editorText,
  kubectl,
  kubectlApply,
  loaded,
  names,
  NS,
  row,
  rows,
  selectRow,
  serverLog,
  setYaml,
  title,
  trackCsp,
  vimMode,
  watch,
  xshot,
} from "./lib.mjs";

test.describe.configure({ mode: "serial" });

// Fake values. run.sh fails the mode if the server output contains any of them.
const REVEAL_VALUE = "e2e-reveal-value-K3v8Qp";
const NEW_VALUE = "e2e-reveal-changed-9fTq";
const MARKER = "e2e-yaml-marker";
const b64 = (s) => Buffer.from(s).toString("base64");

const OBJECTS = `
apiVersion: v1
kind: ConfigMap
metadata: {name: k9w-edit, namespace: ${NS}}
data: {mode: original, keep: "yes"}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: k9w-delete-me, namespace: ${NS}}
data: {a: b}
---
apiVersion: v1
kind: Secret
metadata: {name: k9w-reveal, namespace: ${NS}}
stringData: {token: ${REVEAL_VALUE}}
---
apiVersion: v1
kind: Pod
metadata: {name: k9w-victim, namespace: ${NS}, labels: {app: victim}}
spec:
  terminationGracePeriodSeconds: 60
  containers:
  - {name: main, image: busybox:1.36, command: ["sh", "-c", "trap '' TERM; sleep 1000000"]}
`;

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  kubectl("-n", NS, "delete", "configmap", "k9w-edit", "k9w-delete-me", "--ignore-not-found");
  kubectl("-n", NS, "delete", "secret", "k9w-reveal", "--ignore-not-found");
  kubectl("-n", NS, "delete", "pod", "k9w-victim", "--ignore-not-found", "--grace-period=0", "--force");
  kubectlApply(OBJECTS);
  kubectl("-n", NS, "wait", "--for=condition=Ready", "pod/k9w-victim", "--timeout=120s");
  kubectl("-n", NS, "scale", "deploy/scaler", "--replicas=1");
  kubectl("-n", NS, "rollout", "status", "deploy/scaler", "--timeout=120s");
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
  // Records whether the app took Ctrl-d / Ctrl-k from the browser.
  await page.addInitScript(() => {
    window.__ctrl = [];
    window.addEventListener("keydown", (e) => e.ctrlKey && window.__ctrl.push(`${e.key}:${e.defaultPrevented}`));
  });
});
test.afterAll(async () => page?.close());

async function goList(resource, min = 1) {
  await page.goto(`${BASE}/ns/${NS}/${resource}`);
  await expect(title(page)).toContainText("(" + NS + ")");
  await loaded(page, min);
}

const hints = () => page.locator(".menu .ml").allInnerTexts();
const dialog = () => page.locator("[data-modal]");
const flash = () => page.locator(".flash").first();
const getJson = (...args) => JSON.parse(kubectl(...args, "-o", "json"));
const cmPath = `_/v1/configmaps/${NS}/k9w-edit`;
const objYaml = async (path) => (await api(page, "GET", `/api/object/${path}?format=yaml`)).body.yaml;

async function openEditor(resource, name) {
  await goList(resource);
  await selectRow(page, name);
  await page.keyboard.press("e");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/${resource}/${name}/edit$`));
  await expect(title(page)).toContainText(`Edit(${NS}/${name})`);
  await expect(page.locator(".editor-host .cm-editor")).toBeVisible();
  await expect(editorText(page)).toBeFocused();
}

/** Ctrl-s; if the server reports a field conflict, force it. */
async function saveForcing() {
  await page.keyboard.press("Control+s");
  const conflict = dialog().filter({ hasText: "Apply conflict" });
  await expect(conflict.or(flash().filter({ hasText: /^applied/ }))).toBeVisible();
  if (await conflict.isVisible()) await conflict.getByRole("button", { name: "<Force apply>" }).click();
  await expect(flash()).toContainText("applied");
}

test("header shows [RW]; hints list only the write keys each resource supports", async () => {
  await goList("deployments");
  await command(page, "theme k9s"); // the k9s screenshots; headless Chromium reports a light OS
  await expect(page.locator(".info")).toContainText(/\[RW\]/);
  let h = await hints();
  for (const k of ["Edit", "Delete", "Scale", "Restart"]) expect(h).toContain(k);
  for (const k of ["Decode", "Kill"]) expect(h).not.toContain(k);
  await goList("secrets");
  h = await hints();
  for (const k of ["Edit", "Delete", "Decode"]) expect(h).toContain(k);
  for (const k of ["Scale", "Restart", "Kill"]) expect(h).not.toContain(k);
  await goList("pods");
  h = await hints();
  for (const k of ["Edit", "Delete", "Kill"]) expect(h).toContain(k);
  expect(h).not.toContain("Scale");
  await goList("daemonsets", 0);
  h = await hints();
  expect(h).toContain("Restart");
  expect(h).not.toContain("Scale");
  // The help overlay lists them too.
  await goList("deployments");
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help")).toContainText("<ctrl-d>");
  await expect(page.locator(".dialog-help")).toContainText("Restart");
  await page.keyboard.press("Escape");
});

test("e edits a ConfigMap with CodeMirror; Ctrl-s applies; the change is in the cluster", async () => {
  await openEditor("configmaps", "k9w-edit");
  // The editor is its own chunk, loaded on demand.
  expect(w.requests.some((r) => /^GET \/assets\/cm-[\w-]+\.js$/.test(r))).toBe(true);
  await expect(page.locator(".frame-title")).toContainText("<ctrl-s> Apply");
  expect(await hints()).toContain("Apply");
  // Keys typed in the editor are text (in insert mode), not app keys.
  await expect(vimMode(page)).toContainText("NORMAL");
  await page.keyboard.press("G");
  await page.keyboard.press("A");
  await expect(vimMode(page)).toContainText("INSERT");
  await page.keyboard.type("esrx:/?");
  await page.keyboard.press("Escape");
  await expect(vimMode(page)).toContainText("NORMAL");
  await expect(page).toHaveURL(/\/edit$/);
  await expect(title(page)).toContainText("[modified]");
  await expect(page.locator(".prompt")).toHaveCount(0);

  const key = `added-${Date.now()}`;
  const y0 = await objYaml(cmPath);
  await setYaml(page, y0.replace("data:\n", `data:\n  ${key}: ${MARKER}\n`));
  await expect(title(page)).toContainText("[modified]");
  await xshot(page, "edit");
  await page.keyboard.press("Control+s");
  await expect(flash()).toContainText(`applied ConfigMap ${NS}/k9w-edit`);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/configmaps$`));
  expect(getJson("-n", NS, "get", "cm", "k9w-edit").data[key]).toBe(MARKER);
  const mf = getJson("-n", NS, "get", "cm", "k9w-edit", "--show-managed-fields").metadata.managedFields;
  expect(mf.some((m) => m.manager === "k9w" && m.operation === "Apply")).toBe(true);
});

test("a field owned by kubectl conflicts: the dialog names it; Esc keeps editing; force apply wins", async () => {
  await openEditor("configmaps", "k9w-edit");
  const y = await objYaml(cmPath);
  await setYaml(page, y.replace("mode: original", "mode: forced-by-k9w"));
  await page.keyboard.press("Control+s");
  const d = dialog();
  await expect(d).toContainText("Apply conflict");
  await expect(d).toContainText(".data.mode");
  await expect(d).toContainText("kubectl");
  await xshot(page, "conflict");
  // Cancel: back in the editor, changes kept, nothing applied.
  await page.keyboard.press("Escape");
  await expect(d).toHaveCount(0);
  await expect(title(page)).toContainText("[modified]");
  expect(getJson("-n", NS, "get", "cm", "k9w-edit").data.mode).toBe("original");
  // Esc is vim's: in normal mode it does nothing, once or twice. :q with changes asks; Esc keeps editing.
  await editorText(page).click();
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await expect(d).toHaveCount(0);
  await expect(page).toHaveURL(/\/edit$/);
  await page.keyboard.type(":q");
  await page.keyboard.press("Enter");
  await expect(d).toContainText("Unsaved changes in");
  await page.keyboard.press("Escape");
  await expect(d).toHaveCount(0);
  await expect(page).toHaveURL(/\/edit$/);
  // Force, after the explicit confirmation.
  await editorText(page).click();
  await page.keyboard.press("Control+s");
  await expect(d).toContainText("Apply conflict");
  await d.getByRole("button", { name: "<Force apply>" }).click();
  await expect(flash()).toContainText("(forced)");
  expect(getJson("-n", NS, "get", "cm", "k9w-edit").data.mode).toBe("forced-by-k9w");
});

test(":q on a changed editor, then Discard, goes back without applying; Esc never leaves", async () => {
  const puts = () => w.requests.filter((r) => r.startsWith("PUT ")).length;
  const before = puts();
  await openEditor("configmaps", "k9w-edit");
  await page.keyboard.press("i");
  await page.keyboard.type("# never applied\n");
  await page.keyboard.press("Escape"); // insert mode: back to normal mode, nothing leaves
  await expect(vimMode(page)).toContainText("NORMAL");
  await expect(page).toHaveURL(/\/edit$/);
  await page.keyboard.press("Escape"); // normal mode: nothing happens, no question either
  await page.keyboard.press("Escape");
  await expect(vimMode(page)).toContainText("NORMAL");
  await expect(page).toHaveURL(/\/edit$/);
  await expect(dialog()).toHaveCount(0);
  await page.keyboard.type(":q"); // :q is the way out; with changes it asks first
  await page.keyboard.press("Enter");
  await dialog().getByRole("button", { name: "<Discard>" }).click();
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/configmaps$`));
  expect(puts()).toBe(before);
});

test("the editor is vim: opens in NORMAL, i types, Esc returns, :w applies and stays, long lines wrap, :q leaves", async () => {
  const puts = () => w.requests.filter((r) => r.startsWith("PUT ")).length;
  const before = puts();
  await openEditor("configmaps", "k9w-edit");
  await expect(vimMode(page)).toHaveText("-- NORMAL --");
  await xshot(page, "vim-normal");
  await page.keyboard.press("i");
  await expect(vimMode(page)).toHaveText("-- INSERT --");
  await page.keyboard.press("Escape");
  await expect(vimMode(page)).toHaveText("-- NORMAL --");
  await expect(page).toHaveURL(/\/edit$/); // Esc in insert mode did not leave
  // Esc in plain normal mode, once or twice, does not leave either; the header names :q, :w, :wq, ctrl-s.
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await expect(vimMode(page)).toHaveText("-- NORMAL --");
  await expect(page).toHaveURL(/\/edit$/);
  const hint = await page.locator(".menu .mk").allInnerTexts();
  for (const k of ["<:q>", "<:w>", "<:wq>", "<ctrl-s>"]) expect(hint, k).toContain(k);
  expect(hint).not.toContain("<esc>");
  // A long line wraps; the editor never scrolls sideways.
  await page.keyboard.type("ggO");
  await expect(vimMode(page)).toHaveText("-- INSERT --");
  const long = "# vim-e2e " + "wrapped-words ".repeat(60);
  await page.keyboard.type(long);
  await expect(editorText(page)).toContainText("# vim-e2e wrapped-words");
  await expect(title(page)).toContainText("[modified]");
  await xshot(page, "vim-insert");
  const sizes = await page.evaluate(() => {
    const sc = document.querySelector(".editor-host .cm-scroller");
    return { scrollWidth: sc.scrollWidth, clientWidth: sc.clientWidth, lineH: document.querySelector(".editor-host .cm-line").getBoundingClientRect().height };
  });
  expect(sizes.scrollWidth).toBeLessThanOrEqual(sizes.clientWidth);
  expect(sizes.lineH).toBeGreaterThan(40); // the long line spans several rows
  await page.keyboard.press("Escape");
  await expect(vimMode(page)).toHaveText("-- NORMAL --");
  // :w applies and stays.
  await page.keyboard.type(":");
  await xshot(page, "vim-ex");
  await page.keyboard.type("w");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`applied ConfigMap ${NS}/k9w-edit`);
  await expect(page).toHaveURL(/\/edit$/);
  await expect(title(page)).not.toContainText("[modified]");
  expect(puts()).toBe(before + 1);
  // :q leaves (nothing is unapplied).
  await expect(editorText(page)).toBeFocused();
  await page.keyboard.type(":q");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/configmaps$`));
});

test("masked Secret YAML is refused; e reveals the real values; editing them changes the Secret", async () => {
  const masked = `apiVersion: v1\nkind: Secret\nmetadata: {name: k9w-reveal, namespace: ${NS}}\ndata: {token: "********"}\n`;
  const r = await api(page, "PUT", `/api/object/_/v1/secrets/${NS}/k9w-reveal`, { yaml: masked });
  expect(r.status).toBe(400);
  expect(r.body.error.code).toBe("masked_values");

  // The masked YAML view points at x and e.
  await goList("secrets");
  await selectRow(page, "k9w-reveal");
  await page.keyboard.press("y");
  await expect(page.locator(".banner.warn")).toContainText("Press x to decode them or e to edit them");
  await expect(page.locator(".text-view")).not.toContainText(b64(REVEAL_VALUE));

  // e from the YAML view: the editor holds the real (base64) value.
  const reveal = page.waitForResponse((res) => res.url().includes("/secrets/") && res.url().includes("reveal=true"));
  await page.keyboard.press("e");
  const res = await reveal;
  expect(res.headers()["cache-control"]).toBe("no-store");
  await expect(title(page)).toContainText(`Edit(${NS}/k9w-reveal)`);
  await expect(editorText(page)).toContainText(b64(REVEAL_VALUE));
  await expect(page.locator(".banner.warn")).toContainText("Secret values are shown in clear");
  const real = (await api(page, "GET", `/api/object/_/v1/secrets/${NS}/k9w-reveal?format=yaml&reveal=true`)).body.yaml;

  // Masked values typed in are refused, with the reason.
  await setYaml(page, real.replace(b64(REVEAL_VALUE), "'********'")); // as the masked view shows it
  await page.keyboard.press("Control+s");
  await expect(page.locator(".banner.err")).toContainText("masked values (********)");
  await expect(page.locator(".banner.err")).toContainText("Reveal the Secret");

  await setYaml(page, real.replace(b64(REVEAL_VALUE), b64(NEW_VALUE)));
  await saveForcing();
  const got = kubectl("-n", NS, "get", "secret", "k9w-reveal", "-o", "jsonpath={.data.token}");
  expect(Buffer.from(got, "base64").toString()).toBe(NEW_VALUE);
});

test("x decodes a Secret; the audit line names it without the value; leaving drops it; a deep link asks first", async () => {
  await goList("secrets");
  await selectRow(page, "k9w-reveal");
  await page.keyboard.press("x");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/secrets/k9w-reveal/decode$`));
  await expect(title(page)).toContainText(`Decode(${NS}/k9w-reveal)`);
  await expect(page.locator(".text-view")).toContainText(`token: ${NEW_VALUE}`);
  // Like k9s: the decoded data is coloured YAML, with no banner over it (the reveal step asked first).
  await expect(page.locator(".text-view .tl").first().locator("span").first()).toBeVisible();
  await expect(page.locator(".banner.warn")).toHaveCount(0);
  await xshot(page, "reveal");

  const log = serverLog();
  expect(log).toMatch(new RegExp(`"action":"secret_reveal","resource":"v1/secrets","namespace":"${NS}","name":"k9w-reveal","outcome":"success"`));
  expect(log).toMatch(new RegExp(`"action":"apply","resource":"v1/secrets","namespace":"${NS}","name":"k9w-reveal","outcome":"failure"`)); // masked
  for (const v of [NEW_VALUE, b64(NEW_VALUE), REVEAL_VALUE, b64(REVEAL_VALUE), MARKER]) expect(log).not.toContain(v);

  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/secrets$`));
  expect(await page.content()).not.toContain(NEW_VALUE);

  const before = w.requests.filter((r) => r.includes("reveal=true")).length;
  await page.goto(`${BASE}/ns/${NS}/secrets/k9w-reveal/decode`);
  await expect(page.locator(".banner.warn")).toContainText("Press <enter> to reveal them");
  await page.waitForTimeout(300);
  expect(w.requests.filter((r) => r.includes("reveal=true")).length).toBe(before);
  await page.keyboard.press("Enter");
  await expect(page.locator(".text-view")).toContainText(`token: ${NEW_VALUE}`);
});

test("Ctrl-d deletes after the name is typed; a wrong name keeps Delete disabled; the row leaves through the watch", async () => {
  await goList("configmaps");
  await selectRow(page, "k9w-delete-me");
  await page.keyboard.press("Control+d");
  const d = dialog();
  await expect(d).toContainText(`Delete ConfigMap ${NS}/k9w-delete-me?`);
  const del = d.getByRole("button", { name: "<Delete>" });
  await expect(del).toBeDisabled();
  await expect(page.locator("#confirm-name")).toBeFocused();
  await page.keyboard.type("k9w-delete-m");
  await expect(del).toBeDisabled();
  await page.keyboard.press("Enter");
  await expect(d).toBeVisible();
  expect(w.requests.filter((r) => r.startsWith("DELETE ")).length).toBe(0);
  await page.keyboard.type("e");
  await expect(del).toBeEnabled();
  await xshot(page, "delete");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`deleted ConfigMap ${NS}/k9w-delete-me`);
  await expect(row(page, "k9w-delete-me")).toHaveCount(0);
  expect(() => kubectl("-n", NS, "get", "cm", "k9w-delete-me")).toThrow(/NotFound|not found/);
  expect(await page.evaluate(() => window.__ctrl)).toContain("d:true");
});

test("Ctrl-k kills a pod at once (grace 0), with a stronger warning and the typed name", async () => {
  await goList("pods");
  await selectRow(page, "k9w-victim");
  await page.keyboard.press("Control+k");
  const d = dialog();
  await expect(d).toContainText(`Kill Pod ${NS}/k9w-victim?`);
  await expect(d).toContainText("force-deletes the pod at once");
  await expect(d.getByRole("button", { name: "<Kill>" })).toBeDisabled();
  await page.keyboard.type("k9w-victim");
  await xshot(page, "kill");
  const t0 = Date.now();
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`killed Pod ${NS}/k9w-victim`);
  // The pod ignores SIGTERM and has a 60 s grace period: only a force delete is this fast.
  await expect(row(page, "k9w-victim")).toHaveCount(0, { timeout: 15_000 });
  expect(Date.now() - t0).toBeLessThan(20_000);
  expect(() => kubectl("-n", NS, "get", "pod", "k9w-victim")).toThrow(/NotFound|not found/);
  expect(await page.evaluate(() => window.__ctrl)).toContain("k:true");
});

async function scaleTo(n, from) {
  await goList("deployments");
  await selectRow(page, "scaler");
  await page.keyboard.press("s");
  const d = dialog();
  await expect(d).toContainText(`Scale Deployment ${NS}/scaler`);
  await expect(page.locator("#scale-replicas")).toHaveValue(String(from));
  if (n === 3) await xshot(page, "scale");
  await page.fill("#scale-replicas", String(n));
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`scaled Deployment ${NS}/scaler to ${n}`);
  // Drill into its pods and watch them follow.
  await page.keyboard.press("Enter");
  await expect(title(page)).toContainText("<deployment:scaler>");
  await expect.poll(async () => (await names(page)).filter((x) => x.startsWith("scaler-")).length, { timeout: 60_000 }).toBe(n);
}

test("s scales a deployment up and down; its pods appear and disappear", async () => {
  await scaleTo(3, 1);
  await scaleTo(1, 3);
  expect(getJson("-n", NS, "get", "deploy", "scaler").spec.replicas).toBe(1);
});

test("s scales a custom resource with a scale subresource", async () => {
  await goList("widgets");
  await selectRow(page, "w1");
  expect(await hints()).toContain("Scale");
  await page.keyboard.press("s");
  await page.fill("#scale-replicas", "2");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`scaled Widget ${NS}/w1 to 2`);
  expect(getJson("-n", NS, "get", "widgets.stable.example.com", "w1").spec.replicas).toBe(2);
  // Not restartable: r does nothing.
  await page.keyboard.press("r");
  await expect(dialog()).toHaveCount(0);
});

test("r restarts a deployment after a confirmation; new pods replace the old ones", async () => {
  const old = new Set(getJson("-n", NS, "get", "pods", "-l", "app=scaler").items.map((p) => p.metadata.name));
  await goList("deployments");
  await selectRow(page, "scaler");
  await page.keyboard.press("r");
  const d = dialog();
  await expect(d).toContainText(`Restart Deployment ${NS}/scaler?`);
  await xshot(page, "restart");
  await page.keyboard.press("Enter");
  await expect(flash()).toContainText(`restarted Deployment ${NS}/scaler`);
  const ann = getJson("-n", NS, "get", "deploy", "scaler").spec.template.metadata.annotations ?? {};
  expect(Date.parse(ann["kubectl.kubernetes.io/restartedAt"])).toBeGreaterThan(Date.now() - 120_000);
  await page.keyboard.press("Enter");
  await expect.poll(async () => (await names(page)).some((x) => x.startsWith("scaler-") && !old.has(x)), { timeout: 60_000 }).toBe(true);
  await expect.poll(async () => (await names(page)).filter((x) => old.has(x)).length, { timeout: 60_000 }).toBe(0);
});

test("screenshots in k9w Light: edit, conflict, delete, scale, reveal", async () => {
  await page.goto(`${BASE}/ns/${NS}/configmaps`);
  await loaded(page);
  await command(page, "theme k9w-light");
  await openEditor("configmaps", "k9w-edit");
  const y = await objYaml(cmPath);
  await setYaml(page, y.replace(/keep: .*/, "keep: changed"));
  await xshot(page, "edit-light");
  await page.keyboard.type(":");
  await xshot(page, "vim-ex-light");
  await page.keyboard.press("Escape");
  await page.keyboard.press("i");
  await xshot(page, "vim-insert-light");
  await page.keyboard.press("Escape");
  await expect(vimMode(page)).toContainText("NORMAL");
  await xshot(page, "vim-normal-light");
  await page.keyboard.press("Control+s");
  await expect(dialog()).toContainText("Apply conflict");
  await xshot(page, "conflict-light");
  await page.keyboard.press("Escape"); // the dialog
  await page.keyboard.type(":q");
  await page.keyboard.press("Enter");
  await dialog().getByRole("button", { name: "<Discard>" }).click();

  kubectlApply(`apiVersion: v1\nkind: ConfigMap\nmetadata: {name: k9w-delete-me, namespace: ${NS}}\ndata: {a: b}\n`);
  await goList("configmaps");
  await selectRow(page, "k9w-delete-me");
  await page.keyboard.press("Control+d");
  await page.keyboard.type("k9w-delete-me");
  await xshot(page, "delete-light");
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);

  await goList("deployments");
  await selectRow(page, "scaler");
  await page.keyboard.press("s");
  await expect(page.locator("#scale-replicas")).toHaveValue("1");
  await xshot(page, "scale-light");
  await page.keyboard.press("Escape");

  await goList("secrets");
  await selectRow(page, "k9w-reveal");
  await page.keyboard.press("x");
  await expect(page.locator(".text-view")).toContainText("token:");
  await xshot(page, "reveal-light");
  await command(page, "theme k9s");
});

test("no console errors and no CSP violations", async () => {
  // The browser logs refused requests (409 conflict, 400 masked values) by itself.
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (400|409)/]);
});
