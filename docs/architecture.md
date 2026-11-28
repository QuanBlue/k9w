# Architecture

This page explains how w9s is built and why. Parts that exist today are marked **Built**. Anything marked **Planned** is a design decision that is not implemented yet. The wire contract is in [api.md](api.md); the security design is in [security.md](security.md).

## Overview

```
Browser (SolidJS)
   |  HTTP(S): <base>/api/*   (JSON, cookie session, CSRF header)
   |  WS(S):   <base>/ws      (one multiplexed socket per tab)
   v
w9s (single Go binary, 1 replica)
   |  dev mode:      kubeconfig identity, no login
   |  local/cluster: impersonates user=w9s:<name>, groups=[w9s:<role>...]
   v
kube-apiserver  -- Kubernetes RBAC decides everything
```

w9s is one Go binary with the built frontend embedded through `go:embed`. It talks to the Kubernetes API server and nothing else. It keeps no cache of the cluster. Accounts live in a file (local mode) or in two Secrets (in-cluster mode).

**Built.** Routes live under the base path, the path of `--external-url` (`""` for `https://w9s.example.com`, `/a/w9s` for `https://admin.example.com/a/w9s`): `<base>/api/...`, `<base>/ws`, `<base>/assets/...`, `<base>/healthz`, `<base>/readyz`, and the single-page app under `<base>/` with deep links such as `<base>/ns/default/pods`. `GET <base>` redirects to `<base>/`, anything else outside the base path is `404`, and `/healthz` and `/readyz` are also answered at the root for probes. A wrapper in `internal/server` checks the prefix on a segment boundary, refuses non-canonical paths, and hands the rest of the stack root-relative paths. The frontend is built with relative asset URLs (Vite `base: "./"`); the server inserts `<base href="<base>/">` into `index.html`, and the app reads the base from it once (`web/src/base.ts`) for `fetch`, the WebSocket URL and the history router. One binary therefore serves any base path chosen at deploy time. The reverse proxy must forward the full path unchanged. `make dev` (Vite on 5173) serves at the root only. Details in [api.md](api.md) D.1 and [ADR 0004](decisions/0004-base-path.md).

Because the backend never decides what a user may do, there is no authorization layer in w9s. Kubernetes RBAC is the only one.

**Built:** browsing every resource kind the cluster serves (through API discovery, so custom resources too), describe, YAML with Secret masking, drill-down, logs, an interactive shell, login with local accounts and TOTP, impersonation, and an audit log. **Planned:** edit, delete, scale, restart, Secret reveal, port forward, the Helm chart.

## Run modes

| | Dev | Local | In-cluster |
|---|---|---|---|
| Flags | `--dev-kubeconfig[=PATH]` | `--kubeconfig=PATH --users-file=PATH --external-url URL` | none; chosen when `KUBERNETES_SERVICE_HOST` is set; `--external-url` required |
| Status | Built | Built | Code exists; not run in a real pod; no Helm chart |
| Login | None | Password and TOTP | Password and TOTP |
| Kubernetes identity | The kubeconfig user | Impersonated `w9s:<name>` through the kubeconfig identity | Impersonated `w9s:<name>` through the pod's ServiceAccount |
| User store | None | JSON file and a keys file, mode `0600` | Secrets `w9s-users` and `w9s-keys` in the pod's namespace |
| Binding | `127.0.0.1` only | `--listen`, default `127.0.0.1:8080` | `--listen` |
| Intended use | Building and trying the UI | Development and testing of login and impersonation | The real deployment |

The mode follows from the flags: `--dev-kubeconfig` and `--kubeconfig` exclude each other, and with neither, w9s must be inside a pod or it refuses to start. There is no configuration that serves cluster data without either dev mode or a login. Details of local mode are in [local-mode.md](local-mode.md).

The `internal/app` package assembles the pieces for the chosen mode: the Kubernetes client factory, the user store and keys, the auth service, the audit writer, the WebSocket hub and the HTTP server. It is the only package that knows both `internal/auth` and `internal/server`.

## Why it stays light

Each rule below exists to keep memory flat as the cluster grows. Measured so far, on small runs: idle RSS about 14 to 15 MB, binary 16.7 MB, initial JavaScript 35.8 KB gzipped. About 82 to 86 MB is reached at the peak of a login, because argon2id uses 64 MiB. A benchmark with thousands of objects has not been published yet.

### Lists use the Table API

