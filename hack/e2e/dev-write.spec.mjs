// Dev mode with --read-only=false --feature-secret-reveal: edit (replace, concurrent
// changes, masked Secrets), delete, kill, scale, restart and decode.
// The steps change cluster objects, so this file runs serially.
import { expect, test } from "@playwright/test";
import {
  atList,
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

async function save() {
  await page.keyboard.press("Control+s");
  await expect(flash()).toContainText("applied");
}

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
  await expect(page).toHaveURL(atList(`/ns/${NS}/configmaps`));
  expect(getJson("-n", NS, "get", "cm", "k9w-edit").data[key]).toBe(MARKER);
  const mf = getJson("-n", NS, "get", "cm", "k9w-edit", "--show-managed-fields").metadata.managedFields;
  expect(mf.some((m) => m.manager === "k9w" && m.operation === "Update")).toBe(true);
});

// k9s-ux-1/2: the first edit of a kubectl-applied object does not conflict, and a removed
// line is removed from the cluster.
test("deleting a line of a kubectl-applied object removes the field; :w twice saves twice", async () => {
  kubectlApply(`apiVersion: v1\nkind: ConfigMap\nmetadata: {name: k9w-lines, namespace: ${NS}}\ndata: {gone: "x", stays: "y"}\n`);
  await openEditor("configmaps", "k9w-lines");
  const y = await objYaml(`_/v1/configmaps/${NS}/k9w-lines`);
  await setYaml(page, y.replace("  gone: x\n", ""));
  const write = async () => {
    await editorText(page).click();
    if ((await vimMode(page).innerText()).includes("INSERT")) await page.keyboard.press("Escape");
    await page.keyboard.type(":w");
    await page.keyboard.press("Enter");
    await expect(title(page)).not.toContainText("[modified]");
  };
  await write();
  await expect(dialog()).toHaveCount(0);
  expect(getJson("-n", NS, "get", "cm", "k9w-lines").data).toEqual({ stays: "y" });
  // The buffer now holds the stored object, so the next save builds on its version.
  await page.keyboard.type("G");
  await page.keyboard.press("o");
  await page.keyboard.type("# again");
  await page.keyboard.press("Escape");
  await write();
  await expect(dialog()).toHaveCount(0);
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toHaveCount(0);
});

test("a change made meanwhile is never overwritten: diff, keep editing, reload", async () => {
  await openEditor("configmaps", "k9w-edit");
  const y = await objYaml(cmPath);
  await setYaml(page, y.replace("mode: original", "mode: yours"));
  kubectl("-n", NS, "patch", "cm", "k9w-edit", "--type=merge", "-p", '{"data":{"theirs":"meanwhile"}}');
  await page.keyboard.press("Control+s");
  const d = dialog();
  await expect(d).toContainText("changed since you opened it; nothing was written");
  await d.getByRole("button", { name: "<Diff>", exact: true }).click();
  await expect(d.locator(".diff .diff-del")).toContainText(["theirs: meanwhile"]);
  await expect(d.locator(".diff .diff-add").filter({ hasText: "mode: yours" })).toHaveCount(1);
  await xshot(page, "conflict");
  // Keep editing: back in the editor, changes kept, nothing applied.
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
  // Saving again is still refused; Reload takes their object.
  await editorText(page).click();
  await page.keyboard.press("Control+s");
  await expect(d).toContainText("changed since you opened it");
  await d.getByRole("button", { name: "<Reload>" }).click();
  await expect(editorText(page)).toContainText("theirs: meanwhile");
  await expect(title(page)).not.toContainText("[modified]");
  await setYaml(page, (await objYaml(cmPath)).replace("mode: original", "mode: forced-by-k9w"));
  await save();
  const data = getJson("-n", NS, "get", "cm", "k9w-edit").data;
  expect(data.mode).toBe("forced-by-k9w");
  expect(data.theirs).toBe("meanwhile");
});

