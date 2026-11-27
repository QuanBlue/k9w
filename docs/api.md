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
