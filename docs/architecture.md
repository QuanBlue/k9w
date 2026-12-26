# Architecture

This page explains how k9w is built and why. Parts that exist today are marked **Built**. Anything marked **Planned** is a design decision that is not implemented yet. The wire contract is in [api.md](api.md); the security design is in [security.md](security.md).

## Overview

```
Browser (SolidJS)
   |  HTTP(S): <base>/api/*   (JSON, cookie session, CSRF header)
   |  WS(S):   <base>/ws      (one multiplexed socket per tab)
   v
k9w (single Go binary, 1 or more replicas)
   |  dev mode:      kubeconfig identity, no login
   |  local/cluster: impersonates user=k9w:install:<name>, groups=[k9w:<role>...]
   v
kube-apiserver  -- Kubernetes RBAC decides
                   (the primary cluster, and any remote cluster an admin added)

k9w --HTTPS--> model provider   (only with --feature-ai; see "AI assistant")
```

k9w is one Go binary with the built frontend embedded through `go:embed`. It talks to Kubernetes API servers (the primary one and the remote clusters an admin added) and nothing else, except that with `--feature-ai` it also calls the model provider named in the assistant configuration. It keeps no cache of the cluster. Accounts and keys live in two files (local mode) or two Secrets (in-cluster mode). The assistant's web settings and encrypted API keys are in `ai.json` or the Secret `k9w-ai`, and the remote clusters in `clusters.json` or the Secret `k9w-clusters`. In a cluster, sign-in limits, session activity, statistics, the assistant's usage counters, port forwards and passkey challenges are in six more Secrets, and the assistant's conversations, encrypted, in sixteen more ([where state lives](#where-state-lives)). The whole state can be written to one encrypted backup file and restored from it, by hand or on a schedule to S3-compatible object storage ([Backup and restore](#backup-and-restore)).

**Built.** Routes live under the base path, the path of `--external-url` (`""` for `https://k9w.example.com`, `/a/k9w` for `https://admin.example.com/a/k9w`): `<base>/api/...`, `<base>/ws`, `<base>/assets/...`, `<base>/healthz`, `<base>/readyz`, and the single-page app under `<base>/` with deep links such as `<base>/ns/default/pods`. `GET <base>` redirects to `<base>/`, anything else outside the base path is `404`, and `/healthz` and `/readyz` are also answered at the root for probes. A wrapper in `internal/server` checks the prefix on a segment boundary, refuses non-canonical paths, and hands the rest of the stack root-relative paths. The frontend is built with relative asset URLs (Vite `base: "./"`); the server inserts `<base href="<base>/">` into `index.html`, and the app reads the base from it once (`web/src/base.ts`) for `fetch`, the WebSocket URL and the history router. One binary therefore serves any base path chosen at deploy time. The reverse proxy must forward the full path unchanged. `make dev` (Vite on 5173) serves at the root only. Details in [api.md](api.md) D.1 and [ADR 0004](decisions/0004-base-path.md).

For cluster objects Kubernetes RBAC decides: k9w only chooses, from the cluster's access table, which groups to impersonate, and adds refusals on top (feature flags, protected namespaces, the limits of a k9w cluster admin). The exception is a remote cluster whose credentials cannot impersonate, where nothing on the cluster tells users apart and k9w enforces the roles itself ([shared identity](security.md#shared-identity)).

**Built:** a cluster overview, browsing every resource kind the cluster serves (through API discovery, so custom resources too), describe, YAML with Secret masking, drill-down, XRay, logs, an interactive shell, port forwarding over HTTP and raw TCP, bulk actions, edit, delete, scale, restart, cordon and drain, rollout history and undo, set image, CronJob trigger and suspend, Secret reveal, Helm releases, login with local accounts and TOTP or passkeys, impersonation, an admin console, several clusters, an AI assistant, an audit log, and a Helm chart. **Not implemented:** OIDC, passwordless sign-in.

## Run modes

