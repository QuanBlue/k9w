// Mock k9w backend for frontend development. Plain node:http + ws.
// Covers docs/api.md sections 6-7 and Appendices A and B: discovery with short
// names (incl. a CRD and cluster-scoped kinds), Table-shaped subs with label/field
// selectors, object/describe (Secrets masked), logs with a configurable rate,
// exec as a tiny echo shell over the binary frame layout, and a local-auth mode
// with login, TOTP, enrollment, step-up, CSRF/Origin checks and rate limiting.
//
// Env:
//   K9W_MOCK_PORT        listen port on 127.0.0.1 (default 18080)
//   K9W_MOCK_ORIGIN      exact Origin accepted on /ws and pre-session auth calls (default http://localhost:5173)
//   K9W_MOCK_PODS        pods in "default" (default 1000; 10000 is fine)
//   K9W_MOCK_TICK_MS     diff batch interval (default 200)
//   K9W_MOCK_DIFF        comma list of diff ops to emit: add,upd,del (default all; "none" disables)
//   K9W_MOCK_HOT         updates favour the first N pods by name so they are visible (default 30)
//   K9W_MOCK_DROP_MS     if set, drop every socket at this interval (reconnect testing)
//   K9W_MOCK_STATIC      if set, serve this directory (built dist) with the production CSP
//   K9W_MOCK_AUTH        "dev" (default, no login) or "local" (login + TOTP)
//   K9W_MOCK_EXEC        "1" enables features.exec (default off, like the real server)
//   K9W_MOCK_LOG_RATE    log lines per second for ordinary pods (default 3)
//   K9W_MOCK_FAST_RATE   log lines per second for pod default/firehose-0 (default 5000)
//   K9W_MOCK_REQUIRE_2FA "0" lets carol in without TOTP (default "1": carol must enroll)
//   K9W_MOCK_STEPUP_S    step-up validity in seconds (default 900)
//   K9W_MOCK_LOCK_S      first lockout after 5 failed logins, doubling (default 30)
//   K9W_MOCK_CHECK_MS    how often open sockets re-check their session (default 2000)
//
// Fake fixtures (local mode). These are test values, not secrets:
//   alice / fake-password-alice   TOTP enrolled, secret MOCKTOTPSECRETAA, recovery codes fake-recovery-01..10
//   bob   / fake-password-bob     must enroll TOTP on first login
//   carol / fake-password-carol   no TOTP; enrolls if K9W_MOCK_REQUIRE_2FA=1
//
// Test hook (mock only): POST /__mock/expire ends every session (session expiry tests).

import { createHmac, randomBytes, randomUUID, timingSafeEqual } from "node:crypto";
import { createReadStream, statSync } from "node:fs";
import http from "node:http";
import { extname, join, resolve, sep } from "node:path";
import { WebSocketServer } from "ws";

const env = process.env;
const PORT = Number(env.K9W_MOCK_PORT ?? 18080);
const ORIGIN = env.K9W_MOCK_ORIGIN ?? "http://localhost:5173";
const PODS = Number(env.K9W_MOCK_PODS ?? 1000);
const TICK_MS = Number(env.K9W_MOCK_TICK_MS ?? 200);
const OPS = new Set((env.K9W_MOCK_DIFF ?? "add,upd,del").split(",").map((s) => s.trim()));
const HOT = Number(env.K9W_MOCK_HOT ?? 30);
const DROP_MS = Number(env.K9W_MOCK_DROP_MS ?? 0);
const STATIC = env.K9W_MOCK_STATIC ? resolve(env.K9W_MOCK_STATIC) : null;
const AUTH = env.K9W_MOCK_AUTH === "local" ? "local" : "dev";
const EXEC = env.K9W_MOCK_EXEC === "1";
const LOG_RATE = Number(env.K9W_MOCK_LOG_RATE ?? 3);
const FAST_RATE = Number(env.K9W_MOCK_FAST_RATE ?? 5000);
const REQUIRE_2FA = env.K9W_MOCK_REQUIRE_2FA !== "0";
const STEPUP_S = Number(env.K9W_MOCK_STEPUP_S ?? 900);
const LOCK_S = Number(env.K9W_MOCK_LOCK_S ?? 30);
const CHECK_MS = Number(env.K9W_MOCK_CHECK_MS ?? 2000);
const PAGE = 500;
const MAX_SUBS = 8;
const MAX_EXEC = 2;
// Appendix C: K9W_MOCK_METRICS=0 answers stats and usage cells as unavailable.
const METRICS = env.K9W_MOCK_METRICS !== "0";
const STATS_MS = Number(env.K9W_MOCK_STATS_MS ?? 15_000);
const TRAFFIC = env.K9W_MOCK_TRAFFIC !== "0";
const TRAFFIC_MODE = env.K9W_MOCK_TRAFFIC_MODE ?? "normal";
const FEATURES = { readOnly: env.K9W_MOCK_WRITES === "1" ? false : true, exec: EXEC, secretReveal: false, portForward: false, trafficmap: TRAFFIC };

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
const now = () => Date.now();
const iso = (ms) => new Date(ms).toISOString().replace(/\.\d+Z$/, "Z");

function age(ms) {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 120) return `${s}s`;
  if (s < 7200) return `${Math.floor(s / 60)}m`;
  if (s < 172800) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

// ---------------------------------------------------------------- pods (live)

const DEPLOY_APPS = ["api", "web", "worker", "auth", "billing", "search", "notifier", "gateway"];
const APPS = [...DEPLOY_APPS, "cache", "queue", "metrics", "ingest"];
const IMAGES = {
  api: "registry.example/shop/api:2.14.1",
  web: "nginx:1.27",
  worker: "registry.example/shop/worker:2.14.1",
  auth: "registry.example/shop/auth:1.9.0",
  billing: "registry.example/shop/billing:3.2.0",
  search: "opensearchproject/opensearch:2.17.0",
  notifier: "registry.example/shop/notifier:0.8.3",
  gateway: "envoyproxy/envoy:v1.32.1",
  cache: "redis:7.4",
  queue: "rabbitmq:4.0",
  metrics: "prom/node-exporter:v1.8.2",
  ingest: "registry.example/shop/ingest:1.0.0",
  firehose: "busybox:1.37",
  multi: "registry.example/shop/multi:1.0.0",
};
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
const NS_CREATED = Object.fromEntries(Object.keys(NAMESPACES).map((n, i) => [n, now() - (90 - i) * 86400_000]));
const FORBIDDEN_NS = "restricted"; // not listed; subscribing returns err 403
const NODES = Array.from({ length: 12 }, (_, i) => `node-${i}`);

const POD_COLS = [
  { name: "Name", type: "string", priority: 0 },
  { name: "Ready", type: "string", priority: 0 },
  { name: "Status", type: "string", priority: 0 },
  { name: "Restarts", type: "string", priority: 0 },
  { name: "CPU", type: "integer", priority: 0 },
  { name: "%CPU/R", type: "integer", priority: 0 },
  { name: "%CPU/L", type: "integer", priority: 0 },
  { name: "MEM", type: "integer", priority: 0 },
  { name: "%MEM/R", type: "integer", priority: 0 },
  { name: "%MEM/L", type: "integer", priority: 0 },
  { name: "IP", type: "string", priority: 0 },
  { name: "Node", type: "string", priority: 0 },
  { name: "Age", type: "string", priority: 0 },
  { name: "Nominated Node", type: "string", priority: 1 },
  { name: "Readiness Gates", type: "string", priority: 1 },
];

/** ns -> Map<uid, pod record> */
const pods = new Map();

function newPod(ns, created = now() - Math.floor(rand() * 30 * 86400_000), app = pick(APPS), name) {
  const status = randomStatus();
  const two = rand() < 0.3;
  const containers = two ? [app, "istio-proxy"] : [app];
  const init = rand() < 0.15 ? ["init-config"] : [];
  const restarts = status === "CrashLoopBackOff" ? 1 + Math.floor(rand() * 40) : rand() < 0.1 ? 1 : 0;
  return {
    uid: randomUUID(),
    ns,
    app,
    name: name ?? `${app}-${hex(10)}-${hex(5)}`,
    containers,
    init,
    status,
    restarts,
    created,
    cpu: Math.floor(rand() * 400),
    mem: 16 + Math.floor(rand() * 900),
    req: rand() < 0.8,
    lim: rand() < 0.5,
    ip: `10.${Math.floor(rand() * 255)}.${Math.floor(rand() * 255)}.${Math.floor(rand() * 255)}`,
    node: pick(NODES),
  };
}

/** CPU (m), %CPU/R, %CPU/L, MEM (MiB), %MEM/R, %MEM/L; "n/a" without metrics or a request/limit. */
function podUsage(p) {
  if (!METRICS || p.status !== "Running") return ["n/a", "n/a", "n/a", "n/a", "n/a", "n/a"];
  const na = (ok, v) => (ok ? v : "n/a");
  return [p.cpu, na(p.req, Math.round((p.cpu / 250) * 100)), na(p.lim, Math.round((p.cpu / 1000) * 100)), p.mem, na(p.req, Math.round((p.mem / 512) * 100)), na(p.lim, Math.round((p.mem / 1024) * 100))];
}

function podRow(p) {
  const ready = p.status === "Running" ? p.containers.length : 0;
  const restarts = p.restarts > 0 ? `${p.restarts} (${age(Math.min(now() - p.created, 3600_000 * 3))} ago)` : "0";
  return {
    uid: p.uid,
    ns: p.ns,
    name: p.name,
    cells: [p.name, `${ready}/${p.containers.length}`, p.status, restarts, ...podUsage(p), p.ip, p.node, age(now() - p.created), "<none>", "<none>"],
  };
}

function containerState(p, i) {
  const started = iso(p.created + 5000 + i * 1000);
  switch (p.status) {
    case "Running":
    case "Terminating":
      return { running: { startedAt: started } };
    case "Completed":
      return { terminated: { reason: "Completed", exitCode: 0, startedAt: started, finishedAt: iso(p.created + 60_000) } };
    case "Error":
      return { terminated: { reason: "Error", exitCode: 1, startedAt: started, finishedAt: iso(p.created + 60_000) } };
    case "CrashLoopBackOff":
      return i === 0 ? { waiting: { reason: "CrashLoopBackOff", message: "back-off 5m0s restarting failed container" } } : { running: { startedAt: started } };
    default:
      return { waiting: { reason: p.status === "Pending" ? "ContainerCreating" : p.status } };
  }
}

function podJson(p) {
  const img = (c) => (c === "istio-proxy" ? "docker.io/istio/proxyv2:1.24.0" : c === "init-config" ? "busybox:1.37" : (IMAGES[c] ?? IMAGES[p.app] ?? "busybox:1.37"));
  const phase = { Running: "Running", Completed: "Succeeded", Error: "Failed", Terminating: "Running" }[p.status] ?? "Pending";
  return {
    apiVersion: "v1",
    kind: "Pod",
    metadata: {
      name: p.name,
      namespace: p.ns,
      uid: p.uid,
      creationTimestamp: iso(p.created),
      labels: { app: p.app, "pod-template-hash": "7d9c8b6f4" },
      ownerReferences: [{ apiVersion: "apps/v1", kind: "ReplicaSet", name: `${p.app}-7d9c8b6f4`, controller: true }],
    },
    spec: {
      nodeName: p.node,
      ...(p.init.length ? { initContainers: p.init.map((c) => ({ name: c, image: img(c), command: ["sh", "-c", "cp /cfg/* /etc/app/"] })) } : {}),
      containers: p.containers.map((c, i) => ({
        name: c,
        image: img(c),
        ...(i === 0 ? { ports: [{ name: "http", containerPort: 8080, protocol: "TCP" }] } : {}),
        ...(i === 0 ? { readinessProbe: { httpGet: { path: "/healthz", port: 8080 } } } : {}),
        resources: { requests: { cpu: "50m", memory: "64Mi" } },
      })),
      restartPolicy: "Always",
    },
    status: {
      phase,
      podIP: p.ip,
      startTime: iso(p.created),
      ...(p.init.length
        ? { initContainerStatuses: p.init.map((c) => ({ name: c, ready: false, restartCount: 0, image: img(c), state: { terminated: { reason: "Completed", exitCode: 0, startedAt: iso(p.created), finishedAt: iso(p.created + 3000) } } })) }
        : {}),
      containerStatuses: p.containers.map((c, i) => ({
        name: c,
        image: img(c),
        ready: p.status === "Running",
        restartCount: i === 0 ? p.restarts : 0,
        started: p.status === "Running",
        state: containerState(p, i),
      })),
    },
  };
}

