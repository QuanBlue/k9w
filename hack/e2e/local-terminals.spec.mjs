// Terminal tabs e2e (runs in the local-debug mode, after local-debug.spec.mjs, with its fixtures and flags):
// - two node debug tabs: Shift+D on the node opens the first, alt-t (the "+" picker) the second
// - the tab bar names both; alt-1 / alt-2 and a click switch between them; each keeps its own shell
// - typing in each tab reaches only that tab's session
// - upload a small file into /tmp of the active tab, read it back in the shell, then download it
// - the header counts the terminals and leads back; alt-w asks first and deletes the debug pod
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { api, BASE, command, enroll, kubectl, loaded, selectRow, signIn, signOut, title, trackCsp, watch, expectClean, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh local-debug`);
  return v;
};
const BIN = env("E2E_BIN");
const USERS = env("E2E_USERS_FILE");
// An admin of its own: the admin of local-debug.spec.mjs is enrolled there and its TOTP secret is not shared.
const admin = { name: "e2e-term-admin", pw: `e2e-${Math.random().toString(36).slice(2)}${Date.now()}`, secret: "", recovery: [] };

/** @type {import("@playwright/test").Page} */
let page;
let w;
let nodeName = "";

const cli = (args, input) => execFileSync(BIN, [...args, "--users-file", USERS], { input, encoding: "utf8", stdio: ["pipe", "pipe", "pipe"] });

function debugPods(mode) {
  const out = kubectl("-n", "default", "get", "pods", "-l", `k9w.io/debug=${mode}`, "-o", "jsonpath={.items[*].metadata.name}").trim();
  return out ? out.split(/\s+/) : [];
}

const tabs = () => page.locator("[data-term-tab]");
const activeTab = () => page.locator(".term-tab-active");
const dialog = () => page.locator(".dbg-dialog");
/** The screen of the terminal in the (only) pane: parked terminals sit outside .term-slot. */
const screen = () => page.locator(".term-slot .xterm-rows").first();

async function waitScreen(re, timeout = 30_000) {
  await expect.poll(async () => (await screen().innerText().catch(() => "")) ?? "", { timeout, intervals: [200, 400, 800] }).toMatch(re);
}

async function typeInTerm(text) {
  await page.locator(".term-slot .term-host").first().click();
  await page.keyboard.type(text);
}

/** Accepts the debug dialog as it opens (node mode, default image and profile) and waits for the shell. */
async function startNodeDebug() {
  await expect(dialog()).toBeVisible();
  await expect(dialog()).toContainText(`Debug node ${nodeName}`);
  await dialog().getByRole("button", { name: "<OK>" }).click();
  await expect(activeTab()).toHaveClass(/term-tab-live/, { timeout: 90_000 });
  await waitScreen(new RegExp(`@${nodeName}:.*#\\s*$`, "m"), 30_000);
}

test.beforeAll(async ({ browser }) => {
  nodeName = kubectl("get", "nodes", "-o", "jsonpath={.items[0].metadata.name}").trim();
  cli(["user", "add", admin.name, "--group", "k9w:super-admin", "--password"], `${admin.pw}\n`);
  page = await browser.newPage({ viewport: { width: 1400, height: 820 }, acceptDownloads: true });
  w = watch(page);
  await trackCsp(page);
});

test.afterAll(async () => {
  try {
    cli(["user", "delete", admin.name], "y\n");
  } catch {
    // ignore cleanup error
  }
  try {
    kubectl("-n", "default", "delete", "pod", "-l", "k9w.io/debug=node", "--ignore-not-found");
  } catch {
    // ignore cleanup error
  }
  await page?.close();
});

