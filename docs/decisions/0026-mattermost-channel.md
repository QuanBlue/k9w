# 0026 — Mattermost-compatible chat channel for alerts and the assistant

Status: accepted
Date: 2026-12-12

## Context

k9w sends cluster alerts and runs the read-only AI assistant through Telegram only
(`internal/alerts`). Many teams chat on Mattermost, or on a chat platform built on the
Mattermost API v4. We add a second channel, called **Mattermost-compatible** everywhere in
k9w, that talks the Mattermost API v4 (REST + WebSocket).

Some Mattermost-API platforms put a bot gateway in front of the REST API: bots must send REST
calls to the gateway URL, while the WebSocket stays on the chat server. Such gateways often add
per-bot limits, capability scopes and suspension, and the bot owner can read a log of every
message the bot sent, deleted ones included.

## Spike findings (real Mattermost-API v4 server behind a bot gateway, server 15.x)

A Public bot with the default capabilities (`messaging:read|write|dm`, `channels:read|write`,
`users:read`, `files:read|write`) was tested from a workstation:

| Call | Result |
| --- | --- |
| `GET /api/v4/users/me`, `/users/{id}`, `/users/username/{name}` (gateway) | 200 (`locale` is set on users) |
| `GET /api/v4/users/{bot}/channels`, `/channels/{id}/posts` | 200 |
| `POST /api/v4/posts?set_online=true` (Markdown, `props.attachments`) | 201 |
| `PUT /api/v4/posts/{id}` (edit), `DELETE /api/v4/posts/{id}` | 200 |
| `POST /api/v4/users/{bot}/typing` | 200 |
| `POST /api/v4/channels/direct` (existing pair) | 201, returns the same channel |
| `GET /api/v4/users/me/teams` | 403 `api.bot.endpoint_not_allowed` |
| `POST /api/v4/posts/ephemeral` | 403 (`create_post_ephemeral` missing) |
| `wss://<chat server>/api/v4/websocket` with `Authorization: Bearer` | 101, `hello` with `broadcast.user_id` = bot id |

- **Replies.** Sending `root_id` did not start a thread on this platform: the server stored
  `reply_to_id` and `props.reply_post` (a quoted reply, like Telegram). A user's reply arrives
  the same way (`root_id` empty, `reply_to_id` set). Plain Mattermost creates a thread instead.
- **WebSocket.** Without client pings the connection was dropped (EOF) after a short idle
  time; with a WebSocket ping every 20 s it stayed up. `posted` carries `data.post` as a JSON
  string, plus `channel_type` (`D` direct, `G` group, `O`/`P` channels) and `sender_name`. The
  bot also receives its own posts, `post_edited`, `post_deleted`, `typing`, `status_change`,
  `channel_updated` and `read_receipts_updated`.
- **Rendering.** Bold, italics, strike, inline code, fenced code with a language, ordered and
  unordered lists, tables, links and edits render correctly. `props.attachments` render with
  colour, fields and action buttons, but an action button posts to an integration URL that the
  chat server must reach; the URL is not echoed back.
- **Rate limit headers.** Responses carry `X-Ratelimit-Limit`, `X-Ratelimit-Remaining` and
  `X-Ratelimit-Reset` (seconds). The limits were not stress-tested: on the tested gateway 10
  rate-limit or IP violations in 5 minutes soft-suspend the bot for 15 minutes, and 3 soft
  suspensions in an hour suspend it until an administrator unlocks it.
- **Errors.** 401 means a bad or disabled token or a disabled bot; 403 means a missing
  capability (`api.bot.endpoint_not_allowed`) or permission.

## Decision

1. **One transport interface.** `internal/alerts` gets a `messenger` interface (send, edit,
   delete, typing, render, limits) with string chat and message IDs. Telegram implements it by
   wrapping the existing client without changing behaviour; the Mattermost-compatible client
   is the second implementation. Code that sends (alert delivery, test message, assistant
   answers and progress, proposals, security notices) goes through the interface. Incoming
   handling stays per channel: Telegram keeps `getUpdates`; the Mattermost-compatible bot reads
   the WebSocket.
2. **Neutral message format.** The existing format functions keep producing the restricted
   Telegram HTML subset (`b`, `i`, `u`, `s`, `code`, `pre`, `a href`, `blockquote`). The
   Mattermost-compatible messenger converts that subset to Markdown, escaping Markdown
   characters in text. Assistant answers, which start as Markdown, are posted as Markdown
   (tables kept) and split under the 16383-character post limit, so they are not converted
   twice.