for (const [ns, n] of Object.entries(NAMESPACES)) {
  const m = new Map();
  for (let i = 0; i < n; i++) {
    const p = newPod(ns);
    m.set(p.uid, p);
  }
  pods.set(ns, m);
}
// Fixed pods for tests: a fast log stream, and a pod with an init container and two containers.
{
  const fh = newPod("default", now() - 3 * 3600_000, "firehose", "firehose-0");
  Object.assign(fh, { status: "Running", containers: ["firehose"], init: [], restarts: 0 });
  const mu = newPod("default", now() - 7200_000, "multi", "multi-0");
  Object.assign(mu, { status: "Running", containers: ["app", "sidecar"], init: ["migrate"], restarts: 2 });
  pods.get("default").set(fh.uid, fh).set(mu.uid, mu);
}

const sortedPods = (ns) => [...(pods.get(ns)?.values() ?? [])].sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
const allPods = () => Object.keys(NAMESPACES).flatMap(sortedPods);
const findPod = (ns, name) => [...(pods.get(ns)?.values() ?? [])].find((p) => p.name === name);

// ---------------------------------------------------------------- static objects

/** "group/resource" -> object[] (full JSON). */
const store = new Map();
function put(gr, json, created = now() - Math.floor(rand() * 60 * 86400_000)) {
  json.metadata.uid = randomUUID();
  json.metadata.creationTimestamp = iso(created);
  if (!store.has(gr)) store.set(gr, []);
  store.get(gr).push(json);
  return json;
}
const meta = (name, namespace, labels) => ({ name, ...(namespace ? { namespace } : {}), ...(labels ? { labels } : {}) });
const podsOf = (ns, app) => [...(pods.get(ns)?.values() ?? [])].filter((p) => p.app === app);
const readyOf = (ns, app) => podsOf(ns, app).filter((p) => p.status === "Running").length;

for (const ns of Object.keys(NAMESPACES)) {
  const present = new Set([...(pods.get(ns)?.values() ?? [])].map((p) => p.app));
  for (const app of present) {
    if (!APPS.includes(app)) continue;
    const sel = { matchLabels: { app } };
    const tmpl = { metadata: { labels: { app } }, spec: { containers: [{ name: app, image: IMAGES[app] }] } };
    if (DEPLOY_APPS.includes(app)) {
      put("apps/deployments", { apiVersion: "apps/v1", kind: "Deployment", metadata: meta(app, ns, { app }), spec: { replicas: podsOf(ns, app).length, selector: sel, template: tmpl } });
      put("apps/replicasets", { apiVersion: "apps/v1", kind: "ReplicaSet", metadata: meta(`${app}-7d9c8b6f4`, ns, { app }), spec: { replicas: podsOf(ns, app).length, selector: sel, template: tmpl } });
      put("/services", {
        apiVersion: "v1",
        kind: "Service",
        metadata: meta(app, ns, { app }),
        spec: { type: "ClusterIP", clusterIP: `10.96.${Math.floor(rand() * 255)}.${Math.floor(rand() * 255)}`, selector: { app }, ports: [{ name: "http", port: 80, targetPort: 8080, protocol: "TCP" }] },
      });
    } else if (app === "cache" || app === "queue") {
      put("apps/statefulsets", { apiVersion: "apps/v1", kind: "StatefulSet", metadata: meta(app, ns, { app }), spec: { replicas: podsOf(ns, app).length, serviceName: app, selector: sel, template: tmpl } });
    } else if (app === "metrics") {
      put("apps/daemonsets", { apiVersion: "apps/v1", kind: "DaemonSet", metadata: meta(app, ns, { app }), spec: { selector: sel, template: tmpl } });
    } else if (app === "ingest") {
      put("batch/jobs", {
        apiVersion: "batch/v1",
        kind: "Job",
        metadata: meta("ingest", ns, { app }),
        spec: { completions: 1, selector: sel, template: tmpl },
        status: { succeeded: 1, startTime: iso(now() - 3600_000), completionTime: iso(now() - 3540_000) },
      });
    }
  }
  put("/serviceaccounts", { apiVersion: "v1", kind: "ServiceAccount", metadata: meta("default", ns) });
  put("/configmaps", { apiVersion: "v1", kind: "ConfigMap", metadata: meta("kube-root-ca.crt", ns), data: { "ca.crt": "-----BEGIN CERTIFICATE-----\nMOCK\n-----END CERTIFICATE-----\n" } });
}
put("/configmaps", { apiVersion: "v1", kind: "ConfigMap", metadata: meta("app-config", "default", { app: "web" }), data: { "LOG_LEVEL": "info", "FEATURE_X": "true", "settings.yaml": "retries: 3\ntimeout: 5s\n" } });
put("/secrets", {
  apiVersion: "v1",
  kind: "Secret",
  type: "Opaque",
  metadata: { ...meta("db-credentials", "default", { app: "api" }), annotations: { "kubectl.kubernetes.io/last-applied-configuration": '{"data":{"password":"ZmFrZQ=="}}' } },
  data: { username: "ZmFrZS11c2Vy", password: "ZmFrZS1wYXNzd29yZA==" },
});
put("/secrets", { apiVersion: "v1", kind: "Secret", type: "kubernetes.io/tls", metadata: meta("web-tls", "default"), data: { "tls.crt": "TU9DSw==", "tls.key": "TU9DSw==" } });
put("/services", { apiVersion: "v1", kind: "Service", metadata: meta("external-db", "default"), spec: { type: "ExternalName", externalName: "db.example.internal", ports: [{ port: 5432, protocol: "TCP" }] } });
put("batch/cronjobs", { apiVersion: "batch/v1", kind: "CronJob", metadata: meta("nightly-report", "default"), spec: { schedule: "0 2 * * *", suspend: false, jobTemplate: {} }, status: { lastScheduleTime: iso(now() - 8 * 3600_000) } });
put("/persistentvolumeclaims", { apiVersion: "v1", kind: "PersistentVolumeClaim", metadata: meta("data-cache-0", "default"), spec: { accessModes: ["ReadWriteOnce"], storageClassName: "standard", volumeName: "pvc-7f3a" }, status: { phase: "Bound", capacity: { storage: "10Gi" } } });
put("/persistentvolumeclaims", { apiVersion: "v1", kind: "PersistentVolumeClaim", metadata: meta("scratch", "default"), spec: { accessModes: ["ReadWriteOnce"], storageClassName: "fast" }, status: { phase: "Pending" } });
put("/persistentvolumes", { apiVersion: "v1", kind: "PersistentVolume", metadata: meta("pvc-7f3a"), spec: { capacity: { storage: "10Gi" }, accessModes: ["ReadWriteOnce"], persistentVolumeReclaimPolicy: "Delete", storageClassName: "standard", claimRef: { namespace: "default", name: "data-cache-0" } }, status: { phase: "Bound" } });
put("/persistentvolumes", { apiVersion: "v1", kind: "PersistentVolume", metadata: meta("pv-old"), spec: { capacity: { storage: "5Gi" }, accessModes: ["ReadWriteOnce"], persistentVolumeReclaimPolicy: "Retain", storageClassName: "standard" }, status: { phase: "Released" } });
put("networking.k8s.io/ingresses", { apiVersion: "networking.k8s.io/v1", kind: "Ingress", metadata: meta("shop", "default"), spec: { ingressClassName: "nginx", rules: [{ host: "shop.example.test" }] }, status: { loadBalancer: { ingress: [{ ip: "192.0.2.10" }] } } });
for (const [i, n] of NODES.entries()) {
  const notReady = i === 11;
  put(
    "/nodes",
    {
      apiVersion: "v1",
      kind: "Node",
      metadata: meta(n, "", { "kubernetes.io/hostname": n, ...(i < 3 ? { "node-role.kubernetes.io/control-plane": "" } : {}) }),
      spec: i === 10 ? { unschedulable: true } : {},
      status: {
        conditions: [{ type: "Ready", status: notReady ? "False" : "True", reason: notReady ? "KubeletNotReady" : "KubeletReady" }],
        addresses: [{ type: "InternalIP", address: `172.18.0.${i + 2}` }],
        nodeInfo: { kubeletVersion: "v1.34.0", osImage: "Debian GNU/Linux 12 (bookworm)", kernelVersion: "6.6.87", containerRuntimeVersion: "containerd://2.0.0" },
      },
    },
    now() - (120 - i) * 86400_000,
  );
}
const EVENTS = [
  ["Normal", "Scheduled", "Pod", "web", "Successfully assigned default/web to node-3"],
  ["Normal", "Pulled", "Pod", "web", 'Container image "nginx:1.27" already present on machine'],
  ["Warning", "BackOff", "Pod", "api", "Back-off restarting failed container api"],
  ["Warning", "FailedScheduling", "Pod", "scratch", "0/12 nodes are available: 1 node(s) were unschedulable"],
  ["Normal", "ScalingReplicaSet", "Deployment", "web", "Scaled up replica set web-7d9c8b6f4 to 3"],
];
for (const [i, [type, reason, kind, name, message]] of EVENTS.entries()) {
  const e = { type, reason, involvedObject: { kind, name, namespace: "default" }, message, count: 1 + i, lastTimestamp: iso(now() - (i + 1) * 90_000) };
  put("/events", { apiVersion: "v1", kind: "Event", metadata: meta(`${name}.${hex(8)}`, "default"), ...e });
  put("events.k8s.io/events", { apiVersion: "events.k8s.io/v1", kind: "Event", metadata: meta(`${name}.${hex(8)}`, "default"), type, reason, regarding: e.involvedObject, note: message, deprecatedLastTimestamp: e.lastTimestamp });
}
put("apiextensions.k8s.io/customresourcedefinitions", {
  apiVersion: "apiextensions.k8s.io/v1",
  kind: "CustomResourceDefinition",
  metadata: meta("certificates.cert-manager.io"),
  spec: { group: "cert-manager.io", names: { plural: "certificates", kind: "Certificate", shortNames: ["cert", "certs"] }, scope: "Namespaced" },
});
put("apiextensions.k8s.io/customresourcedefinitions", {
  apiVersion: "apiextensions.k8s.io/v1",
  kind: "CustomResourceDefinition",
  metadata: meta("clusterissuers.cert-manager.io"),
  spec: { group: "cert-manager.io", names: { plural: "clusterissuers", kind: "ClusterIssuer", shortNames: ["ciss"] }, scope: "Cluster" },
});
for (const [n, ready] of [
  ["shop-tls", "True"],
  ["api-tls", "True"],
  ["legacy-tls", "False"],
]) {
  put("cert-manager.io/certificates", { apiVersion: "cert-manager.io/v1", kind: "Certificate", metadata: meta(n, "default"), spec: { secretName: n, dnsNames: [`${n}.example.test`] }, status: { conditions: [{ type: "Ready", status: ready }] } });
}
put("cert-manager.io/clusterissuers", { apiVersion: "cert-manager.io/v1", kind: "ClusterIssuer", metadata: meta("letsencrypt-staging"), spec: { acme: { server: "https://acme-staging.example.test/directory" } }, status: { conditions: [{ type: "Ready", status: "True" }] } });

// ---------------------------------------------------------------- resource table

const c = (name, priority = 0) => ({ name, type: "string", priority });
const n = (name, priority = 0) => ({ name, type: "integer", priority });
const ageOf = (o) => age(now() - Date.parse(o.metadata.creationTimestamp));
const cond = (o, t) => o.status?.conditions?.find((x) => x.type === t)?.status ?? "Unknown";