**Built.** List and watch requests ask for `application/json;as=Table;v=v1;g=meta.k8s.io,application/json` with `includeObject=Metadata`. The API server returns columns and cells already formatted, the same ones `kubectl get` prints. The backend forwards rows and never holds full objects. Custom resources get sensible columns for free, because the server decides them.

### Discovery decides what exists

**Built.** `GET /api/resources` returns the kinds the user may discover, with short names and scope. The page builds its command-bar names and aliases from it and does not hard-code a resource list (a few k9s aliases that Kubernetes does not advertise are added on top).

### Watches exist only while someone looks

**Built.** A watch is opened when a connected client subscribes to a (user, resource, namespace, selectors) key. Subscriptions are reference counted. When the last subscriber leaves, the watch stays open for 30 seconds in case the user comes back, then closes. There are no global informers and no shared cache of the whole cluster.

At most 64 watches per user and 512 per process are open, lingering ones included; a lingering watch is closed early to make room. A watch released before its first list completes is closed at once.

Watches are keyed by the impersonated identity. A watch opened for user A never feeds user B, because the two may be allowed to see different objects. If a watch fails with 410 Gone or a network error, the hub re-lists and sends a fresh `cols` and `rows` snapshot. Repeated failures, an immediate 410 loop included, wait with exponential backoff and jitter (1 s up to 30 s, longer if the API server sends Retry-After, at most 2 minutes); the delays start over once a watch has run for 30 seconds. Only the first 410 re-lists immediately.

### Events are coalesced

**Built.** Watch events are buffered for 200 ms. Each tick sends one batch of row diffs (`add`, `update`, `delete`, keyed by UID) instead of one frame per event. A busy cluster costs a bounded number of frames per second per viewer.

### Initial lists are paged

**Built.** The first list is fetched with `limit=500` and `continue`. Pages are streamed to the client as they arrive, so the table fills progressively and the server never needs the full result set at once.

### Resource usage

**Built.** Pods and nodes tables get k9s-style usage columns, and the header gets cluster CPU and memory percentages (`stats`), read from `metrics.k8s.io` with the user's own identity. No history is kept.

- Requests, limits and allocatable come from the objects themselves: pod and node lists and watches ask for `includeObject=Object` instead of `Metadata`, and each object is reduced to four integers (plus roles and taint count for nodes) while its page is decoded, then dropped. Those lists use smaller pages (100 pods, 50 nodes), because a page is buffered whole while it is decoded.
- Each row keeps its encoded JSON plus the byte range of its usage cells and those integers. A poll re-renders only that range, and only rows whose values changed go into the normal coalesced `diff`.
- A pods or nodes watch polls metrics every 15 s while it has subscribers, starting after its first list. It stops with the watch and pauses during the linger. On failure (metrics-server missing, 403, timeout) the cells become `n/a`, polling backs off to 60 s, and one line is logged per watch when the state changes. The metrics map of a poll is dropped once applied.
- PODS on the nodes table comes from one cluster-wide pod list per poll, as Table cells only (`includeObject=None`, terminated pods filtered out by field selector), counted by the Node column. Without cluster-wide `list pods` it is `n/a` and retried every 60 s.
- `stats` is one poll per identity, shared by all its subscribers (ten tabs, one poll), with the same linger as watches.

Measured with kwok, 5,000 pods, one viewer of all namespaces: about 28 MB RSS before and after this change (13.5 MB idle).

### Full objects on demand only

**Built for describe and YAML.** These fetch the complete object when asked, remove `managedFields`, mask Secret values, answer, and keep nothing. The containers view is built in the browser from the pod object and has no endpoint. **Planned:** edit.

### Logs and shells stream with backpressure

**Built.** See the next section.

### Runtime

`GOMEMLIMIT` is honored when set. Otherwise w9s sets a soft limit of 90% of the cgroup memory limit, if one is found. After each password hash the 64 MiB work area is freed and returned to the OS at once, and only one hash runs at a time, so a 128 MiB container is not exceeded.

## Logs and exec streaming

Logs and shells use the same WebSocket as the tables. Each has its own `id`, and each is a stream that the connection can end.

**Logs.** The server opens the pod log request and reads it line by line into a bounded batch. Lines longer than 16 KiB are cut and marked. A batch is sent at most every 100 ms and holds at most 1,000 lines or 64 KiB. While a batch waits to be sent, the reader stops, which stops reading from the API server. Nothing buffers a whole log. Options supported: follow, previous instance, tail lines, since seconds, timestamps. A normal end sends `end`; a stream that breaks sends an `err` frame with 502. The browser keeps the newest 5,000 lines in a ring buffer and draws only the visible window.

