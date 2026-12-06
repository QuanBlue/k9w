#!/usr/bin/env node
// Records the screen footage for the k9w promo video, take 2: every clip goes from search to action
// like a person using the app, with a visible cursor, smooth mouse paths, waits sped up 4x, and
// focus boxes + key log for the video composition.
//
//   node marketing/k9w-ad/capture/record2.mjs prep               sign in demo-viewer and demo-editor, save their sessions
//   node marketing/k9w-ad/capture/record2.mjs activity           demo activity for the audit log (once)
//   node marketing/k9w-ad/capture/record2.mjs keys overview ...  record the named clips
//   node marketing/k9w-ad/capture/record2.mjs notes              write footage-v2/NOTES.md from the marks
//
// Needs the demo environment of hack/capture-shots.sh (up) and the env of capture-shots.mjs:
// SHOTS_WORK, K9W_URL, K9W_AI_URL, K9W_LOCAL_URL, SHOTS_PLAYWRIGHT, SHOTS_REWRITE.
// Output: footage-v2/<name>.mp4 (3840x2280, 60 fps), <name>.png (contact sheet), <name>.marks.json:
//   duration, marks [{at,label,box:{x,y,w,h},mouse:{x,y}}], keys [{at,key,(start,end)}],
//   speedups [{from,to,factor}] -- all in seconds of the delivered clip; boxes in CSS px (1440x855).
// Waits longer than 0.8 s (and the typed 2FA code) are played 4x faster: the frame durations of those
// ranges are divided by 4 when the concat list is built.

import { execFileSync } from "node:child_process";
import { createHmac } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { hostname, userInfo } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const OUT = resolve(here, "../assets/footage-v2");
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
const SPEED = 4; // factor of the sped-up waits
const LONG = 0.8; // waits longer than this (s) are sped up

const browser = await chromium.launch();
mkdirSync(OUT, { recursive: true });
mkdirSync(dirname(STATE), { recursive: true });

// ------------------------------------------------------------------ page + cursor overlay

/** Runs in every page: a big cursor that follows the mouse, a glow ring, a ripple on mousedown. */
function cursorOverlay() {
  const css = `*{cursor:none!important}
#k9w-cur{position:fixed;left:0;top:0;width:0;height:0;z-index:2147483647;pointer-events:none;will-change:transform}
#k9w-cur .ring{position:absolute;left:-26px;top:-26px;width:52px;height:52px;border-radius:50%;
  background:radial-gradient(circle,rgba(255,165,0,.42) 0%,rgba(255,165,0,.22) 45%,rgba(255,165,0,0) 72%);
  box-shadow:0 0 22px 6px rgba(255,165,0,.35)}
#k9w-cur svg{position:absolute;left:-2px;top:-2px;width:28px;height:28px;filter:drop-shadow(0 0 3px rgba(255,165,0,.95)) drop-shadow(0 2px 3px rgba(0,0,0,.6))}
.k9w-ripple{position:fixed;width:56px;height:56px;margin:-28px 0 0 -28px;border-radius:50%;border:4px solid #ffa500;
  box-shadow:0 0 14px 2px rgba(255,165,0,.7);pointer-events:none;z-index:2147483646}`;
  const mount = () => {
    if (document.getElementById("k9w-cur")) return;
    const st = document.createElement("style");
    st.textContent = css;
    const el = document.createElement("div");
    el.id = "k9w-cur";
    el.style.display = "none";
    el.innerHTML = `<div class="ring"></div><svg viewBox="0 0 28 28"><path d="M3 2 L3 22 L8.2 17.4 L11.8 25.6 L15.4 24 L11.8 16 L19 16 Z" fill="#fff" stroke="#111" stroke-width="1.6" stroke-linejoin="round"/></svg>`;
    document.documentElement.append(st, el);
    const move = (x, y) => {
      el.style.display = "block";
      el.style.transform = `translate(${x}px,${y}px)`;
    };
    addEventListener("mousemove", (e) => move(e.clientX, e.clientY), true);
    addEventListener(
      "mousedown",
      (e) => {
        move(e.clientX, e.clientY);
        const r = document.createElement("div");
        r.className = "k9w-ripple";
        r.style.left = `${e.clientX}px`;
        r.style.top = `${e.clientY}px`;
        document.documentElement.append(r);
        r.animate([{ transform: "scale(.3)", opacity: 1 }, { transform: "scale(1.9)", opacity: 0 }], { duration: 400, easing: "ease-out" }).onfinish = () => r.remove();
      },
      true,
    );
  };
  if (document.documentElement) mount();
  else addEventListener("DOMContentLoaded", mount);
}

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
  await ctx.addInitScript(cursorOverlay);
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