const RESOURCES = [
  { group: "", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true, cols: POD_COLS },
  { group: "", resource: "namespaces", kind: "Namespace", shortNames: ["ns"], namespaced: false, cols: [c("Name"), c("Status"), c("Age")] },
  {
    group: "",
    resource: "nodes",
    kind: "Node",
    shortNames: ["no"],
    namespaced: false,
    cols: [c("Name"), c("Status"), c("Role"), c("Taints"), c("Version"), n("Pods"), n("CPU"), n("CPU/A"), n("%CPU"), n("MEM"), n("MEM/A"), n("%MEM"), n("GPU/A"), n("GPU/C"), c("Age"), c("Internal-IP", 1), c("OS-Image", 1), c("Kernel-Version", 1), c("Container-Runtime", 1)],
    cells: (o) => {
      const ready = cond(o, "Ready") === "True" ? "Ready" : "NotReady";
      const roles = Object.keys(o.metadata.labels).filter((l) => l.startsWith("node-role.kubernetes.io/")).map((l) => l.split("/")[1]);
      const i = o.status.nodeInfo;
      const k = Number(o.metadata.name.replace(/\D/g, "")) || 0;
      const cpuA = 3800 + (k % 3) * 4000;
      const memA = 15000 + (k % 3) * 16000;
      const cpu = METRICS ? 200 + ((k * 397 + Math.floor(now() / 15000) * 13) % 2400) : "n/a";
      const mem = METRICS ? 2000 + ((k * 1931) % 9000) : "n/a";
      const pct = (u, a) => (typeof u === "number" ? Math.round((u / a) * 100) : "n/a");
      const gpu = k % 4 === 3 ? 2 : "n/a";
      const taints = (o.spec.taints ?? []).length;
      return [o.metadata.name, o.spec.unschedulable ? `${ready},SchedulingDisabled` : ready, roles.join(",") || "<none>", String(taints), i.kubeletVersion, allPods().filter((p) => p.node === o.metadata.name).length, cpu, cpuA, pct(cpu, cpuA), mem, memA, pct(mem, memA), gpu, gpu, ageOf(o), o.status.addresses[0].address, i.osImage, i.kernelVersion, i.containerRuntimeVersion];
    },
  },
  { group: "", resource: "services", kind: "Service", shortNames: ["svc"], namespaced: true, cols: [c("Name"), c("Type"), c("Cluster-IP"), c("External-IP"), c("Port(s)"), c("Age"), c("Selector", 1)],
    cells: (o) => [o.metadata.name, o.spec.type, o.spec.clusterIP ?? "<none>", o.spec.externalName ?? "<none>", (o.spec.ports ?? []).map((p) => `${p.port}/${p.protocol}`).join(","), ageOf(o), o.spec.selector ? Object.entries(o.spec.selector).map(([k, v]) => `${k}=${v}`).join(",") : "<none>"] },
  { group: "", resource: "configmaps", kind: "ConfigMap", shortNames: ["cm"], namespaced: true, cols: [c("Name"), c("Data"), c("Age")], cells: (o) => [o.metadata.name, Object.keys(o.data ?? {}).length, ageOf(o)] },
  { group: "", resource: "secrets", kind: "Secret", shortNames: [], namespaced: true, cols: [c("Name"), c("Type"), c("Data"), c("Age")], cells: (o) => [o.metadata.name, o.type, Object.keys(o.data ?? {}).length, ageOf(o)] },
  { group: "", resource: "serviceaccounts", kind: "ServiceAccount", shortNames: ["sa"], namespaced: true, cols: [c("Name"), c("Secrets"), c("Age")], cells: (o) => [o.metadata.name, 0, ageOf(o)] },
  { group: "", resource: "persistentvolumeclaims", kind: "PersistentVolumeClaim", shortNames: ["pvc"], namespaced: true, cols: [c("Name"), c("Status"), c("Volume"), c("Capacity"), c("Access Modes"), c("StorageClass"), c("Age")],
    cells: (o) => [o.metadata.name, o.status.phase, o.spec.volumeName ?? "", o.status.capacity?.storage ?? "", o.status.phase === "Bound" ? "RWO" : "", o.spec.storageClassName, ageOf(o)] },
  { group: "", resource: "persistentvolumes", kind: "PersistentVolume", shortNames: ["pv"], namespaced: false, cols: [c("Name"), c("Capacity"), c("Access Modes"), c("Reclaim Policy"), c("Status"), c("Claim"), c("StorageClass"), c("Age")],
    cells: (o) => [o.metadata.name, o.spec.capacity.storage, "RWO", o.spec.persistentVolumeReclaimPolicy, o.status.phase, o.spec.claimRef ? `${o.spec.claimRef.namespace}/${o.spec.claimRef.name}` : "", o.spec.storageClassName, ageOf(o)] },
  { group: "", resource: "events", kind: "Event", shortNames: ["ev"], namespaced: true, cols: [c("Last Seen"), c("Type"), c("Reason"), c("Object"), c("Message")],
    cells: (o) => [age(now() - Date.parse(o.lastTimestamp)), o.type, o.reason, `${o.involvedObject.kind.toLowerCase()}/${o.involvedObject.name}`, o.message] },
  { group: "apps", resource: "deployments", kind: "Deployment", shortNames: ["deploy"], namespaced: true, cols: [c("Name"), c("Ready"), c("Up-to-date"), c("Available"), c("Age"), c("Containers", 1), c("Images", 1), c("Selector", 1)],
    cells: (o) => { const ns = o.metadata.namespace; const app = o.spec.selector.matchLabels.app; const n = podsOf(ns, app).length; const r = readyOf(ns, app); return [o.metadata.name, `${r}/${n}`, n, r, ageOf(o), app, IMAGES[app], `app=${app}`]; } },
  { group: "apps", resource: "replicasets", kind: "ReplicaSet", shortNames: ["rs"], namespaced: true, cols: [c("Name"), c("Desired"), c("Current"), c("Ready"), c("Age")],
    cells: (o) => { const ns = o.metadata.namespace; const app = o.spec.selector.matchLabels.app; const n = podsOf(ns, app).length; return [o.metadata.name, n, n, readyOf(ns, app), ageOf(o)]; } },
  { group: "apps", resource: "statefulsets", kind: "StatefulSet", shortNames: ["sts"], namespaced: true, cols: [c("Name"), c("Ready"), c("Age")],
    cells: (o) => { const ns = o.metadata.namespace; const app = o.spec.selector.matchLabels.app; return [o.metadata.name, `${readyOf(ns, app)}/${podsOf(ns, app).length}`, ageOf(o)]; } },
  { group: "apps", resource: "daemonsets", kind: "DaemonSet", shortNames: ["ds"], namespaced: true, cols: [c("Name"), c("Desired"), c("Current"), c("Ready"), c("Up-to-date"), c("Available"), c("Node Selector"), c("Age")],
    cells: (o) => { const ns = o.metadata.namespace; const app = o.spec.selector.matchLabels.app; const n = podsOf(ns, app).length; const r = readyOf(ns, app); return [o.metadata.name, n, n, r, n, r, "<none>", ageOf(o)]; } },
  { group: "batch", resource: "jobs", kind: "Job", shortNames: [], namespaced: true, cols: [c("Name"), c("Status"), c("Completions"), c("Duration"), c("Age")], cells: (o) => [o.metadata.name, "Complete", "1/1", "60s", ageOf(o)] },
  { group: "batch", resource: "cronjobs", kind: "CronJob", shortNames: ["cj"], namespaced: true, cols: [c("Name"), c("Schedule"), c("Timezone"), c("Suspend"), c("Active"), c("Last Schedule"), c("Age")],
    cells: (o) => [o.metadata.name, o.spec.schedule, "<none>", String(o.spec.suspend), 0, age(now() - Date.parse(o.status.lastScheduleTime)), ageOf(o)] },
  { group: "networking.k8s.io", resource: "ingresses", kind: "Ingress", shortNames: ["ing"], namespaced: true, cols: [c("Name"), c("Class"), c("Hosts"), c("Address"), c("Ports"), c("Age")],
    cells: (o) => [o.metadata.name, o.spec.ingressClassName, o.spec.rules.map((r) => r.host).join(","), o.status.loadBalancer.ingress[0].ip, "80", ageOf(o)] },
  { group: "events.k8s.io", resource: "events", kind: "Event", shortNames: ["ev"], namespaced: true, cols: [c("Last Seen"), c("Type"), c("Reason"), c("Object"), c("Message")],
    cells: (o) => [age(now() - Date.parse(o.deprecatedLastTimestamp)), o.type, o.reason, `${o.regarding.kind.toLowerCase()}/${o.regarding.name}`, o.note] },
  { group: "apiextensions.k8s.io", resource: "customresourcedefinitions", kind: "CustomResourceDefinition", shortNames: ["crd", "crds"], namespaced: false, cols: [c("Name"), c("Created At")], cells: (o) => [o.metadata.name, o.metadata.creationTimestamp] },
  { group: "cert-manager.io", resource: "certificates", kind: "Certificate", shortNames: ["cert", "certs"], namespaced: true, cols: [c("Name"), c("Ready"), c("Secret"), c("Age")], cells: (o) => [o.metadata.name, cond(o, "Ready"), o.spec.secretName, ageOf(o)] },
  { group: "cert-manager.io", resource: "clusterissuers", kind: "ClusterIssuer", shortNames: ["ciss"], namespaced: false, cols: [c("Name"), c("Ready"), c("Age")], cells: (o) => [o.metadata.name, cond(o, "Ready"), ageOf(o)] },
].map((r) => ({ version: "v1", verbs: ["get", "list", "watch"], ...r }));

const gvrOf = (r) => (r.group ? `${r.group}/${r.version}/${r.resource}` : `${r.version}/${r.resource}`);
function findRes(gvr) {
  const parts = gvr.split("/");
  const [g, v, res] = parts.length === 2 ? ["", parts[0], parts[1]] : [parts[0] === "_" ? "" : parts[0], parts[1], parts[2]];
  return RESOURCES.find((r) => r.group === g && r.version === v && r.resource === res);
}

/** Every object of a resource as {uid, ns, name, json, cells}, sorted by ns/name. */
function listObjects(r) {
  if (r.group === "" && r.resource === "pods") return allPods().map((p) => ({ uid: p.uid, ns: p.ns, name: p.name, pod: p, json: null, row: () => podRow(p) }));
  if (r.group === "" && r.resource === "namespaces") {
    return Object.keys(NAMESPACES)
      .sort()
      .map((n) => {
        const json = { apiVersion: "v1", kind: "Namespace", metadata: { name: n, uid: `ns-${n}`, creationTimestamp: iso(NS_CREATED[n]), labels: { "kubernetes.io/metadata.name": n } }, status: { phase: "Active" } };
        return { uid: json.metadata.uid, ns: "", name: n, json, row: () => ({ uid: json.metadata.uid, ns: "", name: n, cells: [n, "Active", age(now() - NS_CREATED[n])] }) };
      });
  }
  const key = `${r.group}/${r.resource}`;
  return (store.get(key) ?? [])
    .map((json) => ({
      uid: json.metadata.uid,
      ns: json.metadata.namespace ?? "",
      name: json.metadata.name,
      json,
      row: () => ({ uid: json.metadata.uid, ns: json.metadata.namespace ?? "", name: json.metadata.name, cells: r.cells(json) }),
    }))
    .sort((a, b) => (a.ns + "\0" + a.name < b.ns + "\0" + b.name ? -1 : 1));
}
const jsonOf = (o) => o.json ?? podJson(o.pod);

// ---------------------------------------------------------------- selectors

function splitTerms(s) {
  const out = [];
  let depth = 0;
  let cur = "";
  for (const ch of s) {
    if (ch === "(") depth++;
    if (ch === ")") depth--;
    if (ch === "," && depth === 0) {
      out.push(cur.trim());
      cur = "";
    } else cur += ch;
  }
  if (cur.trim()) out.push(cur.trim());
  return out;
}
function parseLabelSelector(s) {
  if (!s) return () => true;
  const tests = splitTerms(s).map((t) => {
    let m;
    if ((m = /^(\S+)\s+(in|notin)\s+\((.*)\)$/.exec(t))) {
      const vals = m[3].split(",").map((x) => x.trim());
      return m[2] === "in" ? (l) => vals.includes(l[m[1]]) : (l) => !vals.includes(l[m[1]]);
    }
    if ((m = /^(\S+?)\s*!=\s*(\S*)$/.exec(t))) return (l) => l[m[1]] !== m[2];
    if ((m = /^(\S+?)\s*==?\s*(\S*)$/.exec(t))) return (l) => l[m[1]] === m[2];
    if ((m = /^!(\S+)$/.exec(t))) return (l) => !(m[1] in l);
    return (l) => t in l;
  });
  return (labels) => tests.every((f) => f(labels ?? {}));
}
function parseFieldSelector(s) {
  if (!s) return () => true;
  const tests = splitTerms(s).map((t) => {
    const m = /^([\w.]+)\s*(!=|==|=)\s*(.*)$/.exec(t);
    if (!m) return () => false;
    const get = (o) => m[1].split(".").reduce((x, k) => (x == null ? undefined : x[k]), o) ?? "";
    return m[2] === "!=" ? (o) => get(o) !== m[3] : (o) => get(o) === m[3];
  });
  return (o) => tests.every((f) => f(o));
}

// ---------------------------------------------------------------- describe / yaml