**Exec.** The server opens an exec session through the API server, always with a terminal. Terminal bytes travel in binary WebSocket frames: one length byte, the stream id, then the payload. Input goes the other way and is queued (64 chunks) with a short wait, so slow containers push back on the browser. Resize and close are JSON frames. A session counts against a limit of 2 per connection and ends after the idle timeout without input (15 minutes by default). Start and end go to the audit log. The page loads xterm.js only when a shell opens.

**Backpressure.** Each connection has a send queue capped at 512 frames and 4 MiB. Table frames never wait: a client that cannot keep up with them is disconnected ("client too slow"). Log and shell streams are different. When the queue is more than half full by count or above 1 MiB, they pause and stop reading from the API server until the queue drains.

## Frontend rules

- The DOM holds only the visible rows. Tables, describe, YAML and logs are virtualized lists.
- A row update patches that row. An event never re-renders the whole table.
- The URL mirrors the view: `/ns/<namespace>/<resource>[/<name>[/<view>]]`, with `?c=<container>` and `&prev=1` for logs and shell. Views can be bookmarked and the back button works. The stack behind `Esc` and the breadcrumbs travels in the browser history state, and is derived for a deep link.
- Key bindings live in one table (`web/src/keys.ts`). The header hints and the `?` overlay are generated from it. See [keybindings.md](keybindings.md).
- xterm.js is loaded only when a shell opens. Describe and YAML use a small hand-written highlighter, and logs use a hand-written list; no editor library is loaded. CodeMirror is not used today.
- No UI component library, no CSS framework, and nothing loaded from a CDN. The initial JavaScript bundle (before lazy chunks) has a budget of 150 KB gzipped, checked in CI by `make size`. It measures 35.8 KB.
- The login screens, QR code (generated in the browser), recovery code screen and step-up dialog are part of the same bundle.

## WebSocket behavior

One socket per tab, JSON text frames and binary frames for terminal data. Each client message carries an `id` and the server echoes it on every frame of that stream. The exact frames are in [api.md](api.md).

- The upgrade is rejected unless the `Origin` header exactly equals the external URL and a session is valid. See [security.md](security.md).
- The session is re-checked every 60 seconds; the socket is closed with status 1008 when it has ended.
- A ping goes out every 30 seconds. At most 8 subscriptions (logs count) and 2 shells per connection, 16 connections per user and 256 in total; `sub` messages are rate limited (burst 50, then 10 per second).
- If the connection drops, the client reconnects with a back-off and resubscribes. A log stream resumes from the time of the last line received. A shell does not resume; it ends with a message.

## Repository layout

```
cmd/w9s/                 main, serve, user subcommand, version
internal/
  app/                   assembles a mode: kube factory, stores, auth, audit, hub, server
  auth/                  login, sessions, TOTP, recovery codes, step-up, rate limits, user CLI
  audit/                 audit log writer with a closed vocabulary
  config/                flags, environment, validation
  kube/                  client factory and impersonation guard, discovery, Table list/watch,
                         objects, describe, logs and exec streams
  server/                HTTP router, middleware, security headers, static files
  store/                 user and key stores: JSON files (local) and Secrets (in-cluster)
  ws/                    WebSocket hub, protocol, watch reference counting, log and exec streams
web/                     SolidJS app (src/, index.html, vite.config.ts); embedded into the binary
hack/
  e2e/                   Playwright tests against kind, in dev, dev without exec, and local mode
  metrics-server.sh      install metrics-server on kind, or scale it down and up
docs/                    api.md, architecture.md, keybindings.md, local-mode.md, security.md, decisions/
deploy/                  planned: Helm chart, generated Kustomize base, overlays (empty today)
Makefile  Dockerfile  .github/workflows/  README.md  SECURITY.md  LICENSE
```

`hack/e2e` drives the real binary in Chromium. It needs a kind cluster and is not part of CI yet. See `hack/e2e/README.md`.

The Helm chart under `deploy/helm/w9s` will be the single source of truth. The Kustomize base will be generated from it and never edited by hand. **Planned.**

## Where state lives

| State | Where | Survives a restart |
|---|---|---|
| Accounts | File or Secret `w9s-users` | Yes |
| TOTP key, session key, CSRF key | File or Secret `w9s-keys` | Yes |
| Last accepted TOTP step, recovery codes, session epoch | In the account record | Yes |
| Rate limits, lockouts, logged-out and replaced session ids, per-session activity | Process memory | No |
| Watches, clients per identity | Process memory | No |

This split is why w9s runs as one replica. See [security.md](security.md).