// ------------------------------------------------------------------ helpers (no recording)

const rnd = (a, b) => a + Math.random() * (b - a);
const rows = (p) => p.locator("#main-grid .tbody [role=row]");
const rowOf = (p, prefix) => rows(p).filter({ has: p.locator("[role=gridcell]:first-child", { hasText: new RegExp(`^\\s*${prefix}`) }) }).first();
async function select(p, prefix) {
  await rowOf(p, prefix).click();
  await p.mouse.move(2, 2);
  await sleep(250);
}
const crashing = (p, resource = "pods") =>
  rowOf(p, "payments-sync")
    .filter({ hasText: resource === "pods" ? /CrashLoopBackOff/ : /0\/1/ })
    .waitFor({ timeout: 360_000 });

async function guard(p, what) {
  const text = await p.evaluate(() =>
    [document.body.innerText, ...[...document.querySelectorAll("input, textarea")].map((i) => i.value), ...[...document.querySelectorAll("[title]")].map((e) => e.title)].join("\n"),
  );
  const bad = FORBIDDEN.exec(text);
  if (bad) throw new Error(`${what}: the page shows "${text.slice(Math.max(0, bad.index - 60), bad.index + 60)}"`);
}
async function clean(p, what) {
  await p.locator(".flash").waitFor({ state: "hidden", timeout: 15_000 }).catch(() => {});
  await guard(p, what);
  const flash = await p.locator(".flash:visible").allInnerTexts();
  if (flash.join("").trim()) throw new Error(`${what}: a message is showing: ${flash.join(" ")}`);
  if (await p.locator(".banner.info:visible").count()) throw new Error(`${what}: still loading`);
}

