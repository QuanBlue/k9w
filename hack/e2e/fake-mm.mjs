#!/usr/bin/env node
// A scripted stand-in for a Mattermost-compatible (API v4) chat server, for the alerts and
// assistant e2e specs (ADR 0026). Speaks REST + RFC 6455 WebSocket with zero dependencies:
//
// REST (requires Authorization: Bearer <FAKE_MM_TOKEN>; 401 on wrong/missing token):
//   GET    /api/v4/users/me             bot_k9w with fixed 26-char id
//   GET    /api/v4/users/{id}           known user (bot or injected via /_fake/say)
//   GET    /api/v4/users/username/{u}   lookup by username
//   GET    /api/v4/channels/{id}        known channel (default alert channel, DMs, or /_fake/say)
//   POST   /api/v4/posts                create a bot post (201)
//   PUT    /api/v4/posts/{id}           edit a post (200)
//   DELETE /api/v4/posts/{id}           mark a post deleted (200)
//   POST   /api/v4/channels/direct      create/get DM channel for [userA, userB] (201, idempotent)
//   POST   /api/v4/users/{id}/typing    typing indicator (200)
//
// WebSocket (Authorization: Bearer <FAKE_MM_TOKEN>; 401 on wrong/missing token):
//   GET    /api/v4/websocket            RFC 6455 upgrade; sends "hello" (broadcast.user_id = bot id)
//                                       and "posted" events (data.post is a JSON string, channel_type,
//                                       sender_name; replies carry reply_to_id and empty root_id)
//
// Control endpoints (for specs only; no auth, exempt from scripted rate limits):
//   GET    /_fake/posts                 all posts as JSON array, newest last
//   POST   /_fake/say                   {channel_id, user_id, username, message, reply_to_id?, channel_type}
//                                       injects a user post and broadcasts "posted"
//   POST   /_fake/ratelimit             {count} — answer the next N /api/v4/* calls with 429 + Retry-After: 1
//   POST   /_fake/reset                 reset posts, users, channels and rate limit state
//
// Env: FAKE_MM_PORT (0 = pick one), FAKE_MM_PORT_FILE (chosen port is written there),
// FAKE_MM_TOKEN (default e2e-mm-token), FAKE_MM_CHANNEL_ID (default chan000000000000000alerts0).
// Listens on 127.0.0.1 only. Logs nothing secret.

import { createHash, timingSafeEqual } from "node:crypto";
import { writeFileSync } from "node:fs";
import http from "node:http";

const WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11";
const TOKEN = process.env.FAKE_MM_TOKEN ?? "e2e-mm-token";
const BOT_ID = "bot0000000000000000000k9w0";
const BOT_USERNAME = "bot_k9w";
const DEFAULT_CHANNEL_ID = process.env.FAKE_MM_CHANNEL_ID ?? "chan000000000000000alerts0";

const BOT_USER = Object.freeze({
  id: BOT_ID,
  username: BOT_USERNAME,
  first_name: "k9w",
  last_name: "Bot",
  nickname: "k9w",
  locale: "en",
  is_bot: true,
});

/** @type {Map<string, object>} */
const users = new Map();
/** @type {Map<string, object>} */
const channels = new Map();
/** @type {Map<string, string>} pair key -> channel id */
const dmByPair = new Map();
/** @type {Array<object>} */
let posts = [];
/** @type {Map<string, object>} */
const postsById = new Map();
/** @type {Set<{socket: import("node:net").Socket, seq: number}>} */
const wsClients = new Set();

let nextPostSeq = 1;
let nextDmSeq = 1;
let rateLimitLeft = 0;

function resetState() {
  users.clear();
  users.set(BOT_ID, { ...BOT_USER });
  channels.clear();
  channels.set(DEFAULT_CHANNEL_ID, {
    id: DEFAULT_CHANNEL_ID,
    type: "O",
    name: "alerts",
    display_name: "Alerts",
  });
  dmByPair.clear();
  posts = [];
  postsById.clear();
  nextPostSeq = 1;
  nextDmSeq = 1;
  rateLimitLeft = 0;
}