function yamlScalar(v) {
  if (v === null || v === undefined) return "null";
  if (typeof v === "number" || typeof v === "boolean") return String(v);
  const s = String(v);
  if (s === "" || /^[\s-?:,[\]{}#&*!|>'"%@`]|: |\s#|^(true|false|null|yes|no|~|\d[\d.e+-]*)$/i.test(s) || s.includes("\n")) return JSON.stringify(s);
  return s;
}
function toYaml(v, ind = "") {
  if (Array.isArray(v)) {
    if (v.length === 0) return " []";
    return v
      .map((x) => {
        if (x && typeof x === "object" && !Array.isArray(x) && Object.keys(x).length) {
          const body = toYaml(x, ind + "  ").replace(/^\n\s*/, "");
          return `\n${ind}- ${body}`;
        }
        return `\n${ind}-${toYaml(x, ind + "  ")}`;
      })
      .join("");
  }
  if (v && typeof v === "object") {
    const ks = Object.keys(v);
    if (ks.length === 0) return " {}";
    return ks
      .map((k) => {
        const x = v[k];
        if (typeof x === "string" && x.includes("\n")) return `\n${ind}${yamlScalar(k)}: |\n${x.replace(/\n$/, "").split("\n").map((l) => ind + "  " + l).join("\n")}`;
        return `\n${ind}${yamlScalar(k)}:${toYaml(x, ind + "  ")}`;
      })
      .join("");
  }
  return " " + yamlScalar(v);
}
const yamlDoc = (o) => toYaml(o).replace(/^\n/, "") + "\n";

function masked(r, json) {
  const o = structuredClone(json);
  delete o.metadata.managedFields;
  if (r.group === "" && r.resource === "secrets") {
    for (const f of ["data", "stringData"]) if (o[f]) for (const k of Object.keys(o[f])) o[f][k] = "********";
    if (o.metadata.annotations) {
      delete o.metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"];
      if (Object.keys(o.metadata.annotations).length === 0) delete o.metadata.annotations;
    }
    return { obj: o, masked: true };
  }
  return { obj: o, masked: false };
}

function describe(r, o) {
  const pad = (k) => (k + ":").padEnd(16);
  const L = [];
  const md = o.metadata;
  L.push(`${pad("Name")}${md.name}`);
  if (md.namespace) L.push(`${pad("Namespace")}${md.namespace}`);
  const kv = (m) => (m && Object.keys(m).length ? Object.entries(m).map(([k, v]) => `${k}=${v}`) : ["<none>"]);
  kv(md.labels).forEach((l, i) => L.push(`${i ? " ".repeat(16) : pad("Labels")}${l}`));
  kv(md.annotations).forEach((l, i) => L.push(`${i ? " ".repeat(16) : pad("Annotations")}${l}`));
  L.push(`${pad("Created")}${md.creationTimestamp}`);
  if (r.resource === "pods") {
    L.push(`${pad("Node")}${o.spec.nodeName}`);
    L.push(`${pad("Status")}${o.status.phase}`);
    L.push(`${pad("IP")}${o.status.podIP}`);
    const block = (title, specs, sts) => {
      if (!specs?.length) return;
      L.push(`${title}:`);
      for (const s of specs) {
        const st = sts?.find((x) => x.name === s.name) ?? {};
        const state = Object.keys(st.state ?? { waiting: 1 })[0];
        L.push(`  ${s.name}:`);
        L.push(`    Image:          ${s.image}`);
        L.push(`    State:          ${state[0].toUpperCase() + state.slice(1)}${st.state?.[state]?.reason ? ` (${st.state[state].reason})` : ""}`);
        L.push(`    Ready:          ${!!st.ready}`);
        L.push(`    Restart Count:  ${st.restartCount ?? 0}`);
      }
    };
    block("Init Containers", o.spec.initContainers, o.status.initContainerStatuses);
    block("Containers", o.spec.containers, o.status.containerStatuses);
  } else if (r.resource === "secrets") {
    L.push(`${pad("Type")}${o.type}`);
    L.push("", "Data", "====");
    for (const k of Object.keys(o.data ?? {})) L.push(`${k}:  ********`);
  } else {
    for (const sect of ["spec", "status", "data"]) {
      if (!o[sect]) continue;
      L.push(`${sect[0].toUpperCase() + sect.slice(1)}:`);
      for (const line of yamlDoc(o[sect]).replace(/\n$/, "").split("\n")) L.push("  " + line);
    }
  }
  const evs = (store.get("/events") ?? []).filter((e) => e.involvedObject.name === md.name && (!md.namespace || e.metadata.namespace === md.namespace));
  L.push("Events:");
  if (evs.length === 0) L.push("  <none>");
  else {
    L.push("  Type     Reason             Age   Message");
    L.push("  ----     ------             ----  -------");
    for (const e of evs) L.push(`  ${e.type.padEnd(8)} ${e.reason.padEnd(18)} ${age(now() - Date.parse(e.lastTimestamp)).padEnd(5)} ${e.message}`);
  }
  return L.join("\n") + "\n";
}

// ---------------------------------------------------------------- auth (local mode)

const B32 = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
function b32decode(s) {
  let bits = 0;
  let val = 0;
  const out = [];
  for (const ch of s.replace(/=+$/, "").toUpperCase()) {
    val = (val << 5) | B32.indexOf(ch);
    bits += 5;
    if (bits >= 8) {
      out.push((val >>> (bits - 8)) & 255);
      bits -= 8;
    }
  }
  return Buffer.from(out);
}
function b32random(n = 20) {
  const b = randomBytes(n);
  let bits = 0;
  let val = 0;
  let out = "";
  for (const x of b) {
    val = (val << 8) | x;
    bits += 8;
    while (bits >= 5) {
      out += B32[(val >>> (bits - 5)) & 31];
      bits -= 5;
    }
  }
  return out;
}
function totp(secret, counter) {
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(counter));
  const h = createHmac("sha1", b32decode(secret)).update(msg).digest();
  const o = h[h.length - 1] & 15;
  return String(((h.readUInt32BE(o) & 0x7fffffff) % 1_000_000)).padStart(6, "0");
}
/** Accepts ±1 step and rejects reuse of an accepted step. */
function checkTotp(user, secret, code) {
  const t = Math.floor(now() / 30_000);
  for (const d of [0, -1, 1]) {
    if (totp(secret, t + d) === code && (user.lastStep ?? -1) < t + d) {
      user.lastStep = t + d;
      return true;
    }
  }
  return false;
}

const USERS = new Map([
  ["alice", { password: "fake-password-alice", groups: ["k9w:super-admin"], totp: "MOCKTOTPSECRETAA", recovery: Array.from({ length: 10 }, (_, i) => `fake-recovery-${String(i + 1).padStart(2, "0")}`), epoch: 0 }],
  ["bob", { password: "fake-password-bob", groups: ["k9w:viewer"], totp: null, recovery: [], epoch: 0 }],
  ["carol", { password: "fake-password-carol", groups: ["k9w:editor"], totp: null, recovery: [], epoch: 0 }],
]);

/** sid -> { user, stage: "totp"|"enroll"|"full", csrf, epoch, createdAt, lastSeen, lastStepUp, address, agent, pendingSecret, pendingChange } */
const sessions = new Map();
const failures = new Map(); // username -> { n, until }
const userPrefs = new Map(); // username -> Record<string, string>
const PREF_KEYS = new Set(["k9w.theme", "k9w.theme.auto", "k9w.text.wrap", "k9w.vim", "k9w.guide.seen", "k9w.aiDockWidth", "k9w.adminSideWidth", "k9w.overview.sizes", "k9w.ai.model", "k9w.ai.language", "k9w.timezone", "k9w.start"]);
const MOCK_STARTED_AT = new Date().toISOString();
const activityLog = []; // newest-first via unshift
const COOKIE = "__Host-k9w";
const STEPUP_ACCOUNT_MS = 5 * 60 * 1000;

function recordActivity(ev) {
  activityLog.unshift({
    time: new Date().toISOString(),
    user: ev.user ?? "",
    sourceIP: ev.sourceIP ?? "127.0.0.1",
    action: ev.action,
    resource: ev.resource ?? "auth",
    ...(ev.namespace ? { namespace: ev.namespace } : {}),
    ...(ev.name ? { name: ev.name } : {}),
    outcome: ev.outcome ?? "success",
    ...(ev.detail ? { detail: ev.detail } : {}),
  });
  if (activityLog.length > 500) activityLog.length = 500;
}

function cookieSid(req) {
  for (const part of (req.headers.cookie ?? "").split(";")) {
    const [k, ...v] = part.trim().split("=");
    if (k === COOKIE) return v.join("=");
  }
  return null;
}
function session(req) {
  const sid = cookieSid(req);
  const s = sid ? sessions.get(sid) : null;
  if (!s) return null;
  const u = USERS.get(s.user);
  if (!u || u.epoch !== s.epoch) {
    sessions.delete(sid);
    return null;
  }
  s.lastSeen = now();
  return s;
}
function newSession(res, user, stage, prevReq) {
  const old = prevReq && cookieSid(prevReq);
  if (old) sessions.delete(old); // never reuse a pre-login id
  const sid = randomBytes(24).toString("base64url");
  const ts = now();
  const s = {
    sid,
    user,
    stage,
    csrf: randomBytes(24).toString("base64url"),
    epoch: USERS.get(user).epoch,
    createdAt: ts,
    lastSeen: ts,
    lastStepUp: stage === "full" ? ts : 0,
    address: prevReq?.socket?.remoteAddress ?? "127.0.0.1",
    agent: String(prevReq?.headers?.["user-agent"] ?? "Browser").slice(0, 64),
  };
  sessions.set(sid, s);
  res.setHeader("Set-Cookie", `${COOKIE}=${sid}; Path=/; HttpOnly; Secure; SameSite=Strict`);
  return s;
}
const clearCookie = (res) => res.setHeader("Set-Cookie", `${COOKIE}=; Path=/; HttpOnly; Secure; SameSite=Strict; Max-Age=0`);
const stageCode = (s) => (!s ? "unauthenticated" : s.stage === "totp" ? "totp_required" : s.stage === "enroll" ? "enroll_required" : null);

function locked(name) {
  const f = failures.get(name);
  return f && f.until > now() ? Math.ceil((f.until - now()) / 1000) : 0;
}
function fail(name) {
  const f = failures.get(name) ?? { n: 0, until: 0 };
  f.n++;
  if (f.n >= 5) f.until = now() + Math.min(900, LOCK_S * 2 ** (f.n - 5)) * 1000;
  failures.set(name, f);
}

// ---------------------------------------------------------------- HTTP

function secHeaders(req) {
  const host = req.headers.host ?? `127.0.0.1:${PORT}`;
  return {
    "X-Content-Type-Options": "nosniff",
    "Referrer-Policy": "no-referrer",
    "Content-Security-Policy": `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self' ws://${host}; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'`,
  };
}
function json(req, res, status, body, extra = {}) {
  res.writeHead(status, { "Content-Type": "application/json", "Cache-Control": "no-store", ...secHeaders(req), ...extra });
  res.end(JSON.stringify(body));
}
const apiError = (req, res, status, code, message, extra) => json(req, res, status, { error: { code, message } }, extra);

const TYPES = { ".html": "text/html; charset=utf-8", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png", ".ico": "image/x-icon", ".json": "application/json" };

function serveStatic(req, res, pathname) {
  let file = resolve(STATIC, "." + decodeURIComponent(pathname));
  if (file !== STATIC && !file.startsWith(STATIC + sep)) return apiError(req, res, 404, "not_found", "not found");
  let st;
  try {
    st = statSync(file);
  } catch {
    st = null;
  }
  if (!st || st.isDirectory()) {
    if (extname(pathname)) return apiError(req, res, 404, "not_found", "not found");
    file = join(STATIC, "index.html"); // SPA fallback for /ns/... routes
  }
  res.writeHead(200, { "Content-Type": TYPES[extname(file)] ?? "application/octet-stream", ...secHeaders(req) });
  createReadStream(file).pipe(res);
}

function readBody(req) {
  return new Promise((ok) => {
    let n = 0;
    const chunks = [];
    req.on("data", (d) => {
      n += d.length;
      if (n > 16384) req.destroy();
      else chunks.push(d);
    });
    req.on("end", () => {
      try {
        ok(JSON.parse(Buffer.concat(chunks).toString() || "{}"));
      } catch {
        ok(null);
      }
    });
    req.on("error", () => ok(null));
  });
}

function meBody(s) {
  if (AUTH === "dev") return { username: "dev", groups: [], features: FEATURES, csrfToken: "mock-csrf-token", mode: "dev", cluster: "kind-k9w-mock", version: "v0.1.0-mock", k8sVersion: "v1.34.0" };
  const u = USERS.get(s.user);
  const until = s.lastStepUp + STEPUP_S * 1000;
  return {
    username: s.user,
    groups: u.groups,
    features: FEATURES,
    csrfToken: s.csrf,
    mode: "local",
    cluster: "in-cluster",
    version: "v0.1.0-mock",
    k8sVersion: "v1.34.0",
    ...(until > now() ? { stepUpValidUntil: new Date(until).toISOString() } : {}),
  };
}

async function handleAuth(req, res, pathname, url) {
  if (AUTH === "dev") return apiError(req, res, 404, "not_found", "no login in dev mode");
  const s = session(req);
  if (req.method === "GET") {
    if (!s || s.stage !== "full") return apiError(req, res, 401, stageCode(s), "no full session");
    const u = USERS.get(s.user);
    if (pathname === "/api/auth/webauthn/credentials") {
      return json(req, res, 200, {
        available: false,
        reason: "mock server",
        rpId: "localhost",
        max: 10,
        totp: !!u.totp,
        recoveryCodes: u.recovery.length,
        credentials: u.passkeys ?? [],
      });
    }
    if (pathname === "/api/auth/sessions") {
      const list = [...sessions.values()]
        .filter((x) => x.user === s.user && x.stage === "full" && x.epoch === u.epoch)
        .map((x) => ({
          id: x.sid,
          current: x.sid === s.sid,
          createdAt: new Date(x.createdAt ?? now()).toISOString(),
          lastSeenAt: new Date(x.lastSeen).toISOString(),
          expiresAt: new Date((x.createdAt ?? now()) + 12 * 3600 * 1000).toISOString(),
          address: x.address ?? "127.0.0.1",
          agent: x.agent ?? "Browser",
        }));
      return json(req, res, 200, { sessions: list, idleSeconds: 1800 });
    }
    if (pathname === "/api/auth/telegram") {
      return json(req, res, 200, { available: false, paired: false, totpEnabled: !!u.totp, bots: [] });
    }
    if (pathname === "/api/auth/activity") {
      for (const k of url.searchParams.keys()) {
        if (k !== "before" && k !== "limit") return apiError(req, res, 400, "bad_request", "only before and limit parameters are accepted");
      }
      const limitRaw = url.searchParams.get("limit");
      const limit = limitRaw ? Math.min(200, Math.max(1, Number(limitRaw) || 200)) : 200;
      const before = url.searchParams.get("before");
      const beforeMs = before ? Date.parse(before) : NaN;
      if (before && Number.isNaN(beforeMs)) return apiError(req, res, 400, "bad_request", "before must be an RFC 3339 time");
      const matching = activityLog
        .filter((e) => e.user === s.user || (e.resource === "users" && e.name === s.user))
        .filter((e) => !before || Date.parse(e.time) < beforeMs)
        .map((e) => (e.user !== s.user ? { ...e, sourceIP: undefined, detail: undefined } : e));
      return json(req, res, 200, {
        events: matching.slice(0, limit),
        more: matching.length > limit,
        source: "memory",
        since: MOCK_STARTED_AT,
      });
    }
    if (pathname === "/api/auth/stats") {
      for (const k of url.searchParams.keys()) {
        if (k !== "range") return apiError(req, res, 400, "bad_request", "only range parameter is accepted");
      }
      const rng = url.searchParams.get("range") || "7d";
      const specs = { "24h": [24, 3600, "hour"], "7d": [7, 86400, "day"], "30d": [30, 86400, "day"] };
      const spec = specs[rng];
      if (!spec) return apiError(req, res, 400, "bad_request", "range must be 24h, 7d or 30d");
      const [n, stepSec, step] = spec;
      const nowSec = Math.floor(now() / 1000);
      const end = nowSec - (nowSec % stepSec);
      const first = end - (n - 1) * stepSec;
      const points = Array.from({ length: n }, (_, i) => ({
        t: first + i * stepSec,
        loginsOk: 0,
        loginsFailed: 0,
        writes: 0,
        secretReveals: 0,
        execs: 0,
        portForwards: 0,
        aiQuestions: 0,
      }));
      const totals = { loginsOk: 0, loginsFailed: 0, writes: 0, secretReveals: 0, execs: 0, portForwards: 0, aiQuestions: 0, refused: 0 };
      const writeKinds = new Map();
      const writeActs = new Set(["apply", "delete", "scale", "restart", "restore", "node_cordon", "node_uncordon", "node_drain", "rollout_undo", "set_image", "set_resources", "cronjob_trigger", "cronjob_suspend", "cronjob_resume", "helm_rollback", "helm_uninstall"]);
      for (const e of activityLog) {
        if (e.user !== s.user) continue;
        const ts = Math.floor(Date.parse(e.time) / 1000);
        if (Number.isNaN(ts) || ts > nowSec) continue;
        const pt = ts - (ts % stepSec);
        if (pt < first || pt > end) continue;
        const p = points[(pt - first) / stepSec];
        if (e.action === "login") {
          if (e.outcome === "success") { p.loginsOk++; totals.loginsOk++; }
          else { p.loginsFailed++; totals.loginsFailed++; }
        } else if (["totp_verify", "webauthn_login", "recovery_code"].includes(e.action)) {
          if (e.outcome !== "success") { p.loginsFailed++; totals.loginsFailed++; }
        } else if (e.outcome === "denied") {
          totals.refused++;
        } else if (writeActs.has(e.action)) {
          p.writes++; totals.writes++;
          writeKinds.set(e.action, (writeKinds.get(e.action) ?? 0) + 1);
        } else if (e.action === "secret_reveal") {
          p.secretReveals++; totals.secretReveals++;
        } else if (e.action === "exec_start") {
          p.execs++; totals.execs++;
        } else if (e.action === "port_forward" && !String(e.detail ?? "").startsWith("op=stop")) {
          p.portForwards++; totals.portForwards++;
        } else if (e.action === "ai_turn") {
          p.aiQuestions++; totals.aiQuestions++;
        }
      }
      const writes = [...writeKinds.entries()]
        .map(([name, count]) => ({ name, count }))
        .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name));
      return json(req, res, 200, {
        range: rng,
        step,
        from: first,
        to: end + stepSec,
        now: nowSec,
        points,
        totals,
        writes,
        source: "memory",
        since: MOCK_STARTED_AT,
      });
    }
    return apiError(req, res, 404, "not_found", "not found");
  }
  const pre = ["/api/auth/login", "/api/auth/totp", "/api/auth/totp/enroll"].includes(pathname);
  if (req.method !== "POST") return apiError(req, res, 405, "method_not_allowed", "use POST");
  if (pre && req.headers.origin !== ORIGIN) return apiError(req, res, 403, "bad_origin", "Origin does not match the external URL");
  const body = await readBody(req);
  if (!body || typeof body !== "object") return apiError(req, res, 400, "bad_request", "invalid JSON body");
  if (!pre && (!s || req.headers["x-csrf-token"] !== s.csrf)) {
    if (!s) return apiError(req, res, 401, "unauthenticated", "no session");
    return apiError(req, res, 403, "csrf", "missing or wrong X-CSRF-Token");
  }
  switch (pathname) {
    case "/api/auth/login": {
      const name = String(body.username ?? "");
      const wait = locked(name);
      if (wait) return apiError(req, res, 429, "rate_limited", "too many attempts", { "Retry-After": String(wait) });
      const u = USERS.get(name);
      const pw = Buffer.from(String(body.password ?? ""));
      const want = Buffer.from(u?.password ?? "x".repeat(pw.length || 1));
      const good = u && pw.length === want.length && timingSafeEqual(pw, want);
      if (!good) {
        fail(name);
        return apiError(req, res, 401, "invalid_credentials", "invalid username or password");
      }
      failures.delete(name);
      if (u.totp) {
        newSession(res, name, "totp", req);
        return json(req, res, 200, { next: "totp" });
      }
      if (REQUIRE_2FA) {
        newSession(res, name, "enroll", req);
        return json(req, res, 200, { next: "enroll_totp" });
      }
      newSession(res, name, "full", req);
      return json(req, res, 200, { next: "done" });
    }
    case "/api/auth/totp": {
      if (!s || s.stage !== "totp") return apiError(req, res, 401, "unauthenticated", "log in first");
      const wait = locked(s.user);
      if (wait) return apiError(req, res, 429, "rate_limited", "too many attempts", { "Retry-After": String(wait) });
      const u = USERS.get(s.user);
      let ok = false;
      if (typeof body.code === "string") ok = checkTotp(u, u.totp, body.code.replace(/\s/g, ""));
      else if (typeof body.recoveryCode === "string") {
        const i = u.recovery.indexOf(body.recoveryCode.trim());
        if (i >= 0) {
          u.recovery.splice(i, 1);
          ok = true;
        }
      }
      if (!ok) {
        fail(s.user);
        return apiError(req, res, 401, "invalid_credentials", "invalid code");
      }
      failures.delete(s.user);
      recordActivity({ user: s.user, action: typeof body.recoveryCode === "string" ? "recovery_code" : "totp_verify", outcome: "success" });
      newSession(res, s.user, "full", req);
      return json(req, res, 200, {});
    }
    case "/api/auth/totp/enroll": {
      if (!s || s.stage !== "enroll") return apiError(req, res, 401, "unauthenticated", "log in first");
      const u = USERS.get(s.user);
      if (body.code === undefined) {
        s.pendingSecret = b32random();
        const label = encodeURIComponent(`k9w:${s.user}`);
        return json(req, res, 200, { secret: s.pendingSecret, otpauthUrl: `otpauth://totp/${label}?secret=${s.pendingSecret}&issuer=k9w&algorithm=SHA1&digits=6&period=30` });
      }
      if (!s.pendingSecret) return apiError(req, res, 400, "bad_request", "start enrollment first");
      const wait = locked(s.user);
      if (wait) return apiError(req, res, 429, "rate_limited", "too many attempts", { "Retry-After": String(wait) });
      if (!checkTotp(u, s.pendingSecret, String(body.code).replace(/\s/g, ""))) {
        fail(s.user);
        return apiError(req, res, 401, "invalid_credentials", "invalid code");
      }
      u.totp = s.pendingSecret;
      u.recovery = Array.from({ length: 10 }, () => randomBytes(5).toString("hex").replace(/(.{5})/, "$1-"));
      const codes = [...u.recovery];
      newSession(res, s.user, "full", req);
      return json(req, res, 200, { recoveryCodes: codes });
    }
    case "/api/auth/stepup": {
      if (s.stage !== "full") return apiError(req, res, 401, stageCode(s), "no full session");
      const wait = locked(s.user);
      if (wait) return apiError(req, res, 429, "rate_limited", "too many attempts", { "Retry-After": String(wait) });
      const u = USERS.get(s.user);
      if (!u.totp || !checkTotp(u, u.totp, String(body.code ?? "").replace(/\s/g, ""))) {
        fail(s.user);
        return apiError(req, res, 401, "invalid_credentials", "invalid code");
      }
      failures.delete(s.user);
      s.lastStepUp = now();
      return json(req, res, 200, { stepUpValidUntil: new Date(s.lastStepUp + STEPUP_S * 1000).toISOString() });
    }
    case "/api/auth/logout":
      sessions.delete(s.sid);
      clearCookie(res);
      closeSockets((x) => x.sid === s.sid);
      return json(req, res, 200, {});
    case "/api/auth/logout-all": {
      USERS.get(s.user).epoch++;
      recordActivity({ user: s.user, action: "logout_all", outcome: "success" });
      clearCookie(res);
      closeSockets((x) => x.user === s.user);
      return json(req, res, 200, {});
    }
    case "/api/auth/sessions/revoke": {
      if (s.stage !== "full") return apiError(req, res, 401, stageCode(s), "no full session");
      const id = String(body.id ?? "");
      if (id === s.sid) return apiError(req, res, 400, "bad_request", "cannot revoke the current session");
      const target = sessions.get(id);
      if (!target || target.user !== s.user) return apiError(req, res, 404, "not_found", "session not found");
      sessions.delete(id);
      closeSockets((x) => x.sid === id);
      recordActivity({ user: s.user, action: "session_revoke", outcome: "success" });
      return json(req, res, 200, {});
    }
    case "/api/auth/totp/change/begin": {
      if (s.stage !== "full") return apiError(req, res, 401, stageCode(s), "no full session");
      if (now() - (s.lastStepUp ?? 0) > STEPUP_ACCOUNT_MS) return apiError(req, res, 401, "stepup_required", "verify with two-factor first");
      const secret = b32random();
      const pending = `mock:${randomBytes(16).toString("base64url")}`;
      s.pendingChange = { secret, pending, expiresAt: now() + 10 * 60 * 1000, failures: 0 };
      const label = encodeURIComponent(`k9w:${s.user}`);
      return json(req, res, 200, {
        secret,
        otpauthUrl: `otpauth://totp/${label}?secret=${secret}&issuer=k9w&algorithm=SHA1&digits=6&period=30`,
        pending,
      });
    }
    case "/api/auth/totp/change/finish": {
      if (s.stage !== "full") return apiError(req, res, 401, stageCode(s), "no full session");
      if (now() - (s.lastStepUp ?? 0) > STEPUP_ACCOUNT_MS) return apiError(req, res, 401, "stepup_required", "verify with two-factor first");
      const pc = s.pendingChange;
      if (!pc || pc.pending !== body.pending || now() > pc.expiresAt) return apiError(req, res, 401, "pending_expired", "setup expired");
      const u = USERS.get(s.user);
      if (!checkTotp(u, pc.secret, String(body.code ?? "").replace(/\s/g, ""))) {
        pc.failures++;
        if (pc.failures >= 5) {
          sessions.delete(s.sid);
          clearCookie(res);
          closeSockets((x) => x.sid === s.sid);
          return apiError(req, res, 401, "unauthenticated", "too many wrong codes");
        }
        return apiError(req, res, 401, "invalid_credentials", "invalid code");
      }
      const replacing = !!u.totp;
      u.totp = pc.secret;
      s.pendingChange = undefined;
      recordActivity({ user: s.user, action: "totp_enroll", outcome: "success", detail: replacing ? "step=replaced" : "step=added" });
      if (replacing) {
        u.epoch++;
        newSession(res, s.user, "full", req);
        closeSockets((x) => x.user === s.user);
      }
      return json(req, res, 200, {});
    }
    case "/api/auth/totp/remove": {
      if (s.stage !== "full") return apiError(req, res, 401, stageCode(s), "no full session");
      if (now() - (s.lastStepUp ?? 0) > STEPUP_ACCOUNT_MS) return apiError(req, res, 401, "stepup_required", "verify with two-factor first");
      const u = USERS.get(s.user);
      if (!u.totp) return apiError(req, res, 403, "totp_not_enrolled", "no authenticator app enrolled");
      const usablePasskeys = (u.passkeys ?? []).filter((p) => p.usable && !p.suspect).length;
      if (usablePasskeys === 0) return apiError(req, res, 409, "last_factor", "add a usable passkey before removing your authenticator app");
      u.totp = null;
      u.epoch++;
      recordActivity({ user: s.user, action: "totp_enroll", outcome: "success", detail: "step=removed" });
      newSession(res, s.user, "full", req);
      closeSockets((x) => x.user === s.user);
      return json(req, res, 200, {});
    }
    case "/api/auth/recovery-codes": {
      if (s.stage !== "full") return apiError(req, res, 401, stageCode(s), "no full session");
      if (now() - (s.lastStepUp ?? 0) > STEPUP_ACCOUNT_MS) return apiError(req, res, 401, "stepup_required", "verify with two-factor first");
      const u = USERS.get(s.user);
      u.recovery = Array.from({ length: 10 }, () => randomBytes(5).toString("hex").replace(/(.{5})/, "$1-"));
      recordActivity({ user: s.user, action: "recovery_codes_renew", outcome: "success" });
      return json(req, res, 200, { recoveryCodes: [...u.recovery] });
    }
  }
  return apiError(req, res, 404, "not_found", "not found");
}

