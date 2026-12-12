#!/usr/bin/env node
// Self-check suite for hack/e2e/fake-mm.mjs: exercises every Mattermost API v4 REST endpoint,
// auth rejection (401), control endpoints (/_fake/*), rate-limit scripting (429 + Retry-After: 1),
// RFC 6455 WebSocket handshake with Bearer auth, hello, ping/pong, and posted reply events.
// Runnable with `node --test hack/e2e/fake-mm.test.mjs` or `node hack/e2e/fake-mm.test.mjs`.

import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import http from "node:http";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { after, before, describe, it } from "node:test";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const TOKEN = "test-mm-secret-token-xyz";
const DEFAULT_CH = "chan000000000000000alerts0";

/** Minimal RFC 6455 test client supporting Bearer auth header, masked frames, and ping/pong. */
function connectWs(port, token) {
  return new Promise((resolve, reject) => {
    const key = randomBytes(16).toString("base64");
    const req = http.request({
      host: "127.0.0.1",
      port,
      path: "/api/v4/websocket",
      headers: {
        Connection: "Upgrade",
        Upgrade: "websocket",
        "Sec-WebSocket-Version": "13",
        "Sec-WebSocket-Key": key,
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      },
    });
    req.on("error", reject);
    req.on("response", (res) => {
      reject(Object.assign(new Error(`HTTP ${res.statusCode}`), { statusCode: res.statusCode }));
    });
    req.on("upgrade", (res, socket, head) => {
      assert.equal(res.statusCode, 101);
      let buf = head && head.length ? Buffer.from(head) : Buffer.alloc(0);
      const queue = [];
      const waiters = [];

      const push = (frame) => {
        if (waiters.length) waiters.shift()(frame);
        else queue.push(frame);
      };

      const drain = () => {
        while (buf.length >= 2) {
          const opcode = buf[0] & 0x0f;
          let len = buf[1] & 0x7f;
          let off = 2;
          if (len === 126) {
            if (buf.length < off + 2) break;
            len = buf.readUInt16BE(off);
            off += 2;
          } else if (len === 127) {
            if (buf.length < off + 8) break;
            len = Number(buf.readBigUInt64BE(off));
            off += 8;
          }
          if (buf.length < off + len) break;
          const payload = Buffer.from(buf.subarray(off, off + len));
          buf = buf.subarray(off + len);
          push({ opcode, payload });
        }
      };

      socket.on("data", (chunk) => {
        buf = buf.length ? Buffer.concat([buf, chunk]) : chunk;
        drain();
      });
      drain();

      const sendMasked = (opcode, data) => {
        const payload = Buffer.isBuffer(data) ? data : Buffer.from(data, "utf8");
        const mask = randomBytes(4);
        const len = payload.length;
        const headBuf = len < 126 ? Buffer.from([0x80 | opcode, 0x80 | len]) : Buffer.from([0x80 | opcode, 0x80 | 126, (len >> 8) & 0xff, len & 0xff]);
        const masked = Buffer.allocUnsafe(len);
        for (let i = 0; i < len; i++) masked[i] = payload[i] ^ mask[i & 3];
        socket.write(Buffer.concat([headBuf, mask, masked]));
      };

      const nextFrame = (timeoutMs = 3000) =>
        new Promise((ok, fail) => {
          if (queue.length) return ok(queue.shift());
          const t = setTimeout(() => fail(new Error("timed out waiting for WebSocket frame")), timeoutMs);
          waiters.push((f) => {
            clearTimeout(t);
            ok(f);
          });
        });

      resolve({
        socket,
        sendMasked,
        nextFrame,
        close: () => {
          sendMasked(0x8, Buffer.alloc(0));
          socket.end();
        },
      });
    });
    req.end();
  });
}

