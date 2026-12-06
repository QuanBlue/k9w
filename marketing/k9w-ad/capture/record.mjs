#!/usr/bin/env node
// Records short MP4 clips of the real k9w web app for the promo video.
//
//   node marketing/k9w-ad/capture/record.mjs prep            sign in the demo accounts, save their sessions
//   node marketing/k9w-ad/capture/record.mjs keys overview   record the named clips
//   node marketing/k9w-ad/capture/record.mjs notes           write footage/NOTES.md from the marks
//
// It needs the demo environment of hack/capture-shots.sh (up) and the same env as capture-shots.mjs:
// SHOTS_WORK, K9W_URL, K9W_AI_URL, K9W_LOCAL_URL, SHOTS_PLAYWRIGHT, SHOTS_REWRITE.
// Output: footage/<name>.mp4 (3840x2280, 60 fps), footage/<name>.png (a frame at the middle),
// footage/<name>.marks.json (when each action happened).
//
// The page is 1440x855 CSS pixels at device scale factor 8/3. The frames come from CDP
// Page.startScreencast (JPEG), each kept with its timestamp, and ffmpeg builds a constant-rate
// video from them (concat demuxer with one duration per frame).

import { execFileSync } from "node:child_process";
import { createHmac } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { hostname, userInfo } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const OUT = resolve(here, "../assets/footage");
const pwDir = process.env.SHOTS_PLAYWRIGHT ?? resolve(here, "../../../hack/e2e");
const { chromium } = createRequire(join(pwDir, "package.json"))("playwright");

