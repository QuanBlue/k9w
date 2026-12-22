#!/usr/bin/env node
// A scripted stand-in for a Prometheus, for the assistant's metrics e2e specs. It speaks the
// part of the HTTP API that k9w uses, with canned answers and no dependencies:
//   GET /api/v1/status/buildinfo   {"status":"success","data":{"version":"2.54.1"}}
//   GET /api/v1/query              an instant vector (the test of the admin console uses it as a fallback)
//   GET /api/v1/query_range        a matrix of three series with 60 points: the pods crashy, web-0 and web-1
//
// Other endpoints (for the specs only):
//   GET  /_requests  every API request received, oldest first: { path, query, start, end, step, authorization }
//   POST /_reset     forget them
//
// The query is never evaluated: the answer is the same for every query, and the specs read the PromQL
// that was received (it must be limited to the namespace of the person).
// Env: FAKE_PROM_PORT (0 = pick one), FAKE_PROM_PORT_FILE (the chosen port is written there),
// FAKE_PROM_TOKEN (when set, a request without "Authorization: Bearer <token>" is answered with 401),
// FAKE_PROM_TRAFFIC=1 (local-traffic: answers with service graph series instead, see trafficAnswer).
// Listens on 127.0.0.1 only.
import http from "node:http";
import { writeFileSync } from "node:fs";

let requests = [];

const json = (res, status, body) => {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(body));
};

/** A matrix of three series with 60 points between start and end (unix seconds). */
function matrix(start, end) {
  const step = Math.max(1, Math.floor((end - start) / 59));
  const shape = [
    { pod: "crashy", base: 0.02, slope: 0.001 },
    { pod: "web-0", base: 0.15, slope: 0 },
    { pod: "web-1", base: 0.3, slope: -0.002 },
  ];
  return shape.map((s) => ({
    metric: { namespace: "k9w-e2e", pod: s.pod, container: "main" },
    values: Array.from({ length: 60 }, (_, i) => [start + i * step, String(Math.max(0, s.base + s.slope * i).toFixed(5))]),
  }));
}

// The service graph of the local-traffic spec, as the OpenTelemetry Collector would report it:
//   k9w-e2e      chatter -> web (half of the calls fail), web -> a database outside
//   k9w-e2e-ops  ops-web -> k9w-e2e/web, and ops-sts -> ops-web (both ends in this namespace)
// and an untraced caller of web. calls and failed are per second.
const dep = (side, ns, name, kind = "deployment") => ({ [side]: name, [`${side}_k8s_namespace_name`]: ns, [`${side}_k8s_${kind}_name`]: name });
const GRAPH = [
  { m: { ...dep("client", "k9w-e2e", "chatter"), ...dep("server", "k9w-e2e", "web"), connection_type: "" }, calls: 4, failed: 2 },
  { m: { ...dep("client", "k9w-e2e", "web"), server: "db.outside.example", connection_type: "database" }, calls: 3, failed: 0 },
  { m: { ...dep("client", "k9w-e2e-ops", "ops-web"), ...dep("server", "k9w-e2e", "web"), connection_type: "" }, calls: 2, failed: 0 },
  { m: { ...dep("client", "k9w-e2e-ops", "ops-sts", "statefulset"), ...dep("server", "k9w-e2e-ops", "ops-web"), connection_type: "" }, calls: 7, failed: 0 },
  { m: { client: "user", ...dep("server", "k9w-e2e", "web"), connection_type: "virtual_node", virtual_node: "client" }, calls: 1, failed: 0 },
];

/** Series for a traffic query; no OBI metric exists here, so its queries find nothing. */
function trafficAnswer(query) {
  if (!query.includes("traces_service_graph_request")) return [];
  // A query for one edge names its ends: keep the edges whose label values the query asks for.
  const want = [...query.matchAll(/(\w+)\s*=\s*"([^"]*)"/g)].map((x) => [x[1], x[2]]);
  const hit = GRAPH.filter((e) => want.every(([k, v]) => (e.m[k] ?? "") === v));
  if (/_seconds_bucket/.test(query)) return hit.map((e) => ({ metric: e.m, value: /0\.95/.test(query) ? "0.25" : "0.05" }));
  if (/request_failed_total/.test(query)) return hit.filter((e) => e.failed > 0).map((e) => ({ metric: e.m, value: String(e.failed) }));
  return hit.map((e) => ({ metric: e.m, value: String(e.calls) }));
}
const TRAFFIC = process.env.FAKE_PROM_TRAFFIC === "1";

const server = http.createServer((req, res) => {
  const url = new URL(req.url ?? "/", "http://x");
  if (req.method === "GET" && url.pathname === "/_requests") return json(res, 200, requests);
  if (req.method === "POST" && url.pathname === "/_reset") {
    requests = [];
    return json(res, 200, { ok: true });
  }
  if (req.method === "GET" && url.pathname === "/_health") return json(res, 200, { ok: true });
  if (url.pathname.startsWith("/api/v1/")) {
    const authorization = req.headers.authorization ?? "";
    const want = process.env.FAKE_PROM_TOKEN;
    requests.push({
      path: url.pathname,
      query: url.searchParams.get("query") ?? "",
      start: url.searchParams.get("start") ?? "",
      end: url.searchParams.get("end") ?? "",
      step: url.searchParams.get("step") ?? "",
      authorization,
    });
    if (want && authorization !== `Bearer ${want}`) return json(res, 401, { status: "error", errorType: "unauthorized", error: "bad token" });
    if (url.pathname === "/api/v1/status/buildinfo") return json(res, 200, { status: "success", data: { version: "2.54.1", revision: "e2e" } });
    if (url.pathname === "/api/v1/query") {
      const now = Math.floor(Date.now() / 1000);
      if (TRAFFIC) {
        const result = trafficAnswer(url.searchParams.get("query") ?? "").map((s) => ({ metric: s.metric, value: [now, s.value] }));
        return json(res, 200, { status: "success", data: { resultType: "vector", result } });
      }
      return json(res, 200, { status: "success", data: { resultType: "vector", result: [{ metric: {}, value: [now, "1"] }] } });
    }
    if (url.pathname === "/api/v1/query_range") {
      const end = Number(url.searchParams.get("end")) || Math.floor(Date.now() / 1000);
      const start = Number(url.searchParams.get("start")) || end - 3600;
      if (TRAFFIC) {
        const step = Math.max(1, Number(url.searchParams.get("step")) || Math.floor((end - start) / 59));
        const times = Array.from({ length: Math.min(200, Math.floor((end - start) / step) + 1) }, (_, i) => start + i * step);
        const result = trafficAnswer(url.searchParams.get("query") ?? "").map((s) => ({ metric: s.metric, values: times.map((t) => [t, s.value]) }));
        return json(res, 200, { status: "success", data: { resultType: "matrix", result } });
      }
      return json(res, 200, { status: "success", data: { resultType: "matrix", result: matrix(start, end) } });
    }
  }
  json(res, 404, { status: "error", errorType: "not_found", error: "not found" });
});

server.listen(Number(process.env.FAKE_PROM_PORT ?? 0), "127.0.0.1", () => {
  const port = server.address().port;
  if (process.env.FAKE_PROM_PORT_FILE) writeFileSync(process.env.FAKE_PROM_PORT_FILE, String(port));
  console.log(`fake-prom listening on 127.0.0.1:${port}`);
});
for (const sig of ["SIGTERM", "SIGINT"]) process.on(sig, () => server.close(() => process.exit(0)));