function objectRoute(rest) {
  // {group}/{version}/{resource}/{ns}/{name}
  const p = rest.split("/").map(decodeURIComponent);
  if (p.length !== 5) return null;
  const [g, v, resource, ns, name] = p;
  const r = RESOURCES.find((x) => x.group === (g === "_" ? "" : g) && x.version === v && x.resource === resource);
  if (!r) return { err: [404, "not_found", `the server could not find the requested resource (${rest})`] };
  const wantNs = ns === "_" ? "" : ns;
  if (r.namespaced && !wantNs) return { err: [400, "bad_request", "namespace required"] };
  if (r.group === "" && r.resource === "pods" && wantNs === FORBIDDEN_NS) return { err: [403, "Forbidden", `pods "${name}" is forbidden: User "k9w:mock" cannot get resource "pods" in the namespace "${wantNs}"`] };
  const o = listObjects(r).find((x) => x.name === name && x.ns === (r.namespaced ? wantNs : ""));
  if (!o) return { err: [404, "NotFound", `${r.resource} "${name}" not found`] };
  return { r, json: jsonOf(o) };
}

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url ?? "/", "http://mock");
  const { pathname } = url;
  if (pathname === "/healthz" || pathname === "/readyz") return json(req, res, 200, { status: "ok" });
  if (pathname === "/__mock/expire" && req.method === "POST") {
    sessions.clear();
    return json(req, res, 200, { expired: true });
  }
  if (pathname.startsWith("/api/auth/")) return handleAuth(req, res, pathname, url);
  if (pathname.startsWith("/api/")) {
    const s = AUTH === "local" ? session(req) : null;
    if (AUTH === "local" && (!s || s.stage !== "full")) {
      if (s) s.lastSeen = now();
      return apiError(req, res, 401, pathname === "/api/me" ? stageCode(s) : "unauthenticated", "no full session");
    }
    if (pathname === "/api/me/prefs") {
      if (AUTH !== "local" || !s) return apiError(req, res, 404, "not_found", "no account preferences in dev mode");
      if (req.method === "GET") return json(req, res, 200, { prefs: userPrefs.get(s.user) ?? {}, saved: userPrefs.has(s.user) });
      if (req.method === "PUT") {
        if (req.headers["x-csrf-token"] !== s.csrf) return apiError(req, res, 403, "csrf", "missing or wrong X-CSRF-Token");
        const body = await readBody(req);
        if (!body || typeof body !== "object" || !body.prefs || typeof body.prefs !== "object") {
          return apiError(req, res, 400, "bad_request", "invalid prefs payload");
        }
        const next = {};
        for (const [k, v] of Object.entries(body.prefs)) {
          if (!PREF_KEYS.has(k) || typeof v !== "string") return apiError(req, res, 400, "bad_request", `unknown or invalid preference key: ${k}`);
          if (v !== "") next[k] = v;
        }
        userPrefs.set(s.user, next);
        return json(req, res, 200, { prefs: next });
      }
      return apiError(req, res, 405, "method_not_allowed", "use GET or PUT");
    }
    if (pathname.startsWith("/api/admin/clusters/") && pathname.endsWith("/traffic")) {
      const id = decodeURIComponent(pathname.slice("/api/admin/clusters/".length, -"/traffic".length));
      if (req.method === "GET") return json(req, res, 200, mockTrafficAdmin(id));
      if (req.method === "PUT") {
        const body = await readBody(req);
        if (!body || typeof body !== "object") return apiError(req, res, 400, "bad_request", "invalid JSON body");
        if (typeof body.enabled === "boolean") {
          mockTrafficCfg.enabled = body.enabled;
          mockTrafficCfg.enabledSource = "web";
          FEATURES.trafficmap = body.enabled;
        }
        if (body.source === "auto" || body.source === "otel" || body.source === "obi") {
          mockTrafficCfg.source = body.source;
          mockTrafficCfg.sourceSource = "web";
        }
        return json(req, res, 200, mockTrafficAdmin(id));
      }
      return apiError(req, res, 405, "method_not_allowed", "use GET or PUT");
    }
    if (req.method !== "GET") return apiError(req, res, 405, "method_not_allowed", "the mock is read-only");
    if (pathname === "/api/me") return json(req, res, 200, meBody(s));
    if (pathname === "/api/traffic" || pathname === "/api/traffic/focus" || pathname === "/api/traffic/edge" || pathname === "/api/traffic/callers") {
      return handleMockTraffic(req, res, pathname, url);
    }
    if (pathname === "/api/clusters") {
      return json(req, res, 200, {
        clusters: [{ id: "default", displayName: "in-cluster", server: "https://mock:6443", primary: true, status: "ok", role: s ? (USERS.get(s.user)?.groups.includes("k9w:super-admin") ? "admin" : "viewer") : "admin", all: true }],
      });
    }
    if (pathname === "/api/namespaces") return json(req, res, 200, { namespaces: Object.keys(NAMESPACES) });
    if (pathname === "/api/diag") {
      const sec = (counts) => ({ status: "ok", severity: "ok", counts, findings: [] });
      return json(req, res, 200, {
        at: new Date().toISOString(),
        namespace: "",
        severity: "ok",
        nodes: sec({ total: 1, notReady: 0, pressure: 0, cordoned: 0 }),
        pods: sec({ total: 0, failing: 0 }),
        events: sec({ total: 0, occurrences: 0, reasons: 0 }),
        api: sec({ checks: 0, failed: 0, metrics: 1 }),
        latency: { requests: 0, p50Ms: 0, p95Ms: 0, errorPct: 0 },
      });
    }
    if (pathname === "/api/resources")
      return json(req, res, 200, { resources: RESOURCES.map(({ group, version, resource, kind, shortNames, namespaced, verbs }) => ({ group, version, resource, kind, shortNames, namespaced, verbs })) });
    for (const prefix of ["/api/object/", "/api/describe/"]) {
      if (!pathname.startsWith(prefix)) continue;
      const o = objectRoute(pathname.slice(prefix.length));
      if (!o) return apiError(req, res, 404, "not_found", "bad object path");
      if (o.err) return apiError(req, res, ...o.err);
      const m = masked(o.r, o.json);
      if (prefix === "/api/describe/") return json(req, res, 200, { text: describe(o.r, m.obj) });
      if (url.searchParams.get("format") === "yaml") return json(req, res, 200, { yaml: yamlDoc(m.obj), masked: m.masked });
      return json(req, res, 200, { object: m.obj, masked: m.masked });
    }
    return apiError(req, res, 404, "not_found", "not found");
  }
  if (STATIC && req.method === "GET") return serveStatic(req, res, pathname);
  apiError(req, res, 404, "not_found", "not found");
});

