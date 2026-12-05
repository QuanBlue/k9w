#!/usr/bin/env node
// A scripted stand-in for S3-compatible storage (MinIO style, path-style requests), for the object
// storage backup e2e spec. It speaks the part of the API that k9w uses, with the objects in memory
// and no dependencies:
//   PUT    /<bucket>/<key>        stores the body and its x-amz-meta-* headers; "If-None-Match: *"
//                                 refuses an existing key (412); the body's SHA-256 must be the one
//                                 the request was signed with (x-amz-content-sha256)
//   GET    /<bucket>/<key>        the body (404 NoSuchKey)
//   HEAD   /<bucket>/<key>        size, time and metadata
//   DELETE /<bucket>/<key>        204
//   GET    /<bucket>?list-type=2  ListObjectsV2 (prefix, continuation-token, max-keys)
// A request without "Authorization: AWS4-HMAC-SHA256 Credential=<access key>/..." is answered 403
// AccessDenied; the signature itself is not checked. Another bucket: 404 NoSuchBucket.
//
// Other endpoints (for the specs only):
//   GET  /_objects          [{ key, size, meta, magic }] oldest first; magic is the first 6 bytes (latin1)
//   GET  /_requests         every storage request received: { method, key, status }
//   POST /_fault            { putDelayMs, getDelayMs, putStatus, getStatus, putReset } for the next requests,
//                           until reset; a status makes PUT or GET answer it with an AccessDenied-style error;
//                           putReset: N cuts the connection (TCP reset) of the next N PUTs, nothing stored
//   POST /_reset            no faults, no recorded requests; /_reset?objects=1 also drops the objects
//
// Env: FAKE_S3_PORT (0 = pick one), FAKE_S3_PORT_FILE (the chosen port is written there),
// FAKE_S3_BUCKET (default k9w-e2e-backups), FAKE_S3_ACCESS_KEY (default e2e-access-key).
// Listens on 127.0.0.1 only.
import { createHash } from "node:crypto";
import { writeFileSync } from "node:fs";
import http from "node:http";

const BUCKET = process.env.FAKE_S3_BUCKET ?? "k9w-e2e-backups";
const ACCESS_KEY = process.env.FAKE_S3_ACCESS_KEY ?? "e2e-access-key";

/** key -> { body, meta, modified, etag } */
const objects = new Map();
let requests = [];
let fault = {};

const sleep = (ms) => new Promise((ok) => setTimeout(ok, ms));
const esc = (s) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

function xmlError(res, status, code, message) {
  const body = `<?xml version="1.0" encoding="UTF-8"?><Error><Code>${code}</Code><Message>${esc(message)}</Message></Error>`;
  res.writeHead(status, { "content-type": "application/xml", "content-length": Buffer.byteLength(body) });
  res.end(body);
}

const json = (res, status, body) => {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(body));
};

async function readBody(req) {
  const chunks = [];
  for await (const c of req) chunks.push(c);
  return Buffer.concat(chunks);
}

/** The key of a path-style request: everything after /<bucket>/, decoded. */
function parsePath(pathname) {
  const parts = pathname.split("/").slice(1);
  return { bucket: decodeURIComponent(parts[0] ?? ""), key: parts.slice(1).map(decodeURIComponent).join("/") };
}

