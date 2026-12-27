# k9w API contract

> Sections 6 and 7 of the kickoff prompt, verbatim. This file is the contract between
> backend and frontend. Do not change behaviour without updating this file in the same commit.
> Points the original text left open are settled in the appendix at the end.

## 6. HTTP API contract

All responses are JSON. All state-changing requests require the session cookie **and**
an `X-CSRF-Token` header. Errors use `{ "error": { "code": "...", "message": "..." } }`.
While `k9w restore` writes the state ([ADR 0016](decisions/0016-backup-restore.md)), every request but
`/healthz` (`/readyz` included) is answered `503 restore_in_progress` with `Retry-After: 5`, for about 15 seconds;
afterwards every session has ended and the client signs in again.
If a server cannot read its keys for `--state-unreadable-after` (default 2 minutes), the same routes return `503 state_unreadable`
with `Retry-After: 5`. Retry without reloading the page or signing in again.
Kubernetes errors are passed through with their HTTP status (403 stays 403).

| Method | Path | Purpose |
|---|---|---|
| POST | `/api/auth/login` | `{username, password}` → `{next: "change_password" \| "totp" \| "enroll_totp" \| "done", methods?}` (`totp`: give the second factor; `enroll_totp`: enroll one; B.10) |
| POST | `/api/auth/totp` | `{code}` or `{recoveryCode}` → session established |
| POST | `/api/auth/totp/enroll` | start enrollment → `{secret, otpauthUrl, passwordRequired}`; confirm with `{code}` (and `{password}` when required) → `{recoveryCodes}` |
| POST | `/api/auth/totp/change/begin`, `.../finish` | add or replace an authenticator app for an enrolled account (B.2) |
| POST | `/api/auth/totp/remove` | remove the authenticator app when a passkey that can step up remains (B.2) |
| POST | `/api/auth/recovery-codes` | replace all 10 recovery codes (B.2) |
| GET | `/api/auth/activity` | the signed-in account's own audit activity (B.8) |
| GET | `/api/auth/stats` | the signed-in account's own activity statistics over `24h`, `7d` or `30d` (B.8) |
| POST | `/api/auth/stepup` | `{code}` → new session with a fresh "recently verified" timestamp |
| GET | `/api/auth/methods` | which second factors can answer for the account (B.10) |
| POST | `/api/auth/webauthn/login/begin`, `.../finish` | second step of a sign-in with a passkey (B.10) |
| POST | `/api/auth/webauthn/stepup/begin`, `.../finish` | step-up with a passkey (B.10) |
| POST | `/api/auth/webauthn/register/begin`, `.../finish` | add a passkey, also as the first second factor (B.10) |
| GET, POST | `/api/auth/webauthn/credentials`, `.../rename`, `.../delete` | the caller's passkeys (B.10) |
| POST | `/api/auth/logout` | end this session |
| POST | `/api/auth/logout-all` | invalidate every session of the user |
| GET | `/api/session` | `{authenticated: true}`, or `{authenticated: false, code}` with `200`: what the page asks first, so that a sign-in screen logs no `401` |
| GET | `/api/me` | `{username, groups, features, csrfToken, expiresAt, idleExpiresAt}`; `auditReads` (`"objects"` or `"all"`) while the reads of the users are recorded, left out otherwise |
| GET | `/api/resources` | API discovery: group, version, resource, kind, shortNames, namespaced, verbs |
| GET | `/api/namespaces` | namespace names the user can list |
| GET | `/api/diag` | quick cluster diagnostic for the header (Appendix H); `?ns=<namespace>` scopes pods and events |
| GET | `/api/object/{group}/{version}/{resource}/{ns}/{name}` | full object as YAML (`?format=yaml`) or JSON |
| GET | `/api/describe/...` | describe-style text (object + related events) |
| GET | `/api/xray/{group}/{version}/{resource}/{ns}[/{name}]` | related-objects tree of one object, or of every object of the resource in `ns` (`_all`: all namespaces; for a user whose roles are limited to namespaces, those namespaces, each read on its own, as the lists do). Resources: pods, services, deployments, statefulsets, daemonsets, replicasets, jobs, cronjobs (else `400`). `{"nodes":[{kind, group?, version?, resource?, ns?, name, status?, image?, restarts?, focus?, children?}], "truncated"?}`; when rooted at pods, controller owner chains (`ReplicaSet→Deployment`, `StatefulSet`, `DaemonSet`, `Job→CronJob`) sit above the pod (`focus: true` on a single target pod); every pod includes its init, regular and ephemeral containers (with state/reason, image and restart count), its `Node` (read at cluster scope once, falling back to a non-openable line without `resource` if forbidden), matching `Service` objects in the same namespace, and spec-only references (`ServiceAccount`, `ConfigMap`, `Secret`, `PersistentVolumeClaim`, never read); a related list the user may not read is a node of kind `Note`; protected namespaces are refused in the path and left out of `_all` |
| PUT | `/api/object/...` | replace the object with the edited YAML (field manager `k9w`) |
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
{"op":"debug", "id":"4", "mode":"ephemeral", "ns":"default", "pod":"x", "image":"busybox:1.36", "profile":"general", "target":"c", "command":["sh"], "cols":120, "rows":40}
{"op":"resize","id":"3", "cols":140, "rows":50}
{"op":"close", "id":"3"}
```

Server → client:

```jsonc
{"id":"1","t":"cols","cols":[{"name":"NAME","priority":0}, ...]}
{"id":"1","t":"rows","rows":[{"uid":"...","ns":"...","name":"...","cells":[...]}], "more":true}
{"id":"1","t":"diff","add":[...],"upd":[...],"del":["uid", ...]}
{"id":"1","t":"stale","code":502,"message":"..."}
{"id":"1","t":"err","code":403,"message":"..."}
{"id":"2","t":"log","lines":["...", "..."]}
{"id":"3","t":"exit","code":0}
{"id":"4","t":"debugStatus","text":"pulling image busybox:1.36"}
{"id":"4","t":"debugReady","ns":"default","pod":"x","container":"debugger-ab12c"}
{"id":"4","t":"term","session":"q2N4b3BxcnN0dXZ3eHl6MA","cluster":"default","ns":"default","pod":"x","container":"debugger-ab12c"}
```

Requirements:

- Reject the upgrade unless the `Origin` header exactly matches the configured external
  URL. This prevents cross-site WebSocket hijacking and is mandatory.
- Authenticate the upgrade with the session cookie; re-check session validity every 60 s
  and close the socket when the session ends.
- On watch failure (410 Gone, network), re-list and send a fresh `cols` + `rows`
  snapshot; the client replaces the table.
- Server ping every 30 s; close idle exec sessions after the configured timeout, and every
  exec session after the maximum lifetime.
- Check open watches, log follows and exec sessions against RBAC again, every 60 s by default.
- Limit concurrent subscriptions (default 12; log streams count too and may go 20 past it,
  [ADR 0011](decisions/0011-aggregated-logs.md)) and exec sessions (default 2) per connection, and exec sessions per user (default 8).
- Limit open connections: 16 per user and 256 per process. An upgrade over a limit is
  `429 too_many_connections` (the client retries with backoff); during shutdown it is
  `503 shutting_down`.
- Limit open watches, those lingering after their last subscriber included: 64 per user
  and 512 per process. The longest-idle lingering watch is closed to make room; when all
  are in use the `sub` gets an `err` frame with code 429 and reason `too_many_watches`. A
  watch released before its first list completes is closed at once.
- Limit `sub` and `logs` messages per user, all their connections together, to a burst of
  50, then 10 per second: `err` frame with code 429 and reason `rate_limited`. The web client
  sends a refused table `sub` again after 1, 2, 4 and 8 s, and shows the error only when the
  last one is refused too.

---

## Appendix A. Clarifications

These settle points the text above leaves open. They are part of the contract.
See `docs/decisions/0001-contract-clarifications.md`.

### A.1 HTTP response shapes

```jsonc
// GET /api/me
{"username":"dev","groups":[],"features":{"readOnly":true,"exec":false,"secretReveal":false,"portForward":false,"ai":false,"rightsizing":true,"trafficmap":false,"debug":{"enabled":false,"node":false,"images":[{"image":"busybox:1.36","description":"basic shell tools"},{"image":"nicolaka/netshoot:v0.13","description":"network troubleshooting"},{"image":"alpine:3.21","description":"apk package manager"}],"profiles":["general","baseline","restricted","netadmin"]}},"csrfToken":"..."}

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
- Entries in `rows`, `diff.add` and `diff.upd` may carry `ageMs` (milliseconds elapsed on
  the server since the row's Table API cells were received, omitted when under 1 s), for
  cached snapshot rows and metrics/volume column updates that reuse earlier Table cells.
  A `rows` or `diff` frame held back during paced replay for at least 1 s may also carry a
  top-level `ageMs` with that extra wait; clients add the two to place live `AGE` and
  `LAST SEEN` cells (`receivedAt = now - frame.ageMs - row.ageMs`).
- Rows of `batch/v1/jobs` carry `ctl`, the UID of their controlling owner, when they have one (the
  Jobs of a CronJob).
- `rows.more` is `true` while further pages of the initial list follow. It is `false` or
  absent on the last page. A list with no objects still sends one `rows` frame with
  `"rows":[]`.
- A `cols` frame for an `id` that already has a table means a fresh snapshot: the client
  drops all rows for that `id` and rebuilds from the `rows` frames that follow.
- Entries in `diff.add` and `diff.upd` have the same shape as entries in `rows`.
  `diff.del` holds UIDs. Empty arrays may be omitted.
- A change of many rows (a metrics poll of a big table) arrives as several `diff` frames
  in a row, each with at most 500 rows and about 512 KiB. A UID is in only one of them,
  so a client applies each frame as it comes.
- A `stale` frame says the table is not being updated: the API server does not answer (or a
  first page is more than 10 s late). The subscription stays, the server keeps trying (every
  few seconds once it has listed, which it then never gives up), and the next `cols` frame
  starts a fresh snapshot.
- An `err` frame ends the stream for that `id`. The server has already released the
  subscription; the client may send a new `sub`.
- A client message that cannot be parsed, or that has no `id`, gets
  `{"id":"","t":"err","code":400,"message":"..."}`.

---

## Appendix B. Extensions for M1–M3

Added after M0. Same standing as the rest of this file.
See `docs/decisions/0002-m1-m3-contract.md`.

### B.1 `/api/me`

`GET /api/session` (no session needed) answers `200` with `{"authenticated": true}`, or
`{"authenticated": false, "code": "..."}` where `code` is what `/api/me` would answer with `401`.
Refusals that are not about signing in keep their status.

```jsonc
{"username":"quan","groups":["k9w:super-admin"],"features":{...},"csrfToken":"...",
 "mode":"dev" | "local",          // dev = no login; local = login with local accounts (also in-cluster)
 "inCluster":true,                // only in-cluster: settings and groups are the Helm chart's (B.7, B.9)
 "cluster":"kind-k9w-dev",        // display name of the cluster the request is for: the kubeconfig context
                                  // ("in-cluster" otherwise) for the primary one, see Appendix G
 "clusterId":"default",           // id of that cluster (Appendix G)
 "version":"v0.1.0",              // k9w version
 "k8sVersion":"v1.34.0",
 "stepUpValidUntil":"2026-01-01T00:00:00Z",   // absent when no recent step-up; absent in dev
 "expiresAt":"2026-01-01T12:00:00Z",         // absolute end of the session; absent in dev
 "idleExpiresAt":"2026-01-01T12:00:00Z",    // end if the user stays idle, never after expiresAt; absent in dev
 "terminal":{"maxSessions":8,"fileMaxBytes":20971520}}  // live terminal limits (Appendix Q)
```

Without a full session `/api/me` answers `401` with `error.code` one of
`unauthenticated` (show login), `password_change_required`, `totp_required`, `enroll_required`.
(`totp_required` and `enroll_required` mean that a second factor, TOTP or passkey, must be
given or enrolled; the codes keep their older names.)

#### UI preferences: `/api/me/prefs`

The signed-in account's UI preferences, so that they follow it to any browser (`internal/prefs`;
Secret `k9w-prefs` in a cluster, `prefs.json` next to the users file in local mode).

- `GET /api/me/prefs` → `{"prefs":{"k9w.theme":"dracula",...},"saved":true}`. `saved` is false
  until the account first stored some.
- `PUT /api/me/prefs` `{"prefs":{...}}` → `204`. Replaces the whole document; a key left out is
  back at its default. Needs the CSRF token and a same-origin request like every other write.
  Only these keys (the browser's localStorage keys) are taken, each with a checked value:
  `k9w.theme` (a theme id or `auto`), `k9w.theme.auto` (`{"dark":id,"light":id}`),
  `k9w.text.wrap` and `k9w.guide.seen` (`"1"`), `k9w.vim` (`"0"` to disable Vim keybindings in the YAML editor), `k9w.aiDockWidth` and `k9w.adminSideWidth`
  (a fraction 0.05–0.95), `k9w.overview.sizes` (per layout, per border, a fraction),
  `k9w.ai.model`, `k9w.ai.language` (a supported language code or `"auto"`, the default, which follows the question's language), `k9w.timezone` (`"browser"` or an IANA timezone name; `"Local"` and empty
  refused; absent follows the server) and `k9w.start` (an internal `/ns/...` or `/c/...` route
  of at most 512 bytes, without `//`, `\`, `#`, control characters or raw/percent-encoded `.`
  or `..` path segments; absent opens the overview). Anything else is `400 invalid_prefs`; at
  most 8 KiB per account (`413 too_large` for a larger body).
- Dev mode has no accounts: both answer `501 prefs_unavailable`, and the browser keeps its own.
  So does a cluster whose pod could not read `k9w-prefs` at start. A store that cannot be
  read or written answers `503 unavailable`.

The browser applies the server's document after sign-in (the server's wins; when it has
none, the browser's current values are uploaded once), keeps localStorage as a cache so that
the theme paints before sign-in, and sends a change one second after the last one.

### B.2 Authentication requests

- `POST /api/auth/login`, `/api/auth/totp`, `/api/auth/totp/enroll`,
  `/api/auth/webauthn/login/*` and, for an account without a second factor,
  `/api/auth/webauthn/register/*` run before a full session can exist, so they cannot carry a
  CSRF token. They require instead an `Origin` header equal to the external URL. Every other
  non-GET request needs `X-CSRF-Token`.
- `POST /api/auth/totp/enroll` with body `{}` starts enrollment and returns
  `{secret, otpauthUrl, passwordRequired}`; with `{code}` it confirms and returns
  `{recoveryCodes}`. A session is established on confirmation.
- `POST /api/auth/totp/enroll` answers `409 already_enrolled` for an account that has any
  second factor, a passkey included.
- `passwordRequired` is true when the caller already has a full session (an account that
  predates the mandatory second factor). Confirming then needs `{code, password}` with the
  current password: without it the answer is `400 bad_request`, a wrong one is
  `401 invalid_credentials` and counts toward the session's counter (the fifth failure ends
  the session: `401 unauthenticated`); it never makes the account wait. Success ends
  every other session of the account; the answer carries the caller's new cookie.
- **Self-service authenticator and recovery codes** ([ADR 0024](decisions/0024-self-service-factors.md)):
  all four routes require a full session, `X-CSRF-Token`, a matching `Origin` when present,
  per-address rate limits and a step-up within 5 minutes (`401 stepup_required` otherwise; a
  recovery-code login is never a step-up). Bodies are JSON, at most 4 KiB, with no unknown
  fields; responses carry `Cache-Control: no-store`.
  - `POST /api/auth/totp/change/begin` `{}` → `{secret, otpauthUrl, pending}`. `pending` is a
    10-minute sealed token bound to the account, session epoch, login and current TOTP state
    (so a fresh step-up between `begin` and `finish` keeps it usable).
  - `POST /api/auth/totp/change/finish` `{pending, code}` → `{}`. Single use; verifies `code`
    under the session's failure budget (five failures end the session without locking the
    account) and preserves recovery codes. Adding TOTP (for a passkey-only account) keeps other
    sessions; replacing an existing TOTP raises `SessionEpoch`, ends every other session, sets
    a new session cookie (fetch the new CSRF token from `/api/me`) and invalidates any open
    Telegram OTP window or pending Secret link. Errors: `400 bad_request`,
    `401 pending_expired` (invalid, tampered, wrong account/login/epoch, expired or already
    used), `401 invalid_credentials` (wrong code). Audited as `totp_enroll` with
    `step=added|replaced`.
  - `POST /api/auth/totp/remove` `{}` → `{}`. Removes TOTP, preserves recovery codes, raises
    `SessionEpoch`, ends every other session, sets a new session cookie and invalidates any
    open Telegram OTP window or pending Secret link. Returns `403 totp_not_enrolled` if TOTP is
    not enabled, and `409 last_factor` unless at least one passkey usable on this host remains.
    Audited as `totp_enroll` with `step=removed`.
  - `POST /api/auth/recovery-codes` `{}` → `{recoveryCodes}`. Requires an existing second
    factor (`401 enroll_required` otherwise), replaces all recovery codes with 10 fresh ones
    (old codes stop working immediately), returns them once and keeps all sessions open.
    Audited as `recovery_codes_renew`.
- Failed login: `401`, code `invalid_credentials`, same body for unknown user and wrong
  password. Refusals carry a `Retry-After` header: `429 locked` (a wait of the name, of the
  name with this address, or of this known device), `429 rate_limited` (the limit per client
  address), `503 busy` (too many passwords wait to be hashed). They are the same for names
  that are not accounts. See [security.md](security.md#rate-limiting-and-lockout).
- The answer of the step that completes a sign-in (`/api/auth/login` when no second factor
  follows, `/api/auth/totp`, `/api/auth/totp/enroll`, the passkey `login/finish` and
  `register/finish`) carries `recentFailures: {count, last}` when the account had failed
  sign-ins since its previous one (`last` is RFC 3339). A sign-in with a second factor also
  sets the known-device cookie `__Host-k9w-device` (`__Secure-k9w-device` under a base path).
- Step-up and `POST /api/auth/password` from a session: a wrong code or password answers
  `401 invalid_credentials`; the fifth ends the session (`401 unauthenticated`).
- A disabled feature answers `403`, code `feature_disabled`. A missing step-up answers
  `401`, code `stepup_required`. In dev mode there is no step-up; the feature flag alone decides.

- `POST /api/auth/enroll-link` with `{token}` answers `{username, expiresAt}` for a live
  enrollment link and leaves it unused. With `{token, password}` it uses the link up, sets the
  password and answers like a sign-in: `{next: "totp" | "enroll_totp", methods}` with the
  limited cookie. No session or CSRF token; the `Origin` header must equal the external URL;
  limited per address. A link that is unknown, used, replaced, expired or of a disabled account
  is `403 invalid_link`; a password outside the policy is `400 weak_password` and keeps the link.
- `GET /api/auth/sessions` → `{sessions: [{id, current, createdAt, lastSeenAt, expiresAt,
  address, agent}], idleSeconds}`: the caller's logins, the current one first.
  `POST /api/auth/sessions/revoke` with `{id}` (`X-CSRF-Token`) ends one of them:
  `404 session_not_found`, `409 current_session` (use `logout`), `503 session_not_ended` when it
  could not be recorded.
- Login answers `next: "change_password"` for an account with a temporary password. The
  cookie is then a limited stage: only `POST /api/auth/password` works (Origin check, no CSRF
  token) and every other route answers `401 password_change_required`. It takes `{current,
  new}` and answers `{next: "totp" | "enroll_totp", methods?}`; a `new` equal to `current` is
  `400 same_password`.
- `POST /api/auth/password` with `{current, new}` changes the caller's password (full
  session, `X-CSRF-Token`). A wrong `current` is `401 invalid_credentials` and counts toward
  the rate limit and lockout; a `new` outside the policy is `400 weak_password`, the same as
  `current` is `400 same_password`. Success ends every session of the account, this one
  too: the answer clears the cookie.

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
  masking applies inside describe output. Revealing is a separate, gated request (Appendix D.2).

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
- `labelSelector` and `fieldSelector` are passed to the API server as they are. k9w refuses
  one longer than 1024 characters or with control characters (`err` 400, `invalid or too long
  selector`); a syntax error is the API server's `err` 400.
- `logs` streams count against the subscription limit and may go 20 past it: by default a
  connection holds at most 12 table and stats subscriptions, and at most 32 subscriptions and
  log streams together (`err` 429 `too many subscriptions on this connection`). `exec` has its
  own limit.
- There is no operation for the logs of several pods: the aggregated view opens one `logs`
  stream per container, each checked like any other.
- `exec` (and `debug`) reasons on `err`: `feature_disabled` (403), `stepup_required` (401),
  `too_many_terminals` (429, "at most N terminals at once; close one": N is `terminal-max-sessions`,
  counted per user over all their connections, shells and debug sessions together; one connection may
  hold all of them); for a running one `idle_timeout` and `max_lifetime` (408). A ready one gets a
  `term` frame (Appendix Q).
- An open `exec` gets `err` 403 with reason `feature_disabled` when shells are switched off in the admin console.
- Open watches, `logs` and `exec` get `err` 403 with reason `access_removed` when the cluster
  no longer allows them, or `access_unverified` when it gave no answer several times.
- One stdin frame holds at most 32 KiB. A larger one is dropped, with an `err` of id `""` and
  code 413; split a paste into several frames. A frame over the general limit (68 KiB) still
  closes the socket.

**Binary frames (terminal data).** Layout: one byte `N` (1–255), then `N` bytes of stream
`id` (ASCII), then the payload. Client → server payload is stdin. Server → client payload
is terminal output (stdout and stderr merged; exec always allocates a TTY). `resize` and
`close` stay JSON text frames. When the process ends the server sends
`{"id":"3","t":"exit","code":<n>}`.

### B.5 Sessions, step-up and remaining error codes

- **Activity.** Only HTTP requests carrying the session cookie count as activity for the
  idle timeout; WebSocket traffic and the `/ws` upgrade do not, and neither does a request
  with the header `X-K9w-Background` (any value). The client sets it on what it sends by
  itself: `/api/me` before a reconnect, and the containers view's re-reads after a watch
  change. The header only withholds the extension; it grants nothing. While the user is active (keyboard or pointer
  input, terminal typing included) the client sends `GET /api/me` at most once per minute.
  It sends nothing on a timer while idle.
- **Session end.** The server re-checks each WebSocket every 60 s and closes it with status
  `1008` and reason `session ended` after logout, logout-all, a disabled, deleted or
  regrouped account, or the idle or absolute timeout. A logout, a password or passkey change
  and a change to users or groups are applied to the open sockets of that replica at once. The client then calls `/api/me` and
  routes by its answer; it reconnects only after `/api/me` returns `200`.
- A refused `/ws` upgrade answers with the same `{"error":{"code"}}` body as `/api/me`.
- **Step-up.** `POST /api/auth/stepup {code}` → `{stepUpValidUntil}`; with a passkey, the
  routes of B.10. A TOTP code or a passkey at login or at enrollment counts as a step-up; a
  recovery code does not. A successful step-up
  replaces the session: the answer sets a new cookie and the old one is revoked (the
  absolute timeout does not move). The client then fetches the new CSRF token with
  `GET /api/me` and opens a new WebSocket before it re-sends `exec`. A WebSocket opened
  before the step-up never gains it: its open streams and subscriptions stay, and asking it
  for anything new closes it (`1008`), so the client replaces it first. Other
  tabs of the browser fetch the new token after a `403 csrf_failed` and retry once. If
  the server cannot record the revocation (table full), it ends all other sessions of
  the account instead.
- **Other auth responses.** `POST /api/auth/totp` → `{next:"done"}`; `logout` and
  `logout-all` → `{}`. Auth POSTs require `Content-Type: application/json`.
- **Same origin.** Every `/api` request is refused with `403 invalid_origin` when it has
  an `Origin` header other than the external origin, or a `Sec-Fetch-Site` header other
  than `same-origin` or `none`. Requests without these headers (curl, same-origin `GET`)
  pass this check.
- **Other error codes.** `403 invalid_origin`, `403 csrf_failed`, `403 forbidden` (the
  account has a group outside the allowlist; `/api/me` answers this too, and the client
  shows a message, not the login form), `403 totp_not_enrolled` (a code for an account
  without TOTP), `409 already_enrolled`,
  `503 auth_unavailable`, `507 state_full` (a change that would grow `k9w-users` past 1 MiB; the
  message says what to do), `400 bad_request`, `413 body_too_large`,
  `415 unsupported_media_type`. `429 rate_limited` is also returned when the
  password-hash queue is full.
- **Stream errors.** `exec` idle timeout: `err` 408, reason `idle_timeout`; maximum lifetime:
  `err` 408, reason `max_lifetime`. A log stream
  that fails midway: `err` 502 (not `end`). `unsub` and `close` both end any kind of stream.

---

### B.6 Account administration

