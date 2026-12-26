<div align="center">

<img src="images/logo.svg" alt="k9w logo" width="96">

<h1>k9w</h1>

<p><b>k9s for the web: the keyboard-first k9s workflow for Kubernetes, in a browser tab.</b></p>

<p>
<a href="https://github.com/QuanBlue/k9w/releases/latest"><img src="https://img.shields.io/github/v/release/QuanBlue/k9w" alt="Latest release"></a>
<a href="https://github.com/QuanBlue/k9w/blob/master/LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-0a64d8" alt="License: Apache-2.0"></a>
<a href="https://github.com/QuanBlue/k9w/pkgs/container/k9w"><img src="https://img.shields.io/badge/image-ghcr.io-2496ED?logo=docker&amp;logoColor=white" alt="Image on GHCR"></a>
<a href="https://github.com/QuanBlue/k9w/actions/workflows/image.yml"><img src="https://github.com/QuanBlue/k9w/actions/workflows/image.yml/badge.svg?branch=master" alt="image workflow status"></a>
</p>

<p><a href="https://k9w.dev/"><b>Website</b></a> &nbsp;·&nbsp; <a href="https://www.youtube.com/watch?v=oOZ9MWAU1zQ"><b>▶ Intro video</b></a> &nbsp;·&nbsp; <a href="https://github.com/QuanBlue/k9w/wiki/Features"><b>Features</b></a> &nbsp;·&nbsp; <a href="https://github.com/QuanBlue/k9w/wiki/Comparison"><b>Comparison</b></a> &nbsp;·&nbsp; <a href="https://github.com/QuanBlue/k9w/wiki/Installation"><b>Install</b></a> &nbsp;·&nbsp; <a href="https://github.com/QuanBlue/k9w/wiki/Configuration"><b>Configure</b></a> &nbsp;·&nbsp; <a href="https://github.com/QuanBlue/k9w/wiki/Chat-Alerts-Setup"><b>Chat Alerts</b></a> &nbsp;·&nbsp; <a href="https://github.com/QuanBlue/k9w/wiki/Keybindings"><b>Keys</b></a> &nbsp;·&nbsp; <a href="https://github.com/QuanBlue/k9w/wiki/Security"><b>Security</b></a> &nbsp;·&nbsp; <a href="https://github.com/QuanBlue/k9w/wiki/Releases"><b>Releases</b></a></p>

<a href="https://www.youtube.com/watch?v=oOZ9MWAU1zQ"><img src="images/video-thumb.jpg" alt="Watch the intro video: K9w: k9s in your browser, safe for your whole team" width="800"></a>

<img src="images/demo.gif" alt="k9w demo: browsing a Kubernetes cluster from the keyboard" width="800">

</div>

