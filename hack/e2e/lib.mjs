// Shared helpers for the browser e2e suite.
import { execFileSync } from "node:child_process";
import { createHmac } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { expect } from "@playwright/test";

/** Base path the server runs under ("" or "/a/k9w"), and the app URL without a trailing slash. */
export const PREFIX = process.env.E2E_PATH ?? "";
export const ORIGIN = process.env.E2E_ORIGIN ?? "http://127.0.0.1:8080";
export const BASE = process.env.E2E_BASE ?? ORIGIN + PREFIX;
export const COOKIE = PREFIX ? "__Secure-k9w" : "__Host-k9w";
/** A request path with the base path removed. */
const inner = (url) => new URL(url).pathname.slice(PREFIX.length);
export const NS = "k9w-e2e";
export const SECRET_VALUE = "e2e-fake-pw-7Qx9Zr"; // from fixtures.yaml
export const SHOTS = process.env.E2E_SHOTS ?? "/tmp";

export const kubectl = (...args) =>
  execFileSync("kubectl", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, KUBECONFIG: process.env.E2E_KUBECONFIG } });

export const shot = (page, name) => page.screenshot({ path: `${SHOTS}/i-k9w-${name}.png` });

/**
 * Records what a test must check at the end: console errors, CSP
 * violations, and every text the server sent (API bodies and socket frames).
 */
export function watch(page) {
  const w = { console: [], received: [], requests: [], sent: [] };
  page.on("console", (m) => (m.type() === "error" || m.type() === "warning") && w.console.push(`${m.type()}: ${m.text()}`));
  page.on("pageerror", (e) => w.console.push(`pageerror: ${e.message}`));
  page.on("request", (r) => w.requests.push(`${r.method()} ${inner(r.url())}`));
  page.on("response", async (r) => {
    if (!inner(r.url()).startsWith("/api/")) return;
    try {
      w.received.push(await r.text());
    } catch {
      // body gone (navigation); nothing to check
    }
  });
  page.on("websocket", (ws) => {
    ws.on("framereceived", (f) => w.received.push(typeof f.payload === "string" ? f.payload : Buffer.from(f.payload).toString("latin1")));
    ws.on("framesent", (f) => w.sent.push(typeof f.payload === "string" ? f.payload : "<binary>"));
  });
  return w;
}

/** Collects CSP violations reported by the page. Call before the first goto. */
export async function trackCsp(page) {
  await page.addInitScript(() => {
    window.__csp = [];
    document.addEventListener("securitypolicyviolation", (e) => window.__csp.push(`${e.violatedDirective} ${e.blockedURI}`));
  });
}

// WebKit says this of every page with COOP and no COEP; k9w uses no SharedArrayBuffer.
const NOISE = [/not cross-origin isolated because the Cross-Origin-Embedder-Policy header is missing/];

export async function expectClean(page, w, allow = []) {
  const csp = await page.evaluate(() => window.__csp ?? []);
  expect(csp, "CSP violations").toEqual([]);
  const bad = w.console.filter((m) => ![...NOISE, ...allow].some((re) => re.test(m)));
  expect(bad, "console errors/warnings").toEqual([]);
}

export const title = (page) => page.locator(".frame-title").first();
export const grid = (page) => page.locator("#main-grid");
export const rows = (page) => page.locator("#main-grid .tbody [role=row]");
export const names = (page) => page.locator("#main-grid .tbody [role=row] [role=gridcell]:first-child").allInnerTexts();
export const headers = (page) => page.locator("#main-grid [role=columnheader]").allInnerTexts();
export const row = (page, name) => page.locator("#main-grid .tbody [role=row]", { has: page.locator(`[role=gridcell]:text-is("${name}")`) });

export async function command(page, text) {
  await page.keyboard.press(":");
  await expect(page.locator(".prompt input")).toBeFocused();
  await page.keyboard.type(text);
  await page.keyboard.press("Enter");
}

export async function filter(page, text) {
  await page.keyboard.press("/");
  await expect(page.locator(".prompt input")).toBeFocused();
  // A list brings its filter back (the address keeps it): replace what the box starts with.
  await page.keyboard.press("Control+a");
  await page.keyboard.type(text);
  await page.keyboard.press("Enter");
}

/** The address of the list at path with whatever filter and order it carries (selectRow leaves its filter). */
export const atList = (path) => new RegExp(`${path}(\\?(filter|sort)=[^#]*)?$`);

