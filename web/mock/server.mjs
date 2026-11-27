// Mock w9s backend for frontend development. Plain node:http + ws.
// Implements the parts of docs/api.md that M0 uses.
//
// Env:
//   W9S_MOCK_PORT     listen port on 127.0.0.1 (default 18080)
//   W9S_MOCK_ORIGIN   exact Origin accepted on /ws (default http://localhost:5173)
//   W9S_MOCK_PODS     pods in "default" (default 1000; 10000 is fine)
//   W9S_MOCK_TICK_MS  diff batch interval (default 200)
//   W9S_MOCK_DIFF     comma list of diff ops to emit: add,upd,del (default all; "none" disables)
//   W9S_MOCK_HOT      updates favour the first N pods by name so they are visible (default 30)
//   W9S_MOCK_DROP_MS  if set, drop every socket at this interval (reconnect testing)
//   W9S_MOCK_STATIC   if set, serve this directory (built dist) with the production CSP

import { randomUUID } from "node:crypto";
import { createReadStream, statSync } from "node:fs";
import http from "node:http";
import { extname, join, resolve, sep } from "node:path";
import { WebSocketServer } from "ws";

const env = process.env;
const PORT = Number(env.W9S_MOCK_PORT ?? 18080);
const ORIGIN = env.W9S_MOCK_ORIGIN ?? "http://localhost:5173";
const PODS = Number(env.W9S_MOCK_PODS ?? 1000);
const TICK_MS = Number(env.W9S_MOCK_TICK_MS ?? 200);
const OPS = new Set((env.W9S_MOCK_DIFF ?? "add,upd,del").split(",").map((s) => s.trim()));
const HOT = Number(env.W9S_MOCK_HOT ?? 30);
const DROP_MS = Number(env.W9S_MOCK_DROP_MS ?? 0);
const STATIC = env.W9S_MOCK_STATIC ? resolve(env.W9S_MOCK_STATIC) : null;
const PAGE = 500;
const MAX_SUBS = 8;

// Deterministic PRNG so runs are comparable.
let seed = 42;
function rand() {
  seed = (seed + 0x6d2b79f5) | 0;
  let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}
const pick = (a) => a[Math.floor(rand() * a.length)];
const hex = (n) => Array.from({ length: n }, () => "bcdfghjklmnpqrstvwxz2456789"[Math.floor(rand() * 27)]).join("");

const APPS = ["api", "web", "worker", "cache", "auth", "billing", "search", "ingest", "notifier", "gateway", "metrics", "queue"];
const STATUSES = [
  ["Running", 85],
  ["Pending", 4],
  ["ContainerCreating", 3],
  ["CrashLoopBackOff", 3],
  ["Completed", 2],
  ["ImagePullBackOff", 1],
  ["Error", 1],
  ["Terminating", 1],
];
function randomStatus() {
  let r = rand() * 100;
  for (const [s, w] of STATUSES) if ((r -= w) < 0) return s;
  return "Running";
}

const NAMESPACES = { default: PODS, "kube-system": 14, monitoring: 40, "team-a": 250, "team-b": 6, empty: 0 };
const FORBIDDEN_NS = "restricted"; // not listed; subscribing returns err 403

const COLS = [
  { name: "NAME", type: "string", priority: 0 },
  { name: "READY", type: "string", priority: 0 },
  { name: "STATUS", type: "string", priority: 0 },
  { name: "RESTARTS", type: "string", priority: 0 },
  { name: "AGE", type: "string", priority: 0 },
  { name: "IP", type: "string", priority: 1 },
  { name: "NODE", type: "string", priority: 1 },
  { name: "NOMINATED NODE", type: "string", priority: 1 },
  { name: "READINESS GATES", type: "string", priority: 1 },
];

/** ns -> Map<uid, pod> */
const state = new Map();
const now = () => Date.now();

function newPod(ns, created = now() - Math.floor(rand() * 30 * 86400_000)) {
  const app = pick(APPS);
  const status = randomStatus();
  const containers = 1 + Math.floor(rand() * 2);
  return {
    uid: randomUUID(),
    ns,
    name: `${app}-${hex(10)}-${hex(5)}`,
    containers,
    status,
    restarts: status === "CrashLoopBackOff" ? 1 + Math.floor(rand() * 40) : rand() < 0.1 ? 1 : 0,
    created,
    ip: `10.${Math.floor(rand() * 255)}.${Math.floor(rand() * 255)}.${Math.floor(rand() * 255)}`,
    node: `node-${Math.floor(rand() * 12)}`,
  };
}