function listXml(url) {
  const prefix = url.searchParams.get("prefix") ?? "";
  const max = Number(url.searchParams.get("max-keys") ?? 1000);
  const after = url.searchParams.get("continuation-token") ?? "";
  const keys = [...objects.keys()].filter((k) => k.startsWith(prefix) && k > after).sort();
  const page = keys.slice(0, max);
  const truncated = keys.length > page.length;
  const items = page
    .map((k) => {
      const o = objects.get(k);
      return `<Contents><Key>${esc(k)}</Key><LastModified>${o.modified.toISOString()}</LastModified><ETag>"${o.etag}"</ETag><Size>${o.body.length}</Size><StorageClass>STANDARD</StorageClass></Contents>`;
    })
    .join("");
  return `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>${BUCKET}</Name><Prefix>${esc(prefix)}</Prefix><KeyCount>${page.length}</KeyCount><MaxKeys>${max}</MaxKeys><IsTruncated>${truncated}</IsTruncated>${
    truncated ? `<NextContinuationToken>${esc(page[page.length - 1])}</NextContinuationToken>` : ""
  }${items}</ListBucketResult>`;
}

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url ?? "/", "http://x");
  if (url.pathname.startsWith("/_")) {
    if (req.method === "GET" && url.pathname === "/_objects") {
      return json(
        res,
        200,
        [...objects.entries()]
          .sort((a, b) => a[1].modified - b[1].modified)
          .map(([key, o]) => ({ key, size: o.body.length, meta: o.meta, magic: o.body.subarray(0, 6).toString("latin1") })),
      );
    }
    if (req.method === "GET" && url.pathname === "/_requests") return json(res, 200, requests);
    if (req.method === "POST" && url.pathname === "/_fault") {
      fault = JSON.parse((await readBody(req)).toString() || "{}");
      return json(res, 200, fault);
    }
    if (req.method === "POST" && url.pathname === "/_reset") {
      fault = {};
      requests = [];
      if (url.searchParams.get("objects")) objects.clear();
      return json(res, 200, { ok: true });
    }
    return json(res, 404, { error: "not found" });
  }

  const record = (key, status) => requests.push({ method: req.method, key, status });
  const { bucket, key } = parsePath(url.pathname);
  const auth = req.headers.authorization ?? "";
  if (!auth.startsWith("AWS4-HMAC-SHA256 ") || !auth.includes(`Credential=${ACCESS_KEY}/`)) {
    await readBody(req);
    record(key, 403);
    return xmlError(res, 403, "AccessDenied", "Access Denied.");
  }
  if (bucket !== BUCKET) {
    await readBody(req);
    record(key, 404);
    return xmlError(res, 404, "NoSuchBucket", "The specified bucket does not exist");
  }

  if (req.method === "PUT" && key) {
    const body = await readBody(req);
    if (fault.putReset > 0) {
      fault.putReset--;
      record(key, "reset");
      return req.socket.resetAndDestroy();
    }
    if (fault.putDelayMs) await sleep(fault.putDelayMs);
    if (fault.putStatus) {
      record(key, fault.putStatus);
      return xmlError(res, fault.putStatus, "AccessDenied", "Access Denied (scripted by the fake storage).");
    }
    const sent = req.headers["x-amz-content-sha256"];
    if (sent && sent !== "UNSIGNED-PAYLOAD" && sent !== createHash("sha256").update(body).digest("hex")) {
      record(key, 400);
      return xmlError(res, 400, "XAmzContentSHA256Mismatch", "The provided 'x-amz-content-sha256' header does not match what was computed.");
    }
    if (req.headers["if-none-match"] === "*" && objects.has(key)) {
      record(key, 412);
      return xmlError(res, 412, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold");
    }
    const meta = {};
    for (const [h, v] of Object.entries(req.headers)) if (h.startsWith("x-amz-meta-")) meta[h.slice("x-amz-meta-".length)] = String(v);
    const etag = createHash("md5").update(body).digest("hex");
    objects.set(key, { body, meta, modified: new Date(), etag });
    record(key, 200);
    res.writeHead(200, { etag: `"${etag}"`, "content-length": 0 });
    return res.end();
  }

  if (req.method === "GET" && !key) {
    record("", 200);
    const xml = listXml(url);
    res.writeHead(200, { "content-type": "application/xml", "content-length": Buffer.byteLength(xml) });
    return res.end(xml);
  }

  if ((req.method === "GET" || req.method === "HEAD") && key) {
    if (req.method === "GET" && fault.getDelayMs) await sleep(fault.getDelayMs);
    if (req.method === "GET" && fault.getStatus) {
      record(key, fault.getStatus);
      return xmlError(res, fault.getStatus, "AccessDenied", "Access Denied (scripted by the fake storage).");
    }
    const o = objects.get(key);
    if (!o) {
      record(key, 404);
      if (req.method === "HEAD") {
        res.writeHead(404);
        return res.end();
      }
      return xmlError(res, 404, "NoSuchKey", "The specified key does not exist.");
    }
    record(key, 200);
    const headers = { "content-type": "application/octet-stream", "content-length": o.body.length, "last-modified": o.modified.toUTCString(), etag: `"${o.etag}"` };
    for (const [k, v] of Object.entries(o.meta)) headers[`x-amz-meta-${k}`] = v;
    res.writeHead(200, headers);
    return res.end(req.method === "HEAD" ? undefined : o.body);
  }

  if (req.method === "DELETE" && key) {
    objects.delete(key);
    record(key, 204);
    res.writeHead(204);
    return res.end();
  }
  xmlError(res, 405, "MethodNotAllowed", "The specified method is not allowed against this resource.");
});

server.listen(Number(process.env.FAKE_S3_PORT ?? 0), "127.0.0.1", () => {
  const port = server.address().port;
  if (process.env.FAKE_S3_PORT_FILE) writeFileSync(process.env.FAKE_S3_PORT_FILE, String(port));
  console.log(`fake-s3 listening on 127.0.0.1:${port} (bucket ${BUCKET})`);
});
for (const sig of ["SIGTERM", "SIGINT"]) process.on(sig, () => server.close(() => process.exit(0)));