// ---------------------------------------------------------------- traffic map mock

const mockTrafficCfg = {
  enabled: TRAFFIC,
  enabledSource: "web",
  deploymentEnabled: false,
  writable: true,
  source: "auto",
  sourceSource: "deployment",
  deploymentSource: "auto",
  helmSource: false,
  detected: { otel: true, obi: true, labels: true },
};

function mockTrafficAdmin(cluster) {
  return { cluster, ...mockTrafficCfg };
}

function mockTrafficNodes(ns) {
  const scope = ns || "default";
  return [
    { id: "UntracedCaller", kind: "UntracedCaller", traced: false },
    { id: "OtherNamespaces", kind: "OtherNamespaces", traced: true },
    { id: `Deployment/${scope}/gateway`, kind: "Deployment", namespace: scope, name: "gateway", traced: true },
    { id: `Deployment/${scope}/web`, kind: "Deployment", namespace: scope, name: "web", traced: true },
    { id: `Deployment/${scope}/api`, kind: "Deployment", namespace: scope, name: "api", traced: true },
    { id: `Deployment/${scope}/auth`, kind: "Deployment", namespace: scope, name: "auth", traced: true },
    { id: `Deployment/${scope}/billing`, kind: "Deployment", namespace: scope, name: "billing", traced: true },
    { id: `StatefulSet/${scope}/cache`, kind: "StatefulSet", namespace: scope, name: "cache", traced: false },
    { id: `StatefulSet/${scope}/queue`, kind: "StatefulSet", namespace: scope, name: "queue", traced: false },
    { id: "External", kind: "External", name: "MariaDB", traced: false },
  ];
}

function mockTrafficEdges(ns, win) {
  const scope = ns || "default";
  const scale = win === "7d" ? 0.85 : win === "24h" ? 0.92 : win === "1h" ? 1.05 : 1;
  const r = (v) => Number((v * scale).toFixed(1));
  return [
    { from: "UntracedCaller", to: `Deployment/${scope}/gateway`, kind: "request", rps: r(64.5), failedRatio: 0.0, source: "otel", directed: true },
    { from: `Deployment/${scope}/gateway`, to: `Deployment/${scope}/web`, kind: "request", rps: r(41.2), failedRatio: 0.002, source: "otel", directed: true },
    { from: `Deployment/${scope}/gateway`, to: `Deployment/${scope}/api`, kind: "request", rps: r(23.3), failedRatio: 0.0, source: "otel", directed: true },
    { from: `Deployment/${scope}/web`, to: `Deployment/${scope}/api`, kind: "request", rps: r(38.9), failedRatio: 0.004, source: "otel", directed: true },
    { from: `Deployment/${scope}/api`, to: `Deployment/${scope}/auth`, kind: "request", rps: r(29.4), failedRatio: 0.0, source: "otel", directed: true },
    { from: `Deployment/${scope}/api`, to: `Deployment/${scope}/billing`, kind: "request", rps: r(12.0), failedRatio: 0.076, source: "otel", directed: true },
    { from: `Deployment/${scope}/api`, to: `StatefulSet/${scope}/cache`, kind: "database", rps: r(51.8), failedRatio: 0.0, source: "otel", directed: true },
    { from: `Deployment/${scope}/api`, to: "External", kind: "database", rps: r(18.4), failedRatio: 0.0, source: "otel", directed: true },
    { from: "OtherNamespaces", to: `Deployment/${scope}/api`, kind: "request", rps: r(0.8), failedRatio: 0.0, source: "otel", directed: true },
    { from: `Deployment/${scope}/billing`, to: `StatefulSet/${scope}/queue`, kind: "network", bytesPerSec: Math.round(148200 * scale), source: "obi", directed: false },
  ];
}

