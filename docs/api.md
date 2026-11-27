# w9s API contract

> Sections 6 and 7 of the kickoff prompt, verbatim. This file is the contract between
> backend and frontend. Do not change behaviour without updating this file in the same commit.
> Points the original text left open are settled in the appendix at the end.

## 6. HTTP API contract

All responses are JSON. All state-changing requests require the session cookie **and**
an `X-CSRF-Token` header. Errors use `{ "error": { "code": "...", "message": "..." } }`.
Kubernetes errors are passed through with their HTTP status (403 stays 403).

| Method | Path | Purpose |
|---|---|---|
| POST | `/api/auth/login` | `{username, password}` → `{next: "totp" \| "enroll_totp" \| "done"}` |
| POST | `/api/auth/totp` | `{code}` or `{recoveryCode}` → session established |
| POST | `/api/auth/totp/enroll` | start enrollment → `{secret, otpauthUrl}`; confirm with `{code}` → `{recoveryCodes}` |
| POST | `/api/auth/stepup` | `{code}` → refreshes the "recently verified" timestamp |
| POST | `/api/auth/logout` | end this session |
| POST | `/api/auth/logout-all` | invalidate every session of the user |
| GET | `/api/me` | `{username, groups, features, csrfToken}` |
| GET | `/api/resources` | API discovery: group, version, resource, kind, shortNames, namespaced, verbs |
| GET | `/api/namespaces` | namespace names the user can list |
| GET | `/api/object/{group}/{version}/{resource}/{ns}/{name}` | full object as YAML (`?format=yaml`) or JSON |
| GET | `/api/describe/...` | describe-style text (object + related events) |
| PUT | `/api/object/...` | apply edited YAML (server-side apply, field manager `w9s`) |
| DELETE | `/api/object/...` | delete; body `{gracePeriodSeconds?, force?}` |
| POST | `/api/scale/...` | `{replicas}` |
| POST | `/api/restart/...` | rollout restart (patch the pod-template annotation) |
| GET | `/healthz`, `/readyz` | unauthenticated, no information leak |

Use `_` as the path placeholder for the core group and for cluster-scoped namespace.

## 7. WebSocket protocol

One socket per browser tab at `/ws`. JSON text frames, except terminal data which uses
binary frames. Every client message has an `id` chosen by the client; the server echoes
it on all frames belonging to that stream.

Client → server:

```jsonc
{"op":"sub",   "id":"1", "gvr":"apps/v1/deployments", "ns":"default"}   // ns "" = all namespaces
{"op":"unsub", "id":"1"}
{"op":"logs",  "id":"2", "ns":"default", "pod":"x", "container":"c", "follow":true, "tailLines":200, "previous":false}
{"op":"exec",  "id":"3", "ns":"default", "pod":"x", "container":"c", "command":["sh"], "cols":120, "rows":40}
{"op":"resize","id":"3", "cols":140, "rows":50}
{"op":"close", "id":"3"}
```

Server → client:

```jsonc
{"id":"1","t":"cols","cols":[{"name":"NAME","priority":0}, ...]}
{"id":"1","t":"rows","rows":[{"uid":"...","ns":"...","name":"...","cells":[...]}], "more":true}
{"id":"1","t":"diff","add":[...],"upd":[...],"del":["uid", ...]}
{"id":"1","t":"err","code":403,"message":"..."}
{"id":"2","t":"log","lines":["...", "..."]}
{"id":"3","t":"exit","code":0}
```

Requirements:

- Reject the upgrade unless the `Origin` header exactly matches the configured external
  URL. This prevents cross-site WebSocket hijacking and is mandatory.
- Authenticate the upgrade with the session cookie; re-check session validity every 60 s
  and close the socket when the session ends.
- On watch failure (410 Gone, network), re-list and send a fresh `cols` + `rows`
  snapshot; the client replaces the table.
- Server ping every 30 s; close idle exec sessions after the configured timeout.
- Limit concurrent subscriptions (default 8) and exec sessions (default 2) per connection.

