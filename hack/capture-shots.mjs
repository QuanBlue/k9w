#!/usr/bin/env node
// Regenerates the raster screenshots: docs/demo/assets/*.{png,gif} and site/img/*.webp.
//
//   node hack/capture-shots.mjs [docs|site|all]       (default: all)
//
// Needs, running and reachable:
//   K9W_MOCK_URL  (docs)  web/mock/server.mjs serving web/dist with the mock origin set to this URL, e.g.
//                         K9W_MOCK_STATIC=web/dist K9W_MOCK_PODS=10000 K9W_MOCK_PORT=8096 K9W_MOCK_ORIGIN=http://127.0.0.1:8096 node web/mock/server.mjs
//   K9W_URL       (site)  a real `k9w serve --dev-kubeconfig --read-only=false --feature-exec` on a kind cluster whose
//                         "shop" namespace holds the demo workloads (api x3, checkout x2, mailer, payments-sync
//                         crash-looping, search x2, web x3, worker x2; busybox, requests 10m/20Mi, limits 100m/128Mi).
// Tools: Playwright (npm ci in hack/e2e), ImageMagick `convert` with WebP and GIF support.
// Chromium may need extra shared libs; point LD_LIBRARY_PATH at them if it fails to start.
// K9W_REWRITE="from=to" (default "w9s-dev=k9w-dev") rewrites that text in API and WebSocket text frames so a
// cluster node still carrying an old name shows the new brand.

import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const { chromium } = createRequire(join(root, "hack/e2e/package.json"))("playwright");
const what = process.argv[2] ?? "all";
const MOCK = process.env.K9W_MOCK_URL ?? "http://127.0.0.1:8096";
const REAL = process.env.K9W_URL ?? "http://127.0.0.1:8095";
const [rwFrom, rwTo] = (process.env.K9W_REWRITE ?? "w9s-dev=k9w-dev").split("=");
// ONLY=card-themes regenerates just that site image (other site images are skipped whenever ONLY is set).
const ONLY = process.env.ONLY ? process.env.ONLY.split(",") : null;
const only = (n) => !ONLY || ONLY.includes(n);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const browser = await chromium.launch();

async function open(base, path, { dpr = 1.5, vw = 1280, vh = 760, scheme = "dark", rewrite = false } = {}) {
  const ctx = await browser.newContext({ viewport: { width: vw, height: vh }, deviceScaleFactor: dpr, colorScheme: scheme });
  await ctx.addInitScript(() => localStorage.setItem("k9w.guide.seen", "1"));
  const page = await ctx.newPage();
  if (rewrite && rwFrom) {
    await page.routeWebSocket(/\/ws/, (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((m) => server.send(m));
      server.onMessage((m) => ws.send(typeof m === "string" ? m.replaceAll(rwFrom, rwTo) : m));
    });
    await page.route("**/api/**", async (route) => {
      const res = await route.fetch();
      const type = res.headers()["content-type"] ?? "";
      if (!/json|text/.test(type)) return route.fulfill({ response: res });
      await route.fulfill({ response: res, body: (await res.text()).replaceAll(rwFrom, rwTo) });
    });
  }
  await page.goto(base + path);
  return page;
}
const key = async (p, ...ks) => { for (const k of ks) { await p.keyboard.press(k); await sleep(120); } };
const typed = async (p, s) => { await p.keyboard.type(s, { delay: 30 }); await sleep(150); };