test("an open view says when its object is deleted", async () => {
  kubectlApply(`apiVersion: v1\nkind: ConfigMap\nmetadata: {name: k9w-vanish, namespace: ${NS}}\ndata: {a: b}\n`);
  await goList("configmaps");
  await selectRow(page, "k9w-vanish");
  await page.keyboard.press("y");
  await expect(page.locator(".text-view")).toContainText("a: b");
  kubectl("-n", NS, "delete", "cm", "k9w-vanish");
  await expect(title(page)).toContainText("[deleted]");
  await expect(page.locator(".banner.warn")).toContainText("was deleted");
  await expect(page.locator(".text-view")).toContainText("a: b");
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
  await expect(page).toHaveURL(atList(`/ns/${NS}/configmaps`));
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
  await expect(page).toHaveURL(atList(`/ns/${NS}/configmaps`));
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
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText("masked values (********)");
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText("Reveal the Secret");

  await setYaml(page, real.replace(b64(REVEAL_VALUE), b64(NEW_VALUE)));
  await save();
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
  await expect(page).toHaveURL(atList(`/ns/${NS}/secrets`));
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
  // The propagation note shows once, under the select, not again in the message.
  await expect(d.getByText("Dependents are deleted in the background.")).toHaveCount(1);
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
  kubectl("-n", NS, "patch", "cm", "k9w-edit", "--type=merge", "-p", `{"data":{"theirs":"${Date.now()}"}}`);
  await page.keyboard.press("Control+s");
  await expect(dialog()).toContainText("changed since you opened it");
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

test("keys typed while the bulk dialog's chunk loads are held for it: the count and Enter delete, the list stays", async ({ browser }) => {
  const names = ["k9w-slow-1", "k9w-slow-2", "k9w-slow-3"];
  kubectlApply(names.map((n) => `apiVersion: v1\nkind: ConfigMap\nmetadata: {name: ${n}, namespace: ${NS}}`).join("\n---\n"));
  // A page of its own: the chunk is not in its cache yet.
  const p = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  let release;
  const held = new Promise((r) => (release = r));
  await p.route(/\/assets\/BulkDialog-[\w-]+\.js$/, async (route) => {
    await held;
    await route.continue();
  });
  await p.goto(`${BASE}/ns/${NS}/configmaps`);
  await loaded(p);
  await p.keyboard.press("/");
  await p.keyboard.type("k9w-slow-");
  await p.keyboard.press("Enter");
  await expect(rows(p)).toHaveCount(3);
  await expect(p.locator("#main-grid")).toBeFocused();
  await p.keyboard.press("Control+a");
  await expect(title(p)).toContainText("<3 marked>");
  const url = p.url();

  // Esc while it loads cancels the opening and forgets what was typed.
  await p.keyboard.press("Control+d");
  await expect(p.locator("[data-loading]")).toHaveCount(1);
  await p.keyboard.type("3");
  await p.keyboard.press("Escape");
  await expect(p.locator("[data-modal]")).toHaveCount(0);
  await expect(title(p)).toContainText("<3 marked>");

  // "3" is a namespace key and Enter opens a row: neither may happen.
  await p.keyboard.press("Control+d");
  await expect(p.locator("[data-loading]")).toHaveCount(1);
  await p.keyboard.type("3");
  await p.keyboard.press("Enter");
  expect(p.url()).toBe(url);
  release();
  await expect(p.locator("[data-modal]")).toContainText("3 of 3 deleted");
  expect(p.url()).toBe(url);
  await p.keyboard.press("Escape");
  await expect(rows(p)).toHaveCount(0);
  for (const n of names) expect(() => kubectl("-n", NS, "get", "cm", n)).toThrow(/NotFound|not found/);
  await p.close();
});

// ---- D.3: nodes, CronJobs, images and rollouts ----

const OPS = "k9w-e2e-ops"; // fixtures.yaml
const BASE_IMAGE = "busybox:1.36";
const NEXT_IMAGE = "registry.example.test/k9w/e2e:2"; // never pulled: the workloads run no pods

const history = async (resource, name) => (await api(page, "GET", `/api/rollout/apps/v1/${resource}/${OPS}/${name}`)).body.revisions ?? [];
const mainImage = (resource, name) => getJson("-n", OPS, "get", resource, name).spec.template.spec.containers[0].image;
/** Waits until the controller recorded the revision with image as the current one. */
const current = (resource, name, image) =>
  expect.poll(async () => (await history(resource, name)).find((r) => r.current)?.images.find((i) => i.name === "main")?.image, { timeout: 30_000 }).toBe(image);

test("c cordons and u uncordons a node; Shift+R shows what a drain would do and a blocked drain changes nothing", async () => {
  const node = kubectl("get", "nodes", "-o", "jsonpath={.items[0].metadata.name}").trim();
  const unschedulable = () => getJson("get", "node", node).spec.unschedulable === true;
  // Pods a controller would not bring back under a new name: a drain that ran would have
  // removed them for good. ReplicaSet pods are left out: earlier tests scale a Deployment here,
  // and on a slow cluster its pods are still being replaced.
  const podUids = () =>
    getJson("get", "pods", "-n", NS)
      .items.filter((p) => !p.metadata.deletionTimestamp && !(p.metadata.ownerReferences ?? []).some((o) => o.kind === "ReplicaSet" || o.kind === "Job"))
      .map((p) => p.metadata.uid);
  const path = `_/v1/nodes/_/${node}`;
  try {
    await page.goto(`${BASE}/ns/_/nodes`);
    await loaded(page);
    const h = await hints();
    for (const k of ["Cordon", "Uncordon", "Drain"]) expect(h).toContain(k);
    await selectRow(page, node);
    await page.keyboard.press("c");
    await expect(dialog()).toContainText(`Cordon Node ${node}?`);
    await page.keyboard.press("Enter");
    await expect(flash()).toContainText(`cordoned Node ${node}`);
    expect(unschedulable()).toBe(true);
    await expect(row(page, node)).toContainText("SchedulingDisabled");
    await page.keyboard.press("u");
    await expect(dialog()).toContainText(`Uncordon Node ${node}?`);
    await page.keyboard.press("Enter");
    await expect(flash()).toContainText(`uncordoned Node ${node}`);
    expect(unschedulable()).toBe(false);

    // Drain: the fixtures have pods without a controller, so the plan stops it.
    const before = podUids();
    expect(before.length).toBeGreaterThan(0);
    await page.keyboard.press("Shift+R");
    const d = dialog();
    await expect(d).toContainText(`Drain node ${node}`);
    await expect(page.locator("#drain-grace")).toBeFocused();
    await expect(page.locator("#drain-timeout")).toHaveValue("120");
    await expect(d.getByLabel("Ignore DaemonSets")).toBeChecked();
    await expect(d.getByLabel("Delete emptyDir data")).not.toBeChecked();
    await xshot(page, "drain-options");
    await page.keyboard.press("Enter");
    await expect(d).toContainText("Stops the drain");
    // The summary stays in view however long the list of pods is.
    await expect(d.getByText(/Nothing will change: \d+ pod\(s\) stop this drain/)).toBeInViewport();
    await expect(d.getByRole("heading", { name: /Stops the drain/ })).toBeInViewport();
    await expect(d).toContainText(`${NS}/multi`);
    await expect(d).toContainText("not managed by a controller");
    await expect(d).toContainText("managed by a DaemonSet");
    await expect(d.getByRole("button", { name: "<Drain>" })).toBeDisabled();
    await expect(d.getByRole("button", { name: "<Cancel>" })).toBeFocused();
    await xshot(page, "drain-plan");
    await page.keyboard.press("Escape");
    await expect(dialog()).toHaveCount(0);

    // The API refuses the same drain before the cordon. Asked only once the plan is known to
    // refuse pods: a drain that could run would empty the node of the test cluster.
    const plan = await api(page, "POST", `/api/drain/${path}`, { dryRun: true });
    expect(plan.status).toBe(200);
    expect(plan.body.pods.some((p) => p.action === "refuse")).toBe(true);
    const r = await api(page, "POST", `/api/drain/${path}`, {});
    expect(r.status).toBe(409);
    expect(r.body.error.code).toBe("drain_blocked");
    expect(unschedulable()).toBe(false);
    expect(podUids()).toEqual(expect.arrayContaining(before));
  } finally {
    kubectl("uncordon", node);
  }
  const log = serverLog();
  for (const a of ["node_cordon", "node_uncordon", "node_drain"]) expect(log, a).toMatch(new RegExp(`"action":"${a}"[^\\n]*"outcome":"success"`));
  expect(log).toMatch(/"action":"node_drain"[^\n]*"outcome":"failure"/);
});

test("the drain dialog shows the progress and the result of a drain (the answers are faked: nothing is drained)", async () => {
  const node = kubectl("get", "nodes", "-o", "jsonpath={.items[0].metadata.name}").trim();
  const pod = { namespace: "faked", name: "web-1" };
  const sent = [];
  const DRAIN = "**/api/drain/**"; // answered here: these requests never reach the server
  await page.route(DRAIN, (route) => {
    const body = route.request().postDataJSON();
    sent.push(body);
    if (body.dryRun) return route.fulfill({ json: { pods: [{ ...pod, owner: "ReplicaSet/web", action: "evict" }], unschedulable: false } });
    const result = { ...pod, status: "evicted" };
    const lines = [{ type: "start", pods: [] }, { type: "pod", pod: result }, { type: "done", ok: true, message: "drained: 1 pods evicted, 0 left in place", results: [result] }];
    return route.fulfill({ contentType: "application/x-ndjson", body: lines.map((l) => `${JSON.stringify(l)}\n`).join("") });
  });
  try {
    await page.goto(`${BASE}/ns/_/nodes`);
    await loaded(page);
    await selectRow(page, node);
    await page.keyboard.press("Shift+R");
    await page.locator("#drain-grace").fill("30");
    await dialog().getByLabel("Force (pods without a controller)").check();
    await dialog().getByRole("button", { name: "<OK>" }).click();
    // Only the faked plan says this: the button below cannot drain the real node.
    await expect(dialog()).toContainText("The node will be cordoned. 1 pod(s) will be evicted.");
    await dialog().getByRole("button", { name: "<Drain>" }).click();
    await expect(dialog()).toContainText("drained: 1 pods evicted, 0 left in place");
    await expect(dialog().getByRole("listitem")).toHaveText("faked/web-1 evicted");
    await xshot(page, "drain-done");
    await expect(dialog().getByRole("button", { name: "<Close>" })).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(dialog()).toHaveCount(0);
    expect(sent).toEqual([true, false].map((dryRun) => ({ dryRun, gracePeriodSeconds: 30, timeoutSeconds: 120, ignoreDaemonSets: true, deleteEmptyDirData: false, force: true })));
  } finally {
    await page.unroute(DRAIN);
  }
  expect(getJson("get", "node", node).spec.unschedulable).toBeFalsy();
});

test("s suspends and resumes a CronJob; t creates a Job from it", async () => {
  const cron = () => getJson("-n", OPS, "get", "cronjob", "ops-cron");
  kubectl("-n", OPS, "patch", "cronjob", "ops-cron", "-p", '{"spec":{"suspend":false}}');
  kubectl("-n", OPS, "delete", "jobs", "--all");
  try {
    await page.goto(`${BASE}/ns/${OPS}/cronjobs`);
    await loaded(page);
    const h = await hints();
    for (const k of ["Trigger", "Suspend / Resume", "Set image"]) expect(h).toContain(k);
    await selectRow(page, "ops-cron");
    await page.keyboard.press("s");
    await expect(dialog()).toContainText(`Suspend CronJob ${OPS}/ops-cron?`);
    await page.keyboard.press("Enter");
    await expect(flash()).toContainText(`suspended CronJob ${OPS}/ops-cron`);
    expect(cron().spec.suspend).toBe(true);
    await page.keyboard.press("s");
    await expect(dialog()).toContainText(`Resume CronJob ${OPS}/ops-cron?`);
    await page.keyboard.press("Enter");
    await expect(flash()).toContainText(`resumed CronJob ${OPS}/ops-cron`);
    expect(cron().spec.suspend).toBe(false);

    await page.keyboard.press("t");
    await expect(dialog()).toContainText(`Trigger CronJob ${OPS}/ops-cron?`);
    await xshot(page, "trigger");
    await page.keyboard.press("Enter");
    await expect(flash()).toContainText(/triggered CronJob .*: created Job ops-cron-manual-[a-z0-9]{5}/);
    const jobs = getJson("-n", OPS, "get", "jobs").items;
    expect(jobs).toHaveLength(1);
    expect(jobs[0].metadata.annotations["cronjob.kubernetes.io/instantiate"]).toBe("manual");
    expect(jobs[0].metadata.ownerReferences[0]).toMatchObject({ kind: "CronJob", name: "ops-cron", uid: cron().metadata.uid, controller: true });
  } finally {
    kubectl("-n", OPS, "delete", "jobs", "--all", "--ignore-not-found");
  }
  const log = serverLog();
  for (const a of ["cronjob_suspend", "cronjob_resume", "cronjob_trigger"]) expect(log, a).toMatch(new RegExp(`"action":"${a}"[^\\n]*"outcome":"success"`));
});

test("i sets an image and asks before dropping changes; h shows the rollout history; r rolls back", async () => {
  await page.goto(`${BASE}/ns/${OPS}/deployments`);
  await loaded(page);
  kubectl("-n", OPS, "set", "image", "deploy/ops-web", `main=${BASE_IMAGE}`);
  await current("deployments", "ops-web", BASE_IMAGE);
  const h = await hints();
  for (const k of ["Set image", "Rollout history"]) expect(h).toContain(k);
  await selectRow(page, "ops-web");
  await page.keyboard.press("i");
  const d = dialog().filter({ hasText: "Set image" });
  await expect(d).toContainText(`Set image Deployment ${OPS}/ops-web`);
  await expect(d.locator("label")).toHaveText(["setup (init):", "main:"]);
  const main = d.locator("#image-1");
  await expect(main).toHaveValue(BASE_IMAGE);
  await expect(d.getByRole("button", { name: "<OK>" })).toBeDisabled();
  await main.fill("two words");
  await expect(d).toContainText("main: an image has no spaces");
  await expect(d.getByRole("button", { name: "<OK>" })).toBeDisabled();
  await main.fill(NEXT_IMAGE);
  await xshot(page, "set-image");
  await page.keyboard.press("Escape");
  const leave = dialog().filter({ hasText: "Unsaved changes" });
  await expect(leave).toBeVisible();
  await leave.getByRole("button", { name: "<Cancel>" }).click();
  await expect(main).toHaveValue(NEXT_IMAGE);
  await main.press("Enter");
  await expect(flash()).toContainText(`set the image of main on Deployment ${OPS}/ops-web`);
  expect(mainImage("deployments", "ops-web")).toBe(NEXT_IMAGE);
  await current("deployments", "ops-web", NEXT_IMAGE);

  // The row is still selected, and the grid has the keyboard again.
  await expect(row(page, "ops-web")).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("h");
  await expect(page).toHaveURL(new RegExp(`/ns/${OPS}/deployments/ops-web/history$`));
  await expect(title(page)).toContainText("Rollout history");
  await loaded(page, 2);
  // The cursor starts on the previous revision.
  const selected = page.locator('#main-grid .tbody [role=row][aria-selected="true"]');
  await expect(selected).toHaveCount(1);
  await expect(selected).not.toContainText(NEXT_IMAGE);
  await xshot(page, "rollout-history");
  await page.keyboard.press("r");
  await expect(dialog()).toContainText(`main: ${NEXT_IMAGE} → ${BASE_IMAGE}`);
  await expect(dialog().getByRole("button", { name: "<Cancel>" })).toBeFocused();
  await xshot(page, "rollback");
  await page.keyboard.press("Enter"); // Cancel
  await expect(dialog()).toHaveCount(0);
  expect(mainImage("deployments", "ops-web")).toBe(NEXT_IMAGE);
  await page.keyboard.press("r");
  await dialog().getByRole("button", { name: "<Rollback>" }).click();
  await expect(flash()).toContainText(new RegExp(`rolled Deployment ${OPS}/ops-web back to revision \\d+`));
  expect(mainImage("deployments", "ops-web")).toBe(BASE_IMAGE);
  await current("deployments", "ops-web", BASE_IMAGE);
  await page.keyboard.press("Escape");
  // Back on the list, which gets its filter back (feat/w24-browse).
  await expect(page).toHaveURL(new RegExp(`/ns/${OPS}/deployments\\?filter=ops-web$`));
  const log = serverLog();
  for (const a of ["set_image", "rollout_undo"]) expect(log, a).toMatch(new RegExp(`"action":"${a}"[^\\n]*"name":"ops-web"[^\\n]*"outcome":"success"`));
});

test("undo restores the previous revision of a StatefulSet and a DaemonSet", async () => {
  for (const [resource, name] of [
    ["statefulsets", "ops-sts"],
    ["daemonsets", "ops-ds"],
  ]) {
    for (const image of [BASE_IMAGE, NEXT_IMAGE]) {
      kubectl("-n", OPS, "set", "image", `${resource}/${name}`, `main=${image}`);
      await current(resource, name, image);
    }
    const r = await api(page, "POST", `/api/undo/apps/v1/${resource}/${OPS}/${name}`, {});
    expect(r.status, `${resource}: ${JSON.stringify(r.body)}`).toBe(200);
    expect(mainImage(resource, name), resource).toBe(BASE_IMAGE);
    await current(resource, name, BASE_IMAGE);
  }
});

test("hidden characters are marked; revealed values hide when idle; unknown addresses say so", async ({ browser }) => {
  // A right-to-left override and a zero-width space, as a log line or an annotation could hold them.
  const rlo = String.fromCharCode(0x202e);
  const zwsp = String.fromCharCode(0x200b);
  kubectlApply(`
apiVersion: v1
kind: ConfigMap
metadata: {name: k9w-bidi, namespace: ${NS}}
data: {file: "evil${rlo}txt.exe", name: "ad${zwsp}min"}
`);
  const p = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  const pw = watch(p);
  await trackCsp(p);
  await p.clock.install();
  await p.goto(`${BASE}/ns/${NS}/configmaps/k9w-bidi/yaml`);
  await expect(p.locator(".text-view")).toContainText("evil‹U+202E›txt.exe");
  await expect(p.locator(".text-view")).toContainText("ad‹U+200B›min");
  expect(await p.locator(".text-view").innerText()).not.toContain(rlo);
  await expect(p.locator("main h1")).toContainText("YAML");

  // A decoded Secret is dropped after a minute without input.
  await p.goto(`${BASE}/ns/${NS}/secrets/k9w-reveal/decode`);
  await expect(p.locator(".banner.warn")).toContainText("Press <enter> to reveal them");
  await p.keyboard.press("Enter");
  await expect(p.locator(".text-view")).toContainText(`token: ${NEW_VALUE}`);
  await p.clock.fastForward(61_000);
  await expect(p.locator(".banner.warn")).toContainText("hidden after 60 seconds");
  expect(await p.content()).not.toContain(NEW_VALUE);
  await p.keyboard.press("Enter");
  await expect(p.locator(".text-view")).toContainText(`token: ${NEW_VALUE}`);

  // A namespace that does not exist says so and does not join the quick keys.
  await p.goto(`${BASE}/ns/k9w-no-such-ns/pods`);
  await expect(p.locator(".empty")).toContainText('Namespace "k9w-no-such-ns" not found');
  expect(await p.evaluate(() => localStorage.getItem("k9w.recentNamespaces") ?? "")).not.toContain("k9w-no-such-ns");
  await expectClean(p, pw);

  // An address k9w has no page for: a 404 with the app, which says where it went.
  const resp = await p.goto(`${BASE}/zzz/qqq`);
  expect(resp.status()).toBe(404);
  await expect(p.locator(".flash").first()).toContainText('k9w has no page "/zzz/qqq"');
  await p.close();
});

test("no console errors and no CSP violations", async () => {
  // The browser logs refused requests (409 conflict, 400 masked values) by itself.
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (400|409)/]);
});
