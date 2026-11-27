# Architecture

This page explains how w9s is built and why. Parts that exist at milestone M0 are marked **M0**. Everything marked **Planned** is a design decision that is not implemented yet.

## Overview

```
Browser (SolidJS)
   |  HTTPS: /api/*   (JSON, cookie session, CSRF header)
   |  WSS:   /ws      (one multiplexed socket per tab)
   v
w9s (single Go binary, 1 replica)
   |  impersonates  user=w9s:<name>, groups=[w9s:<role>...]
   v
kube-apiserver  -- Kubernetes RBAC decides everything
```

w9s is one Go binary with the built frontend embedded through `go:embed`. It talks to the Kubernetes API server and nothing else. It has no database and no cache of the cluster.

**M0:** the binary, the embedded frontend, `/api/*`, `/ws`, and a dev mode that uses your kubeconfig identity. **Planned (M2):** cookie sessions, CSRF tokens, login, and impersonation. The wire contract is in [api.md](api.md).

Because the backend never decides what a user may do, there is no authorization layer in w9s. Kubernetes RBAC is the only one.

## Why it stays light

Each rule below exists to keep memory flat as the cluster grows. A target of idle RSS under 40 MB is set for the whole design. It is a target, not a measured result; measurements arrive with the M1 benchmark.

### Lists use the Table API

List and watch requests ask for `application/json;as=Table;v=v1;g=meta.k8s.io,application/json` with `includeObject=Metadata`. The API server returns columns and cells already formatted, the same ones `kubectl get` prints. The backend forwards rows and never holds full objects. Custom resources get sensible columns for free, because the server decides them (CRDs through discovery arrive in M1).

**M0:** used for the pod list.

### Watches exist only while someone looks

A watch is opened when a connected client subscribes to a (user, resource, namespace). Subscriptions are reference counted. When the last subscriber leaves, the watch stays open for 30 seconds in case the user comes back, then closes. There are no global informers and no shared cache of the whole cluster.

Watches are keyed by the impersonated identity. A watch opened for user A never feeds user B, because the two may be allowed to see different objects.

**M0:** reference counting and the linger are implemented for the single dev identity. **Planned (M2):** per-user keys, once users exist.

### Events are coalesced

Watch events are buffered for 150 to 250 ms. Each tick sends one batch of row diffs (`add`, `update`, `delete`, keyed by UID) instead of one frame per event. A busy cluster costs a bounded number of frames per second per viewer.

### Initial lists are paged

The first list is fetched with `limit=500` and `continue`. Pages are streamed to the client as they arrive, so the table fills progressively and the server never needs the full result set at once.

### Full objects on demand only

Describe, YAML and edit fetch the complete object when asked and do not retain it. **Planned (M1 and later).**

### Logs and shells stream with backpressure

Logs and exec sessions are piped from the API server to the WebSocket. If the browser reads slowly, the pipe slows down; nothing buffers a whole log. Per-connection buffers have a cap. **Planned (M1 for logs, M3 for exec).**

### Runtime

`GOMEMLIMIT` is derived from the container memory limit, and the hot path avoids per-event allocations by reusing buffers.

## Frontend rules

- The DOM holds only the visible rows. The goal is that 10,000 rows scroll smoothly.
- A row update patches that row. An event never re-renders the whole table.
- The URL mirrors the view: `/ns/<namespace>/<resource>[/<name>[/<view>]]`. Views can be bookmarked and the back button works. **M0** supports `/ns/<namespace>/<resource>`; the name and view segments come with later milestones.
- xterm.js (logs and shell) and CodeMirror (YAML) are loaded only when such a view opens. **Planned.**
- No UI component library, no CSS framework, and nothing loaded from a CDN. The initial JavaScript bundle (before lazy chunks) has a budget of 150 KB gzipped, checked in CI by `make size`.

## WebSocket behavior

One socket per tab, JSON text frames (terminal data will use binary frames). Each client message carries an `id` and the server echoes it on every frame of that stream. If a watch fails, for example with 410 Gone, the server re-lists and sends a fresh `cols` and `rows` snapshot, and the client replaces its table. The exact frames are in [api.md](api.md).

The `Origin` header must exactly match the configured external URL. See [security.md](security.md).

## Repository layout

Directories marked "planned" do not exist yet or are empty at M0.

```
cmd/w9s/                 main, flags, subcommands (serve now; user, version later)
internal/
  server/                HTTP router, middleware, static file serving
  ws/                    WebSocket hub, protocol, subscription refcounting
  kube/                  client construction, impersonation, Table list/watch, logs, exec
  auth/                  planned (M2): login, sessions, TOTP, rate limiting, lockout
  store/                 planned (M2): Secret-backed user store, file store for dev
  audit/                 planned (M2): structured audit log
  config/                config loading and validation
web/                     SolidJS app (src/, index.html, vite.config.ts)
deploy/                  planned (M2): Helm chart, generated Kustomize base, overlays
docs/                    api.md, architecture.md, keybindings.md, security.md, decisions/
hack/                    planned: kwok benchmark, kind e2e
Makefile  Dockerfile  .github/workflows/  README.md  SECURITY.md  LICENSE
```

The Helm chart under `deploy/helm/w9s` will be the single source of truth. The Kustomize base is generated from it and never edited by hand.