resetState();

const makeId = (prefix, seq) => prefix + String(seq).padStart(26 - prefix.length, "0");

function tokenMatches(header) {
  if (typeof header !== "string") return false;
  const m = /^Bearer\s+(.+)$/i.exec(header.trim());
  if (!m) return false;
  const got = Buffer.from(m[1], "utf8");
  const want = Buffer.from(TOKEN, "utf8");
  return got.length === want.length && timingSafeEqual(got, want);
}

const rateHeaders = (remaining = 59) => ({
  "x-ratelimit-limit": "60",
  "x-ratelimit-remaining": String(remaining),
  "x-ratelimit-reset": "1",
});

function json(res, status, body, extraHeaders = {}) {
  const payload = JSON.stringify(body);
  res.writeHead(status, {
    "content-type": "application/json",
    "content-length": Buffer.byteLength(payload),
    ...extraHeaders,
  });
  res.end(payload);
}

function mmError(res, status, id, message, extraHeaders = {}) {
  return json(res, status, { id, message, status_code: status }, extraHeaders);
}

async function readJson(req) {
  const chunks = [];
  for await (const c of req) chunks.push(c);
  const raw = Buffer.concat(chunks).toString("utf8").trim();
  if (!raw) return {};
  return JSON.parse(raw);
}

// ---- Minimal RFC 6455 WebSocket framing ----

function wsEncodeFrame(opcode, payloadBuf) {
  const len = payloadBuf.length;
  let header;
  if (len < 126) {
    header = Buffer.allocUnsafe(2);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = len;
  } else if (len <= 0xffff) {
    header = Buffer.allocUnsafe(4);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = 126;
    header.writeUInt16BE(len, 2);
  } else {
    header = Buffer.allocUnsafe(10);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = 127;
    header.writeBigUInt64BE(BigInt(len), 2);
  }
  return Buffer.concat([header, payloadBuf]);
}

function wsSend(socket, opcode, data) {
  if (socket.destroyed || !socket.writable) return;
  const buf = Buffer.isBuffer(data) ? data : Buffer.from(data, "utf8");
  socket.write(wsEncodeFrame(opcode, buf));
}

function wsSendEvent(client, event, data, broadcast) {
  const frame = JSON.stringify({
    event,
    data,
    broadcast,
    seq: client.seq++,
  });
  wsSend(client.socket, 0x1, frame);
}

function broadcastPosted(post, channelType, senderName) {
  const ch = channels.get(post.channel_id);
  const data = {
    channel_display_name: ch?.display_name ?? "",
    channel_name: ch?.name ?? post.channel_id,
    channel_type: channelType || ch?.type || "O",
    post: JSON.stringify(post),
    sender_name: senderName.startsWith("@") ? senderName : `@${senderName}`,
    set_online: true,
  };
  const broadcast = {
    omit_users: null,
    user_id: "",
    channel_id: post.channel_id,
    team_id: "",
  };
  for (const client of wsClients) {
    wsSendEvent(client, "posted", data, broadcast);
  }
}

function handleWsText(client, text) {
  let msg;
  try {
    msg = JSON.parse(text);
  } catch {
    return;
  }
  if (msg && typeof msg.seq === "number" && (msg.action === "ping" || msg.action === "authentication_challenge")) {
    wsSend(client.socket, 0x1, JSON.stringify({ status: "OK", seq_reply: msg.seq }));
  }
}