---

## Appendix A. Clarifications

These settle points the text above leaves open. They are part of the contract.
See `docs/decisions/0001-contract-clarifications.md`.

### A.1 HTTP response shapes

```jsonc
// GET /api/me
{"username":"dev","groups":[],"features":{"readOnly":true,"exec":false,"secretReveal":false,"portForward":false},"csrfToken":"..."}

// GET /api/namespaces
{"namespaces":["default","kube-system"]}

// GET /api/resources
{"resources":[{"group":"apps","version":"v1","resource":"deployments","kind":"Deployment","shortNames":["deploy"],"namespaced":true,"verbs":["get","list","watch"]}]}
```

- `group` is `""` for the core group in JSON bodies. `_` is used only inside URL paths.
- In dev mode (`--dev-kubeconfig`) `/api/me` returns `username: "dev"` and `groups: []`;
  requests use the kubeconfig identity and are not impersonated.

### A.2 WebSocket

- `gvr` is `<group>/<version>/<resource>`. For the core group the group segment is left
  out: `v1/pods`. The server also accepts `_/v1/pods`. Clients send `v1/pods`.
- `cols` entries carry `name` and `priority` (from the Table API column definition) and
  may carry `type`. Clients ignore fields they do not know.
- `rows[].cells` are the Table API cell values, unchanged, in the same order as `cols`.
  `ns` is `""` for cluster-scoped objects.
- `rows.more` is `true` while further pages of the initial list follow. It is `false` or
  absent on the last page. A list with no objects still sends one `rows` frame with
  `"rows":[]`.
- A `cols` frame for an `id` that already has a table means a fresh snapshot: the client
  drops all rows for that `id` and rebuilds from the `rows` frames that follow.
- Entries in `diff.add` and `diff.upd` have the same shape as entries in `rows`.
  `diff.del` holds UIDs. Empty arrays may be omitted.
- An `err` frame ends the stream for that `id`. The server has already released the
  subscription; the client may send a new `sub`.
- A client message that cannot be parsed, or that has no `id`, gets
  `{"id":"","t":"err","code":400,"message":"..."}`.

---

## Appendix B. Extensions for M1–M3

Added after M0. Same standing as the rest of this file.
See `docs/decisions/0002-m1-m3-contract.md`.

### B.1 `/api/me`

```jsonc
{"username":"quan","groups":["w9s:admin"],"features":{...},"csrfToken":"...",
 "mode":"dev" | "local",          // dev = no login; local = login with local accounts (also in-cluster)
 "cluster":"kind-w9s-dev",        // kubeconfig context when started from a kubeconfig, "in-cluster" otherwise
 "version":"v0.1.0",              // w9s version
 "k8sVersion":"v1.34.0",
 "stepUpValidUntil":"2026-01-01T00:00:00Z"}   // absent when no recent step-up; absent in dev
```

Without a full session `/api/me` answers `401` with `error.code` one of
`unauthenticated` (show login), `totp_required`, `enroll_required`.

### B.2 Authentication requests

- `POST /api/auth/login`, `/api/auth/totp` and `/api/auth/totp/enroll` run before a full
  session exists, so they cannot carry a CSRF token. They require instead an `Origin`
  header equal to the external URL. Every other non-GET request needs `X-CSRF-Token`.
- `POST /api/auth/totp/enroll` with body `{}` starts enrollment and returns
  `{secret, otpauthUrl}`; with `{code}` it confirms and returns `{recoveryCodes}`.
  A session is established on confirmation.
- Failed login: `401`, code `invalid_credentials`, same body for unknown user and wrong
  password. Rate limit or lockout: `429`, code `rate_limited`, with a `Retry-After` header.
- A disabled feature answers `403`, code `feature_disabled`. A missing step-up answers
  `401`, code `stepup_required`. In dev mode there is no step-up; the feature flag alone decides.

### B.3 Object paths

