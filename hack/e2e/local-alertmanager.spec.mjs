// k9w as an Alertmanager against the real tools (mode alertmanager, hack/e2e/run.sh alertmanager):
// Prometheus and vmalert push, k9w pulls, amtool, Grafana and Karma read, a webhook receives, and the
// permissions of the API and the :alerts view.
import { execFileSync, spawn } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { BASE, NS, command, loaded, nextTotp, rows, serverLog } from "./lib.mjs";
import { AM_NS, DEPLOYMENTS, IMG, manifests } from "./am-fixtures.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh alertmanager`);
  return v;
};
const KUBECONFIG = env("E2E_KUBECONFIG");
const BIN = env("E2E_BIN");
const USERS_FILE = env("E2E_USERS_FILE");
const AMTOOL = env("E2E_AMTOOL");
const HOST_IP = env("E2E_AM_HOST_IP");
const AM_PORT = Number(env("E2E_AM_PORT"));
const HOOK = env("E2E_FAKE_HOOK");
const V2 = `${BASE}/alertmanager/default`;
const RECEIVER = `http://127.0.0.1:${AM_PORT}/alertmanager/default`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const k = (args, input) => execFileSync("kubectl", ["--kubeconfig", KUBECONFIG, ...args], { input, encoding: "utf8", stdio: ["pipe", "pipe", "pipe"] });
const cli = (args, input) => execFileSync(BIN, [...args, "--users-file", USERS_FILE], { input, encoding: "utf8", stdio: ["pipe", "pipe", "pipe"] });
const stamp = Date.now().toString(36);

/** Polls fn until it returns something truthy (returned), or fails with what. */
async function until(what, fn, ms = 120_000, every = 2000) {
  const end = Date.now() + ms;
  let last;
  for (;;) {
    try {
      last = await fn();
      if (last) return last;
    } catch (e) {
      last = String(e?.message ?? e);
    }
    if (Date.now() > end) throw new Error(`timed out waiting for ${what} (last: ${JSON.stringify(last)?.slice(0, 400)})`);
    await sleep(every);
  }
}