3. **Two URLs and automatic delivery.** Per cluster: *API URL* (REST base; the bot gateway where
   the platform has one, otherwise the chat server) and optional *WebSocket URL* (the chat server;
   empty derives it from the API URL: `https`→`wss` + `/api/v4/websocket`, so most deployments
   only need *API URL*). The token is stored encrypted like the Telegram token (`tokenRecord`, own
   AAD) and never returned to the browser. *Channel ID* is optional: a cluster with API URL +
   token and no alert channel runs in direct-message-only mode (pairing, private assistant,
   one-time Secret links and security notices work; cluster alerts are not posted there and channel
   messages stay silent). Alert `delivery` defaults to empty (automatic: alerts go to every channel
   configured for the cluster); an explicit `telegram`, `mattermost` or `both` restricts or fixes
   it (super-admin only).
4. **Conversations follow replies.** The parent of an incoming post is `root_id`, else
   `reply_to_id`, else `props.reply_post.id`. A reply to a bot message continues that
   conversation, as in Telegram. When k9w answers it sets `root_id` to the asking post, which
   is a thread on Mattermost and a quoted reply on platforms like the tested one.
5. **No buttons.** Telegram inline buttons become text: URL buttons become Markdown links;
   callback buttons become reply commands (`ask`, `ack`, `new`, `help`, `pair CODE`,
   `secret ns/name`, a six-digit code) that the user sends as a reply or a DM. AI proposals are
   confirmed only through the k9w link, as in a not-linked Telegram group.
6. **Who may talk to the bot.** Questions are accepted in the configured alert channel of a
   cluster (from any member, same rules and limits as a Telegram group) and in direct messages
   from accounts paired with k9w. Others get one short "not linked / not paired" reply, rate
   limited. The bot ignores its own posts and posts of other bots.
7. **Pairing and security notices.** A k9w account may pair one Telegram account and one
   Mattermost-compatible account, independently. The pairing code from Profile is sent to the
   bot in a DM (`pair CODE`) and confirmed in k9w, as for Telegram. Security notices go to every
   paired private chat.
8. **Secrets never in this channel.** Secret values are only shown on the one-time k9w link
   page. The "values in chat" option is ignored for this channel, and no message to it may
   contain Secret data, OTP seeds or tokens. Six-digit OTP codes that users send are accepted
   as for Telegram.
9. **Limits and suspension.** One token bucket per bot token, shared by all clusters and both
   kinds of call: by default 60 requests a minute with a burst of 10, and at most 20 new posts a
   minute; progress edits at most once every 10 s per message (Telegram: unchanged). A 429 waits
   for `Retry-After` / `X-Ratelimit-Reset` before any further call. Three 429s in 5 minutes, or a
   response that says the bot is suspended, stop all calls with that token for 15 minutes and
   show *suspended* in Admin; 401 and 403 are shown with their meaning (token or bot state;
   missing capability) and are not retried in a loop. Limits are configurable (Helm values).
10. **WebSocket.** Connect with the `Authorization: Bearer` header, ping every 20 s, reconnect
    with jittered exponential backoff (1 s to 2 min). Only the alerts leader replica holds the
    WebSocket, as for Telegram polling.
11. **Linking and declarative deployment config.** Both Telegram and Mattermost-compatible channels
    support both console link-code linking and declarative Helm targets:
    - *Link code (default):* one pending per-cluster code (`POST .../alerts/link-code`) is shared
      across both channels (same hashing, 10-minute expiry and wrong-try lockout). In a
      Mattermost-compatible channel the bot is a member of, `@<bot> link <CODE>` (hyphens
      tolerated) claims the code, stores the channel ID and display name from `GET /channels/{id}`,
      voids the code without touching Telegram's link, and replies once. This is the only message
      the bot handles in an unconfigured channel; everything else — including wrong or expired
      codes — stays completely silent (while counting tries). `link` in a DM replies that it must
      be sent in a channel. `DELETE .../alerts/link?channel=mattermost` unlinks the channel back to
      direct-message-only mode; a manual 26-character Channel ID remains an optional advanced field.
    - *Declarative Helm config:* `alerts.telegram.clusters.<id>.chatId` (negative int64; group
      title fetched lazily via `getChat`) and `alerts.mattermost.clusters.<id>.{apiUrl, wsUrl,
      channelId, delivery}` render into one non-secret ConfigMap (`<fullname>-alerts-config`,
      `--alerts-config` / `K9W_ALERTS_CONFIG`, tokens strictly in Secrets). Deployment values win
      over console links/configs, appear read-only (`Set in the deployment (Helm)`), and refuse
      console writes with `409 config_from_file`. If Helm sets `apiUrl` without `channelId`,
      link-code linking and unlinking remain enabled.

## Consequences

- Teams on Mattermost or on Mattermost-API platforms get alerts and the assistant in their
  own chat, including platforms with a separate REST gateway.
- Telegram behaviour is unchanged; its tests pass with only mechanical type changes.
- No interactive buttons: users type short reply commands or open k9w.
- Everything the bot sends may be read by the bot owner in the platform's message log, so the
  channel never carries Secret values; it is as private as the alert channel itself.
- Strict default limits make progress updates in this channel coarser than in Telegram.