/** Waits until the table finished loading and has at least n rows. */
export async function loaded(page, n = 1) {
  await expect(page.locator(".banner.info")).toHaveCount(0, { timeout: 20_000 });
  await expect.poll(() => rows(page).count(), { timeout: 20_000 }).toBeGreaterThanOrEqual(n);
}

/** Moves the cursor to the row whose first cell is name (filter, then clear). */
export async function selectRow(page, name) {
  await filter(page, name);
  await expect(row(page, name)).toHaveCount(1);
  await row(page, name).click();
  await expect(row(page, name)).toHaveAttribute("aria-selected", "true");
}

/** Terminal screen, one line per row. */
// The shown terminal: terminal tabs that are not shown are parked outside .term-slot.
export const termText = (page) => page.evaluate(() => (document.querySelector(".term-slot .xterm-rows") ?? document.querySelector(".xterm-rows"))?.innerText ?? "");
export async function waitTerm(page, re, timeout = 20_000) {
  await page.waitForFunction(([src, flags]) => new RegExp(src, flags).test((document.querySelector(".term-slot .xterm-rows") ?? document.querySelector(".xterm-rows"))?.innerText ?? ""), [re.source, re.flags], { timeout });
}

/** Natural order (digit runs by value), case-insensitive, as the name sort should be. */
export function natural(a, b) {
  const re = /(\d+)|(\D+)/g;
  const x = a.toLowerCase().match(re) ?? [];
  const y = b.toLowerCase().match(re) ?? [];
  for (let i = 0; i < Math.min(x.length, y.length); i++) {
    const p = x[i];
    const q = y[i];
    if (/^\d/.test(p) && /^\d/.test(q)) {
      const d = BigInt(p) - BigInt(q);
      if (d !== 0n) return d < 0n ? -1 : 1;
    } else if (p !== q) return p < q ? -1 : 1;
  }
  return x.length - y.length;
}

/**
 * Edits a user record in the file store behind k9w's back (as an operator
 * editing the backing store would), writing a new version atomically.
 */
/** The integrity key next to a users file (users.json -> users.keys.json), if any. */
function integrityKey(file) {
  const kf = file.replace(/\.json$/, "") + ".keys.json";
  if (!existsSync(kf)) return null;
  const v = JSON.parse(readFileSync(kf, "utf8")).data?.["integrity-key"];
  return v ? Buffer.from(v, "base64") : null;
}

/** internal/integrity.Canonical: JSON with the object keys sorted, as Go marshals a map. */
function canonical(v) {
  if (Array.isArray(v)) return `[${v.map(canonical).join(",")}]`;
  if (v && typeof v === "object")
    return `{${Object.keys(v)
      .sort()
      .map((k) => `${JSON.stringify(k)}:${canonical(v[k])}`)
      .join(",")}}`;
  return JSON.stringify(v);
}

export function editUserRecord(file, name, fn) {
  const ff = JSON.parse(readFileSync(file, "utf8"));
  const user = JSON.parse(Buffer.from(ff.data[name], "base64").toString("utf8"));
  fn(user);
  // Sign the record as the server would: an unsigned or stale MAC is a tampered
  // record, which the server turns into a disabled account.
  delete user.mac;
  const key = integrityKey(file);
  if (key) user.mac = createHmac("sha256", key).update(`user/${name}\0`).update(canonical(user)).digest("base64").replace(/=+$/, "");
  ff.data[name] = Buffer.from(JSON.stringify(user)).toString("base64");
  ff.version += 1;
  const tmp = `${file}.e2e-tmp`;
  writeFileSync(tmp, JSON.stringify(ff), { mode: 0o600 });
  renameSync(tmp, file);
}

// ---- TOTP (RFC 6238, SHA-1, 6 digits, 30 s) ----

function b32decode(s) {
  const A = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = 0;
  let val = 0;
  const out = [];
  for (const ch of s.replace(/[\s=]/g, "").toUpperCase()) {
    val = (val << 5) | A.indexOf(ch);
    bits += 5;
    if (bits >= 8) {
      out.push((val >>> (bits - 8)) & 255);
      bits -= 8;
    }
  }
  return Buffer.from(out);
}

function code(secret, step) {
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(step));
  const h = createHmac("sha1", b32decode(secret)).update(msg).digest();
  const o = h[h.length - 1] & 15;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, "0");
}

