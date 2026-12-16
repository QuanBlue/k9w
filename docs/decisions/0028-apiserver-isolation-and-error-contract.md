# 0028. API server fault isolation and timeout/unavailability error contract

Status: accepted (2026-12-16).

## Context

When a Kubernetes API server (or k9w's own state Secret reads) stalls or becomes unreachable, k9w
must never freeze as a whole. Only the affected resource requests or subscriptions may slow down or
report an error; everything else — navigation, `/api/me`, session checks, settings, static assets,
the assistant, and unrelated WebSocket subscriptions or pings — must keep answering quickly.

ADR 0016 (`internal/app/restorewatch.go`) already ensures that failed state-Secret reads only fence
writes and return HTTP `503 state_unreadable` after `--state-unreadable-after`. To complete fault
isolation across the backend and give the web UI a consistent, machine-readable signal, we define
the locking, timeout, hot-path, WebSocket isolation, and wire error contract below.

## Decision

1. **No locks held across network or store I/O.** Shared caches (`kube.Client.Resources`,
   `kube.Factory.ServerVersion`, `server.Server.ready`, `clusters.Registry.recheck`,
   `rightsizing.Engine.fromProm`, `volstats.RequestedToken.Token`, `auth.Service.cachedUser`,
   `metricsrc.Sources.entries`, `stats.Collector.refresh`, `ai.ledger.refresh`) deduplicate
   concurrent misses with singleflight rather than holding a mutex over I/O, and respect caller
   context cancellation.
2. **Bounded deadlines on every API server call.** Non-streaming calls in `internal/kube` default
   to `kube.DefaultReadTimeout` (`20s`) when the caller context carries no deadline; streaming opens
   (`WatchTable`, `WatchObjects`, `WatchHelm`, `Logs`, debug pod watch) bound only the
   response-header handshake without cancelling the open stream body. HTTP API handlers default to
   `server.DefaultAPITimeout` (`20s`, configurable via `server.Options.APITimeout`), and cancelling
   the HTTP request cancels the in-flight API server request.
3. **Hot paths stay off the API server.** `/api/me` reads the Kubernetes server version and
   per-cluster feature flags (`metricsrc.Sources`) from in-memory caches (stale-while-revalidate
   with a brief cold-start wait), and `auth.Service.Middleware` skips authentication on static
   assets, SPA routes, and health probes (`!mayCarryCookie`).
4. **No WebSocket head-of-line blocking.** `ws.Hub.Subscribe` reads discovery scope exclusively
   from the in-memory cache (`CachedScoper.ScopeCached`) instead of blocking the connection read
   loop on `/api` or `/apis`. Each watch runs in its own goroutine with bounded per-connection send
   queues and independent pings, so a hanging subscription never delays other subscriptions or
   control frames on the same socket or other sockets.

## Error contract (shared by backend and web)

### REST (`/api/*`)

Uses the standard error envelope `{"error":{"code":"...","message":"..."}}`:

| Condition | HTTP status | `error.code` |
|---|---|---|
| API server call timed out (`context.DeadlineExceeded`, `net.Error` timeout, or upstream 504) | `504` | `"apiserver_timeout"` |
| API server unreachable (connection refused, dial/TLS/EOF/transport failure) | `503` | `"apiserver_unavailable"` |
| Kubernetes `Status` error from a reachable API server (403, 404, 409, 422, 503, etc.) | Upstream status | `snake(status.reason)` (unchanged) |
| State Secret unreadable past `--state-unreadable-after` (ADR 0016) | `503` | `"state_unreadable"` (unchanged) |

### WebSocket (`/ws`)

Table subscriptions emit the existing non-terminal per-subscription `stale` frame with the same
numeric status `code` and machine-readable `reason`:

```json
{"id":"<subId>","t":"stale","code":504,"reason":"apiserver_timeout","message":"the Kubernetes API server did not answer in time"}
```

```json
{"id":"<subId>","t":"stale","code":503,"reason":"apiserver_unavailable","message":"cannot reach the Kubernetes API server"}
```

- On retryable API server timeouts or unreachability (including on the initial list), the watch
  keeps retrying in the background with capped exponential backoff and resumes sending `cols`,
  `rows`, and `diff` frames as soon as the API server recovers (a new `cols` frame clears the stale
  state).
- Non-retryable errors (such as `403 Forbidden` or `404 NotFound`) and one-shot streams (`logs`,
  `exec`, `debug`) emit the terminal `t: "err"` frame, using the same `code` (`504`/`503`) and
  `reason` (`"apiserver_timeout"`/`"apiserver_unavailable"`) when caused by an API server timeout
  or outage.