const env = (k) => {
  if (!process.env[k]) throw new Error(`${k} is not set`);
  return process.env[k];
};
const WORK = env("SHOTS_WORK");
const DEV = env("K9W_URL");
const AI = env("K9W_AI_URL");
const LOCAL = env("K9W_LOCAL_URL");
const STATE = process.env.REC_STATE ?? "/tmp/rec/state";
const REWRITE = (process.env.SHOTS_REWRITE ?? "w9s-dev=k9w-dev,w9s-helm=k9w-staging,k9w-e2e-=demo-").split(",").filter(Boolean).map((p) => p.split("="));
REWRITE.push([join(WORK, "local"), "/var/lib/k9w"]);
const rewrite = (s) => REWRITE.reduce((t, [from, to]) => t.replaceAll(from, to), s);
const WHO = [userInfo().username, hostname()].filter((s) => s.length > 3 && s !== "root");
const literal = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const FORBIDDEN = new RegExp([/w9s|k9w-e2e|\be2e-|\/home\/|\/tmp\/k9w|\/Users\//.source, ...WHO.map(literal)].join("|"), "i");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const PULSE = join(WORK, "pulse.json");

const VW = 1440;
const VH = 855;
const DPR = 8 / 3;
const W = 3840;
const H = 2280;

const browser = await chromium.launch();
mkdirSync(OUT, { recursive: true });
mkdirSync(dirname(STATE), { recursive: true });

// ------------------------------------------------------------------ page

async function open(base, path, user) {
  const stateFile = user ? `${STATE}-${user}.json` : null;
  const ctx = await browser.newContext({
    viewport: { width: VW, height: VH },
    deviceScaleFactor: DPR,
    colorScheme: "dark",
    locale: "en-GB",
    ...(stateFile && existsSync(stateFile) ? { storageState: stateFile } : {}),
  });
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

// ------------------------------------------------------------------ human keys

const rnd = (a, b) => a + Math.random() * (b - a);
/** One key, then a pause. */
const key = async (p, k, after = 350, mark) => {
  await p.keyboard.press(k);
  mark?.();
  await sleep(after);
};
/** Types at a human pace: 120-160 ms per key. */
const human = async (p, s) => {
  for (const ch of s) {
    await p.keyboard.press(ch === " " ? "Space" : ch);
    await sleep(rnd(120, 160));
  }
};
const rows = (p) => p.locator("#main-grid .tbody [role=row]");
const rowOf = (p, prefix) => rows(p).filter({ has: p.locator("[role=gridcell]:first-child", { hasText: new RegExp(`^\\s*${prefix}`) }) }).first();
/** Puts the cursor on the first row whose name starts with prefix (before recording), mouse out of the way. */
async function select(p, prefix) {
  await rowOf(p, prefix).click();
  await p.mouse.move(2, 2);
  await sleep(250);
}
const crashing = (p, resource = "pods") =>
  rowOf(p, "payments-sync")
    .filter({ hasText: resource === "pods" ? /CrashLoopBackOff/ : /0\/1/ })
    .waitFor({ timeout: 360_000 });

/** The page is clean: no leftover name, path or user of this machine. */
async function guard(p, what) {
  const text = await p.evaluate(() =>
    [document.body.innerText, ...[...document.querySelectorAll("input, textarea")].map((i) => i.value), ...[...document.querySelectorAll("[title]")].map((e) => e.title)].join("\n"),
  );
  const bad = FORBIDDEN.exec(text);
  if (bad) throw new Error(`${what}: the page shows "${text.slice(Math.max(0, bad.index - 60), bad.index + 60)}"`);
}
/** No toast and no loading banner. */
async function clean(p, what) {
  await p.locator(".flash").waitFor({ state: "hidden", timeout: 15_000 }).catch(() => {});
  await guard(p, what);
  const flash = await p.locator(".flash:visible").allInnerTexts();
  if (flash.join("").trim()) throw new Error(`${what}: a message is showing: ${flash.join(" ")}`);
  if (await p.locator(".banner.info:visible").count()) throw new Error(`${what}: still loading`);
}

async function list(base, resource, user) {
  const p = await open(base, `/ns/shop/${resource}`, user);
  await p.getByText("payments-sync").first().waitFor({ timeout: 60_000 });
  for (let i = 0; i < 5 && !(await p.locator(".cl-status.cl-ok").count()); i++) {
    await sleep(3000);
    await p.reload();
    await p.getByText("payments-sync").first().waitFor();
    await sleep(1000);
  }
  await sleep(2500);
  if (resource === "pods") await crashing(p);
  await sleep(4000); // new rows are highlighted for a moment
  await p.mouse.move(2, 2);
  return p;
}

// ------------------------------------------------------------------ accounts (as in hack/capture-shots.mjs)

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
async function signIn(name, { save = false } = {}) {
  const p = await open(LOCAL, "/ns/shop/pods");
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
  if (save) await p.context().storageState({ path: `${STATE}-${name}.json` });
  return p;
}

// ------------------------------------------------------------------ the recorder

class Recorder {
  constructor(p, name) {
    this.p = p;
    this.name = name;
    this.dir = mkdtempSync(join(existsSync("/dev/shm") ? "/dev/shm" : "/tmp", `rec-${name}-`));
    this.frames = []; // {file, ts}
    this.marks = [];
    this.writes = [];
  }
  async start() {
    this.cdp = await this.p.context().newCDPSession(this.p);
    this.cdp.on("Page.screencastFrame", (f) => {
      const file = join(this.dir, `f${String(this.frames.length).padStart(5, "0")}.jpg`);
      this.frames.push({ file, ts: f.metadata.timestamp });
      this.writes.push(import("node:fs/promises").then((fs) => fs.writeFile(file, Buffer.from(f.data, "base64"))));
      this.cdp.send("Page.screencastFrameAck", { sessionId: f.sessionId }).catch(() => {});
    });
    this.t0 = Date.now() / 1000;
    await this.cdp.send("Page.startScreencast", { format: "jpeg", quality: 95, maxWidth: W, maxHeight: H, everyNthFrame: 1 });
    // The first frame may take a moment (nothing changes on a still page).
    for (let i = 0; i < 50 && !this.frames.length; i++) await sleep(100);
    if (!this.frames.length) throw new Error("the screencast delivered no frame");
  }
  mark(label) {
    const at = Date.now() / 1000 - this.t0;
    this.marks.push({ at: Math.round(at * 10) / 10, label });
    console.log(`  ${at.toFixed(1)} s  ${label}`);
  }
  async stop() {
    const end = Date.now() / 1000;
    await this.cdp.send("Page.stopScreencast");
    await sleep(300);
    await Promise.all(this.writes);
    const f = this.frames;
    f[0].ts = Math.min(f[0].ts, this.t0);
    const total = end - f[0].ts;
    const list = f.map((x, i) => `file '${x.file}'\nduration ${Math.max(0.001, (i + 1 < f.length ? f[i + 1].ts : end) - x.ts).toFixed(4)}\n`).join("") + `file '${f.at(-1).file}'\n`;
    writeFileSync(join(this.dir, "list.txt"), list);
    const mp4 = join(OUT, `${this.name}.mp4`);
    execFileSync(
      "ffmpeg",
      [
        "-y", "-loglevel", "error", "-threads", "4", "-f", "concat", "-safe", "0", "-i", join(this.dir, "list.txt"),
        "-vf", `scale=${W}:${H}:force_original_aspect_ratio=decrease:flags=lanczos,pad=${W}:${H}:(ow-iw)/2:(oh-ih)/2,format=yuv420p`,
        "-r", "60", "-fps_mode", "cfr", "-c:v", "libx264", "-preset", "slow", "-crf", "16", "-pix_fmt", "yuv420p", "-movflags", "+faststart", mp4,
      ],
      { stdio: "inherit" },
    );
    const dur = Number(execFileSync("ffprobe", ["-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", mp4]).toString());
    execFileSync("ffmpeg", ["-y", "-loglevel", "error", "-ss", String(dur / 2), "-i", mp4, "-frames:v", "1", join(OUT, `${this.name}.png`)]);
    const gaps = f.slice(1).map((x, i) => x.ts - f[i].ts);
    const stat = { frames: f.length, seconds: Math.round(total * 10) / 10, avgFps: Math.round((f.length / total) * 10) / 10, maxGapMs: Math.round(Math.max(...gaps, 0) * 1000) };
    writeFileSync(join(OUT, `${this.name}.marks.json`), JSON.stringify({ duration: Math.round(dur * 10) / 10, ...stat, marks: this.marks, frameTimes: f.map((x) => Math.round((x.ts - f[0].ts) * 100) / 100) }, null, 1));
    rmSync(this.dir, { recursive: true, force: true });
    console.log(`  ${this.name}.mp4  ${dur.toFixed(1)} s  (${stat.frames} screencast frames, ${stat.avgFps}/s, longest gap ${stat.maxGapMs} ms)`);
  }
}

/** Records fn(rec) on page p and writes the clip. The page must be clean when the clip ends. */
async function record(name, p, fn, { endClean = true } = {}) {
  const rec = new Recorder(p, name);
  console.log(`== ${name}`);
  await rec.start();
  try {
    await fn(rec);
    if (endClean) await clean(p, name);
    await sleep(500);
  } finally {
    await rec.stop();
    await close(p);
  }
}

// ------------------------------------------------------------------ clips

const clips = {
  // 1. keyboard tour (dev mode)
  async keys() {
    const p = await list(DEV, "pods");
    await record("keys", p, async (r) => {
      await sleep(1200);
      r.mark("pod list of shop");
      await key(p, ":", 500);
      await human(p, "pods shop");
      await sleep(500);
      r.mark("command typed");
      await key(p, "Enter", 1500, () => r.mark("Enter: pods of shop"));
      await key(p, "j", 500, () => r.mark("j"));
      await key(p, "j", 700, () => r.mark("j"));
      await key(p, "/", 500, () => r.mark("filter prompt"));
      await human(p, "pay");
      await sleep(400);
      // the pod shows "Error" for a moment between two restarts: wait for the crash loop status
      await rowOf(p, "payments-sync").filter({ hasText: /CrashLoopBackOff/ }).waitFor({ timeout: 60_000 });
      await key(p, "Enter", 1800, () => r.mark("Enter: only payments-sync (CrashLoopBackOff) left"));
      await key(p, "l", 3000, () => r.mark("l: logs of payments-sync"));
      await key(p, "Escape", 900, () => r.mark("Escape: back to the list"));
      await key(p, "Shift+X", 3000, () => r.mark("Shift+X: XRay tree"));
    });
  },

  // 2. the overview
  async overview() {
    const p = await list(DEV, "pods");
    await record("overview", p, async (r) => {
      await sleep(900);
      await key(p, ":", 500);
      await human(p, "overview");
      await sleep(300);
      await key(p, "Enter", 0);
      await p.locator(".ov-summary .ov-card").nth(3).waitFor({ timeout: 30_000 });
      r.mark("overview opens");
      await sleep(2600);
      await key(p, "1", 0);
      r.mark("card 1 in full");
      await sleep(2300);
    });
  },

  // 3. Kubernetes RBAC refuses a viewer
  async "rbac-denied"() {
    const p = await list(LOCAL, "pods", "demo-viewer");
    await select(p, "mailer-");
    const pod = (await rowOf(p, "mailer-").locator("[role=gridcell]").first().innerText()).trim();
    await record("rbac-denied", p, async (r) => {
      await sleep(1000);
      r.mark("viewer selects a pod");
      await key(p, "Control+d", 700);
      await p.locator("#confirm-name").waitFor();
      r.mark("delete dialog");
      await p.locator("#confirm-name").focus();
      await human(p, pod);
      await sleep(500);
      await key(p, "Enter", 0);
      const code = p.locator("#stepup-code");
      await code.waitFor({ timeout: 10_000 });
      r.mark("Verify it's you");
      await sleep(900);
      await human(p, await nextTotp(secrets()["demo-viewer"]));
      // the six boxes submit by themselves: no Enter (it would reach the table behind)
      await p.locator(".flash:visible").waitFor({ timeout: 15_000 });
      r.mark(`forbidden message appears: ${(await p.locator(".flash:visible").first().innerText()).replace(/\s+/g, " ").slice(0, 110)}`);
      await sleep(2300);
      await p.locator(".flash").waitFor({ state: "hidden", timeout: 15_000 });
      r.mark("message gone");
      await key(p, "Escape", 600);
    });
  },

  // 4. what may this account do
  async "can-i"() {
    await canI("demo-viewer", "can-i");
  },
  async "can-i-editor"() {
    await canI("demo-editor", "can-i-editor");
  },

  // 5. step-up while scaling
  async stepup() {
    const p = await list(LOCAL, "deployments", "demo-editor");
    await select(p, "worker");
    const was = (await rowOf(p, "worker").innerText()).match(/(\d+)\/(\d+)/)?.[2] ?? "1";
    writeFileSync(join(WORK, "rec-scale-was"), `worker ${was}\n`);
    await record("stepup", p, async (r) => {
      await sleep(1000);
      r.mark("editor selects the worker deployment");
      await key(p, "s", 800);
      const input = p.getByRole("dialog").locator("input").first();
      await input.waitFor();
      r.mark("scale dialog");
      await input.press("Control+a");
      await human(p, String(Number(was) + 1));
      await sleep(500);
      await key(p, "Enter", 0);
      await p.locator("#stepup-code").waitFor({ timeout: 10_000 });
      r.mark("Verify it's you");
      await sleep(1000);
      await human(p, await nextTotp(secrets()["demo-editor"]));
      // the six boxes submit by themselves: no Enter (it would reach the table behind)
      await p.locator("#stepup-code").waitFor({ state: "hidden", timeout: 15_000 });
      r.mark("code accepted, scaled");
      await sleep(2200);
    });
  },

  // 6. the per-cluster access table
  async access() {
    const p = await adminAt("clusters");
    await record("access", p, async (r) => {
      await sleep(1000);
      r.mark("pod list");
      await key(p, ":", 500);
      await human(p, "admin clusters");
      await sleep(300);
      await key(p, "Enter", 0, () => r.mark("Enter: admin console, clusters"));
      await p.waitForURL(/\/admin\/clusters$/);
      await rows(p).first().waitFor();
      await sleep(1500);
      for (let i = 0; i < 4; i++) {
        if ((await rowOf(p, "staging").getAttribute("aria-selected")) === "true") break;
        await key(p, "j", 450);
      }
      r.mark("cursor on staging");
      await key(p, "x", 0, () => r.mark("x: access table of staging"));
      await p.getByRole("dialog").getByText("Access to staging").waitFor();
      await sleep(3500);
      await key(p, "Escape", 600, () => r.mark("Escape"));
    });
  },

  // 7. the audit log
  async audit() {
    const p = await adminAt("audit");
    await record("audit", p, async (r) => {
      await sleep(900);
      await key(p, ":", 500);
      await human(p, "admin audit");
      await sleep(300);
      await key(p, "Enter", 0, () => r.mark("Enter: admin console, audit log"));
      await p.waitForURL(/\/admin\/audit$/);
      await rows(p).first().waitFor();
      await sleep(2800);
      await key(p, "j", 500);
      await key(p, "j", 500, () => r.mark("cursor moves down the log"));
      await sleep(1200);
    });
  },

  // 8. the assistant
  async ai() {
    const p = await list(AI, "pods");
    await select(p, "payments-sync");
    await record("ai", p, async (r) => {
      await sleep(1000);
      r.mark("payments-sync selected");
      await key(p, ":", 500);
      await human(p, "ai");
      await key(p, "Enter", 800);
      const input = p.locator(".ai-input");
      await p.locator(".ai-notice").or(input).first().waitFor();
      if (await p.locator(".ai-notice").isVisible()) await key(p, "Enter", 800);
      await input.focus();
      r.mark("assistant open");
      await human(p, "Why is payments-sync crash looping?");
      await sleep(500);
      await key(p, "Enter", 0);
      r.mark("question sent");
      await p.locator(".ai-card").waitFor({ timeout: 60_000 });
      r.mark("proposal card");
      await sleep(3000);
      const reject = p.getByRole("button", { name: "<n> Reject", exact: true });
      if (await reject.count()) {
        await reject.click();
        await p.mouse.move(2, 2);
        r.mark("proposal rejected");
        await sleep(1200);
      }
    });
  },
};

async function canI(user, name) {
  const p = await signIn(user);
  await sleep(2500);
  await p.mouse.move(2, 2);
  await record(name, p, async (r) => {
    await sleep(900);
    await key(p, ":", 500);
    await human(p, "can-i");
    await sleep(300);
    await key(p, "Enter", 0);
    await p.getByText("Rights of").waitFor({ timeout: 30_000 });
    r.mark(`can-i opens: rights of ${user}`);
    await sleep(800);
    await key(p, "/", 450, () => r.mark("filter prompt"));
    await human(p, "pod|sec|dep");
    await sleep(300);
    await key(p, "Enter", 2300, () => r.mark("filtered: pods, secrets, deployments"));
  });
}

/** Admin signed in and on the pod list; the clusters "staging" and "lab" exist; then record from :admin <section>. */
async function adminAt(section) {
  const p = await signIn("admin");
  await sleep(2500);
  await p.mouse.move(2, 2);
  if (section === "clusters") {
    await ensureClusters(p);
    await command(p, "admin clusters");
    await p.waitForURL(/\/admin\/clusters$/);
    await rows(p).first().waitFor();
    await p.keyboard.press("r");
    for (const id of ["staging", "lab"]) await rowOf(p, id).getByText("ok", { exact: true }).first().waitFor({ timeout: 90_000 });
    await sleep(500);
    await command(p, "pods shop");
    await p.getByText("payments-sync").first().waitFor();
    await sleep(1500);
  }
  // Go to the section before the clip starts, to leave and come back by keys inside it.
  return p;
}
async function api(p, method, path, body) {
  return p.evaluate(
    async ([method, path, body]) => {
      const me = await (await fetch("/api/me")).json();
      const r = await fetch(path, { method, headers: { "Content-Type": "application/json", "X-CSRF-Token": me.csrfToken ?? "" }, body: body === undefined ? undefined : JSON.stringify(body) });
      return { status: r.status, body: await r.json().catch(() => null) };
    },
    [method, path, body],
  );
}
async function stepUp(p, name) {
  const code = p.locator("#stepup-code");
  if (await code.waitFor({ timeout: 3000 }).then(() => true, () => false)) {
    await code.fill(await nextTotp(secrets()[name]));
    await code.press("Enter").catch(() => {});
    await code.waitFor({ state: "hidden" });
  }
}
async function command(p, s) {
  await p.keyboard.press(":");
  await p.locator(".prompt input").waitFor();
  await p.keyboard.type(s, { delay: 30 });
  await p.keyboard.press("Enter");
}
async function addCluster(p, id, name, kubeconfig) {
  await command(p, "admin clusters");
  await p.waitForURL(/\/admin\/clusters$/);
  await rows(p).first().waitFor();
  await sleep(800);
  if (await rowOf(p, id).count()) return false;
  await p.keyboard.press("a");
  const d = p.getByRole("dialog");
  await p.fill("#cl-id", id);
  await p.fill("#cl-name", name);
  await p.fill("#cl-kc", readFileSync(join(WORK, kubeconfig), "utf8"));
  await d.getByRole("button", { name: "<Add>" }).click();
  await stepUp(p, "admin");
  await rowOf(p, id).waitFor({ timeout: 30_000 });
  await sleep(2000);
  for (let i = 0; i < 3 && (await p.getByRole("dialog").count()); i++) await p.keyboard.press("Escape");
  return true;
}
async function ensureClusters(p) {
  if (existsSync(join(WORK, "rec-clusters"))) return;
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
  for (const id of ["default", "staging"]) await api(p, "POST", `/api/admin/clusters/${id}/rbac-applied`, {});
  writeFileSync(join(WORK, "rec-clusters"), "");
  await command(p, "pods shop");
  await p.getByText("payments-sync").first().waitFor();
}

// ------------------------------------------------------------------ demo activity (as in hack/capture-shots.mjs)

async function activity() {
  const done = join(WORK, "activity.done");
  if (existsSync(done)) return;
  console.log("  (demo activity)");
  const logout = async (p) => {
    await command(p, "logout");
    await p.locator("#login-user").waitFor();
    await close(p);
  };
  const fast = async (p, k) => {
    await p.keyboard.press(k);
    await sleep(150);
  };
  let p = await signIn("demo-viewer");
  await select(p, "api-");
  await fast(p, "l");
  await p.getByText("request handled").first().waitFor();
  await fast(p, "Escape");
  await sleep(800);
  await select(p, "mailer-");
  const pod = (await rowOf(p, "mailer-").locator("[role=gridcell]").first().innerText()).trim();
  await fast(p, "Control+d");
  await p.locator("#confirm-name").fill(pod);
  await p.locator("#confirm-name").press("Enter");
  await stepUp(p, "demo-viewer");
  await sleep(1500);
  await fast(p, "Escape");
  await logout(p);

  p = await open(LOCAL, "/");
  await p.locator("#login-user").waitFor();
  await p.fill("#login-user", "demo-editor");
  await p.fill("#login-pass", "not-the-password");
  await p.press("#login-pass", "Enter");
  await sleep(2500);
  await close(p);

  p = await signIn("demo-editor");
  await command(p, "deployments shop");
  await rowOf(p, "mailer").waitFor();
  await sleep(800);
  await select(p, "mailer");
  await fast(p, "r");
  await p.getByRole("dialog").getByRole("button", { name: /Restart/ }).click();
  await stepUp(p, "demo-editor");
  await sleep(1500);
  await select(p, "search");
  await fast(p, "s");
  await p.getByRole("dialog").locator("input").first().fill("2");
  await p.getByRole("dialog").locator("input").first().press("Enter");
  await stepUp(p, "demo-editor");
  await sleep(1500);
  await logout(p);

  p = await signIn("demo-oncall");
  await select(p, "payments-sync");
  await fast(p, "p");
  await sleep(2500);
  await close(p);
  writeFileSync(done, "");
}

// ------------------------------------------------------------------ notes

function notes() {
  const names = readdirSync(OUT).filter((f) => f.endsWith(".marks.json")).map((f) => f.replace(".marks.json", "")).sort();
  const lines = ["# Footage notes", "", "3840x2280, 60 fps constant, H.264 (crf 16). Recorded from the real app (1440x855 CSS px at 8/3) with CDP screencast.", ""];
  for (const n of names) {
    const m = JSON.parse(readFileSync(join(OUT, `${n}.marks.json`), "utf8"));
    lines.push(`## ${n}.mp4 — ${m.duration} s`, "", `Screencast delivered ${m.frames} frames (${m.avgFps}/s on average, longest gap ${m.maxGapMs} ms); contact frame: ${n}.png`, "");
    for (const x of m.marks) lines.push(`- ${x.at.toFixed(1)} s: ${x.label}`);
    lines.push("");
  }
  writeFileSync(join(OUT, "NOTES.md"), lines.join("\n"));
}

// ------------------------------------------------------------------ main

const args = process.argv.slice(2);
try {
  if (args[0] === "prep") {
    for (const u of ["demo-viewer", "demo-editor"]) {
      const p = await signIn(u, { save: true });
      await close(p);
      console.log(`saved session of ${u} at ${new Date().toISOString()}`);
    }
  } else if (args[0] === "activity") {
    await activity();
  } else if (args[0] === "notes") {
    notes();
  } else {
    for (const n of args) {
      if (!clips[n]) throw new Error(`no clip ${n}`);
      try {
        await clips[n]();
      } catch (e) {
        console.error(`  FAILED ${n}: ${e.message}`);
        process.exitCode = 1;
        for (const c of browser.contexts()) {
          for (const p of c.pages()) await p.screenshot({ path: `/tmp/rec/failed-${n}.png` }).catch(() => {});
          await c.close().catch(() => {});
        }
      }
    }
  }
} finally {
  await browser.close();
}