/** A call to API v2 (or any path under the cluster) with a bearer token; no token: none sent. */
async function v2(token, path, { method = "GET", body, base = V2 } = {}) {
  const r = await fetch(`${base}${path}`, {
    method,
    headers: { ...(token ? { Authorization: `Bearer ${token}` } : {}), ...(body ? { "Content-Type": "application/json" } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await r.text();
  let json = null;
  try {
    json = JSON.parse(text);
  } catch {
    // not JSON
  }
  return { status: r.status, body: json, text };
}
async function listAlerts(tok) {
  const r = await v2(tok, "/api/v2/alerts?active=true&silenced=true&inhibited=true&unprocessed=true");
  if (r.status !== 200 || !Array.isArray(r.body)) throw new Error(`cannot list alerts (HTTP ${r.status})`);
  return r.body;
}
const byName = (list, name) => list.filter((a) => a.labels?.alertname === name);
const hasAlert = async (tok, name) => byName(await listAlerts(tok), name).length > 0;

// ---------------------------------------------------------------- accounts and admin calls

let admin;
const T = {}; // tokens: ingest, read, silence

async function rawCall(p, method, path, body) {
  return p.evaluate(
    async ([method, path, body]) => {
      const h = {};
      if (!/^\/?api\/auth\/(login|totp)/.test(path) && method !== "GET") {
        const me = await (await fetch("api/me", { headers: { "X-K9w-Background": "1" } })).json().catch(() => ({}));
        h["X-CSRF-Token"] = me.csrfToken ?? "";
      }
      if (body !== undefined) h["Content-Type"] = "application/json";
      const r = await fetch(path.replace(/^\//, ""), { method, headers: h, body: body === undefined ? undefined : JSON.stringify(body) });
      const text = await r.text();
      let j;
      try {
        j = JSON.parse(text);
      } catch {
        j = { text: text.slice(0, 300) };
      }
      return { status: r.status, body: j, retryAfter: r.headers.get("Retry-After") };
    },
    [method, path, body],
  );
}
const why = (r) => `${r.status} ${r.body?.error?.code ?? ""} ${r.body?.error?.message ?? ""}`.trim();

/** A user's call: steps up or waits out a rate limit when asked. */
async function call(u, method, path, body) {
  for (let i = 0; i < 6; i++) {
    const r = await rawCall(u.page, method, path, body);
    if (r.status === 401 && r.body?.error?.code === "stepup_required") {
      const s = await rawCall(u.page, "POST", "/api/auth/stepup", { code: await nextTotp(u.secret) });
      expect(s.status, `step-up: ${why(s)}`).toBe(200);
      continue;
    }
    if (r.status === 429) {
      await sleep(((Number(r.retryAfter) || 3) + 1) * 1000);
      continue;
    }
    return r;
  }
  throw new Error(`${method} ${path}: no answer`);
}

async function enroll(u, groups) {
  const create = ["user", "add", u.name, ...groups.flatMap((g) => ["--group", g]), "--password"];
  cli(create, `${u.pw}\n`);
  let r = await rawCallRetry(u, "/api/auth/login", { username: u.name, password: u.pw });
  expect(r.status, why(r)).toBe(200);
  expect(r.body.next).toBe("enroll_totp");
  r = await rawCallRetry(u, "/api/auth/totp/enroll", {});
  u.secret = r.body.secret;
  r = await rawCallRetry(u, "/api/auth/totp/enroll", () => nextTotp(u.secret).then((code) => ({ code })));
  expect(r.status, why(r)).toBe(200);
}
async function rawCallRetry(u, path, body) {
  for (let i = 0; i < 6; i++) {
    const r = await rawCall(u.page, "POST", path, typeof body === "function" ? await body() : body);
    if (r.status !== 429) return r;
    await sleep(((Number(r.retryAfter) || 3) + 1) * 1000);
  }
  throw new Error(`${path}: rate limited`);
}
async function newUser(browser, name, groups) {
  const c = await browser.newContext({ viewport: { width: 1400, height: 820 } });
  const p = await c.newPage();
  await p.goto(`${BASE}/healthz`);
  const u = { name, pw: `Orbit-${[...name].map((c) => c.charCodeAt(0).toString(36)).join("")}-Q7v`, secret: "", page: p, ctx: c };
  await enroll(u, groups);
  return u;
}

const tokenOf = async (kind, name) => {
  const r = await call(admin, "POST", "/api/admin/clusters/default/alerts/tokens", { kind, name });
  expect(r.status, why(r)).toBe(200);
  expect(r.body.secret).toMatch(/^k9wa_/);
  return r.body.secret;
};

// ---------------------------------------------------------------- 0. setup

test("setup: super-admin, alerts on, tokens, Prometheus/vmalert/VictoriaMetrics in the cluster", async ({ browser }) => {
  test.setTimeout(600_000);
  admin = await newUser(browser, `am-admin-${stamp}`, ["k9w:super-admin"]);

  const on = await call(admin, "PUT", "/api/admin/clusters/default/alerts/enabled", { enabled: true });
  expect(on.status, why(on)).toBe(200);
  T.ingest = await tokenOf("ingest", "prometheus");
  T.read = await tokenOf("read", "amtool-read");
  T.silence = await tokenOf("silence", "amtool-silence");
  const st = await call(admin, "GET", "/api/admin/clusters/default/alerts/receiver");
  expect(st.status, why(st)).toBe(200);
  expect(st.body).toMatchObject({ enabled: true, port: AM_PORT });

  // The kinds and the answers of the two listeners, before any sender exists.
  expect((await v2(null, "/api/v2/alerts", { base: RECEIVER })).status).toBe(405); // no GET on the receiver
  const noTok = await v2(null, "/api/v2/alerts", { method: "POST", body: [], base: RECEIVER });
  expect(noTok.status).toBe(401);
  expect((await v2(T.read, "/api/v2/alerts", { method: "POST", body: [], base: RECEIVER })).status).toBe(403); // read cannot send
  expect((await v2(T.ingest, "/api/v2/alerts", { method: "POST", body: [], base: RECEIVER })).status).toBe(200);
  expect((await v2(T.ingest, "/api/v2/alerts")).status).toBe(403); // ingest cannot read
  expect((await v2(T.read, "/api/v2/alerts")).status).toBe(200);

  // Objects in the cluster: the secrets first (the pods mount them), then the servers.
  const stopAt = Math.floor(Date.now() / 1000) + 90;
  const mf = manifests({ hostIP: HOST_IP, port: AM_PORT, stopAt });
  k(["-n", AM_NS, "create", "-f", "-"], JSON.stringify({ apiVersion: "v1", kind: "Secret", metadata: { name: "k9w-alerts-token" }, stringData: { token: T.ingest } }));
  k(["-n", AM_NS, "create", "secret", "generic", "k9w-alerts-bad", "--from-literal=token=k9wa_this-token-does-not-exist"]);
  k(["apply", "-f", "-"], JSON.stringify(mf));
  for (const d of DEPLOYMENTS) {
    try {
      k(["-n", AM_NS, "rollout", "status", `deploy/${d}`, "--timeout=150s"]);
    } catch (e) {
      console.log(k(["-n", AM_NS, "get", "pods", "-o", "wide"]));
      console.log(k(["-n", AM_NS, "describe", "pods", "-l", `app=${d}`]).slice(-2500));
      try { console.log(k(["-n", AM_NS, "logs", `deploy/${d}`, "--tail=30"])); } catch (e2) { console.log(String(e2.stderr)); }
      throw e;
    }
  }
});

// ---------------------------------------------------------------- 1. Prometheus pushes

test("1. Prometheus: alerts arrive in API v2 and in :alerts, a stopped rule resolves, a wrong token is refused", async () => {
  test.setTimeout(420_000);
  const a = await until("E2EAlwaysFiring in API v2", async () => byName(await listAlerts(T.read), "E2EAlwaysFiring")[0]);
  expect(a.labels).toMatchObject({ severity: "warning", namespace: "k9w-e2e" });
  expect(a.status.state).toBe("active");
  expect(a.annotations.summary).toContain("sent by Prometheus");
  await until("E2EFiresThenStops", () => hasAlert(T.read, "E2EFiresThenStops"));

  // Observe both temporary rules before either can resolve.
  await until("E2EVmalertStops", () => hasAlert(T.read, "E2EVmalertStops"));

  // The :alerts view.
  const { page } = admin;
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "alerts");
  await expect(page.locator("#main-grid")).toContainText("E2EAlwaysFiring", { timeout: 30_000 });
  await expect(page.locator("#main-grid")).toContainText("E2EOtherNamespace");

  // It stops: Prometheus sends it resolved and it leaves the list while the other stays.
  await until("E2EFiresThenStops resolved", async () => !(await hasAlert(T.read, "E2EFiresThenStops")), 240_000, 3000);
  expect(await hasAlert(T.read, "E2EAlwaysFiring")).toBe(true);

  // A wrong token: Prometheus logs 401 and nothing arrives.
  await until("prom-bad logs 401", () => /401 Unauthorized/.test(k(["-n", AM_NS, "logs", "deploy/prom-bad", "--tail=300"])), 90_000);
  expect(await hasAlert(T.read, "E2EBadToken")).toBe(false);
  const logs = k(["-n", AM_NS, "logs", "deploy/prom-bad", "--tail=300"]);
  console.log("prom-bad:", logs.split("\n").filter((l) => /401|Error sending/i.test(l)).slice(-2).join("\n"));
  // The token never reaches k9w's output.
  expect(serverLog()).not.toContain(T.ingest);
});

// ---------------------------------------------------------------- 2. vmalert pushes

test("2. vmalert: alerts arrive, a stopped rule resolves", async () => {
  test.setTimeout(300_000);
  const a = await until("E2EVmalertFiring", async () => byName(await listAlerts(T.read), "E2EVmalertFiring")[0]);
  expect(a.labels.namespace).toBe("k9w-e2e");
  expect(a.status.state).toBe("active");
  // E2EVmalertStops fired once; with the same stop time as the Prometheus one it is resolved by now or soon.
  await until("E2EVmalertStops resolved", async () => !(await hasAlert(T.read, "E2EVmalertStops")), 240_000, 3000);
  expect(await hasAlert(T.read, "E2EVmalertFiring")).toBe(true);
});

// ---------------------------------------------------------------- 3. pull

const setPull = async (source) => {
  const put = await call(admin, "PUT", "/api/admin/clusters/default/metrics", { kind: source.kind, url: source.url, authType: "none", insecureSkipTLSVerify: false, direct: false });
  expect(put.status, why(put)).toBe(200);
  const on = await call(admin, "PUT", "/api/admin/clusters/default/alerts/pull", { enabled: true });
  expect(on.status, why(on)).toBe(200);
};
/** kubectl port-forward of a Service to a loopback port (k9w runs on the host here, so it cannot resolve *.svc names: only a remote cluster goes through the API server proxy). */
async function withForward(svc, local, remote, fn) {
  const p = spawn("kubectl", ["--kubeconfig", KUBECONFIG, "-n", AM_NS, "port-forward", `svc/${svc}`, `${local}:${remote}`], { stdio: "ignore" });
  try {
    await until(`port-forward of ${svc}`, async () => {
      const r = await fetch(`http://127.0.0.1:${local}/health`);
      return p.exitCode === null && r.status < 500;
    }, 30_000, 500);
    await fn();
  } finally {
    p.kill();
  }
}
test("3. pull: the alerts of the metrics source (Prometheus, then vmalert behind VictoriaMetrics) appear", async () => {
  test.setTimeout(300_000);
  await withForward("prom-pull", 19090, 9090, async () => {
    await setPull({ kind: "prometheus", url: "http://127.0.0.1:19090" });
    const a = await until("E2EPulled", async () => byName(await listAlerts(T.read), "E2EPulled")[0], 100_000).catch(async (e) => {
      console.log("pull status:", JSON.stringify((await call(admin, "GET", "/api/admin/clusters/default/alerts/pull")).body));
      console.log("metrics view:", JSON.stringify((await call(admin, "GET", "/api/admin/clusters/default/metrics")).body));
      throw e;
    });
    expect(a.labels.namespace).toBe("k9w-e2e");
    const st = await call(admin, "GET", "/api/admin/clusters/default/alerts/pull");
    expect(st.body).toMatchObject({ enabled: true, lastSuccess: expect.any(String) });
  });
  await withForward("vm-single", 18428, 8428, async () => {
    await setPull({ kind: "victoriametrics-single", url: "http://127.0.0.1:18428" });
    const b = await until("E2EVmPulled", async () => byName(await listAlerts(T.read), "E2EVmPulled")[0], 150_000);
    expect(b.labels.namespace).toBe("k9w-e2e");
    const st2 = await call(admin, "GET", "/api/admin/clusters/default/alerts/pull");
    expect(st2.body).toMatchObject({ enabled: true, lastSuccess: expect.any(String) });
  });
  // Back to nothing: the pull off and the source cleared; the pulled alerts resolve on their own.
  expect((await call(admin, "PUT", "/api/admin/clusters/default/alerts/pull", { enabled: false })).status).toBe(200);
  expect((await call(admin, "DELETE", "/api/admin/clusters/default/metrics")).status).toBe(204);
});

// ---------------------------------------------------------------- 4. amtool

// run.sh removes the temporary client credentials even on a failed test.
const dir = env("E2E_AM_DIR");
const httpCfg = (name, tok) => {
  const f = join(dir, `${name}.yml`);
  writeFileSync(f, `authorization:\n  type: Bearer\n  credentials: ${tok}\n`, { mode: 0o600 });
  return f;
};
function amtool(tok, args) {
  try {
    return { ok: true, out: execFileSync(AMTOOL, [`--alertmanager.url=${V2}`, `--http.config.file=${httpCfg(tok.slice(-8), tok)}`, ...args], { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, HOME: dir, USER: "e2e" } }) };
  } catch (e) {
    return { ok: false, out: `${e.stdout ?? ""}${e.stderr ?? ""}` };
  }
}
test("4. amtool v0.35.1: query, silence add/query/expire, 403 for a read token, an ingest token is refused", async () => {
  test.setTimeout(240_000);
  // go install does not stamp the version flags: the module version is in the build info.
  expect(execFileSync("go", ["version", "-m", AMTOOL], { encoding: "utf8" })).toMatch(/mod\s+github.com\/prometheus\/alertmanager\s+v0\.35\.1/);
  await until("Prometheus alert for amtool", () => hasAlert(T.read, "E2EAlwaysFiring"));
  const q = amtool(T.read, ["alert", "query", "-o", "json"]);
  expect(q.ok, q.out).toBe(true);
  expect(JSON.parse(q.out).some((a) => a.labels.alertname === "E2EAlwaysFiring")).toBe(true);

  // A read token cannot silence; an ingest token cannot read.
  const denied = amtool(T.read, ["silence", "add", "alertname=E2EAlwaysFiring", "namespace=k9w-e2e", "-c", "no", "-a", "me"]);
  expect(denied.ok).toBe(false);
  expect(denied.out).toMatch(/403|forbidden/i);
  const refused = amtool(T.ingest, ["alert", "query"]);
  expect(refused.ok).toBe(false);
  expect(refused.out).toMatch(/403|forbidden/i);

  const add = amtool(T.silence, ["silence", "add", "alertname=E2EAlwaysFiring", "namespace=k9w-e2e", "-c", "e2e silence", "-a", "someone-else", "-d", "30m"]);
  expect(add.ok, add.out).toBe(true);
  const id = add.out.trim().split("\n").pop();
  expect(id).toMatch(/^[0-9a-f-]{36}$/);
  const sq = amtool(T.read, ["silence", "query", "-o", "json"]);
  expect(sq.ok, sq.out).toBe(true);
  const sil = JSON.parse(sq.out).find((s) => s.id === id);
  expect(sil.createdBy).toMatch(/^token:/); // never the name the caller gave with -a
  await until("silenced alert is suppressed", async () => byName(await listAlerts(T.read), "E2EAlwaysFiring")[0]?.status.state === "suppressed", 30_000, 1000);
  const ex = amtool(T.silence, ["silence", "expire", id]);
  expect(ex.ok, ex.out).toBe(true);
  await until("alert active again", async () => byName(await listAlerts(T.read), "E2EAlwaysFiring")[0]?.status.state === "active", 30_000, 1000);
});

// ---------------------------------------------------------------- 5. Grafana and Karma

test("5. Grafana (Alertmanager data source) and Karma read the alerts", async () => {
  test.setTimeout(420_000);
  const gdir = join(dir, "grafana");
  mkdirSync(join(gdir, "ds"), { recursive: true });
  writeFileSync(
    join(gdir, "ds", "k9w.yaml"),
    `apiVersion: 1\ndatasources:\n  - name: k9w\n    uid: k9w-am\n    type: alertmanager\n    access: proxy\n    url: ${V2}\n    jsonData:\n      implementation: prometheus\n      handleGrafanaManagedAlerts: false\n      httpHeaderName1: Authorization\n    secureJsonData:\n      httpHeaderValue1: "Bearer ${T.read}"\n`,
  );
  execFileSync("chmod", ["-R", "a+rX", gdir]);
  const docker = (args) => execFileSync("docker", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  const grafana = env("E2E_AM_GRAFANA");
  const karma = env("E2E_AM_KARMA");
  const rm = () => { try { docker(["rm", "-f", grafana, karma]); } catch { /* none */ } };
  try {
    docker(["run", "-d", "--name", grafana, "--network", "host", "-e", "GF_SERVER_HTTP_ADDR=127.0.0.1", "-e", "GF_SERVER_HTTP_PORT=13000", "-e", "GF_SECURITY_ADMIN_PASSWORD=e2e-grafana", "-e", "GF_ANALYTICS_REPORTING_ENABLED=false", "-v", `${join(gdir, "ds")}:/etc/grafana/provisioning/datasources:ro`, IMG.grafana.replace(/^docker.io\//, "")]);
    const basic = "Basic " + Buffer.from("admin:e2e-grafana").toString("base64");
    const g = await until("Grafana lists the alerts of k9w", async () => {
      const r = await fetch("http://127.0.0.1:13000/api/alertmanager/k9w-am/api/v2/alerts", { headers: { Authorization: basic } });
      if (!r.ok) return null;
      const list = await r.json();
      return list.some((a) => a.labels?.alertname === "E2EAlwaysFiring") ? list : null;
    }, 240_000, 3000);
    console.log("grafana alerts:", g.length);
    const st = await fetch("http://127.0.0.1:13000/api/alertmanager/k9w-am/api/v2/status", { headers: { Authorization: basic } });
    expect(st.status).toBe(200);
    expect(await st.json()).toHaveProperty("versionInfo.version");

    const kcfg = join(dir, "karma.yaml");
    writeFileSync(kcfg, `listen:\n  address: 127.0.0.1\n  port: 18080\nalertmanager:\n  servers:\n    - name: k9w\n      uri: ${V2}\n      proxy: false\n      headers:\n        Authorization: Bearer ${T.read}\n`);
    execFileSync("chmod", ["a+r", kcfg]);
    docker(["run", "-d", "--name", karma, "--network", "host", "-v", `${kcfg}:/karma.yaml:ro`, IMG.karma, "--config.file=/karma.yaml"]);
    const kar = await until("Karma lists the alerts of k9w", async () => {
      const r = await fetch("http://127.0.0.1:18080/alerts.json", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ filters: [], gridLabel: "", gridSortReverse: false, gridLimits: {}, sortOrder: "", sortLabel: "", sortReverse: false, labelsFilter: null }) });
      const text = await r.text();
      return r.ok && text.includes("E2EAlwaysFiring") ? JSON.parse(text) : null;
    }, 120_000, 3000);
    console.log("karma totalAlerts:", kar.totalAlerts);
  } catch (e) {
    for (const n of [grafana, karma]) { try { console.log(n, docker(["logs", "--tail", "15", n])); } catch { /* none */ } }
    throw e;
  } finally {
    rm();
  }
});

// ---------------------------------------------------------------- 6. routing and delivery

const hookGet = async (path) => (await (await fetch(`${HOOK}/_requests?path=${encodeURIComponent(path)}`)).json()).filter(Boolean);
const postAlerts = (alerts) => v2(T.ingest, "/api/v2/alerts", { method: "POST", body: alerts, base: RECEIVER });
const alert = (name, severity, ns, extra = {}) => ({ labels: { alertname: name, severity, namespace: ns, ...extra }, annotations: { summary: `${name} ${severity}` }, startsAt: new Date().toISOString(), endsAt: new Date(Date.now() + 3600_000).toISOString() });
const names = (body) => (body.alerts ?? []).map((a) => a.labels.alertname);

test("6. routing: critical goes to its webhook, the rest to the default; resolved follows; inhibition keeps only the critical", async () => {
  test.setTimeout(240_000);
  await fetch(`${HOOK}/_reset`, { method: "POST" });
  const yaml = `route:
  receiver: default
  group_by: [alertname]
  group_wait: 1s
  group_interval: 5s
  repeat_interval: 1h
  routes:
    - receiver: crit
      matchers: ['severity="critical"']
receivers:
  - name: default
    webhook_configs:
      - url: ${HOOK}/default
        send_resolved: true
  - name: crit
    webhook_configs:
      - url: ${HOOK}/crit
        send_resolved: true
inhibit_rules:
  - source_matchers: ['severity="critical"']
    target_matchers: ['severity="warning"']
    equal: [alertname, namespace]
`;
  const put = await call(admin, "PUT", "/api/admin/clusters/default/alerts/config", { yaml });
  expect(put.status, JSON.stringify(put.body)).toBe(200);
  const probe = await call(admin, "POST", "/api/admin/clusters/default/alerts/config/test", { labels: { alertname: "X", severity: "critical" } });
  expect(probe.status, why(probe)).toBe(200);
  expect(probe.body.routes).toMatchObject([{ receiver: "crit", webhooks: 1, channels: [] }]);
  expect(serverLog()).toMatch(/"action":"alertmanager_config".*receiver=crit webhooks=127\.0\.0\.1:\d+, receiver=default webhooks=127\.0\.0\.1:\d+/);

  // Critical: the crit webhook gets firing, then resolved.
  const crit = alert("E2ERouteCrit", "critical", "k9w-e2e");
  expect((await postAlerts([crit])).status).toBe(200);
  const fired = await until("crit webhook (firing)", async () => (await hookGet("/crit")).find((r) => names(r.body).includes("E2ERouteCrit")), 60_000, 1000).catch(async (e) => {
    console.log("history:", JSON.stringify((await call(admin, "GET", "/api/admin/clusters/default/alerts/history")).body).slice(0, 1500));
    console.log("hook saw:", JSON.stringify(await (await fetch(`${HOOK}/_requests`)).json()).slice(0, 600));
    console.log("v2 alerts:", JSON.stringify((await listAlerts(T.read)).map((a) => [a.labels.alertname, a.status.state, a.receivers])).slice(0, 800));
    console.log(serverLog().split("\n").slice(-8).join("\n"));
    throw e;
  });
  expect(fired.body).toMatchObject({ version: "4", status: "firing", receiver: "crit" });
  expect(fired.body.alerts[0]).toMatchObject({ status: "firing", labels: { severity: "critical", namespace: "k9w-e2e" } });
  expect(fired.body.groupLabels).toMatchObject({ alertname: "E2ERouteCrit" });
  expect((await hookGet("/default")).some((r) => names(r.body).includes("E2ERouteCrit"))).toBe(false);
  expect((await postAlerts([{ ...crit, endsAt: new Date().toISOString() }])).status).toBe(200);
  const resolved = await until("crit webhook (resolved)", async () => (await hookGet("/crit")).find((r) => r.body.status === "resolved" && names(r.body).includes("E2ERouteCrit")), 90_000, 1000);
  expect(resolved.body.alerts[0].status).toBe("resolved");

  // Warning: the default webhook.
  expect((await postAlerts([alert("E2ERouteWarn", "warning", "k9w-e2e")])).status).toBe(200);
  await until("default webhook (warning)", async () => (await hookGet("/default")).find((r) => names(r.body).includes("E2ERouteWarn")), 90_000, 1000);

  // Inhibition: critical and warning, equal alertname and namespace: only the critical is delivered.
  expect((await postAlerts([alert("E2EInhibit", "warning", "k9w-e2e"), alert("E2EInhibit", "critical", "k9w-e2e")])).status).toBe(200);
  await until("crit webhook (E2EInhibit)", async () => (await hookGet("/crit")).find((r) => names(r.body).includes("E2EInhibit")), 90_000, 1000);
  await sleep(10_000);
  expect((await hookGet("/default")).some((r) => names(r.body).includes("E2EInhibit"))).toBe(false);
  const inhibited = byName(await listAlerts(T.read), "E2EInhibit").find((a) => a.labels.severity === "warning");
  expect(inhibited?.status.state).toBe("suppressed");
  expect(inhibited?.status.inhibitedBy.length).toBeGreaterThan(0);

  for (const token of Object.values(T)) expect(serverLog()).not.toContain(token);
  expect((await call(admin, "DELETE", "/api/admin/clusters/default/alerts/config")).status).toBe(200);
});

// ---------------------------------------------------------------- 7. permissions

test("7. permissions: a viewer sees the alerts of the namespaces they read, an editor silences with a namespace pinned only", async ({ browser }) => {
  test.setTimeout(300_000);
  // Replace run.sh's all-namespace grants through the running server before
  // sign-in. A CLI write to the store can race the server's access cache.
  const access = ["viewer", "editor"].map((role) => ({ subject: "group", name: `k9w:${role}`, role, namespaces: [NS] }));
  const saved = await call(admin, "PUT", "/api/admin/clusters/default", { access });
  expect(saved.status, why(saved)).toBe(200);
  const v = await newUser(browser, `am-viewer-${stamp}`, ["k9w:viewer"]);
  const e = await newUser(browser, `am-editor-${stamp}`, ["k9w:editor"]);
  for (const [user, role] of [[v, "viewer"], [e, "editor"]]) {
    const me = await call(user, "GET", "/api/me");
    expect(me.body.access).toMatchObject({ role, all: false, namespaces: [NS] });
  }

  const list = async (u) => (await rawCall(u.page, "GET", "/alertmanager/default/api/v2/alerts")).body;
  await until("E2EOtherNamespace exists", async () => (await list(admin)).some((a) => a.labels.alertname === "E2EOtherNamespace"), 60_000);
  const seen = await until("viewer's alerts", async () => {
    const l = await list(v);
    return Array.isArray(l) && l.some((a) => a.labels.alertname === "E2EAlwaysFiring") ? l : null;
  }, 60_000);
  expect(seen.every((a) => a.labels.namespace === NS), `viewer saw ${JSON.stringify([...new Set(seen.map((a) => a.labels.namespace))])}`).toBe(true);
  expect(seen.some((a) => a.labels.alertname === "E2EAlwaysFiring")).toBe(true);
  expect(seen.some((a) => a.labels.alertname === "E2EOtherNamespace")).toBe(false);
  const asAdmin = await list(admin);
  expect(asAdmin.some((a) => a.labels.alertname === "E2EOtherNamespace")).toBe(true);

  // The viewer cannot silence at all; the editor only with one equality matcher on a namespace they may edit.
  const sil = (matchers) => ({ matchers, startsAt: new Date().toISOString(), endsAt: new Date(Date.now() + 600_000).toISOString(), createdBy: "x", comment: "e2e" });
  const m = (name, value, isEqual = true, isRegex = false) => ({ name, value, isEqual, isRegex });
  expect((await rawCall(v.page, "POST", "/alertmanager/default/api/v2/silences", sil([m("alertname", "E2EAlwaysFiring"), m("namespace", NS)]))).status).toBe(403);
  const pinned = await rawCall(e.page, "POST", "/alertmanager/default/api/v2/silences", sil([m("alertname", "E2EAlwaysFiring"), m("namespace", NS)]));
  expect(pinned.status, JSON.stringify(pinned.body)).toBe(200);
  const sid = pinned.body.silenceID;
  expect(sid).toMatch(/^[0-9a-f-]{36}$/);
  const wide = await rawCall(e.page, "POST", "/alertmanager/default/api/v2/silences", sil([m("alertname", "E2EAlwaysFiring")]));
  expect(wide.status, "cluster-wide silence by an editor").toBe(403);
  const other = await rawCall(e.page, "POST", "/alertmanager/default/api/v2/silences", sil([m("alertname", "E2EOtherNamespace"), m("namespace", AM_NS)]));
  expect(other.status, "silence in a namespace the editor cannot edit").toBe(403);
  const regex = await rawCall(e.page, "POST", "/alertmanager/default/api/v2/silences", sil([m("namespace", ".*", true, true)]));
  expect(regex.status, "regex namespace by an editor").toBe(403);
  // The editor expires their own silence.
  expect((await rawCall(e.page, "DELETE", `/alertmanager/default/api/v2/silence/${sid}`)).status).toBe(200);

  // Open :alerts directly. The namespace access table scopes the Alertmanager
  // API, and the viewer needs no Kubernetes RoleBinding for listing pods.
  const viewer = v.page;
  await viewer.goto(`${BASE}/ns/_/k9w-alerts`);
  await expect(rows(viewer).filter({ hasText: "E2EAlwaysFiring" })).toBeVisible({ timeout: 30_000 });
  await expect(rows(viewer).filter({ hasText: "E2EOtherNamespace" })).toHaveCount(0);
});