const lastStep = new Map();
/**
 * A code the server has not seen yet. The server rejects any step at or
 * before the last accepted one and accepts one step of drift, so this uses
 * the next unused step and waits only when that is more than one step ahead.
 */
export async function nextTotp(secret) {
  for (;;) {
    const now = Math.floor(Date.now() / 30_000);
    const step = Math.max(now, (lastStep.get(secret) ?? -1) + 1);
    if (step <= now + 1) {
      lastStep.set(secret, step);
      return code(secret, step);
    }
    await new Promise((r) => setTimeout(r, 1000));
  }
}

// ---- write actions ----

/** kubectl apply -f - with the given YAML. */
export const kubectlApply = (yaml) =>
  execFileSync("kubectl", ["apply", "-f", "-"], { input: yaml, encoding: "utf8", stdio: ["pipe", "pipe", "pipe"], env: { ...process.env, KUBECONFIG: process.env.E2E_KUBECONFIG } });

/** Screenshots asked for by the M3 review: /tmp/x-k9w-<name>.png. */
/**
 * Picks a value in one of the app's dropdowns (web/src/components/Select.tsx, which stands in for
 * a <select>): a click opens its list, a click on the option takes it. `trigger` is the control
 * (found by its id or label); its value is on data-value.
 */
export async function choose(trigger, value) {
  await trigger.click();
  await expect(trigger).toHaveAttribute("aria-expanded", "true");
  const list = trigger.page().locator(`#${await trigger.getAttribute("aria-controls")}`);
  await list.locator(`[role=option][data-value=${JSON.stringify(value)}]`).click();
  await expect(trigger).toHaveAttribute("data-value", value);
}

/** Checks the labels of a dropdown's options (Select.tsx): opens its list, reads it, closes it with Esc. */
export async function expectOptions(trigger, labels) {
  const page = trigger.page();
  const before = await page.evaluateHandle(() => document.activeElement);
  await trigger.click();
  await expect(trigger).toHaveAttribute("aria-expanded", "true");
  const list = trigger.page().locator(`#${await trigger.getAttribute("aria-controls")}`);
  // Each row starts with its mark: "*" for the current value, else a space.
  const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  // The explanation under a choice (.k-opt-desc) is not part of its label.
  const texts = () =>
    list.getByRole("option").evaluateAll((els) =>
      els.map((e) => [...e.childNodes].filter((n) => !(n instanceof Element && n.classList.contains("k-opt-desc"))).map((n) => n.textContent).join("")),
    );
  await expect.poll(texts).toEqual(labels.map((l) => expect.stringMatching(new RegExp(`^\\*?\\s*${esc(l)}\\s*$`))));
  await trigger.press("Escape");
  await expect(list).toHaveCount(0);
  // The focus goes back where it was (a field whose Enter the test presses next).
  await before.evaluate((el) => el instanceof HTMLElement && el.focus());
}

export const xshot = (page, name) => page.screenshot({ path: `${SHOTS}/x-k9w-${name}.png` });

/** A screenshot of the admin console's Users and Clusters UI, kept apart when E2E_UI_SHOTS names a directory. */
export const uiShot = async (page, name) => {
  await page.waitForTimeout(500); // a dialog fades in
  await page.screenshot({ path: `${process.env.E2E_UI_SHOTS ?? SHOTS}/${name}.png` });
};

/** The same UI screenshot in a dark and a light theme (name-k9s.png, name-k9w-light.png); the theme is put back. */
export const themeShots = async (page, name, themes = ["k9s", "k9w-light"]) => {
  const was = await page.evaluate(() => document.documentElement.dataset.theme ?? "");
  for (const t of themes) {
    await page.evaluate((th) => (document.documentElement.dataset.theme = th), t);
    await page.waitForTimeout(150);
    await page.screenshot({ path: `${process.env.E2E_UI_SHOTS ?? SHOTS}/${name}-${t}.png` });
  }
  await page.evaluate((th) => (th ? (document.documentElement.dataset.theme = th) : delete document.documentElement.dataset.theme), was);
};

