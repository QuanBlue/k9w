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
// FAKE_PROM_TOKEN (when set, a request without "Authorization: Bearer <token>" is answered with 401).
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
      return json(res, 200, { status: "success", data: { resultType: "vector", result: [{ metric: {}, value: [now, "1"] }] } });
    }
    if (url.pathname === "/api/v1/query_range") {
      const end = Number(url.searchParams.get("end")) || Math.floor(Date.now() / 1000);
      const start = Number(url.searchParams.get("start")) || end - 3600;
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