`{group}/{version}/{resource}/{ns}/{name}` with `_` for the core group and for the
namespace of cluster-scoped objects, e.g. `/api/object/_/v1/pods/default/web-0`,
`/api/object/_/v1/nodes/_/node-1`.

```jsonc
// GET /api/object/...?format=yaml
{"yaml":"apiVersion: v1\n...", "masked":true}   // masked is true when Secret values were hidden
// GET /api/object/...            (format=json, the default)
{"object":{...}, "masked":false}
// GET /api/describe/...
{"text":"Name:  web-0\n..."}
```

- `metadata.managedFields` is always removed.
- For `v1/secrets` every value in `data` and `stringData` is replaced by `"********"` and
  the `kubectl.kubernetes.io/last-applied-configuration` annotation is removed. The same
  masking applies inside describe output. Revealing is M3 and is not available.

### B.4 WebSocket additions

```jsonc
// sub: optional selectors, used for drill-down (deployment -> its pods)
{"op":"sub","id":"1","gvr":"v1/pods","ns":"default","labelSelector":"app=web","fieldSelector":"spec.nodeName=n1"}
// logs: optional extras
{"op":"logs","id":"2","ns":"default","pod":"x","container":"c","follow":true,"tailLines":200,"previous":false,"timestamps":false,"sinceSeconds":0}
// server -> client, end of a log stream (not following, or the container ended)
{"id":"2","t":"end"}
// err may carry a machine-readable reason
{"id":"3","t":"err","code":401,"reason":"stepup_required","message":"..."}
```

- `container` may be empty on `logs` and `exec` when the pod has exactly one container.
- `close` ends a `logs` or `exec` stream; the server sends nothing further for that `id`.
- `logs` streams count against the subscription limit. `exec` has its own limit.
- `exec` reasons on `err`: `feature_disabled` (403), `stepup_required` (401).

**Binary frames (terminal data).** Layout: one byte `N` (1–255), then `N` bytes of stream
`id` (ASCII), then the payload. Client → server payload is stdin. Server → client payload
is terminal output (stdout and stderr merged; exec always allocates a TTY). `resize` and
`close` stay JSON text frames. When the process ends the server sends
`{"id":"3","t":"exit","code":<n>}`.

### B.5 Sessions, step-up and remaining error codes

- **Activity.** Only HTTP requests carrying the session cookie count as activity for the
  idle timeout; WebSocket traffic does not. While the user is active (keyboard or pointer
  input, terminal typing included) the client sends `GET /api/me` at most once per minute.
  It sends nothing on a timer while idle.
- **Session end.** The server re-checks each WebSocket every 60 s and closes it with status
  `1008` and reason `session ended` after logout, logout-all, a disabled, deleted or
  regrouped account, or the idle or absolute timeout. The client then calls `/api/me` and
  routes by its answer; it reconnects only after `/api/me` returns `200`.
- A refused `/ws` upgrade answers with the same `{"error":{"code"}}` body as `/api/me`.
- **Step-up.** `POST /api/auth/stepup {code}` → `{stepUpValidUntil}`. A TOTP code at login
  or at enrollment counts as a step-up; a recovery code does not. A step-up applies to
  WebSockets that are already open: the client re-sends `exec` on the same socket.
- **Other auth responses.** `POST /api/auth/totp` → `{next:"done"}`; `logout` and
  `logout-all` → `{}`. Auth POSTs require `Content-Type: application/json`.
- **Other error codes.** `403 invalid_origin`, `403 csrf_failed`, `403 forbidden` (the
  account has a group outside the allowlist; `/api/me` answers this too, and the client
  shows a message, not the login form), `403 totp_not_enrolled`, `409 already_enrolled`,
  `503 auth_unavailable`, `400 bad_request`, `413 body_too_large`,
  `415 unsupported_media_type`. `429 rate_limited` is also returned when the
  password-hash queue is full.
- **Stream errors.** `exec` idle timeout: `err` 408, reason `idle_timeout`. A log stream
  that fails midway: `err` 502 (not `end`). `unsub` and `close` both end any kind of stream.
