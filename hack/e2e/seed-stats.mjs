// Writes a stats.json with 60 days of made-up usage into the directory given as argument, so the
// Statistics section can be looked at with charts that have something to show (run.sh does this
// when E2E_SEED_STATS=1; the specs then skip their "no data yet" checks). Numbers come from a
// fixed pseudo-random sequence: the same file every time.
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const dir = process.argv[2];
if (!dir) throw new Error("usage: seed-stats.mjs <data dir>");
mkdirSync(dir, { recursive: true });

let seed = 20261130;
const rnd = () => {
  seed = (seed * 1664525 + 1013904223) >>> 0;
  return seed / 2 ** 32;
};
const pick = (a) => a[Math.floor(rnd() * a.length)];
const HOUR = 3600;
const now = Math.floor(Date.now() / 1000);
const hourStart = (t) => t - (t % HOUR);
const dayStart = (t) => t - (t % 86400);

const users = ["alice", "bob", "carol"];
const models = ["fake/fake-small", "fake/fake-large"];
const tools = ["get_resource", "list_resources", "get_logs", "describe", "get_events", "query_metrics", "propose_action", "ask_user"];
const bounds = [250, 500, 1000, 2000, 3000, 5000, 8000, 12000, 20000, 30000, 45000, 60000, 90000, 120000, 180000, 300000];

/** A bucket with `turns` assistant turns, `busy` scaling everything else. */
function bucket(t, turns, busy) {
  const b = { t, p: [], tools: {}, out: {}, act: {}, ref: {}, prop: {}, lok: 0, lfail: 0, d: new Array(17).fill(0), s: 0 };
  const pairs = new Map();
  for (let i = 0; i < turns; i++) {
    const u = pick(users.slice(0, 1 + Math.floor(rnd() * 3)));
    const m = rnd() < 0.7 ? models[0] : models[1];
    const k = `${u}\0${m}`;
    const p = pairs.get(k) ?? { u, m, q: 0, t: 0, i: 0, o: 0 };
    p.t++;
    if (rnd() < 0.7) p.q++;
    p.i += Math.round(800 + rnd() * 6000);
    p.o += Math.round(100 + rnd() * 1200);
    pairs.set(k, p);
    const r = rnd();
    const out = r < 0.82 ? "done" : r < 0.88 ? "stopped" : r < 0.93 ? "limit" : r < 0.97 ? "failed" : "blocked";
    b.out[out] = (b.out[out] ?? 0) + 1;
    const ms = Math.round(900 * Math.exp(rnd() * 3.6));
    b.d[bounds.findIndex((x) => ms <= x) === -1 ? 16 : bounds.findIndex((x) => ms <= x)]++;
    for (let j = Math.floor(rnd() * 4); j > 0; j--) {
      const tl = pick(tools);
      b.tools[tl] = (b.tools[tl] ?? 0) + 1;
    }
    if (rnd() < 0.12) {
      const pr = pick(["done", "done", "rejected", "expired", "failed"]);
      b.prop[pr] = (b.prop[pr] ?? 0) + 1;
    }
  }
  b.p = [...pairs.values()].map((p) => ({ u: p.u, m: p.m, q: p.q, t: p.t, i: p.i, o: p.o }));
  b.lok = Math.round(rnd() * 3 * busy);
  b.lfail = rnd() < 0.2 ? 1 + Math.floor(rnd() * 3) : 0;
  for (const a of ["apply", "delete", "scale", "restart", "exec_start", "secret_reveal", "helm_rollback", "settings_change", "user_add"]) {
    if (rnd() < 0.35 * busy) b.act[a] = 1 + Math.floor(rnd() * 4 * busy);
  }
  if (rnd() < 0.3) b.ref.forbidden = 1 + Math.floor(rnd() * 3);
  if (rnd() < 0.08) b.ref.protected = 1;
  if (rnd() < 0.05) b.ref.rate_limited = 2;
  b.s = Math.round((1 + rnd() * 4) * busy);
  for (const k of ["tools", "out", "act", "ref", "prop"]) if (Object.keys(b[k]).length === 0) delete b[k];
  if (!b.lok) delete b.lok;
  if (!b.lfail) delete b.lfail;
  if (turns === 0) delete b.d;
  return b;
}

const hours = [];
for (let h = 47; h >= 0; h--) {
  const t = hourStart(now - h * HOUR);
  const hod = new Date(t * 1000).getUTCHours();
  const work = hod >= 7 && hod <= 18 ? 1 : 0.15;
  hours.push(bucket(t, Math.round(rnd() * 5 * work), work + 0.2));
}
const days = [];
const firstHour = hours[0].t;
for (let d = 60; d >= 0; d--) {
  const t = dayStart(now - d * 86400);
  if (t + 86400 > firstHour) continue;
  const weekday = new Date(t * 1000).getUTCDay();
  const busy = weekday === 0 || weekday === 6 ? 0.25 : 1;
  days.push(bucket(t, Math.round((8 + rnd() * 30) * busy), busy * 3));
}
writeFileSync(join(dir, "stats.json"), JSON.stringify({ version: 1, hours, days }), { mode: 0o600 });
console.log(`seeded ${join(dir, "stats.json")}: ${hours.length} hours, ${days.length} days`);