describe("fake-mm Mattermost-compatible test server", () => {
  let tmp;
  let proc;
  let port;
  let output = "";

  const api = (path, opts = {}) =>
    fetch(`http://127.0.0.1:${port}${path}`, {
      ...opts,
      headers: {
        ...(opts.token === null ? {} : { Authorization: `Bearer ${opts.token ?? TOKEN}` }),
        ...(opts.body ? { "Content-Type": "application/json" } : {}),
      },
      body: opts.body ? JSON.stringify(opts.body) : undefined,
    });

  before(async () => {
    tmp = mkdtempSync(join(tmpdir(), "k9w-fake-mm-"));
    const portFile = join(tmp, "port");
    proc = spawn(process.execPath, [join(here, "fake-mm.mjs")], {
      env: { ...process.env, FAKE_MM_PORT: "0", FAKE_MM_PORT_FILE: portFile, FAKE_MM_TOKEN: TOKEN },
      stdio: ["ignore", "pipe", "pipe"],
    });
    proc.stdout.on("data", (d) => (output += d.toString("utf8")));
    proc.stderr.on("data", (d) => (output += d.toString("utf8")));

    const deadline = Date.now() + 5000;
    while (Date.now() < deadline) {
      try {
        const raw = readFileSync(portFile, "utf8").trim();
        if (raw) {
          port = Number(raw);
          break;
        }
      } catch {
        // wait for startup
      }
      await new Promise((r) => setTimeout(r, 25));
    }
    assert.ok(port > 0, `fake-mm did not write port file; output=${output}`);
  });

  after(() => {
    proc?.kill("SIGTERM");
    if (tmp) rmSync(tmp, { recursive: true, force: true });
  });

  it("never logs the secret token and rejects wrong or missing tokens with 401", async () => {
    assert.ok(!output.includes(TOKEN), "secret token must never be logged");

    const r1 = await api("/api/v4/users/me", { token: null });
    assert.equal(r1.status, 401);
    const r2 = await api("/api/v4/users/me", { token: "wrong-token" });
    assert.equal(r2.status, 401);

    await assert.rejects(() => connectWs(port, "wrong-token"), (err) => err.statusCode === 401);
  });

  it("serves users, channels, posts CRUD, direct channels, typing, ratelimit and reset", async () => {
    const meRes = await api("/api/v4/users/me");
    assert.equal(meRes.status, 200);
    assert.ok(meRes.headers.get("x-ratelimit-limit"));
    const me = await meRes.json();
    assert.equal(me.username, "bot_k9w");
    assert.match(me.id, /^[a-z0-9]{26}$/);

    const userRes = await api(`/api/v4/users/${me.id}`);
    assert.equal(userRes.status, 200);
    assert.equal((await userRes.json()).username, "bot_k9w");
    assert.equal((await api("/api/v4/users/missing0000000000000000000")).status, 404);

    const chRes = await api(`/api/v4/channels/${DEFAULT_CH}`);
    assert.equal(chRes.status, 200);
    assert.equal((await chRes.json()).name, "alerts");
    assert.equal((await api("/api/v4/channels/missing0000000000000000000")).status, 404);

    // Direct channel creation is idempotent across argument order.
    const u1 = "user0000000000000000000001";
    const dm1 = await (await api("/api/v4/channels/direct", { method: "POST", body: [me.id, u1] })).json();
    const dm2 = await (await api("/api/v4/channels/direct", { method: "POST", body: [u1, me.id] })).json();
    assert.equal(dm1.id, dm2.id);
    assert.equal(dm1.type, "D");
    assert.match(dm1.id, /^[a-z0-9]{26}$/);

    // Typing indicator
    const typ = await api(`/api/v4/users/${me.id}/typing`, { method: "POST", body: { channel_id: DEFAULT_CH } });
    assert.equal(typ.status, 200);

    // Posts: create -> edit -> delete -> verify /_fake/posts ordering (newest last)
    const p1Res = await api("/api/v4/posts?set_online=true", {
      method: "POST",
      body: { channel_id: DEFAULT_CH, message: "first alert" },
    });
    assert.equal(p1Res.status, 201);
    const p1 = await p1Res.json();
    assert.match(p1.id, /^[a-z0-9]{26}$/);
    assert.equal(p1.message, "first alert");

    const p2 = await (await api("/api/v4/posts", {
      method: "POST",
      body: { channel_id: DEFAULT_CH, message: "second alert", root_id: p1.id },
    })).json();

    const edited = await (await api(`/api/v4/posts/${p1.id}`, {
      method: "PUT",
      body: { id: p1.id, message: "first alert (edited)" },
    })).json();
    assert.equal(edited.message, "first alert (edited)");

    const del = await api(`/api/v4/posts/${p2.id}`, { method: "DELETE" });
    assert.equal(del.status, 200);

    const allPosts = await (await api("/_fake/posts", { token: null })).json();
    assert.equal(allPosts.length, 2);
    assert.equal(allPosts[0].id, p1.id);
    assert.equal(allPosts[0].message, "first alert (edited)");
    assert.equal(allPosts[1].id, p2.id);
    assert.ok(allPosts[1].delete_at > 0);

    // Scripted 429 rate limits with Retry-After: 1
    await api("/_fake/ratelimit", { method: "POST", token: null, body: { count: 2 } });
    const rl1 = await api("/api/v4/users/me");
    assert.equal(rl1.status, 429);
    assert.equal(rl1.headers.get("retry-after"), "1");
    const rl2 = await api("/api/v4/users/me");
    assert.equal(rl2.status, 429);
    const ok3 = await api("/api/v4/users/me");
    assert.equal(ok3.status, 200);

    // Reset clears posts and state
    await api("/_fake/reset", { method: "POST", token: null });
    assert.deepEqual(await (await api("/_fake/posts", { token: null })).json(), []);
  });

  it("delivers WebSocket hello, ping/pong, and posted reply events from /_fake/say", async () => {
    await api("/_fake/reset", { method: "POST", token: null });
    const me = await (await api("/api/v4/users/me")).json();
    const ws = await connectWs(port, TOKEN);

    // 1. Expect hello frame with broadcast.user_id = bot id.
    const helloFrame = await ws.nextFrame();
    assert.equal(helloFrame.opcode, 0x1);
    const hello = JSON.parse(helloFrame.payload.toString("utf8"));
    assert.equal(hello.event, "hello");
    assert.equal(hello.broadcast.user_id, me.id);

    // 2. Expect RFC 6455 Pong echoing our Ping payload, and Mattermost JSON ping reply.
    ws.sendMasked(0x9, "keepalive-1");
    const pongFrame = await ws.nextFrame();
    assert.equal(pongFrame.opcode, 0xA);
    assert.equal(pongFrame.payload.toString("utf8"), "keepalive-1");

    ws.sendMasked(0x1, JSON.stringify({ action: "ping", seq: 7 }));
    const pingReply = JSON.parse((await ws.nextFrame()).payload.toString("utf8"));
    assert.deepEqual(pingReply, { status: "OK", seq_reply: 7 });

    // 3. Inject a >125-byte user reply via /_fake/say (exercises 16-bit WS frame length) and verify posted event shape.
    const replyTarget = "post0000000000000000000099";
    const longMsg = `pair ABCD-1234 ${"x".repeat(160)}`;
    const sayRes = await api("/_fake/say", {
      method: "POST",
      token: null,
      body: {
        channel_id: DEFAULT_CH,
        user_id: "user0000000000000000000042",
        username: "alice",
        message: longMsg,
        reply_to_id: replyTarget,
        channel_type: "D",
      },
    });
    assert.equal(sayRes.status, 201);

    const postedFrame = await ws.nextFrame();
    assert.equal(postedFrame.opcode, 0x1);
    const ev = JSON.parse(postedFrame.payload.toString("utf8"));
    assert.equal(ev.event, "posted");
    assert.equal(ev.data.channel_type, "D");
    assert.equal(ev.data.sender_name, "@alice");
    assert.equal(typeof ev.data.post, "string");
    const inner = JSON.parse(ev.data.post);
    assert.equal(inner.message, longMsg);
    assert.equal(inner.reply_to_id, replyTarget);
    assert.equal(inner.root_id, "");
    assert.equal(inner.user_id, "user0000000000000000000042");

    // Injected user is now queryable via GET /api/v4/users/{id}.
    const uRes = await api("/api/v4/users/user0000000000000000000042");
    assert.equal(uRes.status, 200);
    assert.equal((await uRes.json()).username, "alice");

    ws.close();
    assert.ok(!output.includes(TOKEN), "secret token must never be logged");
  });
});