/** A same-origin API call from the page, with the session's CSRF token. */
export async function api(page, method, path, body) {
  return page.evaluate(
    async ([method, path, body]) => {
      const me = await (await fetch("api/me")).json();
      const r = await fetch(path.replace(/^\//, ""), {
        method,
        headers: { "Content-Type": "application/json", "X-CSRF-Token": me.csrfToken ?? "" },
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      let j = null;
      try {
        j = await r.json();
      } catch {
        // no JSON body
      }
      return { status: r.status, body: j, cacheControl: r.headers.get("cache-control") };
    },
    [method, path, body],
  );
}

/** The server's output so far (run.sh sets E2E_SERVER_LOG). */
export const serverLog = () => readFileSync(process.env.E2E_SERVER_LOG ?? "/dev/null", "utf8");

/**
 * Restarts the server with the same flags and data (hack/e2e/restart.sh): a graceful shutdown,
 * as in a rollout, then a new process. Sessions are sealed cookies, so the page stays signed in.
 */
export function restartServer() {
  const script = process.env.E2E_RESTART;
  if (!script) throw new Error("E2E_RESTART is not set; run hack/e2e/run.sh");
  execFileSync("bash", [script], { stdio: ["ignore", "pipe", "pipe"], timeout: 60_000 });
}

export const editorText = (page) => page.locator(".editor-host .cm-content");

/** The editor's vim mode line: "-- NORMAL --", "-- INSERT --"... */
export const vimMode = (page) => page.locator(".editor-mode");

/** Replaces the editor's whole text. The editor is vim: leave insert mode if on, delete all, insert, back to normal. */
export async function setYaml(page, text) {
  await editorText(page).click();
  if ((await vimMode(page).innerText()).includes("INSERT")) await page.keyboard.press("Escape");
  await expect(vimMode(page)).toContainText("NORMAL");
  await page.keyboard.type("ggdG");
  await page.keyboard.press("i");
  await expect(vimMode(page)).toContainText("INSERT");
  await page.keyboard.insertText(text);
  await page.keyboard.press("Escape");
  await expect(vimMode(page)).toContainText("NORMAL");
}

// ---- local mode ----

export async function signIn(page, u) {
  await expect(page.locator("#login-user")).toBeVisible();
  await page.fill("#login-user", u.name);
  await page.fill("#login-pass", u.pw);
  await page.press("#login-pass", "Enter");
}

/** First login: enrollment with the secret shown on the page; keeps the secret and recovery codes on u. */
export async function enroll(page, u) {
  await expect(page.locator(".auth-title")).toHaveText("Set up two-factor authentication");
  await expect(page.locator(".secret")).not.toHaveText("…");
  u.secret = (await page.locator(".secret").innerText()).replace(/\s/g, "");
  await page.fill("#enroll-code", await nextTotp(u.secret));
  await expect(page.locator(".auth-title")).toHaveText("Recovery codes");
  u.recovery = await page.locator(".codes li").allInnerTexts();
  await page.check(".check input");
  await page.getByRole("button", { name: "<Continue>" }).click();
}

export async function signOut(page) {
  await command(page, "logout");
  await expect(page.locator("#login-user")).toBeVisible();
}

export const ADMIN_SECTIONS = ["users", "clusters", "security", "server", "ai", "backup", "stats", "audit"];

/** Where the keyboard is in the admin console: the sidebar, the section, the assistant. */
export const adminFocus = (page) =>
  page.evaluate(() => {
    const a = document.activeElement;
    if (!a) return "none";
    if (a.classList.contains("ai-input") || a.closest(".ai-dock")) return "assistant";
    if (a.closest(".admin-side")) return "sidebar";
    if (a.closest(".admin")) return "content";
    return `other ${a.tagName}.${a.className}#${a.id}`;
  });

/**
 * Opens an admin section and presses Tab round the panes (sidebar, content, and the assistant when its panel
 * is open) twice: the section never changes (not the sidebar's active item, not the address, not a single
 * navigation) and nothing in the sidebar flickers (no change of its classes while the keys are pressed).
 */
export async function expectTabKeepsSection(page, id, { assistant = false } = {}) {
  if (assistant) {
    // A reload would close the panel: switch with the mouse, then put the keyboard on the sidebar.
    // By way of another section, so this one is mounted anew: its periodic refresh (Users: every
    // 5 s) then falls after the keys below, not among them.
    await page.locator(`#side-${ADMIN_SECTIONS.find((s) => s !== id)}`).click();
    await page.locator(`#side-${id}`).click();
    await page.locator("#admin-side").focus();
  } else {
    await page.goto(`${BASE}/ns/_/admin/${id}`);
  }
  await expect(page.locator(`#side-${id}`)).toHaveClass(/active/);
  await expect(title(page)).toBeVisible();
  // Let the section settle (its data loads and takes the focus), then watch.
  await page.waitForTimeout(700);
  // Users and Audit read their lists again every 5 s and rebuild the rows. On a slow machine the keys
  // below take longer than that, so hold those reads until the watching is over.
  const held = [];
  const periodic = /\/api\/admin\/(audit|users|groups|lockouts)([/?]|$)/;
  const hold = (route) => (route.request().method() === "GET" ? void held.push(route) : route.fallback());
  await page.route(periodic, hold);
  await page.waitForTimeout(300); // a read already on its way is shown before the watching starts
  await page.evaluate(() => {
    window.__tabWatch = { changes: 0, nav: 0, remounts: [] };
    // The section itself must not be rebuilt by a Tab either (a flicker): no node added to or removed from it.
    new MutationObserver((ms) => {
      for (const m of ms) if (m.addedNodes.length + m.removedNodes.length > 0) window.__tabWatch.remounts.push((m.target.className || m.target.nodeName) + " +" + m.addedNodes.length + " -" + m.removedNodes.length);
    }).observe(document.querySelector(".admin-main"), { subtree: true, childList: true });
    const side = document.querySelector(".admin-side");
    new MutationObserver((ms) => {
      for (const m of ms) if (m.type === "attributes" || m.type === "childList") window.__tabWatch.changes++;
    }).observe(side, { subtree: true, attributes: true, attributeFilter: ["class", "aria-selected"], childList: true });
    for (const k of ["pushState", "replaceState"]) {
      const f = history[k].bind(history);
      history[k] = (...a) => (window.__tabWatch.nav++, f(...a));
    }
  });
  const url = page.url();
  const order = assistant ? ["sidebar", "content", "assistant"] : ["sidebar", "content"];
  const start = await adminFocus(page);
  let at = order.indexOf(start);
  for (let i = 0; i < order.length * 2; i++) {
    await page.keyboard.press("Tab");
    at = (at + 1) % order.length;
    await expect.poll(() => adminFocus(page), { message: `Tab ${i + 1} in ${id}` }).toBe(order[at]);
    await page.waitForTimeout(250);
    await expect(page.locator(`#side-${id}`)).toHaveClass(/active/);
    await expect(page.locator(".admin-side .side-item.active")).toHaveCount(1);
    expect(page.url()).toBe(url);
  }
  const w = await page.evaluate(() => window.__tabWatch);
  // Released before the route goes: without one the browser may let them go by itself first.
  for (const route of held.splice(0)) await route.continue();
  await page.unroute(periodic, hold);
  // On a slow machine a held read may be over by now (given up by the page): nothing is left to continue.
  for (const route of held) await route.continue().catch((e) => { if (!/already handled/.test(String(e))) throw e; });
  expect(w, `the sidebar of ${id} changed or navigated while Tab was pressed`).toEqual({ changes: 0, nav: 0, remounts: [] });
}

/**
 * The draggable divider (web/src/components/Splitter.tsx): drag by +200px moves the sized pane by
 * about 200px, a reload keeps it, a double click restores the default, the handle takes no focus, and the handle is seen idle and hovered in a dark and a light theme.
 * `grows` is the sign of a +x drag on the pane (-1: a pane on the right gets narrower).
 * `reopen` brings the page back to where the divider is after a reload.
 */
export async function exerciseSplitter(page, { handle, pane, key, grows, reopen, name }) {
  const h = page.locator(handle);
  const p = page.locator(pane);
  const width = async () => Math.round((await p.boundingBox()).width);
  const stored = () => page.evaluate((k) => localStorage.getItem(k), key);
  await expect(h).toBeVisible();
  await expect(h).toHaveAttribute("role", "separator");
  await expect(h).toHaveAttribute("aria-orientation", "vertical");
  expect(await stored()).toBeNull();
  const w0 = await width();
  // The divider learns of a resized pane on the next frame.
  await expect.poll(async () => Math.abs(Number(await h.getAttribute("aria-valuenow")) - w0)).toBeLessThanOrEqual(2);

  const drag = async (dx) => {
    const b = await h.boundingBox();
    const x = b.x + b.width / 2;
    const y = b.y + b.height / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + dx / 2, y, { steps: 5 });
    await page.mouse.move(x + dx, y, { steps: 5 });
    await page.mouse.up();
  };
  await drag(200);
  const w1 = await width();
  expect(Math.abs(w1 - w0 - 200 * grows), `width ${w0} -> ${w1}`).toBeLessThanOrEqual(3);
  expect(Math.abs(Number(await h.getAttribute("aria-valuenow")) - w1)).toBeLessThanOrEqual(2);
  expect(Number(await stored())).toBeGreaterThan(0);
  expect(await page.evaluate(() => document.body.classList.contains("splitting"))).toBe(false);
  expect(await page.evaluate(() => String(getSelection()))).toBe("");

  // A reload keeps the width.
  await reopen();
  await expect(h).toBeVisible();
  // The pane settles once the page has laid out after the reload.
  await expect.poll(async () => Math.abs((await width()) - w1)).toBeLessThanOrEqual(3);

  // Clicking it takes no focus, and the keys stay where they were.
  const before = await page.evaluate(() => document.activeElement?.className ?? "");
  await h.click();
  expect(await page.evaluate(() => document.activeElement?.className ?? "")).toBe(before);
  await expect(h).not.toHaveAttribute("tabindex");
  const min = Number(await h.getAttribute("aria-valuemin"));
  const max = Number(await h.getAttribute("aria-valuemax"));
  expect(max).toBeGreaterThan(min);
  await drag(3000 * grows);
  expect(Math.abs((await width()) - max)).toBeLessThanOrEqual(2);
  // A drag never takes the other side below its minimum.
  await drag(-3000 * grows);
  expect(Math.abs((await width()) - min)).toBeLessThanOrEqual(2);

  // The handle idle and hovered, in a dark and a light theme.
  for (const theme of ["k9s", "solarized-light"]) {
    await page.evaluate((t) => localStorage.setItem("k9w.theme", t), theme);
    await reopen();
    await page.mouse.move(5, 5);
    await xshot(page, `${name}-splitter-${theme}-idle`);
    const b = await h.boundingBox();
    await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2);
    await xshot(page, `${name}-splitter-${theme}-hover`);
  }
  await page.evaluate(() => localStorage.removeItem("k9w.theme"));

  // A double click restores the default.
  await reopen();
  await h.dblclick();
  await expect.poll(async () => Math.abs((await width()) - w0)).toBeLessThanOrEqual(3);
  expect(await stored()).toBeNull();
  await reopen();
  await expect.poll(async () => Math.abs((await width()) - w0)).toBeLessThanOrEqual(3);
}

