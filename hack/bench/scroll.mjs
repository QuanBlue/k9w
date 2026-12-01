// Browser side of the benchmark: one Chromium tab on the pods of all
// namespaces. Measures the time to the first and to all rows, frame times while
// the table scrolls, and the main-thread stalls caused by live updates, in the
// default order and sorted by CPU. Prints one JSON object. The driver runs it
// (hack/bench/driver) with BENCH_URL and BENCH_PODS; Playwright comes from
// hack/e2e/node_modules.
import { createRequire } from "node:module";

const require = createRequire(new URL("../e2e/package.json", import.meta.url));
const { chromium } = require("@playwright/test");

const url = process.env.BENCH_URL ?? "http://127.0.0.1:9106";
const pods = Number(process.env.BENCH_PODS ?? 20000);
const OBSERVE_MS = 40_000; // at least two metrics polls (15 s)
const SCROLL_MS = 8_000;
const ROW_H = 18;
const GRID = "[role=grid]";

const round = (v) => Math.round(v * 10) / 10;
const sum = (a) => a.reduce((s, v) => s + v, 0);
const rank = (sorted, p) => sorted[Math.min(sorted.length - 1, Math.max(0, Math.ceil(p * sorted.length) - 1))] ?? 0;
const stalls = (long) => ({ count: long.length, totalMs: round(sum(long)), maxMs: round(Math.max(0, ...long)) });
const log = (m) => process.stderr.write(`scroll: ${m}\n`);

const browser = await chromium.launch();
try {
  const page = await browser.newPage({ viewport: { width: 1600, height: 900 } });
  const sockets = { opened: 0, closed: 0 };
  page.on("websocket", (ws) => {
    sockets.opened++;
    ws.on("close", () => sockets.closed++);
  });
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await page.addInitScript(() => {
    window.__long = [];
    new PerformanceObserver((l) => {
      for (const e of l.getEntries()) window.__long.push(e.duration);
    }).observe({ type: "longtask", buffered: true });
  });
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("Performance.enable");
  const metrics = async () => Object.fromEntries((await cdp.send("Performance.getMetrics")).metrics.map((m) => [m.name, m.value]));
  const busy = (a, b) => ({
    taskMs: round((b.TaskDuration - a.TaskDuration) * 1000),
    scriptMs: round((b.ScriptDuration - a.ScriptDuration) * 1000),
    layoutMs: round((b.LayoutDuration - a.LayoutDuration) * 1000),
    styleMs: round((b.RecalcStyleDuration - a.RecalcStyleDuration) * 1000),
    jsHeapMiB: round(b.JSHeapUsedSize / 1048576),
  });
  const takeLong = () => page.evaluate(() => window.__long.splice(0));

  /** Waits, without touching the page, and reports what the live updates cost. */
  async function observe() {
    await takeLong();
    const before = await metrics();
    const closed = sockets.closed;
    await page.waitForTimeout(OBSERVE_MS);
    return { seconds: OBSERVE_MS / 1000, longTasks: stalls(await takeLong()), mainThread: busy(before, await metrics()), socketDrops: sockets.closed - closed };
  }

  /** Scrolls the grid by `rows` rows every animation frame, back and forth. */
  async function scroll(rows) {
    await takeLong();
    const before = await metrics();
    const frames = await page.evaluate(
      ([grid, step, ms]) =>
        new Promise((done) => {
          const el = document.querySelector(grid);
          el.scrollTop = 0;
          const frames = [];
          let last;
          let end;
          let dir = 1;
          const tick = (now) => {
            if (last === undefined) end = now + ms;
            else frames.push(now - last);
            last = now;
            const max = el.scrollHeight - el.clientHeight;
            let top = el.scrollTop + dir * step;
            if (top >= max) [dir, top] = [-1, max];
            else if (top <= 0) [dir, top] = [1, 0];
            el.scrollTop = top;
            if (now < end) requestAnimationFrame(tick);
            else done(frames);
          };
          requestAnimationFrame(tick);
        }),
      [GRID, rows * ROW_H, SCROLL_MS],
    );
    const long = await takeLong();
    const s = [...frames].sort((a, b) => a - b);
    return {
      rowsPerFrame: rows,
      frames: s.length,
      fps: round((1000 * s.length) / sum(s)),
      frameMs: { p50: round(rank(s, 0.5)), p95: round(rank(s, 0.95)), p99: round(rank(s, 0.99)), max: round(s.at(-1) ?? 0) },
      framesOver33ms: s.filter((v) => v > 33.4).length,
      longTasks: stalls(long),
      mainThread: busy(before, await metrics()),
    };
  }

  const start = Date.now();
  await page.goto(`${url}/ns/_all/pods`);
  await page.locator(`${GRID} [role=row][data-key]`).first().waitFor({ timeout: 120_000 });
  const firstRowsMs = Date.now() - start;
  await page.waitForFunction(([grid, n]) => Number(document.querySelector(grid)?.getAttribute("aria-rowcount")) > n, [GRID, pods], { timeout: 180_000, polling: 100 });
  const fullTableMs = Date.now() - start;
  const load = { firstRowsMs, fullTableMs, longTasks: stalls(await takeLong()), domRows: await page.locator(`${GRID} .tbody [role=row]`).count() };
  log(`loaded ${pods} pods in ${fullTableMs} ms`);

  const byName = { idle: await observe(), scroll: await scroll(3), jump: await scroll(Math.ceil(pods / 200)) };
  log(`default order: p95 frame ${byName.scroll.frameMs.p95} ms, longest idle stall ${byName.idle.longTasks.maxMs} ms`);

  await takeLong();
  const clicked = Date.now();
  await page.locator(`${GRID} [role=columnheader]`, { hasText: /^CPU/ }).first().click();
  await page.locator(`${GRID} [role=columnheader][aria-sort]`, { hasText: /^CPU/ }).waitFor();
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
  const sortMs = Date.now() - clicked;
  const byCpu = { sortMs, idle: await observe(), scroll: await scroll(3) };
  log(`sorted by CPU: p95 frame ${byCpu.scroll.frameMs.p95} ms, longest idle stall ${byCpu.idle.longTasks.maxMs} ms`);

  process.stdout.write(
    JSON.stringify({ browser: `chromium ${browser.version()} headless`, viewport: "1600x900", rows: pods, load, defaultOrder: byName, sortedByCpu: byCpu, sockets, pageErrors: errors }),
  );
} finally {
  await browser.close();
}