test("two node debug tabs: switch, type in each, upload and download a file", async () => {
  test.setTimeout(300_000);
  await page.goto(`${BASE}/ns/_/nodes`);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).toContainText("Nodes[");
  await loaded(page);

  // Debug on, node debug on for the primary cluster (local-debug.spec.mjs may have left either off).
  const settings = await api(page, "PUT", "/api/admin/settings", { values: { "feature-debug": "true" } });
  // Already on (local-debug.spec.mjs turns it on): 400 nothing_to_change.
  if (settings.body?.error?.code !== "nothing_to_change") expect([200, 202], JSON.stringify(settings.body)).toContain(settings.status);
  await expect.poll(async () => (await api(page, "GET", "/api/me").catch(() => ({ body: {} }))).body?.features?.debug?.enabled, { timeout: 15_000 }).toBe(true);
  const put = await api(page, "PUT", "/api/admin/clusters/default/debug", { enabled: true, nodeEnabled: true, nodeNamespace: "default" });
  expect(put.status, JSON.stringify(put.body)).toBe(200);
  const me = (await api(page, "GET", "/api/me")).body;
  expect(me.features.debug.node).toBe(true);
  const fileMax = me.terminal?.fileMaxBytes ?? 20 << 20;
  expect(fileMax).toBeGreaterThan(1024);
  await page.reload();
  await loaded(page);

  // Tab 1: Shift+D on the node, as before; it lands in the terminal area.
  await selectRow(page, nodeName);
  await page.keyboard.press("Shift+D");
  await startNodeDebug();
  await expect(page).toHaveURL(/\/ns\/_\/k9w-terminals/);
  await expect(tabs()).toHaveCount(1);
  await expect(page.locator("[data-shell-tip]")).toContainText("chroot /host bash --norc");

  // Tab 2: alt-t opens the picker; Tab twice switches it to Debug a node, the node is found by name.
  await page.keyboard.press("Alt+KeyT");
  const picker = page.locator(".term-picker");
  await expect(picker).toBeVisible();
  // The only cluster starts open, and its namespaces are indented under it, in every mode.
  const indent = (kind) => picker.locator(`.term-pick-t-${kind}`).first().evaluate((el) => parseFloat(getComputedStyle(el).paddingLeft));
  await expect(picker.locator(".term-pick-t-cluster")).toHaveAttribute("aria-expanded", "true", { timeout: 20_000 });
  await expect(picker.locator(".term-pick-t-ns").first()).toBeVisible();
  expect(await indent("ns")).toBeGreaterThan((await indent("cluster")) + 10);
  await picker.locator(".term-pick-t-ns").last().click();
  await expect(picker.locator(".term-pick-t-pod").first()).toBeVisible();
  expect(await indent("pod")).toBeGreaterThan((await indent("ns")) + 10);
  await xshot(page, "term-picker-tree");
  await page.keyboard.press("Tab");
  await expect(picker.getByRole("radio", { name: /Debug a pod/ })).toHaveAttribute("aria-checked", "true");
  await page.keyboard.press("Tab");
  await expect(picker.getByRole("radio", { name: /Debug a node/ })).toHaveAttribute("aria-checked", "true");
  await page.keyboard.type(nodeName);
  const row = picker.locator(`[data-term-pick$="/node//${nodeName}"]`);
  await expect(row).toBeVisible({ timeout: 20_000 });
  await row.click();
  await startNodeDebug();
  await expect(tabs()).toHaveCount(2);
  await expect(tabs().nth(0)).toContainText(`node/${nodeName}`);
  await expect(tabs().nth(1)).toContainText(`node/${nodeName}`);
  await expect(tabs().nth(1)).toHaveClass(/term-tab-active/);
  await expect.poll(() => debugPods("node").length, { timeout: 30_000 }).toBe(2);

  // Esc at the prompt hands the keyboard to the page: ":" opens the prompt, and Esc goes back in.
  const inTerm = () => page.evaluate(() => !!document.activeElement?.closest(".xterm"));
  await expect.poll(inTerm).toBe(true);
  await page.keyboard.press("Escape");
  await expect.poll(inTerm).toBe(false);
  await expect(page.locator(".term-frame")).toContainText("back to the terminal");
  await xshot(page, "term-escaped");
  await page.keyboard.press("Escape");
  await expect.poll(inTerm).toBe(true);
  // vi keeps its Esc: it leaves insert mode, and :q! ends it.
  await typeInTerm("vi /tmp/k9w-esc\r");
  await waitScreen(/~/);
  await page.keyboard.type("i");
  await page.keyboard.type("hello-vi");
  await waitScreen(/hello-vi/);
  await page.keyboard.press("Escape");
  expect(await inTerm()).toBe(true);
  await waitScreen(/^- \/tmp\/k9w-esc/m); // command mode; typed at once, Esc and ":" would read as one key
  await page.keyboard.type(":q!\r");
  await typeInTerm("echo after-vi-$((40+3))\r");
  await waitScreen(/after-vi-43/);
  await page.keyboard.press("Escape");
  await command(page, "nodes");
  await expect(page).toHaveURL(/\/nodes/);
  await page.locator("[data-hdr-terms]").click();
  await expect(tabs()).toHaveCount(2);

  // Each tab has its own shell: a marker typed in one does not show in the other.
  await typeInTerm("echo tab-two-$((40+2))\r");
  await waitScreen(/tab-two-42/);
  await page.keyboard.press("Alt+Digit1");
  await expect(tabs().nth(0)).toHaveClass(/term-tab-active/);
  await expect(screen()).not.toContainText("tab-two-42");
  await typeInTerm("echo tab-one-$((40+1))\r");
  await waitScreen(/tab-one-41/);
  await page.keyboard.press("Alt+ArrowRight");
  await expect(tabs().nth(1)).toHaveClass(/term-tab-active/);
  await waitScreen(/tab-two-42/);
  await expect(screen()).not.toContainText("tab-one-41");
  await tabs().nth(0).click();
  await expect(tabs().nth(0)).toHaveClass(/term-tab-active/);
  await waitScreen(/tab-one-41/);

  // Upload into /tmp of tab 1, read it in its shell.
  const body = `k9w terminal upload ${Date.now()}\n`;
  await page.locator("[data-term-upload-btn]").click();
  const up = page.locator("[data-term-upload]");
  await expect(up).toBeVisible();
  await expect(up.locator("#term-up-dir")).toHaveValue("/tmp");
  await expect(up.locator("#term-up-dir")).toBeFocused();
  await expect(up.locator(".info-tip-open")).toHaveCount(0);
  await up.locator("#term-up-file").setInputFiles({ name: "k9w-e2e.txt", mimeType: "text/plain", buffer: Buffer.from(body) });
  // It uploads at once; the row says so and the popover stays open.
  await expect(up.locator('[data-term-upload-item="done"]')).toContainText("k9w-e2e.txt", { timeout: 30_000 });
  // Files over 32 KiB arrive whole: runtimes cut them when stdin is closed too early.
  const big = Buffer.alloc(300_001, "k9w zip ");
  await up.locator("#term-up-file").setInputFiles([1, 2, 3, 4].map((i) => ({ name: `k9w-e2e-${i}.zip`, mimeType: "application/zip", buffer: big })));
  await expect(up.locator('[data-term-upload-item="done"]')).toHaveCount(5, { timeout: 60_000 });
  // A directory that does not exist: the row keeps the reason, and Retry sends it to the one set now.
  await up.locator("#term-up-dir").fill("/tmp/k9w-e2e-missing");
  await up.locator("#term-up-file").setInputFiles({ name: "k9w-e2e-retry.txt", mimeType: "text/plain", buffer: Buffer.from("x") });
  await expect(up.locator('[data-term-upload-item="failed"]')).toContainText("does not exist", { timeout: 30_000 });
  await up.locator("#term-up-dir").fill("/tmp");
  await up.getByRole("button", { name: "Retry k9w-e2e-retry.txt" }).click();
  await expect(up.locator('[data-term-upload-item="done"]')).toHaveCount(6, { timeout: 30_000 });
  // A file over the limit is refused before it is sent, in the error color and without Retry.
  await up.locator("#term-up-file").setInputFiles({ name: "k9w-e2e-big.mp4", mimeType: "video/mp4", buffer: Buffer.alloc(fileMax + (1 << 20)) });
  const big413 = up.locator('[data-term-upload-item="failed"]');
  await expect(big413).toContainText("File too large");
  await expect(big413.getByRole("button")).toHaveCount(0);
  if (process.env.UPLOAD_SHOT) await page.screenshot({ path: process.env.UPLOAD_SHOT });
  await page.locator("[data-term-file-close]").click();
  await expect(up).toBeHidden();
  await typeInTerm("cat /tmp/k9w-e2e-?.zip | wc -c\r");
  await waitScreen(/1200004/);
  await typeInTerm("cat /tmp/k9w-e2e.txt\r");
  await waitScreen(/k9w terminal upload \d+/);

  // Download it back.
  await page.locator("[data-term-download-btn]").click();
  const down = page.locator("[data-term-download]");
  await expect(down).toBeVisible();
  await down.locator("#term-down-path").fill("/tmp/k9w-e2e.txt");
  await xshot(page, "term-download");
  const [dl] = await Promise.all([page.waitForEvent("download", { timeout: 30_000 }), down.getByRole("button", { name: "<Download>" }).click()]);
  expect(dl.suggestedFilename()).toBe("k9w-e2e.txt");
  expect(readFileSync(await dl.path(), "utf8")).toBe(body);
  await expect(down).toBeHidden();

  // A missing file is refused with the server's reason, not a broken download.
  await page.locator("[data-term-download-btn]").click();
  await down.locator("#term-down-path").fill("/tmp/k9w-e2e-missing");
  await down.getByRole("button", { name: "<Download>" }).click();
  await expect(down.locator("[data-term-file-error]")).toBeVisible({ timeout: 20_000 });
  await down.getByRole("button", { name: "<Close>" }).click();
  await expect(down).toBeHidden();

  // Leaving keeps both running: the header counts them and leads back.
  await page.keyboard.press("Control+Shift+X");
  await expect(page).not.toHaveURL(/k9w-terminals/);
  await expect(page.locator("[data-hdr-terms]")).toContainText("2 terminals");
  await page.locator("[data-hdr-terms]").click();
  await expect(page).toHaveURL(/\/ns\/_\/k9w-terminals/);
  await expect(tabs()).toHaveCount(2);
  await expect(tabs().nth(0)).toHaveClass(/term-tab-live/);
  await expect(tabs().nth(1)).toHaveClass(/term-tab-live/);

  // alt-w asks first while live; closing deletes each debug pod.
  for (let i = 0; i < 2; i++) {
    await page.keyboard.press("Alt+KeyW");
    const confirm = page.locator(".dialog-confirm").filter({ hasText: "Close terminal" });
    await expect(confirm).toBeVisible();
    await expect(confirm).toContainText("deletes its debug pod");
    await confirm.getByRole("button", { name: /Close/ }).click();
    await expect(tabs()).toHaveCount(1 - i);
  }
  await expect(page.locator("[data-term-empty]")).toBeVisible();
  await expect(page.locator("[data-hdr-terms]")).toHaveCount(0);
  await expect.poll(() => debugPods("node"), { timeout: 60_000 }).toEqual([]);

  await expectClean(page, w, [/Failed to load resource/]);
  await signOut(page);
});
