#!/usr/bin/env node
// Takes the screenshots in site/img/*.webp and docs/demo/assets/demo.gif from the real app.
//
//   node hack/capture-shots.mjs [warm|site|gif|all]       (default: all)
//
// Do not run it on its own: hack/capture-shots.sh creates the demo objects, starts the servers
// (dev mode, dev mode with the assistant and a scripted model server, local mode) and sets the
// environment below. "warm" records the header's CPU and memory history from the live cluster
// for SHOTS_WARM_MINUTES (17) into $SHOTS_WORK/pulse.json; the pictures start from that history,
// so their graphs are full and show real samples.
//
// Env: SHOTS_WORK, K9W_URL, K9W_AI_URL, K9W_LOCAL_URL
//      SHOTS_PLAYWRIGHT  directory with node_modules/playwright (default hack/e2e)
//      SHOTS_REWRITE     "from=to,..." replaced in API and WebSocket text (the demo cluster's node
//                        names, and a role a test run left bound to a k9w group), default
//                        "w9s-dev=k9w-dev,w9s-helm=k9w-staging,k9w-e2e-=demo-"
//      ONLY              comma-separated image names, to retake just those
//
// Every picture is checked first: no leftover toast or loading banner, and no old name, test
// fixture name or home directory anywhere in the page.

import { execFileSync } from "node:child_process";
import { createHmac } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { hostname, tmpdir, userInfo } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const pwDir = process.env.SHOTS_PLAYWRIGHT ?? join(root, "hack/e2e");
const { chromium } = createRequire(join(pwDir, "package.json"))("playwright");

