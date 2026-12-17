// Local mode debug containers e2e (ADR 0027 / per-cluster controls):
// - flag off hides D, hides child settings under feature-debug, shows read-only sweeper block, omits retired node keys
// - global feature-debug on keeps cluster off until enabled in Admin > Clusters > Edit > Debug
// - Debug tab Test button detects a PSA-restricted namespace and passes on default
// - node debug refused when cluster node switch is off, and PSA refusal names the namespace & fix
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
const PSA_NS = "k9w-e2e-psa-restricted";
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
  // Create a PSA-restricted namespace to verify Debug tab Test and node-debug PSA error mapping.
  kubectl("create", "namespace", PSA_NS, "--dry-run=client", "-o", "yaml");
  try {
    kubectl("create", "namespace", PSA_NS);
  } catch {
    // already exists
  }
  kubectl("label", "namespace", PSA_NS, "pod-security.kubernetes.io/enforce=restricted", "--overwrite");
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
    kubectl("delete", "namespace", PSA_NS, "--ignore-not-found", "--wait=false");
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
  // No --debug-images flag (a flag would lock the field against the console edit below): the defaults.
  expect(meOff.features.debug.images.map((i) => i.image)).toEqual(["busybox:1.36", "nicolaka/netshoot:v0.13", "alpine:3.21"]);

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

  // Admin > Server > Debug hides child settings while feature-debug is off, omits retired node keys, and shows read-only Sweeper status.
  await page.goto(`${BASE}/ns/_/admin/server`);
  await expect(page.locator("#set-row-feature-debug")).toBeVisible();
  await expect(page.locator("#set-row-debug-images")).toHaveCount(0);
  await expect(page.locator("#set-row-debug-node-enabled")).toHaveCount(0);
  await expect(page.locator("#set-row-debug-node-namespace")).toHaveCount(0);
  const sweeperRow = page.locator("#set-row-debug-sweeper");
  await expect(sweeperRow).toBeVisible();
  await expect(sweeperRow).toContainText(/Sweeper:\s*off/i);
  await expect(sweeperRow).toContainText(/debug\.sweeper\.enabled/);
  await expect(sweeperRow.locator("input")).toHaveCount(0);
  await page.locator("#set-in-feature-debug").check();
  await expect(page.locator("#set-row-debug-images")).toBeVisible();
  await expect(page.locator("#set-row-debug-sysadmin-profile")).toBeVisible();
  await expect(page.locator("#set-row-debug-pod-ttl")).toBeVisible();
  await expect(page.locator("#set-row-debug-node-enabled")).toHaveCount(0);
  await expect(page.locator("#set-row-debug-node-namespace")).toHaveCount(0);
  await page.locator(".savebar").getByRole("button", { name: /Discard/i }).click();
  await expect(page.locator("#set-row-debug-images")).toHaveCount(0);

  // Enable global feature-debug and update debug-images; pod debug on the primary cluster follows it, node debug stays off.
  const structuredImages = JSON.stringify([{ image: "busybox:1.36", description: "basic shell tools" }]);
  await putSettings(
    page,
    { "feature-debug": "true", "debug-images": structuredImages },
    (m) => m?.features?.debug?.images?.[0]?.description === "basic shell tools",
  );
  const meGlobalOnly = (await api(page, "GET", "/api/me")).body;
  expect(meGlobalOnly.features.debug.enabled).toBe(true);
  expect(meGlobalOnly.features.debug.node).toBe(false);
  expect("customImages" in meGlobalOnly.features.debug).toBe(false);
  const primaryDefault = (await api(page, "GET", "/api/admin/clusters/default/debug")).body;
  expect(primaryDefault).toMatchObject({ enabled: true, nodeEnabled: false, nodeNamespace: "default", source: "default" });

  // Turning the primary cluster's switch off refuses pod debug even when global feature-debug is on.
  const offRes = await api(page, "PUT", "/api/admin/clusters/default/debug", { enabled: false, nodeEnabled: false, nodeNamespace: "default" });
  expect(offRes.status).toBe(200);
  const meClusterOff = (await api(page, "GET", "/api/me")).body;
  expect(meClusterOff.features.debug.enabled).toBe(false);
  const fClusterOff = await sendRawDebug(page, {
    op: "debug",
    id: "cloff1",
    mode: "ephemeral",
    ns: DBG_NS,
    pod: TARGET_POD,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(fClusterOff).toMatchObject({ t: "err", code: 403, reason: "feature_disabled" });

  // Admin > Server exposes debug-images as kind "json-list", debugSweeper read-only, and omits retired node keys.
  const adminSettings = (await api(page, "GET", "/api/admin/settings")).body;
  const dbgImgSetting = adminSettings.settings.find((s) => s.key === "debug-images");
  expect(dbgImgSetting).toMatchObject({ key: "debug-images", group: "debug", kind: "json-list", value: structuredImages });
  expect(adminSettings.settings.some((s) => s.key === "debug-node-enabled" || s.key === "debug-node-namespace")).toBe(false);
  expect(adminSettings.debugSweeper).toMatchObject({ enabled: false });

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

  // Open Admin > Clusters > Edit > Debug tab on primary cluster: run Test on PSA-restricted namespace, then enable pod debug ONLY (node debug still off).
  await page.goto(`${BASE}/ns/_/admin/clusters`);
  await loaded(page);
  const primaryRow = page.locator("#main-grid .tbody .tr").first();
  await primaryRow.getByRole("button", { name: "edit", exact: true }).click();
  const clEdit = page.locator(".dialog-cluster-edit");
  await expect(clEdit).toBeVisible();
  await clEdit.locator('.ce-tabs [role="tab"]', { hasText: "Debug" }).click();
  await expect(clEdit.locator("#cdbg-enabled")).toBeVisible();
  await expect(clEdit.locator("#cdbg-enabled")).not.toBeChecked();
  await expect(clEdit.locator("#cdbg-node-enabled")).toHaveCount(0);
  await expect(clEdit.locator("#cdbg-node-ns")).toHaveCount(0);
  await expect(clEdit.locator("#cdbg-test")).toHaveCount(0);

  // Turn Debug containers on -> Node debug switch and Test become visible; namespace stays hidden until Node debug is on.
  await clEdit.locator("#cdbg-enabled").click();
  await expect(clEdit.locator("#cdbg-enabled")).toBeChecked();
  await expect(clEdit.locator("#cdbg-node-enabled")).toBeVisible();
  await expect(clEdit.locator("#cdbg-node-enabled")).not.toBeChecked();
  await expect(clEdit.locator("#cdbg-test")).toBeVisible();
  await expect(clEdit.locator("#cdbg-node-ns")).toHaveCount(0);

  // Turn Node debug on to verify PSA-restricted namespace detection, then turn Node debug back off.
  await clEdit.locator("#cdbg-node-enabled").click();
  await expect(clEdit.locator("#cdbg-node-enabled")).toBeChecked();
  await expect(clEdit.locator("#cdbg-node-ns")).toBeVisible();

  // Test button detects PSA-restricted namespace and shows the kubectl label fix.
  await clEdit.locator("#cdbg-node-ns").fill(PSA_NS);
  await clEdit.locator("#cdbg-test").click();
  const testResults = clEdit.locator("[data-debug-test-results]");
  await expect(testResults).toBeVisible({ timeout: 15_000 });
  await expect(testResults.locator('[data-debug-check="namespace_exists"]')).toHaveAttribute("data-status", "ok");
  await expect(testResults.locator('[data-debug-check="namespace_protected"]')).toHaveAttribute("data-status", "ok");
  await expect(testResults.locator('[data-debug-check="pod_security"]')).toHaveAttribute("data-status", "fail");
  await expect(testResults.locator('[data-debug-check="pod_security"]')).toContainText(/restricted/i);
  await expect(testResults.locator('[data-debug-check="pod_security"]')).toContainText(/pod-security\.kubernetes\.io\/enforce=privileged/);

  // Test button passes on default namespace.
  await clEdit.locator("#cdbg-node-ns").fill("default");
  await clEdit.locator("#cdbg-test").click();
  await expect(testResults.locator('[data-debug-check="pod_security"]')).toHaveAttribute("data-status", "ok", { timeout: 15_000 });

  // Turn Node debug back off so pod debug saves ON while node debug saves OFF.
  await clEdit.locator("#cdbg-node-enabled").click();
  await expect(clEdit.locator("#cdbg-node-enabled")).not.toBeChecked();
  await expect(clEdit.locator("#cdbg-node-ns")).toHaveCount(0);
  await expect(clEdit.locator("#cdbg-test")).toBeVisible();
  await clEdit.getByRole("button", { name: "<s> Save" }).click();
  await expect(clEdit).toHaveCount(0, { timeout: 15_000 });

  const mePodOnly = (await api(page, "GET", "/api/me")).body;
  expect(mePodOnly.features.debug.enabled).toBe(true);
  expect(mePodOnly.features.debug.node).toBe(false);
  expect(mePodOnly.features.debug.images).toEqual([{ image: "busybox:1.36", description: "basic shell tools" }]);
  expect(mePodOnly.features.debug.profiles).toEqual(["general", "baseline", "restricted", "netadmin"]);

  // With cluster node debug switch OFF, node debug is hidden and refused over WS.
  await openNodes();
  await selectRow(page, nodeName);
  await expect(page.locator(".menu .ml").filter({ hasText: /^Debug node$/ })).toHaveCount(0);
  const fNodeClusterOff = await sendRawDebug(page, {
    op: "debug",
    id: "nodeoff1",
    mode: "node",
    node: nodeName,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(fNodeClusterOff).toMatchObject({ t: "err", code: 403, reason: "feature_disabled" });
  expect(debugPods("default", "node")).toEqual([]);

  // Point node debug temporarily at PSA-restricted namespace to verify pod_security error mapping, then switch to default.
  const putPsa = await api(page, "PUT", "/api/admin/clusters/default/debug", {
    enabled: true,
    nodeEnabled: true,
    nodeNamespace: PSA_NS,
  });
  expect(putPsa.status).toBe(200);
  const fNodePsa = await sendRawDebug(page, {
    op: "debug",
    id: "nodepsa1",
    mode: "node",
    node: nodeName,
    image: "busybox:1.36",
    profile: "general",
    cols: 80,
    rows: 24,
  });
  expect(fNodePsa).toMatchObject({ t: "err", code: 403, reason: "pod_security" });
  expect(fNodePsa.message).toContain(PSA_NS);
  expect(fNodePsa.message).toContain("pod-security.kubernetes.io/enforce=privileged");

  const putOk = await api(page, "PUT", "/api/admin/clusters/default/debug", {
    enabled: true,
    nodeEnabled: true,
    nodeNamespace: "default",
  });
  expect(putOk.status).toBe(200);
  const meOn = (await api(page, "GET", "/api/me")).body;
  expect(meOn.features.debug.enabled).toBe(true);
  expect(meOn.features.debug.node).toBe(true);
  expect(meOn.features.debug.nodeNamespace).toBe("default");
});

test("unlisted image refused; dialog explains options; sysadmin hidden and refused unless enabled", async () => {
  test.setTimeout(120_000);
  await openPods();
  await selectRow(page, TARGET_POD);
  await expect(page.locator(".menu .ml").filter({ hasText: /^Debug$/ })).toHaveCount(1);

  await page.keyboard.press("Shift+D");
  await expect(dialog()).toBeVisible();
  // Image control is always an allowlist Select button showing the image (its description sits under it in the list), never a free-text input.
  await expect(dialog().locator("button#dbg-image")).toBeVisible();
  await expect(dialog().locator("button#dbg-image")).toHaveAttribute("data-value", "busybox:1.36");
  await expect(dialog().locator("button#dbg-image")).toContainText("busybox:1.36");
  await expect(dialog().locator("input#dbg-image")).toHaveCount(0);
  // A dropdown explains each of its choices inside the open list (no ⓘ next to it); other fields keep the ⓘ.
  const optDesc = async (sel, value, re) => {
    await dialog().locator(sel).click();
    await expect(page.locator(`.k-opt[data-value="${value}"] .k-opt-desc`)).toContainText(re);
    await page.keyboard.press("Escape");
    await expect(page.locator(".k-opt")).toHaveCount(0);
  };
  await expect(dialog().locator('[data-dbg-help="mode"]')).toHaveCount(0);
  await expect(dialog().locator('[data-dbg-help="profile"]')).toHaveCount(0);
  await optDesc("#dbg-mode", "ephemeral", /cannot be removed/i);
  await optDesc("#dbg-mode", "copy", /CrashLoopBackOff/);
  await optDesc("#dbg-profile", "general", /kubectl default/i);
  await optDesc("#dbg-profile", "netadmin", /NET_ADMIN/);
  await optDesc("#dbg-target", "", /only the pod network/);
  await expect(dialog()).toBeVisible();
  await expect(dialog().locator('[data-dbg-help="command"]')).toContainText(/netshoot/i);
  // Keyboard focus opens the focused field's InfoTip tooltip (an Esc would close the tip and the
  // dialog together: a tip opened by focus never costs an extra Esc).
  // Wait out the pointer guard of the last click, then move focus in from another field.
  await page.waitForTimeout(200);
  await dialog().locator("#dbg-image").focus();
  await dialog().locator("#dbg-command").focus();
  await expect(dialog().locator('[data-dbg-help="command"]')).toBeVisible();
  await expect(dialog().locator('[data-dbg-help="command"]')).toContainText(/netshoot/i);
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
  await expect(dialog().locator(".confirm-warn:not(.dbg-problem)")).toContainText(/privileged/i);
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
  await expect(dialog().locator('[data-dbg-node-ns="default"]')).toHaveText("default");
  await dialog().getByRole("button", { name: "<OK>" }).click();

  await expect(page.locator("[data-shell-banner]")).toContainText("<<K9w-Debug>>", { timeout: 60_000 });
  await waitTerm(page, new RegExp(`@${nodeName}:.*#\\s*$`, "m"), 30_000);

  await page.locator(".term-slot .term-host").click();
  // Node debug ghost suggestion: chroot /host
  await page.keyboard.type("chroot /h");
  const ghost = page.locator(".term-ghost");
  await expect(ghost).toBeVisible();
  await expect(ghost).toHaveText("ost");
  await page.keyboard.press("Tab");
  await expect(ghost).toBeHidden();
  await page.keyboard.press("Control+u");
  await page.keyboard.type("cat /host/etc/os-release\r");
  await waitTerm(page, /PRETTY_NAME=|ID=/, 20_000);

  await page.keyboard.type("exit\r");
  // The tab gets the ended mark; the reason and the cleanup show in the flash.
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-ended/, { timeout: 30_000 });
  await expect(page.locator(".flash").first()).toContainText("Debug session ended (exit 0).");
  await expect(page.locator(".flash").first()).toContainText("Debug pod deleted.");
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
  await waitTerm(page, new RegExp(`@${TARGET_POD}:.*#\\s*$`, "m"), 30_000);
  await page.locator(".term-slot .term-host").click();
  await page.keyboard.type("echo ok-ephemeral-e2e\r");
  await waitTerm(page, /ok-ephemeral-e2e/, 20_000);
  await page.keyboard.type("exit\r");
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-ended/, { timeout: 30_000 });
  await expect(page.locator(".flash").first()).toContainText("Debug session ended (exit 0).");
  await expect(page.locator(".flash").first()).toContainText("The ephemeral container stays in the pod until the pod is replaced.");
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
  await expect(dialog().locator(".confirm-warn:not(.dbg-problem)")).toContainText(/ReplicaSet|Service/);
  await dialog().locator("#dbg-strip-labels").check();
  await dialog().getByRole("button", { name: "<OK>" }).click();

  await expect(page.locator("[data-shell-banner]")).toContainText(`${TARGET_POD}-debug-`, { timeout: 60_000 });
  await waitTerm(page, new RegExp(`@${TARGET_POD}:.*#\\s*$`, "m"), 30_000);

  // Verify the copy pod exists in Kubernetes with k9w labels while the session is active.
  const activeCopies = debugPods(DBG_NS, "copy");
  expect(activeCopies.length).toBe(1);
  const copyLabels = kubectl("-n", DBG_NS, "get", "pod", activeCopies[0], "-o", "jsonpath={.metadata.labels.app\\.kubernetes\\.io/managed-by}").trim();
  expect(copyLabels).toBe("k9w");

  await page.locator(".term-slot .term-host").click();
  await page.keyboard.type("echo ok-copy-e2e\r");
  await waitTerm(page, /ok-copy-e2e/, 20_000);
  await page.keyboard.type("exit\r");
  // The tab gets the ended mark; the reason and the cleanup show in the flash.
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-ended/, { timeout: 30_000 });
  await expect(page.locator(".flash").first()).toContainText("Debug session ended (exit 0).");
  await expect(page.locator(".flash").first()).toContainText("Debug pod deleted.");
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
  await expect(page.locator(".flash.flash-err").first()).toContainText(/refused by Kubernetes RBAC/i, { timeout: 20_000 });
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-ended/);
  await page.keyboard.press("Escape");

  // Audit log recorded allowed, denied, and per-cluster debug admin events.
  const log = serverLog();
  expect(log).toContain('"action":"debug_start"');
  expect(log).toContain('"action":"debug_end"');
  expect(log).toContain('"action":"cluster_debug_settings"');
  expect(log).toContain('"action":"cluster_debug_test"');
  expect(log).toContain("reason=image_not_allowed");
  expect(log).toContain("reason=profile_not_allowed");
  expect(log).toContain("reason=role_required");

  await expectClean(page, w, [/Failed to load resource/]);
  await signOut(page);
});