function age(ms) {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 120) return `${s}s`;
  if (s < 7200) return `${Math.floor(s / 60)}m`;
  if (s < 172800) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

function toRow(p) {
  const ready = p.status === "Running" ? p.containers : 0;
  return {
    uid: p.uid,
    ns: p.ns,
    name: p.name,
    cells: [p.name, `${ready}/${p.containers}`, p.status, String(p.restarts), age(now() - p.created), p.ip, p.node, null, null],
  };
}

for (const [ns, n] of Object.entries(NAMESPACES)) {
  const m = new Map();
  for (let i = 0; i < n; i++) {
    const p = newPod(ns);
    m.set(p.uid, p);
  }
  state.set(ns, m);
}

const sortedPods = (ns) => [...(state.get(ns)?.values() ?? [])].sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));

// ---- HTTP ----

const SEC_HEADERS = {
  "X-Content-Type-Options": "nosniff",
  "Referrer-Policy": "no-referrer",
  "Content-Security-Policy": "default-src 'self'; frame-ancestors 'none'",
};

function json(res, status, body) {
  res.writeHead(status, { "Content-Type": "application/json", "Cache-Control": "no-store", ...SEC_HEADERS });
  res.end(JSON.stringify(body));
}
const apiError = (res, status, code, message) => json(res, status, { error: { code, message } });

const TYPES = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript",
  ".css": "text/css",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".ico": "image/x-icon",
  ".json": "application/json",
};

function serveStatic(req, res, pathname) {
  let file = resolve(STATIC, "." + decodeURIComponent(pathname));
  if (file !== STATIC && !file.startsWith(STATIC + sep)) return apiError(res, 404, "not_found", "not found");
  let st;
  try {
    st = statSync(file);
  } catch {
    st = null;
  }
  if (!st || st.isDirectory()) {
    if (extname(pathname)) return apiError(res, 404, "not_found", "not found");
    file = join(STATIC, "index.html"); // SPA fallback for /ns/... routes
  }
  res.writeHead(200, { "Content-Type": TYPES[extname(file)] ?? "application/octet-stream", ...SEC_HEADERS });
  createReadStream(file).pipe(res);
}