function attachWsClient(socket, head) {
  const client = { socket, seq: 0 };
  wsClients.add(client);

  let buf = head && head.length > 0 ? Buffer.from(head) : Buffer.alloc(0);
  let fragChunks = null;

  const cleanup = () => {
    wsClients.delete(client);
  };
  socket.on("close", cleanup);
  socket.on("error", cleanup);

  const processBuffer = () => {
    while (buf.length >= 2) {
      const b0 = buf[0];
      const b1 = buf[1];
      const fin = (b0 & 0x80) !== 0;
      const opcode = b0 & 0x0f;
      const masked = (b1 & 0x80) !== 0;
      let len = b1 & 0x7f;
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

      let mask;
      if (masked) {
        if (buf.length < off + 4) break;
        mask = buf.subarray(off, off + 4);
        off += 4;
      }
      if (buf.length < off + len) break;

      const payload = Buffer.from(buf.subarray(off, off + len));
      buf = buf.subarray(off + len);
      if (mask) {
        for (let i = 0; i < payload.length; i++) payload[i] ^= mask[i & 3];
      }

      if (opcode === 0x9) {
        // Ping -> Pong echoing exact payload.
        wsSend(socket, 0xA, payload);
      } else if (opcode === 0xA) {
        // Pong -> keepalive acknowledged.
      } else if (opcode === 0x8) {
        // Close -> echo status code (first 2 bytes if present) and end.
        wsSend(socket, 0x8, payload.length >= 2 ? payload.subarray(0, 2) : Buffer.alloc(0));
        socket.end();
        return;
      } else if (opcode === 0x1) {
        if (fin) {
          handleWsText(client, payload.toString("utf8"));
        } else {
          fragChunks = [payload];
        }
      } else if (opcode === 0x0 && fragChunks) {
        fragChunks.push(payload);
        if (fin) {
          const full = Buffer.concat(fragChunks).toString("utf8");
          fragChunks = null;
          handleWsText(client, full);
        }
      }
    }
  };

  socket.on("data", (chunk) => {
    buf = buf.length ? Buffer.concat([buf, chunk]) : chunk;
    processBuffer();
  });

  // Immediately send Mattermost "hello" event with broadcast.user_id = bot id.
  wsSendEvent(
    client,
    "hello",
    { server_version: "15.0.0.fake" },
    { omit_users: null, user_id: BOT_ID, channel_id: "", team_id: "" },
  );

  if (buf.length > 0) processBuffer();
}

