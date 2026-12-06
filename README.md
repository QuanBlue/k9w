<div align="center">

<img src="assets/social-preview.png" alt="k9w: k9s for the browser, a keyboard-first Kubernetes web UI" width="100%">

# k9w

**k9s for the web: the keyboard-first k9s workflow for Kubernetes, in a browser tab.**<br>
One static binary with a Go backend and an embedded SolidJS frontend, run on your machine or inside your cluster.<br>
Read-only by default, Kubernetes RBAC decides, no database, no CDN, no telemetry.

[![Stars](https://img.shields.io/github/stars/QuanBlue/k9w?color=f6cf8f)](https://github.com/QuanBlue/k9w/stargazers)
[![Forks](https://img.shields.io/github/forks/QuanBlue/k9w)](https://github.com/QuanBlue/k9w/network/members)
[![Last Commit](https://img.shields.io/github/last-commit/QuanBlue/k9w)](https://github.com/QuanBlue/k9w/commits)
[![CI, e2e and image](https://github.com/QuanBlue/k9w/actions/workflows/image.yml/badge.svg?branch=master)](https://github.com/QuanBlue/k9w/actions/workflows/image.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-0a64d8)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)
![SolidJS](https://img.shields.io/badge/SolidJS-1.9-2C4F7C?logo=solid&logoColor=white)
![Kubernetes](https://img.shields.io/badge/Kubernetes-1.29%2B-326CE5?logo=kubernetes&logoColor=white)
![Docker](https://img.shields.io/badge/image-distroless-2496ED?logo=docker&logoColor=white)

**[Website](https://k9w.dev/)** · [Demo & Screenshots](docs/demo) · [Docs](#documentation) · [Issues](https://github.com/QuanBlue/k9w/issues)

<p align="center">
  <img src="docs/demo/assets/demo.gif" alt="k9w demo: browsing a Kubernetes cluster from the keyboard" width="800">
</p>

</div>

> [!WARNING]
> **Early development.** The first tagged release is [v0.1.0](CHANGELOG.md); the `edge` image follows `master`. k9w can read Secrets and open shells, and it has had no independent security review. In-cluster mode has been tested on kind only. Read [Project status](#project-status) and [docs/security.md](docs/security.md) before you expose it to anyone.

## Why k9w

- **The k9s workflow, in a browser.** `j`/`k` to move, `/` to filter, `:` for commands, `Enter` to drill down, `shift-j` to the owner, `shift-x` for the XRay of a workload. New to the keys? Click the key hints, the toolbar and the column headers.
- **Small.** About 16 MB to pull (amd64), a 41 MB static binary, 111 KB of gzipped initial JavaScript. See [Footprint](#footprint).
- **Secure by default.** Read-only, shell off, Secret values masked, AI off, two-factor (TOTP or passkey) required. Every risky capability is opt-in and enforced by the server.
- **Kubernetes RBAC decides.** Each request impersonates one k9w user with the groups the cluster's access table gives your account. Only for a kubeconfig that cannot impersonate does k9w [enforce the roles itself](docs/security.md#shared-identity).
- **Self-contained.** One binary, no database, no CDN assets, no telemetry. It calls the Kubernetes API servers you configure and, only if you turn on the AI assistant, your model provider.

## Features

**Browse**

- Opens on a cluster overview (`:overview`): summary tiles and four cards with charts (what needs attention, the namespaces, the cluster and its nodes, warning events and changes of the last hour). A card opens its full table; it is read with your own rights, so you see only what they allow.
- Any resource, custom resources included, through API discovery and the Table API, with live watches and a virtualised table.
- Sort, filter (`/`: text or regular expression, a `!` prefix inverts), command bar (`:`) with completion, namespace favourites on `0`-`9`.
- Label selectors (`/-l app=web,tier!=db`, applied by the cluster) and fuzzy name match (`/-f`); filter and order are part of the address.
- Drill down (deployment, pods, containers, logs) with breadcrumbs and deep-linkable URLs; jump to a row's owner (`shift-j`) or open the XRay tree of a workload (`shift-x`).
- Logs of all pods of a Deployment, StatefulSet, DaemonSet, ReplicaSet, Job or Service (`l`): one view with a `pod/container` prefix that follows rollouts (up to 20 containers).
- Bookmarks: keep a list view under a name (`Shift-b`), open it again from `:bm`; stored in the browser only.
- Describe and YAML; logs with range presets, previous container, wrap, timestamps and autoscroll.
- CPU and memory columns and header charts (needs metrics-server).
- Cluster diagnostic in the header: one line that says whether the cluster is healthy (nodes, failing pods, API server, recent warnings), with a detail panel on `!`; read with your own permissions.
- Used space of PVCs and PVs (`USED`, `%USED`) from the kubelets, off by default (`--volume-stats`; needs only `nodes/stats`, never `nodes/proxy`).
- 43 themes, an in-app user guide (`:guide`, in English, showing only what your role and the server's features allow), and a `?` help generated from the key table.

**Operate**

- Interactive shell in a container (`--feature-exec`).
- Mark rows (`space`) to delete, kill, scale, restart, cordon or uncordon them together.
- Edit (as `kubectl edit`: removed lines are removed, a concurrent change is never overwritten), delete and kill (type the name), scale, rollout restart (`--read-only=false`).
- Nodes: cordon, uncordon and drain (Eviction API, PodDisruptionBudgets respected, live progress). Workloads: set image, rollout history and undo. CronJobs: trigger, suspend and resume. The history is a read; the rest need `--read-only=false`.
- Secret decode, and editing Secrets together with writes (`--feature-secret-reveal`).
- Helm releases (`:helm`) without the Helm SDK: list, history, notes and manifest; values need the reveal flag, rollback and uninstall need writes.
- `:can-i`: what you, or for super-admins another account, may do in a namespace.
- Port forwarding to a pod or Service over HTTP and WebSocket (`shift-f`, `:pf`; `--feature-port-forward`): a random link that ends with your session, with the pod's page in a sandbox; for databases and other protocols, a raw TCP forward through `k9w port-forward` ([details](docs/security.md#port-forwarding)).
- The YAML editor is vim (always on, starts in normal mode; `:w`, `:wq`, `:q`, `Ctrl-s`), and long lines wrap.
- Leaving the YAML editor or an admin form with unsaved changes asks: save (or apply), discard or cancel.

**Accounts and administration**

- Local users with a password and a second factor, TOTP or a passkey (WebAuthn: fingerprint, face, screen lock or security key; `:passkeys`), recovery codes, idle and absolute session timeouts, `:passwd`. Passkeys need HTTPS at a host name, or `localhost`.
- Built-in groups `k9w:viewer`, `k9w:editor` and `k9w:super-admin`, per-cluster access tables, and k9w cluster admins who manage the accounts of their own clusters.
- Admin console (`:admin`): Users, Clusters, Security, Server, AI, Backup, Statistics and Audit log (export and restore the whole state as one encrypted file). In a cluster, the audit log view holds recent events only, Security and Server are read-only, and creating groups works in [local mode](docs/local-mode.md) only.
- Several clusters: super-admins add remote clusters, users switch with `:ctx`, and each tab keeps its cluster in the URL. A kubeconfig that cannot impersonate works too, with a [shared identity](docs/security.md#shared-identity) and a role ceiling per namespace.
- In a cluster: statistics, assistant token budgets and conversations (encrypted), lockouts and port forwards are [kept in Secrets](docs/deploy.md#where-k9w-keeps-its-data), so they survive restarts and show one total; [several replicas](docs/deploy.md#replicas) without a database; and an [audit log](docs/deploy.md#audit-log) sent to a webhook or, with one replica, kept on a volume. In local mode the same state is files next to the users file ([local mode](docs/local-mode.md)).
- [Backup and restore](docs/deploy.md#backup-and-restore) of the whole state as one encrypted file (`k9w backup`, `k9w restore`, or the admin console), across clusters and local mode, with a safety backup before a restore; optional [scheduled backups to S3-compatible storage](docs/deploy.md#scheduled-backups-to-object-storage), encrypted to age public keys that never enter the cluster. Their settings are edited in the admin console in local mode and come from Helm values in a cluster.

**AI assistant** (off by default)

- Investigates a workload with your own permissions: objects, events, logs, usage and Helm history.
- Cannot write. A fix is a proposal card with the real change, which you confirm or reject.
- Anthropic, OpenAI and OpenAI-compatible endpoints (Ollama, vLLM, LM Studio, OpenRouter, LiteLLM, ...).
- Optional metrics history from a Prometheus (or Thanos, VictoriaMetrics, Mimir): CPU, memory, restarts, throttling, OOM kills, network, disk. The model fills fixed query templates and k9w checks your permissions first; it needs cAdvisor, kube-state-metrics and node-exporter. See [security.md](docs/security.md#metrics-from-a-prometheus).

## Screenshots

<table>
  <tr>
    <td colspan="2"><img src="site/img/overview.webp" alt="Cluster overview with summary cards and charts"><br><sub>Cluster overview</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="site/img/pods.webp" alt="Pod list with live status and resource usage"><br><sub>Pods</sub></td>
    <td width="50%"><img src="site/img/ai.webp" alt="AI assistant investigating a workload"><br><sub>AI assistant (captured with a scripted model server)</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="site/img/helm.webp" alt="Revision history of a Helm release"><br><sub>Helm release history</sub></td>
    <td width="50%"><img src="site/img/admin-users.webp" alt="Admin console, users and groups"><br><sub>Admin console: users and groups</sub></td>
  </tr>
</table>

**[More screenshots →](docs/demo)**

## Quick start

### 1. On your machine, from source (dev mode)

Dev mode uses your kubeconfig, has **no login** and listens on `127.0.0.1` only. Anyone who can reach the port acts as you.

Requirements: Go 1.27.4 or newer (an older 1.21+ toolchain downloads it on first build), Node 22 or newer, npm, and a working kubeconfig.

```sh
git clone https://github.com/QuanBlue/k9w
cd k9w
make build
./bin/k9w serve --dev-kubeconfig
```

Open `http://127.0.0.1:8080`. Another kubeconfig needs `=`: `--dev-kubeconfig=/path/to/config`. Add `--feature-exec` for the shell or `--read-only=false` for writes.

### 2. Container image, with login (local mode)

These commands use the `edge` image, built from `master`, which this README describes. The `0.1.0` release is older and its commands differ: follow the [README of that tag](https://github.com/QuanBlue/k9w/blob/v0.1.0/README.md).

Local mode adds accounts, two-factor and impersonation. It is meant for development and testing on your own machine. Open it in Chrome or Firefox: Safari and other WebKit browsers refuse the sign-in cookie over plain http. The commands below are for Linux (`--network host` also lets the container reach a kind cluster on `127.0.0.1`).

```sh
mkdir -p ~/.config/k9w

# Create the first account; this prints a one-time link to open once the server runs.
docker run --rm -it --user "$(id -u):$(id -g)" \
  -v "$HOME/.config/k9w:/data" \
  ghcr.io/quanblue/k9w:edge \
  user add admin --group k9w:super-admin --users-file /data/users.json --url http://localhost:8080

# Start the server, then open http://localhost:8080
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$HOME/.config/k9w:/data" \
  -v "$HOME/.kube/config:/kube/config:ro" \
  ghcr.io/quanblue/k9w:edge \
  serve --kubeconfig /kube/config --users-file /data/users.json \
  --external-url http://localhost:8080
```

`edge` moves with `master`; pin a digest to stay on one build. Images are signed: [how to verify](docs/security.md#verify-the-image).

- The kubeconfig identity must be allowed to impersonate users and groups, and your cluster needs [RBAC for the k9w groups](docs/local-mode.md#permissions-for-your-users). A cluster-admin kubeconfig can already impersonate.
- The kubeconfig must be self-contained inside the container: certificate files referenced by path are not mounted, and the image has no other programs, so an `exec` credential plugin cannot run.

### 3. In a cluster (Helm)

Needs Kubernetes 1.29 or later and TLS in front of k9w (Ingress or Gateway API). The chart in a checkout of `master` is ahead of the last release, so set `image.tag=edge`; for `0.1.0`, use the chart attached to [that release](https://github.com/QuanBlue/k9w/releases/tag/v0.1.0).

```sh
git clone https://github.com/QuanBlue/k9w
cd k9w
helm install k9w deploy/helm/k9w -n k9w --create-namespace \
  --set image.tag=edge \
  --set externalURL=https://k9w.example.com \
  --set ingress.enabled=true --set ingress.className=<class> \
  --set ingress.tls.secretName=k9w-tls

# prints a one-time link: open it to set your password and two-factor
kubectl -n k9w exec deploy/k9w -- k9w user add alice --group k9w:super-admin
```

Gateway API, Kustomize, sub paths, NetworkPolicy, RBAC and backups: [docs/deploy.md](docs/deploy.md).
`helm uninstall` also deletes the data k9w stored in the cluster; set `uninstall.keepData=true` to keep it
([uninstall](docs/deploy.md#uninstall)).
Back up the whole state into one encrypted file with `k9w backup`, and restore it, here or in
another cluster or local mode, with `k9w restore` ([runbook](docs/deploy.md#backup-and-restore)), or from
the admin console's Backup section (`:backup`).
Or let k9w upload one every night to S3-compatible storage, encrypted to age keys that never
enter the cluster ([scheduled backups](docs/deploy.md#scheduled-backups-to-object-storage)); the Backup
section shows them, runs one now and restores from the bucket.

### Download the k9w program

[Releases](https://github.com/QuanBlue/k9w/releases) after 0.1.0 attach the `k9w` program for Linux, macOS and Windows, amd64 and arm64: `k9w_<version>_<os>_<arch>.tar.gz` (`.zip` for Windows), with `SHA256SUMS`. You need it on your own computer for [`k9w port-forward`](docs/keybindings.md#port-forwarding); it is the same program as in the image, so it can also run `k9w serve`.

```sh
version=<version>   # without the v: the version of your server
file="k9w_${version}_linux_amd64.tar.gz"   # darwin_arm64, darwin_amd64, linux_arm64
base="https://github.com/QuanBlue/k9w/releases/download/v$version"
curl -fLO "$base/$file" -O "$base/SHA256SUMS" -O "$base/SHA256SUMS.sigstore.json"

# Who made the checksums (cosign 3.x), then that the file matches them.
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity "https://github.com/QuanBlue/k9w/.github/workflows/release.yml@refs/tags/v$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com &&
  grep " $file\$" SHA256SUMS | sha256sum -c - &&   # macOS: shasum -a 256 -c -
  tar -xzf "$file" k9w &&
  sudo install -m 0755 k9w /usr/local/bin/k9w
```

On Windows (PowerShell), download `k9w_<version>_windows_amd64.zip` (or `arm64`) and the two `SHA256SUMS` files, verify the signature with the same `cosign verify-blob` command, compare `(Get-FileHash .\<file>.zip).Hash` with the file's line in `SHA256SUMS`, and unzip. The programs have no Apple or Microsoft code signature, so macOS and Windows may warn about a file downloaded by a browser: verify it as above before allowing it.

Then, for a forward of type `TCP` made in the web UI (`shift-f` on a pod or Service; the server needs `--feature-port-forward`):

```sh
k9w port-forward --local-port 5432   # paste the forward's link at the prompt
```

## Security defaults

| Capability | Default | Change with |
|---|---|---|
| Write actions | **Off** (read-only) | `--read-only=false` |
| Shell | **Off** | `--feature-exec` |
| Secret values | **Masked** on the server | `--feature-secret-reveal` |
| Port forwarding | **Off** | `--feature-port-forward` |
| AI assistant | **Off** | `--feature-ai` |
| Two-factor (TOTP or passkey) | **Required** (not used in dev mode) | Not changeable |
| Protected namespaces | k9w's own namespace in a cluster, none otherwise | `--protected-namespaces` |

With login on, a write, a shell, a Secret reveal or a new port forward also needs a TOTP code or a passkey from the last 15 minutes, and Kubernetes RBAC still has the last word. Audit lines go to standard output (in local mode also to `audit.jsonl`; in a cluster a volume and a webhook are optional).

**A port forward link is a credential:** whoever has it can use that pod port until the forward ends. Serve forwarded pages on a host name of their own with `--port-forward-origin`.

**The AI assistant sends cluster data you can read (YAML, events, logs, metrics, Helm releases) to the model provider you configure.** A filter removes common credential patterns first, but it is best effort. Cost limits are off by default.

The threat model and every control: [docs/security.md](docs/security.md). To report a vulnerability: [SECURITY.md](SECURITY.md).

## Configuration

Commands:

| Command | What it does |
|---|---|
| `k9w serve` | Run the web server |
| `k9w user` | Manage accounts: `add`, `link`, `list`, `passwd`, `disable`, `enable`, `reset-2fa`, `unlock`, `delete` |
| `k9w cluster` | Manage clusters from the command line: `list`, `add`, `delete`, `test`, `access`, `look`, `rbac` |
| `k9w settings show\|reset` | Print or remove the settings saved in the admin console (local mode) |
| `k9w ai check` | Send one small request to each configured model |
| `k9w backup`, `k9w restore` | Write an encrypted backup of the whole state, or replace the state with one ([deploy.md](docs/deploy.md#backup-and-restore)). `k9w backup keygen` makes an age key, `k9w backup list` lists a bucket |
| `k9w port-forward` | On your own computer: the local end of a TCP port forward made in the web UI |
| `k9w version` | Print version information |

The mode follows from the flags: `--dev-kubeconfig` is dev mode, `--kubeconfig` with `--users-file` is local mode, and neither inside a pod is in-cluster mode. Main `serve` flags (`k9w serve -h` lists all of them):

| Flag | Default | Purpose |
|---|---|---|
| `--listen` | `127.0.0.1:8080` | Address to listen on (dev mode: `127.0.0.1` only) |
| `--external-url` | none | URL browsers use, may include a sub path; required outside dev mode; `https` unless loopback |
| `--context` | current | Kubeconfig context (dev and local mode) |
| `--groups` | the three built-in groups | Allowlist of groups k9w may impersonate |
| `--session-idle-timeout` | `30m` | End idle sessions (never above the absolute timeout) |
| `--session-absolute-timeout` | `12h` | End sessions this long after login |
| `--exec-idle-timeout` | `15m` | Close a shell with no input |
| `--exec-max-lifetime` | `4h` | Close a shell that has been open this long |
| `--max-shells-per-user` | `8` | Shells one user may have open at once, on each replica |
| `--stream-recheck-interval` | `60s` | How often open shells, log follows and watches are checked against RBAC again |
| `--port-forward-origin` | none | Separate origin for the pages of port forwards, routed to the same server (`https`, no path; recommended with `--feature-port-forward`) |
| `--replicas` | `1` | In a cluster: how many replicas run; above 1 they learn of each other's sign-outs and settings and divide the per-minute limits. The chart sets it from `replicaCount` |
| `--audit-file` | none | In a cluster with one replica: also write the audit log to this file on a volume |
| `--audit-webhook-url` | none | Also post audit events to this `https` URL; `--audit-webhook-token-file`, `--audit-webhook-ca-file` |
| `--backup-s3-bucket` | none | Turn on scheduled backups to S3-compatible storage; with `--backup-s3-endpoint`, `--backup-recipients` (age public keys), `--backup-s3-credentials-dir` or `--backup-s3-role-arn`, `--backup-schedule` (default `0 2 * * *` UTC), `--backup-keep` (14), `--backup-catchup` (6h). The chart sets them from `backup.objectStorage` |
| `--trusted-proxies` | none | CIDRs whose `X-Forwarded-For` is trusted |
| `--ai-config` | none | Assistant configuration file; optional with accounts, required in dev mode with `--feature-ai` |
| `--volume-stats` | off | Show `USED` and `%USED` of volumes, read from the kubelets with a token that can only read node statistics ([docs](docs/security.md#volume-statistics)); `--volume-stats-token-file`, `--volume-stats-ca-file`, `--volume-stats-insecure-skip-tls-verify`, `--volume-stats-port` and `--volume-stats-interval` tune it |
| `--log-level` | `info` | `debug`, `info`, `warn`, `error` |

Most flags also have a `K9W_*` environment variable (for example `K9W_FEATURE_EXEC`); flags win. In a cluster, set the matching [chart values](docs/deploy.md#values). Assistant setup: [in a cluster](docs/deploy.md#ai-assistant), [on your machine](docs/local-mode.md#enable-the-ai-assistant).

## Keys

| Key | Action |
|---|---|
| `j` `k`, `↓` `↑` | Move down / up |
| `Enter` / `Esc` | Drill down / go back |
| `/` | Filter or search |
| `:` | Command bar: `:pods`, `:deploy`, `:ns`, `:ctx`, `:helm` |
| `d` `y` | Describe / YAML |
| `l` `s` | Logs / shell (on pods); `l` on a workload or service: logs of all its pods |
| `Shift-b` | Bookmark the list; `:bm` shows the bookmarks |
| `shift-f` | Port forward a pod or Service, when it is on (`:pf` lists them) |
| `a` | Assistant, when it is on |
| `?` | Help for the current view |

Full reference: [docs/keybindings.md](docs/keybindings.md).

## Project status

- **First release: v0.1.0** ([changelog](CHANGELOG.md)). `ghcr.io/quanblue/k9w` is published for linux/amd64 and linux/arm64: version tags for releases, `edge` from `master`. Images are signed with cosign ([verify](docs/security.md#verify-the-image)).
- **In-cluster mode** has been tested on kind behind Envoy Gateway. It has not run on a production or managed cluster. In the admin console the Audit log shows only the latest 5000 events since the pod started unless a volume is set (the full log is the pod's stdout), Security and Server are read-only (change them with Helm values), and creating groups is for local mode.
- **One replica by default.** [Several replicas](docs/deploy.md#replicas) are new: tested by unit tests, a two-server test and an integration test on kind, not under load or with node failures. The admin sees one set of totals and any replica continues an assistant conversation; the per-address sign-in limit and the assistant's requests per minute are approximate ([limits](docs/security.md#replicas)).
- **Much of this README is on `master` and `edge` only**, not in a release yet, among it the cluster overview, the current roles, central state, stored conversations and backups ([changelog](CHANGELOG.md)). State and backups have unit, end-to-end and integration tests (a fake S3 server, and MinIO), and have not run on a production cluster or against AWS, R2 or GCS ([what is not verified](docs/security.md#not-implemented-or-not-verified-yet)).
- **No independent security review** or penetration test.
- **The AI assistant** has been tested only against scripted model servers. No test calls a real provider.
- **Port forwarding in the browser** carries HTTP and WebSocket only. Applications that need cookies or local storage, or that load files from absolute paths such as `/static/app.js`, do not work there; use a TCP forward (`k9w port-forward`) or `kubectl port-forward` for them.
- **Not implemented:** OIDC, passwordless sign-in.

### Footprint

| Measure | Value |
|---|---|
| Initial JavaScript, gzipped (2026-12-06) | 110.8 KB (budget 150 KB) |
| Static binary with the UI (2026-12-06, linux/amd64) | 41 MB |
| Image download, compressed (`edge` image published on 2026-12-06) | about 16 MB (amd64), 15 MB (arm64) |
| Memory, dev mode on a 1-node kind cluster, 39 pods, with metrics-server (2026-12-06) | about 34 MB idle, 41 MB with one viewer on the Overview page (the default), 38 MB on the list of pods |

A password login uses argon2id with 64 MiB, so memory rises for a moment during each login.

Large clusters, measured on a fake cluster of 200 nodes and 20,000 pods ([docs/benchmark.md](docs/benchmark.md)):

- One viewer of all pods: 83 MiB peak, 6% of a core, the first rows at once and the full table in 7 s; a new pod shows within 0.2 s (p95).
- 50 viewers signed in as 5 users: 276 MiB peak and 19% of a core. Memory grows with each user who opens all pods, so [raise the chart's memory limit](docs/deploy.md#memory) for a cluster of this size.

## Development

```sh
make dev     # Go server (dev mode, shell on) on 127.0.0.1:8080 + Vite on localhost:5173 with hot reload
make build   # bin/k9w with the frontend embedded
make test    # Go tests (race) and frontend tests
make lint    # gofmt, go vet, staticcheck, tsc --noEmit
make size    # fail if the initial JS bundle exceeds 150 KB gzipped (after a build)
make vuln    # govulncheck and npm audit
make e2e     # browser tests against a kind cluster (see hack/e2e/README.md)
make bench   # large-cluster benchmark on a kwok cluster (see docs/benchmark.md)
make image   # build the container image and run the size check
make help    # all targets
```

To work on the frontend without a cluster, run `npm run mock` in `web/` (a mock backend on port 18080) and, in a second terminal, `K9W_BACKEND=http://127.0.0.1:18080 npm run dev`. Options: the header of [web/mock/server.mjs](web/mock/server.mjs).

### CI/CD

| Workflow | Trigger | What it does |
|---|---|---|
| [ci.yml](.github/workflows/ci.yml) | pull request, manual, called by `image.yml` | Go lint and race tests; frontend typecheck, tests, build and bundle-size gate; govulncheck and npm audit; Helm lint and the Kustomize drift check. |
| [e2e.yml](.github/workflows/e2e.yml) | nightly, manual, called by `image.yml` | The [browser e2e](hack/e2e/README.md) on a kind cluster, one job per server mode. A failed job uploads the traces and server logs. |
| [image.yml](.github/workflows/image.yml) | push to `main`/`master`, `v*.*.*` tags, pull requests touching the build, manual | Builds the image, checks its size and smoke-tests `k9w version`. Except on pull requests it also runs `ci.yml` and `e2e.yml`, and only when both pass pushes a multi-arch image to `ghcr.io/quanblue/k9w`, signs it and attests its SBOMs and provenance with cosign (keyless). On a version tag it then calls `release.yml`. |
| [release.yml](.github/workflows/release.yml) | called by `image.yml` on `v*.*.*` tags | Creates the GitHub release with the version's section of [CHANGELOG.md](CHANGELOG.md), the packaged Helm chart and its cosign signature, and the [`k9w` program](#download-the-k9w-program) for six platforms with SBOMs, signed `SHA256SUMS` and build provenance. `make dist` builds the archives locally into `dist/`. |
| [vuln.yml](.github/workflows/vuln.yml) | weekly, manual | govulncheck and npm audit of the default branch. |
| [pages.yml](.github/workflows/pages.yml) | push touching `site/` or the demo assets, manual | Publishes the landing page in [`site/`](site) to GitHub Pages. |

To release: set `version` and `appVersion` in `deploy/helm/k9w/Chart.yaml`, run `make kustomize`, date the version's section in `CHANGELOG.md`, merge to `master`, then push the tag (`git tag v0.1.0 && git push origin v0.1.0`).

The tag run publishes nothing unless the chart and CHANGELOG match the tag and CI and every e2e mode pass on the tagged commit; no manual approval is asked. After a flaky failure use "Re-run failed jobs" on the same run. A real failure, including a newly published vulnerability that `make vuln` reports, needs a fix and a new tag. `edge` moves only when the commit is still the tip of the branch, so it stays on the older image while a newer commit is being checked or has failed. Who may push a tag is a repository setting: protect `v*` with a tag ruleset (Settings → Rules).

## Tech Stack

| Layer | Technology |
|---|---|
| Backend | Go 1.27, client-go, Kubernetes Table API |
| Frontend | SolidJS 1.9, Vite, TypeScript, a custom virtualised table; CodeMirror and xterm.js loaded on demand |
| Transport | HTTP API and one WebSocket per tab for watches, logs, shells and the assistant |
| Packaging | One static binary with the frontend embedded via `go:embed`; distroless, non-root image; Helm chart and Kustomize |
| CI/CD | GitHub Actions, Docker Buildx, GHCR, GitHub Pages |

## Documentation

| Document | Contents |
|---|---|
| [docs/demo](docs/demo) | Walkthrough with screenshots |
| [docs/deploy.md](docs/deploy.md) | Helm and Kustomize install, values, the AI assistant in a cluster |
| [docs/local-mode.md](docs/local-mode.md) | Accounts on your machine, RBAC, admin settings, clusters |
| [docs/security.md](docs/security.md) | Threat model, controls, limits |
| [docs/keybindings.md](docs/keybindings.md) | Key and command reference |
| [docs/architecture.md](docs/architecture.md) | How k9w is built and why it stays small |
| [docs/benchmark.md](docs/benchmark.md) | Measurements with up to 20,000 pods and 50 viewers |
| [docs/api.md](docs/api.md) | HTTP and WebSocket contract |
| [docs/decisions/](docs/decisions/README.md) | Architecture decision records |
| [docs/ideas.md](docs/ideas.md) | Parking lot for out-of-scope ideas |
| [SECURITY.md](SECURITY.md) | How to report a vulnerability |

## License

Apache-2.0. See [LICENSE](LICENSE).

If k9w saves you a terminal tab, a ⭐ on GitHub helps a lot!

k9w is an independent project. It is inspired by the k9s workflow but is not affiliated with or endorsed by the k9s project.

## Star History

<a href="https://www.star-history.com/?repos=QuanBlue%2Fk9w&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=QuanBlue/k9w&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=QuanBlue/k9w&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=QuanBlue/k9w&type=date&legend=top-left" />
 </picture>
</a>

---

<div align="center">

GitHub [@QuanBlue](https://github.com/QuanBlue) · Email [quannguyenthanh558@gmail.com](mailto:quannguyenthanh558@gmail.com)

</div>