const server = http.createServer((req, res) => {
  const { pathname } = new URL(req.url ?? "/", "http://mock");
  if (pathname === "/healthz" || pathname === "/readyz") return json(res, 200, { status: "ok" });
  if (pathname.startsWith("/api/")) {
    if (req.method !== "GET") return apiError(res, 405, "method_not_allowed", "M0 mock is read-only");
    switch (pathname) {
      case "/api/me":
        return json(res, 200, {
          username: "dev",
          groups: [],
          features: { readOnly: true, exec: false, secretReveal: false, portForward: false },
          csrfToken: "mock-csrf-token",
        });
      case "/api/namespaces":
        return json(res, 200, { namespaces: Object.keys(NAMESPACES) });
      case "/api/resources":
        return json(res, 200, {
          resources: [
            { group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true, verbs: ["get", "list", "watch"] },
            { group: "", version: "v1", resource: "namespaces", kind: "Namespace", shortNames: ["ns"], namespaced: false, verbs: ["get", "list", "watch"] },
            { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", shortNames: ["deploy"], namespaced: true, verbs: ["get", "list", "watch"] },
          ],
        });
      default:
        return apiError(res, 404, "not_found", "not found");
    }
  }
  if (STATIC && req.method === "GET") return serveStatic(req, res, pathname);
  apiError(res, 404, "not_found", "not found");
});

// ---- WebSocket ----

const wss = new WebSocketServer({ noServer: true, maxPayload: 64 * 1024 });
/** All live subscriptions: { ws, id, ns, listing, pending[] } */
const subs = new Set();

server.on("upgrade", (req, socket, head) => {
  const { pathname } = new URL(req.url ?? "/", "http://mock");
  if (pathname !== "/ws" || req.headers.origin !== ORIGIN) {
    // Exact match, like the real server: blocks cross-site WebSocket hijacking.
    console.log(`ws: rejected upgrade path=${pathname} origin=${req.headers.origin ?? "<none>"}`);
    socket.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\nContent-Length: 0\r\n\r\n");
    return;
  }
  wss.handleUpgrade(req, socket, head, (ws) => wss.emit("connection", ws));
});

const send = (ws, msg) => ws.readyState === ws.OPEN && ws.send(JSON.stringify(msg));

wss.on("connection", (ws) => {
  const mine = new Map(); // id -> sub
  const ping = setInterval(() => ws.ping(), 30_000);
  ws.on("close", () => {
    clearInterval(ping);
    for (const s of mine.values()) subs.delete(s);
  });
  ws.on("message", (data, isBinary) => {
    let msg;
    try {
      msg = JSON.parse(isBinary ? "" : data.toString());
    } catch {
      return send(ws, { id: "", t: "err", code: 400, message: "invalid JSON" });
    }
    if (!msg || typeof msg.id !== "string" || msg.id === "") {
      return send(ws, { id: "", t: "err", code: 400, message: "missing id" });
    }
    const { id } = msg;
    if (msg.op === "unsub") {
      const s = mine.get(id);
      if (s) {
        subs.delete(s);
        mine.delete(id);
      }
      return;
    }
    if (msg.op !== "sub") return send(ws, { id, t: "err", code: 400, message: `unsupported op ${msg.op}` });
    if (msg.gvr !== "v1/pods" && msg.gvr !== "_/v1/pods") {
      return send(ws, { id, t: "err", code: 404, message: `the mock serves v1/pods only, not ${msg.gvr}` });
    }
    const ns = typeof msg.ns === "string" ? msg.ns : "";
    if (ns === FORBIDDEN_NS) {
      return send(ws, { id, t: "err", code: 403, message: `pods is forbidden: User "w9s:dev" cannot list resource "pods" in the namespace "${ns}"` });
    }
    const old = mine.get(id);
    if (old) subs.delete(old);
    else if (mine.size >= MAX_SUBS) return send(ws, { id, t: "err", code: 429, message: "too many subscriptions" });
    const sub = { ws, id, ns, listing: true, pending: [] };
    mine.set(id, sub);
    subs.add(sub);
    streamList(sub);
  });
});

function streamList(sub) {
  const pods = sub.ns === "" ? Object.keys(NAMESPACES).flatMap(sortedPods) : sortedPods(sub.ns);
  const rows = pods.map(toRow);
  send(sub.ws, { id: sub.id, t: "cols", cols: COLS });
  let i = 0;
  const next = () => {
    if (!subs.has(sub)) return;
    const page = rows.slice(i, i + PAGE);
    i += PAGE;
    const more = i < rows.length;
    send(sub.ws, { id: sub.id, t: "rows", rows: page, ...(more ? { more: true } : {}) });
    if (more) return setTimeout(next, 15);
    sub.listing = false;
    for (const d of sub.pending) send(sub.ws, { id: sub.id, ...d });
    sub.pending = [];
  };
  setTimeout(next, 30);
}

function tick() {
  const active = new Set();
  for (const s of subs) {
    if (s.ns === "") Object.keys(NAMESPACES).forEach((n) => active.add(n));
    else if (state.has(s.ns)) active.add(s.ns);
  }
  for (const ns of active) {
    const pods = state.get(ns);
    const diff = { t: "diff", add: [], upd: [], del: [] };
    if (OPS.has("upd") && pods.size > 0) {
      const all = [...pods.values()];
      const hot = HOT > 0 ? sortedPods(ns).slice(0, HOT) : all;
      const n = 1 + Math.floor(rand() * 3);
      for (let k = 0; k < n; k++) {
        const p = rand() < 0.5 ? pick(hot) : pick(all);
        p.status = randomStatus();
        if (p.status === "CrashLoopBackOff" || rand() < 0.2) p.restarts++;
        diff.upd.push(toRow(p));
      }
    }
    if (OPS.has("add") && rand() < 0.15) {
      const p = newPod(ns, now());
      p.status = "ContainerCreating";
      pods.set(p.uid, p);
      diff.add.push(toRow(p));
    }
    if (OPS.has("del") && rand() < 0.15 && pods.size > 0) {
      const p = pick([...pods.values()]);
      pods.delete(p.uid);
      diff.del.push(p.uid);
      diff.upd = diff.upd.filter((r) => r.uid !== p.uid);
    }
    for (const key of ["add", "upd", "del"]) if (diff[key].length === 0) delete diff[key];
    if (Object.keys(diff).length === 1) continue;
    for (const s of subs) {
      if (s.ns !== ns && s.ns !== "") continue;
      if (s.listing) s.pending.push(diff);
      else send(s.ws, { id: s.id, ...diff });
    }
  }
}

if (!OPS.has("none")) setInterval(tick, TICK_MS);
if (DROP_MS > 0) setInterval(() => wss.clients.forEach((c) => c.close(1012, "mock restart")), DROP_MS);

server.listen(PORT, "127.0.0.1", () => {
  console.log(`w9s mock on http://127.0.0.1:${PORT}  pods(default)=${PODS}  ws origin=${ORIGIN}${STATIC ? `  static=${STATIC}` : ""}`);
});