// ---- HTTP server ----

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url ?? "/", "http://127.0.0.1");
  const path = url.pathname;

  // Control endpoints for tests (no auth, exempt from scripted rate limits).
  if (path.startsWith("/_fake/")) {
    try {
      if (req.method === "GET" && path === "/_fake/posts") {
        return json(res, 200, posts);
      }
      if (req.method === "POST" && path === "/_fake/say") {
        const body = await readJson(req);
        const channelId = String(body.channel_id ?? DEFAULT_CHANNEL_ID);
        const userId = String(body.user_id ?? "user0000000000000000000001");
        const username = String(body.username ?? "alice");
        const message = String(body.message ?? "");
        const channelType = String(body.channel_type ?? (channels.get(channelId)?.type || "O"));
        const replyToId = body.reply_to_id ? String(body.reply_to_id) : "";

        if (!users.has(userId)) {
          users.set(userId, {
            id: userId,
            username,
            first_name: username,
            last_name: "",
            nickname: username,
            locale: "en",
            is_bot: false,
          });
        }
        if (!channels.has(channelId)) {
          channels.set(channelId, {
            id: channelId,
            type: channelType,
            name: channelType === "D" ? `${BOT_ID}__${userId}` : `chan-${channelId.slice(0, 6)}`,
            display_name: channelType === "D" ? "" : `Channel ${channelId.slice(0, 6)}`,
          });
        }

        const now = Date.now();
        const post = {
          id: makeId("post", nextPostSeq++),
          create_at: now,
          update_at: now,
          delete_at: 0,
          user_id: userId,
          channel_id: channelId,
          root_id: "",
          reply_to_id: replyToId,
          message,
          props: replyToId ? { reply_post: { id: replyToId } } : {},
        };
        posts.push(post);
        postsById.set(post.id, post);
        broadcastPosted(post, channelType, username);
        return json(res, 201, post);
      }
      if (req.method === "POST" && path === "/_fake/ratelimit") {
        const body = await readJson(req);
        rateLimitLeft = Math.max(0, Math.floor(Number(body.count) || 0));
        return json(res, 200, { count: rateLimitLeft });
      }
      if (req.method === "POST" && path === "/_fake/reset") {
        await readJson(req).catch(() => ({}));
        resetState();
        return json(res, 200, { ok: true });
      }
      return json(res, 404, { error: "not found" });
    } catch (e) {
      return json(res, 400, { error: e instanceof Error ? e.message : "bad request" });
    }
  }

  // Mattermost API v4 REST routes.
  if (!path.startsWith("/api/v4/")) {
    return mmError(res, 404, "api.context.404.app_error", "not found");
  }

  if (!tokenMatches(req.headers.authorization)) {
    // Drain request body cleanly before replying 401.
    for await (const _ of req) { /* drain */ }
    return mmError(res, 401, "api.context.session_expired.app_error", "Invalid or expired session, please login again.");
  }

  if (rateLimitLeft > 0) {
    rateLimitLeft--;
    for await (const _ of req) { /* drain */ }
    return mmError(res, 429, "api.context.rate_limit.app_error", "rate limit exceeded", {
      "retry-after": "1",
      ...rateHeaders(0),
    });
  }

  try {
    // GET /api/v4/users/me
    if (req.method === "GET" && path === "/api/v4/users/me") {
      return json(res, 200, users.get(BOT_ID), rateHeaders());
    }

    // GET /api/v4/users/username/{name}
    const byUsername = /^\/api\/v4\/users\/username\/([^/]+)$/.exec(path);
    if (req.method === "GET" && byUsername) {
      const name = decodeURIComponent(byUsername[1]);
      const hit = [...users.values()].find((u) => u.username === name);
      if (!hit) return mmError(res, 404, "app.user.missing_account.const", "user not found", rateHeaders());
      return json(res, 200, hit, rateHeaders());
    }

    // GET /api/v4/users/{id}
    const userById = /^\/api\/v4\/users\/([^/]+)$/.exec(path);
    if (req.method === "GET" && userById) {
      const id = decodeURIComponent(userById[1]);
      const u = users.get(id);
      if (!u) return mmError(res, 404, "app.user.missing_account.const", "user not found", rateHeaders());
      return json(res, 200, u, rateHeaders());
    }

    // POST /api/v4/users/{id}/typing
    const userTyping = /^\/api\/v4\/users\/([^/]+)\/typing$/.exec(path);
    if (req.method === "POST" && userTyping) {
      await readJson(req);
      return json(res, 200, { status: "OK" }, rateHeaders());
    }

    // POST /api/v4/channels/direct
    if (req.method === "POST" && path === "/api/v4/channels/direct") {
      const body = await readJson(req);
      if (!Array.isArray(body) || body.length !== 2 || typeof body[0] !== "string" || typeof body[1] !== "string") {
        return mmError(res, 400, "api.channel.create_direct_channel.invalid_ids", "expected array of two user ids", rateHeaders());
      }
      const pair = [body[0], body[1]].sort();
      const key = `${pair[0]}__${pair[1]}`;
      let id = dmByPair.get(key);
      if (!id) {
        id = makeId("dmch", nextDmSeq++);
        dmByPair.set(key, id);
        channels.set(id, { id, type: "D", name: key, display_name: "" });
      }
      return json(res, 201, channels.get(id), rateHeaders());
    }

    // GET /api/v4/channels/{id}
    const chById = /^\/api\/v4\/channels\/([^/]+)$/.exec(path);
    if (req.method === "GET" && chById) {
      const id = decodeURIComponent(chById[1]);
      const ch = channels.get(id);
      if (!ch) return mmError(res, 404, "store.sql_channel.get.existing.app_error", "channel not found", rateHeaders());
      return json(res, 200, ch, rateHeaders());
    }

    // POST /api/v4/posts
    if (req.method === "POST" && path === "/api/v4/posts") {
      const body = await readJson(req);
      if (!body.channel_id || typeof body.channel_id !== "string") {
        return mmError(res, 400, "model.post.is_valid.channel_id.app_error", "channel_id is required", rateHeaders());
      }
      const now = Date.now();
      const post = {
        id: makeId("post", nextPostSeq++),
        create_at: now,
        update_at: now,
        delete_at: 0,
        user_id: BOT_ID,
        channel_id: body.channel_id,
        root_id: typeof body.root_id === "string" ? body.root_id : "",
        reply_to_id: typeof body.reply_to_id === "string" ? body.reply_to_id : "",
        message: typeof body.message === "string" ? body.message : "",
        props: body.props && typeof body.props === "object" ? body.props : {},
      };
      posts.push(post);
      postsById.set(post.id, post);
      broadcastPosted(post, channels.get(post.channel_id)?.type || "O", BOT_USERNAME);
      return json(res, 201, post, rateHeaders());
    }

    // PUT /api/v4/posts/{id} (and /patch)
    const postEdit = /^\/api\/v4\/posts\/([^/]+)(?:\/patch)?$/.exec(path);
    if (req.method === "PUT" && postEdit) {
      const id = decodeURIComponent(postEdit[1]);
      const post = postsById.get(id);
      const body = await readJson(req);
      if (!post || post.delete_at > 0) {
        return mmError(res, 404, "store.sql_post.get.app_error", "post not found", rateHeaders());
      }
      if (typeof body.message === "string") post.message = body.message;
      if (body.props && typeof body.props === "object") post.props = body.props;
      post.update_at = Date.now();
      return json(res, 200, post, rateHeaders());
    }

    // DELETE /api/v4/posts/{id}
    const postDel = /^\/api\/v4\/posts\/([^/]+)$/.exec(path);
    if (req.method === "DELETE" && postDel) {
      const id = decodeURIComponent(postDel[1]);
      const post = postsById.get(id);
      if (!post) return mmError(res, 404, "store.sql_post.get.app_error", "post not found", rateHeaders());
      post.delete_at = Date.now();
      return json(res, 200, { status: "OK" }, rateHeaders());
    }

    return mmError(res, 404, "api.context.404.app_error", "not found", rateHeaders());
  } catch (e) {
    return mmError(res, 400, "api.context.invalid_body_param.app_error", e instanceof Error ? e.message : "invalid json", rateHeaders());
  }
});