/**
 * Screenshots of the overview on the page (signed in, on the summary) for the record, when
 * E2E_OVERVIEW_SHOTS_V2 names a directory: 1920x1080 and 1366x768 in each theme (the default dark
 * one and a light one unless told), then the detail of `detail` (a block id) at 1920x1080 dark.
 * The page ends where it started, in the default theme.
 */
export async function overviewShots(page, name, { themes = ["k9s", "k9w-light"], detail } = {}) {
  const dir = process.env.E2E_OVERVIEW_SHOTS_V2;
  if (!dir) return;
  mkdirSync(dir, { recursive: true });
  const start = page.url();
  const size = page.viewportSize();
  const ready = async () => {
    await expect(page.locator(".ov-kpis")).toBeVisible({ timeout: 30_000 });
    await page.waitForTimeout(600); // the cards measure their rows
  };
  for (const theme of themes) {
    await page.evaluate((t) => localStorage.setItem("k9w.theme", t), theme);
    for (const [width, height] of [
      [1920, 1080],
      [1366, 768],
    ]) {
      await page.setViewportSize({ width, height });
      await page.reload();
      await ready();
      await page.screenshot({ path: `${dir}/${name}-summary-${theme}-${width}x${height}.png` });
    }
  }
  await page.evaluate(() => localStorage.removeItem("k9w.theme"));
  await page.setViewportSize({ width: 1920, height: 1080 });
  if (detail) {
    await page.goto(start.replace(/\/overview(\?.*)?$/, `/overview/${detail}`));
    await ready();
    await page.screenshot({ path: `${dir}/${name}-detail-${detail}-k9s-1920x1080.png` });
  }
  await page.setViewportSize(size);
  await page.goto(start);
  await ready();
}
