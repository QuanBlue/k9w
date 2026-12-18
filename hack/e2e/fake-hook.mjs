#!/usr/bin/env node
// A webhook echo server for the alertmanager e2e mode: it records webhook POSTs (path, time, method, JSON body)
// and answers 200. k9w sends it the Alertmanager webhook body (version "4").
//   POST /<anything>      recorded
//   GET  /_requests       [{ path, time, method, body }] oldest first (?path=/x keeps one path)
//   POST /_reset          forget everything
// Env: FAKE_HOOK_PORT (0 = pick one), FAKE_HOOK_PORT_FILE (the chosen port is written there).
// Listens on 127.0.0.1 only.
import { writeFileSync } from "node:fs";
import http from "node:http";

const seen = [];
const srv = http.createServer((req, res) => {
  const url = new URL(req.url, "http://x");
  if (req.method === "GET" && url.pathname === "/_requests") {
    const p = url.searchParams.get("path");
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(p ? seen.filter((s) => s.path === p) : seen));
    return;
  }
  if (req.method === "POST" && url.pathname === "/_reset") {
    seen.length = 0;
    res.end("ok");
    return;
  }
  const chunks = [];
  req.on("data", (c) => chunks.push(c));
  req.on("end", () => {
    const text = Buffer.concat(chunks).toString("utf8");
    let body = text;
    try {
      body = JSON.parse(text);
    } catch {
      // not JSON: keep the text
    }
    seen.push({ path: url.pathname, time: new Date().toISOString(), method: req.method, body });
    res.statusCode = 200;
    res.end("ok");
  });
});
srv.listen(Number(process.env.FAKE_HOOK_PORT ?? 0), "127.0.0.1", () => {
  if (process.env.FAKE_HOOK_PORT_FILE) writeFileSync(process.env.FAKE_HOOK_PORT_FILE, String(srv.address().port));
});