**k9w** is a keyboard-first **Kubernetes web UI** that brings the **k9s web UI** workflow to a browser tab — a self-hosted alternative to Kubernetes Dashboard, Lens and Headlamp for teams that want multi-cluster RBAC, Helm release management and an optional AI assistant in one static single binary (Go backend + embedded SolidJS frontend). You run it on your own machine or inside your cluster. It is read-only by default, Kubernetes RBAC decides what each user can do, and it uses no database, no CDN and no telemetry. See [Comparison](Comparison) or [k9w.dev](https://k9w.dev/) for how it compares with other Kubernetes UIs.

> [!WARNING]
> k9w can read Secrets and open shells, and it has had **no independent security review** or penetration test. Read [Security](Security) before you expose k9w to anyone.

## From an alert to a running pod

- **[Prometheus-compatible alerts](Alertmanager)** — Push rule alerts from Prometheus, kube-prometheus-stack or vmalert to a cluster’s Alertmanager API v2 endpoint. Group related alerts and silence planned maintenance.
- **[Multi-channel alerts](Chat-Alerts-Setup)** — Send alerts to up to 16 channels per cluster. Use receiver bindings to send different alerts to different teams.
- **[Multi-terminal](Keybindings#terminal-tabs-term)** — Open pod shells and debug sessions across clusters. Compare two panes, drop in a file or download a diagnostic capture without leaving the terminal.

## Why k9w

<table>
<tr>
<td width="33%" valign="top">
<h4><img src="images/icon-terminal.svg" alt="" width="20"> The k9s workflow</h4>
<kbd>j</kbd> <kbd>k</kbd> to move, <kbd>/</kbd> to filter, <kbd>:</kbd> for commands, <kbd>Enter</kbd> to drill down. Everything is also clickable.
</td>
<td width="33%" valign="top">
<h4><img src="images/icon-shield-check.svg" alt="" width="20"> Safe by default</h4>
Read-only, shell off, Secret values masked, AI off. Risky capabilities are opt-in and enforced by the server.
</td>
<td width="33%" valign="top">
<h4><img src="images/icon-cpu.svg" alt="" width="20"> Self-contained</h4>
One static binary with an embedded frontend. No database, no CDN, no telemetry.
</td>
</tr>
<tr>
<td width="33%" valign="top">
<h4><img src="images/icon-user-check.svg" alt="" width="20"> Real accounts</h4>
Password plus TOTP or a passkey, per-cluster roles, and Kubernetes RBAC decides.
</td>
<td width="33%" valign="top">
<h4><img src="images/icon-server.svg" alt="" width="20"> Run it for a team</h4>
An admin console, an audit log, several clusters and encrypted backups.
</td>
<td width="33%" valign="top">
<h4><img src="images/icon-hand.svg" alt="" width="20"> AI assistant (opt-in)</h4>
Investigates with your own permissions, cannot write, proposes fixes that you confirm or reject.
</td>
</tr>
</table>

## Who it is for

- People who like the k9s workflow (`j`/`k`, `/`, `:`, `Enter`) and want it in a browser. Everything is also clickable.
- Teams that want to open a cluster to people without SSH to a jump host or a kubeconfig on each laptop: users sign in with a password and a second factor.
- Operators who want risky capabilities (writes, shell, debug containers, Secret reveal, port forwarding, AI) off until they turn them on.

## Status

| Area | State |
|---|---|
| Latest release | See [latest release on GitHub](https://github.com/QuanBlue/k9w/releases/latest) ([changelog](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md) · [Releases](Releases)). The `edge` image follows `master` |
| Maturity | Stable interface within 1.x ([what that covers](https://github.com/QuanBlue/k9w/blob/master/docs/compatibility.md)) |
| In-cluster mode | Tested on kind; runs on a production cluster of the maintainer; not tried on a managed service |
| Several replicas | New and not tested under load |
| AI assistant | Tested only against scripted model servers |
| Not implemented | OIDC, passwordless sign-in |

## Screenshots

<table>
<tr>
<td width="33%" align="center" valign="top">
<img src="images/overview.png" alt="Cluster overview"><br>
<em>Overview: what needs attention</em>
</td>
<td width="33%" align="center" valign="top">
<img src="images/pods-dark.png" alt="Pods view"><br>
<em>Live pods, k9s style</em>
</td>
<td width="33%" align="center" valign="top">
<img src="images/logs.png" alt="Log view of a container"><br>
<em>Logs</em>
</td>
</tr>
<tr>
<td width="33%" align="center" valign="top">
<img src="images/shell.png" alt="Shell inside a container"><br>
<em>Shell (opt-in)</em>
</td>
<td width="33%" align="center" valign="top">
<img src="images/ai-proposal.png" alt="Assistant panel with a proposal to scale a deployment"><br>
<em>Assistant proposal (scripted model)</em>
</td>
<td width="33%" align="center" valign="top">
<img src="images/admin-users.png" alt="Admin console: users and groups"><br>
<em>Admin console</em>
</td>
</tr>
</table>

<p align="center"><sub>Click an image to see it full size.</sub></p>

More: [demo and screenshots](https://github.com/QuanBlue/k9w/tree/master/docs/demo) and the [website](https://k9w.dev/).

## Where to next

| I want to | Page |
|---|---|
| Check binary size, memory and watch latency | [Performance](Performance) |
| See everything k9w does | [Features](Features) |
| Compare k9w with k9s, Kubernetes Dashboard, Lens and Headlamp | [Comparison](Comparison) |
| Try it locally, or do the quickest in-cluster install | [Getting Started](Getting-Started) |
| Install with Helm, upgrade, uninstall, set up Ingress or Gateway | [Installation](Installation) |
| Change chart values, flags and environment variables | [Configuration](Configuration) |
| See whether a setting lives in Helm or the Admin Console, and what `helm upgrade` changes | [Where Each Setting Lives](Configuration-Sources) |
| Learn the keys and commands | [Keybindings](Keybindings) |
| Debug distroless pods, CrashLoop pods, or nodes (`kubectl debug`) | [Debug Containers](Debug-Containers) |
| Set up providers, keys and limits of the assistant | [AI Assistant](AI-Assistant) |
| Set up multi-channel Kubernetes alerts and assistant chat in Telegram and Mattermost-compatible apps | [Chat Alerts Setup](Chat-Alerts-Setup) |
| Receive alerts from Prometheus or vmalert, route and silence them like Alertmanager | [Alertmanager](Alertmanager) |
| See which workloads call which, with rates, failures and latency | [Traffic Map](Traffic-Map) |
| Check your cluster from inside for exposed endpoints, image CVEs, unsafe settings and wide rights | [Security Check](Security-Check) |
| Use the eight sections of `:admin` | [Admin Console](Admin-Console) |
| Set up encrypted backups, also scheduled to S3 | [Backup and Restore](Backup-and-Restore) |
| Fix a common error | [Troubleshooting and FAQ](Troubleshooting-and-FAQ) |
| Manage accounts, 2FA, groups and per-cluster roles | [Users, Roles and Access](Users-Roles-and-Access) |
| Read the threat model or report a vulnerability | [Security](Security) |
| Build, test and understand CI | [Development](Development) |
| See versions and how a release is cut | [Releases](Releases) |

Inside the app, `:guide` opens the user guide and `?` shows the keys of the current view.

<sub>k9w is an independent project. It is inspired by the k9s workflow but is not affiliated with or endorsed by the k9s project. License: Apache-2.0. Icons: <a href="https://raw.githubusercontent.com/wiki/QuanBlue/k9w/images/LICENSE-lucide.txt">Lucide</a>.</sub>

---

<div align="center">

[Features →](Features)

</div>