/** The page settled on the pod list of "shop" with payments-sync crash looping (before a clip). */
async function list(base, resource, user, path) {
  const p = await open(base, path ?? `/ns/shop/${resource}`, user);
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

const ease = (t) => (t < 0.5 ? 2 * t * t : 1 - Math.pow(-2 * t + 2, 2) / 2);
const r1 = (x) => Math.round(x * 10) / 10;
const r2 = (x) => Math.round(x * 100) / 100;
const rbox = (b) => (b ? { x: Math.round(b.x), y: Math.round(b.y), w: Math.round(b.width ?? b.w), h: Math.round(b.height ?? b.h) } : null);

class Recorder {
  constructor(p, name) {
    this.p = p;
    this.name = name;
    this.dir = mkdtempSync(join(existsSync("/dev/shm") ? "/dev/shm" : "/tmp", `rec-${name}-`));
    this.frames = []; // {file, ts}
    this.marks = []; // {t, label, box, mouse}   t = wall clock seconds
    this.keys = []; // {t, t2?, key}
    this.fastRanges = []; // {a, b}
    this.writes = [];
    this.mx = 900;
    this.my = 600;
  }
  now() {
    return Date.now() / 1000;
  }
  async start() {
    // The cursor shows from the first frame.
    await this.p.mouse.move(this.mx, this.my);
    await sleep(200);
    this.cdp = await this.p.context().newCDPSession(this.p);
    this.cdp.on("Page.screencastFrame", (f) => {
      const file = join(this.dir, `f${String(this.frames.length).padStart(5, "0")}.jpg`);
      this.frames.push({ file, ts: f.metadata.timestamp });
      this.writes.push(import("node:fs/promises").then((fs) => fs.writeFile(file, Buffer.from(f.data, "base64"))));
      this.cdp.send("Page.screencastFrameAck", { sessionId: f.sessionId }).catch(() => {});
    });
    this.t0 = this.now();
    await this.cdp.send("Page.startScreencast", { format: "jpeg", quality: 95, maxWidth: W, maxHeight: H, everyNthFrame: 1 });
    for (let i = 0; i < 50 && !this.frames.length; i++) await sleep(100);
    if (!this.frames.length) throw new Error("the screencast delivered no frame");
  }

  // ---- actions
  /** Smooth multi-step mouse path to (x, y). */
  async glide(x, y, steps = 25) {
    const [fx, fy] = [this.mx, this.my];
    for (let i = 1; i <= steps; i++) {
      const t = ease(i / steps);
      await this.p.mouse.move(fx + (x - fx) * t, fy + (y - fy) * t);
      await sleep(11);
    }
    this.mx = x;
    this.my = y;
  }
  /** Locator -> its box (CSS px) or null. */
  async box(loc) {
    if (!loc) return null;
    if (loc.x !== undefined && loc.width === undefined && loc.w !== undefined) return loc;
    const b = await loc.boundingBox();
    return b ? rbox(b) : null;
  }
  /** Moves the mouse onto the thing (a point inside it, left of the middle so text stays readable). */
  async hover(loc, { fx = 0.55, fy = 0.5, steps = 25 } = {}) {
    const b = await loc.boundingBox();
    if (!b) throw new Error(`${this.name}: hover target has no box`);
    await this.glide(b.x + b.width * fx, b.y + b.height * fy, steps);
    await sleep(450);
  }
  async click(loc, opts = {}) {
    await this.hover(loc, { fx: 0.5, fy: 0.5, ...opts });
    await sleep(150);
    await this.p.mouse.down();
    await sleep(70);
    await this.p.mouse.up();
  }
  /** One key press, logged. */
  async press(k, after = 300) {
    this.keys.push({ t: this.now(), key: k });
    await this.p.keyboard.press(k);
    await sleep(after);
  }
  /** Types a string at a human pace, logged as one entry. shown=false hides the characters in the log. */
  async type(s, { gap = [60, 90], shown = s } = {}) {
    const t = this.now();
    for (const ch of s) {
      await this.p.keyboard.press(ch === " " ? "Space" : ch);
      await sleep(rnd(gap[0], gap[1]));
    }
    this.keys.push({ t, t2: this.now(), key: shown });
  }
  /** Runs fn; if it took longer than 0.8 s (or force) its range is played 4x faster. */
  async fast(fn, { force = false } = {}) {
    const a = this.now();
    const v = await fn();
    const b = this.now();
    if (force || b - a > LONG) this.fastRanges.push({ a, b });
    return v;
  }
  /** A mark with the focus box of what the action is about and the mouse position. */
  async mark(label, target, { guardPage = true } = {}) {
    const t = this.now();
    const boxes = [];
    for (const x of [target].flat().filter(Boolean)) {
      const b = await this.box(x);
      if (b) boxes.push(b);
    }
    let box = null;
    if (boxes.length) {
      const x0 = Math.min(...boxes.map((b) => b.x));
      const y0 = Math.min(...boxes.map((b) => b.y));
      const x1 = Math.max(...boxes.map((b) => b.x + b.w));
      const y1 = Math.max(...boxes.map((b) => b.y + b.h));
      box = { x: Math.max(0, x0), y: Math.max(0, y0), w: Math.min(VW, x1) - Math.max(0, x0), h: Math.min(VH, y1) - Math.max(0, y0) };
    }
    this.marks.push({ t, label, box, mouse: { x: Math.round(this.mx), y: Math.round(this.my) } });
    console.log(`  ${(t - this.t0).toFixed(1)} s  ${label}  ${box ? JSON.stringify(box) : ""}`);
    if (guardPage) await guard(this.p, `${this.name}/${label}`);
  }

  // ---- finish: frames -> sped-up concat list -> mp4
  async stop() {
    const end = this.now();
    await this.cdp.send("Page.stopScreencast");
    await sleep(300);
    await Promise.all(this.writes);
    const f = this.frames;
    f[0].ts = Math.min(f[0].ts, this.t0);
    const base = f[0].ts;
    // merged fast ranges
    const rs = this.fastRanges
      .map((x) => ({ a: Math.max(x.a, base), b: Math.min(x.b, end) }))
      .filter((x) => x.b > x.a)
      .sort((x, y) => x.a - y.a);
    const merged = [];
    for (const x of rs) (merged.at(-1) && x.a <= merged.at(-1).b ? (merged.at(-1).b = Math.max(merged.at(-1).b, x.b)) : merged.push({ ...x }));
    const outDur = (a, b) => b - a - merged.reduce((s, x) => s + Math.max(0, Math.min(b, x.b) - Math.max(a, x.a)) * (1 - 1 / SPEED), 0);
    const toOut = (t) => outDur(base, Math.min(Math.max(t, base), end));

    const list =
      f.map((x, i) => `file '${x.file}'\nduration ${Math.max(0.001, outDur(x.ts, i + 1 < f.length ? f[i + 1].ts : end)).toFixed(4)}\n`).join("") + `file '${f.at(-1).file}'\n`;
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
    const marks = this.marks.map((m) => ({ at: r2(toOut(m.t)), label: m.label, box: m.box, mouse: m.mouse }));
    const keys = this.keys.map((k) => (k.t2 ? { at: r2(toOut(k.t)), key: k.key, start: r2(toOut(k.t)), end: r2(toOut(k.t2)) } : { at: r2(toOut(k.t)), key: k.key }));
    const speedups = merged.map((x) => ({ from: r2(toOut(x.a)), to: r2(toOut(x.b)), factor: SPEED }));
    const gaps = f.slice(1).map((x, i) => x.ts - f[i].ts);
    const stat = { frames: f.length, avgFps: r1(f.length / (end - base)), maxGapMs: Math.round(Math.max(...gaps, 0) * 1000), realSeconds: r1(end - base) };
    writeFileSync(join(OUT, `${this.name}.marks.json`), JSON.stringify({ duration: r2(dur), viewport: { w: VW, h: VH }, ...stat, marks, keys, speedups }, null, 1));
    // contact sheet: a frame at each mark (at most 8) + the end
    let at = [...new Set(marks.map((m) => Math.min(m.at + 0.3, dur - 0.1)))];
    if (at.length > 9) at = at.filter((_, i) => i % Math.ceil(at.length / 9) === 0 || i === at.length - 1).slice(-9);
    at.push(Math.max(0, dur - 0.1));
    const tmp = join(this.dir, "c");
    mkdirSync(tmp);
    at.forEach((s, i) => execFileSync("ffmpeg", ["-y", "-loglevel", "error", "-ss", String(Math.max(0, s)), "-i", mp4, "-frames:v", "1", "-vf", "scale=960:-1", join(tmp, `c${i}.png`)]));
    const cols = at.length > 6 ? 4 : 3;
    execFileSync("montage", [...at.map((_, i) => join(tmp, `c${i}.png`)), "-tile", `${cols}x`, "-geometry", "+6+6", "-background", "#111", join(OUT, `${this.name}.png`)]);
    rmSync(this.dir, { recursive: true, force: true });
    console.log(`  ${this.name}.mp4  ${dur.toFixed(1)} s  (real ${stat.realSeconds} s, ${stat.frames} screencast frames, longest gap ${stat.maxGapMs} ms, ${speedups.length} speed-ups)`);
  }
}

async function record(name, p, fn, { endClean = true } = {}) {
  const rec = new Recorder(p, name);
  console.log(`== ${name}`);
  await rec.start();
  try {
    await fn(rec);
    if (endClean) await clean(p, name);
    else await guard(p, name);
    await sleep(300);
  } finally {
    await rec.stop();
    await close(p);
  }
}

// ------------------------------------------------------------------ shared steps

const promptBox = (p) => p.locator(".prompt");
/** The dialog box itself (the overlay around it covers the whole page). */
const box = (p) => p.locator("[role=dialog] > *").last();
/** Waits (outside the clip) until payments-sync shows CrashLoopBackOff, so the clip has no wait for it. */
async function crashLoopNow() {
  for (let i = 0; i < 400; i++) {
    const out = execFileSync("kubectl", ["--kubeconfig", join(WORK, "local/kubeconfig"), "-n", "shop", "get", "pods", "-o", "jsonpath={range .items[*]}{.metadata.name}={.status.containerStatuses[0].state.waiting.reason};{end}"]).toString();
    if (/payments-sync[^;]*=CrashLoopBackOff/.test(out)) return;
    await sleep(500);
  }
}
/** ":" + text + Enter, as a person. Marks the open command bar (box) and the Enter. */
async function command(r, text, { settle } = {}) {
  await r.press(":", 250);
  await r.p.locator(".prompt input").waitFor();
  await r.mark(`command bar open`, promptBox(r.p));
  await r.type(text);
  await sleep(250);
  await r.mark(`typed :${text}`, promptBox(r.p));
  await r.press("Enter", 0);
  if (settle) await r.fast(settle);
}
/** "/" + text + Enter. */
async function filter(r, text, { settle, replace = false } = {}) {
  await r.press("/", 250);
  await r.p.locator(".prompt input").waitFor();
  if (replace) await r.p.keyboard.press("Control+a");
  await r.mark(`filter prompt open`, promptBox(r.p));
  await r.type(text);
  await sleep(250);
  await r.mark(`typed /${text}`, promptBox(r.p));
  await r.press("Enter", 250);
  if (settle) await r.fast(settle);
}
/** Header + all rows of the table (CSS px). */
async function tableBox(p) {
  const a = await rows(p).first().boundingBox();
  const b = await rows(p).last().boundingBox();
  const g = await p.locator("#main-grid").boundingBox();
  return { x: Math.round(g.x), y: Math.round(a.y - 22), w: Math.round(g.width), h: Math.round(b.y + b.height - a.y + 26) };
}

// ------------------------------------------------------------------ clips

const clips = {
  // timing check: the page turns white at the mark; the video should show it at the same second
  async calib() {
    const p = await list(DEV, "pods");
    await record("calib", p, async (r) => {
      for (let i = 0; i < 3; i++) {
        await sleep(900);
        await p.evaluate(() => { document.documentElement.style.filter = "invert(1)"; });
        await r.mark("flip " + i);
        await sleep(900);
        await p.evaluate(() => { document.documentElement.style.filter = ""; });
        await r.mark("flip back " + i);
      }
      await sleep(500);
    });
  },

  // 1. keyboard tour (dev mode), starts on the Overview
  async keys() {
    const p = await list(DEV, "pods");
    await p.keyboard.type(":overview");
    await p.keyboard.press("Enter");
    await p.locator(".ov-summary .ov-card").nth(3).waitFor({ timeout: 30_000 });
    await sleep(1500);
    await crashLoopNow();
    await record("keys", p, async (r) => {
      await sleep(600);
      await r.mark("starts on the overview", p.locator(".ov-summary"));
      await command(r, "pods shop", { settle: () => crashing(p) });
      await r.mark("pods of shop", p.locator("#main-grid"));
      await filter(r, "pay", { settle: () => rowOf(p, "payments-sync").filter({ hasText: /CrashLoopBackOff/ }).waitFor({ timeout: 60_000 }) });
      const row = rowOf(p, "payments-sync");
      await r.hover(row);
      await r.mark("only payments-sync (CrashLoopBackOff) left", row);
      await r.press("l", 0);
      await r.fast(() => p.locator(".ll").first().waitFor({ timeout: 20_000 }));
      await sleep(250);
      await r.mark("l: logs of payments-sync", p.locator(".log-view"));
      await sleep(2000);
      await r.press("Escape", 400);
      await r.press("Shift+X", 0);
      await r.fast(() => p.getByText(/XRay/i).first().waitFor({ timeout: 10_000 }).then(() => rows(p).nth(2).waitFor({ timeout: 10_000 })));
      await r.mark("Shift+X: XRay tree", p.locator("#main-grid"));
      await sleep(3000);
    });
  },

  // 2. the overview
  async overview() {
    const p = await list(DEV, "pods");
    await record("overview", p, async (r) => {
      await sleep(300);
      await command(r, "overview", { settle: () => p.locator(".ov-summary .ov-card").nth(3).waitFor({ timeout: 30_000 }) });
      await sleep(250);
      const card = p.locator(".ov-summary .ov-card").first();
      await r.mark("overview opens", p.locator(".ov-summary"));
      await r.hover(card, { fx: 0.5, fy: 0.45 });
      await r.mark("mouse over the attention card", card);
      await sleep(150);
      await r.press("1", 0);
      await p.locator(".ov-detail").waitFor({ timeout: 10_000 });
      await sleep(250);
      await r.mark("1: the card in full", p.locator(".ov-detail-block").first());
      await sleep(1500);
    });
  },

  // 3. Kubernetes RBAC refuses a viewer
  async "rbac-denied"() {
    const p = await list(LOCAL, "deployments", "demo-viewer");
    await record(
      "rbac-denied",
      p,
      async (r) => {
        await sleep(300);
        await command(r, "pods shop", { settle: () => rowOf(p, "mailer-").waitFor() });
        await filter(r, "mailer");
        const row = rowOf(p, "mailer-");
        await r.hover(row);
        await r.mark("viewer's pod row", row);
        const pod = (await row.locator("[role=gridcell]").first().innerText()).trim();
        await r.press("Control+d", 0);
        await p.locator("#confirm-name").waitFor();
        await sleep(300);
        await r.mark("delete dialog", box(p));
        await p.locator("#confirm-name").focus();
        await r.type(pod, { gap: [35, 60] });
        await sleep(250);
        await r.mark("name typed in the confirm field", p.locator("#confirm-name"));
        await r.press("Enter", 0);
        const code = p.locator("#stepup-code");
        await r.fast(() => code.waitFor({ timeout: 15_000 }));
        await sleep(200);
        await r.mark("Verify it's you", box(p));
        await sleep(500);
        const totp = await nextTotp(secrets()["demo-viewer"]);
        await r.fast(() => r.type(totp, { gap: [60, 90], shown: "<2FA code>" }), { force: true });
        await r.fast(() => p.locator(".flash:visible").waitFor({ timeout: 15_000 }));
        await sleep(150);
        const toast = p.locator(".flash:visible").first();
        await r.mark(`403 forbidden toast: ${(await toast.innerText()).replace(/\s+/g, " ").slice(0, 100)}`, toast);
        await sleep(2000);
      },
      { endClean: false },
    );
  },

  // 4. step-up while scaling
  async stepup() {
    const p = await list(LOCAL, "pods", "demo-editor");
    let was = "2";
    await record("stepup", p, async (r) => {
      await sleep(300);
      await command(r, "deploy shop", { settle: () => rowOf(p, "worker").waitFor() });
      await filter(r, "worker");
      const row = rowOf(p, "worker");
      await r.hover(row);
      await r.mark("worker deployment", row);
      was = (await row.innerText()).match(/(\d+)\/(\d+)/)?.[2] ?? "2";
      writeFileSync(join(WORK, "rec-scale-was"), `worker ${was}\n`);
      await r.press("s", 0);
      const input = p.getByRole("dialog").locator("input").first();
      await input.waitFor();
      await sleep(250);
      await r.mark("scale dialog", box(p));
      await input.press("Control+a");
      await r.type(String(Number(was) + 1));
      await sleep(250);
      await r.press("Enter", 0);
      const code = p.locator("#stepup-code");
      await r.fast(() => code.waitFor({ timeout: 15_000 }));
      await sleep(200);
      await r.mark("Verify it's you", box(p));
      await sleep(600);
      const totp = await nextTotp(secrets()["demo-editor"]);
      await r.fast(() => r.type(totp, { gap: [60, 90], shown: "<2FA code>" }), { force: true });
      await r.fast(() => code.waitFor({ state: "hidden", timeout: 15_000 }));
      await sleep(250);
      await r.mark("code accepted, scaled", row);
      await sleep(1300);
    }, { endClean: false });
    // restore the replicas
    execFileSync("kubectl", ["--kubeconfig", join(WORK, "local/kubeconfig"), "-n", "shop", "scale", "deploy/worker", `--replicas=${was}`]);
    console.log(`  worker restored to ${was}`);
  },

  async "can-i"() {
    await canI("demo-viewer", "can-i");
  },
  async "can-i-editor"() {
    await canI("demo-editor", "can-i-editor");
  },

  // 6. the per-cluster access table
  async access() {
    const p = await adminAt("clusters");
    await record("access", p, async (r) => {
      await sleep(300);
      await command(r, "admin", { settle: () => p.locator("#admin-side").waitFor() });
      await r.mark("admin console", p.locator(".admin-side"));
      const side = p.locator("#side-clusters");
      await r.click(side);
      await r.fast(() => rows(p).first().waitFor());
      await sleep(250);
      await r.mark("Clusters section", p.locator(".admin-main"));
      const staging = rowOf(p, "staging");
      await r.click(staging, { fx: 0.3 });
      await sleep(300);
      await r.mark("click on staging", staging);
      await r.press("x", 0);
      const d = p.getByRole("dialog");
      await d.getByText("Access to staging").waitFor();
      await sleep(300);
      await r.mark("x: access table of staging", box(p));
      await sleep(2000);
    });
  },

  // 7. the audit log
  async audit() {
    const p = await adminAt("audit");
    await record("audit", p, async (r) => {
      await sleep(300);
      await command(r, "admin audit", { settle: () => rows(p).first().waitFor() });
      await sleep(300);
      await r.hover(rows(p).filter({ hasText: /scale/ }).first(), { fx: 0.4 });
      await r.mark("audit log: the editor's writes (restart, scale)", await tableBox(p));
      await filter(r, "delete");
      await sleep(300);
      await r.hover(rows(p).filter({ hasText: /denied/ }).first(), { fx: 0.4 });
      await r.mark("/delete: the viewer's denied delete", await tableBox(p));
      await sleep(1600);
    });
  },

  // 8. the assistant
  async ai() {
    const p = await list(AI, "pods");
    await crashLoopNow();
    await record("ai", p, async (r) => {
      await sleep(300);
      await command(r, "pods shop", { settle: () => crashing(p) });
      await filter(r, "pay", { settle: () => rowOf(p, "payments-sync").filter({ hasText: /CrashLoopBackOff/ }).waitFor({ timeout: 60_000 }) });
      const row = rowOf(p, "payments-sync");
      await r.hover(row);
      await r.mark("payments-sync", row);
      await r.press(":", 250);
      await p.locator(".prompt input").waitFor();
      await r.type("ai");
      await r.mark("typed :ai", promptBox(p));
      await r.press("Enter", 0);
      const input = p.locator(".ai-input");
      await r.fast(() => p.locator(".ai-notice").or(input).first().waitFor());
      if (await p.locator(".ai-notice").isVisible()) await r.press("Enter", 400);
      await input.focus();
      await sleep(250);
      await r.mark("assistant open", input);
      await r.type("Why is payments-sync crash looping?", { gap: [70, 110] });
      await sleep(250);
      await r.mark("question typed", input);
      await r.press("Enter", 0);
      await r.fast(() => p.locator(".ai-card").waitFor({ timeout: 60_000 }));
      await sleep(300);
      const card = p.locator(".ai-card").first();
      await r.mark("proposal card", card);
      await sleep(1500);
      const reject = p.getByRole("button", { name: "<n> Reject", exact: true });
      await reject.waitFor();
      await r.hover(reject, { fx: 0.5, fy: 0.5, steps: 30 });
      await r.mark("mouse on Reject", reject);
      await sleep(250);
      await r.click(reject, { steps: 4 });
      await sleep(300);
      await r.mark("proposal rejected", card);
      await sleep(700);
    });
  },
};

async function canI(user, name) {
  const p = await signIn(user);
  await sleep(2500);
  await record(name, p, async (r) => {
    await sleep(300);
    await command(r, "can-i", { settle: () => p.getByText("Rights of").waitFor({ timeout: 30_000 }) });
    await sleep(500);
    await r.mark(`can-i: rights of ${user}`, p.locator("#main-grid"));
    await filter(r, "pod|sec|dep");
    await sleep(300);
    await r.hover(rows(p).nth(2), { fx: 0.3 });
    await r.mark("filtered: pods, secrets, deployments", await tableBox(p));
    await sleep(1200);
  });
}

async function adminAt(section) {
  const p = await signIn("admin");
  await sleep(2500);
  if (section === "clusters") {
    await ensureClusters(p);
    await command2(p, "admin clusters");
    await p.waitForURL(/\/admin\/clusters$/);
    await rows(p).first().waitFor();
    await p.keyboard.press("r");
    for (const id of ["staging", "lab"]) await rowOf(p, id).getByText("ok", { exact: true }).first().waitFor({ timeout: 90_000 });
    await sleep(500);
  }
  await command2(p, "pods shop");
  await p.getByText("payments-sync").first().waitFor();
  await sleep(1500);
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
async function command2(p, s) {
  await p.keyboard.press(":");
  await p.locator(".prompt input").waitFor();
  await p.keyboard.type(s, { delay: 30 });
  await p.keyboard.press("Enter");
}
async function addCluster(p, id, name, kubeconfig) {
  await command2(p, "admin clusters");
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
  await command2(p, "pods shop");
  await p.getByText("payments-sync").first().waitFor();
}

// ------------------------------------------------------------------ demo activity (as in hack/capture-shots.mjs)

async function activity() {
  const done = join(WORK, "activity.done");
  if (existsSync(done)) return;
  console.log("  (demo activity)");
  const logout = async (p) => {
    await command2(p, "logout");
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
  await command2(p, "deployments shop");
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
  const lines = [];
  for (const n of names) {
    const m = JSON.parse(readFileSync(join(OUT, `${n}.marks.json`), "utf8"));
    lines.push(`### ${n}.mp4 — ${m.duration} s (real time ${m.realSeconds} s)`, "");
    lines.push(`Screencast: ${m.frames} frames (${m.avgFps}/s, longest gap ${m.maxGapMs} ms). Speed-ups (4x): ${m.speedups.map((s) => `${s.from}-${s.to} s`).join(", ") || "none"}. Contact sheet: ${n}.png`, "");
    for (const x of m.marks) lines.push(`- ${x.at.toFixed(2)} s: ${x.label}${x.box ? ` — box ${x.box.x},${x.box.y} ${x.box.w}x${x.box.h}` : ""}`);
    lines.push("");
  }
  writeFileSync(join(OUT, "marks-summary.md"), lines.join("\n"));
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
        console.error(`  FAILED ${n}: ${e.stack ?? e.message}`);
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