const what = process.argv[2] ?? "all";
const env = (k) => {
  if (!process.env[k]) throw new Error(`${k} is not set; run hack/capture-shots.sh`);
  return process.env[k];
};
const WORK = env("SHOTS_WORK");
const DEV = env("K9W_URL");
const AI = env("K9W_AI_URL");
const LOCAL = env("K9W_LOCAL_URL");
const REWRITE = (process.env.SHOTS_REWRITE ?? "w9s-dev=k9w-dev,w9s-helm=k9w-staging,k9w-e2e-=demo-").split(",").filter(Boolean).map((p) => p.split("="));
const ONLY = process.env.ONLY ? process.env.ONLY.split(",") : null;
const wanted = (n) => !ONLY || ONLY.includes(n);
// Text that must not be in a picture: leftovers of other runs, paths, and whoever runs this.
const WHO = [userInfo().username, hostname()].filter((s) => s.length > 3 && s !== "root");
const literal = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const FORBIDDEN = new RegExp([/w9s|k9w-e2e|\be2e-|\/home\/|\/tmp\/k9w|\/Users\//.source, ...WHO.map(literal)].join("|"), "i");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const browser = await chromium.launch();
const tmp = mkdtempSync(join(tmpdir(), "k9w-shots-"));

// ------------------------------------------------------------------ pages

// The Server section names its settings file by absolute path: show the place an install would use.
REWRITE.push([join(WORK, "local"), "/var/lib/k9w"]);
const rewrite = (s) => REWRITE.reduce((t, [from, to]) => t.replaceAll(from, to), s);
const PULSE = join(WORK, "pulse.json");

// The full views are 1440x855 CSS pixels at 4/3: 1920x1140, and wide enough for the header's graphs.
async function open(base, path, { dpr = 4 / 3, vw = 1440, vh = 855 } = {}) {
  const ctx = await browser.newContext({ viewport: { width: vw, height: vh }, deviceScaleFactor: dpr, colorScheme: "dark", locale: "en-GB" });
  const history = existsSync(PULSE) ? JSON.parse(readFileSync(PULSE, "utf8")) : null;
  await ctx.addInitScript((h) => {
    localStorage.setItem("k9w.guide.seen", "1");
    if (h && !sessionStorage.getItem("k9w.pulse")) sessionStorage.setItem("k9w.pulse", JSON.stringify({ at: Date.now(), h }));
  }, history);
  const page = await ctx.newPage();
  await page.routeWebSocket(/\/ws/, (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((m) => server.send(m));
    server.onMessage((m) => ws.send(typeof m === "string" ? rewrite(m) : m));
  });
  await page.route("**/api/**", async (route) => {
    if (route.request().method() !== "GET") return route.continue();
    try {
      const res = await route.fetch();
      const type = res.headers()["content-type"] ?? "";
      if (!/json|text/.test(type)) return await route.fulfill({ response: res });
      await route.fulfill({ response: res, body: rewrite(await res.text()) });
    } catch {
      // the page was closed while the request ran
    }
  });
  await page.goto(base + path);
  return page;
}
const close = (p) => p.context().close();

// ------------------------------------------------------------------ keys and tables

const key = async (p, ...ks) => {
  for (const k of ks) {
    await p.keyboard.press(k);
    await sleep(120);
  }
};
const typed = async (p, s) => {
  await p.keyboard.type(s, { delay: 30 });
  await sleep(150);
};
const command = async (p, s) => {
  await p.keyboard.press(":");
  await p.locator(".prompt input").waitFor();
  await typed(p, s);
  await p.keyboard.press("Enter");
};
const rows = (p) => p.locator("#main-grid .tbody [role=row]");
const rowOf = (p, prefix) => rows(p).filter({ has: p.locator("[role=gridcell]:first-child", { hasText: new RegExp(`^\\s*${prefix}`) }) }).first();
/** Puts the cursor on the first row whose name starts with prefix, and the mouse out of the way. */
async function select(p, prefix) {
  await rowOf(p, prefix).click();
  await p.mouse.move(2, 2);
  await sleep(250);
}
async function list(base, resource, o) {
  const p = await open(base, `/ns/shop/${resource}`, o);
  await p.getByText(resource === "helm" ? "storefront-config" : "payments-sync").first().waitFor();
  // The header reads the cluster's health once at load; a first load can be ahead of the check.
  for (let i = 0; i < 5 && !(await p.locator(".cl-status.cl-ok").count()); i++) {
    await sleep(3000);
    await p.reload();
    await p.getByText(resource === "helm" ? "storefront-config" : "payments-sync").first().waitFor();
    await sleep(1000);
  }
  await sleep(2500);
  if (resource !== "helm") await crashing(p, resource);
  return p;
}
/** Waits for the moment the demo's crash loop shows as one (it runs for two seconds before each exit). */
const crashing = (p, resource) =>
  rowOf(p, "payments-sync")
    .filter({ hasText: resource === "pods" ? /CrashLoopBackOff/ : /0\/1/ })
    .waitFor({ timeout: 360_000 });

// ------------------------------------------------------------------ pictures

async function check(p, name) {
  await p.locator(".flash").waitFor({ state: "hidden", timeout: 15_000 }).catch(() => {});
  const text = await p.evaluate(() =>
    [document.body.innerText, ...[...document.querySelectorAll("input, textarea")].map((i) => i.value), ...[...document.querySelectorAll("[title]")].map((e) => e.title)].join("\n"),
  );
  const bad = FORBIDDEN.exec(text);
  if (bad) throw new Error(`${name}: the page shows "${text.slice(Math.max(0, bad.index - 60), bad.index + 60)}"`);
  const flash = await p.locator(".flash:visible").allInnerTexts();
  if (flash.join("").trim()) throw new Error(`${name}: a message is showing: ${flash.join(" ")}`);
  if (await p.locator(".banner.info:visible").count()) throw new Error(`${name}: still loading`);
}

function webp(png, out, quality, resize) {
  mkdirSync(join(root, "site/img"), { recursive: true });
  execFileSync("convert", [png, ...(resize ? ["-resize", resize] : []), "-quality", String(quality), "-define", "webp:method=6", join(root, "site/img", `${out}.webp`)]);
  console.log(`  ${out}.webp`);
}

function wikiPng(png, out) {
  mkdirSync(join(root, "docs/wiki/images"), { recursive: true });
  execFileSync("convert", [png, "-resize", "1400x820!", "+dither", "-colors", "256", "-strip", `PNG8:${join(root, "docs/wiki/images", `${out}.png`)}`]);
  console.log(`  wiki/${out}.png`);
}

/** Saves the page (or the clip, in CSS pixels, resized to resize) as site/img/<name>.webp. */
async function picture(p, name, { clip, resize, quality = 80, keep = false, wiki = false } = {}) {
  await check(p, name);
  const f = join(tmp, `${name}.png`);
  await p.screenshot({ path: f, ...(clip ? { clip } : {}) });
  webp(f, name, quality, resize);
  if (wiki) wikiPng(f, name);
  if (!keep) await close(p);
}
const card = (p, name, x, y, w, o = {}) => picture(p, name, { clip: { x, y, width: w, height: w / 1.6 }, resize: "960x600!", ...o });

/** A card around one element: padded, widened to 16:10, kept inside the window. */
async function cardAround(p, name, selector, pad = 16, o = {}) {
  const b = await p.locator(selector).first().boundingBox();
  let w = b.width + pad * 2;
  let h = b.height + pad * 2;
  if (w / h < 1.6) w = h * 1.6;
  else h = w / 1.6;
  const v = p.viewportSize();
  const x = Math.min(Math.max(0, b.x + b.width / 2 - w / 2), Math.max(0, v.width - w));
  const y = Math.min(Math.max(0, b.y + b.height / 2 - h / 2), Math.max(0, v.height - h));
  await picture(p, name, { clip: { x, y, width: w, height: h }, resize: "960x600!", ...o });
}
/** The top of the table frame, in CSS pixels. */
const tableTop = async (p) => (await p.locator("#main-grid").boundingBox()).y;

// ------------------------------------------------------------------ ordinary views (dev mode)

/** The cluster overview, once its cards and charts are drawn. */
async function overview(base, o) {
  const p = await open(base, "/", o);
  await p.locator(".ov-summary .ov-card").nth(3).waitFor({ timeout: 30_000 });
  await p.getByText("payments-sync").first().waitFor({ timeout: 360_000 });
  await sleep(2500);
  await p.mouse.move(2, 2);
  return p;
}

const views = {
  async overview() {
    await picture(await overview(DEV), "overview");
  },
  // Narrow windows, so that the frame's title (what is shown, the expression) is in the card.
  async "card-xray"() {
    const p = await list(DEV, "pods", { vw: 640, vh: 640, dpr: 2 });
    await command(p, "xray deploy shop");
    await p.getByText("shop-scripts").first().waitFor();
    await sleep(1500);
    await card(p, "card-xray", 0, (await tableTop(p)) - 22, 640);
  },
  async "card-filter"() {
    const p = await list(DEV, "pods", { vw: 720, vh: 640, dpr: 2 });
    await key(p, "/");
    await typed(p, "^(api|web)-");
    await key(p, "Enter");
    await sleep(800);
    await card(p, "card-filter", 0, (await tableTop(p)) - 22, 720);
  },
  async "card-bulk"() {
    const p = await list(DEV, "pods", { vw: 900, vh: 700, dpr: 2 });
    await key(p, "/");
    await typed(p, "^web-");
    await key(p, "Enter");
    await sleep(500);
    await key(p, "Space", "j", "Space", "j", "Space");
    await key(p, "Control+d");
    await p.getByRole("dialog").waitFor();
    await sleep(800);
    await cardAround(p, "card-bulk", ".overlay .dialog", 24);
  },
  async pods() {
    const p = await list(DEV, "pods");
    await key(p, "j", "j");
    await picture(p, "pods");
  },
  async logs() {
    const p = await list(DEV, "pods");
    await select(p, "api-");
    await key(p, "l");
    await p.getByText("request handled").first().waitFor();
    await sleep(3000);
    await picture(p, "logs");
  },
  async shell() {
    const p = await list(DEV, "pods");
    await select(p, "web-");
    await key(p, "s");
    await p.waitForFunction(() => /[#$]\s*$/m.test(document.querySelector(".xterm-rows")?.innerText ?? ""), null, { timeout: 20_000 });
    for (const c of ["uname -sm", "ls /", "ls /app", "ps", "wget -qO- localhost:8080/healthz"]) {
      await p.keyboard.type(`${c}\n`, { delay: 25 });
      await sleep(800);
    }
    await sleep(800);
    await picture(p, "shell");
  },
  async "debug-dialog"() {
    const p = await list(DEV, "pods");
    await select(p, "api-");
    await key(p, "Shift+D");
    await p.locator(".dbg-dialog").waitFor();
    await p.locator("#dbg-target").waitFor();
    await sleep(800);
    await picture(p, "debug-dialog", { wiki: true });
  },
  async "card-debug"() {
    const p = await list(DEV, "pods", { vw: 900, vh: 700, dpr: 2 });
    await select(p, "api-");
    await key(p, "Shift+D");
    await p.locator(".dbg-dialog").waitFor();
    await p.locator("#dbg-target").waitFor();
    await sleep(800);
    await cardAround(p, "card-debug", ".overlay .dialog", 24);
  },
  async "debug-session"() {
    const p = await list(DEV, "pods");
    await select(p, "api-");
    await key(p, "Shift+D");
    await p.locator(".dbg-dialog").waitFor();
    await p.locator("#dbg-target").waitFor();
    await p.locator(".dbg-dialog").getByRole("button", { name: "<OK>" }).click();
    await p.locator("[data-shell-banner]").waitFor({ timeout: 60_000 });
    await p.waitForFunction(() => /[#$]\s*$/m.test(document.querySelector(".xterm-rows")?.innerText ?? ""), null, { timeout: 30_000 });
    await p.locator(".term-host").click();
    for (const c of ["id", "ps", "nslookup ledger", "wget -qO- http://127.0.0.1:8080/healthz"]) {
      await p.keyboard.type(`${c}\n`, { delay: 25 });
      await sleep(900);
    }
    await sleep(800);
    await picture(p, "debug-session", { wiki: true });
  },
  async editor() {
    const p = await list(DEV, "deployments");
    await select(p, "web");
    await key(p, "e");
    await p.locator(".editor-host .cm-content").getByText("kind: Deployment").waitFor();
    await sleep(1500);
    await picture(p, "editor");
  },
  async "theme-light"() {
    const p = await list(DEV, "pods");
    await command(p, "theme k9w-light");
    await sleep(800);
    await key(p, "j");
    await sleep(500);
    await picture(p, "theme-light");
  },
  async command() {
    const p = await list(DEV, "pods");
    await key(p, "j", "j", ":");
    await typed(p, "dep");
    await sleep(300);
    await picture(p, "command");
  },
  async describe() {
    const p = await list(DEV, "pods");
    await select(p, "payments-sync");
    await key(p, "d");
    await p.locator(".text-view").getByText("payments-sync").first().waitFor();
    await sleep(2000);
    await picture(p, "describe");
  },
  async scale() {
    const p = await list(DEV, "deployments");
    await select(p, "checkout");
    await key(p, "s");
    await p.getByRole("dialog").waitFor();
    await sleep(1000);
    await picture(p, "scale");
  },
  async delete() {
    const p = await list(DEV, "pods");
    await key(p, "/");
    await typed(p, "mailer");
    await key(p, "Enter");
    await sleep(800);
    await key(p, "Control+d");
    await p.getByRole("dialog").waitFor();
    await sleep(800);
    await picture(p, "delete");
  },
  async help() {
    const p = await list(DEV, "pods");
    await key(p, "j", "j", "?");
    await sleep(1000);
    await picture(p, "help");
  },
  async guide() {
    const p = await list(DEV, "pods");
    await command(p, "guide");
    await p.getByRole("dialog").waitFor();
    await sleep(1500);
    await picture(p, "guide");
  },
  async helm() {
    const p = await list(DEV, "helm");
    await select(p, "storefront-config");
    await key(p, "r");
    await p.getByText("Rollback to 2").waitFor();
    await sleep(1500);
    await picture(p, "helm");
  },
  async "card-helm"() {
    // A narrow window, and the confirmation of a rollback to an older revision.
    const p = await list(DEV, "helm", { vw: 800, vh: 640, dpr: 2 });
    await select(p, "storefront-config");
    await key(p, "r");
    await p.getByText("Rollback to 2").waitFor();
    await sleep(800);
    await select(p, "3");
    await key(p, "r");
    await p.getByRole("dialog").waitFor();
    await sleep(800);
    await cardAround(p, "card-helm", ".overlay .dialog", 24);
  },
  async "card-table"() {
    const p = await list(DEV, "pods", { dpr: 2 });
    await key(p, "j", "j");
    const head = (t) => p.locator("#main-grid [role=columnheader]").filter({ hasText: new RegExp(`^\\s*${t}\\W*$`) }).boundingBox();
    const from = (await head("STATUS")).x - 12;
    const to = await head("%MEM/R");
    await card(p, "card-table", from, (await tableTop(p)) - 8, to.x + to.width + 12 - from);
  },
  async "card-command"() {
    const p = await list(DEV, "pods", { dpr: 1.75 });
    await key(p, "j", "j", ":");
    await typed(p, "dep");
    const b = await p.locator(".prompt").first().boundingBox();
    await card(p, "card-command", 0, b.y - 10, 960 / 1.75);
  },
  async "card-drill"() {
    const p = await list(DEV, "deployments", { dpr: 1.9 });
    await key(p, "j");
    await card(p, "card-drill", 0, (await tableTop(p)) - 12, 960 / 1.9);
  },
  async "card-yaml"() {
    const p = await list(DEV, "pods", { dpr: 2 });
    await key(p, "y");
    await p.locator(".text-view").getByText("apiVersion").first().waitFor();
    await sleep(1500);
    const b = await p.locator(".text-view").boundingBox();
    await card(p, "card-yaml", 0, b.y - 8, 480);
  },
  async "card-themes"() {
    // The top of the picker (45 themes do not fit a card), with the cursor on the first themes.
    const p = await list(DEV, "pods", { dpr: 2 });
    await command(p, "theme");
    await p.locator(".theme-picker").waitFor();
    await sleep(500);
    await key(p, "Home", "j");
    await sleep(800);
    const b = await p.locator(".theme-picker").boundingBox();
    const w = b.width + 48;
    await card(p, "card-themes", b.x - 24, Math.max(0, b.y - 12), w);
  },
  async "card-dracula"() {
    const p = await list(DEV, "pods");
    await command(p, "theme dracula");
    await sleep(800);
    await key(p, "j");
    await sleep(500);
    await card(p, "card-dracula", 0, 0, 640);
  },
};

// ------------------------------------------------------------------ the assistant (scripted model)

async function investigate(o) {
  const p = await list(AI, "pods", o);
  await select(p, "payments-sync");
  await command(p, "ai");
  const input = p.locator(".ai-input");
  await p.locator(".ai-notice").or(input).first().waitFor();
  if (await p.locator(".ai-notice").isVisible()) await key(p, "Enter");
  await input.fill("Why is payments-sync crash looping?");
  await p.keyboard.press("Enter");
  await p.locator(".ai-card").waitFor({ timeout: 60_000 });
  await sleep(2500);
  await p.mouse.move(2, 2);
  return p;
}
const assistant = {
  async ai() {
    // A little more room than the other views (same 1920 px picture), for the whole turn.
    await picture(await investigate({ vw: 1760, vh: 1045, dpr: 12 / 11 }), "ai");
  },
  async "card-ai"() {
    const p = await investigate({ vw: 1100, vh: 900, dpr: 2 });
    await cardAround(p, "card-ai", ".ai-card", 12);
  },
};

// ------------------------------------------------------------------ local mode: accounts and admin

const passwords = () => Object.fromEntries(readFileSync(join(WORK, "passwords"), "utf8").trim().split("\n").map((l) => l.split(" ")));
const TOTP = join(WORK, "totp.json");
const secrets = () => (existsSync(TOTP) ? JSON.parse(readFileSync(TOTP, "utf8")) : {});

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
const STEPS = join(WORK, "totp-steps.json");
/** A code the server has not seen yet (RFC 6238; it refuses a used step, and allows one step of drift). */
async function nextTotp(secret) {
  for (;;) {
    const used = existsSync(STEPS) ? JSON.parse(readFileSync(STEPS, "utf8")) : {};
    const now = Math.floor(Date.now() / 30_000);
    const step = Math.max(now, (used[secret] ?? -1) + 1);
    if (step <= now + 1) {
      writeFileSync(STEPS, JSON.stringify({ ...used, [secret]: step }), { mode: 0o600 });
      const msg = Buffer.alloc(8);
      msg.writeBigUInt64BE(BigInt(step));
      const h = createHmac("sha1", b32decode(secret)).update(msg).digest();
      const at = h[h.length - 1] & 15;
      return String((h.readUInt32BE(at) & 0x7fffffff) % 1e6).padStart(6, "0");
    }
    await sleep(1000);
  }
}

/** Signs name in (enrolling two-factor the first time) and waits for the table. */
async function signIn(name, o) {
  const p = await open(LOCAL, "/ns/shop/pods", o);
  await p.locator("#login-user").waitFor();
  await p.fill("#login-user", name);
  await p.fill("#login-pass", passwords()[name]);
  await p.press("#login-pass", "Enter");
  const known = secrets()[name];
  if (known) {
    await p.fill("#totp-code", await nextTotp(known));
    await p.press("#totp-code", "Enter").catch(() => {});
  } else {
    await p.locator("#enroll-code").waitFor();
    await p.waitForFunction(() => (document.querySelector(".secret")?.textContent ?? "").length > 10);
    const secret = (await p.locator(".secret").innerText()).replace(/\s/g, "");
    await p.fill("#enroll-code", await nextTotp(secret));
    await p.press("#enroll-code", "Enter").catch(() => {});
    await p.locator(".codes").waitFor();
    writeFileSync(TOTP, JSON.stringify({ ...secrets(), [name]: secret }), { mode: 0o600 });
    await p.check(".check input");
    await p.getByRole("button", { name: "<Continue>" }).click();
  }
  await p.getByText("payments-sync").first().waitFor({ timeout: 30_000 });
  await sleep(1500);
  return p;
}

/** Answers the "Verify it's you" dialog when the server asks for a code. */
async function stepUp(p, name) {
  const code = p.locator("#stepup-code");
  if (await code.waitFor({ timeout: 3000 }).then(() => true, () => false)) {
    await code.fill(await nextTotp(secrets()[name]));
    await code.press("Enter").catch(() => {});
    await code.waitFor({ state: "hidden" });
  }
}

/** A little real activity of the demo accounts, so the audit log and the user list are not empty. */
async function activity() {
  const done = join(WORK, "activity.done");
  if (existsSync(done)) return;
  console.log("  (demo activity)");
  const logout = async (p) => {
    await command(p, "logout");
    await p.locator("#login-user").waitFor();
    await close(p);
  };

  // A viewer: reads logs, then tries to delete a pod and is refused by Kubernetes RBAC.
  let p = await signIn("demo-viewer");
  await select(p, "api-");
  await key(p, "l");
  await p.getByText("request handled").first().waitFor();
  await key(p, "Escape");
  await sleep(800);
  await select(p, "mailer-");
  const pod = (await rowOf(p, "mailer-").locator("[role=gridcell]").first().innerText()).trim();
  await key(p, "Control+d");
  await p.locator("#confirm-name").fill(pod);
  await p.locator("#confirm-name").press("Enter");
  await stepUp(p, "demo-viewer");
  await sleep(1500);
  await key(p, "Escape");
  await logout(p);

  // A mistyped password.
  p = await open(LOCAL, "/");
  await p.locator("#login-user").waitFor();
  await p.fill("#login-user", "demo-editor");
  await p.fill("#login-pass", "not-the-password");
  await p.press("#login-pass", "Enter");
  await sleep(2500);
  await close(p);

  // An editor: restarts a deployment and scales another.
  p = await signIn("demo-editor");
  await command(p, "deployments shop");
  await rowOf(p, "mailer").waitFor();
  await sleep(800);
  await select(p, "mailer");
  await key(p, "r");
  await p.getByRole("dialog").getByRole("button", { name: /Restart/ }).click();
  await stepUp(p, "demo-editor");
  await sleep(1500);
  await select(p, "search");
  await key(p, "s");
  await p.getByRole("dialog").locator("input").first().fill("2");
  await p.getByRole("dialog").locator("input").first().press("Enter");
  await stepUp(p, "demo-editor");
  await sleep(1500);
  await logout(p);

  p = await signIn("demo-oncall");
  await select(p, "payments-sync");
  await key(p, "p");
  await sleep(2500);
  await close(p); // stays signed in
  writeFileSync(done, "");
}

let adminPage = null;
async function admin() {
  if (!adminPage) adminPage = await signIn("admin");
  return adminPage;
}
async function section(p, name, ready) {
  await command(p, `admin ${name}`);
  await p.waitForURL(new RegExp(`/admin/${name}$`));
  await ready();
  await sleep(1500);
  await p.mouse.move(2, 2);
}

/** Calls the API as the signed-in page does. */
const api = (p, method, path, body) =>
  p.evaluate(
    async ([method, path, body]) => {
      const me = await (await fetch("/api/me")).json();
      const r = await fetch(path, { method, headers: { "Content-Type": "application/json", "X-CSRF-Token": me.csrfToken ?? "" }, body: body === undefined ? undefined : JSON.stringify(body) });
      return { status: r.status, body: await r.json().catch(() => null) };
    },
    [method, path, body],
  );

/** Adds a cluster through the form, once. */
async function addCluster(p, id, name, kubeconfig) {
  await section(p, "clusters", () => rows(p).first().waitFor());
  if (await rowOf(p, id).count()) return false;
  await p.keyboard.press("a");
  const d = p.getByRole("dialog");
  await p.fill("#cl-id", id);
  await p.fill("#cl-name", name);
  await p.fill("#cl-kc", readFileSync(join(WORK, kubeconfig), "utf8"));
  await d.getByRole("button", { name: "<Add>" }).click();
  await stepUp(p, "admin");
  await rowOf(p, id).waitFor({ timeout: 30_000 });
  // A dialog may follow (the RBAC manifest to apply): close what is left.
  await sleep(2000);
  for (let i = 0; i < 3 && (await p.getByRole("dialog").count()); i++) await key(p, "Escape");
  return true;
}

/** "staging" (full rights, with a cluster admin and an editor) and "lab" (shared identity). */
async function addStaging(p) {
  if (await addCluster(p, "staging", "Staging", "staging.kubeconfig")) {
    const c = (await api(p, "GET", "/api/admin/clusters")).body.clusters.find((x) => x.id === "staging");
    const access = [
      ...c.access,
      { subject: "user", name: "demo-oncall", role: "cluster-admin", namespaces: [] },
      { subject: "group", name: "k9w:editor", role: "editor", namespaces: ["preview"] },
      { subject: "group", name: "k9w:viewer", role: "viewer", namespaces: ["preview", "docs-site"] },
    ];
    const r = await api(p, "PUT", "/api/admin/clusters/staging", { access });
    if (r.status !== 200) throw new Error(`staging access: ${r.status} ${JSON.stringify(r.body)}`);
  }
  if (await addCluster(p, "lab", "Shared lab", "shared.kubeconfig")) {
    const c = (await api(p, "GET", "/api/admin/clusters")).body.clusters.find((x) => x.id === "lab");
    const access = [
      ...c.access,
      { subject: "group", name: "k9w:editor", role: "editor", namespaces: ["preview"] },
      { subject: "group", name: "k9w:viewer", role: "viewer", namespaces: ["docs-site"] },
    ];
    const r = await api(p, "PUT", "/api/admin/clusters/lab", { access });
    if (r.status !== 200) throw new Error(`lab access: ${r.status} ${JSON.stringify(r.body)}`);
  }
  // The demo cluster has its bindings already (capture-shots.sh): no "manifest out of date" notice.
  for (const id of ["default", "staging"]) await api(p, "POST", `/api/admin/clusters/${id}/rbac-applied`, {});
}

/** The clusters section with every cluster checked. */
async function clusterList(p) {
  await addStaging(p);
  await section(p, "clusters", () => rows(p).first().waitFor());
  await p.keyboard.press("r");
  for (const id of ["staging", "lab"]) await rowOf(p, id).getByText("ok", { exact: true }).first().waitFor({ timeout: 90_000 });
  await select(p, "default");
  await sleep(1000);
}

const local = {
  async login() {
    const p = await open(LOCAL, "/");
    await p.locator("#login-user").waitFor();
    await p.fill("#login-user", "admin");
    await p.fill("#login-pass", "not-a-real-password");
    await sleep(800);
    await picture(p, "login");
  },
  async clusters() {
    const p = await admin();
    await clusterList(p);
    await p.keyboard.press("w"); // wide: MODE, AUTH, ACCESS
    // A wider window for the extra columns; the same 1920 px picture as the other views.
    await p.setViewportSize({ width: 1760, height: 1045 });
    await sleep(800);
    await picture(p, "clusters", { keep: true, resize: "1920x1140!" });
    await p.setViewportSize({ width: 1440, height: 855 });
    await p.keyboard.press("w");
  },
  async access() {
    const p = await admin();
    await clusterList(p);
    await select(p, "staging");
    await p.keyboard.press("x");
    await p.getByRole("dialog").getByText("Access to staging").waitFor();
    await sleep(1200);
    await picture(p, "access", { keep: true });
    await key(p, "Escape");
  },
  async "card-clusters"() {
    const p = await admin();
    await addStaging(p);
    await command(p, "pods shop");
    await p.getByText("payments-sync").first().waitFor();
    // A narrow window, so that the picker fills the card.
    await p.setViewportSize({ width: 820, height: 640 });
    await command(p, "ctx");
    const picker = p.getByRole("dialog", { name: "Clusters" });
    for (const id of ["staging", "lab"]) await picker.locator(`#cluster-opt-${id}`).getByText("ok").first().waitFor({ timeout: 90_000 });
    await sleep(1000);
    await cardAround(p, "card-clusters", ".cluster-picker", 24, { keep: true });
    await key(p, "Escape");
    await p.setViewportSize({ width: 1440, height: 855 });
  },
  async "admin-users"() {
    const p = await admin();
    await section(p, "users", () => p.getByText("demo-viewer").first().waitFor());
    // Your own account has no edit button, so nothing covers a column.
    await rows(p).filter({ hasText: "admin(*)" }).first().click();
    await p.mouse.move(2, 2);
    await sleep(500);
    await picture(p, "admin-users", { keep: true });
  },
  async "admin-settings"() {
    const p = await admin();
    await section(p, "server", () => p.getByText("read-only").first().waitFor());
    await picture(p, "admin-settings", { keep: true });
  },
  async backup() {
    const p = await admin();
    await section(p, "backup", () => p.locator("#backup-root").waitFor());
    await p.locator("#backup-root").focus();
    await p.keyboard.press("c");
    await p.getByRole("group", { name: "Storage test" }).waitFor();
    // Demo values, typed and never saved. SHOTS_BACKUP_FIELDS fills the inputs by label.
    for (const [label, value] of [["endpoint", "https://s3.example.com"], ["bucket", "k9w-backups"], ["region", "eu-central-1"], ["prefix", "prod/"]]) {
      const input = p.locator(`#main input[aria-label*="${label}" i], input[id*="${label}" i]`).first();
      if (await input.count()) await input.fill(value);
    }
    await p.evaluate(() => document.activeElement?.blur());
    await p.mouse.move(2, 2);
    await sleep(800);
    await picture(p, "backup", { keep: true });
    await p.locator(".bk-frame, .set-frame, #main").first().focus().catch(() => {});
    await p.getByRole("button", { name: "<d> Discard", exact: true }).click();
    await sleep(500);
    await key(p, "Escape");
  },
  async audit() {
    const p = await admin();
    await section(p, "audit", () => rows(p).first().waitFor());
    await picture(p, "audit", { keep: true });
  },
};

// ------------------------------------------------------------------ the demo GIF

async function gif() {
  const dir = join(tmp, "gif");
  mkdirSync(dir);
  const frames = [];
  // The server with the assistant, so that one session can show everything.
  const p = await overview(AI, { dpr: 1 });
  /** One frame, shown for cs hundredths of a second. */
  const frame = async (cs) => {
    await check(p, `demo.gif frame ${frames.length}`);
    const f = join(dir, `f${String(frames.length).padStart(3, "0")}.png`);
    await p.screenshot({ path: f });
    frames.push(["-delay", String(cs), f]);
  };
  const press = async (k, cs, wait = 250) => {
    await p.keyboard.press(k);
    await sleep(wait);
    await frame(cs);
  };
  const type = async (s, cs = 12) => {
    for (const ch of s) await press(ch, cs, 120);
  };

  // The overview, one of its cards in full, and back.
  await frame(300);
  await press("1", 180, 1200);
  await press("Escape", 80, 800);
  // The pod list.
  await press(":", 30);
  await type("po shop");
  await press("Enter", 60, 1500);
  await crashing(p, "pods");
  await sleep(4000); // new rows are highlighted for a moment
  await frame(150);
  for (let i = 0; i < 3; i++) await press("j", 18);
  // Filter.
  await press("/", 40);
  await type("pay");
  await press("Enter", 140, 500);
  await press("Escape", 50, 500);
  // Command bar, then drill down: deployment, pods, containers, logs.
  await press(":", 40);
  await type("dep");
  await press("Tab", 70);
  await press("Enter", 110, 1500);
  await rowOf(p, "api").waitFor();
  await select(p, "api");
  await frame(80);
  await press("Enter", 120, 1500);
  await press("Enter", 90, 1500);
  await press("Enter", 60, 2000);
  for (let i = 0; i < 3; i++) {
    await sleep(1000);
    await frame(70);
  }
  // Autoscroll off: a log that moves under the next command would cost a full frame per key.
  await press("s", 80);
  // The XRay tree of a deployment's namespace.
  await press(":", 30);
  await type("xray deploy");
  await p.keyboard.press("Enter");
  await p.waitForURL(/k9w-xray/);
  await sleep(2500);
  await frame(260);
  // Helm releases and the history of one.
  await press(":", 30);
  await type("helm");
  await press("Enter", 110, 1500);
  await select(p, "storefront-config");
  await frame(60);
  await press("r", 220, 2000);
  // The assistant: a question about the crash loop, its reads, and the proposal to confirm.
  await command(p, "pods shop");
  await rowOf(p, "payments-sync").waitFor();
  await crashing(p, "pods");
  await select(p, "payments-sync");
  await frame(100);
  await press(":", 30);
  await type("ai");
  await press("Enter", 60, 1000);
  if (await p.locator(".ai-notice").isVisible()) await press("Enter", 60, 800);
  const question = "Why is payments-sync crash looping?";
  for (let i = 0; i < question.length; i += 5) {
    await p.keyboard.type(question.slice(i, i + 5));
    await sleep(80);
    await frame(14);
  }
  await frame(60);
  await p.keyboard.press("Enter");
  await p.locator(".ai-card").waitFor({ timeout: 60_000 });
  await sleep(2000);
  await frame(600);
  await close(p);

  const out = join(root, "docs/demo/assets/demo.gif");
  execFileSync("convert", [...frames.flat(), "-loop", "0", "-resize", "1080x", "+dither", "-colors", "128", "-fuzz", "2%", "-layers", "OptimizeTransparency", out]);
  console.log(`  demo.gif (${frames.length} frames)`);
}

// ------------------------------------------------------------------ the header's history

async function warm() {
  const minutes = Number(process.env.SHOTS_WARM_MINUTES ?? 17);
  rmSync(PULSE, { force: true });
  const p = await open(DEV, "/ns/shop/pods");
  for (let i = 0; i < minutes * 4; i++) {
    await sleep(15_000);
    const raw = await p.evaluate(() => sessionStorage.getItem("k9w.pulse"));
    if (raw) writeFileSync(PULSE, JSON.stringify(JSON.parse(raw).h));
  }
  await close(p);
}

const failed = [];
async function attempt(name, take) {
  try {
    await take();
  } catch (e) {
    failed.push(name);
    console.error(`  FAILED ${name}: ${e.message}`);
    for (const c of browser.contexts()) {
      for (const p of c.pages()) await p.screenshot({ path: join(WORK, `failed-${name}.png`) }).catch(() => {});
      await c.close();
    }
    adminPage = null;
  }
}

try {
  if (what === "warm") await warm();
  if (what === "site" || what === "all") {
    for (const group of [views, assistant]) {
      for (const [name, take] of Object.entries(group)) if (wanted(name)) await attempt(name, take);
    }
    if (Object.keys(local).some(wanted)) {
      if (["clusters", "access", "card-clusters", "admin-users", "admin-settings", "backup", "audit"].some(wanted)) await attempt("activity", activity);
      for (const [name, take] of Object.entries(local)) if (wanted(name)) await attempt(name, take);
    }
  }
  if (what === "gif" || (what === "all" && !ONLY)) await gif();
} finally {
  await browser.close();
  rmSync(tmp, { recursive: true, force: true });
}
if (failed.length) {
  console.error(`failed: ${failed.join(",")}`);
  process.exitCode = 1;
}