function mockQuietNodes(ns) {
  const scope = ns || "default";
  return [
    { id: `Deployment/${scope}/worker`, kind: "Deployment", namespace: scope, name: "worker", traced: true },
    { id: `Deployment/${scope}/notifier`, kind: "Deployment", namespace: scope, name: "notifier", traced: false },
    { id: `Deployment/${scope}/search`, kind: "Deployment", namespace: scope, name: "search", traced: true },
  ];
}

function handleMockTraffic(req, res, pathname, url) {
  if (!FEATURES.trafficmap) return apiError(req, res, 403, "feature_disabled", "traffic map is disabled");
  const mode = url.searchParams.get("mockMode") ?? TRAFFIC_MODE;
  const win = url.searchParams.get("window") || "15m";
  const windows = ["15m", "1h", "24h", "7d"];

  if (pathname === "/api/traffic" || pathname === "/api/traffic/focus") {
    const ns = url.searchParams.get("namespace") || "";
    if (ns === FORBIDDEN_NS) return apiError(req, res, 403, "namespace_protected", `namespace ${ns} is protected`);
    if (mode === "no_source" || mode === "no_series" || mode === "no_labels" || mode === "unreachable") {
      return json(req, res, 200, {
        supported: false,
        code: mode,
        window: win,
        windows,
        nodes: [],
        edges: [],
        quiet: [],
      });
    }
    if (mode === "no_traffic" || ns === "empty") {
      return json(req, res, 200, {
        supported: true,
        code: "no_traffic",
        source: "otel+obi",
        window: win,
        windows,
        asOf: iso(now()),
        nodes: [],
        edges: [],
        quiet: mockQuietNodes(ns || "default"),
      });
    }

    const allNodes = mockTrafficNodes(ns);
    const allEdges = mockTrafficEdges(ns, win);
    let nodes = allNodes;
    let edges = allEdges;
    let focus;

    if (pathname === "/api/traffic/focus") {
      const kind = url.searchParams.get("kind") || "Deployment";
      const name = url.searchParams.get("name") || "api";
      const hops = url.searchParams.get("hops") === "2" ? 2 : 1;
      const scope = ns || "default";
      focus = `${kind === "Service" ? "Deployment" : kind}/${scope}/${name}`;
      if (!allNodes.some((n) => n.id === focus)) focus = `${kind}/${scope}/${name}`;
      const keep = new Set([focus]);
      for (let h = 0; h < hops; h++) {
        const next = new Set(keep);
        for (const e of allEdges) {
          if (keep.has(e.from) || keep.has(e.to)) {
            next.add(e.from);
            next.add(e.to);
          }
        }
        for (const id of next) keep.add(id);
      }
      edges = allEdges.filter((e) => keep.has(e.from) && keep.has(e.to));
      nodes = allNodes.filter((n) => keep.has(n.id));
    }

    return json(req, res, 200, {
      supported: true,
      source: "otel+obi",
      window: win,
      windows,
      asOf: iso(mode === "stale" ? now() - 6 * 60_000 : now() - 12_000),
      ...(mode === "stale" ? { stale: true } : {}),
      ...(focus ? { focus } : {}),
      nodes,
      edges,
      quiet: focus ? [] : mockQuietNodes(ns),
    });
  }

  if (pathname === "/api/traffic/edge") {
    const from = url.searchParams.get("from") || "";
    const to = url.searchParams.get("to") || "";
    const step = win === "7d" ? 10080 : win === "24h" ? 1440 : win === "1h" ? 60 : 15;
    const endSec = Math.floor(now() / 1000);
    const isObi = to.endsWith("/queue") || from.endsWith("/queue");
    const isFailing = to.endsWith("/billing");
    const points = Array.from({ length: 60 }, (_, i) => {
      const t = endSec - (59 - i) * step;
      const wave = 1 + 0.25 * Math.sin(i / 5) + 0.1 * Math.cos(i / 2.3);
      return isObi
        ? { t, bytesPerSec: Math.round(148200 * wave) }
        : {
            t,
            rps: Number((28 * wave).toFixed(2)),
            failedRatio: isFailing ? Number((0.06 + 0.03 * Math.abs(Math.sin(i / 7))).toFixed(3)) : i % 19 === 0 ? 0.002 : 0,
          };
    });
    return json(req, res, 200, {
      from,
      to,
      window: win,
      supported: true,
      ...(isObi ? {} : { p50: isFailing ? 0.084 : 0.014, p95: isFailing ? 0.412 : 0.062 }),
      points,
    });
  }

  if (pathname === "/api/traffic/callers") {
    const kind = url.searchParams.get("kind") || "Deployment";
    const ns = url.searchParams.get("namespace") || "default";
    const name = url.searchParams.get("name") || "";
    const targetId = `${kind === "Service" ? "Deployment" : kind}/${ns}/${name}`;
    const allNodes = new Map(mockTrafficNodes(ns).map((n) => [n.id, n]));
    const incoming = mockTrafficEdges(ns, "24h").filter((e) => e.to === targetId || (!e.directed && e.from === targetId));
    const callers = [];
    let otherNamespaces = false;
    let untracedCaller = false;
    for (const e of incoming) {
      const peerId = e.to === targetId ? e.from : e.to;
      const node = allNodes.get(peerId);
      if (!node) continue;
      if (node.kind === "OtherNamespaces") otherNamespaces = true;
      else if (node.kind === "UntracedCaller") untracedCaller = true;
      else callers.push({ node, ...(e.rps !== undefined ? { rps: e.rps } : {}), ...(e.bytesPerSec !== undefined ? { bytesPerSec: e.bytesPerSec } : {}) });
    }
    return json(req, res, 200, {
      supported: true,
      window: "24h",
      callers,
      otherNamespaces,
      untracedCaller,
    });
  }
  return apiError(req, res, 404, "not_found", "not found");
}

// ---------------------------------------------------------------- WebSocket

const wss = new WebSocketServer({ noServer: true, maxPayload: 64 * 1024 });
/** Live table subscriptions: { ws, id, res, ns, match, listing, pending[] } */
const subs = new Set();
/** Open connections with their session: { ws, sid, user } */
const conns = new Set();

function closeSockets(pred) {
  for (const c of conns) if (pred(c)) c.ws.close(4401, "session ended");
}

server.on("upgrade", (req, socket, head) => {
  const { pathname } = new URL(req.url ?? "/", "http://mock");
  if (pathname !== "/ws" || req.headers.origin !== ORIGIN) {
    // Exact match, like the real server: blocks cross-site WebSocket hijacking.
    console.log(`ws: rejected upgrade path=${pathname} origin=${req.headers.origin ?? "<none>"}`);
    socket.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\nContent-Length: 0\r\n\r\n");
    return;
  }
  const s = AUTH === "local" ? session(req) : null;
  if (AUTH === "local" && (!s || s.stage !== "full")) {
    socket.end("HTTP/1.1 401 Unauthorized\r\nConnection: close\r\nContent-Length: 0\r\n\r\n");
    return;
  }
  wss.handleUpgrade(req, socket, head, (ws) => wss.emit("connection", ws, s));
});

const send = (ws, msg) => ws.readyState === ws.OPEN && ws.send(JSON.stringify(msg));
const enc = new TextEncoder();
function sendBin(ws, id, data) {
  if (ws.readyState !== ws.OPEN) return;
  const idb = Buffer.from(id, "ascii");
  const body = typeof data === "string" ? Buffer.from(enc.encode(data)) : data;
  ws.send(Buffer.concat([Buffer.from([idb.length]), idb, body]), { binary: true });
}

wss.on("connection", (ws, s) => {
  const conn = { ws, sid: s?.sid, user: s?.user };
  conns.add(conn);
  const mine = new Map(); // id -> table sub
  const streams = new Map(); // id -> { kind: "logs"|"exec", stop(), input?(buf), resize?() }
  const ping = setInterval(() => ws.ping(), 30_000);
  // Re-check the session like the real server (60 s there; faster here for tests).
  const check =
    AUTH === "local"
      ? setInterval(() => {
          const live = sessions.get(conn.sid);
          if (!live || USERS.get(live.user).epoch !== live.epoch) ws.close(4401, "session ended");
        }, CHECK_MS)
      : null;
  /** id -> interval of a stats subscription */
  const stats = new Map();
  ws.on("close", () => {
    for (const t of stats.values()) clearInterval(t);
    clearInterval(ping);
    clearInterval(check);
    conns.delete(conn);
    for (const x of mine.values()) subs.delete(x);
    for (const st of streams.values()) st.stop();
  });
  const used = () => mine.size + [...streams.values()].filter((x) => x.kind === "logs").length;

  ws.on("message", (data, isBinary) => {
    if (isBinary) {
      const b = Buffer.from(data);
      const n = b[0];
      if (!n || b.length < 1 + n) return;
      const id = b.subarray(1, 1 + n).toString("ascii");
      streams.get(id)?.input?.(b.subarray(1 + n));
      return;
    }
    let msg;
    try {
      msg = JSON.parse(data.toString());
    } catch {
      return send(ws, { id: "", t: "err", code: 400, message: "invalid JSON" });
    }
    if (!msg || typeof msg.id !== "string" || msg.id === "") return send(ws, { id: "", t: "err", code: 400, message: "missing id" });
    const { id } = msg;
    switch (msg.op) {
      case "unsub": {
        if (stats.has(id)) {
          clearInterval(stats.get(id));
          stats.delete(id);
          return;
        }
        const x = mine.get(id);
        if (x) {
          subs.delete(x);
          mine.delete(id);
        }
        return;
      }
      case "close": {
        const st = streams.get(id);
        if (st) {
          st.stop();
          streams.delete(id);
        }
        return;
      }
      case "resize":
        streams.get(id)?.resize?.(msg.cols, msg.rows);
        return;
      case "sub":
        return onSub(ws, mine, used, msg);
      case "stats": {
        clearInterval(stats.get(id));
        const tell = () => {
          if (!METRICS) return send(ws, { id, t: "stats", cpu: null, mem: null, reason: "metrics_unavailable" });
          const t = now() / 60_000;
          send(ws, { id, t: "stats", cpu: Math.round(30 + 15 * Math.sin(t)), mem: Math.round(55 + 10 * Math.cos(t / 2)) });
        };
        tell();
        stats.set(id, setInterval(tell, STATS_MS));
        return;
      }
      case "logs":
        return onLogs(ws, streams, used, msg);
      case "exec":
        return onExec(ws, streams, conn, msg);
      default:
        return send(ws, { id, t: "err", code: 400, message: `unsupported op ${msg.op}` });
    }
  });
});

function onSub(ws, mine, used, msg) {
  const { id } = msg;
  const r = findRes(String(msg.gvr ?? ""));
  if (!r) return send(ws, { id, t: "err", code: 404, message: `the server could not find the requested resource (${msg.gvr})` });
  const ns = r.namespaced && typeof msg.ns === "string" ? msg.ns : "";
  if (ns === FORBIDDEN_NS) {
    return send(ws, { id, t: "err", code: 403, message: `${r.resource} is forbidden: User "k9w:mock" cannot list resource "${r.resource}" in API group "${r.group}" in the namespace "${ns}"` });
  }
  const old = mine.get(id);
  if (old) subs.delete(old);
  else if (used() >= MAX_SUBS) return send(ws, { id, t: "err", code: 429, message: "too many subscriptions" });
  const lsel = parseLabelSelector(msg.labelSelector);
  const fsel = parseFieldSelector(msg.fieldSelector);
  const match = (o) => (!ns || o.ns === ns) && lsel(o.pod ? { app: o.pod.app, "pod-template-hash": "7d9c8b6f4" } : jsonOf(o).metadata.labels) && fsel(o.pod ? { spec: { nodeName: o.pod.node }, metadata: { name: o.pod.name, namespace: o.pod.ns } } : jsonOf(o));
  const sub = { ws, id, r, ns, match, listing: true, pending: [] };
  mine.set(id, sub);
  subs.add(sub);
  const rows = listObjects(r).filter(match).map((o) => o.row());
  send(ws, { id, t: "cols", cols: r.cols });
  let i = 0;
  const next = () => {
    if (!subs.has(sub)) return;
    const page = rows.slice(i, i + PAGE);
    i += PAGE;
    const more = i < rows.length;
    send(ws, { id, t: "rows", rows: page, ...(more ? { more: true } : {}) });
    if (more) return setTimeout(next, 15);
    sub.listing = false;
    for (const d of sub.pending) send(ws, { id, ...d });
    sub.pending = [];
  };
  setTimeout(next, 30);
}

