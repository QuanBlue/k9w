// Local mode debug containers e2e (ADR 0027 / plan §7):
// - flag off hides D, hides child settings under feature-debug, and refuses debug
// - sysadmin profile hidden and refused unless debug-sysadmin-profile is enabled
// - unlisted image refused (users may only pick from debug-images)
// - admin node debug sees /host/etc/os-release and deletes pod on exit
// - editor ephemeral debug on no-shell pod runs `echo ok` and sees output
// - editor copy pod is created and deleted after exit
// - editor is refused node debug
// - viewer is refused (ephemeral, copy, node)
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import {
  api,
  BASE,
  choose,
  enroll,
  expectClean,
  expectOptions,
  kubectl,
  loaded,
  row,
  selectRow,
  serverLog,
  signIn,
  signOut,
  title,
  trackCsp,
  waitTerm,
  watch,
} from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const BIN = env("E2E_BIN");
const USERS = env("E2E_USERS_FILE");
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), secret: "", recovery: [] };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };
const editor = {
  name: "e2e-dbg-editor",
  pw: `e2e-${Math.random().toString(36).slice(2)}${Date.now()}`,
  secret: "",
  recovery: [],
};

const DBG_NS = "k9w-e2e-debug";
const TARGET_POD = "noshell-dbg";
const PROMPT = /[#$]\s*$/m;

/** @type {import("@playwright/test").Page} */
let page;
let w;
let nodeName = "";

function cli(args, input) {
  return execFileSync(BIN, [...args, "--users-file", USERS], {
    input,
    encoding: "utf8",
    stdio: ["pipe", "pipe", "pipe"],
  });
}

/** Sends a single WebSocket op:"debug" message from the signed-in browser page and returns the first non-status frame (err/exit/debugReady). */
async function sendRawDebug(p, msg) {
  return p.evaluate(
    (payload) =>
      new Promise((resolve, reject) => {
        const proto = location.protocol === "https:" ? "wss:" : "ws:";
        const ws = new WebSocket(`${proto}//${location.host}${new URL("ws", document.baseURI).pathname}`);
        const timer = setTimeout(() => {
          ws.close();
          reject(new Error("timed out waiting for ws debug frame"));
        }, 15_000);
        ws.onopen = () => ws.send(JSON.stringify(payload));
        ws.onmessage = (e) => {
          if (typeof e.data !== "string") return;
          const f = JSON.parse(e.data);
          if (f.id !== payload.id || f.t === "debugStatus") return;
          clearTimeout(timer);
          ws.close();
          resolve(f);
        };
        ws.onerror = () => {
          clearTimeout(timer);
          reject(new Error("ws error"));
        };
      }),
    msg,
  );
}

/** Updates runtime settings via PUT /api/admin/settings (requires admin with fresh step-up) and waits if local mode restarts. */
async function putSettings(p, values, waitForMe) {
  const before = (await api(p, "GET", "/api/admin/settings")).body?.restartedAt ?? "";
  const r = await api(p, "PUT", "/api/admin/settings", { values });
  expect([200, 202], JSON.stringify(r.body)).toContain(r.status);
  if (r.body?.restarting) {
    await expect
      .poll(
        async () => {
          try {
            const s = await api(p, "GET", "/api/admin/settings");
            return s.status === 200 && s.body?.restartedAt && s.body.restartedAt !== before;
          } catch {
            return false;
          }
        },
        { timeout: 15_000, intervals: [150, 300, 500] },
      )
      .toBe(true);
  }
  if (waitForMe) {
    await expect
      .poll(async () => waitForMe((await api(p, "GET", "/api/me")).body), { timeout: 10_000 })
      .toBe(true);
  }
  return r.body;
}

const dialog = () => page.locator(".dbg-dialog");
const flash = () => page.locator(".flash").first();

async function openPods() {
  await page.goto(`${BASE}/ns/${DBG_NS}/pods`);
  await expect(title(page)).toContainText(`Pods(${DBG_NS})`);
  await loaded(page);
}

async function openNodes() {
  await page.goto(`${BASE}/ns/_/nodes`);
  await expect(title(page)).toContainText("Nodes[");
  await loaded(page);
}

function debugPods(ns, mode) {
  const out = kubectl("-n", ns, "get", "pods", "-l", `k9w.io/debug=${mode}`, "-o", "jsonpath={.items[*].metadata.name}").trim();
  return out ? out.split(/\s+/) : [];
}

test.beforeAll(async ({ browser }) => {
  nodeName = kubectl("get", "nodes", "-o", "jsonpath={.items[0].metadata.name}").trim();
  cli(["user", "add", editor.name, "--group", "k9w:editor", "--password"], `${editor.pw}\n`);
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});

test.afterAll(async () => {
  try {
    cli(["user", "delete", editor.name], "y\n");
  } catch {
    // ignore cleanup error
  }
  try {
    kubectl("-n", DBG_NS, "delete", "pod", "-l", "k9w.io/debug", "--ignore-not-found");
    kubectl("-n", "default", "delete", "pod", "-l", "k9w.io/debug", "--ignore-not-found");
  } catch {
    // ignore cleanup error
  }
  await page?.close();
});

test("flag off hides D on pods and nodes and refuses debug over WS", async () => {
  test.setTimeout(120_000);
  await page.goto(`${BASE}/ns/${DBG_NS}/pods`);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).toContainText(`(${DBG_NS})`);
  await loaded(page);

  const meOff = (await api(page, "GET", "/api/me")).body;
  expect(meOff.features.exec).toBe(true);
  expect(meOff.features.debug.enabled).toBe(false);
  expect(meOff.features.debug.node).toBe(false);
  expect(meOff.features.debug.images).toEqual([{ image: "busybox:1.36", description: "" }]);

  // Flag off: Debug (D) is hidden from pod hints and Shift+D flashes disabled without opening dialog.
  await selectRow(page, TARGET_POD);
  await expect(page.locator(".menu .ml").filter({ hasText: /^Debug$/ })).toHaveCount(0);
  await page.keyboard.press("Shift+D");
  await expect(flash()).toContainText(/enable feature-debug in Admin > Server > Debug/i);
  await expect(dialog()).toHaveCount(0);

  // Direct WS debug frame is refused with feature_disabled.
  const fPod = await sendRawDebug(page, {
    op: "debug",
    id: "off1",
    mode: "ephemeral",
    ns: DBG_NS,
    pod: TARGET_POD,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(fPod).toMatchObject({ t: "err", code: 403, reason: "feature_disabled" });

  // Node view also hides Debug node when debug-node-enabled is off.
  await openNodes();
  await selectRow(page, nodeName);
  await expect(page.locator(".menu .ml").filter({ hasText: /^Debug node$/ })).toHaveCount(0);
  const fNode = await sendRawDebug(page, {
    op: "debug",
    id: "off2",
    mode: "node",
    node: nodeName,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(fNode).toMatchObject({ t: "err", code: 403, reason: "feature_disabled" });

  // Admin > Server > Debug hides child settings while feature-debug is off; unsaved toggles reveal them immediately.
  await page.goto(`${BASE}/ns/_/admin/server`);
  await expect(page.locator("#set-row-feature-debug")).toBeVisible();
  await expect(page.locator("#set-row-debug-images")).toHaveCount(0);
  await expect(page.locator("#set-row-debug-node-enabled")).toHaveCount(0);
  await expect(page.locator("#set-row-debug-node-namespace")).toHaveCount(0);
  await page.locator("#set-in-feature-debug").check();
  await expect(page.locator("#set-row-debug-images")).toBeVisible();
  await expect(page.locator("#set-row-debug-node-enabled")).toBeVisible();
  await expect(page.locator("#set-row-debug-node-namespace")).toHaveCount(0);
  await page.locator("#set-in-debug-node-enabled").check();
  await expect(page.locator("#set-row-debug-node-namespace")).toBeVisible();
  await page.locator(".savebar").getByRole("button", { name: /Discard/i }).click();
  await expect(page.locator("#set-row-debug-images")).toHaveCount(0);

  // Enable feature-debug, debug-node-enabled, and update debug-images with the structured JSON-list payload.
  const structuredImages = JSON.stringify([{ image: "busybox:1.36", description: "basic shell tools" }]);
  await putSettings(
    page,
    { "feature-debug": "true", "debug-node-enabled": "true", "debug-images": structuredImages },
    (m) => m?.features?.debug?.enabled === true && m?.features?.debug?.images?.[0]?.description === "basic shell tools",
  );
  const meOn = (await api(page, "GET", "/api/me")).body;
  expect(meOn.features.debug.enabled).toBe(true);
  expect(meOn.features.debug.node).toBe(true);
  expect("customImages" in meOn.features.debug).toBe(false);
  expect(meOn.features.debug.images).toEqual([{ image: "busybox:1.36", description: "basic shell tools" }]);
  expect(meOn.features.debug.profiles).toEqual(["general", "baseline", "restricted", "netadmin"]);

  // Admin > Server exposes debug-images as kind "json-list" and renders the structured row editor.
  const adminSettings = (await api(page, "GET", "/api/admin/settings")).body;
  const dbgImgSetting = adminSettings.settings.find((s) => s.key === "debug-images");
  expect(dbgImgSetting).toMatchObject({ key: "debug-images", group: "debug", kind: "json-list", value: structuredImages });

  await page.goto(`${BASE}/ns/_/admin/server`);
  const imgRow = page.locator("#set-row-debug-images");
  await expect(imgRow).toBeVisible();
  await expect(imgRow.locator(".dbg-img-ref").first()).toHaveValue("busybox:1.36");
  await expect(imgRow.locator(".dbg-img-desc").first()).toHaveValue("basic shell tools");

  // Exercise add, inline duplicate validation, reorder, remove, and Discard in the row editor.
  await imgRow.locator(".dbg-img-add").click();
  await expect(imgRow.locator(".dbg-img-row")).toHaveCount(2);
  await imgRow.locator(".dbg-img-ref").nth(1).fill("docker.io/library/busybox:1.36");
  await expect(imgRow).toContainText(/duplicate image/i);
  await imgRow.locator(".dbg-img-ref").nth(1).fill("alpine:3.21");
  await imgRow.locator(".dbg-img-desc").nth(1).fill("apk tools");
  await imgRow.locator(".dbg-img-up").nth(1).click();
  await expect(imgRow.locator(".dbg-img-ref").first()).toHaveValue("alpine:3.21");
  await imgRow.locator(".dbg-img-del").nth(1).click();
  await expect(imgRow.locator(".dbg-img-row")).toHaveCount(1);
  await expect(imgRow.locator(".dbg-img-ref").first()).toHaveValue("alpine:3.21");
  await page.locator(".savebar").getByRole("button", { name: /Discard/i }).click();
  await expect(imgRow.locator(".dbg-img-ref").first()).toHaveValue("busybox:1.36");
});

test("unlisted image refused; dialog explains options; sysadmin hidden and refused unless enabled", async () => {
  test.setTimeout(120_000);
  await openPods();
  await selectRow(page, TARGET_POD);
  await expect(page.locator(".menu .ml").filter({ hasText: /^Debug$/ })).toHaveCount(1);

  await page.keyboard.press("Shift+D");
  await expect(dialog()).toBeVisible();
  // Image control is always an allowlist Select button showing "image — description", never a free-text input.
  await expect(dialog().locator("button#dbg-image")).toBeVisible();
  await expect(dialog().locator("button#dbg-image")).toHaveAttribute("data-value", "busybox:1.36");
  await expect(dialog().locator("button#dbg-image")).toContainText("busybox:1.36 — basic shell tools");
  await expect(dialog().locator("input#dbg-image")).toHaveCount(0);
  // Every option shows a dim explanatory help line that updates with selection.
  await expect(dialog().locator('[data-dbg-help="mode"]')).toContainText(/cannot be removed/i);
  await expect(dialog().locator('[data-dbg-help="image"]')).toContainText(/basic shell tools.*admin list/i);
  await expect(dialog().locator('[data-dbg-help="profile"]')).toContainText(/kubectl default/i);
  await expect(dialog().locator('[data-dbg-help="target"]')).toContainText(/\/proc\/<pid>\/root/);
  await expect(dialog().locator('[data-dbg-help="command"]')).toContainText(/netshoot/i);
  await choose(dialog().locator("#dbg-profile"), "netadmin");
  await expect(dialog().locator('[data-dbg-help="profile"]')).toContainText(/NET_ADMIN/);
  // Sysadmin profile is NOT offered by default.
  await expectOptions(dialog().locator("#dbg-profile"), ["general", "baseline", "restricted", "netadmin"]);
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);

  // Direct WS with unlisted custom image -> 403 image_not_allowed.
  const badImg = await sendRawDebug(page, {
    op: "debug",
    id: "img1",
    mode: "ephemeral",
    ns: DBG_NS,
    pod: TARGET_POD,
    image: "alpine:3.21",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(badImg).toMatchObject({ t: "err", code: 403, reason: "image_not_allowed" });

  // Direct WS with sysadmin profile while disabled -> 403 profile_not_allowed.
  const badProf = await sendRawDebug(page, {
    op: "debug",
    id: "prof1",
    mode: "ephemeral",
    ns: DBG_NS,
    pod: TARGET_POD,
    image: "busybox:1.36",
    profile: "sysadmin",
    cols: 80,
    rows: 24,
  });
  expect(badProf).toMatchObject({ t: "err", code: 403, reason: "profile_not_allowed" });

  // Enable sysadmin profile -> offered in dialog with privileged warning, then turn off again.
  await putSettings(page, { "debug-sysadmin-profile": "true" });
  await openPods();
  await selectRow(page, TARGET_POD);
  await page.keyboard.press("Shift+D");
  await expect(dialog()).toBeVisible();
  await expectOptions(dialog().locator("#dbg-profile"), ["general", "baseline", "restricted", "netadmin", "sysadmin"]);
  await choose(dialog().locator("#dbg-profile"), "sysadmin");
  await expect(dialog().locator(".confirm-warn")).toContainText(/privileged/i);
  await page.keyboard.press("Escape");
  await expect(dialog()).toHaveCount(0);
  await putSettings(page, { "debug-sysadmin-profile": "false" });
});

test("admin node debug sees /host/etc/os-release and deletes pod on exit", async () => {
  test.setTimeout(150_000);
  await openNodes();
  await selectRow(page, nodeName);
  await expect(page.locator(".menu .ml").filter({ hasText: /^Debug node$/ })).toHaveCount(1);

  await page.keyboard.press("Shift+D");
  await expect(dialog()).toBeVisible();
  await expect(dialog()).toContainText(`Debug node ${nodeName}`);
  await expect(dialog().locator('[data-dbg-mode="node"]')).toContainText("Node");
  await dialog().getByRole("button", { name: "<OK>" }).click();

  await expect(page.locator("[data-shell-banner]")).toContainText("<<K9w-Debug>>", { timeout: 60_000 });
  await waitTerm(page, PROMPT, 30_000);

  await page.locator(".term-host").click();
  await page.keyboard.type("cat /host/etc/os-release\r");
  await waitTerm(page, /PRETTY_NAME=|ID=/, 20_000);

  await page.keyboard.type("exit\r");
  await expect(page.locator(".banner")).toContainText("Debug session ended (exit 0).", { timeout: 30_000 });
  await expect(page.locator(".banner")).toContainText("Debug pod deleted.");
  await expect.poll(() => debugPods("default", "node"), { timeout: 30_000 }).toEqual([]);

  await page.keyboard.press("Escape");
  await signOut(page);
});

test("editor: ephemeral debug runs echo ok, copy pod created and deleted, node debug refused", async () => {
  test.setTimeout(180_000);
  await page.goto(`${BASE}/ns/${DBG_NS}/pods`);
  await signIn(page, editor);
  await enroll(page, editor);
  await expect(title(page)).toContainText(`(${DBG_NS})`);
  await loaded(page);

  const meEd = (await api(page, "GET", "/api/me")).body;
  expect(meEd.features.debug.enabled).toBe(true);
  expect(meEd.features.debug.node).toBe(false);

  // 1) Ephemeral debug on the no-shell pause pod runs `echo ok` and shows output.
  await selectRow(page, TARGET_POD);
  await expect(page.locator(".menu .ml").filter({ hasText: /^Debug$/ })).toHaveCount(1);
  await page.keyboard.press("Shift+D");
  await expect(dialog()).toBeVisible();
  await expect(dialog().locator("#dbg-mode")).toHaveAttribute("data-value", "ephemeral");
  await expect(dialog().locator("#dbg-target")).toHaveAttribute("data-value", "pause");
  await dialog().getByRole("button", { name: "<OK>" }).click();

  await expect(page.locator("[data-shell-banner]")).toContainText(`Pod: ${DBG_NS}/${TARGET_POD}`, { timeout: 60_000 });
  await waitTerm(page, PROMPT, 30_000);
  await page.locator(".term-host").click();
  await page.keyboard.type("echo ok-ephemeral-e2e\r");
  await waitTerm(page, /ok-ephemeral-e2e/, 20_000);
  await page.keyboard.type("exit\r");
  await expect(page.locator(".banner")).toContainText("Debug session ended (exit 0).", { timeout: 30_000 });
  await expect(page.locator(".banner")).toContainText("The ephemeral container stays in the pod until the pod is replaced.");
  await page.keyboard.press("Escape");

  // Ephemeral container is visible in Containers view.
  await expect(title(page)).toContainText(`Pods(${DBG_NS})`);
  await selectRow(page, TARGET_POD);
  await page.keyboard.press("Enter");
  await expect(title(page)).toContainText(`Containers(${DBG_NS}/${TARGET_POD})`);
  await expect(page.locator("#main-grid .tbody")).toContainText(/debugger-[a-z0-9]{5}/, { timeout: 15_000 });
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText(`Pods(${DBG_NS})`);

  // 2) Copy pod is created, runs `echo ok`, and is deleted after exit.
  await selectRow(page, TARGET_POD);
  await page.keyboard.press("Shift+D");
  await expect(dialog()).toBeVisible();
  await choose(dialog().locator("#dbg-mode"), "copy");
  await expect(dialog().locator("#dbg-strip-labels")).toBeChecked();
  // Unchecking Strip labels displays the ReplicaSet/Service adoption warning; re-check before launching.
  await dialog().locator("#dbg-strip-labels").uncheck();
  await expect(dialog().locator(".confirm-warn")).toContainText(/ReplicaSet|Service/);
  await dialog().locator("#dbg-strip-labels").check();
  await dialog().getByRole("button", { name: "<OK>" }).click();

  await expect(page.locator("[data-shell-banner]")).toContainText(`${TARGET_POD}-debug-`, { timeout: 60_000 });
  await waitTerm(page, PROMPT, 30_000);

  // Verify the copy pod exists in Kubernetes with k9w labels while the session is active.
  const activeCopies = debugPods(DBG_NS, "copy");
  expect(activeCopies.length).toBe(1);
  const copyLabels = kubectl("-n", DBG_NS, "get", "pod", activeCopies[0], "-o", "jsonpath={.metadata.labels.app\\.kubernetes\\.io/managed-by}").trim();
  expect(copyLabels).toBe("k9w");

  await page.locator(".term-host").click();
  await page.keyboard.type("echo ok-copy-e2e\r");
  await waitTerm(page, /ok-copy-e2e/, 20_000);
  await page.keyboard.type("exit\r");
  await expect(page.locator(".banner")).toContainText("Debug session ended (exit 0).", { timeout: 30_000 });
  await expect(page.locator(".banner")).toContainText("Debug pod deleted.");
  await expect.poll(() => debugPods(DBG_NS, "copy"), { timeout: 30_000 }).toEqual([]);
  await page.keyboard.press("Escape");

  // 3) Editor is refused node debug (Gate 7: role_required), no node pod created.
  const edNode = await sendRawDebug(page, {
    op: "debug",
    id: "ednode1",
    mode: "node",
    node: nodeName,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(edNode).toMatchObject({ t: "err", code: 403, reason: "role_required" });
  expect(debugPods("default", "node")).toEqual([]);
  await signOut(page);
});

test("viewer: D is hidden and ephemeral, copy, and node debug are refused", async () => {
  test.setTimeout(120_000);
  await page.goto(`${BASE}/ns/${DBG_NS}/pods`);
  await signIn(page, viewer);
  await enroll(page, viewer);
  await expect(title(page)).toContainText(`(${DBG_NS})`);
  await loaded(page);

  await selectRow(page, TARGET_POD);
  // Viewer hints omit Debug.
  await expect(page.locator(".menu .ml").filter({ hasText: /^Debug$/ })).toHaveCount(0);

  // Direct WS refusals: ephemeral & copy -> 403 rbac; node -> 403 role_required.
  const vEph = await sendRawDebug(page, {
    op: "debug",
    id: "veph",
    mode: "ephemeral",
    ns: DBG_NS,
    pod: TARGET_POD,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(vEph).toMatchObject({ t: "err", code: 403, reason: "rbac" });

  const vCopy = await sendRawDebug(page, {
    op: "debug",
    id: "vcopy",
    mode: "copy",
    ns: DBG_NS,
    pod: TARGET_POD,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(vCopy).toMatchObject({ t: "err", code: 403, reason: "rbac" });
  expect(debugPods(DBG_NS, "copy")).toEqual([]);

  const vNode = await sendRawDebug(page, {
    op: "debug",
    id: "vnode",
    mode: "node",
    node: nodeName,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(vNode).toMatchObject({ t: "err", code: 403, reason: "role_required" });

  // Pressing Shift+D as viewer still reaches Kubernetes RBAC and displays the refusal clearly.
  await page.keyboard.press("Shift+D");
  await expect(dialog()).toBeVisible();
  await dialog().getByRole("button", { name: "<OK>" }).click();
  await expect(page.locator(".banner.err")).toContainText(/refused by Kubernetes RBAC/i, { timeout: 20_000 });
  await page.keyboard.press("Escape");

  // Audit log recorded both allowed and denied debug events.
  const log = serverLog();
  expect(log).toContain('"action":"debug_start"');
  expect(log).toContain('"action":"debug_end"');
  expect(log).toContain("reason=image_not_allowed");
  expect(log).toContain("reason=profile_not_allowed");
  expect(log).toContain("reason=role_required");

  await expectClean(page, w, [/Failed to load resource/]);
  await signOut(page);
});