| | Dev | Local | In-cluster |
|---|---|---|---|
| Flags | `--dev-kubeconfig[=PATH]` | `--kubeconfig=PATH --users-file=PATH --external-url URL` | none; chosen when `KUBERNETES_SERVICE_HOST` is set; `--external-url` required |
| Status | Built | Built | Built; installed with the Helm chart and tested on kind behind Envoy Gateway; runs on a production cluster of the maintainer; not tried on a managed service |
| Login | None | Password, then TOTP or a passkey | Password, then TOTP or a passkey |
| Kubernetes identity | The kubeconfig user | Impersonated `k9w:install:<name>` through the kubeconfig identity | Impersonated `k9w:install:<name>` through the pod's ServiceAccount |
| User store | None | JSON file and a keys file, mode `0600` (plus `ai.json` and `clusters.json`) | Secrets `k9w-users` and `k9w-keys` in the pod's namespace (plus `k9w-ai` and `k9w-clusters`) |
| Admin console | None | All eight sections | Users, Clusters, AI, Backup, Statistics and Audit log (recent events only without a volume). Security and Server are read-only; creating groups needs local mode |
| Binding | `127.0.0.1` only | `--listen`, default `127.0.0.1:8080` | `--listen` |
| Intended use | Building and trying the UI | Development and testing of login and impersonation | A shared deployment (see the limits in [security.md](security.md#not-implemented-or-not-verified-yet)) |

The mode follows from the flags: `--dev-kubeconfig` and `--kubeconfig` exclude each other, and with neither, k9w must be inside a pod or it refuses to start. There is no configuration that serves cluster data without either dev mode or a login. Details of local mode are in [local-mode.md](local-mode.md).

The `internal/app` package assembles the pieces for the chosen mode: the Kubernetes client factory, the user store and keys, the auth service, the audit writer, the WebSocket hub and the HTTP server. It is the only package that knows both `internal/auth` and `internal/server`.

## Resource footprint

Measured for v0.16.3 on 19 December 2026. [Release sizes and methodology](https://github.com/QuanBlue/k9w/wiki/Performance).

| Measure | Value |
|---|---|
| Median idle RSS over nine KWOK scenarios | 59.9 MiB |
| Static binary with the UI (linux/amd64) | 75.3 MB (75,346,080 bytes) |
| Compressed container layers (versioned image) | 26.4 MB amd64, 24.1 MB arm64 |
| Initial JavaScript, gzipped | 146.9 KiB (budget 150 KiB) |

A password login uses argon2id with 64 MiB, so memory rises for a moment during each login. Measurements with up to 20,000 pods are in [benchmark.md](benchmark.md).

### Lists use the Table API

**Built.** List and watch requests ask for `application/json;as=Table;v=v1;g=meta.k8s.io,application/json` with `includeObject=Metadata`. The API server returns columns and cells already formatted, the same ones `kubectl get` prints. The backend forwards rows and never holds full objects. Custom resources get sensible columns for free, because the server decides them.

### Discovery decides what exists

**Built.** `GET /api/resources` returns the kinds the user may discover, with short names and scope. The page builds its command-bar names and aliases from it and does not hard-code a resource list (a few k9s aliases that Kubernetes does not advertise are added on top).

### Watches exist only while someone looks

**Built.** A watch is opened when a connected client subscribes to a (user, resource, namespace, selectors) key. Subscriptions are reference counted. When the last subscriber leaves, the watch stays open for 30 seconds in case the user comes back, then closes. There are no global informers and no shared cache of the whole cluster.

At most 64 watches per user and 512 per process are open, lingering ones included; a lingering watch is closed early to make room. A watch released before its first list completes is closed at once.

Watches are keyed by the impersonated identity. A watch opened for user A never feeds user B, because the two may be allowed to see different objects. If a watch fails with 410 Gone or a network error, the hub re-lists and sends a fresh `cols` and `rows` snapshot. Repeated failures, an immediate 410 loop included, wait with exponential backoff and jitter (1 s up to 30 s, longer if the API server sends Retry-After, at most 2 minutes); the delays start over once a watch has run for 30 seconds. Only the first 410 re-lists immediately.

### Events are coalesced

**Built.** Watch events are buffered for 200 ms. Each tick sends one batch of row diffs (`add`, `update`, `delete`, keyed by UID) instead of one frame per event. A busy cluster costs a bounded number of frames per second per viewer. A batch of more than 500 rows (or about 512 KiB) is split into several frames (see backpressure below).

### Initial lists are paged

**Built.** The first list is fetched with `limit=500` and `continue`. Pages are streamed to the client as they arrive, so the table fills progressively and the server never needs the full result set at once.

### Resource usage

**Built.** Pods and nodes tables get k9s-style usage columns, and the header gets cluster CPU and memory percentages (`stats`), read from `metrics.k8s.io` with the user's own identity. No history is kept.

- Requests, limits and allocatable come from the objects themselves: pod and node lists and watches ask for `includeObject=Object` instead of `Metadata`, and each object is reduced to four integers (plus roles and taint count for nodes) while its page is decoded, then dropped. Those lists use smaller pages (100 pods, 50 nodes), because a page is buffered whole while it is decoded.
- Each row keeps its encoded JSON plus the byte range of its usage cells and those integers. A poll re-renders only that range, and only rows whose values changed go into the normal coalesced `diff`.
- A pods or nodes watch polls metrics every 15 s while it has subscribers, starting after its first list. It stops with the watch and pauses during the linger. On failure (metrics-server missing, 403, timeout) the cells become `n/a`, polling backs off to 60 s, and one line is logged per watch when the state changes. The metrics map of a poll is dropped once applied.
- PODS on the nodes table comes from one cluster-wide pod list per poll, as Table cells only (`includeObject=None`, terminated pods filtered out by field selector), counted by the Node column. Without cluster-wide `list pods` it is `n/a` and retried every 60 s.
- `stats` is one poll per identity, shared by all its subscribers (ten tabs, one poll), with the same linger as watches.

### Full objects on demand only

**Built.** Describe, YAML and the editor fetch the complete object when asked; describe and YAML remove `managedFields`, mask Secret values, answer, and keep nothing. Edit sends the YAML back as an update with its `resourceVersion`, as `kubectl edit` does. The containers view is built in the browser from the pod object and has no endpoint.

### Logs and shells stream with backpressure

**Built.** See the next section.

### Runtime

`GOMEMLIMIT` is honored when set. Otherwise k9w sets a soft limit of 90% of the cgroup memory limit, if one is found. After each password hash the 64 MiB work area is freed and returned to the OS at once, and only one hash runs at a time in the server. The chart sets a 192 MiB limit, which leaves room for a `k9w user` command hashing in the same container (see [deploy.md](deploy.md#memory)).

## Logs and exec streaming

Logs and shells use the same WebSocket as the tables. Each has its own `id`, and each is a stream that the connection can end.

**Logs.** The server opens the pod log request and reads it line by line into a bounded batch. Lines longer than 16 KiB are cut and marked. A batch is sent at most every 100 ms and holds at most 1,000 lines or 64 KiB. While a batch waits to be sent, the reader stops, which stops reading from the API server. Nothing buffers a whole log. Options supported: follow, previous instance, tail lines, since seconds, timestamps. A normal end sends `end`; a stream that breaks sends an `err` frame with 502. The browser keeps the newest 5,000 lines in a ring buffer and draws only the visible window.

**Exec.** The server opens an exec session through the API server, always with a terminal. Terminal bytes travel in binary WebSocket frames: one length byte, the stream id, then the payload. Input goes the other way and is queued (64 chunks) with a short wait, so slow containers push back on the browser. Resize and close are JSON frames. A session counts against a limit of 2 per connection and ends after the idle timeout without input (15 minutes by default). Start and end go to the audit log. The page loads xterm.js only when a shell opens.

**Backpressure.** Each connection has a send queue capped at 512 frames and 4 MiB. Log and shell streams wait: when the queue is more than half full by count or above 1 MiB, they pause and stop reading from the API server until the queue drains. Two kinds of table data wait for the same marks, because they can be larger than the whole queue: the snapshot of an already cached table, and a change too large for one frame (a metrics poll updates nearly every row, about 5 MB for 20,000 pods). Both are sent frame by frame, with later changes held back behind them; a subscription that falls more than 16 MiB or 4096 frames behind ends with `client_too_slow`. Other table frames never wait: a client that cannot keep up with them is disconnected ("client too slow").

## Port forwarding

**Built.** Off unless the server runs with `--feature-port-forward`. The decision record is [ADR 0010](decisions/0010-port-forward.md), the contract [api.md](api.md) appendix I, the threats [security.md](security.md#port-forwarding).

`internal/server/portforward.go` runs the gates of a write and the Kubernetes checks as the user, and routes `<base>/_pf/` ahead of the session and CSRF checks. `internal/portforward` keeps the forwards (by the hash of their token; in a cluster as records in the Secret `k9w-portforwards`, from which any replica takes a forward over and opens its own stream), ends them, and proxies each request with `httputil.ReverseProxy`. `internal/kube/portforward.go` opens one port-forward stream per connection to the pod, over WebSocket with SPDY as the fallback; ordinary requests reuse idle connections. Bodies are streamed both ways, so memory does not grow with the size of a download. The web dialog and the `:pf` view are lazy chunks.

## AI assistant

**Built.** Off unless the server runs with `--feature-ai` (also an editable setting of the admin console). The configuration is the `--ai-config` file (YAML), optional with accounts, and/or what an admin saves in the admin console (section AI), which replaces the file completely. The decision record is [ADR 0008](decisions/0008-ai-assistant.md); the contract is [api.md](api.md) appendix F; the threats are in [security.md](security.md#ai-assistant).

### Packages

| Where | What |
|---|---|
| `internal/ai` | The assistant. `types.go` holds the contracts (`Provider`, `Reader`, messages, tools, proposals, cards), `wire.go` the JSON shared with the browser, `config.go` the configuration file, `doc.go` the same configuration as the admin console edits it (JSON, no keys), `state.go` the configuration in effect with the keys (file, web, personal) and the limit resolution, `store.go` the encrypted settings store, `admin.go` the live changes, `check.go` the connectivity check. Provider adapters: `anthropic.go` (Messages API) and `openai.go` (Chat Completions; also the `openai-compatible` type) and `models.go` (the model list of a provider), over `net/http` with the SSE reader in `sse.go`. `tools.go` has the tools, `redact.go` the secret filter, `prompt.go` the system prompt, `agent.go` the loop, `service.go` and `conv.go` the conversations, `convstore.go` and `convpersist.go` their sealed store, `limits.go` the limits, `proposal.go` the proposals |
| `internal/kube/readonly.go` | `Client.ReadOnly()`: the same identity with a transport that refuses everything but `GET` |
| `internal/ws/ai.go` | The `ai` WebSocket op |
| `internal/server/ai.go` | `/api/ai/*`, the `X-K9w-AI-Proposal` check in the write handlers, dropping conversations at logout. `aikeys.go` serves `/api/ai/keys` (personal keys) |
| `internal/store/seal.go` | AES-256-GCM sealing of the stored keys, with additional data |
| `internal/app` | Builds the service when `--feature-ai` is on: the read-only client per identity, the audit writer. `aiapi.go` builds the settings store and serves `/api/admin/ai/*` |
| `cmd/k9w/ai.go` | `k9w ai check` |
| `web/src/ai/` | The panel and the full-screen view; a separate lazy chunk. `admin/` is the admin console section, `keys/` the "My API keys" dialog, each lazy as well |

### The loop

One turn is one question (or answer, or decision) and everything the model does until it stops:

1. The browser sends `{"op":"ai","id":..,"ai":{...}}` on the existing socket. The server checks the group, the message, the model and its key (own key, else shared key, else none; a model with no usable key ends the turn with `no_key`), then the limits that apply to that key, and appends it to the conversation. The turn keeps the configuration it started with, even if an admin changes it meanwhile.
2. The service calls the provider with the fixed system prompt, the fixed tool list and the whole history. Text comes back as a stream and is forwarded, merged every 50 ms.
3. If the model asks for read tools, the service runs them (up to 4 at a time) with the user's read-only client, cuts and filters each result, appends all results in one message, and calls the model again. Browser events (`tool`) carry the name and target of each read, never its data.
4. The turn stops when the model answers (`answer`); calls `ask_user` (`question`, waiting for the person); calls `propose_action` and the server accepts it (`proposal`, waiting for a decision); the person stops it (`stopped`); the provider refuses (`refusal`); the tool-call cap or the size cap is reached (`limit`); or something fails (`error`). The last frame is always `done`.
5. The answer to a question, or the decision on a proposal, starts the next turn. A proposal that is confirmed is executed by the browser through the normal write endpoint with the header `X-K9w-AI-Proposal`; its result is read from what the write handler recorded and given to the model.

The assistant cannot write: see the code path in ADR 0008 (b). A turn runs in its own goroutine for the connection; dropping the socket or sending `close` cancels it and the provider request.

### Memory

Each replica holds conversations in memory as a cache: at most 10 per identity, 100 per process, 1 MiB each, a copy dropped after 30 minutes idle. The stored copy ([ADR 0014](decisions/0014-central-conversations.md)) is in one of 16 shards (`fnv32a(id) mod 16`: Secrets `k9w-conv-N`, files `conversations/conv-N.json` in local mode, none in dev mode): gzip, then AES-256-GCM under `conv-key` with the id, owner and cluster as additional data; at most 256 KiB (a bigger one is stored compacted), 10 per account, 7 days without use, 900 KiB per shard (least recently used evicted). A finished turn is saved after 2 seconds, or at once when it waits for an answer or a decision, as a compare-and-swap based on the write sequence the replica read; a replica reads the shard again before it uses a conversation it has not changed itself. Each turn sets a new revision that the browser sends back; an older one is refused with `conflict`. A proposal's card id falls in its conversation's shard, and its use is stored before the write runs. One running turn per identity. A tool result is at most 64 KiB (200 rows, 100 events, 1000 log lines). The history only grows, except that compaction replaces whole old turns by a model-written summary (what the person sees is never dropped); the copy sent to the provider also leaves out the content of old tool results (`internal/ai/memory.go`, `compact.go`; api.md F.8). A conversation that still reaches the cap ends with a note suggesting `/compact` or `/new`.

### Settings, keys and limits

The configuration in effect (`state` in `internal/ai`) is swapped as a whole, atomically, when an admin saves, resets or sets a key, so no restart is needed. It is built from the `--ai-config` file, the stored `config` document (which replaces the file, source `web`) and the keys: personal (`ukey.<user>.<provider>`), shared (`key.<provider>`) and the file's key for a provider with the same id. Keys are sealed with AES-256-GCM under `ai-key` of the keys blob, with additional data naming the provider (and user), and live in the store `ai.json` (local mode, created at the first save) or in the Secret `k9w-ai` (in-cluster, created by the Helm chart; the server never creates it). A store that is missing or unreadable does not stop the start: the assistant runs on the file configuration and writes answer `501 ai_unavailable`. Accounts deleted with the CLI have their keys removed at the next start.

Limits are resolved per turn: `ownKeyLimits` for a turn on a personal key; else `userLimits[user]`; else the most permissive of the user's `groupLimits`; else `limits` (`0` = unlimited). Usage counters are per username. A process adds what it counted to one document (Secret `k9w-ai-usage`, or `ai-usage.json` in local mode) every 10 seconds with a compare-and-swap, and checks a turn against that count plus its own unwritten one; in dev mode they are in memory (`internal/ai/ledger.go`).

Idle memory does not grow when nobody uses the assistant. The service starts with empty maps. A provider adapter is built the first time a model is used. Idle copies are swept when the service is next called. When conversations are stored, one goroutine deletes the expired ones every 10 minutes, and a changed conversation has a save timer. A log read is taken from the API server with a byte limit and cut to 64 KiB, so a big log is never held whole. The cost of the feature is the code in the binary (two HTTP adapters, no provider SDK, no new module) and the conversations that exist.

## Frontend rules

- The DOM holds only the visible rows. Tables, describe, YAML and logs are virtualized lists.
- A row update patches that row. An event never re-renders the whole table.
- The URL mirrors the view: `[/c/<cluster>]/ns/<namespace>/<resource>[/<name>[/<view>]]`, with `?c=<container>` and `&prev=1` for logs and shell, and `?filter=` and `&sort=` for lists. Views can be bookmarked and the back button works. The stack behind `Esc` and the breadcrumbs travels in the browser history state, and is derived for a deep link.
- Key bindings live in one table (`web/src/keys.ts`). The header hints and the `?` overlay are generated from it. See [keybindings.md](keybindings.md).
- xterm.js is loaded only when a shell opens, and CodeMirror only when the YAML editor opens. Describe and YAML views use a small hand-written highlighter, and logs use a hand-written list.
- No UI component library, no CSS framework, and nothing loaded from a CDN. The initial JavaScript bundle (before lazy chunks) has a budget of 150 KiB gzipped, checked in CI (`make size`). It measures 146.9 KiB. Everything a first table does not need is a chunk of its own, fetched with `import()` when it is first opened: the admin console, Pulses, the rules and Helm history views, rarely used dialogs, the guide, the assistant, the editor and the terminal. `web/src/components/Lazy.tsx` is the one way to do it for views and dialogs (keys keep working while a chunk loads, and a chunk that cannot be fetched says so), and `web/src/bundle.test.ts` fails when a static import brings one of them back.
- The login screens, QR code (generated in the browser), recovery code screen and step-up dialog are part of the same bundle.

## WebSocket behavior

One socket per tab, bound to one cluster, with JSON text frames and binary frames for terminal data. Each client message carries an `id` and the server echoes it on every frame of that stream. The exact frames are in [api.md](api.md).

- The upgrade is rejected unless the `Origin` header exactly equals the external URL and a session is valid. See [security.md](security.md).
- The session is re-checked every 60 seconds; the socket is closed with status 1008 when it has ended. A new subscription or log stream also checks it unless it passed a check in the last 5 seconds (1 second with several replicas); a new shell always does.
- A ping goes out every 30 seconds. At most 12 subscriptions (the Pulses dashboard uses nine with the header's stats), log streams counting too and allowed 20 past that for the logs of a workload's pods ([ADR 0011](decisions/0011-aggregated-logs.md)), and 2 shells per connection, 16 connections per user and 256 in total; `sub` messages are rate limited (burst 50, then 10 per second). One assistant turn at a time per connection; it counts against neither the subscription nor the shell limit.
- Log and shell output of a connection is queued by one stream at a time, so many log streams cannot fill the send queue together.
- If the connection drops, the client reconnects with a back-off and resubscribes. A log stream resumes from the time of the last line received. A shell does not resume; it ends with a message.

## Repository layout

```
cmd/k9w/                 main, serve and its restart supervisor, user, cluster, settings, ai check,
                         backup and restore (files, s3://, backup list and keygen), port-forward,
                         uninstall-cleanup, version
internal/
  ai/                    AI assistant: providers (Anthropic, OpenAI-compatible), tools, agent loop,
                         conversations (sealed shards), proposals, secret filter
  app/                   assembles a mode: kube factory, stores, auth, audit, hub, server, assistant
  auth/                  login, sessions, TOTP, passkeys, recovery codes, step-up, rate limits, user CLI
  backup/                the .k9wb format (passphrase and age recipients, STREAM chunks), export,
                         verification, preview, restore, the restore lock and the write fence
  audit/                 audit log writer with a closed vocabulary; its sinks: rotated files
                         and the webhook
  clusters/              remote clusters: validation, sealed store, connection test, health
  config/                flags, environment, validation
  diag/                  the quick cluster diagnostic of the header
  integrity/             HMAC over stored records
  overview/              the report of the cluster overview
  netguard/              address policy of outbound connections to remote clusters and model providers
  kube/                  client factory and impersonation guard, discovery, Table list/watch,
                         objects, writes, describe, logs, exec and port-forward streams, metrics, Helm releases,
                         the read-only client
  objbackup/             scheduled backups to object storage: cron in UTC, one runner per slot, retention
  objstore/              small S3 client (SigV4, STS web identity) used by objbackup and the bucket CLI
  portforward/           port forwards, their shared records, and the sandboxed HTTP proxy under /_pf/
  protect/               protected namespaces
  roles/                 the names of k9w's built-in groups
  server/                HTTP router, middleware, security headers, static files, /api/ai
  settings/              the settings saved in the admin console (local mode)
  stats/                 statistics of the admin console, hourly buckets
  uninstall/             deletes k9w's data at `helm uninstall`
  filelock/              locks of the files of local mode
  store/                 user, key and other stores: JSON files (local) and Secrets (in-cluster)
  volstats/              used space of persistent volumes, read from the kubelets
  ws/                    WebSocket hub, protocol, watch reference counting, log, exec and assistant streams
web/                     SolidJS app (src/, index.html, vite.config.ts); embedded into the binary
hack/
  e2e/                   Playwright tests against kind, in dev and local modes, writes and the
                         assistant included (with a scripted model server)
  kind-install-e2e.sh    install with Helm on kind behind Envoy Gateway
  helm-lint.sh           chart checks
  replicas-it.sh         integration test of the state replicas share, on a test cluster
  objbackup-it.sh        scheduled backups against MinIO on a temporary kind cluster
  metrics-server.sh      install metrics-server on kind, or scale it down and up
site/                    landing page (GitHub Pages)
docs/                    api.md, architecture.md, deploy.md, keybindings.md, local-mode.md, security.md,
                         demo/, decisions/, plans/
deploy/                  Helm chart
Makefile  Dockerfile  .github/workflows/  README.md  SECURITY.md  LICENSE
```

`hack/e2e` drives the real binary in Chromium. It needs a kind cluster; CI runs it nightly, on demand and before anything is published from the default branch or a version tag (`.github/workflows/e2e.yml`). See `hack/e2e/README.md`.

The Helm chart under `deploy/helm/k9w` is the only in-cluster install.

## Where state lives

| State | Where | Survives a restart |
|---|---|---|
| Accounts | File or Secret `k9w-users` | Yes |
| TOTP key, session key, CSRF key | File or Secret `k9w-keys` | Yes |
| Last accepted TOTP step, passkeys (sealed with the TOTP key), recovery codes, session epoch | In the account record | Yes |
| Settings changed in the admin console (local mode) | File `settings.json` | Yes |
| Remote clusters, credentials encrypted | File `clusters.json` or Secret `k9w-clusters`; encrypted with the TOTP key | Yes |
| Audit log | Standard output; in local mode, or with a volume in a cluster of one replica, also `audit.jsonl` (rotated above 10 MiB); optionally a webhook | The file: yes |
| Logged-out and replaced session ids | In the keys file or Secret `k9w-keys` | Yes |
| Rate limits, lockouts, per-session activity, passkey challenges | Process memory; in a cluster, Secrets `k9w-logins`, `k9w-activity` and `k9w-challenges` | In a cluster: yes |
| Statistics of the admin console | File `stats.json` or Secret `k9w-stats`; memory in dev mode without a data dir | Yes, in local mode and in a cluster |
| Statistics per user | File `user-stats.json` or Secret `k9w-user-stats` | Yes, in local mode and in a cluster |
| Event log: what was refused, and questions as far as `questionLog` allows | Files `events/events-N.json` or Secrets `k9w-events-0` … `k9w-events-7`, sealed with a key derived from `conv-key` | Yes, in local mode and in a cluster |
| Assistant token counters, cooldowns | File `ai-usage.json` or Secret `k9w-ai-usage`; memory in dev mode | Yes, in local mode and in a cluster |
| Port forwards | Process memory; in a cluster, records in Secret `k9w-portforwards` | In a cluster: yes |
| UI preferences of each account (theme, line wrap, panel sizes) | File `prefs.json` or Secret `k9w-prefs`, cached in each browser's localStorage; the browser only in dev mode | Yes, in local mode and in a cluster |
| Object change history | Secrets `k9w-history-0` … `k9w-history-7` or files `history/history-N.json`, compressed and sealed with a key derived from `conv-key`; memory in dev mode | Yes, except in dev mode |
| Security check reports, acceptances and scan leases | Secret `k9w-security` or file `security.json` in the data directory, sealed with a key derived from the shared conversation key | Yes, in a cluster and with a data directory |
| Right-sizing samples (hourly use per container) | Secret `k9w-rightsizing` or file `rightsizing.json` in the data directory; memory without one | Yes, in a cluster and with a data directory |
| Per-cluster alert switches, delivery mode, rules, channels (`cluster.<id>.channels`, schema v3), sealed Telegram and Mattermost-compatible bot tokens, linked groups/channels, poller offsets, open alerts | Secret `k9w-alerts` or file `alerts.json` (v1 auto-migrates with `alerts.json.v1.bak`; initializing channels upgrades to v3 and removes legacy keys) | Yes |
| Alertmanager tokens, pushed and pulled alerts, pull status, routing, notification log, silences, alert history | Secret `k9w-alertmanager` or file `alertmanager.json` | Yes, when the shared store is available |
| Watches, clients per identity | Process memory | No |
| Assistant conversations, proposals waiting | Secrets `k9w-conv-0` … `k9w-conv-15` or files `conversations/conv-N.json`, sealed with `conv-key`; memory in dev mode; a running turn in process memory | Yes, except a running turn |
| Assistant settings made on the web (providers, limits) and API keys, encrypted | File `ai.json` or Secret `k9w-ai`; the encryption key is `ai-key` in `k9w-keys` | Yes |
| Installation id (names a backup's origin) | In the keys file or Secret `k9w-keys` | Yes |
| Restore lock (a restore in progress) | In the keys file or Secret `k9w-keys`; expires after 10 minutes plus a 5 minute skew | Yes |
| Scheduled backup claim, last run and warning | Entry `backup-schedule` in Secret `k9w-activity`; file `backup-schedule.json` in local mode | Yes |
| One backup being exported or restored | Process memory (one slot per process; the console's upload and its single-use token) | No |

In a cluster the shared state is in Secrets of k9w's namespace, with one replica as with several ([ADR 0012](decisions/0012-replicas-and-audit-sink.md), [ADR 0015](decisions/0015-central-state.md)). The chart creates them all; k9w only gets and updates them, through `store.Backend` with the object's version as the precondition. `internal/auth` writes each attempt to `k9w-logins` before and after checking it and keeps passkey challenges in `k9w-challenges`. Counters (`internal/stats`, `internal/ai`) are kept in memory and added to their document as batches that are applied once. With several replicas, `internal/auth` also reads the revocation list again when its copy is 2 seconds old, and `internal/app` reads the cluster and assistant stores every 4 seconds. Replicas share state through the stores and do not talk to each other. The alerts subsystem has one global lease in the alerts store. The holder runs the alert engines for all clusters and polls their metrics sources for pulled alerts. Other replicas read the per-cluster pull snapshots and status from the Alertmanager store. Watches, WebSockets and a running assistant turn stay per replica. The guarantees are in [security.md](security.md#replicas).

## Backup and restore

**Built.** `internal/backup` writes the state of the sections above that cannot be rebuilt (keys, accounts, assistant settings and API keys, remote clusters, statistics, usage counters, conversations, the live settings of a cluster and, in local mode, `settings.json`) to one `.k9wb` file, encrypted with a passphrase (Argon2id, XChaCha20-Poly1305 in 1 MiB chunks) and optionally to age X25519 recipients. The file carries a manifest, the SHA-256 of every part, the installation id and reference Helm values. It reads the stores through `store.Backend`, so the same code runs on files and on Secrets ([ADR 0016](decisions/0016-backup-restore.md)).

A restore verifies the file, shows what changes, saves a safety backup and then replaces the state. It takes a lock in `k9w-keys`. Running pods poll that lock every 2 seconds, answer `503 restore_in_progress`, cut live streams and port forwards, refuse writes of the replaced state (the write fence), and reload their stores, or exit to be restarted if they cannot. The session epoch is bumped, so everyone signs in again. The `k9w backup` and `k9w restore` commands (local mode, in the pod, or from a kubeconfig) and the admin console's Backup section (`internal/app/backupapi.go`, one backup at a time per process, upload at most 64 MiB, kept in memory) call the same code.

Scheduled backups are off by default. `internal/objbackup` runs an in-process cron in UTC, claims each slot with a compare-and-swap in `k9w-activity` so that one replica runs it, encrypts to age recipients (the server cannot read its own backups) and uploads through `internal/objstore`. It keeps the newest `keep` backups of this installation. A failed upload is audited and shown to admins in the header diagnostic ([ADR 0017](decisions/0017-object-storage-backups.md), `internal/app/objbackupapi.go`). Operation is in [deploy.md](deploy.md#backup-and-restore) and [local-mode.md](local-mode.md#backup-and-restore); the threats are in [security.md](security.md).

## Security check

`internal/app` builds an own-account reader for each registered cluster. The primary cluster uses direct endpoint checks and the remotes use their API server service proxy. The scan produces findings and explicit coverage gaps. `internal/secscan` runs the nightly schedule and on-demand requests, acquires a per-cluster lease through the shared state backend, and writes a report only while it still owns the lease.

Each successful scan merges findings by their stable id. It keeps the original observation time and any unexpired acceptance. A gap preserves observations in its scope. Verified resolutions remain visible for seven days. The shared document stays below 900 KiB by dropping the least severe findings first and counting omissions. An older reader leaves a document written by a newer version alone.

HTTP and assistant lookups apply the selected cluster's rights and namespace protection before presenting findings. Normal alert routing receives new critical findings. Local installations store the report next to the users file, and dev mode keeps it in memory. Backups preserve the sealed report and remove leases when restoring it.