// ------------------------------------------------------------------ site/img
const tmp = mkdtempSync(join(tmpdir(), "k9w-shots-"));
function webp(png, out, quality = 80, resize = null) {
  execFileSync("convert", [png, ...(resize ? ["-resize", resize] : []), "-quality", String(quality), "-define", "webp:method=6", join(root, "site/img", out)]);
}
async function site() {
  mkdirSync(join(root, "site/img"), { recursive: true });
  const real = (path, o = {}) => open(REAL, path, { rewrite: true, ...o });
  const podsReady = async (p) => { await p.getByText("payments-sync").first().waitFor(); await sleep(2500); };
  const full = async (name, p, outName = name) => {
    const f = join(tmp, `${outName}.png`);
    await p.screenshot({ path: f });
    webp(f, `${outName}.webp`);
    await p.context().close();
  };
  const crop = async (out, p, x, y, w, h) => {
    const f = join(tmp, `${out}.png`);
    await p.screenshot({ path: f, clip: { x, y, width: w, height: h } });
    webp(f, `${out}.webp`);
    await p.context().close();
  };

  let p;
  if (!ONLY) {
  p = await real("/ns/shop/pods"); await podsReady(p); await key(p, "j", "j"); await full("pods", p);

  p = await real("/ns/shop/pods"); await podsReady(p); await key(p, "l"); await sleep(4000); await full("logs", p);

  p = await real("/ns/shop/pods"); await podsReady(p); await key(p, ...Array(9).fill("j"), "s"); await sleep(3500);
  await p.keyboard.type("cat /etc/os-release 2>/dev/null; uname -sm\n", { delay: 25 }); await sleep(600);
  await p.keyboard.type("ls /\n", { delay: 25 }); await sleep(600);
  await p.keyboard.type("ps\n", { delay: 25 }); await sleep(1200); await full("shell", p);

  p = await real("/ns/shop/deployments"); await p.getByText("payments-sync").first().waitFor(); await sleep(1500);
  await key(p, ...Array(5).fill("j"), "e"); await sleep(3000); await full("editor", p);

  p = await real("/ns/shop/pods", { scheme: "dark" }); await podsReady(p); await typed(p, ":theme k9w-light"); await key(p, "Enter"); await sleep(800); await key(p, "j"); await sleep(500); await full("theme-light", p);

  p = await real("/ns/shop/pods"); await podsReady(p); await key(p, "j", "j"); await typed(p, ":dep"); await sleep(300); await full("command", p);

  p = await real("/ns/shop/pods"); await podsReady(p); await key(p, ...Array(6).fill("j"), "d"); await sleep(2500); await full("describe", p);

  p = await real("/ns/shop/deployments"); await p.getByText("payments-sync").first().waitFor(); await sleep(1500); await key(p, "j", "s"); await sleep(1200); await full("scale", p);

  p = await real("/ns/shop/pods"); await podsReady(p); await typed(p, "/mailer"); await key(p, "Enter"); await sleep(800); await key(p, "Control+d"); await sleep(1000); await full("delete", p);

  p = await real("/ns/shop/pods"); await podsReady(p); await key(p, "j", "j", "?"); await sleep(800); await full("help", p);

  // Cards: crops (CSS px) at the zoom the originals used.
  p = await real("/ns/shop/pods", { dpr: 2 }); await podsReady(p); await key(p, "j", "j"); await crop("card-table", p, 520, 152, 480, 300);
  p = await real("/ns/shop/pods", { dpr: 1.75 }); await podsReady(p); await key(p, "j", "j"); await typed(p, ":dep"); await crop("card-command", p, 0, 126, 960 / 1.75, 600 / 1.75);
  p = await real("/ns/shop/deployments", { dpr: 1.9 }); await p.getByText("payments-sync").first().waitFor(); await sleep(1500); await key(p, "j"); await crop("card-drill", p, 0, 144, 960 / 1.9, 600 / 1.9);
  p = await real("/ns/shop/pods", { dpr: 2 }); await podsReady(p); await key(p, "y"); await sleep(2000); await crop("card-yaml", p, 0, 160, 480, 300);
  }
  if (only("card-themes")) {
    // Whole picker dialog (tall viewport so the list is not scrolled), padded to 1.6:1, resized to 960x600.
    p = await real("/ns/shop/pods", { vh: 1000 }); await podsReady(p); await typed(p, ":theme"); await key(p, "Enter"); await sleep(800);
    const b = await p.locator(".theme-picker").boundingBox();
    let w = b.width + 32, h = b.height + 32;
    if (w / h < 1.6) w = h * 1.6; else h = w / 1.6;
    const x = Math.max(0, b.x + b.width / 2 - w / 2), y = Math.max(0, b.y + b.height / 2 - h / 2);
    const f = join(tmp, "card-themes.png");
    await p.screenshot({ path: f, clip: { x, y, width: w, height: h } });
    webp(f, "card-themes.webp", 80, "960x600!");
    await p.context().close();
  }
  if (!ONLY) {
  p = await real("/ns/shop/pods"); await podsReady(p); await typed(p, ":theme dracula"); await key(p, "Enter"); await sleep(800); await key(p, "j"); await sleep(500); await crop("card-dracula", p, 0, 0, 640, 400);
  }
}

// ------------------------------------------------------------------ docs/demo/assets
async function docs() {
  const out = join(root, "docs/demo/assets");
  mkdirSync(out, { recursive: true });
  const rows = async (p) => { await p.locator("text=/api-/").first().waitFor(); await sleep(1200); };
  const shot = async (name, p) => { await p.screenshot({ path: join(out, name) }); await p.context().close(); };
  const m = (o = {}) => open(MOCK, "/", { dpr: 2, vw: 1280, vh: 800, ...o });

  let p = await m(); await rows(p); await shot("screenshot-pods.png", p);
  p = await m(); await rows(p); await typed(p, "/crash"); await sleep(600); await shot("screenshot-filter.png", p);
  p = await m(); await rows(p); await typed(p, ":ns"); await sleep(400); await shot("screenshot-command.png", p);
  p = await m(); await rows(p); await key(p, "?"); await sleep(600); await shot("screenshot-help.png", p);

  // GIF: frames grabbed continuously while a scripted session runs.
  p = await m({ dpr: 1 }); await rows(p);
  const dir = join(tmp, "gif"); mkdirSync(dir);
  let n = 0, rec = true;
  const loop = (async () => { while (rec) { await p.screenshot({ path: join(dir, `f${String(n++).padStart(4, "0")}.png`) }); await sleep(40); } })();
  await sleep(1000);
  for (let i = 0; i < 8; i++) await key(p, "j");
  await key(p, "G"); await sleep(700); await key(p, "g"); await sleep(500);
  await typed(p, "/crash"); await sleep(1200); await key(p, "Escape"); await sleep(600);
  await typed(p, ":ns"); await key(p, "Enter"); await sleep(1000); await key(p, "j", "j"); await sleep(500); await key(p, "Enter"); await sleep(1200);
  await key(p, "?"); await sleep(1800); await key(p, "Escape"); await sleep(800);
  rec = false; await loop; await p.context().close();
  execFileSync("convert", ["-delay", "13", "-loop", "0", join(dir, "f*.png"), "-resize", "840x525", "-fuzz", "3%", "-layers", "OptimizeTransparency", "+dither", "-colors", "128", join(out, "demo.gif")]);
}

try {
  if (what === "docs" || what === "all") await docs();
  if (what === "site" || what === "all") await site();
} finally {
  await browser.close();
  rmSync(tmp, { recursive: true, force: true });
}
