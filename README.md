<div align="center">

<a href="https://www.youtube.com/watch?v=oOZ9MWAU1zQ"><img src="assets/video-thumb.jpg" alt="Watch the intro video: K9w: k9s in your browser, safe for your whole team" width="100%"></a>

# k9w

**k9s web UI: a self-hosted Kubernetes web UI with keyboard-first navigation in a browser tab.**<br>
A lightweight Kubernetes Dashboard, Lens, and Headlamp alternative packaged as a single static binary (Go backend + embedded SolidJS frontend) with multi-cluster RBAC, a built-in Helm release manager, an optional read-only AI assistant, and Kubernetes alerts to Telegram and Mattermost.<br>
Read-only by default, Kubernetes RBAC decides, no database, no CDN, no telemetry.

[![Stars](https://img.shields.io/github/stars/QuanBlue/k9w?color=f6cf8f)](https://github.com/QuanBlue/k9w/stargazers)
[![Forks](https://img.shields.io/github/forks/QuanBlue/k9w)](https://github.com/QuanBlue/k9w/network/members)
[![Last Commit](https://img.shields.io/github/last-commit/QuanBlue/k9w)](https://github.com/QuanBlue/k9w/commits)
[![CI, e2e and image](https://github.com/QuanBlue/k9w/actions/workflows/image.yml/badge.svg?branch=master)](https://github.com/QuanBlue/k9w/actions/workflows/image.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-0a64d8)](LICENSE)
[![Artifact Hub](https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/k9w)](https://artifacthub.io/packages/helm/k9w/k9w)
![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)
![SolidJS](https://img.shields.io/badge/SolidJS-1.9-2C4F7C?logo=solid&logoColor=white)
![Kubernetes](https://img.shields.io/badge/Kubernetes-1.28%2B-326CE5?logo=kubernetes&logoColor=white)
![Docker](https://img.shields.io/badge/image-distroless-2496ED?logo=docker&logoColor=white)

**[Website](https://k9w.dev/)** · **[Wiki](https://github.com/QuanBlue/k9w/wiki)** · **[▶ Intro video](https://www.youtube.com/watch?v=oOZ9MWAU1zQ)** · [Demo & Screenshots](docs/demo) · [Docs](#documentation) · [Issues](https://github.com/QuanBlue/k9w/issues)

<p align="center">
  <img src="docs/demo/assets/demo.gif" alt="k9w self-hosted Kubernetes web UI demo showing keyboard-first pod browsing and resource inspection" width="800">
</p>

</div>

> [!WARNING]
> k9w can read Secrets and open shells, and it has had **no independent security review**. Read [Project status](#project-status) and [docs/security.md](docs/security.md) before you expose it to anyone.

## Why k9w

- **The k9s web UI workflow, in a browser.** `j`/`k` to move, `/` to filter, `:` for commands, `Enter` to drill down, `shift-x` for the XRay of a workload. Not a k9s user? Everything is clickable too.
- **Self-hosted with multi-cluster RBAC.** No SSH to a jump host and no kubeconfig on your laptop: people sign in with a password and a second factor, and Kubernetes RBAC decides what each of them can do across clusters.
- **Secure by default.** Read-only, shell off, Secret values masked, AI off. Every risky capability is opt-in and enforced by the server.
- **Single static binary.** 75.3 MB on Linux/amd64, 26.4 MB of compressed image layers. No database, no CDN, no telemetry.

## Features

- **Browse:** a cluster overview of what needs attention, any resource (CRDs included) with live updates, filters and label selectors, logs of all pods of a workload, describe, YAML, XRay, metrics, bookmarks, 45 themes.
- **Operate & Helm release manager** (opt-in): shell (Ubuntu-style colored `user@host:path$` prompt kept in nested `bash`, `ls` colors/`ll`, ghost command suggestions accepted with `Tab` or `→` and dismissed with `Esc`), edit, delete, scale, restart, cordon and drain, set image, rollout undo, trigger CronJobs, port forwarding, Helm release history and rollback.
- **Multi-terminal** (`:term`). Run pod shells and debug sessions in tabs, split two panes and transfer files. [Terminal controls](https://github.com/QuanBlue/k9w/wiki/Keybindings#terminal-tabs-term).
- **Traffic map** (`:traffic`, opt-in). See which workloads call which, with rates, failures and latency, from OpenTelemetry or eBPF metrics your Prometheus or VictoriaMetrics already holds. [Guide](https://github.com/QuanBlue/k9w/wiki/Traffic-Map).
- **Security check** (`:security`, opt-in). Check your cluster from inside for exposed endpoints, image CVEs (KEV and EPSS), unsafe settings and wide RBAC rights, with honest coverage gaps and copyable fixes. Does not test from outside or see external proxy rules. [Guide](https://github.com/QuanBlue/k9w/wiki/Security-Check).
- **Multi-channel alerts.** Receive [Prometheus-compatible alerts](https://github.com/QuanBlue/k9w/wiki/Alertmanager) through Alertmanager API v2 and route them to up to 16 channels per cluster.
- **Debug containers — `kubectl debug` in the browser** (opt-in): attach **ephemeral containers** to debug distroless pods without a shell, create a debug copy of a crashing pod, or run `kubectl debug node` (admin / cluster-admin only) using an admin-managed image allowlist (`busybox`, `netshoot`, `alpine`) and kubectl security profiles. See [kubectl debug in the browser](https://k9w.dev/kubectl-debug-in-browser/) and the [Debug Containers wiki](https://github.com/QuanBlue/k9w/wiki/Debug-Containers).
- **Accounts & multi-cluster RBAC:** local users with TOTP or passkeys, per-cluster roles (viewer, editor, cluster admin), an admin console, an audit log, several clusters, encrypted backups.
- **Optional AI assistant** (opt-in): investigates with your own permissions, cannot write, and proposes fixes that you confirm or reject. Works with Anthropic, OpenAI, and OpenAI-compatible endpoints (Ollama, vLLM, ...).
- **Kubernetes chat alerts & ChatOps** (opt-in): sends per-cluster Kubernetes alerts across multiple Telegram and Mattermost-compatible channels (several of the same type allowed; one failing channel does not block others) and runs the read-only AI assistant in chat channels or TOTP-unlocked direct messages.

**Feature guides (k9w.dev):** [Live usage columns](https://k9w.dev/kubernetes-live-resource-usage/) · [Aliases &amp; completion](https://k9w.dev/kubernetes-command-bar-aliases/) · [Drill down &amp; back](https://k9w.dev/kubernetes-drill-down-navigation/) · [Server-side apply](https://k9w.dev/kubernetes-yaml-server-side-apply/) · [Helm releases](https://k9w.dev/helm-releases-web-ui/) · [Multi-cluster](https://k9w.dev/kubernetes-multi-cluster-web-ui/) · [AI assistant](https://k9w.dev/kubernetes-ai-assistant/) · [45 themes](https://k9w.dev/kubernetes-web-ui-themes/) · [Deep links](https://k9w.dev/kubernetes-deep-links-urls/) · [XRay](https://k9w.dev/kubernetes-xray-dependency-tree/) · [Bulk actions](https://k9w.dev/kubernetes-bulk-actions/) · [Regex filter](https://k9w.dev/kubernetes-regex-filter/) · [Debug containers](https://k9w.dev/kubectl-debug-in-browser/) · [Multi-terminal](https://k9w.dev/kubernetes-multi-terminal/) · [Alertmanager](https://k9w.dev/prometheus-alertmanager-web-ui/) · [Traffic map](https://k9w.dev/kubernetes-traffic-map/) · [Security check](https://k9w.dev/kubernetes-security-check/)

The full list: [complete k9w feature reference](docs/features.md).

### Chat alerts and assistant (Telegram, Mattermost)

k9w delivers per-cluster **Kubernetes alerts to Telegram and Mattermost** (and any Mattermost API v4–compatible chat platform) and runs a read-only **AI assistant for Kubernetes in chat** for lightweight **ChatOps**. Connections are outbound only (Telegram long polling and Mattermost WebSocket), configured live in **Admin > Clusters > Edit > Alerts** with an **Alerts** switch and a **Channels** list (`<Add channel>`, several channels of the same type allowed, per-channel on/off, test and remove, with **Delivery log** showing each channel), or declaratively in Helm (`alerts.telegram.clusters` and `alerts.mattermostCompatible.clusters`) for each cluster's primary channel. Every alert fans out to every enabled channel independently so one failing channel does not block others, and existing single-channel or `"both"` configurations migrate automatically. Channel questions stay strictly read-only without Secrets; paired users with TOTP can unlock a 30-minute private DM window to ask under their own Kubernetes RBAC, prepare change proposals confirmed in k9w, and open one-time Secret links (Secret values are never posted to Mattermost-compatible channels). See the [Telegram and Mattermost chat alerts setup guide](https://github.com/QuanBlue/k9w/wiki/Chat-Alerts-Setup) for step-by-step setup, verified Helm examples, rate limits, and troubleshooting.

## Screenshots

<table>
  <tr>
    <td colspan="2"><img src="site/img/overview.webp" alt="k9w Kubernetes web UI cluster overview with health summary cards, namespace usage, and warning charts"><br><sub>Cluster overview</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="site/img/pods.webp" alt="k9w Kubernetes pod list with live status, restart counts, and CPU and memory usage"><br><sub>Pods</sub></td>
    <td width="50%"><img src="site/img/ai.webp" alt="k9w read-only Kubernetes AI assistant investigating a crashing workload and proposing a YAML diff"><br><sub>AI assistant (captured with a scripted model server)</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="site/img/helm.webp" alt="k9w Helm release manager showing revision history and rollback controls"><br><sub>Helm release history</sub></td>
    <td width="50%"><img src="site/img/admin-users.webp" alt="k9w Admin console managing local users, two-factor authentication, and Kubernetes RBAC groups"><br><sub>Admin console: users and groups</sub></td>
  </tr>
</table>

**[More screenshots →](docs/demo)**

## Debug pods without a shell

Many production images (distroless, scratch, minimal Go or Rust binaries) ship without `/bin/sh`, so opening a regular shell (`s`) fails. With `--feature-exec` and `--feature-debug`, pressing `Shift-d` (`D`) on any pod or node brings `kubectl debug` into your Kubernetes web UI:

- **Ephemeral containers:** attach `busybox:1.36`, `nicolaka/netshoot:v0.13`, `alpine:3.21`, or an internal registry image directly to a running pod's process and network namespaces without restarting it.
- **Copy pod:** clone a `CrashLoopBackOff` pod with labels and probes stripped (so Services and ReplicaSets ignore the copy), override an image or replace a failing command with `sleep infinity`, and auto-delete the copy when you exit.
- **Node debug:** cluster-wide admins and cluster admins can run `kubectl debug node` with `/host` mounted (run `chroot /host` for the node's own tools; on a control-plane node `kubectl` needs `--kubeconfig /etc/kubernetes/admin.conf`) and automatic pod cleanup plus a TTL safety net.
- **Per-cluster control for multi-cluster setups:** turn debug containers and node debug on or off for each cluster in **Admin > Clusters > Edit > Debug** (switch-first layout, or Helm `debug.clusters`), pick the node debug namespace from a dropdown of the cluster's namespaces, and run a read-only **Test** that checks the namespace, Pod Security Admission and the editor's `pods/ephemeralcontainers` RBAC.

<table>
  <tr>
    <td width="50%"><img src="site/img/debug-dialog.webp" alt="k9w Kubernetes web UI kubectl debug dialog configuring an ephemeral busybox container for a distroless pod"><br><sub>Debug dialog (<code>Shift-d</code>): ephemeral container, copy pod, or node</sub></td>
    <td width="50%"><img src="site/img/debug-session.webp" alt="Running ephemeral debug container session inspecting processes, DNS, and localhost healthz inside a pod without a shell"><br><sub>Live ephemeral debug session inspecting target processes and DNS</sub></td>
  </tr>
</table>

Read the full guide: [kubectl debug in your browser](https://k9w.dev/kubectl-debug-in-browser/) · [Wiki: Debug Containers](https://github.com/QuanBlue/k9w/wiki/Debug-Containers).

## How k9w compares

| Tool | Form factor | Navigation | Auth & RBAC | Debug containers | Footprint & setup | Best fit |
|---|---|---|---|---|---|---|
| **k9w** | Self-hosted web UI (single static binary, local or in-cluster) | Keyboard-first (k9s keys) + mouse | Built-in accounts, 2FA (TOTP/passkey), K8s impersonation, multi-cluster RBAC | Built-in `kubectl debug`: ephemeral containers, copy pod, node (opt-in) | ~75.3 MB binary, ~60 MiB idle RAM, no database | Teams wanting the k9s workflow in a browser with multi-cluster RBAC |
| **k9s** | Terminal UI (TUI) on your machine | Keyboard-first | Local kubeconfig | Via plugins or local `kubectl debug` | Small local CLI binary | Individual engineers working in a terminal with direct cluster access |
| **Kubernetes Dashboard** | In-cluster web UI | Mouse-driven | Bearer token, kubeconfig, or external auth proxy | No (regular shell only) | Multi-component deployment | Existing installs only: the project is archived and no longer maintained |
| **Lens / OpenLens** | Desktop app (Electron) | Mouse-driven | Local kubeconfigs (Lens Desktop adds commercial account/licensing) | Via integrated terminal / extensions | Heavy desktop app | Individual desktop users wanting a feature-rich GUI and extensions |
| **Headlamp** | Web UI (in-cluster) or desktop app | Mouse-driven | ServiceAccount token, OIDC, or kubeconfig | No (regular shell only) | Go backend + React frontend | Teams wanting an extensible CNCF web UI with OIDC and plugins |

Detailed guides & comparisons: [kubectl debug in the browser](https://k9w.dev/kubectl-debug-in-browser/) · [k9s in the browser](https://k9w.dev/k9s-in-browser/) · [Kubernetes Dashboard alternative](https://k9w.dev/kubernetes-dashboard-alternative/) · [Lens alternative](https://k9w.dev/lens-alternative/) · [Headlamp alternative](https://k9w.dev/headlamp-alternative/) · [Wiki comparison](https://github.com/QuanBlue/k9w/wiki/Comparison).

## Quick start

### 1. Try it on your machine (no login)

Needs Go 1.27+, Node 22+ and a working kubeconfig. Dev mode has **no login** and listens on `127.0.0.1` only, so anyone who can reach the port acts as you.

```sh
git clone https://github.com/QuanBlue/k9w
cd k9w
make build
./bin/k9w serve --dev-kubeconfig
```

Open `http://127.0.0.1:8080`. Add `--feature-exec` for the shell or `--read-only=false` for writes.

### 2. Docker, with accounts and two-factor

For trying the sign-in flow on your own machine (Linux; use Chrome or Firefox).

```sh
mkdir -p ~/.config/k9w

# Create the first account: this prints a one-time link to open once the server runs.
docker run --rm -it --user "$(id -u):$(id -g)" -v "$HOME/.config/k9w:/data" \
  ghcr.io/quanblue/k9w:edge \
  user add admin --group k9w:super-admin --users-file /data/users.json --url http://localhost:8080

# Start the server, then open the link.
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$HOME/.config/k9w:/data" -v "$HOME/.kube/config:/kube/config:ro" \
  ghcr.io/quanblue/k9w:edge \
  serve --kubeconfig /kube/config --users-file /data/users.json --external-url http://localhost:8080
```

- Your kubeconfig must be allowed to impersonate users (a cluster-admin one is) and must not rely on certificate files or `exec` plugins outside the container.
- Port 8080 taken? Add `--listen 127.0.0.1:<port>` to `serve` and use the same port in `--url` and `--external-url`.
- Docker Desktop (macOS, Windows) has no `--network host`: publish the port with `-p 8080:8080`, add `--listen 0.0.0.0:8080`, and use a kubeconfig whose server is not `127.0.0.1`.

Details: [docs/local-mode.md](docs/local-mode.md).

### 3. In a cluster (Helm)

Needs Kubernetes 1.28+ and TLS in front of k9w (an Ingress or Gateway API).

```sh
git clone https://github.com/QuanBlue/k9w
cd k9w
helm install k9w deploy/helm/k9w -n k9w --create-namespace \
  --set image.tag=edge \
  --set ingress.enabled=true --set ingress.host=k9w.example.com \
  --set ingress.className=<class> --set ingress.tls.secretName=k9w-tls

# Prints a one-time link: open it to set your password and two-factor.
kubectl -n k9w exec deploy/k9w -- k9w user add alice --group k9w:super-admin
```

To share a domain, add a sub path: `--set ingress.path=/k9w` serves k9w at
`https://<host>/k9w`.

No Ingress yet? For a quick trial, leave out the `ingress` flags, set `externalURL=http://localhost:8080`, and run `kubectl -n k9w port-forward svc/k9w 8080:80`. k9w only answers for the host in `externalURL`.

Gateway API, values, backups and uninstalling: [docs/deploy.md](docs/deploy.md). Released charts are also on [Artifact Hub](https://artifacthub.io/packages/helm/k9w/k9w) (`oci://ghcr.io/quanblue/charts/k9w`).

### Download the k9w program

[Releases](https://github.com/QuanBlue/k9w/releases) after 0.1.0 attach the `k9w` program for Linux, macOS and Windows (amd64, arm64). You need it on your own computer only for [`k9w port-forward`](docs/keybindings.md#port-forwarding). Verify it before use: [docs/security.md](docs/security.md#verify-the-program).

## Security defaults

| Capability | Default | Change with |
|---|---|---|
| Write actions | **Off** (read-only) | `--read-only=false` |
| Shell | **Off** | `--feature-exec` |
| Debug containers (ephemeral & copy pod) | **Off** | `--feature-debug` (also needs `--feature-exec`) |
| Node debug | **Off** | Per cluster in Admin > Clusters > Edit > Debug, `--debug-clusters`, or `--debug-node-enabled` for the primary cluster (admin / cluster-admin only; also needs `--feature-debug` and `--feature-exec`) |
| Secret values | **Masked** on the server | `--feature-secret-reveal` |
| Port forwarding | **Off** | `--feature-port-forward` |
| AI assistant | **Off** | `--feature-ai` |
| Chat alerts (Telegram, Mattermost) | **Off** | `--alerts` (or Admin > Clusters) |
| Two-factor (TOTP or passkey) | **Required** (not used in dev mode) | Not changeable |

With login on, a write, a shell, a Secret reveal or a new port forward also asks for a fresh second factor, Kubernetes RBAC has the last word, and every action is audited. The AI assistant sends the cluster data you can read to the model provider you configure.

The threat model and every control: [docs/security.md](docs/security.md). To report a vulnerability: [SECURITY.md](SECURITY.md).

## Keys

| Key | Action |
|---|---|
| `j` `k`, `↓` `↑` | Move down / up |
| `Enter` / `Esc` | Drill down / go back |
| `/` | Filter or search |
| `:` | Command bar: `:pods`, `:deploy`, `:ns`, `:ctx`, `:helm` |
| `d` `y` | Describe / YAML |
| `l` `s` | Logs / shell (on pods); `l` on a workload or service: logs of all its pods |
| `Shift-d` | Debug containers: ephemeral container, copy pod, or node debug (`kubectl debug`, opt-in) |
| `Shift-b` | Bookmark the list; `:bm` shows the bookmarks |
| `shift-f` | Port forward a pod or Service, when it is on (`:pf` lists them) |
| `a` | Assistant, when it is on |
| `?` | Help for the current view |

Full reference: [docs/keybindings.md](docs/keybindings.md).

## Configuration

`k9w serve -h` lists every flag. Commands, the main flags and their environment variables: [docs/configuration.md](docs/configuration.md); chart values: [docs/deploy.md](docs/deploy.md#values).

## Project status

- **Latest release: v1.0.0** ([changelog](CHANGELOG.md)). The `edge` image follows `master`.
- **Stable interface:** within 1.x, Helm values, flags, stored data and audit fields keep working ([compatibility](docs/compatibility.md)).
- **In-cluster mode** is tested on kind for every release and runs on a production cluster of the maintainer. It has not been tried on a managed service such as EKS or GKE, nor with several replicas under load.
- **No independent security review** or penetration test.
- **The AI assistant** has been tested only against scripted model servers.
- **Not implemented:** OIDC, passwordless sign-in.

More detail: [what is not verified yet](docs/security.md#not-implemented-or-not-verified-yet).

### Footprint

- **v0.16.3 on Linux/amd64** — 75.3 MB static binary including the UI, 26.4 MB compressed image layers and 146.9 KiB of gzipped initial JavaScript.
- **Synthetic cluster benchmark** — 59.9 MiB median idle RSS. With 20,000 pods, peak RSS reached 110.1 MiB for one viewer and 319.9 MiB for 50 viewers across five accounts. [Full benchmark](docs/benchmark.md) · [All release sizes](https://github.com/QuanBlue/k9w/wiki/Performance).

## Development

```sh
make dev     # server on 127.0.0.1:8080 + Vite with hot reload
make build   # bin/k9w with the frontend embedded
make test    # Go and frontend tests
make help    # all targets
```

More, including CI/CD and how to release: [docs/development.md](docs/development.md).

## Tech Stack

| Layer | Technology |
|---|---|
| Backend | Go 1.27, client-go, Kubernetes Table API |
| Frontend | SolidJS 1.9, Vite, TypeScript, a custom virtualised table; CodeMirror and xterm.js loaded on demand |
| Transport | HTTP API and one WebSocket per tab for watches, logs, shells and the assistant |
| Packaging | One static binary with the frontend embedded via `go:embed`; distroless, non-root image; Helm chart |
| CI/CD | GitHub Actions, Docker Buildx, GHCR, GitHub Pages |

## Documentation

| Document | Contents |
|---|---|
| [GitHub Wiki](https://github.com/QuanBlue/k9w/wiki) | Guides, FAQ, and tool comparisons |
| [Chat alerts & assistant setup (Wiki)](https://github.com/QuanBlue/k9w/wiki/Chat-Alerts-Setup) | Step-by-step Telegram and Mattermost-compatible alerts, verified Helm examples, ChatOps commands, and troubleshooting |
| [docs/demo](docs/demo) | Walkthrough with screenshots |
| [docs/features.md](docs/features.md) | Every feature |
| [docs/deploy.md](docs/deploy.md) | Helm install, values, the AI assistant in a cluster |
| [docs/local-mode.md](docs/local-mode.md) | Accounts on your machine, RBAC, admin settings, clusters |
| [docs/configuration.md](docs/configuration.md) | Commands, flags and environment variables |
| [docs/security.md](docs/security.md) | Threat model, controls, limits |
| [docs/keybindings.md](docs/keybindings.md) | Key and command reference |
| [docs/architecture.md](docs/architecture.md) | How k9w is built and why it stays small |
| [docs/benchmark.md](docs/benchmark.md) | Measurements with up to 20,000 pods and 50 viewers |
| [docs/compatibility.md](docs/compatibility.md) | What stays the same within 1.x |
| [docs/api.md](docs/api.md) | HTTP and WebSocket contract |
| [docs/development.md](docs/development.md) | Building, testing, CI/CD and releases |
| [docs/decisions/](docs/decisions/README.md) | Architecture decision records |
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