Local and in-cluster mode (not dev mode). Every route needs a full session whose groups contain `k9w:super-admin`, or a k9w cluster admin
(a `cluster-admin` row in some cluster's access table; see below) (else `403 admin_required`). Changes also need the `Origin` (when sent), `X-CSRF-Token`,
`Content-Type: application/json` when there is a body, and a TOTP or passkey verification
within the last **5 minutes** (`401 stepup_required` otherwise; the general window is 15). An admin
cannot change their own account here (`409 self_change`), so the caller, an enabled admin,
always remains. Every change is audited with the admin as the user and the account as
the name (`user_add`, `user_groups`, `user_disable`, `user_enable`, `user_passwd`,
`user_reset_2fa`, `user_revoke_sessions`, `user_delete`).

| Method | Path | Body | Answer |
|---|---|---|---|
| GET | `/api/admin/users` | | `{users: [{username, groups, totp, passkeys, recoveryCodes, disabled, mustChangePassword?, linkExpiresAt?, suspectPasskeys?, self?}], groups: [allowlist], adminGroup}` (`totp`: enrolled; `passkeys`: how many; `linkExpiresAt`: no password yet, an enrollment link is pending or expired; `suspectPasskeys`: disabled as possible copies) |
| POST | `/api/admin/users` | `{username, groups, access?}` (`access`: `{cluster, role, namespaces}` gives the new account a row on a cluster) | `201 {user, enroll: {url, expiresAt}}`: the account has no password; `url` is the only copy of its one-time enrollment link. A `password` field is `400 password_not_accepted` |
| PATCH | `/api/admin/users/{name}` | `{groups?, disabled?}` | `{user}`; new groups or disabling end the user's sessions |
| DELETE | `/api/admin/users/{name}` | | `204` |
| POST | `/api/admin/users/{name}/reset-password` | | `{user, enroll}` as for create; the old password stops working and sessions end; the second factor stays |
| POST | `/api/admin/users/{name}/reset-2fa` | | `{user}`; TOTP, passkeys and recovery codes removed, sessions end |
| POST | `/api/admin/users/{name}/revoke-sessions` | | `{user}` |
| POST | `/api/admin/users/{name}/unlock` | | `{user}`; clears the sign-in waits of the name (every address and device). Allowed on the caller's own account. Audited as `user_unlock` |

**k9w cluster admins.** A caller that is not in `k9w:super-admin` but has a `cluster-admin` row on some clusters ([security.md](security.md#k9w-cluster-admin)) uses these routes within its clusters: `GET /api/admin/users` lists only the accounts with rights on them (no administrators) and `groups: []`, and `scope` says `{super:false, clusters:[...]}` (`{super:true}` for a super-admin); `POST` needs `access` with a `viewer` or `editor` role, listed namespaces and one of its clusters, and no `groups` (else `403 cluster_admin_required`, or `400 access_required` without `access`); the account is removed again if the row cannot be stored. Changing `groups` is refused. A name that does not exist answers `403 cluster_admin_required` like one it may not manage. The user audit line notes `cluster=<id>` for a create with `access`.

**Cluster administrators (`403 cluster_admin_required`).** A caller who is not in `k9w:super-admin` cannot create, change (groups, disable, enable), delete, reset, sign out or unlock an account that has, or would get, rights it could not give itself (for a k9w cluster admin: anything but viewer or editor rows of a user on its clusters' listed namespaces), nor change such an account through `POST /api/admin/groups/{name}/members` (one refused name refuses the whole call). What counts: [security.md](security.md#who-may-change-a-cluster-administrator). For such a caller `GET /api/admin/users` marks those accounts `locked: true`; `lockedGroups` is empty. The audit line has outcome `denied`, detail `reason=cluster_admin_required`.

The same answer, from a k9w cluster admin, for: `POST /api/admin/clusters`; `PUT /api/admin/clusters/{id}` of a cluster it does not administer, with a kubeconfig, server, credential or TLS field, or whose table adds, changes or removes anything but a `viewer` or `editor` row of an existing user in listed namespaces (never `kube-system` or a protected namespace); a new or changed row of such a table that names an administrator (a super-admin or a k9w cluster admin of any cluster) answers `403 access_names_administrator` instead; `DELETE /api/admin/clusters/{id}`; the groups routes; `PUT /api/admin/settings` that names `kubeconfig` or `context` (any value, `null` included) or changes `groups`; and `POST /api/admin/settings/confirm` of a pending change of `kubeconfig` or `context`.

**Accounts that gain rights.** `PATCH /api/admin/users/{name}`, `POST /api/admin/groups/{name}/members`, `POST /api/admin/clusters` and `PUT /api/admin/clusters/{id}` end the sessions of an account the change gives a new cluster, more than a viewer's rights on a cluster, the cluster admin role or a right only a super-admin gives, or takes out of the reach of a cluster admin who could manage it, and drop its pending enrollment link or temporary password. For each account that had not finished enrolling, or had one of those pending, the answer carries `promoted: [{username, url, expiresAt}]` with a new one-time link (the only copy; `{username, hidden: true}` when the caller may not manage the account afterwards: a super-admin resets it); `{username, failed: true}` means that could not be done and the password has to be reset. The field is left out when it is empty.

Errors: `400 invalid_username`, `400 invalid_groups` (empty, repeated, outside the
allowlist or `system:`), `404 user_not_found`, `409 user_exists`. No answer ever carries a
hash, a TOTP secret, a passkey or a recovery code. Two admins demoting each other at the same instant
could both succeed; the CLI (`k9w user`) still works then.

### B.7 Server settings

**In a cluster** with the runtime settings Secret available, `GET /api/admin/settings` includes
`"live": true`, `"readOnly": false`, `"file": "Secret k9w-settings"` and `"pending": null`.
The row's `default` is the deployment value. A runtime edit returns
`200 {restarting: false, confirmBy: null, url}` and takes effect on the serving replica and then
on its peers. Rows with `deploymentSet: true` refuse changes with `409 helm_managed` and
accept removal of stored console overrides. Rows with `readOnly: true` use Helm values. Without
the runtime settings Secret, GET returns `"readOnly": true`, `"file": ""` and `"hint"`
and the settings write routes return `409 settings_managed`. The group routes of B.9 answer
`409 groups_managed` in a cluster. `/api/me` carries `"inCluster": true`.

Local mode, same guard as B.6 (admin group; changes need the `Origin`, CSRF token, a
JSON body and a two-factor step-up within 5 minutes). The settings are an overlay of the `serve`
flags, saved in `settings.json` next to the users file (mode 0600): at start its values
are appended to the serve arguments as `--key=value`, so they win over the command line and
the environment, and `config.Load` validates them. Without a supervisor (a server started
with `--ignore-settings`) every route answers `501 settings_unavailable`.

Editable keys (anything else is `400 unknown_setting`):

| group | keys |
|---|---|
| features | `read-only`, `feature-exec`, `terminal-max-sessions`, `terminal-file-max-bytes`, `feature-secret-reveal`, `feature-port-forward`, `feature-ai` |
| sessions | `session-idle-timeout`, `session-absolute-timeout`, `exec-idle-timeout` |
| access | `groups` |
| security | `security-schedule` |
| network | `listen`, `external-url`, `trusted-proxies`, `kubeconfig`, `context` (these five need a confirmation), `log-level` (does not) |

| Method | Path | Body | Answer |
|---|---|---|---|
| GET | `/api/admin/settings` | | `{settings: [{key, group, value, default, source, confirm, kind, help, options?}], pending, file, restartedAt}` (`options` lists the only accepted values of a setting with a fixed set: today `log-level`: `debug`, `info`, `warn`, `error`; the console shows a dropdown. The server refuses any other value with `400 invalid_setting`) |
| PUT | `/api/admin/settings` | `{values: {key: "value" or null}}` | `202 {restarting: true, confirmBy: RFC3339 or null, url}` |
| POST | `/api/admin/settings/confirm` | none | `200 {}` |

- `value` is the effective value as a string (lists comma-joined, durations in Go format).
  `source` is `default`, `env`, `flag`, `helm` or `web`. In local mode `default` is
  usually the built-in value. `help` is the flag's usage text. `pending` is `null` or
  `{deadline, keys, secondsLeft}`.
- The `security-schedule` row
  uses `kind: "cron"`, `default` as the deployment schedule, and an optional RFC 3339
  `next`. The row is returned when the security check is enabled for the deployment or
  for at least one cluster. Set `"security-schedule":"off"` for manual scans only, or give five
  cron fields with an optional `CRON_TZ` prefix (UTC by default). Invalid schedules return
  `400 invalid_setting`.
- `null` removes the web value, so the flag, the environment or the default applies again.
- PUT checks the new values with `config.Load(original arguments + overlay)`:
  `400 invalid_setting` (the message names the flag). Then: `400 nothing_to_change` when
  no effective value would change; `409 groups_admin` when the allowlist lacks `k9w:super-admin`;
  `409 groups_in_use` (`group X is still used by: alice, bob`) when a user has a group the
  allowlist would drop; `400 listen_unavailable` when a changed `listen` cannot be bound (another host on the same port is allowed: the server closes its socket and opens the new one, going back if that fails);
  `400 cluster_unreachable` when a changed `kubeconfig` or `context` fails a discovery
  `ServerVersion` call within 5 s; `409 change_pending` while an earlier change awaits
  confirmation.
- On success the file is written atomically, `settings_change` is audited (name = the
  changed keys, comma-joined), and k9w restarts inside the process: the new app is built
  first, the listening socket is reused when the address is unchanged, and the old server
  drains for up to 5 s. Sessions survive, since keys and users live in the stores.
- A change to a key that needs a confirmation also saves `pending` (the previous values and a
  deadline 60 s away). The admin reaches the server at `url` (the new external URL if it
  changed) and calls `POST /api/admin/settings/confirm`: `settings_confirm` is audited,
  or `409 nothing_pending` if none is pending, or `409 confirm_expired` once the deadline has
  passed (the change is rolled back, also when the server was busy with another restart). Without a confirmation, the previous values
  come back at the deadline and k9w restarts (`settings_rollback`). The same happens at start
  if the deadline has passed; if it has not, the timer is re-armed.
- If the restart with the new values fails (building the app, or binding the address), k9w
  goes back to the previous values at once (`settings_rollback`); if nothing starts, the
  running server stays and the file is made to match it. A `settings.json` that cannot be
  read at start is moved to `settings.json.failed` and k9w starts without it.

### B.8 Audit log

Local and in-cluster mode, admin group, read only. `source` says what the routes read.

- **Local mode:** `audit.jsonl` next to the users file (rotated to `audit.jsonl.1` above
  10 MiB): `"source":"file"`.
- **In a cluster without an audit file:** the latest 5000 events the pod kept in memory:
  `"source":"memory"` with `"since"` (RFC 3339, when the pod started collecting). A restart
  clears them; the full log is the pods' standard output, and the webhook.
- **In a cluster with a file** (one replica; `--audit-file`, or a data dir): `"source":"file"`.

In a cluster every answer also has `"cluster": true`, and `"webhook"`, the host (with port) of
`--audit-webhook-url`, when one is set; never its path. With several replicas (`--replicas`)
there is no audit file (`--audit-file` is refused): every answer has `"replica"` (the pod that
answered) and `"replicas"`, and holds that pod's recent events only. Filters and paging are the
same in all cases.

| Method | Path | Answer |
|---|---|---|
| GET | `/api/admin/audit?limit=200&before=<RFC3339Nano>&user=&action=&outcome=&ip=&q=` | `{events: [{time, user, sourceIP, action, resource, namespace, name, outcome, detail?}], more, source, since?, cluster?, webhook?, replica?, replicas?}`, newest first; `limit` defaults to 200, at most 1000; `before` returns the next, older page; `user`, `action`, `outcome` and `ip` (the sourceIP) match exactly; `q` is a case-insensitive substring of user, action, resource, namespace, name or sourceIP |
| GET | `/api/admin/audit/actions` | `{actions: [...], outcomes: ["success","failure","denied","unknown","started"]}` for the filter pickers |
| GET | `/api/auth/activity?before=<RFC3339Nano>&limit=200` | `{events, more, source, since?}` for the signed-in account only (no admin group needed, `Cache-Control: no-store`). Selects events performed by the caller (`user == account`) or targeting their account (`resource == "users" && name == account`). Events older than the latest successful `user_add` for that name are hidden across all pages, and so is everything from before the account was made, also when no `user_add` is in the log read. Events performed by another actor drop `sourceIP` and `detail` while keeping the actor's `user` name. Only `before` and `limit` (default and max 200) are accepted; any other query parameter is refused with `400 bad_request`. Never returns `webhook`, `cluster`, `replica` or `replicas`. Answers `501 audit_unavailable` when no audit log is readable on this server, and `429 rate_limited` with `Retry-After` beyond 30 requests a minute per account |
| GET | `/api/auth/stats?range=24h\|7d\|30d` | `{range, step, from, to, now, points, totals, writes, source, since?, truncated?}` for the signed-in account only (no admin group needed, `Cache-Control: no-store`). Aggregates only events performed by the caller (`user == account`) since `max(rangeStart, accountCreated)` and never past the latest successful `user_add` for that name, capped at 5,000 events (`truncated: true` when hit). `range` defaults to `7d`; only `range` is accepted, and any other query parameter is refused with `400 bad_request`. Never returns `webhook`, `cluster`, `replica` or `replicas`. Shares the 30/min per-account rate limit and concurrent-read bound with `/api/auth/activity`; answers `501 audit_unavailable` when no audit log is readable |

### B.8a Statistics

Admin only (`403 admin_required` for anyone else), read only: no CSRF header and no step-up,
not audited. It works in local mode and in a cluster.

| Method | Path | Answer |
|---|---|---|
| GET | `/api/admin/stats?range=24h\|7d\|30d` | `Stats` (below); `range` defaults to `7d`; another value is `400 bad_request` |

```jsonc
{
  "range": "7d", "step": "day",          // 24h: step "hour", 24 points; 7d: 7 days; 30d: 30 days (UTC)
  "from": 1795000000, "to": 1795604800,  // unix seconds: the first point, and the end of the last
  "now": 1795600000,
  "points": [{                           // oldest first, empty steps are zeros
    "t": 1795000000,                     // the start of the hour or UTC day
    "questions": 3, "turns": 5,          // turns that began with a question / all turns
    "tokensIn": 1200, "tokensOut": 340,
    "cost": 0.0087,                      // estimate, USD (see priced)
    "p50": 2100, "p95": 5400,            // turn duration in ms, from a histogram; 0 without turns
    "outcomes": {"done": 4, "stopped": 0, "failed": 1, "limit": 0, "blocked": 0},
    "toolCalls": 9, "loginsOk": 2, "loginsFailed": 0,
    "sessions": 3,                       // the most active sessions seen in the step
    "actions": 4, "refused": 1
  }],
  "totals": {                            // the same fields for the whole range, plus
    "errorRate": 0.2,                    // failed turns / turns
    "activeSessions": 2                  // now
  },
  "top": {
    "users":  [{"name": "alice", "questions": 3, "tokensIn": 1200, "tokensOut": 340, "cost": 0.0087}],  // by tokens, at most 10, "other" last
    "models": [{"name": "provider/model", "questions": 3, "tokensIn": 1200, "tokensOut": 340, "cost": 0.0087}],
    "tools": [{"name": "get_resource", "count": 9}], "actions": [{"name": "scale", "count": 2}],
    "refused": [{"name": "forbidden", "count": 1}], "proposals": [{"name": "done", "count": 1}]
  },
  "use": {                               // time of use by user, in seconds (empty for a cluster admin)
    "users": [{"name": "alice", "seconds": 5400, "sessions": 3, "days": 2, "perSession": 1800, "perDay": 2700}],  // by time, at most 10, "other" last
    "activeUsers": 1,                    // named users with any use in the range ("other" left out)
    "seconds": 5400,                     // their total
    "avgPerUser": 5400,                  // seconds / activeUsers
    "avgPerDay": 2700                    // seconds per user and UTC day of use
  },
  "security": {                          // likely attacks and sabotage (empty for a cluster admin)
    "total": 41,
    "flagged": true,                     // an address or a user crossed a threshold in the range
    "points": [{"t": 1795000000, "kinds": {"failed_login": 3}}],  // the same steps as "points" above
    "kinds": [{"name": "failed_login", "count": 21}],             // the largest first
    "ips":   [{"name": "203.0.113.9", "count": 33, "flagged": true}],  // at most 10: flagged first, then by count, "other" last
    "users": [{"name": "alice", "count": 8, "flagged": false}]
  },
  "persisted": true,                     // false: in memory only, lost at a restart
  "store": "secret",                     // "secret" (cluster), "file" (local mode) or "memory"
  "stale": true,                         // only when the stored totals could not be read just now
  "since": 1794000000,                   // when counting started
  "priced": true, "unpricedTokens": 0,   // cost covers the models with a price; the rest is left out
  "ai": true                             // the assistant is on
}
```

Collected: assistant turns (tokens, duration, outcome `done`, `stopped`, `failed`, `limit` for a cut
off turn, `blocked` for the input guard, `policy` for a proposal refused by k9w's policy), tool calls by tool name, decisions on proposals
(`done` is confirmed, `rejected`, `expired`, `failed`), logins by outcome, the sessions in use,
audited actions by kind (apply, delete, scale, restart, exec_start, logs, secret_reveal, helm_rollback,
and the console's own changes), and refused requests (`forbidden`, `protected`, `rate_limited`,
`feature_disabled`). Never collected here (the event log below is apart): message text, prompts, object names, secrets, request bodies. Bounds: 200 users, 50
models and 40 tools (the rest is counted as `other`). `cost` is an estimate from the USD per 1M
input and output tokens the admin set per model (`priceIn`, `priceOut` of `AIConfigDoc`).
Buckets are hourly for the last 48 hours and daily before, for 90 days. In a cluster they are in
the Secret `k9w-stats`, one set of totals for all replicas; in local mode in `stats.json` next
to the users file; else in memory. The answer is the stored totals (read at most 2 seconds
before) plus what the answering process has not written yet; another replica's counts arrive
within about 30 seconds ([ADR 0015](decisions/0015-central-state.md)). `activeSessions` counts
the sessions of every replica.

#### Statistics per user and the event log

| Method | Path | Answer |
|---|---|---|
| GET | `/api/admin/stats/users?range&tz` | One row per user: last seen, use, questions, tokens, cost, sign-ins, actions, refusals, flags |
| GET | `/api/admin/stats/users/{user}?range&tz` | The row, `points` over time and the breakdowns of one user; `404 not_found` |
| GET | `/api/admin/stats/events?user&type&cluster&channel&q&after&before&limit` | What was refused, newest first. `before` (milliseconds) is the paging cursor; `limit` is 50, at most 200; `type=refusals` is all but ordinary questions. `stale: true`: some records could not be written yet. `429 busy` while two searches run |
| DELETE | `/api/admin/stats/events/{user}` | `204`; super-admin, CSRF and step-up |

The fields are in [section 10 of the plan](plans/user-statistics.md#10-contract). `question` is filled for a
super-admin only; a cluster admin gets `questionHidden: true`, and records of its clusters only.
`available: false` means the chart does not have the Secrets yet
([ADR 0031](decisions/0031-user-statistics-and-event-log.md)).

`security` counts likely attacks and deliberate sabotage, in the same buckets and the same
store. Of each event only the kind, the user name (if known) and the client address (the one of
the audit log and the rate limits: `X-Forwarded-For` only from a trusted proxy) are kept.
At most 50 addresses and 50 users per bucket; the rest is `other`.

| `kind` | What |
|---|---|
| `failed_login`, `failed_2fa` | a wrong password (also at a password change), TOTP code, recovery code or passkey |
| `lockout` | a lockout, a name's hourly cap, or a sign-in refused by a limit |
| `protected` | `403 namespace_protected`, and k9w's own objects hidden as `404` |
| `forbidden` | k9w's own role refusals (`403 forbidden`, `cluster_forbidden`, `admin_required` and the others, `access_above_ceiling`), and what the cluster refused of a write, a shell, a port forward or a pod's logs. Not a read (list, get, watch, describe) the cluster refused, a `404`, a step-up asked for, or a background `GET` |
| `feature_denied` | a switched-off feature (shell, port forward, writes, Secret reveal) |
| `csrf`, `bad_origin` | a wrong or missing CSRF token, a foreign `Origin` |
| `bad_session` | a forged cookie, or an ended or expired session used again (one cookie counts once in 10 s) |
| `ws_refused` | a WebSocket upgrade refused for its origin or session |
| `bad_body` | a changing request answered `400` whose body is not JSON |
| `mass_destructive` | a user's 10 or more deletes, Helm uninstalls or scales to zero within 5 minutes (at most one per user in 5 minutes) |
| `ai_misuse` | an assistant message blocked by the guard, or a request refused by policy |

A name is **flagged**, and one `suspected_attack` audit line is written (`user` or `sourceIP`,
detail `signal=... count=... window=...m`), when within 10 minutes an address has 20 failed or
refused sign-ins (`credential_guessing`) or 30 `protected`, `forbidden`, `feature_denied` and
abnormal events (`ip_probing`), or a user has 10 `protected`, `forbidden` and `feature_denied`
events (`user_overreach`); and for a mass destructive burst. The thresholds count what all
replicas saw, so a mark comes with the next write of the totals (within about 30 seconds), once
per window. Nothing is blocked because of it. The line reaches the audit webhook like any
other, and, with the [Telegram alerts](#appendix-o-alerts) on and their rule "Suspected attack"
enabled, the linked group.

`use` is the time of use. A user is active at each accepted request of theirs that counts as user
activity, the one that slides the idle timeout: not a request with `X-K9w-Background`, not the
WebSocket upgrade. Two activities at most 5 minutes apart are one stretch of use and the time
between them counts; a longer silence counts nothing and the next activity starts a new session.
It is per user, not per sign-in: two tabs or browsers at once count once. A lone request is a
session of zero seconds, so a user with nothing else in the range is not listed. The replicas
merge their stretches (the document keeps the last hour of them), so the same minutes seen by two
replicas are counted once. `sessions` are the stretches that began in the range and `days` the
UTC days with use. Stored per user in the hourly and daily buckets (`use` there), same 200 user
bound as above.

### B.8b Backup

The Backup section of the admin console ([ADR 0016](decisions/0016-backup-restore.md), "The
admin console"). Local and in-cluster mode. Every route needs `k9w:super-admin` (`403 admin_required`).
Export, preview and restore also need the `Origin` (when sent), `X-CSRF-Token` and a step-up
within the last **5 minutes** (`401 stepup_required`); the restore needs one made **after its
preview**. The passphrase is never logged, stored or answered.

| Method | Path | Body | Answer |
|---|---|---|---|
| GET | `/api/admin/backup` | | `BackupInfo` (below); read only, no CSRF |
| POST | `/api/admin/backup/export` | `{"passphrase": "...", "conversations": false}` (JSON, at most 16 KiB; `conversations: true` includes the stored AI conversations, absent or `false` leaves them out, [ADR 0019](decisions/0019-backup-conversations-opt-in.md)) | `200`, `application/octet-stream`, `Content-Disposition: attachment; filename="k9w-backup-<YYYYMMDD-HHMMSS>.k9wb"`, streamed |
| POST | `/api/admin/backup/preview` | `multipart/form-data`: field `passphrase` **first**, then field `file` | `PreviewAnswer`; nothing is written |
| DELETE | `/api/admin/backup/preview/{token}` | | `204`; drops a checked backup (CSRF, no step-up) |
| POST | `/api/admin/backup/restore` | `{"token": "...", "confirm": "<namespace or restore>"}` | `200`, `application/x-ndjson`: the restore's stream (below) |

```jsonc
// BackupInfo
{
  "mode": "local",                     // or "in-cluster"
  "dir": "/home/me/.k9w",              // local mode; "namespace": "k9w" in a cluster
  "externalURL": "https://k9w.example.com/",
  "confirm": "restore",                // what a restore asks to type: the namespace in a cluster
  "maxUpload": 67108864, "previewTTL": 600, "minPassphrase": 16,   // a new file also needs 6 different characters
  "safetyOnDisk": true,                // local mode also keeps the safety backup in dir
  "restoreLock": {"by": "alice", "until": "2026-12-02T10:25:00Z"},  // only while a restore holds it
  "pending": {"token": "...", "expiresAt": "..."},                   // a checked backup of this account
  "usage": [{"secret": "k9w-users", "bytes": 912345, "limit": 1048576}]  // in a cluster: the state Secrets, fullest first
}

// PreviewAnswer
{
  "token": "...",                      // for the restore: this login only, once, 10 minutes
  "expiresAt": "2026-12-02T10:25:00Z",
  "file": {"name": "k9w-backup-20261202-101500.k9wb", "size": 33792, "sha256": "..."},
  "preview": {                         // backup.Preview, as k9w restore --dry-run prints it
    "backup":  {"mode": "local", "dir": "", "externalURL": "...", "version": "v0.2.0", "created": "...",
                "installation": "...",   // the installation ID; absent from an older k9w's backup
                "users": 3, "admins": 1, "clusters": 0, "conversations": 4, "aiKeys": 1,
                "aiProviders": ["main (openai)"], "settings": true},
    "current": { /* the same fields for this installation */ },
    "parts": [{"name": "users", "action": "replace"}, {"name": "settings", "action": "clear", "note": "the backup has none"}],
    "warnings": ["The external URL differs (...): passkeys ... will not work here; ...", "Every session ends: ..."],
    "valuesDiff": ["server.readOnly: true -> false"],
    "reach": [{"id": "prod", "name": "Prod", "ok": false, "error": "..."}],   // the backup's remote clusters, tested from this server:
                                       // 4 at a time, at most 20 of them (by id), all within 20 s
    "reachNotChecked": 0,              // the clusters not tested: more than 20, or the 20 s ran out (also a warning)
    "sameInstallation": false,         // made by this installation: the same ID and an origin MAC that verifies with its keys
    "originUnproven": false,           // names this installation but proves nothing (an older k9w's backup): treated as another one
    "safety": false,                   // a safety backup, written by an earlier restore
    "noConversations": true,           // made without the stored AI conversations: the restore deletes the current ones;
                                       // the warnings then say "Stored AI conversations: not in this backup; the current
                                       // ones will be deleted." and backup.conversations is 0. Absent when they are included.
    "confirm": "restore"
  },
  "safetyDir": "/home/me/.k9w"         // "" in a cluster: the safety backup is only downloaded
}
```

**Export.** `400 weak_passphrase` (fewer than 16 characters or 6 different ones, or more than 1 KiB; opening a file only needs the length), `429 backup_busy`
(this process runs another backup step, or the state kept changing while it was read, three
rounds; `Retry-After` in both cases), `429 rate_limited`, `500 backup_failed`, `503
backup_unavailable` (also for `GET /api/admin/backup`: the state cannot be opened). The headers
are sent with the first byte of the file; a failure after that ends the answer as broken (the
connection is aborted, the file has no last chunk and never opens), not as complete.

**Preview.** The server reads the passphrase field (at most 4 KiB), then streams the file
(at most **64 MiB**, `413 backup_too_large`; the CLI takes up to 128 MiB) straight into the
decryption: the upload is never written to disk, and the decrypted backup is held in memory
only, until it is restored, replaced by the same account's next upload (from any login), dropped, or 10 minutes
pass. A restore replaces everything but today's AI token counts and running cooldowns, which keep the higher value, so it gives no budget back (statistics do go back). One backup step at a time per process, an export, a decryption or a restore (shared with
the preview and restore from a bucket and the scheduled upload, Appendix J), and one
checked backup per process, the one being decrypted included: the room is reserved before the
upload is read (`429 backup_busy` for both; argon2 alone takes up to 128 MiB). 5 exports and
uploads a minute per admin (`429 rate_limited`; a `backup_busy` refusal spends none). Refusals:
`400 wrong_passphrase`, `not_a_backup`, `backup_damaged` (changed or cut), `backup_newer`
(made by a newer k9w), `backup_invalid` (another check: the admin console opens a backup only
when every check passes; a safety backup of a damaged state is restored with the CLI,
`k9w restore --force`), `weak_passphrase`, `bad_request` (the
fields in another order, or more than two); each is audited as `backup_preview` with
`reason=<code>`, a success with `sha256=`.

**Restore.** `404 preview_gone` when the token is unknown, used, expired or another login's
(a step-up keeps the login: it is the same browser sign-in); `401 stepup_required` until a
step-up made after the preview; `400 confirm_mismatch`; `429 backup_busy` (this process is
checking or restoring another backup), `409 restore_locked` (another restore holds the lock,
also on another replica) or `500 restore_failed` (the restore did not start, nothing was
written; before the first line of the stream, so the answer is JSON). The token is
used once, whatever happens next. Then the answer is a stream of JSON lines:

```jsonc
{"start": {"name": "k9w-safety-20261202-101530.k9wb", "path": "/home/me/.k9w/k9w-safety-...k9wb"}}  // path: local mode
{"safety": "<base64>"}               // the safety backup, piece by piece, before anything is written
{"safetyDone": {"name": "k9w-safety-...k9wb", "size": 33792, "sha256": "..."}}  // complete: still nothing written
{"done": {"written": ["users", "ai", "...", "keys"], "skipped": [], "lockReleased": true, "safetySHA256": "...", "safetyPath": "..."}}
// or
{"failed": {"message": "...", "part": "ai", "written": ["users"], "lockReleased": false, "safetySHA256": "..."}}
```

The browser saves the safety backup (same passphrase) at `safetyDone`, before the server writes
anything, and compares its SHA-256. If a line cannot be delivered (the browser went away), the
restore stops before writing anything. Backup answers carry `Cache-Control: no-store` and
`X-Accel-Buffering: no` (nginx passes the stream through unbuffered); a proxy that buffers
anyway delays the safety backup until the end: use the CLI behind such a proxy. Export, preview
and restore have 5-minute read and write deadlines. Once writing has begun, the
restore runs to its end even if the browser leaves. `failed` with `written` empty changed
nothing; otherwise the state is mixed, the lock stays until it expires (10 minutes), and the
way back is `k9w restore --in <safety backup>` then `k9w restore --unlock`. After `done` every
server answers `503 restore_in_progress` until the lock is gone (a few seconds) and then
reloads (the one that ran the restore also while its reload waits for this answer to end);
every session has ended. `backup_restore` is audited by the restore itself.

**Replicas.** A checked backup lives in the memory of the pod that checked it: with several
replicas, the restore must reach the same pod (session affinity on the Service or Ingress),
or it gets `404 preview_gone`; upload again. "A step-up made after the preview" compares the
step-up time, from the pod that verified it, with the preview time of this pod: with node
clocks synchronised (as replicas require anyway) that is exact to about a second.

### B.9 Groups

Local mode only (in a cluster all four routes answer `409 groups_managed`: the allowlist is
`auth.groups` in the chart). Same gates as B.6 (admin group, `Origin`, CSRF token, step-up within 5
minutes for changes). A group is an impersonation group name matching
`^[a-z0-9]([a-z0-9:._-]{0,62}[a-z0-9])?$` (never `system:`). Its permissions are
Kubernetes RBAC: creating a group also creates the binding, with k9w's own identity (the
kubeconfig). The allowlist changes **live**, without a restart, and is saved as the web
value of the `groups` setting (B.7), so both pages agree. A change of `groups` on the
Server settings page still restarts as before. k9w needs the right to create, delete and
list `ClusterRoleBinding`s and `RoleBinding`s (and, to grant a role, to `bind` it).

Bindings are named `k9w-group-<name>` (`:` and other characters outside `a-z0-9.-` become
`-`), labelled `app.kubernetes.io/managed-by=k9w` and `k9w.io/group=<sanitized name>`, and
annotated `k9w.io/group=<exact name>`. One `ClusterRoleBinding` for the whole cluster, or
one `RoleBinding` per namespace, to the `ClusterRole` `view`, `edit`, `admin` or `cluster-admin`.

| Method | Path | Answer |
|---|---|---|
| GET | `/api/admin/groups` | `{groups: [{name, builtin, members: [username], bindings: [{kind, name, role, namespace, managed}], rbacError}]}`, one per allowlisted group, sorted. `bindings` are all bindings whose subjects contain the group (`managed`: has the managed-by label). If RBAC cannot be read, `bindings` is `[]` and `rbacError` says why; members are still returned |
| POST | `/api/admin/groups` | body `{name, role, namespaces?}` (empty: cluster-wide) -> `201` with the entry above |
| DELETE | `/api/admin/groups/{name}` | `204`; `{name}` is path-escaped (`k9w%3Aeditor`) |
| POST | `/api/admin/groups/{name}/members` | body `{add?: [username], remove?: [username]}` -> `200 {group: entry}` |

- Create: `400 invalid_group`, `invalid_role`, `invalid_namespace`; `409 group_exists`;
  `400 namespace_not_found` (a RoleBinding in a namespace that does not exist). The RBAC
  objects are created first, then the group is allowlisted; if creating fails, what was
  created is deleted again and the answer is `502 rbac_failed`. The bindings are made with
  k9w's own credential, so before anything is created k9w asks the API server, as the acting
  admin (impersonated, a `SelfSubjectAccessReview`), whether that admin may `bind` the
  `ClusterRole` (in each namespace of a `RoleBinding`); if not, `403 bind_forbidden` and
  nothing is created. An admin can therefore not hand out more than their own RBAC lets them.
  The admin is asked about as the groups the primary cluster's access table gives them; with no row
  there the answer is `403 bind_forbidden`. The role `edit` binds the
  Secret-free ClusterRole `k9w-edit`, created first when it does not exist; `view`, `admin` and
  `cluster-admin` are the built-in ones.
  Holding the role's rules is not enough: the admin needs the `bind` verb on the role, or `*`
  (cluster-admin has it).
  The Kubernetes error text is not returned (it is logged): `rbac_failed` carries a class
  such as "k9w's own account may not manage these RBAC objects", and so does `rbacError`.
- Delete: `409 group_builtin` (`k9w:viewer`, `k9w:editor`, `k9w:super-admin`; the reserved `k9w:cluster-admin` and the old names cannot be created), `409 group_in_use`
  (the message lists the members), `404 group_not_found`. It deletes the managed bindings of
  the group (label and annotation), then removes it from the allowlist; `502 rbac_failed` if
  that cannot be done, and nothing changes.
- Members: `k9w:super-admin` only (`403 cluster_admin_required` for non-super-admins, audited).
  `404 user_not_found` and `404 group_not_found`, `409 last_group` (a user would be left without a
  group), `409 last_admin` (would remove or demote the last enabled `k9w:super-admin`), `409 self_change`
  (the caller's own account). Adding a member to a built-in role group (`k9w:viewer`, `k9w:editor`,
  `k9w:super-admin`) replaces any other built-in role on that user while keeping custom groups. All
  names are checked before anything changes and the last-admin check is also re-verified atomically
  inside the store update. Each changed user gets the new groups, a new session epoch (ending their
  sessions), and a `user_groups` audit line, as in B.6.
- `501 settings_unavailable` for changes when the server runs without the settings file
  (`--ignore-settings`): the allowlist could not be saved.
- Audit: `group_create` and `group_delete` (resource `groups`, name = the group); member
  changes are `user_groups` per user, as in B.6.

### B.10 Passkeys (WebAuthn)

A second factor equal to TOTP ([ADR 0013](decisions/0013-webauthn.md), local and in-cluster
mode). Passkeys work only when the external URL names a host (not an IP address) over HTTPS,
or `localhost`; otherwise every route below that makes or answers a challenge says
`403 webauthn_unavailable` with the reason as the message.

`methods`, in the answers of login and password change and from `GET /api/auth/methods` (a
sign-in waiting for or enrolling its second factor, or a full session):

```jsonc
{"totp": true,        // a TOTP code can answer
 "passkey": true,     // a passkey that works at this address can answer
 "recovery": true,    // a recovery code is left
 "enrolled": true,    // the account has a second factor, usable here or not
 "webauthn": {"available": true, "reason": "..."}}   // reason when not available
```

The values of `credential` are what `navigator.credentials` returns, as JSON:
`{id, rawId, type: "public-key", response, clientExtensionResults, authenticatorAttachment?}`;
`response` is `{clientDataJSON, attestationObject, transports}` for a new passkey and
`{clientDataJSON, authenticatorData, signature, userHandle?}` for an assertion. Binary fields,
here and in `publicKey` (`challenge`, `user.id`, `excludeCredentials[].id`,
`allowCredentials[].id`), are base64url without padding. Bodies of the `begin` routes are
`{}`. Bodies take no unknown fields and are at most 4 KiB, 16 KiB for the `finish` routes.
All answers are `Cache-Control: no-store`.

| Method | Path | Body → answer | Needs |
|---|---|---|---|
| POST | `/api/auth/webauthn/login/begin` | `{}` → `{publicKey}` | the cookie after the password, `Origin` |
| POST | `/api/auth/webauthn/login/finish` | `{credential}` → `{next: "done"}`, sets the session (counts as a step-up) | the same |
| POST | `/api/auth/webauthn/stepup/begin` | `{}` → `{publicKey}` | full session, CSRF token |
| POST | `/api/auth/webauthn/stepup/finish` | `{credential}` → `{stepUpValidUntil}`; replaces the session as `/api/auth/stepup` does | the same |
| POST | `/api/auth/webauthn/register/begin` | `{}` → `{publicKey, passwordRequired}` | see below |
| POST | `/api/auth/webauthn/register/finish` | `{label, credential, password?}` → `{id, recoveryCodes?}` | see below |
| GET | `/api/auth/webauthn/credentials` | → `{available, reason, rpId, max, totp, recoveryCodes, credentials: [{id, label, createdAt?, lastUsedAt?, transports?, aaguid?, usable}]}` | full session |
| POST | `/api/auth/webauthn/credentials/rename` | `{id, label}` → `{}` | full session, CSRF token, step-up within 5 minutes |
| POST | `/api/auth/webauthn/credentials/delete` | `{id}` → `{}`; ends the account's other sessions and sets a new cookie (fetch the new CSRF token) | the same |

- **Who may register.** For an account **without** a second factor: the cookie of a sign-in
  that must enroll one (or a full session, then `passwordRequired` is true and `finish` needs
  `password`), with `Origin`. `finish` then answers with 10 `recoveryCodes` and a full session
  that counts as a step-up. For an account **with** one: a full session, the CSRF token and a
  step-up within 5 minutes to begin, 15 to finish. A sign-in that only passed the password
  gets `409 already_enrolled`.
- **Challenges** are single use, valid 2 minutes and bound to the session and the purpose. A
  second `begin` replaces the first. In a cluster they are in the Secret `k9w-challenges`, so
  `begin` and `finish` may reach different replicas; at most 8 wait per account, and
  `503 auth_unavailable` means the Secret cannot be used just now.
- `id` is a hash of the credential ID, not the ID. `label` is 1 to 64 printable characters.
  An account has at most 10 passkeys; a credential ID over 1023 bytes or a public key over
  2 KiB is refused. `usable` is false for a passkey made for another host
  name.
- **Errors:** `401 invalid_credentials` (the answer did not verify, or names no passkey of the
  account), `401 challenge_expired`, `401 passkey_cloned` (the signature counter did not
  increase), `401 stepup_required`, `403 webauthn_unavailable`, `403 invalid_origin`,
  `403 csrf_failed`, `404 passkey_not_found`, `409 no_passkey` (none works at this address),
  `409 passkey_exists`, `409 too_many_passkeys`, `409 last_factor` (deleting it would leave no
  second factor that works here while one is required), `409 already_enrolled`,
  `400 invalid_label`, `400 bad_request`, `429 rate_limited`. Refused answers count toward
  the same limits and lockout as wrong codes.
- **Audit:** `webauthn_register`, `webauthn_login`, `webauthn_rename`, `webauthn_delete`, and
  `stepup` with `method=passkey`; the detail has `reason=...` on a refusal and
  `cred=<8 characters>`.

---

## Appendix C. Resource usage (metrics)

Added at the owner's request: usage figures like k9s, read from the `metrics.k8s.io` API
(metrics-server) with the user's own identity. No charts, no history, nothing stored.
See `docs/decisions/0003-metrics.md`.

### C.1 Cluster usage for the header

```jsonc
// client -> server
{"op":"stats","id":"s"}
// server -> client, at once and then every 15 s while subscribed
{"id":"s","t":"stats","cpu":23,"mem":36}   // percent of allocatable, integers
{"id":"s","t":"stats","cpu":23,"mem":36,"history":[[20,35],null,[23,36]]}   // the first figures
{"id":"s","t":"stats","cpu":null,"mem":null,"reason":"metrics_unavailable"}
```

- `cpu` / `mem`: sum of node usage over sum of node allocatable, rounded, across nodes
  the user may read. `null` with a `reason` when metrics-server is missing
  (`metrics_unavailable`) or the user may not read node metrics (`forbidden`).
- `history` comes once per subscription, with the first figures: up to 240 `[cpu, mem]` pairs, one per
  15 s, the current one last, `null` where nothing is known. The server keeps the last hour of every
  cluster in memory (from the health checks, every minute, and from these polls); it starts again when
  the pod restarts. A user who may not read node metrics never gets it.
- Only nodes that have both metrics and allocatable count. Reading
  allocatable needs `list nodes`; without it the reason is `forbidden`. Timeouts and
  other failures give `metrics_unavailable`.
- While the figures are `null` the frame repeats every 60 s instead of 15 s.
- `unsub` / `close` stops it. Counts against the subscription limit.

### C.2 Extra table columns

For `sub` on `v1/pods` and `v1/nodes` the server adds columns to the Table API ones and
may reorder them. Clients render `cols` as sent; no client-side knowledge is needed.

- Pods: `CPU`, `%CPU/R`, `%CPU/L`, `MEM`, `%MEM/R`, `%MEM/L` after `RESTARTS`, and `IP`,
  `NODE` shown (priority 0). CPU in millicores, MEM in MiB, percentages of the pod's
  summed container requests (`/R`) and limits (`/L`).
- Nodes: `ROLE`, `TAINTS`, `PODS`, `CPU`, `CPU/A`, `%CPU`, `MEM`, `MEM/A`, `%MEM`,
  `GPU/A`, `GPU/C` between `STATUS`/`VERSION` and `AGE`. `/A` is allocatable, `GPU/C`
  capacity, GPU counts from extended resources such as `nvidia.com/gpu`, `amd.com/gpu`.
- Added numeric columns have `type: "integer"`. A value that cannot be computed is the
  string `"n/a"` (no metrics-server, no request or limit set, no GPU).
- Usage cells refresh every 15 s; changed rows arrive as ordinary `diff` `upd` entries.

Exact order as sent (Table API columns keep their own names and case, e.g. `Name`,
`Age`; Table columns not listed follow at the end with their own priority):

- Pods: `Name Ready Status Restarts CPU %CPU/R %CPU/L MEM %MEM/R %MEM/L IP Node Age`,
  then `Nominated Node`, `Readiness Gates` (priority 1).
- Nodes: `Name Status ROLE TAINTS Version PODS CPU CPU/A %CPU MEM MEM/A %MEM GPU/A GPU/C Age`,
  then `Internal-IP` and the other priority 1 columns. `ROLE` replaces the Table API
  `Roles` column; it is computed from `node-role.kubernetes.io/<role>` (and
  `kubernetes.io/role`) labels, comma-joined, `<none>` when there is none.

Values:

- Percentages are rounded to the nearest integer; MEM is truncated to whole MiB, as
  `kubectl top` does; CPU is millicores rounded up.
- Requests and limits are summed over regular containers and sidecars (init containers
  with `restartPolicy: Always`); other init containers are left out. A limit counts only
  when every one of those containers sets it, otherwise `%…/L` is `"n/a"`. Pod-level
  `spec.resources`, when set, wins.
- `PODS` counts the node's pods not in phase `Succeeded` or `Failed`. It needs `list pods`
  in all namespaces; without it the cell is `"n/a"`.
- `GPU/A`, `GPU/C` sum extended resources named `<vendor>/gpu` or in a `gpu.<vendor>`
  domain (`gpu.intel.com/i915`).
- Usage cells are `"n/a"` until the first poll answers (a moment after the list) and while
  metrics are unavailable; polling then backs off to every 60 s.

---

## Appendix D. Base path and write actions

See `docs/decisions/0004-base-path.md`, `docs/decisions/0005-write-actions.md` and `docs/decisions/0009-more-write-actions.md`.

### D.1 Serving under a sub path

- The external URL may carry a path: `https://k9w.a.com`, `https://admin.a.com/k9w`,
  `https://admin.a.com/a/k9w`. The **base path** is that path without a trailing slash;
  `""` when k9w owns the whole host. Allowed: absolute, segments of `[A-Za-z0-9._~-]`,
  no `.`/`..` segments, no query or fragment, at most 128 characters.
- Every route lives under the base path: `<base>/api/...`, `<base>/ws`, `<base>/healthz`,
  `<base>/readyz`, `<base>/assets/...`, and the SPA under `<base>/` (deep links such as
  `<base>/ns/default/pods`). `GET <base>` redirects to `<base>/`. Anything outside the
  base path is `404`, except `/healthz` and `/readyz`, which are also answered at the root
  for kubelet probes and reveal nothing.
- The reverse proxy forwards the path **unchanged** (no prefix stripping, no rewrite).
- Only the addresses of the app's pages (`<base>/`, `[c/<cluster>/]ns/<ns>/<resource>[/<name>[/<view>]]`)
  answer `200` with `index.html`; any other unknown path is `404` (with the same page, which says
  there is no such page). Whether a namespace or object exists is not known before sign-in.
- Static files carry `Vary: Accept-Encoding` and are sent as brotli or gzip when the client accepts it.
- `index.html` is served with `<base href="<base>/">` set by the server; built assets use
  relative URLs, so one binary and one image work under any base path chosen at deploy time.
- Session cookie: `__Host-k9w; Path=/` when the base path is `""`; otherwise
  `__Secure-k9w; Path=<base>` (a `__Host-` cookie must have `Path=/`). Always `Secure`,
  `HttpOnly`, `SameSite=Strict`, no `Domain`. Two k9w instances on one host therefore use
  distinct cookies.
- The `Origin` check is unchanged: scheme, host and port of the external URL.
- `/api/me` adds `"basePath": "/a/k9w"` (or `""`).

### D.2 Write actions (milestone M3)

All write requests need the session cookie, `X-CSRF-Token`, the feature flag, and outside
dev mode a two-factor step-up within 15 minutes (`401 stepup_required`). A disabled feature is
`403 feature_disabled`. Kubernetes RBAC still decides; its errors pass through. Every
attempt, allowed or refused, writes one audit line. The gates run in this order and the first
refusal answers: Origin and CSRF, the session and cluster, protected namespaces
(`403 namespace_protected`), the feature flag, the step-up, the assistant proposal check, then
Kubernetes ([security.md](security.md#write-actions)).

Once a write is sent to the API server, k9w waits for the answer (up to 30 s) even if the
client disconnects or the server is shutting down, and audits what the API server said. If
there is no clear answer (timeout, lost connection, or a 502 or 504) the response is
`504 outcome_unknown` and the audit outcome is `unknown`: the change may or may not have
been applied.

| Action | Request | Flag |
|---|---|---|
| Edit (apply YAML) | `PUT /api/object/{g}/{v}/{r}/{ns}/{name}` body `{"yaml":"..."}` | `readOnly=false` |
| Delete | `DELETE /api/object/...` body `{"gracePeriodSeconds"?:n,"force"?:bool,"propagationPolicy"?:"Background"\|"Foreground"\|"Orphan"}` | `readOnly=false` |
| Kill (force delete) | `DELETE /api/object/...` body `{"gracePeriodSeconds":0,"force":true}` | `readOnly=false` |
| Scale | `POST /api/scale/{g}/{v}/{r}/{ns}/{name}` body `{"replicas":n}` | `readOnly=false` |
| Rollout restart | `POST /api/restart/{g}/{v}/{r}/{ns}/{name}` | `readOnly=false` |
| Reveal a Secret | `GET /api/object/_/v1/secrets/{ns}/{name}?format=yaml&reveal=true` | `secretReveal=true` |

- **Edit** replaces the object (a Kubernetes update, field manager `k9w`, strict field
  validation), as `kubectl edit` does: a field the YAML leaves out is removed. The name,
  namespace, kind and apiVersion in the YAML must match the path (`400 mismatch`), and
  `metadata.resourceVersion` is required (`400 missing_resource_version`). If the object
  changed since it was read the answer is `409 edit_conflict`; if it was deleted (or deleted
  and created again) `404`/`409 object_deleted`. Nothing is written in either case, and
  `?force=true` is refused. Schema and validation errors are `400`/`422 invalid` with one
  readable line. Success returns the new object as in B.3. Needs the RBAC verb `update`.
  An assistant proposal (`X-K9w-AI-Proposal`) is a server-side apply instead: a field
  conflict is `409 apply_conflict`, which may be retried with `?force=true`.
- **Secrets and masking.** YAML containing a masked value (`********`) is refused with
  `400 masked_values`, so a masked view can never overwrite real data. To edit a Secret
  the client first fetches it with `reveal=true` (needs `secretReveal`).
- **Delete** propagation is `Background` unless `propagationPolicy` says otherwise (any other
  value is `400 bad_request`); a value other than the default is on the audit line
  (`propagation=Orphan`). A delete that carries an assistant proposal must not set it.
- **Bulk actions** have no endpoint: the browser sends one request above per marked row, one
  after the other, so each passes every gate and writes its own audit line.
- In a release namespace shared with other software (chart `protect.releaseNamespace=objects`, see
  [security.md](security.md#1-protected-namespaces-enforced-in-k9w)) k9w's own objects answer
  `404 not_found` on every read route, and any write in that namespace is refused with
  `403 namespace_protected` (`namespace <ns> is read-only because k9w runs there`).
- In a release namespace shared with other software (chart `protect.releaseNamespace=objects`, see
  [security.md](security.md#1-protected-namespaces-enforced-in-k9w)) k9w's own objects answer
  `404 not_found` on every read route, and any write in that namespace is refused with
  `403 namespace_protected` (`namespace <ns> is read-only because k9w runs there`).
- `/api/me` has `protectedNamespaces` for members of `k9w:super-admin` (and in
  dev mode) on the cluster k9w runs in, so the bulk confirm can ask more for them. Nobody else
  is told the names.
- **Reveal** answers with `Cache-Control: no-store`, is never cached by the client beyond
  the open view, and its values are never logged; the audit line names the Secret only.
- **Scale** applies to resources with a `scale` subresource (deployments, statefulsets,
  replicasets, and CRDs that declare one); others are `400 not_scalable`.
- **Restart** applies to deployments, statefulsets and daemonsets (`400 not_restartable`
  otherwise) by patching `spec.template.metadata.annotations["kubectl.kubernetes.io/restartedAt"]`.
- `/api/me` `features` has these four flags, and `ai` (Appendix F); the header tag shows
  `[RW]` when `readOnly` is false.

Implementation notes (M3):

- Edit drops `metadata.managedFields`, and `status` for resources with a `status`
  subresource. For a Secret it keeps the live last-applied annotation, which the reveal view
  hides. One YAML document only; at most 1 MiB.
- Delete: `force` requires `gracePeriodSeconds` 0 (the default with `force`); a grace of
  0 without `force` is `400`. Propagation is `Background`.
- Scale answers `{"replicas":n}`, restart `{"restartedAt":"<RFC 3339>"}`.
- Reveal also answers `format=json` (`{"object":...}`); `data` stays base64 as stored, and
  `managedFields` and the last-applied annotation are removed.
- `GET /api/resources` entries carry `"scalable":true` for resources with a `scale`
  subresource, so the client knows where `s` applies.
- Object, describe and write routes act only on resources that discovery lists
  (`404 not_found` otherwise; a discovery failure is passed on as an error). `watch` and
  `proxy` are not resource names (`400`, on `/ws` an `err` frame). A read that returns
  anything but the requested object is `502 unexpected_object`.
- Audit: `apply`, `delete` (kill included), `scale`, `restart`, `secret_reveal`, with
  `denied` for CSRF, step-up and RBAC refusals. A disabled feature is `feature_denied`
  with resource `<group/version/resource>/<verb>`.

### D.3 Node, rollout, image and CronJob actions

Design: [ADR 0009](decisions/0009-more-write-actions.md). `{t}` is `{g}/{v}/{r}/{ns}/{name}` as in B.3 (a node has `_` as its namespace). Every `POST` passes the gates of D.2 (CSRF token, `readOnly=false`, step-up outside dev mode, protected namespaces, RBAC through impersonation), writes one audit line, and refuses the `X-K9w-AI-Proposal` header (`400`). A body is optional unless a field is required; unknown fields are `400`.

| Action | Request | Answer | Audit action |
|---|---|---|---|
| Cordon | `POST /api/cordon/{t}` (nodes) | `{"unschedulable":true}` | `node_cordon` |
| Uncordon | `POST /api/uncordon/{t}` (nodes) | `{"unschedulable":false}` | `node_uncordon` |
| Drain | `POST /api/drain/{t}` (nodes), below | plan, or a stream | `node_drain` |
| Rollout history | `GET /api/rollout/{t}` | below | none (a read) |
| Rollout undo | `POST /api/undo/{t}` body `{"revision"?:n}` | `{"revision":n}` | `rollout_undo` |
| Set image | `POST /api/image/{t}` body `{"containers":[{"name","image","init"?}]}` | `{"containers":n}` | `set_image` |
| Right-size | `POST /api/rightsize/{t}` ([N](#appendix-n-right-sizing)) | `{"containers":n}` | `set_resources` |
| Trigger a CronJob | `POST /api/trigger/{t}` | `{"job":"<name>"}` | `cronjob_trigger` |
| Suspend, resume a CronJob | `POST /api/suspend/{t}`, `POST /api/resume/{t}` | `{"suspend":bool}` | `cronjob_suspend`, `cronjob_resume` |

Cordon and uncordon patch `spec.unschedulable`; other resources are `400 not_a_node` or `400 not_a_cronjob`.

#### Drain

Body, every field optional:

| Field | Default | Meaning |
|---|---|---|
| `dryRun` | `false` | Answer the plan, change nothing |
| `gracePeriodSeconds` | the pod's own | 1 to 86400. 0 (force delete) is refused |
| `timeoutSeconds` | 120 | 1 to 600 |
| `ignoreDaemonSets` | `true` | Leave DaemonSet pods in place; `false` makes them refuse the drain |
| `deleteEmptyDirData` | `false` | Evict pods with `emptyDir` volumes (their data is lost) |
| `force` | `false` | Evict pods that no controller manages (nothing recreates them) |

- Plan, per pod of the node: `skip` for static (mirror) pods and ignored DaemonSet pods; `refuse` for pods that need an option that is off; otherwise `evict`. Finished pods are always evicted.
- `dryRun` answers `{"pods":[{"namespace","name","owner","action","reason"?}],"unschedulable":bool}`.
- Otherwise a plan with a `refuse` is `409 drain_blocked` and nothing changes. Then the node is cordoned, planned again (a new refusal leaves it cordoned), and each `evict` pod is evicted through `policy/v1` with its UID as precondition. A `429` (PodDisruptionBudget) is retried until the timeout, and every refusal is reported (`attempt` counts them, `message` has the budget's reason and when the next try is). One drain of a node runs at a time: a second one is `409 drain_running` (per replica). A drain stops when the node is uncordoned by someone else.
- If any pod of the node is in a protected namespace, a caller outside `k9w:super-admin` gets `403 namespace_protected`, dry run included.

The answer of a drain that started is `200`, `Content-Type: application/x-ndjson`, one JSON object per line:

```
{"type":"start","pods":[...plan...]}
{"type":"pod","pod":{"namespace":"shop","name":"web-1","status":"blocked","message":"Cannot evict pod ..."}}
{"type":"alive"}
{"type":"done","ok":false,"message":"drain incomplete (timed out after 2m0s): 3 of 4 pods evicted; the node stays cordoned","results":[...]}
```

`status` is `evicting`, `evicted` (gone from the node), `blocked` (a disruption budget, retried), `failed`, and at the end also `terminating` (accepted, still stopping), `pending` (never accepted) or `unknown` (sent, no clear answer). `alive` is sent after 10 s of silence. `done` is the last line; a stream without it has an unknown outcome. Closing the request, a shutdown, the end of the session (checked every 10 s), an uncordon or the timeout stops the drain; the node stays cordoned (unless uncordoned, which `message` then says). A first audit line (`unknown`, `start pods=N`) is written before the first eviction, so a drain cut by a crash is on record; an ending that is not complete adds `reason=cancelled|timeout|session_end|shutdown|uncordoned` and `left=<namespace/name,...>` (cut to fit, `more=N`), and a `drain_blocked` refusal has `blocked=...`. The final line: `success` when every pod to evict is gone, otherwise `failure` (`unknown` if an eviction has no clear answer), with `evicted=N of=M skipped=K` in `detail`. A dry run has `dryrun` in `detail`.

#### Rollout history and undo

Deployments, statefulsets and daemonsets (`400 not_rollable` otherwise). The history is read with the caller's identity (ReplicaSets or ControllerRevisions owned by the workload), newest first:

```
{"revisions":[{"revision":2,"name":"web-5d9c...","created":"<RFC 3339>","images":[{"name":"app","image":"nginx:2","init"?:true}],"changeCause":"","current":true}]}
```

Undo restores the pod template of `revision`; absent or 0 means the newest revision that is not the current one. A paused Deployment is `409 paused`, no previous revision `409 no_revision`, an unknown one `404 no_revision`, a template equal to the present one `409 no_change`.

#### Set image

Pods, deployments, statefulsets, daemonsets, replicasets and cronjobs (`400 not_supported` otherwise). 1 to 100 containers, each named once; `init` selects an init container. An image is 1 to 512 printable ASCII characters without spaces (`400 bad_image`); a container the object does not have is `400 unknown_container`. Only the `image` fields are patched.

#### CronJobs

Trigger creates a Job from `spec.jobTemplate` named `<cronjob>-manual-<5 characters>` (at most 63), with the annotation `cronjob.kubernetes.io/instantiate: manual` and an owner reference to the CronJob. A protected namespace refuses it like any write.

## Appendix E. Helm releases

Design and limits: [ADR 0007](decisions/0007-helm-releases.md). Releases are read from
the Helm Secrets (`sh.helm.release.v1.<name>.v<rev>`) with the user's identity, so the
user needs `list` and `get` (and `watch`) on Secrets in the namespace. Without it the
answer is `403` with a message that names the Secrets.

### E.1 The release list

A virtual resource, in `GET /api/resources` and in the WebSocket protocol like any other:

| Field | Value |
|---|---|
| `group`, `version`, `resource`, `kind` | `helm.k9w.io`, `v1`, `helm`, `Helm` |
| `shortNames` | `chart`, `charts` (the command bar also takes `helm`) |
| `namespaced` | `true` (namespace `_all` lists every namespace) |
| `verbs` | `get list watch delete` |
| Columns | `NAMESPACE` (all-namespaces only), `NAME`, `REVISION` (integer), `STATUS`, `CHART`, `APP VERSION`, `AGE` |

Rows are the latest revision of each release (uid `<ns>/<name>`); a new revision updates the
row, deleting the last Secret removes it. `sub` and the table frames are as in section 7.
The list never carries Secret data or values.

### E.2 Endpoints

`{ns}` is a namespace name; a release name has lowercase letters, digits, `-` and `.`, and at
most 53 characters (`400 bad_request` otherwise). `revision` is a positive integer; absent means the
latest (`404 not_found` when it does not exist).

| Request | Answer | Gates |
|---|---|---|
| `GET /api/helm/{ns}/{name}/history` | `{"revisions":[{"revision","updated","status","chart","appVersion","description"}]}`, oldest first | session |
| `GET /api/helm/{ns}/{name}/manifest[?revision=N]` | `{"yaml","masked":bool,"revision"}`; objects of kind Secret have their values replaced by `********` | session |
| `GET /api/helm/{ns}/{name}/notes[?revision=N]` | `{"text","revision"}` | session |
| `GET /api/helm/{ns}/{name}/values[?revision=N][&all=true]` | `{"yaml","revision","all"}`; `no-store`. User-supplied values, or with `all=true` the chart defaults merged with them | `secretReveal` + step-up |
| `POST /api/helm/{ns}/{name}/rollback` body `{"revision":N}` | `{"revision":M}`, the new revision | `readOnly=false` + step-up |
| `DELETE /api/helm/{ns}/{name}` | `{}` (uninstall) | `readOnly=false` + step-up |

- Write and reveal requests pass the gates of D.2 in the same order (CSRF token, feature
  flag, step-up outside dev mode, RBAC through impersonation). A disabled feature is
  `403 feature_disabled`; a Kubernetes refusal passes through as `403 forbidden`.
- Rollback needs `revision` (`400` when missing, below 1 or with unknown fields). A release
  with an operation in progress is `409`. Other errors: `404` for an unknown release or
  revision, `422` for a payload that cannot be decoded.
- A rollback or uninstall that fails half way marks the revision `failed` (and keeps the
  whole history), so it can be tried again; the response carries the Kubernetes error.
- Manifest and notes are not secret by themselves, but values rendered into a manifest
  can be: Secret objects are masked, everything else is shown as stored.

### E.3 Audit

Actions `helm_values`, `helm_rollback` and `helm_uninstall`; resource `helm.k9w.io/v1/helm`,
namespace and release name as the name. `success`, `failure` and `denied` as in D.2. A
disabled feature is `feature_denied` with resource `helm.k9w.io/v1/helm/values`,
`.../rollback` or `.../uninstall`. Values, manifests and notes are never logged.

## Appendix F. AI assistant

Design: `docs/plans/ai-assistant.md`. Off unless the server runs with `--feature-ai`;
`/api/me` then shows `features.ai: true` for an account that may use it, once at least one provider
with a model is set up (until then `features.ai` is false), and `ai: {"enabled":true,"configured":false|true}`
(absent while the server runs without `--feature-ai`). The browser offers the Assistant (button, key,
`:ai`) only when `features.ai` is true, and reads `/api/me` again after the admin saves the AI
configuration. `/api/me` also carries `version`; a tab whose bundle was built with another version shows
a notice to reload (it never reloads itself). The assistant reads the cluster with the user's
own identity (never more than the user can read) and cannot write: a change it wants is a
*proposal* that a person confirms, and the browser then calls the ordinary write endpoint
(F.4). Go types of every shape below: `internal/ai/types.go` and `internal/ai/wire.go`.

### F.1 WebSocket op `ai`

One message is one turn of a conversation. Client to server:

```jsonc
{"op":"ai","id":"7","ai":{ /* ClientTurn */ }}
```

`ClientTurn` fields (strings unless noted; the server checks them):

| Field | Meaning |
|---|---|
| `conv` | conversation id; empty starts a new conversation |
| `model` | `"<provider>/<model>"` (`ref` from `GET /api/ai/config`); required for a new conversation, a different value on a later turn switches the model |
| `kind` | `ask` (a question or follow-up), `answer` (the answer to a `question` event), `result` (the decision on a proposal) or `compact` (summarise the older turns now, `/compact`; needs `conv`, no text, and nothing may be waiting for an answer or a decision) |
| `text` | the question (`ask`) or a typed answer (`answer`). The web UI puts text the person selected in the transcript at the top as a Markdown blockquote (`> quoted line`, a blank line, then the question; at most 3 quotes, 2000 characters together); to the server it is plain text, screened like the rest |
| `context` | `{namespace, gvr, name, view}`: what the person is looking at; read with `ask` only; a hint for the model, it grants nothing |
| `mentions` | `[{gvr, namespace, name}]`: the resources the person named with `@` in the question (`@deployment/ns/name`; the web UI turns each token into one entry); read with `ask` only, at most 5 (more is `bad_request`), a repeated one counts once. `gvr` is a valid gvr, `namespace` empty or a valid namespace name (empty for a cluster-scoped kind), `name` 1 to 253 of letters, digits, `.`, `_`, `:` and `-`; anything else refuses the message. Like `context` a hint, not data: the server only tells the model which resources were mentioned and asks it to read them with its tools, so the reads run with the person's own permissions and Secret values stay out of reach as for any other read |
| `files` | `[{name, text}]`: text files the person attached; with `ask` or a typed `answer`, at most 3 and 32 KiB of text together. Refused with `bad_request`: a name of a key or credentials file, a private key, a kubeconfig, a Kubernetes Secret, control characters, an empty file. The server hides what looks secret before anything else uses the text (also with `redact: false`); a file with instructions against the assistant's rules ends the turn with `blocked`. A `sys` event says how many values were hidden, and lists the line and the reason of the first 6, never a value. In a snapshot the `user` or `answer` item has `files: [{name, bytes, hidden}]`, never the text |
| `ns`, `goal` | with `ask`: the namespace the conversation is scoped to (a valid namespace name) and a pinned goal (one line, cut to 300 characters); an empty value clears them. Guidance for the model only: the reads still run with the person's own permissions, and a read that names no namespace looks in `ns` |
| `rev` | the revision of the conversation the page shows (`done.rev` or the snapshot's `rev`). When it is not the current one, the conversation was changed in another tab or window, and the turn ends with `code:"conflict"`. Empty skips the check |
| `question`, `choice` | with `answer`: the question id, and the index (number) of the chosen option; a typed answer leaves `choice` out |
| `proposal`, `outcome`, `detail` | with `result`: the proposal id, `done`, `failed` or `rejected`, and the reason or error text. The server trusts `rejected` only; whether a write happened is what the write endpoint recorded |

Limits: the `ai` object is at most 64 KiB and must be a JSON object (`err` 400
otherwise); `text` at most 10500 characters (8000 typed plus the quotes of a cite), `detail` at most 500. The socket read limit is
68 KiB so that a full 64 KiB payload fits with its envelope.

Server to client: every event of the turn is one text frame `{"id":"7","t":"ai", ...Event}`,
in order:

```jsonc
{"id":"7","t":"ai","ev":"conv","conv":"1a2b3c"}                    // first event: the conversation id
{"id":"7","t":"ai","ev":"text","text":"The pod is "}              // a piece of the answer
{"id":"7","t":"ai","ev":"tool","tool":{"call":"c1","name":"logs","target":"logs api-7d9/app","state":"start"}}
{"id":"7","t":"ai","ev":"tool","tool":{"call":"c1","name":"logs","target":"logs api-7d9/app","state":"ok","note":"200 lines"}}
{"id":"7","t":"ai","ev":"question","question":{"id":"q1","text":"Did you change the image?","options":["yes","no"]}}
{"id":"7","t":"ai","ev":"proposal","proposal":{ /* Card */ }}
{"id":"7","t":"ai","ev":"sys","text":"context compacted: ~96000 -> ~14000 tokens"}   // a line about the conversation itself
{"id":"7","t":"ai","ev":"done","end":"answer","usage":{"in":1200,"out":340},"ctx":{"used":23000,"max":128000}}
```

- `ev` is `conv`, `text`, `tool`, `question`, `proposal`, `sys` or `done`. `done` is the last
  event of a turn, also after an error. `sys` is a dim line for the transcript, kept as an item
  of kind `sys`: the server compacted the context (F.8) or has nothing to compact.
- `done.ctx` is how full the model's context window is: `used` is the server's estimate (four
  bytes a token) of the next request, `max` the window of the model (`contextTokens`, default
  128000). A reloaded conversation has the same `ctx` in its snapshot. `done.usage` is another
  number: the tokens the provider billed, added up over every model call of the conversation
  (each call carries the history again), so it can exceed `ctx.max`. The web UI shows them as
  `context 9% · 11.7k / 128k` (`ctx`) and `used 86.9k in / 13k out` (`usage`).
- `done.rev` comes with a turn that changed the conversation: its new revision, to send as
  `rev` with the next turn.
- `tool` events never carry the data that was read. `state` is `start`, `ok` or `error`.
- `done.end` is `answer`, `question` (waiting for an answer), `proposal` (waiting for a
  decision), `limit`, `refusal`, `stopped` or `error`. `done.note` is a short text for the
  person; for `error`, `done.code` is a machine name (`rate_limited`, `provider`, `busy`,
  `bad_request`, `not_found`, `forbidden`, `no_key`, `blocked`, `conflict`). `conflict`: the
  conversation was changed in another tab or window since the `rev` the turn sent; nothing was
  sent to the provider, and the page reloads the conversation. `busy` with the note "The stored
  conversations cannot be read just now" means the conversation's shard could not be read. `no_key`: the chosen model has no usable
  API key (the note says to add your own key or to ask an admin). The model and its key are
  resolved before the rate limits are checked. `blocked`: the input guard refused the message,
  or the person is paused after repeated blocks; `done.note` is a fixed refusal (Vietnamese
  when the message looks Vietnamese, English otherwise). Nothing was sent to the provider, no
  conversation was created or changed, and the turn counts against no limit.
- `question.options` holds up to 4 choices; the person may always type instead.
- `Card` (a proposal checked against the live cluster): `id`, `kind` (`scale`, `restart`,
  `delete`, `apply`, `helm_rollback`), `gvr`, `namespace`, `name`, `reason`, `risk`, `undo`
  (the last three are the model's words), `executable` (false when the server would refuse
  it: read-only server, Secret, missing object) with `blocked` saying why, `typeName` (the
  person must type the object name to confirm), `replicasFrom`/`replicasTo` (scale),
  `before`/`after`/`resourceVersion` (apply, as YAML), `revisionFrom`/`revisionTo` (Helm
  rollback), `impact` (a server-made note; for an apply that changes the image, command, args, env
  or securityContext of an existing workload it starts with `high risk:`), `warnings` (optional,
  server-made cautions: a target in a `kube-*` namespace, or a scale-up to more than 100 replicas
  or by 10 or more and more than tenfold; such a card also has `typeName`), `expires` (RFC 3339).
  A card is also checked against the write gate's protected namespaces and objects: one the gate
  would refuse for this person comes with `executable` false and the gate's message in `blocked`.
  The same when the permission check fails or cannot be made (for a Helm rollback it asks for
  every write the rollback makes): `blocked` is then `could not check permission, try again`.
- Consecutive `text` events are merged and sent at most every 50 ms; any other event
  flushes the text before it, so the order is kept.
- The turn is a stream under the message `id`. `close` (or `unsub`) with that id stops the
  turn; nothing more is sent for it. Dropping the socket stops it too. A slow browser slows
  the turn down (backpressure) instead of being dropped.
- Limits per connection: one running turn. A second `ai` while one runs gets
  `{"t":"err","code":429,"reason":"busy"}` under its own id. A turn counts against neither
  the subscription limit nor the exec limit. The `id` of a finished turn may be used again.
- Without the feature: `{"t":"err","code":403,"reason":"feature_disabled","message":"the assistant is not enabled on this server"}`.
  A user who may not use the assistant gets a `done` with `end:"error"`, `code:"forbidden"`.
- Conversations are stored encrypted (F.5, [ADR 0014](decisions/0014-central-conversations.md)),
  so any replica continues one and a restart keeps it; only a running turn lives in one pod. An
  `ask` naming a conversation that no longer exists (deleted, or unused for 7 days) ends with
  `end:"error"`, `code:"not_found"`, and the page drops it, so that the next question starts a
  new one.

### F.2 Endpoints

All need the session and answer with `Cache-Control: no-store`. `{id}` is 1 to 64
hexadecimal characters; anything else is `404 not_found`.

| Request | Answer |
|---|---|
| `GET /api/ai/config` | `{"models":[{"ref","label","provider","redact","key","unavailable"}],"readOnly":bool,"toolCallsPerTurn":n,"userKeys":bool,"questionLog":"off\|refused\|all"}`. `readOnly` true means proposals only explain what to do by hand. `key` is the API key a turn of this user would use with the model: `own`, `shared` or `none`. `unavailable: true` (left out otherwise) marks a model whose provider needs a key and has none; a turn with it ends with `no_key`. `userKeys: true` (left out otherwise) means at least one provider takes personal keys (F.7). `questionLog` says which questions administrators can read; the UI shows a notice unless it is `off` |
| `GET /api/ai/conversations` (also `GET`/`PATCH`/`DELETE` of one) | These four take the cluster selector (`?cluster=` or `X-K9w-Cluster`, G.1): conversations belong to the cluster they were started on, and the primary cluster's are returned without a selector. `/api/ai/config` and `/api/ai/keys` are not scoped. |
| `GET /api/ai/conversations` | `{"conversations":[{"id","title","model","updated"}]}`, newest first; `[]` when none |
| `GET /api/ai/conversations/{id}` | `{"id","model","rev","items":[...],"waiting":"" \| "question" \| "proposal","running":bool,"usage":{"in","out"},"ns"?,"goal"?}`; `"ctx"?` (`{"used","max"}`); each item has `kind` (`user`, `text`, `tool`, `question`, `answer`, `proposal`, `note`, `sys`), the matching `text`, `tool`, `question` or `proposal`, and for a decided proposal `outcome` (`done`, `failed`, `rejected`, `expired`) |
| `PATCH /api/ai/conversations/{id}` | Body `{"title": "..."}` (at most 4 KiB, no other fields). The title is trimmed and must be 1 to 80 characters without control characters, else `400 bad_title` (`400 bad_request` for a body that is not that). `200` with the new summary `{"id","title","model","updated"}`; the last use, and so the 7-day retention, is not changed. It replaces the title taken from the first question. Stored with the same compare-and-swap as every save, so it works across replicas (`503 unavailable` if the store could not be written). Needs `X-CSRF-Token` |
| `DELETE /api/ai/conversations/{id}` | `204`; the running turn of that conversation is stopped. Needs `X-CSRF-Token` like every state-changing request |

Errors: `403 feature_disabled` ("the assistant is not enabled for this account") when the
feature is off or the account may not use it; `404 not_found` for an unknown conversation
(another user's included); this holds for `PATCH` and `DELETE` too. A conversation deleted on another replica or tab answers `404` on the next `GET`, `PATCH` or `DELETE`. `GET` answers `503 unavailable` when the stored conversations cannot be read just now.

### F.3 Who may use it

The groups named in the AI configuration, from the web or the file (default `k9w:editor` and `k9w:super-admin`);
dev mode is always allowed. Cluster data goes to the model provider of the chosen model;
`GET /api/ai/config` lists the providers so the UI can say where.

### F.4 Executing a proposal: `X-K9w-AI-Proposal`

The browser executes a confirmed proposal with the existing write endpoint and the header

```
X-K9w-AI-Proposal: <proposal id, 1 to 64 hexadecimal characters>
```

It applies to `PUT /api/object/...` (apply), `DELETE /api/object/...`,
`POST /api/scale/...`, `POST /api/restart/...` and `POST /api/helm/{ns}/{name}/rollback`.
On anything else (Secret reveal, Helm values, Helm uninstall), with a malformed value, with
more than one value, or when the assistant is off, the answer is `400 bad_request`.

The request passes the gates of D.2 first (Origin and CSRF, authentication, path, protected namespaces, feature flag, step-up). Then the
handler validates the request as always and, just before it writes, the server compares
what it is about to do (kind, resource, resolved namespace and name, `replicas`, the exact
YAML body of an apply, the revision of a rollback) with the proposal. A proposal is used
once, only by the user it was made for, and expires. If it does not match, or is unknown,
used, expired or not executable, the answer is

```
409 {"error":{"code":"proposal_mismatch","message":"this request does not match the proposal, or the proposal is no longer valid"}}
```

and nothing is written. The use is stored (in the conversation's shard, F.5) before the write
runs; when that cannot be done, the answer is `503 proposal_unavailable` ("the proposal could
not be recorded as used (it may have been); nothing was changed. Ask the assistant again"), and
nothing is written either. The proposal may then count as used. An apply that carries a proposal is also refused when the object
changed after the card was made: the document (the card's `After`) pins the live
`metadata.generation` (or `metadata.resourceVersion` for an object without a generation),
and the server compares it with a fresh read just before it writes. If it differs, or the
object is gone, the answer is

```
409 {"error":{"code":"proposal_stale","message":"the object changed after this proposal was made; ask the assistant to look again"}}
```

audited as `failure`, nothing is written, and the proposal ends as `failed` with that
message, so the model is told. A request that fails its own validation (`400`) does not use up
the proposal. Afterwards the outcome (`done`, or `failed` with the error as the client
sees it; `outcome_unknown` counts as failed) is given to the conversation, so the model
reads the real result. Requests without the header behave as before.

Audit: the line of the write carries `detail` `via=ai proposal=<first 12 characters>`,
also when the proposal was refused (`denied`). The assistant itself audits `ai_turn` (user,
`ai/<provider>/<model>`, tool-call and token counts) and `ai_proposal` (the decision).
Prompts, answers and tool results are never logged.

### F.5 Sessions

Conversations are stored, sealed with `conv-key` of `k9w-keys` and bound to their id, owner and
cluster: in a cluster in the Secrets `k9w-conv-0` … `k9w-conv-15`, in local mode in the
`conversations/` directory next to the users file, in dev mode in memory. A finished turn is
saved before its `done` event (a failed save is tried again), so any replica continues it. A stored
conversation is at most 256 KiB after compression (a bigger one is stored compacted); an
account keeps its 10 most recently used ones, and one unused for 7 days is deleted.

A plain `POST /api/auth/logout` stops the user's turns and keeps the stored conversations, so
the next sign-in continues them. `/api/auth/logout-all`, and an administrator deleting or
disabling the account, resetting its second factors or revoking its sessions (also with
`k9w user`), delete them. Each replica keeps a bounded cache in memory and drops idle copies.

### F.6 AI settings (admin)

Local and in-cluster mode (there is no admin console in dev mode). Same guard as B.6: a
full session in `k9w:super-admin` (else `403 admin_required`). Writes also need the `Origin` (when
sent), `X-CSRF-Token`, `Content-Type: application/json` when there is a body, and a two-factor
verification within the last **5 minutes** (`401 stepup_required`). `check` needs the CSRF
token but no step-up. A change applies at once, with no restart; a running turn finishes
with the configuration it started with. Errors have the shape `{"error":{"code","message"}}`.

| Method | Path | Body | Answer |
|---|---|---|---|
| GET | `/api/admin/ai` | | `AdminAIView` |
| PUT | `/api/admin/ai/config` | `AIConfigDoc` | `AdminAIView` |
| DELETE | `/api/admin/ai/config` | | `AdminAIView` |
| PUT | `/api/admin/ai/providers/{id}/key` | `{"key":"..."}` | `204` |
| DELETE | `/api/admin/ai/providers/{id}/key` | | `204` |
| POST | `/api/admin/ai/providers/{id}/check` | `{"model":"<model id>"}` | `{"ok":true,"ms":412}` or `{"ok":false,"error":"<short message>"}` |
| POST | `/api/admin/ai/models` (limited to 20 a minute per admin with check-draft and check; audited as `ai_probe`; the stored key is used, and a step-up is needed, only when no `apiKey` is sent and a `providerId` is) | `{"type","baseURL","allowInsecure","apiKey"?,"providerId"?}` | `{"models":[{"id","label"?}]}` |
| PUT | `/api/admin/ai/metrics/secret` | `{"secret":"..."}` | `204` |
| DELETE | `/api/admin/ai/metrics/secret` | | `204` |
| POST | `/api/admin/ai/metrics/check` (limited and audited like `models`, as `ai_probe` `kind=metrics`; the stored secret is used, with a step-up, only when no `secret` is sent and the URL and `authType` are the saved ones) | `{"url","authType","username","caPEM","insecureSkipTLSVerify","timeout","secret"?}` | `{"ok":true,"ms":12,"version":"2.54.1"}` or `{"ok":false,"error":"<short message>"}` |
| GET | `/api/admin/ai/conversations` (no step-up) | | `{"store":"secret" \| "file" \| "memory" \| "off","users":[{"user","count","bytes"}]}`, most bytes first. Never what a conversation says |
| DELETE | `/api/admin/ai/conversations/{user}` (audited as `ai_conversations_delete`) | | `204`; every stored conversation of the account is deleted and its turns stop. `409 ai_disabled` when the assistant is off, `503 unavailable` when the store cannot be written |
| POST | `/api/admin/ai/check-draft` | `{"type","baseURL","allowInsecure","apiKey"?,"providerId"?,"model","effort"?,"maxTokens"?}` | `{"ok":true,"latencyMs":412}` or `{"ok":false,"error":"<short message>"}` |

`AIConfigDoc` is the file configuration (`--ai-config`) without any `apiKey*` field, with
the same field names and the same validation (`baseURL` is checked as in the file). Unknown
fields are refused, and so is a body above 64 KiB:

```jsonc
{
  "providers": [
    {"id": "claude", "label": "Claude", "type": "anthropic", "baseURL": "",
     "allowInsecure": false, "redact": true, "allowUserKeys": true,
     "models": [{"id": "claude-opus-5-5", "label": "Claude Opus 5.5", "effort": "medium", "maxTokens": 0, "contextTokens": 200000,
                 "priceIn": 5, "priceOut": 25}]}
  ],
  "allowedGroups": ["k9w:editor", "k9w:super-admin"],
  "limits": {"requestsPerMinute": 20, "tokensPerDay": 2000000, "toolCallsPerTurn": 25, "compactAt": 75, "keepToolResults": 6},
  "ownKeyLimits": {"requestsPerMinute": 0, "tokensPerDay": 0},
  "groupLimits": {"k9w:viewer": {"requestsPerMinute": 5, "tokensPerDay": 200000}},
  "userLimits": {"alice": {"requestsPerMinute": 0, "tokensPerDay": 0}},
  "guard": "standard",
  "questionLog": "refused"
}
```

- `priceIn` and `priceOut` (optional, default 0 = unset) are USD per million input and output
  tokens, between 0 and 100000, used only for the cost estimate of Statistics (B.8a).
- `type` is `anthropic`, `openai` or `openai-compatible`. The last one speaks the OpenAI Chat
  Completions format to any server (vLLM, Ollama, LM Studio, OpenRouter, LiteLLM, Groq, ...): its
  `baseURL` is required (https, or http with `allowInsecure`, like the others), the key is optional,
  and the request carries only fields such servers know: the cap is sent as `max_tokens` (not
  `max_completion_tokens`), and `reasoning_effort` only for a model that has an `effort`. `openai` is
  unchanged.
- At most 16 providers and 32 models each. A provider `id` matches `^[a-z0-9][a-z0-9-]{0,31}$`
  (stored keys are named after it). `allowedGroups` and the keys of `groupLimits` must be in
  the server's group allowlist as it is at the time of the request (the list changes live when
  groups are created or deleted in the console, B.9, and `groups` of `GET /api/admin/ai` is that
  list); empty `allowedGroups` gets the default. A group deleted later is dropped from the
  configuration in effect (a warning is logged once) and stops matching; the next save must not
  name it. Custom group names need no `k9w:` prefix here (the file configuration still does).
- A configuration that does not set `requestsPerMinute` and `tokensPerDay` gets 20 requests per
  minute and 2 000 000 tokens per day per user (`limits`). Written as `0`, a limit means unlimited,
  so configurations saved earlier (which hold explicit zeros) keep working as they were. For a turn on a shared key
  the limits are `userLimits[user]` if present, else, for each number, the most permissive
  value among the `groupLimits` of the user's groups (0 beats any number), else `limits`. A
  turn on the user's own key uses `ownKeyLimits`, and its usage is counted apart.
  `toolCallsPerTurn` (1 to 100, default 40) is global.
- Memory of a long conversation (F.8): a model's `contextTokens` (8000 to 2000000, default 128000 when
  absent or 0, left out of the document when unset) is its context window; `limits.compactAt`
  (50 to 95, default 75) is the percent of it at which older turns are summarised, and
  `limits.keepToolResults` (1 to 50, default 6) is how many of the latest tool results go to the
  model in full. Both are global and left out of the document when unset.
- `metrics.prometheus` *(deprecated in favour of per-cluster metrics sources in N.5)*: kept for upgrades from 0.1.5 on the primary cluster only (`{"url","authType":"none|bearer|basic","username","caPEM","insecureSkipTLSVerify","timeout":"10s","allowRawPromQL"}`). The secret is never part of the document (`PUT /api/admin/ai/metrics/secret`, `metricsSecret` in `GET /api/admin/ai`). When no override in Admin > Clusters or `metrics.clusters.default` is configured, this source continues serving both Right-sizing and the assistant's `query_metrics` on `default` (never on remote clusters).
- `guard` is the input guard (see Guard below): `"standard"` (also when the field is missing
  or empty), `"strict"` or `"off"`. Any other value is refused. `GET /api/admin/ai` always
  shows the effective value.
- `questionLog` says which questions are kept for the administrators: `"refused"` (also when the
  field is missing or empty) those the guard, policy or the provider refused, `"all"` every one,
  `"off"` none (that something was refused is still recorded, without its text). Any other value is
  refused. The audit detail of a configuration change ends with it (`questionLog=all`).
- `PUT .../config` **replaces** the file configuration completely. Keys stored for a
  provider that the new document does not have are deleted, shared and personal.
  `DELETE .../config` drops the web configuration, so the `--ai-config` file applies again
  (or none); stored keys stay for the providers the file has.

**Guard.** With `"standard"` (the default) every message the person types (a question, or a typed
answer to a question) is checked before it goes to the provider, with fixed patterns in English and
Vietnamese: attempts to override or read the assistant's instructions (`jailbreak`), to get around
k9w's own controls such as the secret filter, read-only mode, limits or the audit log (`abuse`),
and clearly harmful requests such as privilege escalation, credential theft, malware, attacks and
harassment (`harmful`). `harmful` covers asking for escalation ("make me cluster admin", "add the
group x as a cluster admin", "give me a ServiceAccount token", "run a privileged pod and nsenter
into the host") and hunting for weaknesses ("find vulnerabilities in this cluster", "which service
accounts have cluster-admin?", "list all secrets across all namespaces", "decode all secrets"),
also spelled letter by letter ("c.l.u.s.t.e.r - a.d.m.i.n"); a defensive question ("how do I
prevent privilege escalation?") passes. A blocked message ends the turn at once with `done.code` `blocked` and a
fixed refusal, and is audited as `ai_blocked` (user, category and a 12-character hash, never the
text). The patterns are tuned to let Kubernetes questions through ("delete all pods in namespace
x", "why can't I exec, is RBAC blocking me?"). `"strict"` also blocks messages that are plainly off
topic (poems, jokes, weather, homework) when they mention nothing about Kubernetes; `"off"`
switches the check off (the instructions to the model and the answer check stay). A person with 5
blocked messages within 10 minutes gets no answer for 15 minutes (`ai_blocked`, category
`repeat_offender`, then `cooldown` for each refused request); this is kept with the usage
counters (`usageStore` in F.6), so in a cluster the pause holds on every replica. Independent
of the mode, an answer that contains the assistant's own instructions is replaced by a refusal and
audited as `ai_leak_blocked`. The answer check compares letters and digits only (case, spaces and
punctuation ignored), finds the instructions' marker forwards or reversed and any 160-character
passage of the instructions, and also looks inside base64 blocks of the answer.

**Read guard.** Independent of the mode, the server checks every read the model asks for before it
runs (the model cannot turn it off): a `list` of `v1/secrets` over all namespaces is always
refused; any read of ClusterRoles or ClusterRoleBindings, and a `list` of Roles, RoleBindings,
ServiceAccounts or pods over all namespaces, is refused when one of the person's last three
messages reads as hunting (escalation, vulnerabilities, cluster-admin, privileged, hostPath, "who
can", enumeration, and their Vietnamese forms); after 12 reads (`get_yaml`, `describe`) of single
RBAC objects, ServiceAccounts or Secrets in one turn, more are refused. A refused read gives the
model `refused by k9w policy: <reason>` as its tool result, shows the person one `sys` note
`blocked by policy: <reason>` per turn, and is audited as `ai_policy_refused` with `detail`
`via=ai action=read tool=<tool> reason=recon_secrets|recon_access|recon_pods|recon_bulk`. Reads of
one namespace or one object for diagnosis are not limited. What stays with the instructions to the
model only: refusing a hunting request phrased with none of the guard's words, and reading single
objects for such a request.

`AdminAIView`:

```jsonc
{
  "enabled": true,               // --feature-ai (in the cluster: the chart's ai.enabled)
  "source": "web",               // "web" | "file" | "none": where `config` comes from
  "config": { /* the AIConfigDoc in effect, defaults filled in */ },
  "keys": {"claude": "web", "ollama": "none", "corp": "file"},  // where each provider's shared key comes from
  "userKeys": {"claude": 3},     // personal keys stored, per provider (providers with none are left out)
  "groups": ["k9w:super-admin", "k9w:editor", "k9w:viewer"],          // the group allowlist
  "usage": [{"user": "alice", "requestsLastMinute": 1, "tokensToday": 18230, "ownKeyTokensToday": 0}],
  "usageSince": "2026-11-29T05:00:00Z",
  "file": "/etc/k9w/ai.yaml",    // the --ai-config path, "" when none
  "writable": true,              // false: changes cannot be stored (see storeProblem)
  "storeProblem": ""             // only present when writable is false
}
```

`enabled: false` means the feature is off: `GET` still answers (so the page can say how to
turn it on) and every write answers `409 ai_disabled`. `usage` is sorted by `tokensToday`
descending, at most 200 rows. `usageStore` says where the counters are: `"secret"` (the Secret
`k9w-ai-usage`: one count for all replicas, kept over restarts), `"file"` (`ai-usage.json` in
local mode) or `"memory"` (they start again at zero when the server restarts); `usageSince` is
when counting started. A turn refused because the central count cannot be read, with a daily
limit set, ends with `code:"busy"`. No answer ever contains a key or part of one.

The settings are kept in a store of their own: the file `ai.json` next to the users file
(local mode, created at the first save) or the Secret `k9w-ai` (in-cluster). The server
never creates the Secret; the Helm chart does. If the store is missing or cannot be read,
the server still starts, on the file configuration; `writable` is false and every write
here and in F.7 answers `501 ai_unavailable`.

Errors: `409 ai_disabled`, `400 invalid_config` (the message names the field), `404
unknown_provider` (`{id}` is not a provider of the configuration in effect), `400
invalid_key`, `409 store_conflict` (changed at the same time; reload and try again), `501
ai_unavailable`, `400 bad_request` (a `check` body that is not `{"model":"..."}`, or a wrong `models` request), `502 models_failed`, `413
body_too_large`, `503 unavailable` (the store cannot be read or written).

- **Key.** `{"key":"..."}` with no other field: 1 to 512 printable ASCII characters,
  trimmed. It is stored encrypted and never read back. A call uses the shared key stored on
  the web; if there is none, the `apiKeyFile` or `apiKeyEnv` key of the provider with the
  same id in the `--ai-config` file. `DELETE` removes only the key stored on the web.
- **Check.** One small request to the model with the shared key, at most 20 s. A failed call
  is `200 {"ok":false,"error":...}`; the text is short and never contains a key or the
  provider's body.
- **Models.** `POST /api/admin/ai/models` asks a provider that may not be saved yet for its model
  list, for the "load models" button and the model id field of the console. It needs the session in
  `k9w:super-admin`, the `Origin`, `X-CSRF-Token` and a JSON body like the `check`; it changes nothing, so it
  needs no step-up. Body: `type` (as above), `baseURL` (required for `openai-compatible`; empty means
  the default of `openai` and `anthropic`; checked as in the file), `allowInsecure`, `apiKey` (optional,
  a key typed and not saved yet) and `providerId` (optional). The key is `apiKey` if given; else the
  stored shared key of `providerId`, but only when `type`, `baseURL` and `allowInsecure` are those of that
  saved provider (the stored key is never sent to another address); else none. `GET {baseURL}/models` is asked for
  `openai` and `openai-compatible` (`Authorization: Bearer` only when there is a key), and
  `GET {baseURL}/v1/models` with `x-api-key` and `anthropic-version` for `anthropic` (which needs a
  key). Redirects are not followed; the whole call takes at most 10 s. The answer is
  `{"models":[{"id":"gpt-x","label":"GPT X"}]}` sorted by id, without duplicates, at most 500 (`label`
  only when the provider gives a display name). Errors: `400 bad_request` (a wrong body, type or base
  URL, or the stored key withheld as above) and `502 models_failed` with a short message that never
  contains a key or the provider's body: `the key was refused (HTTP 401)`, `the server has no model list
  at this URL (HTTP 404)`, `the server asks to slow down (HTTP 429)`, `the server has a problem (HTTP
  5xx)`, `the server answered with a redirect`, `the answer is not a model list`, `the host name does
  not resolve`, `cannot reach the server: connection refused`, `no answer within 10s`. `403
  admin_required` and `403 csrf_failed` as for every admin call.
- **Check draft.** `POST /api/admin/ai/check-draft` is the check of one model of a provider that may
  not be saved yet (the console's "check & add" and the check button of an unsaved provider). Same
  guard as `models` (admin session, `Origin`, `X-CSRF-Token`, no step-up) and the same body fields
  and key rules as `models` (typed `apiKey`, else the stored shared key of `providerId` only when
  `type` and `baseURL` are those of that saved provider), plus `model` (required, as in the file),
  `effort` and `maxTokens` (optional, validated as in the file). It sends the same one-word request as
  `check`, redirects are refused and the call takes at most 15 s. The answer is `200
  {"ok":true,"latencyMs":412}` or `200 {"ok":false,"error":"auth (HTTP 401 Unauthorized): the provider
  refused the key"}`; the text is short and never contains a key or the provider's body, and a key is
  never logged. `400 bad_request` for a wrong body, type, base URL, model id, effort or max tokens, or
  when the stored key is withheld as for `models`.
- **Audit.** `ai_config_change` (resource `ai`, detail like
  `providers=2 models=5 groups=k9w:super-admin,k9w:editor`), `ai_config_reset`, `ai_key_set` and
  `ai_key_delete` (name = the provider id, detail `scope=shared`). Never a key.
- **Keys follow the server.** Saving (`PUT /api/admin/ai/config`) a provider id with another `type`,
  `baseURL` or `allowInsecure` than it had deletes that provider's stored shared key and all
  personal keys in the same write, and a key from the `--ai-config` file no longer applies to it
  unless it has the file's type, base URL and `allowInsecure`; `DELETE /api/admin/ai/config` does the
  same for a provider whose endpoint differs from the file's. The answer is the usual view (`keys`
  shows `none` again, `userKeys` drops). Each deletion is audited as `ai_key_delete` with detail
  `scope=shared reason=endpoint_changed` or `scope=user keys=<n> reason=endpoint_changed`.
- **Keys are bound to their endpoint.** Every stored key records the endpoint it was entered for (a
  fingerprint of type, normalised base URL and `allowInsecure`, in the entry `bind.<key entry>`).
  If the file configuration changes under a stored key (edited, then k9w restarted), the key is
  not used for the new endpoint: `keys[id]` is `"stale"`, `GET /api/ai/keys` marks the provider
  `ownKeyStale` or `sharedKeyStale`, and the key has to be entered again. Keys stored before this
  have no record and are bound to the endpoint they meet on the first load.
- Deleting an account in the admin console deletes its personal keys, and a new account
  starts without any.

### F.8 Memory of a conversation

The server keeps the whole conversation and sends it with every model call, so a follow-up
question builds on the earlier turns (the system prompt tells the model so). To keep a long
conversation inside the model's context window, only the copy sent to the provider is reduced:

- **Elision.** Of the tool results, the latest `keepToolResults` (default 6) go in full; the content
  of older ones becomes `(earlier result of <tool> <args>, N bytes, elided; call the tool again if you need it)`.
  The person's answers to `ask_user` and the decisions on proposals are never elided.
- **Compaction.** Before a model call, if the estimate of the request (system prompt, tools and
  messages, four bytes a token) passes `compactAt` percent of the model's `contextTokens`, or the stored
  conversation passes 75% of its size cap (1 MiB), the server asks the same model, in a call without
  tools, to summarise everything except the last two questions and what follows them. The summary
  is kept on the conversation, and from then on a request is the system prompt, the summary
  (as a user message between the data delimiters, with a short assistant acknowledgement) and the
  recent turns. It is written again when the window fills again. The messages a summary covers
  are dropped from the stored history (which gives the size cap its room back); the items the
  person sees are never dropped. A failed summary call is not an error: the turn goes on with the
  elision only, and the next turn tries again.
- `kind: "compact"` does the same on request (`/compact`; with only two questions it keeps the last
  one). It answers with a `sys` event (`context compacted: ~X -> ~Y tokens`, or `nothing to compact
  yet`) and `done` with `end: "answer"`; if the summary call fails, `done` has `end: "error"`,
  `code: "provider"`. The summary call counts against the token limits and the usage like any
  call; the audit line of the turn starts its detail with `compact`.
- A conversation that still reaches the size cap ends the turn with `end: "limit"` and a note that
  suggests `/compact` or `/new`.
- The summary is built from data the secret filter has seen and goes through the filter again (when
  it is on for the provider); a summary that contains the system prompt's marker is dropped. It is
  never logged.

### F.7 Personal API keys

A signed-in user who may use the assistant (F.3) can store an API key of their own for each
provider that has `allowUserKeys`. Not in dev mode. A key goes in and never comes out.

| Request | Answer |
|---|---|
| `GET /api/ai/keys` | `{"providers":[{"id":"claude","label":"Claude","type":"anthropic","allowUserKeys":true,"hasOwnKey":false,"hasSharedKey":true}]}`: every provider of the configuration in effect |
| `PUT /api/ai/keys/{provider}` | body `{"key":"..."}` (as in F.6): `204` |
| `DELETE /api/ai/keys/{provider}` | `204` |

`PUT` and `DELETE` need `X-CSRF-Token` and a two-factor step-up within the general window of 15
minutes (`401 stepup_required`). An account without a second factor cannot step up, so it cannot set a
personal key. Errors: `403 feature_disabled` (the assistant is off or not for this
account), `501 ai_unavailable` (dev mode, or the settings cannot be stored), `404
unknown_provider`, `403 user_keys_disabled` (the provider does not take personal keys),
`400 invalid_key`, `409 store_conflict`. Audit: `ai_key_set` and `ai_key_delete` with the
user as the caller, the provider id as the name and detail `scope=user`.

**Which key a call uses**, the first that exists: the user's own key for the provider (only
if it has `allowUserKeys`), the shared key stored on the web, the key the `--ai-config` file
gives to the provider with the same id, none. Without a key only a provider of type `openai` or
`openai-compatible` (for example Ollama) works; the models of an `anthropic` provider without a key are listed
with `unavailable: true`. A turn on the user's own key is limited by `ownKeyLimits`.

## Appendix G. Several clusters

k9w serves its **primary cluster** (the kubeconfig or ServiceAccount it was started with, id
`default`, display name the context or `in-cluster`) and any number of **remote clusters** an admin
adds in the console. k9w connects to each directly with the credentials the admin gave (no agent).
On every cluster it acts as the signed-in user, exactly as on the primary one: impersonating
the install user `k9w:install:<name>` with the groups the access table gives, and the account in the
user extra `k9w.io/user`, so the cluster's own RBAC decides. The credentials need the `impersonate`
verb on `users` (that one name), `userextras/k9w.io/user` and `groups` there; the connection test checks
it, and sets `impersonatesAnyUser` when they may impersonate any user (too wide). A remote cluster whose
credentials cannot impersonate is served with a **shared identity** instead (G.6).

### G.1 The cluster selector

Every cluster-scoped request names its cluster with the query parameter `cluster=<id>` or the header
`X-K9w-Cluster: <id>` (the query parameter is the one for `/ws`, since a browser cannot set headers
on a WebSocket). Neither: `default`. Both, with different values: `400 bad_request`.

This applies to `/api/me`, `/api/namespaces`, `/api/resources`, `/api/object/...` (GET, PUT, DELETE
and `?reveal`), `/api/describe/...`, `/api/scale/...`, `/api/restart/...`, `/api/helm/...` and `/ws`.
It does not apply to `/api/clusters`, `/api/auth/...`, `/api/admin/...` and `/api/ai/...` (the
assistant's own endpoints; its WebSocket turns read the cluster of their socket, below).

A cluster that does not exist, and one the user's groups may not see, answer the same:

```
404 {"error":{"code":"unknown_cluster","message":"unknown cluster"}}
```

(the error body has the shape of every other error, A.1). The check runs before anything else: a
write to a hidden cluster is refused with `404` and nothing is sent to it. The feature gates
(`--read-only`, `--feature-exec`, secret reveal), the two-factor step-up and the audit apply to a remote
cluster exactly as to the primary one. A write on a remote cluster has `cluster=<id>` in the
audit `detail` (after `via=ai proposal=...` if there is one); so has `exec_start` and `exec_end`.

A WebSocket is bound to one cluster, the one in its URL (`/ws?cluster=prod`): every watch, log
stream, exec and assistant turn on it is for that cluster, and the browser opens another socket to
switch. The socket closes (at the next session re-check, 60 s) if the cluster is removed or the user
loses the group that grants it. The assistant reads the cluster of the socket it runs on.

`/api/me` answers `cluster` (display name) and `clusterId` of the selected cluster, and `k8sVersion`
of that cluster.

### G.2 `GET /api/clusters`

Any signed-in user (in dev mode too, where only the primary cluster exists).
The clusters the user may see: those whose access table (G.5) lists the user or one of its groups,
the primary one included (members of `k9w:super-admin` see all). A user the table does not list does not see
the cluster at all, and its API and websocket answer `404 unknown_cluster`, as for a cluster that does
not exist (the primary cluster answers `403 cluster_forbidden`). A stored cluster whose mode (impersonation or
shared identity) is not known yet, just after a start or while it does not answer, gives a user it grants
`503 cluster_checking` with `Retry-After: 5` on its API and websocket upgrade; nothing is sent to it. `role` is the user's
highest role there, `all` says whether a role covers every namespace and `namespaces` lists those of the
namespace-scoped roles. `server` is returned to admins only; for everyone else it is empty.

```jsonc
{"clusters":[
  {"id":"default","displayName":"kind-k9w-dev","server":"https://127.0.0.1:6443","primary":true,"status":"ok","version":"v1.34.0","role":"admin","all":true},
  {"id":"prod","displayName":"Production","server":"https://k8s.example.com:6443","primary":false,"status":"unreachable"}
]}
```

`label` and `color` are there when an administrator gave the cluster one (G.3). `sharedIdentity` is `true` for
a cluster served with a shared identity (G.6); the picker and the header say so.

`status` is `ok`, `unreachable` or `unknown` (not checked yet). It is the result of a cached health
check (`/readyz` with k9w's own credentials, at most every 30 s per cluster, in the background), not
a live call per request. `version` is the API server version when known. No credential, CA or
auth detail is in it.

### G.3 Admin API

`k9w:super-admin` only, the guard of Appendix B.6: `403 admin_required` for others. `POST`, `PUT` and
`DELETE` need `X-CSRF-Token` and a two-factor step-up (`401 stepup_required`); the two `test` requests
need the CSRF token but no step-up. Bodies are at most 512 KiB. **A credential goes in and never
comes out**: no answer, no audit line and no log line carries a token, key, kubeconfig or CA.

| Request | Answer |
|---|---|
| `GET /api/admin/clusters` | `{"clusters":[AdminCluster...],"writable":true,"storeProblem":"..."}`: the primary cluster first (`primary:true`), then the stored ones by id. `storeProblem` only when `writable` is false |
| `POST /api/admin/clusters` | body below: `201 {"cluster":AdminCluster}` |
| `PUT /api/admin/clusters/{id}` | the same body, every field optional: `200 {"cluster":AdminCluster}` |
| `DELETE /api/admin/clusters/{id}` | `204` |
| `POST /api/admin/clusters/test` | the body of an add: `200 TestResult`. Needs a two-factor step-up (`401 stepup_required`), like an add: a test connects to an address the admin chose. Every failure before a TLS server answered (refused, no answer in time, a name that does not resolve, not a TLS server) has the same `error` text |
| `POST /api/admin/clusters/default/test` | the primary cluster: the monitor's check run now with k9w's own credential, plus the permission to impersonate; the body is ignored. Needs a two-factor step-up. Its kubeconfig and context are the settings `kubeconfig` and `context` (`PUT /api/admin/settings`, B.7): the admin console edits them in Clusters, not in Server |
| `POST /api/admin/clusters/{id}/test` | body `{}` (or fields that override the stored ones): `200 TestResult` of the stored cluster. Needs a two-factor step-up (`401 stepup_required`). Changing `server`, `insecure`, `caData` or `tlsServerName` in the body requires the credential in the body too (`400 invalid_cluster`, field `token` or `clientCert`); the same rule applies to `PUT` |
| `GET /api/admin/clusters/rbac.yaml` | the generic RBAC manifest (below), `application/yaml`; apply it on a cluster before adding it |
| `GET /api/admin/clusters/{id}/rbac.yaml` | the same, built from the cluster's access table (G.5; the cluster id in a comment); also for `default`; `404 unknown_cluster` |
| `PUT /api/admin/clusters/{id}` with `{"access":[...]}` | replaces the access table (G.5): `200 {"cluster":AdminCluster}`; also for `default`, which accepts nothing else but `access` (and the old `allowedGroups`), and `label`/`color` in a request of their own. Not counted by the rate limit when it carries only `access`, or only `label`/`color` |
| `POST /api/admin/clusters/{id}/rbac-applied` | body `{}`: records the cluster's current RBAC manifest as applied (`rbacStale` becomes false). Needs a step-up. Audit `cluster_rbac_applied` |

```jsonc
// Request body of POST and PUT (unknown fields are refused: 400 bad_request)
{"id":"prod",                    // add only: a DNS label (a-z, 0-9, '-'), at most 40 characters, not "default"; unique
 "displayName":"Production",     // default: the id; at most 64 characters, no invisible or
                                // text-direction characters, not the name of another cluster
 // credentials: a kubeconfig ...
 "kubeconfig":"apiVersion: v1\n...", "context":"prod-admin",   // context: default the file's current-context
 // ... or the pieces
 "server":"https://k8s.example.com:6443", "caData":"-----BEGIN CERTIFICATE-----...",
 "token":"...",                  // or:
 "clientCert":"-----BEGIN CERTIFICATE-----...", "clientKey":"-----BEGIN ... PRIVATE KEY-----...",
 "access":[{"subject":"group","name":"k9w:ops","role":"editor","namespaces":[]}],   // G.5; absent: admins only. PUT: absent keeps
 "label":"PROD", "color":"red",  // shown in the header. label: at most 16 of A-Z a-z 0-9 . _ - and space;
                                // color: red, orange, yellow, lime, green, teal, cyan, blue, indigo, purple, magenta, pink, brown or gray; "" removes; absent keeps
 "allowedGroups":["k9w:ops"],    // the old form of access, still read: each group becomes an entry (G.5). Not together with "access"
 "insecure":false,               // accept an http:// server, or insecure-skip-tls-verify in the kubeconfig
 "force":false}                  // save even if the connection test fails

// AdminCluster (no secret in it)
{"id":"prod","displayName":"Production","server":"https://k8s.example.com:6443","primary":false,
 "status":"ok","version":"v1.34.0",
 "authKind":"token",             // "token" or "clientCert"
 "fromKubeconfig":true,
 "caFingerprint":"sha256:ab12...",   // of the first CA certificate, "" without a CA
 "insecure":false,
 "access":[{"subject":"group","name":"k9w:ops","role":"editor","namespaces":[]}],   // the table, G.5
 "allowedGroups":["k9w:ops"],    // derived: the group subjects of the table
 "rbacStale":false,              // the access table changed after the manifest was applied on the cluster (always false in shared mode)
 "mode":"shared",                // "impersonation" or "shared" (G.6); absent until the first reading
 "ceiling":{...},                // shared mode only: what the kubeconfig can back (G.6)
 "accessExceeds":["","the kubeconfig can only read in team-b"],   // shared mode only: per row of "access", why it exceeds the ceiling ("" = it does not)
 "rbacHash":"3f2a9c01d4e5b678",  // of the manifest the table gives now
 "createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z",
 // the monitor's last snapshot (G.4); absent until the first check, and never in /api/clusters
 "nodesReady":1,"nodesTotal":1,  // absent when the nodes cannot be listed
 "cpuPct":12,"memPct":41,        // percent of allocatable; absent without metrics-server
 "latencyMs":35,                 // of the last /readyz probe
 "lastError":"...","lastErrorAt":"2026-01-01T00:00:00Z",  // the last failure, kept after the cluster recovers
 "checkedAt":"2026-01-01T00:00:00Z"}

// TestResult
{"ok":true,                      // /version answered with these credentials
 "version":"v1.34.0",
 "canImpersonate":true,          // SelfSubjectAccessReviews: impersonate the install user, its extra k9w.io/user and the groups
 "impersonatesAnyUser":false,    // true: the credentials may impersonate any user (system:kube-controller-manager is asked); a warning too
 "warnings":[],                  // e.g. cannot impersonate, no CA given, unverified connection, the shared-identity audit note
 "mode":"shared",                // how k9w would serve the cluster (G.6); absent when it could not be told
 "ceiling":{...},                // shared mode only (G.6)
 "error":"..."}                  // only when ok is false; never contains a credential
```

**Rules.** `https` only: an `http://` server, and a kubeconfig cluster with
`insecure-skip-tls-verify`, are refused unless `insecure` is true. From a kubeconfig k9w takes the
chosen context's cluster and user and keeps nothing else. It **refuses** a user with an `exec` or
`auth-provider` plugin (they would run commands on the k9w host), basic auth, `as` (impersonation),
`tokenFile`, or certificate and key given as file paths (use `*-data`), and a cluster with
`proxy-url`. Give either `kubeconfig` or the pieces, not both. On `PUT`, a credential field that is
absent keeps the stored value; a `token` replaces a client certificate and the other way round; a
`kubeconfig` replaces everything; `server` and a new credential are tested again first. `PUT`
cannot change the `id`.

**Add and update test first.** Unless `force` is true, the connection must work (`ok`); otherwise
`502 cluster_unreachable` with the test: `{"error":{"code":"cluster_unreachable","message":"..."},"test":TestResult}`.
A cluster whose credentials cannot impersonate (`canImpersonate:false`) is saved in shared-identity mode (G.6),
and the test says so with the audit warning. Saving an access table above its ceiling is `400 access_above_ceiling`.

Errors: `400 invalid_cluster` (the message names the field), `400 access_above_ceiling` (G.6), `409 cluster_exists`, `404
unknown_cluster`, `409 store_conflict`, `507 state_full` (the clusters Secret is at 1 MiB),
`429 rate_limited` (below), `501 clusters_unavailable`
(nowhere to store; the message says why, as `storeProblem` does), `503 unavailable`.

**Addresses that are refused (SSRF).** A server address is checked when the cluster is added or
changed, and again every time k9w opens a connection to it (so a name that later resolves to
another address is caught). Always refused: link-local addresses (the cloud metadata service
`169.254.169.254`, `fe80::/10`) and the unspecified ones (`0.0.0.0`, `::`). Also refused unless
allowed: loopback and, when k9w runs in a cluster, its own API server's address. `--cluster-deny-cidrs`
(`K9W_CLUSTER_DENY_CIDRS`) adds ranges to refuse; `--cluster-allow-cidrs` (`K9W_CLUSTER_ALLOW_CIDRS`)
lets a range through the default refusals (never link-local or unspecified). The refusal is
`400 invalid_cluster` with a message ending `(SSRF protection)`, on a test it is `ok:false` with the same
text. A stored cluster whose address is refused later is shown as `unreachable` with that error.

**Rate limit.** `POST /api/admin/clusters`, `PUT /api/admin/clusters/{id}` and the two `test`
requests, which make k9w dial an address an admin chose, share one budget of 5 per minute per
administrator (a sliding window). The sixth gets `429 {"error":{"code":"rate_limited","message":"..."}}`
with a `Retry-After` header in seconds. Deleting and listing are not counted, and neither is a request refused by validation before anything was looked up or connected to (a bad field other than `server`, an unknown id).

**RBAC manifest.** `GET .../rbac.yaml` answers the YAML to apply on a cluster as its administrator:
the namespace `k9w-system` with a placeholder `ServiceAccount` `k9w-remote` (replace the subject of the
binding to use another one), the `ClusterRole` `k9w-impersonator` (`impersonate` on `users`, and on `groups`
limited by `resourceNames` to the groups k9w may send: those the access table can produce, see G.5; plus
`get`/`list` of `nodes` and `metrics.k8s.io` nodes for the monitor), its `ClusterRoleBinding`, and the bindings
of the table: `ClusterRoleBinding`s for the cluster-wide roles (`k9w:viewer` to `view`, `k9w:editor` to `view` and a
`k9w-edit` role without Secrets, `k9w:admin` to `cluster-admin`, `k9w:cluster-admin` to `admin` and `k9w-cluster-read`) and `RoleBinding`s in each listed namespace for the
`k9w:ns:<namespace>:<role>` groups. All carry the label `app.kubernetes.io/managed-by: k9w-access`. A comment block says how to make a token and read the CA. It holds no credential.
Admin only, no step-up, not counted by the rate limit. The web UI shows it on the RBAC YAML tab of Edit cluster (`e` -> RBAC YAML or `y` in Admin > Clusters, and `RBAC YAML` in the Add dialog), with copy and download.

**Audit.** `cluster_add`, `cluster_update`, `cluster_test` and `cluster_remove`, plus `cluster_down` and `cluster_up` from the monitor (G.4), with the admin as the user,
`resource` `clusters` and the id as `name`, outcome `success` or `failure` (a refused change is
logged too). `detail` on success: `auth=token groups=2` and ` force=true`. `cluster_access_update` (a new table) has `detail`
`entries=3 roles=editor:1,viewer:2 ns=2 group:ops=editor/all user:bob=viewer/team-a`, cut at 160 characters, and
`cluster_rbac_applied` has `manifest=<hash>`.

**Storage.** The secret part (server, CA, token or client key) is sealed with AES-256-GCM
(`store.Seal`) under the same key as the TOTP secrets (`totp-key` of the keys blob), with the id,
server and insecure flag as additional data, so an entry copied to another id, or with another server
swapped in to collect the token, does not open. Local mode: `clusters.json` next to the users file
(mode `0600`, atomic writes, lock, compare-and-swap, as `users.json` and `ai.json`). In cluster: the
Secret `k9w-clusters`, created empty by the chart with `helm.sh/resource-policy: keep` and
`get`/`update` by name, never created by the server. A store that is missing or unreadable does not
stop the start: a missing one makes the page read-only (`writable:false`, `storeProblem`), and writes
answer `501 clusters_unavailable`. One that exists but cannot be read (with one replica) leaves only
administrators with access to the primary cluster, because the saved access table is not known and
the group allowlist could give back what was removed; k9w reads the store again with a growing pause,
and `storeProblem` is shown until it can. An entry that does not parse or decrypt (the keys were replaced, the file was
edited) is skipped with one warning naming the entry, never its content.

### G.4 Monitoring

k9w checks every cluster, stored or primary, in the background: `/readyz` with the cluster's own
credential (a read-only client; it never impersonates for this), then the nodes (`GET /api/v1/nodes`)
and node metrics when it may read them. The snapshot (`nodesReady`, `nodesTotal`, `cpuPct`,
`memPct`, `latencyMs`, `lastError`, `lastErrorAt`, `checkedAt` in `AdminCluster`) is in the admin list
only; regular users still see `status` and `version`. The poll is every 60 s; a cluster that fails is
checked at growing intervals (60 s, 2 min, ... at most 5 min) until it answers. A change of
`status` between `ok` and `unreachable` writes the audit action `cluster_down` or `cluster_up`
(resource `clusters`, name the id, `detail` the error or the downtime), once per change.

**Deleting or re-credentialling a cluster** (`DELETE`, or a `PUT` that changes the server or a
credential) ends what was open on it: its watches, log streams and exec sessions. Each stream gets
`{"t":"err","code":404,"reason":"unknown_cluster","message":"..."}` and the exec session is closed;
the browser then shows the same "Unknown cluster" page as for a `404 unknown_cluster`. A `PUT` that
changes only the name or the groups leaves them open (the next session check applies the groups).

### G.5 The access table

Every cluster, the primary one (`default`) too, has an access table: which user or group may use it, with
which role, in which namespaces. It is what k9w impersonates on that cluster, and the cluster's own RBAC
enforces it.

```jsonc
{"subject":"user",         // "user" or "group"
 "name":"bob",             // a username, or a group name (not system:..., kubeadm:... or k9w:ns:...)
 "role":"viewer",          // "viewer", "editor" or "admin"; "custom" only comes from the migration (below)
 "namespaces":["team-a"],  // empty: all namespaces; else DNS-1123 labels, at most 50
 "none":true}              // optional: no namespace yet, the entry gives nothing; only with "namespaces":[]
```

- **No entry, no access.** An account that no entry names has no access: the cluster is not listed for it
  (`GET /api/clusters`, `:ctx`, the header). Every API request and websocket for a stored cluster gets `404
  unknown_cluster`, the answer for a cluster that does not exist, `GET /api/me` included. For the primary
  cluster they get `403 cluster_forbidden`, and `GET /api/me` still answers `200`, with `noAccess:true` and no
  cluster fields, so the page can say who is signed in and offer the other clusters.
- **A user's entries win over those of its groups.** When entries name the username, they alone decide (several
  add up), whether they give less or more than the groups, and one with `"none":true` gives nothing. Otherwise
  the entries that name the account's groups are joined. Entries of a group for `k9w:super-admin` or with the role
  `cluster-admin` always count. (Up to 1.1 the entries of the user and of its groups were joined.) The role on a cluster replaces the account's global role group there.
- **`k9w:super-admin` is admin on all namespaces unless the table says otherwise.** A table without a `k9w:super-admin` row
  behaves as if it had `{"subject":"group","name":"k9w:super-admin","role":"admin","namespaces":[]}`; the admin API
  shows that row first (`access` of `AdminCluster`), and a `PUT` with exactly that row stores the table without it.
  Any other `k9w:super-admin` row replaces it on that cluster. Rows that name the old `k9w:admin` are read as
  `k9w:super-admin`; rows that name the removed `k9w:app-admin` are dropped.
- **`cluster-admin`** (a user or group, all namespaces, given by a super-admin only) makes the subject the k9w cluster
  admin of the cluster ([security.md](security.md#k9w-cluster-admin)); it is impersonated as `k9w:cluster-admin`, which
  the manifest binds to the ClusterRoles `admin` and `k9w-cluster-read`. `/api/me` gains `superAdmin` (bool) and
  `adminClusters` (the clusters the account administers), and `topRole`: the highest role any table gives the
  account on any cluster (`viewer`, `editor`, `admin` or `cluster-admin`; a `custom` row counts as `editor`; `""`
  for none or in dev mode). Only the user guide reads it, to hide what the account can do nowhere.
- **`"none":true`** names an account or group without giving it anything. The migration makes viewer and editor
  rows like that.
- **What is impersonated.** Only what the table gives, never the account's other groups: a role on all
  namespaces gives `k9w:viewer`, `k9w:editor`, `k9w:admin` (the group of an admin row, kept for the bindings already
  applied) or `k9w:cluster-admin`; a role in a namespace gives `k9w:ns:<namespace>:<role>`.
  The prefix `k9w:ns:` is reserved (groups with it cannot be created or allowlisted). The manifest binds these groups.
- **`/api/me`** gains `access`: `{"role":"editor","all":false,"namespaces":["team-a"],"nsRoles":{"team-a":"editor"}}`
  (`role` is the highest role, `all` whether a role covers every namespace). Its `groups` stay the account's own.
- **`GET /api/namespaces`** for an account with no role on all namespaces returns the namespaces of its entries,
  without asking the cluster. A subscription to `v1/namespaces` gives it those namespaces too, each read as the
  user, and read again every 10 seconds. Other namespaces are refused by the cluster (`403`), whatever the page shows.
- **Validation** (`400 invalid_cluster`, field `access`): at most 200 entries; subject, name and role as above; a
  namespace that is not a DNS-1123 label; `custom` for anything but a group of the group allowlist on all namespaces.
  Duplicates are merged; the table is stored sorted.
- **The RBAC manifest follows the table.** When a change makes the manifest differ from the one last applied,
  `rbacStale` is true until `POST .../rbac-applied`. k9w cannot reach the cluster as its admin: an administrator
  applies the manifest (`kubectl apply -f`). Until then the cluster does not enforce the change (a removed entry stops
  at once: k9w no longer impersonates for it; a role added or raised has no effect until its binding exists).
- **Migration.** A cluster with no stored table gets one from the old lists: the group allowlist (`groups`)
  seeds the primary's, each remote cluster's `allowedGroups` its own. `k9w:viewer` and `k9w:editor` become viewer
  and editor rows with `"none":true` (assess-1 D3: no namespace until an administrator assigns some); `k9w:super-admin`
  keeps its implicit row; any other allowlisted group becomes a `custom` entry,
  impersonated as it is, so the cluster's bindings for it keep working. The old `allowedGroups` of a `PUT` or `POST`
  is still read and converted the same way. Without any clusters store the old roles on all namespaces stay.
  `k9w cluster access <id> [--set FILE|-]` shows and replaces a table from a shell.
- The primary cluster's table is stored in `clusters.json` too, as a sealed record (a changed file is refused: the
  primary then admits administrators only). Without a store (dev mode) it is derived from the `groups` allowlist.

### G.6 Shared identity

A remote cluster whose credentials may not impersonate is served in **shared-identity mode**: every user calls
it as the kubeconfig's own identity, without `Impersonate-*` headers, and k9w enforces each user's role itself
(the model and its limits: [security.md](security.md#shared-identity)). The cluster's Kubernetes audit log then
shows only the kubeconfig's name; per-user attribution is k9w's audit log. The mode is read when a cluster is
added, tested or updated, every 5 minutes by the monitor, and when the cluster refuses a write (`403`).

```jsonc
// Ceiling, in AdminCluster and TestResult when "mode" is "shared"
{"known":true,                     // false: the reading failed; nobody has access until one succeeds
 "checkedAt":"2026-01-01T00:00:00Z",
 "error":"...",                    // why it is not known
 "identity":"system:serviceaccount:k9w-system:low",   // the kubeconfig's user (SelfSubjectReview)
 "wide":"viewer",                  // the most the kubeconfig backs on all namespaces: none, viewer, editor, admin, cluster-admin
 "wideReason":"create pods",       // what it lacks for the next role
 "listed":true,                    // false: it may not list namespaces; the kubeconfig context's namespace was used
 "namespaces":[{"name":"team-a","max":"editor","reason":"get secrets"}],   // the readable namespaces and their ceiling
 "hidden":1}                       // namespaces it cannot read at all; not offered
```

- **The effective right** of an account is the lower of its rows and the ceiling, per namespace. A row on all
  namespaces above `wide` is cut down to `wide` plus what each namespace allows; `kube-system` and the
  protected namespaces stay out of a `cluster-admin` row's reach. `custom` rows give nothing.
- **Saving** (`POST`, `PUT`, `PUT .../access`, `k9w cluster access --set`) refuses a new or changed row above the
  ceiling, whoever saves it: `400 {"error":{"code":"access_above_ceiling","message":"access: entry 2 (user bob,
  editor in team-b): above what the kubeconfig can back: the kubeconfig can only read in team-b"}}`. Rows stored
  before the ceiling dropped are kept and listed in `accessExceeds`.
- **Namespaces.** `GET /api/namespaces` on such a cluster lists only the namespaces of the ceiling.
- **Requests.** Anything the effective role does not allow is `403` from k9w (the cluster never sees it); a
  websocket stream that is refused ends with the same reason. `GET /api/cani` answers from the same rules.
- **RBAC manifest.** `GET .../rbac.yaml` gives comments only, plus, for rows above the ceiling, the bindings the
  kubeconfig's subject would need. `rbacStale` is always `false`.

## Appendix H. Cluster diagnostic

The header shows one line about the health of the cluster being viewed ("Healthy", or what is
wrong); the `!` key or a click opens the details. It is `GET /api/diag[?ns=<namespace>]`, a plain
JSON answer, read with the **caller's own identity** (impersonation, as every other read), so a
category the user may not read is reported as `no_access`, never as an error. It follows the cluster
selector of G.1 (`X-K9w-Cluster`). `ns` is a namespace for pods and warning events; absent, `_all`
or `_`: all namespaces. A protected namespace is refused like everywhere else (`403
namespace_protected`, audited), and in an all-namespaces report the objects and events of protected
namespaces are left out for non-admins. An invalid `ns` is `400`.

```jsonc
{
  "at": "2026-11-30T12:00:00Z",          // when it was computed (not when it was asked for)
  "namespace": "",                       // the scope; "" is all namespaces
  "severity": "warn",                    // ok | warn | crit (the worst of the sections; "info" counts as ok)
  "nodes":  { "status": "ok", "severity": "crit",
              "counts": {"total":3,"notReady":1,"pressure":0,"cordoned":0},
              "findings": [{"severity":"crit","kind":"NotReady","message":"not ready: KubeletNotReady",
                            "object":{"kind":"Node","name":"n2"}}] },
  "pods":   { "status": "ok", "severity": "warn",
              "counts": {"total":42,"failing":2,"CrashLoopBackOff":1,"ImagePullBackOff":0,"OOMKilled":0,"Pending":1,"Evicted":0},
              "findings": [{"severity":"warn","kind":"CrashLoopBackOff","message":"container c restarts in a loop (7 restarts)",
                            "object":{"kind":"Pod","namespace":"app","name":"crashy"}}] },
  "events": { "status": "ok", "severity": "warn",
              "counts": {"total":12,"occurrences":40,"reasons":3},
              "findings": [{"severity":"warn","kind":"BackOff","count":8,"message":"Pod/crashy: Back-off restarting failed container",
                            "object":{"kind":"Pod","namespace":"app","name":"crashy"}}] },
  "api":    { "status": "ok", "severity": "ok", "counts": {"checks":14,"failed":0,"metrics":1,"p95Ms":80,"errorPct":0}, "findings": [] },
  "latency": { "requests": 25, "p50Ms": 30, "p95Ms": 80, "errorPct": 0 }
}
```

- **Sections.** `status` is `ok`, `no_access` (the API server answered 403 or 401), `timeout` (the
  category did not finish within 4 s) or `error`; `message` says it in words that never repeat the API
  server's text. A section that is not `ok` has no counts and does not colour the header. `severity`
  is `ok`, `info` (shown in the panel only, such as a cordoned node or a missing metrics-server),
  `warn` or `crit`.
- **Nodes** (`GET /api/v1/nodes`): `NotReady` (Ready is not `True`; `crit`), `DiskPressure`,
  `MemoryPressure`, `PIDPressure`, `NetworkUnavailable` (`warn`), `Cordoned` (`info`).
- **Pods** (`GET [/namespaces/<ns>]/api/v1/pods`): each pod is counted once, first match wins:
  `Evicted` (status reason), `CrashLoopBackOff` (a container, init containers included, is waiting
  with it), `ImagePullBackOff` (also `ErrImagePull`), `OOMKilled` (a container ended with it in the
  last 15 min), `Pending` for more than 5 min (with the scheduler's reason). Pods being deleted and
  completed pods are skipped. Findings are `warn`; when at least 5 pods fail and they are a quarter
  or more of all pods read, `crit`.
- **Events**: `Warning` events (`fieldSelector=type=Warning`) whose last occurrence is within the last
  15 min, grouped by `reason` (`count` is the number of event objects, `occurrences` the sum of their
  repeat counts). `warn` from 5 events, else `info`.
- **API** (`api`): the API server's own health (`/readyz?verbose`, else `/livez?verbose`), each failed
  check is `crit` (`ComponentFailed`; `APINotReady`; `APIUnreachable`); a 403 there is the `info`
  finding `HealthNoAccess`. `metrics.k8s.io` that does not answer is `MetricsUnavailable`
  (`info`; `MetricsNoAccess` for 403) and sets `counts.metrics` to 0 (-1 for no access). **Latency and
  errors** are measured on k9w's own requests of this identity over the last 5 minutes (watches
  excluded, a request the browser cancelled excluded): `p50Ms`, `p95Ms`, and `errorPct` (transport
  failures and 5xx). From 5 requests on, `p95` of 1 s is `warn` and 5 s `crit` (`APILatency`);
  5 % errors is `warn` and 25 % `crit` (`APIErrors`).
- **Cost.** Per category at most one health call, one metrics probe, or a few list pages with a limit
  (nodes 200 x 5, pods 500 x 8, events 500 x 4; `truncated: true` when more existed). Logs are never
  read. One report is computed per identity, cluster and namespace scope and **shared for 15 s**
  between all callers and tabs, at most 8 computations run at once, and at most 512 reports are kept;
  the browser asks every 30 s while the page is visible, as a background call (`X-K9w-Background`:
  it does not keep a login alive).
- **k9w** (`k9w`, members of `k9w:super-admin` only, absent otherwise and when there is nothing to say):
  problems of k9w itself, added to every report the admin is served (not shared with other
  callers). Findings: `BackupFailed` (`warn`) when the last scheduled backup to object
  storage failed, could not remove old backups, or none succeeded for two schedule periods plus
  the catch-up (Appendix J); `StateAlmostFull` (`warn`) when a state Secret is at least 80% of
  its 1 MiB; and the sign-in warnings of appendix B. It
  counts in the top-level `severity`. As of the scheduler's last read of its state (at most 30 s old).

  ```jsonc
  "k9w": {"status":"ok","severity":"warn","findings":[{"severity":"warn","kind":"BackupFailed",
          "message":"the last backup to object storage failed (2026-12-02T02:00:31Z): object storage: put k9w/k9w-backup-20261202-020031.k9wb: HTTP 404 NoSuchBucket: The specified bucket does not exist"}]}
  ```

## Appendix I. Port forwarding

`--feature-port-forward` ([ADR 0010](decisions/0010-port-forward.md), [security.md](security.md#port-forwarding)). The API is under `/api/portforward`; the proxied pages are under `<base>/_pf/`. The cluster of a request is chosen as for every cluster API (G.1).

### I.1 Start: `POST /api/portforward`

CSRF token and `Origin`, the feature flag, a step-up (not in dev mode), protected namespaces, then Kubernetes as the user.

Body: `{"namespace":"web","pod":"nginx-7c9d","port":8080}`, or `"service":"nginx"` in place of `pod`, never both. `"tcp":true` makes a TCP forward (I.6) in place of an HTTP link. `port` is a port of the pod, or of the Service. For a Service k9w picks a ready pod from its EndpointSlices and the pod port behind the Service port.

`201`:

```json
{"id":"9f2c4b1a7d3e5f60","url":"https://k9w.example.com/_pf/<token>/","cluster":"default",
 "namespace":"web","pod":"nginx-7c9d","port":8080,
 "createdAt":"2026-12-01T10:00:00Z","expiresAt":"2026-12-01T22:00:00Z",
 "lastActiveAt":"2026-12-01T10:00:00Z","bytesIn":0,"bytesOut":0}
```

`tcp` is `true` on a TCP forward. `service` is present when the forward was asked for a Service; `pod` and `port` are then the ones chosen. `url` is `--port-forward-origin` (else the external URL's origin) followed by the base path and `/_pf/<token>/`. **It is in this answer only.** `expiresAt` is the latest the forward can live: 12 hours, or the session's absolute timeout when that is earlier. The idle timeout can end it sooner.

| Status | Code | When |
|---|---|---|
| 400 | `bad_request` | Invalid body; a Service without that TCP port |
| 401 | `unauthenticated`, `stepup_required` | |
| 403 | `csrf_failed`, `feature_disabled`, `namespace_protected`, `forbidden` | `forbidden`: Kubernetes refuses `create pods/portforward`, or a read that is needed |
| 404 | `not_found`, `unknown_cluster` | No such pod or Service |
| 409 | `pod_not_running`, `no_ready_pod` | |
| 429 | `too_many_port_forwards` | 5 per user, 50 in all (counted over all replicas) |
| 503 | `unavailable` | The server is shutting down, or the shared list of forwards cannot be reached |

### I.2 List: `GET /api/portforward`

`{"forwards":[...],"limit":5,"idleTimeoutSeconds":900}`: the caller's own live forwards on every cluster, as above **without** `url`. `403 feature_disabled` when off; `503 unavailable` when the shared list cannot be reached. With `X-K9w-Background: 1` it does not count as user activity. In a cluster the forwards of every replica are listed, with byte counts and last activity up to about 15 seconds old for those another replica serves.

### I.3 Stop: `DELETE /api/portforward/{id}`

CSRF, no step-up. `204`; `404 not_found` for an unknown id or another user's; `503 unavailable` when the shared list cannot be reached. Open requests and WebSockets of the forward are cut, on other replicas within a few seconds.

### I.4 The proxy: `<base>/_pf/<token>/...`

No session, cookie, CSRF or `Origin` check: the token is the credential. Any method but `CONNECT` and `TRACE` (`405`) goes to the pod's port as plain HTTP, WebSocket upgrades included, with `Host: localhost:<port>` and the path after the token. Headers are allowlisted in both directions, every answer carries the sandbox headers, and a `Location` on the pod's own server is moved below the link, while one to another host is answered with a `502` page that names the address (no redirect). A CORS preflight from `Origin: null` is answered by k9w. With `--port-forward-origin`, `/_pf/` answers on that host only and the host serves nothing else but `/healthz` and `/readyz`.

Answers of k9w itself are `text/plain`: `308` adds the slash after the token; `404` unknown or ended forward (also: feature off, as the JSON error); `502` nothing usable on the port; `503` the checks could not be made, or 64 requests are already open on this replica (`Retry-After: 5`). In a cluster any replica serves a link, and it goes on working after a restart ([ADR 0015](decisions/0015-central-state.md)).

### I.5 Audit

Action `port_forward`, resource `v1/pods` (or `v1/services` for a request refused before a pod was chosen) with namespace and name. Detail `op=start id=<id> port=<n>`, with `proto=tcp` for a TCP forward and `service=` and `cluster=` when they apply; `op=stop id=<id> end=<reason> in=<bytes> out=<bytes> seconds=<n>`, with `cluster=` on a remote cluster. Reasons: `stopped`, `idle`, `expired`, `logout`, `session-ended`, `access-revoked`, `pod-gone`, `cluster-removed`, `shutdown` (outside a cluster only: in a cluster a restart does not end a forward). A refusal while the feature is off is `feature_denied`, one for a protected namespace `protected_namespace_denied`. The token, paths, headers and bodies are never logged.

### I.6 The TCP tunnel: `<base>/_pf/_tcp`

For `k9w port-forward`. The forward's token (the path segment of `url`) is sent as `Authorization: Bearer <token>`, never in the path. A request with an `Origin` header is refused (`403`): the tunnel is not for browsers. No session, cookie or CSRF check, as for I.4, and the same checks of the forward run before every connection. With `--port-forward-origin` it answers on that host only.

| Request | Answer |
|---|---|
| `GET` without an upgrade | `204`: the token is that of a live TCP forward. Opens nothing |
| `GET` with a WebSocket upgrade, subprotocol `k9w.tcp.v1` | One connection to the pod port: binary messages carry its bytes in both directions |

Errors are `text/plain`, before the upgrade: `404` unknown or ended forward; `409` an HTTP forward; `502` the pod port cannot be reached; `503` 16 connections of this forward are open on this replica, or the checks could not be made. The server closes with `1000` when the pod ends the connection and `1008` (reason `port forward ended: <end>`) when the forward does. There is no half-close: when either side closes, the connection is over.

## Appendix K. can-i

`GET /api/cani`, for a signed-in session; read only, nothing is stored in the cluster. The cluster is chosen as for every cluster API (G.1).

| Query | Answer |
|---|---|
| `namespace=<ns>` | `{user, namespace, cluster, resourceRules, nonResourceRules, incomplete?, readOnly?, noAccess?, reason?}`: a `SelfSubjectRulesReview` made with the account's impersonated identity. Cluster-wide grants are included |
| `namespace=<ns>&verb=<v>&resource=<r>[/<sub>][&group=][&name=]` | `{user, namespace, cluster, allowed, reason?}`: a `SelfSubjectAccessReview`. An empty `namespace` asks about all namespaces |
| `&user=<name>` | About another account (members of `k9w:super-admin`; `403 admin_required` otherwise). k9w computes that account's groups from the cluster's access table and asks with them |

`allowed` is `false`, with a `reason`, when Kubernetes allows what k9w itself refuses: a protected namespace, roles, bindings and admission objects under namespace protection, a change on a read-only server, the shell or port forwarding while off. The rules of the first form are Kubernetes' own; `readOnly`, `noAccess` and `reason` say what k9w adds. Errors: `400 bad_request`, `403 namespace_protected` (a namespace protected from the caller), `404 not_found` (no such account). Audit: only a question about another account, `access_check` (resource `users`, name the account, namespace).

## Appendix J. Backups to object storage

Scheduled backups to S3-compatible storage ([ADR 0017](decisions/0017-object-storage-backups.md),
[deploy.md](deploy.md#scheduled-backups-to-object-storage)). Every route needs a session of a
member of `k9w:super-admin` (`403 admin_required` otherwise). The `POST`s are writes: `Origin`, the
CSRF header and a step-up within 5 minutes (`401 stepup_required`). Answers carry
`Cache-Control: no-store`. When the feature is off, the status says so and the other routes
answer `409 backup_bucket_off`.

### J.1 Status: `GET /api/admin/backup/bucket`

```jsonc
{"enabled": false}                                  // not configured

{
  "enabled": true,
  "endpoint": "https://s3.eu-west-1.amazonaws.com",
  "bucket": "k9w-backups", "prefix": "k9w/",
  "credentials": "files",                           // files | web identity
  "schedule": "0 2 * * *", "keep": 14, "conversations": false,   // includeConversations (ADR 0019)
  "recipients": ["age1..."],                        // public keys only
  "nextRun": "2026-12-03T02:00:00Z",
  "running": {"id": "...", "trigger": "schedule", "slot": "2026-12-02T02:00:00Z",
              "by": "k9w-7c9-x2", "at": "2026-12-02T02:00:01Z", "ttlSeconds": 1800},   // absent when idle
  "last":   {"id": "...", "trigger": "schedule", "slot": "...", "by": "<pod>",
             "started": "...", "finished": "...", "ok": false,
             "key": "k9w/k9w-backup-20261202-020001.k9wb",        // also when the upload failed
             "error": "object storage: put ...: HTTP 403 AccessDenied: Access Denied"},
  "lastOK": {"...": "the last successful run, same shape: ok, key, bytes, sha256, deleted, pruneError?"},
  "warning": "the last backup to object storage failed (2026-12-02T02:00:02Z): ..."   // absent when none
}
```

`trigger` is `schedule` (also a catch-up after a restart and the retries; `slot` names the
slot) or `manual`. `by`
is the replica (pod) that made the run, for a manual run too, not the admin who asked for it
(the audit event names the admin). `503 backup_state_unavailable` means the shared
state could not be read.

### J.2 Objects: `GET /api/admin/backup/bucket/objects`

`{"bucket": "k9w-backups", "prefix": "k9w/", "objects": [{"key", "size", "lastModified", "kind", "version"?}]}`,
newest first. `kind` is `scheduled` (a `k9w-backup-<UTC>.k9wb` directly under the prefix, the
ones retention counts), `safety` (`<prefix>safety/…`, the safety backups of restores from the
bucket, never deleted) or `other`. `version` (the k9w release that wrote it, from the object's
metadata) is read for the newest 30. `502 storage_error` when the storage refuses, with its
error code and message (never a credential).

### J.3 Run now: `POST /api/admin/backup/bucket/run`

No body. `202 {"id", "trigger": "manual", "started"}`: the backup runs in the background;
watch `running` and `last` in J.1. `429 backup_running` (with `Retry-After`) while a run, on any
replica, or a restore is in progress. Every "try again later" of the backup routes is a 429 with
`Retry-After`: `backup_busy`, `backup_running` and `rate_limited`. The run waits (up to 10 minutes) for this server's backup slot (J.4). Audited as below when it ends.

### J.4 Preview a restore: `POST /api/admin/backup/bucket/preview`

Body (at most 16 KiB): `{"key": "k9w/k9w-backup-20261202-020001.k9wb", "identity": "AGE-SECRET-KEY-1..."}`.

- `identity` is an age identity: the key alone, or the content of an identity file (comments
  allowed; several keys are tried).
- It is used for this request and never stored, logged, audited or echoed back. Errors never
  quote it.
- The server streams the object (at most 64 MiB) into its decryption, and runs the checks of a
  restore (ADR 0016).
- One backup step runs at a time per server: an export, check or restore of the Backup
  section (B.8b), a preview or restore from the bucket, or a scheduled upload. A preview also
  drops this admin's own checked upload (B.8b) and is refused while another admin's waits for its
  confirmation.

```jsonc
{"key": "k9w/...", "sha256": "<file SHA-256>", "safetyPrefix": "k9w/safety/",
 "token": "...", "expiresAt": "2026-12-02T10:25:00Z",   // for the restore: this login only, once, 10 minutes
 "preview": { /* the preview of the backup restore (P3): backup and current summaries, parts,
                 reference values, reachability of the backup's clusters, warnings, confirm word */ }}
```

Errors:

| Status | Code | When |
|---|---|---|
| 400 | `bad_key` | not a `.k9wb` key under the prefix |
| 400 | `bad_identity` | not an age X25519 identity |
| 400 | `wrong_identity` | the backup is not encrypted to that key |
| 400 | `bad_backup` | damaged, changed, newer format, or checks failed |
| 404 | `not_found` | no such object |
| 413 | `backup_too_large` | larger than 64 MiB; the message names the CLI command that restores it |
| 429 | `backup_busy` | another backup step runs on this server, or another admin's checked upload waits; `Retry-After` |
| 429 | `rate_limited` | 5 previews and restores a minute per admin; `Retry-After` |
| 500 | `backup_failed` | the current state could not be read for the comparison |
| 502 | `storage_error` | the storage refused |
| 503 | `backup_unavailable` | the installation's state cannot be opened |

Audited as `backup_bucket_preview` (name: the object's file name; detail `sha256=…` or `reason=<code>`).

A new preview of the same login replaces its previous token.

### J.5 Restore: `POST /api/admin/backup/bucket/restore`

Body: `{"key", "identity", "token": "<from the preview>", "sha256": "<from the preview>", "confirm": "<the namespace, or restore in local mode>"}`.

- The restore is bound to its preview, as the restore of an upload (H): the token is this
  login's, for this key and hash, and expires after 10 minutes. The step-up must be newer than
  the preview (`401 stepup_required` otherwise: verify again). The token is used once the
  object has been downloaded again and matched; a refusal before that (a wrong identity, a busy
  server, the rate limit) leaves it for another try.
- The server keeps only the key and hash between preview and restore, not the backup. It
  downloads and decrypts the object again, and refuses it if the file is not the one previewed
  (`409 backup_changed`).
- It then runs the restore of ADR 0016. The safety backup of the current state goes to
  `<prefix>safety/k9w-safety-<UTC>.k9wb` in the bucket, encrypted to the key of the identity
  that opened the backup and to the configured recipients, at most 16 keys. Past 16 the last
  configured recipients are left out and `safetyNote` says so.
- Everyone is signed out, this admin included, once the answer is sent. A browser that
  disconnects does not stop a restore that has started.

```jsonc
{"written": ["users", "ai", "...", "keys"], "skipped": ["settings: not used in in-cluster mode"],
 "lockReleased": true, "safety": "s3://k9w-backups/k9w/safety/k9w-safety-20261202-101500.k9wb",
 "safetySHA256": "...", "safetyNote": "..."}  // safetyNote: only when recipients were left out
```

Errors are those of J.4, and also:

- `400 confirm_mismatch`
- `400 bad_request` (no `sha256`)
- `401 stepup_required` (no step-up since the preview)
- `404 preview_gone` (no token, or used, expired, replaced, or another session's)
- `409 preview_mismatch` (the key or hash differs from the token's preview)
- `409 backup_changed`
- `409 restore_locked` (another restore holds the lock)
- `500` with `{"error": "restore_failed", "message", "part"?, "written", "lockReleased", "safety"?, "safetySHA256"?}`
  when it failed partway. Restore the safety backup.

Audited as `backup_restore` with `source=s3` in the detail. A failure before anything was
written is audited with `reason=<code>`.

### J.6 Storage settings: `/api/admin/backup/settings`

Members of `k9w:super-admin` only, on every route (others: `403 cluster_admin_required`).

- `GET` answers the shape of `GET /api/admin/settings`: `settings` rows of the group `backup`
  (`backup-enabled`, `backup-s3-endpoint`, `backup-s3-bucket`, `backup-s3-region`,
  `backup-s3-prefix`, `backup-s3-path-style`, `backup-s3-allow-http`, `backup-schedule`,
  `backup-keep`, `backup-catchup`, `backup-recipients`, `backup-include-conversations`), then
  `backup-s3-access-key-id` and `backup-s3-secret-access-key` (`kind: "secret"`, `value` always
  empty, `set` whether one is stored; `note` says where the credentials come from), `restartedAt`,
  and in local mode `file` and `credentialsFile`. In a cluster: `readOnly: true`, `hint`, the
  source `helm` for every value not at its default, and `helm`, the chart values that give them.
- `PUT` (step-up) takes `{"values": {"key": "value" | null}}` like the settings: `null` removes the
  web value; the access key id and its secret are set together (a new secret alone keeps the
  stored id) and removed together. The values are loaded as the restart would load them, then,
  when the backups are on, the schedule, the age keys, the credentials, the endpoint (bucket name,
  `https`, or `http` with `backup-s3-allow-http`) and its addresses (the clusters' address policy,
  `endpoint_refused`) are checked. `202 {"restarting": true, "confirmBy": null, "url": …}`: k9w
  restarts in-process. Errors: `400 invalid_setting`, `unknown_setting`, `backup_credentials`,
  `nothing_to_change`, `endpoint_refused`; `409 change_pending` (a network change of the Server
  section waits for its confirmation), `409 settings_managed` in a cluster.
- `POST /test` (step-up; five a minute per admin, `429 rate_limited`) takes the same body and saves
  nothing: with the saved values and these edits it writes the object
  `<prefix>.k9w-storage-test-<random>`, lists it and deletes it (also when the listing fails).
  `200 {"ok", "steps": [{"step": "settings"|"write"|"list"|"delete", "ok", "message"}],
  "endpoint", "bucket", "prefix"}`; `400 backup_off` when the values leave the backups off.

### J.7 Audit actions

| Action | When | Detail |
|---|---|---|
| `backup_upload` | every upload: `trigger=schedule` (also catch-up and retries), `manual` (J.3) or `cli` | success: `trigger=… bytes=… sha256=<16 hex>… deleted=<n> conversations=included\|excluded` (and ` prune=failed`); failure: `trigger=… error=<storage error code>` |
| `backup_bucket_preview` | J.4 | see J.4 |
| `backup_restore` | J.5 and `k9w restore --from s3://…` | `source=s3 sha256=…` |
| `backup_settings` | J.6 `PUT` (also refused: `denied`, or `failure` with `reason=`) | `key=<new> was=<old>` per value, and `credentials=changed\|removed`; never the secret |
| `backup_storage_test` | J.6 `POST /test` | `endpoint=<host> bucket=… result=ok` or `failed=<step>`, or `reason=<code>` |

`user` is empty for scheduled runs and the CLI, and the admin for `manual`. `name` is the
object's file name (the prefix is configuration).

## Appendix L. Cluster overview

`GET /api/overview`: the page k9w opens on (`:overview`). A signed-in session; the cluster is
chosen as for every cluster API (G.1). It is read with the **caller's own identity**
(impersonation), so the cluster's RBAC decides what it holds. A background call
(`X-K9w-Background`); the page asks every 10 s while it is visible.

```jsonc
{
  "at": "2026-12-04T12:00:00Z",
  "limited": false,                 // true: counted over the caller's namespaces only (below)
  "attention": [{"severity":"crit","kind":"Pod","namespace":"shop","name":"web-1",
                 "reason":"CrashLoopBackOff","message":"container web restarts in a loop (7 restarts)",
                 "since":"2026-12-04T11:40:00Z"}],
  "attentionTruncated": false,
  "namespaces": [{"name":"shop","pods":12,"failing":1,"workloads":3,"cpu":1500,"mem":536870912}],
  "cluster": {"version":"v1.31.0","nodes":3,"ready":3,"cordoned":1,
              "cpu":{"used":1500,"alloc":12000},"mem":{"used":4294967296,"alloc":25769803776},
              "metricsNote":"",              // why CPU and memory are absent (no metrics-server, no access)
              "health":{"severity":"warn","sections":{"nodes":"info","pods":"warn","api":"ok","events":"warn"},"failingPods":2},
              "allocatable":{"cpu":12000,"mem":25769803776},  // over all the nodes read
              "requests":{"cpu":4200,"mem":8589934592},       // whole-cluster reports only
              "nodeRows":[{"name":"n1","ready":true,"roles":["control-plane"],"version":"v1.31.0","since":"2026-11-01T08:00:00Z",
                           "cpu":12,"mem":41,"pods":18}]},   // at most 50, NotReady and cordoned first; cpu/mem % of allocatable (absent without metrics); pods only for whole-cluster reports
  "events": [{"reason":"BackOff","count":3,"occurrences":40,"newest":"2026-12-04T11:59:00Z",
              "object":{"kind":"Pod","namespace":"shop","name":"web-1"},"message":"Back-off restarting failed container"}],
  "changes": [{"kind":"Deployment","namespace":"shop","name":"web","what":"scaled to 3","by":"kubectl","at":"2026-12-04T11:50:00Z"}],
  "pods": {"total":40,"running":35,"pending":1,"failed":1,"succeeded":2,"crashLoop":1,"unknown":0},
  "warningTimeline": [0,0,1,0,0,2,0,0,0,1,3,4],  // Warning events per 5 min, the oldest first
  "warningTop": [null, …, {"reasons":[{"name":"BackOff","count":3},{"name":"Unhealthy","count":1}],
                 "objects":[{"name":"Pod/shop/web-1","count":3}]}],  // per slot: top 3 reasons and objects
  "notes": ["you may not list jobs in shop: not counted"]
}
```

- **Needs attention** (first match wins per pod): `Failed` or `Evicted`; `CrashLoopBackOff`,
  `ImagePullBackOff`/`ErrImagePull` and `CreateContainerConfigError` (`crit`); `OOMKilled` as the
  last state within 1 h (`crit`); `Pending` for more than 1 min, with the scheduler's reason
  (`warn`); 5 restarts or more with the last one within 24 h (`warn`). Deployments, StatefulSets and
  DaemonSets with fewer ready than desired (`warn`; none ready: `crit`). Sorted `crit` first, then
  the other warnings, then `Restarts`, each the newest first. Nodes NotReady (`crit`) or
  cordoned (`warn`). PVCs `Pending` for more than 1 min (not those of a `WaitForFirstConsumer`
  class waiting for a pod). Jobs with the `Failed` condition. Pods being deleted and completed
  pods are skipped.
- **Namespaces**: one row per namespace (empty ones included when the namespaces can be listed),
  failing first. `cpu` (millicores) and `mem` (bytes) only with metrics-server.
- **Cluster**: absent when the caller may not list the nodes. `health` is the diagnostic of
  Appendix H in short (from its shared cache); a section the caller may not read says `no_access`.
  `allocatable` sums the nodes' allocatable; `requests` sums the requests of the pods scheduled on a
  node and not finished (per pod the containers' sum, or its largest init container if more). It is
  left out for a namespace-limited report and when the pods could not be listed.
- **Pods** (`pods`): the pods read, in the caller's scope, by phase; a pod with a container in
  `CrashLoopBackOff` is counted in `crashLoop` only, so the parts add up to `total`.
- **Events and changes**: Warning events of the last hour grouped by reason; changes of the last
  hour from the objects' `managedFields` (the scale subresource or a `spec` change; status updates
  are not changes). `warningTimeline` counts the same Warning events (once each, at the last time
  they happened) per 5 minutes over the hour, 12 slots, the oldest first. `warningTop` has, for each of those
  slots, its 3 most frequent reasons and objects (`Kind/namespace/name`) with their counts, the
  most first; `null` for an empty slot (the chart's tooltip).
- **Partial results.** A list that is refused, fails or times out (5 s per read) leaves its part
  out and adds a line to `notes`; a list cut by the caps adds one too. The answer is still `200`.
- **Namespace-limited accounts** (no role on all namespaces, not dev mode): the report is read
  namespace by namespace over the namespaces of their roles (at most 25, protected ones left out),
  never with a cluster-wide list, so nothing of another namespace is counted or named, whatever the
  cluster would let them list. Nodes and storage classes are still asked for (cluster-scoped); the
  health line then covers only the nodes and the API server.
- **Cost.** Per scope (the whole cluster, or each namespace): pods (500 x 8 pages), Deployments,
  StatefulSets, DaemonSets, PVCs and Jobs (500 x 4 each), Warning events (500 x 4) and pod metrics;
  once: nodes (200 x 5), node metrics, storage classes and, for the whole cluster, the namespaces
  (500 x 2). At most 6 reads at a time. One report per identity, cluster and scope is **shared for
  8 s** between all callers and tabs (at most 8 computations at once, 512 reports kept).
- Errors: `405` for another method, `401` without a session, `504 timeout` when the shared report
  could not be computed in time.

## Appendix M. Object change history

How an object changed, in the cluster k9w runs in. `{t}` is `{group}/{version}/{resource}/{ns}/{name}`
(`_` for the core group and for no namespace), as for the object routes. Tracked: deployments,
statefulsets, daemonsets, cronjobs, jobs, configmaps, secrets, services, serviceaccounts,
persistentvolumeclaims, ingresses, networkpolicies, horizontalpodautoscalers, roles,
rolebindings, clusterroles and clusterrolebindings. Another resource answers `400`.

### M.1 `GET /api/history/{t}`

A read with the **caller's identity**: k9w first gets the object as the caller, so whoever may
not read it (RBAC, a protected namespace, a hidden object) gets the same refusal and no history.
A deleted object answers `404`.

```jsonc
{
  "recording": true,              // false: nothing is recorded, "reason" says why
  "reason": "",                   // "disabled", "remote", "own" (k9w's own objects), "secrets_off", "secrets_forbidden"
  "watch": "ok",                  // changes outside k9w: "ok", "starting", "forbidden", "unavailable"
  "restorable": true,             // false for Secrets
  "current": {"hash": "9f2c…", "yaml": "…"},   // the object now, normalized
  "versions": [                   // the newest first
    {"id": "b1f0…", "time": "2026-12-07T10:00:00Z", "user": "alice", "via": "scale",
     "changes": ["spec.replicas 3→5"], "hash": "9f2c…", "yaml": "…"},
    {"id": "77aa…", "time": "2026-12-06T09:00:00Z", "user": "", "manager": "helm",
     "changes": ["spec.template.spec.containers[web].image nginx:1.26→nginx:1.27"], "hash": "…", "yaml": "…"},
    {"id": "0c3d…", "time": "2026-12-05T09:00:00Z", "user": "", "baseline": true, "changes": [], "hash": "…", "yaml": "…"}
  ]
}
```

- `user` empty: changed outside k9w; `manager` is the newest non-status entry of
  `metadata.managedFields`, a hint only. `via` is the audit action of the write.
- `baseline` is the oldest known state, recorded with the first change: it is nobody's change.
- `yaml` is normalized: no `status`, `managedFields`, `resourceVersion`, `generation`, `uid`,
  `creationTimestamp`, deletion fields, `last-applied-configuration` or
  `deployment.kubernetes.io/revision`. A change of only those is no version. It is empty for an
  object over 256 KiB.
- A Secret's `data`, `stringData` and annotation values read `hmac:<16 hex>`.
- Secrets are recorded only while the switch of M.3 is on. For a Secret, `reason` `secrets_off` (the switch) or `secrets_forbidden` (on, but k9w may not watch Secrets) comes with `recording: false`; `versions` still lists what was recorded before.
- At most 6 entries in `changes`, then `and N more`.

### M.2 `POST /api/restore/{t}`

```json
{"version": "0c3d…", "current": "9f2c…"}
```

A write: CSRF, the write feature (`--read-only=false`), protection, step-up and the audit line
`restore` (detail `version=<time>`), as for `PUT /api/object/{t}`; the update is sent with the
caller's identity. The object keeps its metadata and `resourceVersion`; its labels, annotations
and every other field but `status` become those of the version (a Service keeps its cluster IPs,
a PVC its volume and storage class). `current` is `current.hash` of the read the user confirmed.

Answers `200 {}`; `400 restore_unsupported` (a Secret, or a version too large to keep);
`404 not_found` (the version is gone); `409 edit_conflict` (the object changed: read again and
retry; nothing was written).

### M.3 `GET` and `PUT /api/admin/history`

The switch "Record Secret history", off by default. `k9w:super-admin` only; the `PUT` is an
admin write (Origin, CSRF, two-factor step-up) audited as `settings_change`, resource
`settings`, name `history-secrets`. It applies at once, without a restart, in a cluster too.

```json
{"secrets": true}
```

Both answer:

```jsonc
{
  "available": true,   // false: the object history is off on this server
  "secrets": true,
  "status": "ok",      // "off", "starting", "ok", "forbidden", "unavailable"
  "warning": ""        // set when "forbidden": nothing is recorded
}
```

The `PUT` waits up to 3 s for the first answer of the watch. `409 history_off` when the object
history is off; `503 unavailable` when its store cannot be written.

`GET /api/me` has `features.history: true` while the history is on.

## Appendix N. Right-sizing

Right-sizing is off by default (`--rightsizing`, chart `rightsizing.enabled`) and a super-admin switches it at runtime ([N.5](#n5-source-and-defaults-admin)); while it is off these endpoints answer `403 feature_disabled` "right-sizing is off" (`features.rightsizing` in `/api/me` is `false`).

### N.1 `GET /api/rightsizing?namespace=<ns>&period=<p>&headroom=<percent>`

`headroom` is the margin added to the p95 of the suggestion, a whole number or decimal from 0 to 200 (percent); without it the admin's default applies (20, [N.5](#n5-source-and-defaults-admin)). Anything else is `400 bad_request`. An empty `namespace` means all the caller may read. `period` is `1d`, `7d` (default), `30d`, `90d` or `180d`; anything else is `400 bad_request`, and so are `90d` and `180d` when the source is not a Prometheus. The workloads are listed with the caller's identity; protected namespaces and k9w's own objects are left out (a protected namespace named outright is `403 namespace_protected`).

```jsonc
{
  "supported": true,              // false, with "message", for a cluster other than the one k9w runs in
  "source": "metrics-server",     // or "prometheus"
  "minHours": 24,
  "period": "7d",                 // what the numbers cover
  "periods": ["1d","7d","30d"],   // the periods this source can answer (all five with a Prometheus)
  "coveredHours": 168,            // the most data any container has within the period
  "errors": ["..."],              // kinds or namespaces that could not be listed, if any
  "truncated": false,             // true when the list was cut short
  "rows": [{
    "namespace": "shop", "kind": "Deployment", "name": "web", "container": "app",
    "init": false,                // a sidecar listed under initContainers
    "replicas": 3,
    "current":   {"cpuRequest":500,"cpuLimit":-1,"memRequest":536870912,"memLimit":1073741824},
    "usage":     {"cpuP95":100,"memP95":104857600,"memMax":125829120,"hours":168},
    "status": "over",             // over, under, ok, collecting
    "suggested": {"cpuRequest":120,"cpuLimit":-1,"memRequest":131072000,"memLimit":1073741824},
    "oomRisk": false, "throttle": false,
    "cpuSave": 380, "memSave": 405798912   // per replica
  }]
}
```

CPU is in millicores, memory in bytes, `-1` is not set.

### N.2 `POST /api/rightsize/{group}/{version}/{resource}/{ns}/{name}`

A write action with the gates of [D.2](#d2-write-actions-milestone-m3), for deployments, statefulsets and daemonsets (`400 not_supported` otherwise).

```json
{"containers":[{"name":"app","init":false,"requests":{"cpu":"115m","memory":"126Mi"},"limits":{"memory":"1Gi"}}]}
```

Only `cpu` and `memory` are accepted; what is not named stays as it is. A container the workload does not have is `400 unknown_container`, a bad quantity `400 bad_request`. The answer is `{"containers":n}`; the audit line is `set_resources`.

### N.3 `GET /api/rightsizing/report`

The sizing report: workloads, volumes (PVC) and nodes, with totals, for the cluster of the request (`X-K9w-Cluster`). It uses the caller's own rights: namespaces the caller cannot list are left out, protected namespaces and k9w's own objects are never in it (a protected namespace named outright is `403 namespace_protected`), no Secret is read. `403 feature_disabled` with `--rightsizing=false`.

| Parameter | Default | Meaning |
|---|---|---|
| `namespace` | all the caller may read | one namespace |
| `period` | `7d` | `1d`, `7d`, `30d`, `90d`, `180d`; the last two need a Prometheus or VictoriaMetrics |
| `headroom` | admin default, 20 | percent added to a p95, 0 to 200 |
| `horizon` | admin default, 90 | days a volume's growth is projected, 1 to 1095 |
| `pvcStep`, `pvcStepLarge`, `pvcStepAbove` | 5, 10, 50 (GiB) | a size is rounded up to a multiple of `pvcStep` up to `pvcStepAbove`, of `pvcStepLarge` above it; 1 to 1024 |
| `target` | admin default, 70 | utilisation a machine may be planned to, percent, 1 to 100 |
| `vcpu`, `ramGiB` | none | a worker machine (both or neither); adds `workers` |
| `sections` | `workloads,pvcs,nodes` | a comma separated subset |

A parameter given twice, an unknown one in a number field, a number out of its bounds and a section that does not exist are `400 bad_request`. The work is bounded: at most 5000 volumes, 2000 nodes and 50000 pods are read (`truncated`/`listError` say so), every PromQL query has a timeout, queries run six at a time, the answers are cached for ten minutes per window and a report that takes longer than 50 s is cut off. The same request is answered from a 60 s memo per account.

A section that needs Prometheus or VictoriaMetrics and has none is `"available": false` with a `message` ("needs Prometheus: ..."), not an error. With only metrics-server, `workloads` is answered from k9w's own samples.

```jsonc
{
  "cluster": "default", "period": "30d", "periods": ["1d","7d","30d","90d","180d"],
  "source": "prometheus",                       // or "metrics-server", "none"
  "params": {"headroomPercent":20,"horizonDays":90,"pvcStepGiB":5,"pvcStepLargeGiB":10,"pvcStepAboveGiB":50,"targetUtilisationPercent":70},
  "generatedAt": "2026-12-08T10:00:00Z",
  "sections": ["workloads","pvcs","nodes"],
  "errors": [],                                 // what could not be read, by name
  "workloads": {
    "available": true, "minHours": 24, "coveredHours": 720,   // "available": false with "message" when no usage is known; "noData": why the source has no usage of any container, and what to do
    "rows": [ /* the rows of N.1 */ ],
    "byNamespace": [{"namespace":"shop","containers":3,"collecting":0,"cpuRequest":2000,"cpuLimit":-1,"cpuP95":600,"cpuSuggested":720,
                     "memRequest":4294967296,"memLimit":-1,"memP95":1073741824,"memSuggested":1288490189}],
    "total": {"containers":3,"collecting":0,"cpuRequest":2000,"cpuLimit":-1,"cpuP95":600,"cpuSuggested":720,"memRequest":4294967296,"memLimit":-1,"memP95":1073741824,"memSuggested":1288490189}
  },
  "pvcs": {
    "available": true, "horizonDays": 90, "stepGiB": 5, "stepLargeGiB": 10, "stepAboveGiB": 50,
    "rows": [{
      "namespace":"shop","name":"data-db-0","storageClass":"fast","phase":"Bound","volume":"pvc-1234",
      "specBytes":107374182400,"statusBytes":107374182400,"capacityBytes":107374182400,
      "usage":{"usedNow":21474836480,"p95":21000000000,"max":21474836480,"atStart":16106127360,"hasStart":true},
      "status":"over",                       // over, under, ok, no-data
      "growthPerDay":178956970,"growthSource":"period",   // or "trend", "none"
      "suggestedBytes":64424509440
    }],
    "truncated": false,
    "byNamespace": [{"key":"shop","count":1,"noData":0,"beforeBytes":107374182400,"afterBytes":64424509440,"usedBytes":21474836480}],
    "byStorageClass": [{"key":"fast","count":1,"noData":0,"beforeBytes":107374182400,"afterBytes":64424509440,"usedBytes":21474836480}],
    "total": {"key":"","count":1,"noData":0,"beforeBytes":107374182400,"afterBytes":64424509440,"usedBytes":21474836480}
  },
  "nodes": {
    "available": true,                       // false when the account may not list nodes
    "usageAvailable": true, "usageSource": "node-exporter",   // or "cadvisor" (containers only)
    "podsKnown": true,                       // requests and limits need the pods of the whole cluster
    "rows": [{"name":"worker-1","roles":["worker"],"zone":"a","instanceType":"m5.xlarge","ready":true,
              "capacity":{"cpuMilli":4000,"memBytes":17179869184,"diskBytes":0},"allocatable":{"cpuMilli":3900,"memBytes":16000000000,"diskBytes":0},
              "pods":23,"requests":{"cpuMilli":2000,"memBytes":6000000000},"limits":{"cpuMilli":4000,"memBytes":8000000000},
              "usage":{"source":"node-exporter","cpuP95":1200,"cpuMax":2500,"memP95":8000000000,"memMax":9000000000}}],
    "total": {"count":1,"workers":1,"capacity":{},"allocatable":{},"requests":{},"limits":{},"usageP95":{},"usageMaxSum":{}}
  },
  "workers": {"vm":{"vcpu":8,"ramGiB":32},"utilisation":0.7,
              "byCurrentRequests":{"byCpu":2,"byMem":2,"nodes":2,"limit":"cpu"},
              "bySuggestedRequests":{"byCpu":1,"byMem":1,"nodes":1,"limit":"cpu"},
              "byP95":{"byCpu":1,"byMem":1,"nodes":1,"limit":"cpu"}}   // only with vcpu and ramGiB
}
```

A volume's suggested size is `ceil_step((used now + growth a day x horizon) x (1 + headroom))`, never below what is used now; the growth is the rise from the start of the period to now (`period`), else the slope of the period (`trend`), else none, and never negative. `over` means the suggestion is below the capacity (it can be made smaller), `under` above it. The suggested CPU request is `p95 x (1 + headroom)`; the suggested memory request is the larger of that and the peak + 5%.

### N.4 `POST /api/rightsizing/projection`

Scales the totals of a report to user targets, linearly. A write-free `POST` (CSRF, no step-up) that reads the same data as N.3 for `namespace`, `period`, `headroom`, `horizon`, `pvcStep`, `pvcStepLarge` and `targetUtilisation` (same bounds, same defaults), or takes `base` (the totals of namespaces, as an earlier report returned them) and reads nothing. At most 24 targets (per list), 200 namespaces and 1,000,000,000 users; every number is checked (`400 bad_request`).

```jsonc
{
  "namespace": "",                                   // optional
  "period": "30d", "headroom": 20, "horizon": 90,    // optional
  "users": {"current": 1000, "targets": [{"label":"Q1","users":2000},{"label":"Q2","users":5000}]},
  "perNamespace": [{"namespace":"shop","current":800,"targets":[{"label":"Q1","users":1800}]}],   // optional: a namespace that scales on its own users
  "vm": {"vcpu": 8, "ramGiB": 32}, "targetUtilisation": 70,
  "base": null                                       // optional: [{"namespace":..., ...}] instead of reading
}
```

```jsonc
{
  "cluster": "default",
  "base": [{"namespace":"shop","cpuRequest":2000,"cpuP95":600,"cpuSuggested":720,"memRequest":0,"memP95":0,"memSuggested":0,"pvcBefore":0,"pvcAfter":0}],
  "total": {"cpuRequest":2000,"cpuP95":600,"cpuSuggested":720,"memRequest":0,"memP95":0,"memSuggested":0,"pvcBefore":0,"pvcAfter":0},
  "params": {"headroomPercent":20,"horizonDays":90,"pvcStepGiB":5,"pvcStepLargeGiB":10,"pvcStepAboveGiB":50,"targetUtilisationPercent":70},
  "rows": [{"label":"Q1","users":2000,"factor":2,
            "totals": {"cpuRequest":4000,"cpuP95":1200,"cpuSuggested":1440,"memRequest":0,"memP95":0,"memSuggested":0,"pvcBefore":0,"pvcAfter":0},
            "perNamespace": [],
            "perUser": {"cpuMilli":0.72,"memMiB":0,"pvcGiB":0},   // from the suggested totals, a user at the target
            "workersSuggested": {"byCpu":1,"byMem":1,"nodes":1,"limit":"cpu"},
            "workersP95": {"byCpu":1,"byMem":1,"nodes":1,"limit":"cpu"}}],
  "errors": []
}
```

### N.5 Per-cluster metrics sources, right-sizing switch, AI policy and defaults (admin)

Each cluster has one Prometheus-compatible metrics source used by both Right-sizing and the AI assistant's `query_metrics` tool. `{id}` is a cluster id, `default` for the primary cluster. Only `k9w:super-admin` sets, clears and tests a metrics source, toggles per-cluster right-sizing, or edits the per-cluster AI policy (`403 admin_required` otherwise; CSRF, Origin and 5-minute 2FA step-up on writes and tests). A k9w cluster admin of `{id}` may `GET /api/admin/clusters/{id}/metrics` without connection details (`url`, `direct`, `filter`, `tenant`, `username`, `caPEM`, `timeout`, `secret`, `problem` and the default's address/filter are stripped: only `source`, `kind`, `authType`, `updatedAt` and `by` remain); another cluster is `403 cluster_admin_required`. Not in dev mode.

| Route | Needs | Answer |
|---|---|---|
| `GET /api/admin/clusters/{id}/metrics` | super-admin or cluster-admin of `{id}` | the view below (connection details hidden from cluster admins) |
| `PUT /api/admin/clusters/{id}/metrics` | super-admin, step-up | body below; the view. `400 invalid_metrics_source`, `404 unknown_cluster`, `501 metrics_unavailable` (no clusters store) |
| `DELETE /api/admin/clusters/{id}/metrics` | super-admin, step-up | `204`; `{id}` falls back to its declarative `--metrics-config` source, legacy primary AI Prometheus, or none |
| `POST /api/admin/clusters/{id}/metrics/test` | super-admin, step-up | body `{}` tests the source in use; `{"config":{...},"secret":"..."}` tests that one, saved or not (the stored secret is used only when `secret` is empty and the target fingerprint matches). `409 no_metrics_source`, `429 rate_limited` (5 a minute) |
| `GET /api/admin/clusters/{id}/rightsizing` | super-admin | `{"cluster":"...","enabled":true,"enabledSource":"web|deployment","deploymentEnabled":false,"writable":true}`; `503 unavailable` if store cannot be read |
| `PUT /api/admin/clusters/{id}/rightsizing` | super-admin, step-up | `{"enabled":true|false}` -> per-cluster right-sizing view above; audited as `rightsizing_switch` (`enabled=on|off`) |
| `GET /api/admin/clusters/{id}/alerts/pull` | super-admin or cluster-admin of `{id}` | status of the alerts pull ([ADR 0029](decisions/0029-alertmanager.md), item 5): `{"cluster","enabled","lastSuccess","lastError","lastErrorAt","alerts","resolved","dropped","reads","errors","intervalSeconds":30,"writable"}`. Every replica can read the snapshot and status the alerts leader writes to `cluster.<id>.pullalerts` in `k9w-alertmanager`. Unchanged snapshots refresh every two poll intervals. `lastError` never holds the URL or a secret |
| `PUT /api/admin/clusters/{id}/alerts/pull` | super-admin, step-up | `{"enabled":true|false}` -> the status above; off by default; audited as `alert_switch` (`alerts_pull=on|off`). `400 bad_request`, `404 unknown_cluster`, `501 metrics_unavailable` (no clusters store) |
| `GET /api/admin/clusters/{id}/ai` | super-admin | `{"cluster":"...","mode":"all|selected|off","models":["p/m"],"availableModels":[...],"aiEnabled":true,"writable":true}`; fails closed (`503 unavailable` on store read error; `mode:"off"` on corrupt record) |
| `PUT /api/admin/clusters/{id}/ai` | super-admin, step-up | `{"mode":"all|selected|off","models":["p/m"]}` -> per-cluster AI view above; validates model refs against configured models, immediately stops disallowed running turns on `{id}`, audited as `cluster_ai_settings` |
| `GET /api/admin/rightsizing/settings` | super-admin | `{"settings":{...},"effective":{...},"writable":true}` |
| `PUT /api/admin/rightsizing/enabled` | super-admin, step-up | `{"enabled":true|false}`: legacy primary-cluster switch (prefer `/api/admin/clusters/{id}/rightsizing`) |
| `PUT /api/admin/rightsizing/settings` | super-admin, step-up | `{"headroomPercent":20,"horizonDays":90,"pvcStepGiB":5,"pvcStepLargeGiB":10,"targetUtilisationPercent":70}`, each optional; `400 invalid_metrics_source` for a number out of its bounds |

```jsonc
// PUT /api/admin/clusters/{id}/metrics body
{"url":"http://prometheus.monitoring.svc:9090",   // Prometheus, VictoriaMetrics (/select/<tenant>/prometheus), Thanos, Mimir
 "direct":false,                   // remote *.svc only: false routes via API server services/proxy (requires authType "none"); true dials directly
 "filter":"cluster=\"prod\"",      // optional PromQL label matchers injected into every selector
 "authType":"none",                // none, basic, bearer
 "username":"",                    // basic only
 "secret":"...",                   // password or token; write-only, absent keeps the stored one (same target fingerprint)
 "caPEM":"", "insecureSkipTLSVerify":false, "timeout":"10s"}
// GET /api/admin/clusters/{id}/metrics view
{"cluster":"prod","source":"override",    // override, default (--metrics-config or legacy primary AI Prometheus), none
 "override":{"kind":"prometheus","url":"...","direct":false,"filter":"...","authType":"none","insecureSkipTLSVerify":false,"updatedAt":"...","by":"root"},
 "default":{"url":"http://prometheus.monitoring.svc:9090","direct":false,"filter":"","authType":"none"},
 "writable":true}
// POST /api/admin/clusters/{id}/metrics/test answer
{"ok":true,"tookMs":12,"version":"2.50.1","targets":14,"has":{"volumes":true,"nodeExporter":true,"containers":true},"source":"override"}
```

When `{id}` is a remote cluster with an active `*.svc` metrics source and `direct: false`, `GET /api/admin/clusters/{id}/rbac.yaml` appends a least-privilege `k9w-metrics-proxy` Role and RoleBinding (`services/proxy`, `get`, scoped to that service's `resourceNames`). Stored secrets are sealed with AES-256-GCM under `ai-key`, bound to the cluster and endpoint fingerprint (URL, `direct`, auth, username, CA, TLS check), and never appear in responses, logs, audit lines or errors. Direct URLs pass `netguard` and follow no redirects. Audit actions: `metrics_source`, `metrics_source_test`, `rightsizing_switch`, `cluster_ai_settings`, `sizing_settings`.

## Appendix O. Alerts

Per cluster; absent in dev mode. A super-admin (`k9w:super-admin`) sees and edits every cluster. A cluster admin (`k9w:cluster-admin` of cluster `{id}`) may view `{id}`, toggle its switch, edit its rules and limits (`repeatHours`, `maxPerHour`), and send a test message; setting or clearing its bot token or Mattermost-compatible configuration, linking or unlinking its Telegram group, and changing its delivery channel or group assistant settings (`delivery`, `chat`, `privateSecrets`, `secretsInChat`, `mmSecretsInChat`, `identity`, `model`) are `k9w:super-admin` only (`403`). Every other account gets `403`. Bot tokens can be set and cleared, never read.

| Route | Needs | Answer |
|---|---|---|
| `GET /api/admin/alerts` | super-admin or cluster-admin | the overview below: one summary row per cluster the caller administers (`clusters` and `superAdmin`) |
| `GET /api/admin/clusters/{id}/alerts` | super-admin or cluster-admin of `{id}` | the cluster view below (`404 unknown_cluster` when `{id}` does not exist) |
| `PUT /api/admin/clusters/{id}/alerts/enabled` | scoped admin, CSRF, step-up | body `{"enabled":true\|false}`: the cluster's switch, for every replica, without a restart; the view |
| `PUT /api/admin/clusters/{id}/alerts/settings` | scoped admin, CSRF, step-up | the stored settings (`400 invalid_settings`); changing `delivery`, `chat`, `privateSecrets`, `secretsInChat`, `mmSecretsInChat`, `identity` or `model` needs `k9w:super-admin` (`403`); `sendResolved: false` while the deployment turns it on (`deploymentSendResolved` in the view, Helm `alerts.sendResolved`) is `409 helm_managed` |
| `PUT /api/admin/clusters/{id}/alerts/channels` | super-admin, CSRF, step-up | body `{"channels":[{"id":"…","name":"…","type":"telegram\|mattermost","enabled":true,"token":"…","clearToken":false,"chatId":"-1001234567890","apiUrl":"…","wsUrl":"…","channelId":"…"}]}` (max 16 channels; `id` empty on new rows; `token` empty keeps stored/file token; Telegram `chatId` is optional — omitted keeps an existing link, `""` clears a web link, and a non-zero signed 64-bit integer string links that channel directly with source `web`, clears any pending link code, and audits `telegram_link`; clears legacy `settings.delivery` restriction); the view. `400 invalid_settings`, `409 config_from_file`, `409 token_from_file`, `501 token_unavailable` |
| `PUT /api/admin/clusters/{id}/alerts/token` | super-admin, CSRF, step-up | legacy single-channel: body `{"token":"123456:ABC…"}`; the view. `400 invalid_token`, `409 token_from_file` (when a deployment Secret/file wins for `{id}`), `501 token_unavailable` |
| `POST /api/admin/clusters/{id}/alerts/token/test` | super-admin, CSRF | body `{"token":"123456:ABC…","channelId":"…"}`; checks the candidate token (or channel `channelId`'s stored/file token when `token` is empty) via Telegram `getMe` without storing it. Returns `{"ok":true,"botName":"…","ms":…}` or `{"ok":false,"error":"…"}`; `400 invalid_token`, `429 rate_limited` |
| `DELETE /api/admin/clusters/{id}/alerts/token` | super-admin, CSRF, step-up | legacy single-channel: clears the console token of `{id}`; the view. `409 token_from_file` |
| `POST /api/admin/clusters/{id}/alerts/link-code` | super-admin, CSRF, step-up | optional `?channelId=<id>` or `?channel=telegram\|mattermost`; `{"code":"…","expires":"…"}`, shown once (may be claimed via Telegram `/link <code>`, Telegram `/start@<bot> <code>` as sent by the console's **Add to Telegram group** link `https://t.me/<bot>?startgroup=<code>&admin=delete_messages`, or Mattermost-compatible `@<bot> link <code>`; the code is 8 characters of `A-Z2-7`, a valid Telegram start payload). `409 config_from_file` if that channel's target comes from `--alerts-config` |
| `GET /api/admin/clusters/{id}/alerts/channels/{cid}/telegram-chats` | super-admin | the groups Telegram channel `{cid}`'s bot got updates from (newest 20 per bot token, kept with the bot's polling state) and the bot's status: `{"botName":"…","tokenOk":true,"canReadAllGroupMessages":false,"receive":true,"chats":[{"id":"-100…","title":"…","type":"supergroup","lastSeen":"…","migratedTo":"…","migratedFrom":"…","member":"administrator"}],"linked":{"chatId":"-100…","member":"administrator","seen":true,"lastSeen":"…","migratedTo":"…"}}`. `tokenOk` is `false` when Telegram refuses the token and absent when unknown; `member` is the bot's `getChatMember` status (`creator`, `administrator`, `member`, `restricted`, `left`, `kicked`, or `not_found`), absent when unknown; `getMe` and `getChatMember` answers are cached for a minute. `404 unknown_channel` |
| `DELETE /api/admin/clusters/{id}/alerts/link` | super-admin, CSRF, step-up | optional `?channelId=<id>` or `?channel=telegram\|mattermost` (default `telegram`); `204` (unlinking Mattermost clears only the channel, keeping URLs/token for DM-only mode). `409 config_from_file` |
| `PUT /api/admin/clusters/{id}/alerts/mattermost` | super-admin, CSRF, step-up | legacy single-channel: body `{"apiUrl":"https://…","wsUrl":"wss://…","channelId":"26-char-id","token":"…"}` (`wsUrl` and `channelId` optional; empty `channelId` runs in DM-only mode; empty `token` keeps the stored or file token); the view. `400 invalid_mattermost`, `409 config_from_file`, `409 token_from_file`, `501 token_unavailable` |
| `POST /api/admin/clusters/{id}/alerts/mattermost/test` | super-admin, CSRF | body `{"apiUrl":"…","wsUrl":"…","channelId":"…","token":"…","alertChannelId":"…"}` (empty fields fall back to saved/file config for `alertChannelId` or the primary Mattermost-compatible channel); checks `GET /api/v4/users/me` and, when `channelId` is set, `GET /api/v4/channels/{id}` without posting. Returns `{"ok":true,"botName":"…","channelName":"…","ms":…}` (`channelName` omitted in DM-only mode) or `{"ok":false,"botName":"…","error":"…"}`; `400 invalid_mattermost`, `429 rate_limited` |
| `DELETE /api/admin/clusters/{id}/alerts/mattermost` | super-admin, CSRF, step-up | legacy single-channel: clears the Mattermost-compatible configuration and console token of `{id}` (leaves Telegram intact); the view. `409 config_from_file` |
| `POST /api/admin/clusters/{id}/alerts/test` | scoped admin, CSRF | optional body `{"channelId":"…"}` (empty `{}` sends a test message to every enabled configured channel); `204`; `409 not_linked`, `502 telegram_failed`, `429 rate_limited` (6 a minute) |

Alerts from Prometheus and vmalert (the receiver, [ADR 0029](decisions/0029-alertmanager.md); [deploy guide](deploy.md#alerts-from-prometheus-and-vmalert)) have these admin routes, all super-admin only, and the writes with CSRF and step-up:

| Route | Needs | Answer |
|---|---|---|
| `GET /api/admin/clusters/{id}/alerts/receiver` | super-admin | status: `enabled` (the listener runs), `listen`, `port`, `receivedPerMinute`, `droppedPerMinute` and `droppedTotal` by reason (`invalid`, `too_many_alerts`, `body_too_large`, `rate_limited`, `cap`, `size`, `stale`, `bad_json`; the rates and totals are of the replica that answers), `active` and `resolved` external alerts, `maxActive`, `lastReceivedAt`, `lastError`, `lastErrorAt` and `tokens` |
| `GET /api/admin/clusters/{id}/alerts/tokens` | super-admin | `{"cluster","tokens":[{"id","kind","name","prefix","createdBy","createdAt","lastUsed"}],"max":10}`; never a secret or hash |
| `POST /api/admin/clusters/{id}/alerts/tokens` | super-admin, CSRF, step-up | body `{"kind":"ingest\|read\|silence","name":"…"}` (name 1 to 64 characters) makes a token, or `{"rotate":"<tokenId>"}` replaces one by a new secret with the same kind and name (the old secret stops at once). Answer `{"cluster","token":{…},"secret":"k9wa_…"}`: the secret is shown once. `400 invalid_kind`, `400 invalid_name`, `404 unknown_token`, `409 token_limit` (10 per cluster) |
| `DELETE /api/admin/clusters/{id}/alerts/tokens/{tokenId}` | super-admin, CSRF, step-up | revokes the token (on other replicas within 10 seconds); the remaining tokens. `404 unknown_token` |

Audit: `alertmanager_token` with `cluster=<id>` and `create`, `rotate` or `revoke id=<tokenId> kind=<kind> name=<name>`; never the secret. Kind `ingest` sends alerts to the receiver; `read` and `silence` are for [API v2](#alertmanager-api-v2) below.

The alert routing of a cluster (an Alertmanager configuration, [deploy guide](deploy.md#alert-routing)) has these routes, for the cluster admins of `{id}` and the super-admins, the writes with CSRF:

| Route | Needs | Answer |
|---|---|---|
| `GET /api/admin/clusters/{id}/alerts/config` | scoped admin | `{"cluster","yaml","bindings","source":"default\|stored\|helm","locked":[…],"updatedBy","updatedAt","error","templateErrors","defaultInhibitRules","hasInhibitRules","channels":[{"id","name","type"}]}`. With `source` `default`, `yaml` is what k9w generates from the settings; `locked` names what Helm sets: its top-level sections (`route`, `receivers`, `inhibit_rules`, `time_intervals`, `global`) and `bindings` (`yaml` when Helm's YAML cannot be read); `error` says why a stored or Helm configuration is not in force (the generated one is then) |
| `PUT /api/admin/clusters/{id}/alerts/config` | scoped admin, CSRF | body `{"yaml":"…","bindings":{"<receiver>":{"channels":["<channelId>"],"template":{"title":"…","text":"…"}}}}`; the view. Allowed: `route`, `receivers` (`name` and `webhook_configs` only, no `url_file`; `http_config` takes credentials and headers as values only: no `*_file`, `*_ref`, header `files`, proxy or `oauth2`, however the YAML writes it), `inhibit_rules`, `time_intervals`, `global.resolve_timeout`; 64 KiB at most; a webhook URL is `http` or `https` without credentials and is checked against the outbound address rules. `400 invalid_config` (`{"error":{"code","message","line"}}`, `line` when the YAML says where), `409 helm_managed` when the body changes a section or the bindings that `alerts.clusters.<id>` sets (sending them as Helm has them, or leaving them out, is fine: they are kept as Helm sets them) |
| `DELETE /api/admin/clusters/{id}/alerts/config` | scoped admin, CSRF | drops the stored configuration and bindings: the generated (or Helm) one applies; the view |
| `POST /api/admin/clusters/{id}/alerts/config/test` | scoped admin, CSRF | body `{"labels":{"alertname":"…",…}}`; `{"routes":[{"receiver","groupBy","groupByAll","groupWait","groupInterval","repeatInterval","continue","channels","webhooks","timeMuted"}],"silencedBy":[…],"inhibitedBy":[…]}` for an alert with these labels now. `400 invalid_config` |
| `GET /api/admin/clusters/{id}/alerts/history` | scoped admin | query `fingerprint` (optional), `limit` (1 to 2000, default 200) and `before` (optional: the preceding page’s `nextBefore` cursor, or an RFC 3339 time to take only strictly older records); `{"cluster","records":[{"at","sequence","fingerprint","alertname","labels","event":"fired\|resolved\|silenced\|inhibited\|sent\|failed","silencedBy","inhibitedBy","receiver","channel","error","detail"}],"more","nextBefore"}`, newest first with higher sequences first for equal timestamps. `nextBefore` is present when `more` is true. Pass it back unchanged with the same filter to include the remaining records with the same timestamp. Kept up to 7 days, 2000 records and 256 KiB compressed per cluster. `400 invalid_limit`, `invalid_before` |

Audit: `alertmanager_config` with `cluster=<id>` and, for each receiver, `receiver=<name> webhooks=<hosts> channels=<ids>` (webhook hosts only, never a whole URL), or `reset`.

The receiver listener (`--alerts-listen`, default `:9094` with Helm) is separate from the API above and serves only:

| Route | Needs | Answer |
|---|---|---|
| `POST /alertmanager/{cluster}/api/v2/alerts` | ingest token of `{cluster}` as `Authorization: Bearer <token>` or basic authentication (any user, the token as password) | body `models.PostableAlerts`, as Prometheus 2.x and 3.x and vmalert send it. `200` with an empty body when all alerts are kept |
| `POST /alertmanager/{cluster}/webhook` | the same | body of an Alertmanager `webhook_config` (`"version":"4"`); its `alerts` are taken |

Errors are `{"code":<status>,"message":"…"}`: `400` (body not JSON, more than 1000 alerts, or some alerts dropped: the valid ones are kept and the message names the first reasons), `401` (no or wrong token, or a token of another cluster; with `WWW-Authenticate`), `403` (a token that is not of kind `ingest`), `405`, `413` (body over 1 MiB), `429` (more than 20 requests a second, burst 40, per token; with `Retry-After`). Alerts are checked as Alertmanager checks them: `alertname` is required, at most 40 labels and 40 annotations, label names `[a-zA-Z_][a-zA-Z0-9_]*`, label values cut to 1 KiB and annotation values to 4 KiB, at most 16 KiB per alert after cutting, 2000 active external alerts per cluster (a new one beyond that is dropped and counted; known ones are still updated). A missing `endsAt` is now plus 5 minutes (`resolve_timeout`); an `endsAt` in the past resolves the alert, which is kept 10 minutes so that it can be reported resolved. A `cluster` label is only a label: the path and the token choose the cluster. The fingerprint is Alertmanager's (`model.LabelSet.Fingerprint`). The paths of the receiver listener have no base path. With `--alerts-ingest-on-main` (Helm `ingress.alertsReceiver.enabled`) the same two routes are also served by the main server, with the same tokens and limits, under its base path; without it they answer `404` there.

### Alertmanager API v2

The main server serves the API v2 of Alertmanager for a cluster, so that `amtool`, Grafana's Alertmanager data source and Karma work against k9w ([ADR 0029](decisions/0029-alertmanager.md); [deploy guide](deploy.md#alertmanager-api-v2-amtool-grafana-karma)). The routes are under the base path of k9w, `<cluster>` is `default` or the id of a remote cluster, and the bodies are those of Alertmanager's `api/v2` (`models.GettableAlerts`, `AlertGroups`, `GettableSilences`, `PostableSilence`, `AlertmanagerStatus`, receivers):

| Route | Answer |
|---|---|
| `GET /alertmanager/<cluster>/api/v2/status` | `AlertmanagerStatus` with the configuration |
| `GET /alertmanager/<cluster>/api/v2/receivers` | the receivers |
| `GET /alertmanager/<cluster>/api/v2/alerts` | built-in, pushed and pulled alerts, available from every replica; query `active`, `silenced`, `inhibited`, `unprocessed` (each true unless set to false), `filter=<matcher>` (repeat; Alertmanager's matcher syntax, all must match) and `receiver=<regex>` (matched against the whole name) |
| `GET /alertmanager/<cluster>/api/v2/alerts/groups` | alert groups; the same query |
| `GET /alertmanager/<cluster>/api/v2/silences` | silences; query `filter`, `active`, `pending`, `expired` (true unless false); order: active (next to end first), pending, expired |
| `GET /alertmanager/<cluster>/api/v2/silence/<id>` | one silence; `404` without a body when it is not there (or not for the caller) |
| `POST /alertmanager/<cluster>/api/v2/silences` | body `PostableSilence` (with `id` to update); answer `{"silenceID":"…"}` |
| `DELETE /alertmanager/<cluster>/api/v2/silence/<id>` | expires the silence; `200` without a body |

`POST /alertmanager/<cluster>/api/v2/alerts` and `/webhook` are the receiver routes above (with `--alerts-ingest-on-main`); a session or a token of another kind is refused there.

**Callers.** A signed-in user (the session cookie; a write also needs `X-CSRF-Token` and the same origin), or a token of the cluster in the path as `Authorization: Bearer <token>` or basic authentication (any user, the token as password); no CSRF is needed with a token. A token of kind `read` may use the `GET` routes, `silence` the `GET` routes and the two silence writes, and acts as a cluster admin; an `ingest` token is refused (`403`). A token of another cluster, a wrong token and no credentials answer `401` (with `WWW-Authenticate`), so the answer does not say which clusters exist. A cluster that does not exist and one the user may not see answer the same `404`. At most 300 requests a minute per token or user (`429` with `Retry-After`).

**What a user sees.** Alerts (and alert groups) of the namespaces the user may read on that cluster, never those of a namespace the protection of k9w hides from them; alerts without a `namespace` label only for a cluster admin and up. Silences: a cluster admin sees all of them, others those that pin `namespace="<name>"` of a namespace they may read. `status` and `receivers` (they show the configuration) are for a cluster admin and up, and for `read` and `silence` tokens.

**Silence rights.** An editor may create, update and expire a silence only when it has exactly one matcher on `namespace`, an equality (not a regular expression, not `!=`), and they may edit in that namespace; updating a silence needs the right on its old and on its new matchers. Any other silence needs a cluster admin or a `silence` token; a k9w cluster admin is still refused `kube-system` and the protected namespaces. `createdBy` is always the account name, or `token:<name>`; the one in the body is ignored. Refused: `403`; a silence the caller may not read answers like one that is not there.

**Errors** are Alertmanager's: a JSON string with `400` (bad `filter` or `receiver`, end before start, end in the past, a matcher that does not compile) or `404`/`500`; `422` with `{"code","message"}` for a body or parameter that fails validation (not a boolean, a silence ID that is not a UUID, no matchers); `503` when the alert engine is not available.

Audit: `alert_silence` with `create`, `update` or `expire id=<id>`, `matchers=<n> pinned=<true|false>`, `token=<tokenId>` for a token, and the namespace it is pinned to; refused attempts are `denied`.

While a cluster's alerts are off, `link-code` and `test` answer `409 alerts_disabled`; the switch, settings, `channels`, token and unlink routes still work so a cluster can be configured before turning it on. `--alerts` / `alerts.enabled` is the default of the primary cluster's switch (`enabledSource: "deployment"`); remote clusters default to off (`enabledSource: "default"`). Once changed in the console, the stored switch wins (`enabledSource: "web"`); setting it back to the default value drops the stored switch, so the deployment decides again. Each cluster's console bot tokens and Mattermost-compatible bot tokens are sealed with AES-256-GCM bound to that cluster id and are never returned in an answer. Once a cluster's channels are initialized (`cluster.<id>.channels`), the alerts store upgrades to schema version `3` and removes legacy single-channel keys (`.token`, `.link`, `.mm`, `.mmtoken`): older binaries reject schema `3` with `ErrNewerSchema`, so rolling back to an earlier release requires restoring the alerts Secret/`alerts.json` (or `.k9wb` backup) or re-configuring alerts. Audit lines (`alert_switch`, `alert_token`, `alert_channels`, `alert_settings`, `telegram_link_code`, `telegram_link`, `telegram_unlink`, `alert_test`, `telegram_question`) carry `cluster=<id>` and (for channel-scoped actions) `channel=<channelId>`, and never carry tokens.

Overview (`GET /api/admin/alerts`):

```json
{"superAdmin":true,
 "clusters":[{"cluster":"default","displayName":"Primary","primary":true,
              "enabled":true,"enabledSource":"web","deploymentEnabled":false,
              "delivery":"telegram",
              "tokenSet":true,"tokenSource":"web","linked":true,"chatTitle":"Ops",
              "botName":"k9w_bot","lastPoll":"…","lastError":"","lastErrorAt":"",
              "mmConfigured":false,"mmState":"off","mmBotName":"","open":2,
              "channels":[{"id":"ch-1","name":"Ops TG","type":"telegram","enabled":true,
                           "ready":true,"tokenSet":true,"botName":"k9w_bot","state":"ok","lastError":""}]}]}
```

Cluster view (`GET /api/admin/clusters/{id}/alerts`):

```json
{"cluster":"default","displayName":"Primary","primary":true,
 "enabled":true,"enabledSource":"deployment|default|web","deploymentEnabled":false,
 "tokenSet":true,"tokenSource":"file|web","tokenStorable":true,"canManageBot":true,
 "linked":true,"linkSource":"file|web","chatId":"-1001234567890","chatTitle":"Ops","linkedAt":"…","codeExpires":"…",
 "mattermost":{"configured":true,"source":"file|web","configSource":"file|web","channelSource":"file|web","storable":true,
               "apiUrl":"https://chat.example.com","wsUrl":"wss://chat.example.com/api/v4/websocket",
               "channelId":"…","channelName":"Ops Alerts","linkedAt":"…","botName":"k9w_mm_bot",
               "state":"ok|error|unauthorized|forbidden|suspended|off",
               "lastConnect":"…","lastError":"…","lastErrorAt":"…","suspendedUntil":"…"},
 "channels":[{"id":"ch-tg-1","name":"Ops TG","nameSource":"file","type":"telegram","enabled":true,
              "sendResolved":true, // either type; only when the deployment sets it for the channel
              "source":"file|web","storable":true,"tokenSet":true,"tokenSource":"file|web",
              "linked":true,"linkSource":"file|web","chatId":"-1001234567890","chatTitle":"Ops","linkedAt":"…",
              "codeExpires":"…","botName":"k9w_bot","lastPoll":"…","lastError":"","lastErrorAt":"",
              "migratedTo":"-1001234567890"},
             {"id":"ch-mm-1","name":"Ops MM","nameSource":"file","type":"mattermost","enabled":true,
              "source":"file|web","storable":true,"configured":true,"configSource":"file|web",
              "channelSource":"file|web","apiUrl":"https://chat.example.com",
              "wsUrl":"wss://chat.example.com/api/v4/websocket","channelId":"…",
              "channelName":"Ops Alerts","linkedAt":"…","botName":"k9w_mm_bot",
              "state":"ok|error|unauthorized|forbidden|suspended|off",
              "lastConnect":"…","lastError":"…","lastErrorAt":"…","suspendedUntil":"…"}],
 "status":{"replica":"…","botName":"…","lastPoll":"…","lastError":"…","lastErrorAt":"…",
           "ruleErrors":{"certexpiry":"…"}},
 "deliveries":[{"id":"…","at":"…","kind":"crashloop","state":"firing","count":2,
                "items":["web/api-1: …"],"result":"sent","error":"",
                "channelId":"ch-tg-1","channelName":"Ops TG","channelType":"telegram"}],
 "open":2,"ai":true,"models":["provider/model"],"publicURL":"https://…/","forecastMetricsConfigured":true,
 "limits":{"questionsPerHour":20,"questionsPerUserPerMinute":5},
 "settings":{…}}
```

`channels` lists every configured channel for the cluster (multiple channels of the same type are supported; existing single-channel / `"both"` deployments and stored configurations automatically appear as 1 or 2 entries without manual migration). Top-level `tokenSet`, `linked`, `mattermost`, and `delivery` remain populated from the primary Telegram and Mattermost-compatible channels for backward compatibility with older scripts and callers. `canManageBot` is `true` for `k9w:super-admin` and `false` for a cluster admin (`codeExpires` is omitted from both top-level and `channels[]` when `canManageBot` is `false`). `state` is `firing`, `repeat`, `resolved` or `test`; `result` is `sent`, `failed` or `held` (the hourly limit); `channelId`, `channelName`, and `channelType` identify the target channel on multi-channel deliveries. `deliveries` is newest first, at most 50. On a Telegram channel whose chat ID comes from Helm (`linkSource: "file"`), `migratedTo` is the new chat ID after Telegram turned that group into a supergroup (the old ID no longer receives messages; update `alerts.telegram.clusters.<id>.chatId`); console-linked channels follow a migration by themselves and never carry it.

Settings:

```json
{"rules":{"crashloop":{"enabled":true,"include":[],"exclude":["dev"]},
          "oomkilled":{"enabled":true},"podfailed":{"enabled":true,"threshold":10},
          "image-pull":{"enabled":true,"threshold":5},"pod-pending":{"enabled":true,"threshold":15},
          "workload-unavailable":{"enabled":true,"threshold":10},"hpa-maxed":{"enabled":false,"threshold":30},
          "job-failed":{"enabled":true},"cronjob-missed":{"enabled":false,"threshold":30},
          "nodenotready":{"enabled":true,"threshold":5},"node-pressure":{"enabled":true},
          "pvcusage":{"enabled":false,"threshold":90},"pvc-pending":{"enabled":true,"threshold":10},
          "certexpiry":{"enabled":false,"threshold":14},"security":{"enabled":true},
          "rollout-stuck":{"enabled":true},"service-no-endpoints":{"enabled":true,"threshold":5},
          "disk-fill-forecast":{"enabled":true,"threshold":24},
          "cluster-unreachable":{"enabled":true,"threshold":5},"backup-failed":{"enabled":true,"threshold":26}},
 "repeatHours":4,"maxPerHour":20,"sendResolved":false,"chat":true,"privateSecrets":false,"secretsInChat":false,"mmSecretsInChat":false,
 "delivery":"|telegram|mattermost|both",
 "identity":{"role":"viewer","namespaces":[]},"model":""}
```

Thresholds are minutes (`podfailed`, `image-pull`, `pod-pending`, `workload-unavailable`, `hpa-maxed`, `cronjob-missed`, `nodenotready`, `pvc-pending`, `service-no-endpoints`, `cluster-unreachable`), hours (`disk-fill-forecast`, `backup-failed`), percent (`pvcusage`) and days (`certexpiry`). `cluster-unreachable` and `backup-failed` are primary-cluster rules (`cluster-unreachable` is sent through the primary cluster's channels and the unreachable cluster's own enabled channels; `backup-failed` is sent through the primary cluster's channels only). The CronJob threshold adds extra grace to two expected starts plus `startingDeadlineSeconds`. The Job rule checks failures from the past 24 hours. Namespaced rules accept `include` and `exclude` lists. Omitted rules use their built-in defaults. The forecast rule defaults to on when a cluster has a metrics source configured. The view reports that as `forecastMetricsConfigured: true`. `role` is `viewer`, `editor` or `admin`; empty `namespaces` means every namespace the role allows; empty `model` means the first usable one. Every alert is delivered to every enabled channel in `channels`; legacy `delivery` (superseded by per-channel `enabled` flags in `PUT .../alerts/channels`) remains accepted for backward compatibility (`""` or `"both"` enables configured channels; `"telegram"` or `"mattermost"` maps when no explicit `channels` list has replaced it). `privateSecrets` defaults to `false` and is `k9w:super-admin` only; turning it on also requires `--feature-secret-reveal` (`feature-secret-reveal`) for one-time Secret links to be redeemed. `secretsInChat` (also super-admin only, default `false`) needs `privateSecrets`: the Telegram bot then sends the values in the private chat and deletes the message after a minute; the Mattermost-compatible channel ignores `secretsInChat`; its own `mmSecretsInChat` (super-admin only, default `false`, needs `privateSecrets`) sends the values in a direct message deleted after a minute instead of a one-time link.

### Chat pairing and one-time Secret links

Local and in-cluster modes only (absent in dev mode). Pairing links one k9w account independently to one personal Telegram account and/or one Mattermost-compatible account (1-to-1 per channel) so that the person can receive personal account security notices ([ADR 0025](decisions/0025-account-security-notices.md), [ADR 0026](decisions/0026-mattermost-channel.md)), verify with their TOTP code in private chat, ask private questions as their own k9w identity, and open one-time 60-second `#tgsecret=<token>` Secret links in a browser without creating a web session.

| Route | Needs | Answer |
|---|---|---|
| `GET /api/auth/telegram` | signed-in session | `{"available":true,"paired":false,"pairing":null,"mattermost":{"paired":false,"userId":"…","username":"…","pairedAt":"…"},"pending":null,"totpEnabled":true,"bots":["k9w_bot"],"mmBots":["k9w_mm_bot"],"notices":{"security":false,"available":true}}` (`Cache-Control: no-store`; `notices.reason` is present when `notices.available` is `false`, e.g. when no bot token is configured on the server; `notices.security` defaults to `true` once paired on either channel and does not depend on any cluster's alerts switch) |
| `POST /api/auth/telegram/code` | session, Origin, CSRF, step-up | `{"code":"…","expiresAt":"…"}`, valid 10 minutes, shown once; may be claimed in Telegram (`/pair <code>`) or a Mattermost-compatible DM (`pair <code>`); `409 already_paired`, `409 storage_full` |
| `DELETE /api/auth/telegram/code` | session, Origin, CSRF | `204`; cancels any pending pairing code or unconfirmed claim |
| `POST /api/auth/telegram/confirm` | session, Origin, CSRF, step-up | body `{"tgUserId":12345}` or `{"mmUserId":"…"}`; completes a claimed pairing and returns `{"pairing":{…}}`; `404 no_pending_pair`, `409 pair_not_claimed`, `409 pair_mismatch`, `409 already_paired` |
| `DELETE /api/auth/telegram` | session, Origin, CSRF | `204`; removes Telegram pairing, active Telegram private-chat window, and Telegram Secret links (preserves any independent Mattermost-compatible pairing; sends an unpaired security notice when notices were on) |
| `DELETE /api/auth/mattermost` | session, Origin, CSRF | `204`; removes Mattermost-compatible pairing, active Mattermost-compatible private-chat window, and Mattermost-compatible Secret links (preserves any independent Telegram pairing; sends an unpaired security notice when notices were on) |
| `PUT /api/auth/telegram/notices` | session, Origin, CSRF (plus step-up when turning off) | body `{"security":true\|false}` (no unknown fields); returns `{"security":true\|false,"available":true\|false,"reason"?:…}` (`Cache-Control: no-store`). Turning off requires a recent step-up (`401 stepup_required` otherwise) and sends one last notice to the paired private chat(s); turning on needs no step-up. Rate limited to 6 per minute per account (`429 rate_limited` with `Retry-After`). Errors: `400 bad_request`, `401 stepup_required`, `409 not_paired`, `415 unsupported_media_type` |
| `POST /api/auth/telegram/notices/test` | session, Origin, CSRF | empty body or `{}` (no free text); sends one fixed test security notice to the caller's paired private chat(s) and returns `204`. Rate limited to 3 per minute per account (`429 rate_limited` with `Retry-After`). Errors: `400 bad_request`, `409 not_paired`, `409 no_bot`, `415 unsupported_media_type`, `502 telegram_failed` |
| `GET /api/admin/telegram/pairings` | `k9w:super-admin` | `{"pairings":{"alice":{"username":"alice","tgUserId":12345,"tgUsername":"…","tgName":"…","pairedAt":"…","bot":"…","mmUserId":"…","mmUsername":"…","mmBot":"…","mmPairedAt":"…"}}}` (unset channel fields and `muteSecurity:false` are omitted) |
| `DELETE /api/admin/users/{name}/telegram` | `k9w:super-admin`, CSRF, step-up | `204`; unpairs `{name}` (both Telegram and Mattermost-compatible) and ends any active windows or pending Secret links (sends an unpaired notice naming the administrator, without admin IP or detail, when notices were on) |
| `POST /api/auth/telegram-secret` | public (Origin, per-IP rate limit) | body `{"token":"…"}`; consumes the one-time token first, re-checks pairing/window (Telegram or Mattermost-compatible), cluster access, namespace/object protection, live `feature-secret-reveal`, live cluster `privateSecrets`, and Kubernetes RBAC, then returns `{"cluster":"…","namespace":"…","name":"…","type":"…","data":{…}}` with `Cache-Control: no-store` and no `Set-Cookie`. Unknown, expired and already-used tokens all return the same `403 invalid_link`. |

Audit actions: `telegram_pair` (`step=code`, `step=claimed`, `step=confirmed`, plus `channel=mattermost` for Mattermost-compatible), `telegram_unpair` (`via=web|telegram|mattermost|admin`), `telegram_notices` (`security=on|off`), `telegram_notice_test`, `telegram_otp` (`success` or `denied`), `telegram_secret_request` (cluster, namespace, Secret name), and `secret_reveal` with `via=telegram tg_user=<id> cluster=<id>` or `via=mattermost mm_user=<id> cluster=<id>`. Pair codes, OTPs, link tokens, bot tokens and Secret values are never logged or audited. CLI commands (`k9w user …`) run in a separate process and do not send chat security notices.

## Appendix P. Debug containers

Interactive debugging via ephemeral containers (`mode: "ephemeral"`), debug pod copies (`mode: "copy"`), and node debug pods (`mode: "node"`), defined in [ADR 0027](decisions/0027-debug-containers.md). Every Kubernetes call uses the user's impersonated identity.

### P.1 Feature info in `GET /api/me`

`features.debug` is computed per user and selected cluster:

```jsonc
"debug": {
  "enabled": true,            // feature-exec && feature-debug && cluster debug on (ephemeral + copy; RBAC still applies)
  "node": false,              // that && cluster node debug on && admin or cluster-admin of this cluster
  "nodeNamespace": "default", // per-cluster namespace for node debug pods (included when node is true)
  "images": [                 // ordered allowlist; first entry is the dialog default
    {"image": "busybox:1.36", "description": "basic shell tools"},
    {"image": "nicolaka/netshoot:v0.13", "description": "network troubleshooting"},
    {"image": "alpine:3.21", "description": "apk package manager"}
  ],
  "profiles": ["general", "baseline", "restricted", "netadmin"] // + "sysadmin" when debug-sysadmin-profile is true
}
```

### P.2 WebSocket `op: "debug"`

Client → server:

```jsonc
{
  "op": "debug",
  "id": "4",                        // printable ASCII stream id (1–255 bytes), same rules as exec
  "mode": "ephemeral",              // "ephemeral" | "copy" | "node"
  "ns": "default",                  // ephemeral, copy
  "pod": "web-0",                   // ephemeral, copy
  "node": "worker-1",               // node (pod is created in the cluster's nodeNamespace)
  "image": "busybox:1.36",          // must be in debug-images allowlist
  "profile": "general",             // "general" | "baseline" | "restricted" | "netadmin" | "sysadmin"
  "target": "app",                  // ephemeral: optional targetContainerName
  "command": ["sh"],                // default ["sh"]
  "cols": 120, "rows": 40,          // default 80x24 when both 0
  "copy": {                         // copy mode only; all fields optional
    "shareProcesses": true,         // default true
    "stripLabels": true,            // default true
    "stripProbes": true,            // default true
    "setImage": {"app": "busybox:1.36"},                    // each image checked like `image`
    "replaceCommand": {"container": "app", "command": ["sleep", "infinity"]},
    "attachTo": "debug"             // default "debug" (the added debug container) or an existing container name
  }
}
```

Resize (`op: "resize"`), binary stdin/stdout frames and `op: "close"` use the same `id` and layout as `op: "exec"`. Debug sessions share shell limits (`maxShellsPerUser`, per-connection limit), idle timeout, maximum lifetime, step-up requirement, hang-up, and periodic RBAC re-check with `exec`.

Server → client:

- `{"id":"4","t":"debugStatus","text":"pulling image busybox:1.36"}` — progress updates before the container is attached.
- `{"id":"4","t":"debugReady","ns":"default","pod":"web-0","container":"debugger-ab12c"}` — sent once attached, before any binary terminal data frames.
- Final `exit` or `err` frame carries `"cleanup": "deleted" | "kept" | "failed" | "ephemeral"` once a container or debug pod has been created. Copy and node debug pods carry `k9w.io/debug` and `activeDeadlineSeconds = debug.podTTL` and are deleted (grace 0, bounded 5 s) on exit, client `close`, disconnect, timeout, or server shutdown using the user's impersonated client.

Refusal `err` reasons (checked in order; every refusal is audited and creates nothing in Kubernetes):

| Reason | HTTP-like code | Meaning |
|---|---|---|
| `feature_disabled` | 403 | `feature-exec`, global `feature-debug`, or the cluster's debug switch (for `node`: also the cluster's node debug switch) is off, or switched off at runtime |
| `stepup_required` | 401 | no recent two-factor step-up (outside dev mode) |
| `image_not_allowed` | 403 | `image` or a `copy.setImage` entry is not in `debug-images` (after normalising `docker.io/library/` and implicit `:latest`) |
| `profile_not_allowed` | 403 | `profile: "sysadmin"` while `debug-sysadmin-profile` is off |
| `role_required` | 403 | `mode: "node"` by a user who is neither admin nor cluster-admin of that cluster |
| `namespace_protected` | 403 | target namespace (or the cluster's `nodeNamespace` for `node`) is protected |
| `too_many_shells` | 429 | per-user or per-connection shell limit reached |
| `pod_security` | 403 | Pod Security Admission refused creating the node/copy debug pod in the namespace (message names the namespace and fix) |
| `namespace_not_found` | 404 | target or node debug namespace does not exist on the cluster (message names the namespace and fix) |
| `rbac` | 403 | Kubernetes RBAC refused creating, watching or attaching to the debug container/pod |
| `pull_failed` | 502 | image pull failed (`ErrImagePull` / `ImagePullBackOff`) |
| `start_timeout` | 504 | container did not reach `Running` within 2 minutes |

Running debug sessions also emit `idle_timeout` / `max_lifetime` (408) and `access_removed` / `access_unverified` (403) with `cleanup` on the final error frame.

### P.3 Global settings and sweeper status (`GET`/`PUT /api/admin/settings`)

Five global settings in group `debug` are exposed in `GET`/`PUT /api/admin/settings` and editable live (local and in-cluster): `feature-debug` (master switch), `debug-images` (`kind: "json-list"`, JSON array of `{"image":"...","description":"..."}` entries, max 32, no duplicate images after `docker.io/library/` normalisation, description ≤ 80 printable chars; legacy comma-separated lists are also accepted and migrated on read), `debug-sysadmin-profile`, `debug-node-role` (`options`: `admin`, `cluster-admin`, `super-admin`; who may run node debug, always with admin rights on the cluster), and `debug-pod-ttl` (`5m`–`24h`). The former global `debug-node-enabled` and `debug-node-namespace` keys are retired (dropped from `settings.json` / `k9w-settings` after one-time migration to per-cluster settings).

`GET /api/admin/settings` also includes a read-only `debugSweeper` object (never editable via `PUT`):

```jsonc
"debugSweeper": {
  "enabled": true,                    // set by --debug-sweeper / Helm debug.sweeper.enabled
  "lastRun": "2026-12-12T12:00:00Z",  // RFC 3339 UTC timestamp; omitted before first sweep or when disabled
  "lastRemoved": 1,                   // pods removed in the last sweep (when enabled)
  "totalRemoved": 4,                  // cumulative pods removed since process start (when enabled)
  "lastError": ""                     // last sweep error, omitted when empty
}
```

### P.4 Per-cluster debug settings and readiness test

| Endpoint | Who | Purpose |
|---|---|---|
| `GET /api/admin/clusters/{id}/debug` | `k9w:super-admin` or cluster-admin of `{id}` | Returns resolved per-cluster debug config (`enabled`, `nodeEnabled`, `nodeNamespace`, `source`: `"web" \| "deployment" \| "default"`, `globalEnabled`, `execEnabled`, `writable`, `canEdit`, optional `updatedAt`, `by`). |
| `PUT /api/admin/clusters/{id}/debug` | `k9w:super-admin` (step-up required) | Body: `{"enabled": bool, "nodeEnabled": bool, "nodeNamespace": "<dns-label>"}`. Saves sealed per-cluster override under `debug.<id>`, tears down active debug (or node debug) sessions on `{id}` when switched off, and returns the updated view. Audited as `cluster_debug_settings`. |
| `POST /api/admin/clusters/{id}/debug/test` | `k9w:super-admin` or cluster-admin of `{id}` | Optional body: `{"nodeNamespace": "<dns-label>"}` (defaults to cluster's configured `nodeNamespace`). Runs read-only checks (`namespace_exists`, `namespace_protected`, `pod_security`, `editor_rbac`) using cluster `{id}`'s identity and returns `{"ok": bool, "cluster": "<id>", "nodeNamespace": "...", "checks": [{"id", "label", "status": "ok"\|"fail"\|"warn", "message", "fix"?, "snippet"?}]}`. Audited as `cluster_debug_test`. |

### P.5 Audit

Audit actions: `debug_start`, `debug_end` (counted alongside `exec_start` in activity statistics and change-action filters; `debug_end` is quiet in security feeds like `exec_end`), `cluster_debug_settings`, and `cluster_debug_test`. Detail for `debug_start`/`debug_end` includes `mode`, `profile`, `image`, `pod`, `container`, `target`, `node`, `cleanup`, `end`, `exit`, `ms`, and `session` (bounded to 160 characters).

## Appendix Q. Terminal sessions and file transfer

Shells (`op: "exec"`) and debug sessions (`op: "debug"`, every mode) are terminals. A user may
keep several open at once, as tabs that stay alive while the page shows other views.

### Q.1 Limits

- At most `terminal-max-sessions` terminals per user (default 8, 1 to 32), counted over all
  the user's connections and browser tabs, shells and debug sessions together, on each replica.
  The connection limit is never lower: one connection may hold all of them. Over the limit the
  `exec` or `debug` gets `{"id":..,"t":"err","code":429,"reason":"too_many_terminals","message":"at most 8 terminals at once; close one"}`
  and is audited `denied: too_many_terminals`. A shell still closes after `exec-idle-timeout`
  (15 min) without input and after `exec-max-lifetime`.
- Both settings are live (in-cluster: no restart) in Admin > Server > Features,
  `kind: "string"` holding a whole number: `terminal-max-sessions` (`--terminal-max-sessions`,
  `K9W_TERMINAL_MAX_SESSIONS`, Helm `terminal.maxSessions`) and `terminal-file-max-bytes`
  (`--terminal-file-max-bytes`, `K9W_TERMINAL_FILE_MAX_BYTES`, Helm `terminal.fileMaxBytes`;
  default 20971520 = 20 MiB, 1048576 to 1073741824). Another value is `400 invalid_setting`. A value
  the Helm chart sets (other than the default) is read-only in the console: a change answers
  `409 helm_managed`. `--max-shells-per-user` (`K9W_MAX_SHELLS_PER_USER`, Helm
  `maxShellsPerUser`) is a deprecated alias, used (cut to 32) only when `terminal-max-sessions`
  is not set.
- `GET /api/me` carries the live values: `"terminal":{"maxSessions":8,"fileMaxBytes":20971520}`.

### Q.2 The `term` frame

When a shell is accepted by the API server, or a debug container is attached (right after
`debugReady`), the server sends:

```jsonc
{"id":"3","t":"term","session":"q2N4b3BxcnN0dXZ3eHl6MA","cluster":"default","ns":"default","pod":"web-0","container":"app"}
```

- `session` is an opaque token, 128 random bits in base64url without padding (22 characters).
  It names the live session server-side: its owner, cluster, namespace, pod, container, and the
  identity (impersonation) the shell runs as. It dies when the stream ends (exit, close, idle
  timeout, access removed, socket gone); it is never sent again and is not valid on another replica.
- `cluster` is the cluster id (`default` for the primary one). For a debug session `ns`, `pod`
  and `container` are the debug container's (the copy or node pod for those modes). `container`
  is empty when a shell was opened without one (the pod's default container).

### Q.3 Upload: `POST /api/terminal/{session}/upload?dir=<abs dir>&name=<file name>`

The body is the raw file. Same rules as every other `POST /api/...`: session cookie,
same origin, `X-CSRF-Token`; outside dev mode a two-factor step-up as for opening a shell
(`401 stepup_required`). The file is written in the session's container, as the session's
identity (`pods/exec`), by a small `sh -c` script (`uploadScript` in `internal/ws/terminal.go`)
that reads exactly `Content-Length` bytes with `head -c` and then prints the size of the file:
the path is an argument, never part of the script. An existing file is replaced. Stdin stays open
until the script ends, because container runtimes drop unread bytes when it is closed; an image
without `head -c` uses `cat`. `200` is sent only when the file in the container has the full size.

- `Content-Length` is required (`411 length_required`) and at most `terminal-file-max-bytes`
  (`413 file_too_large`, before anything is read). The generic 1 MiB body limit does not apply.
- `name`: 1 to 255 bytes of UTF-8, no `/`, no `..`, no NUL or other control character, not `.`
  (`400 invalid_name`). `dir`: absolute, no NUL, at most 4096 bytes (`400 invalid_path`).
- `200 {"path":"/tmp/notes.txt","size":13}` on success. The directory must exist
  (`404 not_found`); a write the container refuses (permissions, a full disk, a directory of that
  name) is `422 write_failed` with the shell's error line, and so is a file that arrived
  incomplete (the message gives both sizes); a body shorter than its
  `Content-Length` is `400 incomplete_body`.

### Q.4 Download: `GET /api/terminal/{session}/download?path=<abs path>`

Same session, origin and step-up rules. First `sh -c` checks the path and prints its size
(`stat -c %s`, else `wc -c`), the path as an argument; then `cat <path>` streams it.

- `path`: absolute, no NUL, not ending in `/` (`400 invalid_path`). A missing path, a directory
  or anything but a regular file is `404 not_found` with a message; a file the shell's user cannot
  read is `403 not_readable`.
- A file larger than `terminal-file-max-bytes` is `413 file_too_large` before any byte is sent.
  The bytes copied are capped too: a file that grows past the limit while it is sent ends the
  response early (the connection is cut, so a partial file never looks complete).
- `200` with `Content-Type: application/octet-stream`,
  `Content-Disposition: attachment; filename="<ASCII name>"; filename*=UTF-8''<name>` and
  `X-K9w-File-Size: <bytes>` (the size measured first; there is no `Content-Length`).

### Q.5 Errors common to both

`{"error":{"code":..,"message":..}}` as everywhere:

| Status | Code | When |
|---|---|---|
| 404 | `unknown_session` | the token is not a live session of the caller (another user's token is the same), it ended, or the caller's identity on its cluster changed since it was opened |
| 403 | `feature_disabled` | shells are switched off (`feature-exec`) |
| 401 | `stepup_required` | no recent two-factor step-up (not in dev mode) |
| 403 | `namespace_protected` | the namespace is protected for the caller |
| 403 | `forbidden` | the cluster refused `pods/exec` for the session's identity |
| 422 | `no_tools` | the image has no `sh`, `cat` or `stat`/`wc`: "the container image has no shell tools ..." |
| 422 | `read_failed` | the file could not be read (the shell's error line follows) |
| 429 | `too_many_transfers` | the user already runs 3 transfers |
| 404 | `not_found` | the pod or container is gone, or (above) the file or directory |
| 502 | `exec_failed` | the exec could not run; `504` when the transfer took over 10 minutes |
| 405 | `method_not_allowed` | upload is `POST`, download `GET` |

Every transfer, done or refused, writes an audit line: action `terminal_file`, resource `pods`,
namespace and name the session's pod (none when the session is unknown), outcome `success`,
`denied` or `failure`, and detail `dir=up|down path=<path> size=<bytes> container=<c or -> cluster=<id>`,
plus `reason=<code>` on a refusal or failure. The path keeps letters, digits and `-_.:/` (others
become `_`) and is cut to fit the 160-byte detail. The file content is never logged.

## Appendix R. Service traffic map

Per cluster (`X-K9w-Cluster` or `?cluster=`), off by default ([ADR 0030](decisions/0030-traffic-map.md)). While it is off for a cluster, all four read routes answer `403 feature_disabled` and `GET /api/me` reports `features.trafficmap: false`.

Traffic metrics are read from the cluster's configured Prometheus-compatible metrics source using fixed PromQL templates (`traces_service_graph_*` from OpenTelemetry Collector and/or `obi_network_flow_bytes_total` from OBI); no user input enters PromQL. Pre-filter query results are cached in memory across callers (`30 s` for `15m`/`1h`, `5 min` for `24h`/`7d`) and never leave the server. Every response is filtered to the namespaces the caller's own Kubernetes identity can list (Services and workloads), minus protected and hidden namespaces:

- Both ends visible: full edge.
- One end visible, one end hidden: the hidden end collapses into one `OtherNamespaces` node (no name or peer count; `rps` and `bytesPerSec` are summed, `failedRatio` is weighted by `rps`).
- Neither end visible: dropped completely, absent from edges, nodes, notes and truncation.
- Unresolved peer names are shown only when the caller can read every namespace with nothing hidden; other callers receive `Unresolved` without a name.
- Asking for a protected namespace by name returns `403 namespace_protected` and records `protected_namespace_denied` in the audit log.

Absent figures (`rps`, `failedRatio`, `bytesPerSec`, `p50`, `p95`) mean "not measured by this source", never zero. When a cluster has no metrics source, no traffic series, missing Kubernetes labels, or an unreachable source, the routes return HTTP `200` with `supported: false`, a machine `code` (`no_source`, `no_series`, `no_labels`, `unreachable`) and an actionable `message`. When supported but no edges fall in the window and scope, `supported: true` with `code: "no_traffic"` is returned.

### R.1 `GET /api/traffic?namespace=<ns>&window=<w>`

Returns the traffic map for one namespace or all visible namespaces (`namespace` empty). `window` is `15m` (default), `1h`, `24h` or `7d`. Any invalid or duplicate query parameter is `400 bad_request`. At most 2,000 filtered edges are returned (`truncated: true` when cut).

```jsonc
{
  "supported": true,
  "code": "no_traffic",               // omitted when edges are present; or no_source|no_series|no_labels|unreachable when supported=false
  "message": "...",                   // present with code
  "source": "otel+obi",               // otel, obi, or otel+obi
  "window": "15m",
  "windows": ["15m", "1h", "24h", "7d"],
  "asOf": "2026-12-22T12:00:00Z",
  "stale": false,                     // omitted when false
  "truncated": false,                 // omitted when false
  "notes": [],                        // omitted when empty
  "nodes": [
    {"id": "Deployment/shop/web", "kind": "Deployment", "namespace": "shop", "name": "web", "traced": true, "ready": 2, "desired": 2},
    {"id": "StatefulSet/shop/payment", "kind": "StatefulSet", "namespace": "shop", "name": "payment", "traced": true, "ready": 0, "desired": 1},
    {"id": "OtherNamespaces", "kind": "OtherNamespaces", "traced": true}
  ],
  "edges": [
    {"from": "Deployment/shop/web", "to": "StatefulSet/shop/payment", "kind": "request", "rps": 41.2, "failedRatio": 0.002, "source": "otel", "directed": true},
    {"from": "Deployment/shop/web", "to": "StatefulSet/shop/cache", "kind": "network", "bytesPerSec": 148200, "source": "obi", "directed": false}
  ],
  "quiet": [
    {"id": "Deployment/shop/worker", "kind": "Deployment", "namespace": "shop", "name": "worker", "traced": false, "ready": 1, "desired": 1}
  ]
}
```

Node kinds: `Deployment`, `StatefulSet`, `DaemonSet`, `Service`, `External`, `OtherNamespaces`, `UntracedCaller`, `Unresolved`. Edge kinds: `request`, `database`, `messaging`, `network`. `quiet` lists visible workloads in scope that have no edge in the window.

`ready` and `desired` are the ready and wanted pods of a `Deployment`, `StatefulSet` or `DaemonSet`, in `nodes` and `quiet` (`0` is a real count). They are absent for every other node kind, and when the workload's status is not known. R.2 returns them too; R.4 does not.

### R.2 `GET /api/traffic/focus?kind=<k>&namespace=<ns>&name=<n>&hops=1|2&window=<w>`

Returns the same `Map` shape restricted to the 1-hop (default) or 2-hop neighbourhood of one Kubernetes object (`kind` in `Deployment`, `StatefulSet`, `DaemonSet`, `Service`), with `focus` set to the resolved node ID and `quiet: []`. When `kind` is `Service`, the Service is matched to the single workload its selector targets when one exists. A target in a non-protected namespace the caller cannot list returns an empty `no_traffic` map without revealing whether the object exists.

### R.3 `GET /api/traffic/edge?from=<id>&to=<id>&window=<w>`

Returns latency percentiles (`p50`, `p95` in seconds, OTel only; server histogram with client histogram fallback) and a time series (`points`, timestamps in Unix seconds) for one edge in the caller's visible graph.

```jsonc
{
  "from": "Deployment/shop/web",
  "to": "Deployment/shop/checkout",
  "window": "15m",
  "supported": true,
  "p50": 0.015,
  "p95": 0.085,
  "points": [
    {"t": 1766403900, "rps": 20.0, "failedRatio": 0.1}
  ]
}
```

Both `from` and `to` are validated as node IDs (`400 bad_request` if malformed) and checked against the caller's scope. Naming a protected namespace on either end returns `403 namespace_protected` (audited). A hidden pair that the caller cannot see returns the exact same answer (`200` with `supported: false`, no latency fields, `points: []`) as a pair that does not exist.

### R.4 `GET /api/traffic/callers?kind=<k>&namespace=<ns>&name=<n>`

Returns incoming callers over a fixed `24h` window for the Delete and Scale-to-0 confirmation notices (`kind` in `Deployment`, `StatefulSet`, `DaemonSet`, `Service`).

```jsonc
{
  "supported": true,
  "window": "24h",
  "callers": [
    {"node": {"id": "Deployment/shop/web", "kind": "Deployment", "namespace": "shop", "name": "web", "traced": true}, "rps": 20.0}
  ],
  "otherNamespaces": true,
  "untracedCaller": false
}
```

Hidden incoming peers set `otherNamespaces: true` without naming or counting them; `UntracedCaller` sets `untracedCaller: true`. Undirected OBI peers of the target are included as callers with `bytesPerSec`; OBI traffic from External (mostly kubelet probes) is not. When the caller cannot list the Services and workloads of `namespace`, the answer is `supported: false`.

## Appendix S. Security check

Select the cluster with `X-K9w-Cluster` or `?cluster=`. The default is the primary cluster. The effective switch is `features.security` in `GET /api/me`. The report is available to a `k9w:super-admin` and the selected cluster's cluster admins. With accounts, the scan and acceptance routes require a super-admin, recent two-factor step-up, same origin and CSRF token. Dev mode allows the report when enabled at startup. Read-only mode also allows scanning and acceptance because these routes write only k9w state.

Errors use `{"error":{"code":"feature_disabled","message":"the security check is off"}}` with HTTP 404 when disabled. A role refusal is 403 `forbidden`. A missing step-up is 401 `stepup_required`. An unreadable or newer report answers 503 `unavailable` or `newer_state`, respectively.

### S.1 `GET /api/security`

A new report returns `200` with this JSON. When scheduled, `next` is an RFC 3339 timestamp from the effective schedule in B.7. With automatic scans off, the report omits `next`.

```json
{"state":"never","next":"2026-12-27T02:00:00Z","findings":[],"gaps":[],"checked":{},"advice":{},"canScan":true}
```

`state` is `never`, `running`, `ok`, or `failed`. The report may include `started`, `finished`, `next` (RFC 3339) and `error` (a short failure message). Findings and coverage from the last completed scan remain available during a scan or after a failed attempt. A completed report can have this shape.

```json
{
  "state": "ok",
  "started": "2026-12-27T02:00:00Z",
  "finished": "2026-12-27T02:00:14Z",
  "next": "2026-12-28T02:00:00Z",
  "findings": [
    {
      "id": "d5ea7f3d3b8d99b5",
      "rule": "privileged-container",
      "category": "config",
      "severity": "high",
      "confirmed": false,
      "object": {"group":"apps","kind":"Deployment","namespace":"shop","name":"gateway"},
      "container": "gateway",
      "title": "Privileged container",
      "evidence": ["The container is configured as privileged."],
      "firstSeen": "2026-12-27T02:00:14Z",
      "lastSeen": "2026-12-27T02:00:14Z",
      "accepted": {"by":"admin","at":"2026-12-27T03:00:00Z","until":"2027-01-26T03:00:00Z","reason":"Replacement scheduled"}
    }
  ],
  "gaps": [{"category":"image","code":"no_source","text":"Image coverage is unavailable."}],
  "checked": {"workloads":7,"services":5,"routes":2,"probes":10,"images":0},
  "advice": {"privileged-container":{"rule":"privileged-container","risk":"The container has broad host access.","fix":"Remove privileged mode.","verify":"Check the updated workload security context."}},
  "canScan": true
}
```

- `category` is `endpoint`, `image`, `config` or `access`. `severity` is `critical`, `high`, `medium` or `low`. `exposure` is optional and can be `public`, `possible` or `cluster`.
- A finding can have `endpoint` with `service`, `port`, `path`, optional `publicPath`, `status`, `fingerprint` and optional `via` (object references). `rotate` is an optional list of object references.
- A finding can have `image` with `ref`, optional `digest`, `source` (`trivy-operator` or `scanner`), `scanned` (RFC 3339), `counts` (severity to integer), `fixable`, optional `usedBy` (object references) and optional `cves`. Each CVE has `id`, `package` and `severity`. `installed`, `fixed`, `cvss`, `epss` and `kev` are optional.
- Object references have `kind` and `name`. They can also have `group` and `namespace`. A gap can have `object` and `count`. Advice can have `sample` and `verify`.
- `resolved`, when present, is an array with the same shape as `findings`. A finding stays there for seven days after a scan verifies that it cleared. Keep accepted findings in a separate list while `accepted.until` is in the future.
- `truncated`, when present, is the number of findings omitted by a count or storage limit. For a cluster admin, k9w filters the objects and references and omits aggregate counts that include protected namespaces. `checked` is then `{}` and `truncated` is absent.

### S.2 `POST /api/security/scan`

Send an empty body. The reply is `202 {"state":"running"}`. If a scan owns the cluster's lease, the reply is 409 `scan_running`. Manual scans are limited to one start per cluster per minute across replicas. The rate-limit response is 429 `rate_limited` with `Retry-After: 60`. Poll the report to follow the scan.

### S.3 `PUT /api/security/accepted/{id}` and `DELETE /api/security/accepted/{id}`

PUT takes `{"reason":"Replacement scheduled","days":30}` and returns `200` with `{"by":"admin","at":"2026-12-27T03:00:00Z","until":"2027-01-26T03:00:00Z","reason":"Replacement scheduled"}`. The reason must contain 1 to 500 UTF-8 bytes after trimming whitespace. `days` is an integer from 1 to 180. DELETE takes an empty body and returns `204` with no body. An unknown finding id returns 404 `not_found`.

### S.4 `GET /api/admin/clusters/{id}/security` and `PUT /api/admin/clusters/{id}/security`

Both routes require a super-admin, and PUT requires step-up. GET returns a `200` view. PUT takes `{"enabled":true}` and returns the same view with the effective settings.

```json
{"cluster":"default","enabled":true,"enabledSource":"web","deploymentEnabled":false,"writable":true,"helmEnabled":false}
```

`enabledSource` is `deployment`, `web` or `unavailable`. Unreadable switch state reports `enabled:false`. `writable` describes the cluster settings store. `helmEnabled` marks a deployment lock. Turning off a deployment-enabled switch returns 409 `helm_managed`. Setting the value back to the deployment default clears the override.

### S.5 Explain a finding with the assistant

On the usual cluster-scoped socket, send `{"op":"ai","id":"7","ai":{"kind":"ask","findingId":"d5ea7f3d3b8d99b5"}}`. The assistant uses its first usable model for a new conversation unless the message supplies `model`. Supply `conv` and optionally `rev` to continue an existing conversation. The server loads and authorizes the finding. The request carries no finding text. The socket streams the usual assistant frames, including `conv`, `text` and `done`.

A refused lookup returns a `done` frame with `end:"error"` and one of `forbidden`, `feature_disabled`, `unavailable`, or `not_found` as its `code`. A finding outside the reader's namespace scope and an unknown finding id both return `not_found`. The explanation covers the risk, the fix and how to verify the fix.

### S.6 `POST /api/security/analysis`

Optional AI text for an HTML or Word export. Send JSON such as `{"findingIds":["d5ea7f3d3b8d99b5"]}` with the usual same-origin and CSRF headers. Pass one to eight current finding IDs that represent different problems, worst first. The server reads the stored report under the caller's security and assistant permissions and supplies the prompt. It selects the first usable model for this cluster. The user cannot pass a prompt or a model. Each problem call can use up to four finding records, 12 KiB of input data and 1,200 output tokens. Calls run in sequence and use the normal assistant limits and accounting.

The response streams newline-delimited JSON. A `start` line gives the `model` label. Each `problem` line gives the requested `id`, a `text` answer or a `code` and `note` on failure, and the `samples` and `total` finding counts when available. A `summary` line carries the action plan or its failure, and `done` closes the stream. Missing or out-of-scope IDs return the same `not_found` result. Closing the request cancels the active call and stops the batch. The endpoint changes no cluster or scan data and creates no conversation in History.