const LOG_PATHS = ["/api/v1/orders", "/api/v1/cart", "/healthz", "/api/v1/users/42", "/metrics", "/api/v1/search?q=shoes"];
function logLine(p, container, n, ts) {
  const lvl = n % 37 === 0 ? "ERROR" : n % 11 === 0 ? "WARN" : "INFO";
  const path = LOG_PATHS[n % LOG_PATHS.length];
  const status = lvl === "ERROR" ? 500 : lvl === "WARN" ? 429 : 200;
  const text = `${lvl.padEnd(5)} [${container}] req=${n.toString(36).padStart(6, "0")} method=GET path=${path} status=${status} dur=${(n * 7) % 230}ms`;
  return `${new Date(ts).toISOString()} ${text}`;
}

function resolveContainer(ws, id, p, container, what) {
  if (!p) return null;
  if (!container) {
    if (p.containers.length > 1) {
      send(ws, { id, t: "err", code: 400, message: `a container name must be specified for pod ${p.name}, choose one of: [${p.containers.join(" ")}] or one of the init containers: [${p.init.join(" ")}]` });
      return null;
    }
    return p.containers[0];
  }
  if (![...p.containers, ...p.init].includes(container)) {
    send(ws, { id, t: "err", code: 400, message: `container ${container} is not valid for pod ${p.name}` });
    return null;
  }
  if (what === "exec" && p.init.includes(container)) {
    send(ws, { id, t: "err", code: 400, message: `cannot exec into init container ${container}: it is not running` });
    return null;
  }
  return container;
}

function onLogs(ws, streams, used, msg) {
  const { id } = msg;
  if (used() >= MAX_SUBS && !streams.has(id)) return send(ws, { id, t: "err", code: 429, message: "too many subscriptions" });
  streams.get(id)?.stop();
  if (msg.ns === FORBIDDEN_NS) return send(ws, { id, t: "err", code: 403, message: `pods "${msg.pod}" is forbidden: User "k9w:mock" cannot get resource "pods/log" in the namespace "${msg.ns}"` });
  const p = findPod(msg.ns, msg.pod);
  if (!p) return send(ws, { id, t: "err", code: 404, message: `pods "${msg.pod}" not found` });
  const container = resolveContainer(ws, id, p, msg.container, "logs");
  if (!container) return;
  const ts = !!msg.timestamps;
  const strip = (l) => (ts ? l : l.replace(/^\S+ /, ""));
  if (msg.previous) {
    const idx = p.containers.indexOf(container);
    if (p.restarts === 0 || idx !== 0) return send(ws, { id, t: "err", code: 400, message: `previous terminated container "${container}" in pod "${p.name}" not found` });
    const lines = Array.from({ length: 40 }, (_, i) => strip(logLine(p, container, i, now() - 3600_000 + i * 1000)));
    lines.push(strip(`${new Date().toISOString()} ERROR [${container}] fatal: connection refused (dial tcp 10.0.0.5:5432)`));
    send(ws, { id, t: "log", lines });
    setTimeout(() => send(ws, { id, t: "end" }), 20);
    streams.set(id, { kind: "logs", stop() {} });
    return;
  }
  const rate = p.name === "firehose-0" ? FAST_RATE : LOG_RATE;
  let n = 0;
  let initial;
  if (msg.sinceSeconds > 0) initial = Math.min(5000, Math.ceil(msg.sinceSeconds * Math.min(rate, 2)));
  else initial = Math.min(Number.isInteger(msg.tailLines) && msg.tailLines >= 0 ? msg.tailLines : 1000, 5000);
  const start = now() - initial * 1000;
  const first = Array.from({ length: initial }, () => strip(logLine(p, container, n++, start + n * 1000)));
  for (let i = 0; i < first.length; i += 1000) send(ws, { id, t: "log", lines: first.slice(i, i + 1000) });
  if (msg.follow === false || p.status === "Completed" || p.status === "Error") {
    setTimeout(() => send(ws, { id, t: "end" }), 20);
    streams.set(id, { kind: "logs", stop() {} });
    return;
  }
  const every = rate >= 20 ? 50 : Math.max(50, Math.round(1000 / Math.max(rate, 0.1)));
  let carry = 0;
  const t = setInterval(() => {
    if (ws.bufferedAmount > 4 * 1024 * 1024) return; // backpressure: skip a tick
    carry += (rate * every) / 1000;
    const k = Math.floor(carry);
    if (k === 0) return;
    carry -= k;
    const lines = Array.from({ length: k }, () => strip(logLine(p, container, n++, now())));
    send(ws, { id, t: "log", lines });
  }, every);
  streams.set(id, { kind: "logs", stop: () => clearInterval(t) });
}

function onExec(ws, streams, conn, msg) {
  const { id } = msg;
  if (!EXEC) return send(ws, { id, t: "err", code: 403, reason: "feature_disabled", message: "exec is disabled on this server (features.exec=false)" });
  if (AUTH === "local") {
    const s = sessions.get(conn.sid);
    if (!s || s.lastStepUp + STEPUP_S * 1000 < now()) return send(ws, { id, t: "err", code: 401, reason: "stepup_required", message: "exec needs a recent two-factor verification" });
  }
  if ([...streams.values()].filter((x) => x.kind === "exec").length >= MAX_EXEC) return send(ws, { id, t: "err", code: 429, message: "too many exec sessions" });
  const p = findPod(msg.ns, msg.pod);
  if (!p) return send(ws, { id, t: "err", code: 404, message: `pods "${msg.pod}" not found` });
  const container = resolveContainer(ws, id, p, msg.container, "exec");
  if (!container) return;
  let cols = msg.cols || 80;
  let rows = msg.rows || 24;
  let line = "";
  let last = 0;
  let open = true;
  const prompt = () => sendBin(ws, id, `\x1b[1;32mroot@${p.name}\x1b[0m:\x1b[1;34m/\x1b[0m# `);
  const finish = (code) => {
    if (!open) return;
    open = false;
    streams.delete(id);
    send(ws, { id, t: "exit", code });
  };
  const run = (cmdline) => {
    const [cmd, ...args] = cmdline.trim().split(/\s+/);
    const out = (s) => sendBin(ws, id, s.replace(/\n/g, "\r\n"));
    switch (cmd) {
      case undefined:
      case "":
        return;
      case "exit": {
        const c = args[0] ? Number(args[0]) : last;
        return finish(Number.isFinite(c) ? c & 255 : 0);
      }
      case "echo":
        out(args.join(" ").replace(/\$\?/g, String(last)) + "\n");
        break;
      case "hostname":
        out(p.name + "\n");
        break;
      case "pwd":
        out("/\n");
        break;
      case "whoami":
        out("root\n");
        break;
      case "ls":
        out("bin  dev  etc  home  lib  proc  root  run  sys  tmp  usr  var\n");
        break;
      case "stty":
        if (args[0] === "size") out(`${rows} ${cols}\n`);
        break;
      case "env":
        out(`HOSTNAME=${p.name}\nCONTAINER=${container}\nTERM=xterm-256color\nCOLUMNS=${cols}\nLINES=${rows}\n`);
        break;
      case "clear":
        out("\x1b[H\x1b[2J");
        break;
      case "seq": {
        const n = Math.min(Number(args[0]) || 10, 5000);
        out(Array.from({ length: n }, (_, i) => i + 1).join("\n") + "\n");
        break;
      }
      default:
        out(`sh: ${cmd}: not found\n`);
        last = 127;
        return;
    }
    last = 0;
  };
  streams.set(id, {
    kind: "exec",
    stop: () => (open = false),
    resize: (c, r) => {
      cols = c;
      rows = r;
    },
    input: (buf) => {
      if (!open) return;
      for (const ch of buf.toString("utf8")) {
        if (ch === "\r" || ch === "\n") {
          sendBin(ws, id, "\r\n");
          const l = line;
          line = "";
          run(l);
          if (open) prompt();
        } else if (ch === "\x7f" || ch === "\b") {
          if (line) {
            line = [...line].slice(0, -1).join("");
            sendBin(ws, id, "\b \b");
          }
        } else if (ch === "\x03") {
          line = "";
          sendBin(ws, id, "^C\r\n");
          prompt();
        } else if (ch === "\x04") {
          if (line === "") {
            sendBin(ws, id, "exit\r\n");
            return finish(0);
          }
        } else if (ch >= " ") {
          line += ch;
          sendBin(ws, id, ch);
        }
      }
    },
  });
  sendBin(ws, id, `\x1b[2m(k9w mock shell in ${p.ns}/${p.name}:${container}; try ls, echo, stty size, exit)\x1b[0m\r\n`);
  prompt();
}

// ---------------------------------------------------------------- pod churn

function tick() {
  const active = new Set();
  for (const s of subs) {
    if (!(s.r.group === "" && s.r.resource === "pods")) continue;
    if (s.ns === "") Object.keys(NAMESPACES).forEach((n) => active.add(n));
    else if (pods.has(s.ns)) active.add(s.ns);
  }
  for (const ns of active) {
    const m = pods.get(ns);
    const diff = { add: [], upd: [], del: [] };
    const fixed = (p) => p.name === "firehose-0" || p.name === "multi-0";
    if (OPS.has("upd") && m.size > 0) {
      const all = [...m.values()].filter((p) => !fixed(p));
      const hot = HOT > 0 ? sortedPods(ns).filter((p) => !fixed(p)).slice(0, HOT) : all;
      const n = 1 + Math.floor(rand() * 3);
      for (let k = 0; k < n && all.length; k++) {
        const p = rand() < 0.5 ? pick(hot) : pick(all);
        p.status = randomStatus();
        if (p.status === "CrashLoopBackOff" || rand() < 0.2) p.restarts++;
        diff.upd.push(p);
      }
    }
    if (OPS.has("add") && rand() < 0.15) {
      const p = newPod(ns, now());
      p.status = "ContainerCreating";
      m.set(p.uid, p);
      diff.add.push(p);
    }
    if (OPS.has("del") && rand() < 0.15 && m.size > 0) {
      const cands = [...m.values()].filter((p) => !fixed(p));
      if (cands.length) {
        const p = pick(cands);
        m.delete(p.uid);
        diff.del.push(p);
        diff.upd = diff.upd.filter((x) => x.uid !== p.uid);
      }
    }
    if (!diff.add.length && !diff.upd.length && !diff.del.length) continue;
    for (const s of subs) {
      if (!(s.r.group === "" && s.r.resource === "pods")) continue;
      if (s.ns !== ns && s.ns !== "") continue;
      const wrap = (p) => ({ uid: p.uid, ns: p.ns, name: p.name, pod: p });
      const f = { t: "diff" };
      const add = diff.add.filter((p) => s.match(wrap(p))).map(podRow);
      const upd = diff.upd.filter((p) => s.match(wrap(p))).map(podRow);
      const del = diff.del.filter((p) => s.match(wrap(p))).map((p) => p.uid);
      if (add.length) f.add = add;
      if (upd.length) f.upd = upd;
      if (del.length) f.del = del;
      if (Object.keys(f).length === 1) continue;
      if (s.listing) s.pending.push(f);
      else send(s.ws, { id: s.id, ...f });
    }
  }
}

if (!OPS.has("none")) setInterval(tick, TICK_MS);
if (DROP_MS > 0) setInterval(() => wss.clients.forEach((x) => x.close(1012, "mock restart")), DROP_MS);

server.listen(PORT, "127.0.0.1", () => {
  console.log(
    `k9w mock on http://127.0.0.1:${PORT}  auth=${AUTH} exec=${EXEC} pods(default)=${PODS} log-rate=${LOG_RATE}/s fast=${FAST_RATE}/s  ws origin=${ORIGIN}${STATIC ? `  static=${STATIC}` : ""}`,
  );
});