server.on("upgrade", (req, socket, head) => {
  const url = new URL(req.url ?? "/", "http://127.0.0.1");
  if (url.pathname !== "/api/v4/websocket") {
    socket.write("HTTP/1.1 404 Not Found\r\nConnection: close\r\n\r\n");
    return socket.destroy();
  }
  if (!tokenMatches(req.headers.authorization)) {
    const body = JSON.stringify({ id: "api.context.session_expired.app_error", message: "Invalid or expired session", status_code: 401 });
    socket.write(`HTTP/1.1 401 Unauthorized\r\nContent-Type: application/json\r\nContent-Length: ${Buffer.byteLength(body)}\r\nConnection: close\r\n\r\n${body}`);
    return socket.destroy();
  }
  const key = req.headers["sec-websocket-key"];
  if (!key || typeof key !== "string") {
    socket.write("HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n");
    return socket.destroy();
  }
  const accept = createHash("sha1").update(key.trim() + WS_GUID).digest("base64");
  socket.write(
    "HTTP/1.1 101 Switching Protocols\r\n" +
      "Upgrade: websocket\r\n" +
      "Connection: Upgrade\r\n" +
      `Sec-WebSocket-Accept: ${accept}\r\n\r\n`,
  );
  attachWsClient(socket, head);
});

server.listen(Number(process.env.FAKE_MM_PORT ?? 0), "127.0.0.1", () => {
  const port = server.address().port;
  if (process.env.FAKE_MM_PORT_FILE) writeFileSync(process.env.FAKE_MM_PORT_FILE, String(port));
  console.log(`fake-mm listening on 127.0.0.1:${port} (bot ${BOT_USERNAME})`);
});

for (const sig of ["SIGTERM", "SIGINT"]) {
  process.on(sig, () => {
    for (const c of wsClients) c.socket.destroy();
    server.close(() => process.exit(0));
  });
}
