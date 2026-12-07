# Features

> What k9w **v0.1.3** does: browse, operate and secure Kubernetes clusters from a browser tab.

**On this page:** [Feature map](#feature-map) · [Browse](#browse) · [Operate](#operate) · [Overview](#overview) · [Multi-cluster](#multi-cluster) · [Access control](#access) · [Sign-in](#sign-in) · [AI Assistant](#ai) · [Admin console](#admin) · [Audit and backup](#audit) · [Look and feel](#look) · [Deploy](#deploy) · [Compared with k9s](#compared-with-k9s)

k9w is one static binary with a Go backend and an embedded web frontend. It follows the k9s workflow, and everything is also clickable. It is read-only by default, and Kubernetes RBAC decides what each user can do.

> [!NOTE]
> Writes, shell, Secret reveal, port forwarding and the AI assistant are **off** until you turn them on. Accounts, the admin console and two-factor exist in local and in-cluster mode, not in dev mode.

## Feature map

| Area | What you get | Read more |
|---|---|---|
| [Browse](#browse) | Any resource with live updates, filters, XRay, logs, YAML | [Keybindings](Keybindings) |
| [Operate](#operate) | Shell, edit, scale, drain, port forwarding, Helm (opt-in) | [Configuration](Configuration) |
| [Overview](#overview) | What needs attention, nodes, events, Pulses, diagnostic | [Keybindings](Keybindings) |
| [Multi-cluster](#multi-cluster) | Remote clusters, one per browser tab | [Admin Console](Admin-Console) |
| [Access control](#access) | Users, groups, roles per cluster and namespace | [Users, Roles and Access](Users-Roles-and-Access) |
| [Sign-in](#sign-in) | TOTP, passkeys, step-up, session list | [Security](Security) |
| [AI Assistant](#ai) | Investigates and proposes, cannot write | [AI Assistant](AI-Assistant) |
| [Admin console](#admin) | Eight sections for accounts, clusters and settings | [Admin Console](Admin-Console) |
| [Audit and backup](#audit) | Audit log, usage statistics, encrypted backups | [Backup and Restore](Backup-and-Restore) |
| [Look and feel](#look) | k9s keys, command bar, themes, right-click menu | [Keybindings](Keybindings) |
| [Deploy](#deploy) | Helm, Kustomize, local mode, signed images | [Installation](Installation) |

<a name="browse"></a>

## <img src="images/icon-terminal.svg" alt="" width="22"> Browse like k9s

- **Any resource**, custom resources included, with live watches and a virtualised table.
- **Filter and sort:** <kbd>/</kbd> takes text or a regular expression (`!` inverts), `/-l app=web` a label selector, `/-f` a fuzzy name.
- **Drill down** from deployment to pods, containers and logs, with breadcrumbs and links you can share. <kbd>Shift</kbd>+<kbd>j</kbd> jumps to the owner, <kbd>Shift</kbd>+<kbd>x</kbd> opens the XRay tree.
- **Logs** of one container, or of all pods of a workload or Service (up to 20 containers).
- **Describe and YAML**, CPU and memory columns (needs metrics-server), and `:can-i` to check rights.
- **Bookmarks:** <kbd>Shift</kbd>+<kbd>b</kbd> keeps a list view under a name, `:bm` opens it again.

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/pods-dark.png" alt="Live pods list"><br>
<em>Live pods, k9s style</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/xray.png" alt="XRay tree of a deployment"><br>
<em>XRay of a deployment</em>
</td>
</tr>
</table>

<a name="operate"></a>

## <img src="images/icon-server.svg" alt="" width="22"> Operate

- **Shell** in a container (`--feature-exec`).
- **Writes** (`--read-only=false`): edit YAML in a vim editor, delete, scale, restart, set image, rollout undo, trigger or suspend CronJobs. A concurrent change is never overwritten.
- **Nodes:** cordon, uncordon and drain through the Eviction API, so PodDisruptionBudgets hold.
- **Bulk actions:** mark rows with <kbd>Space</kbd>, then act on all of them.
- **Port forwarding** (`--feature-port-forward`): HTTP and WebSocket in the browser, raw TCP through `k9w port-forward`.
- **Helm releases** (`:helm`): list, history, notes and manifest. Values need the reveal flag; rollback and uninstall need writes.

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/logs.png" alt="Log view of a container"><br>
<em>Logs</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/shell.png" alt="Shell inside a container"><br>
<em>Shell (opt-in)</em>
</td>
</tr>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/editor-dark.png" alt="YAML editor"><br>
<em>YAML editor</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/helm-history.png" alt="Revision history of a Helm release"><br>
<em>Helm release history</em>
</td>
</tr>
</table>

<a name="overview"></a>

## <img src="images/icon-gauge.svg" alt="" width="22"> Overview and diagnostics

- **Cluster overview** (`:overview`), the first page: summary tiles and cards for what needs attention, namespaces, cluster and nodes, and warning events and changes of the last hour.
- **Problems found for you:** CrashLoop, image pull errors, recent OOM kills, long-Pending pods, workloads short of replicas, NotReady or cordoned nodes.
- **Diagnostic line** in the header says whether the cluster is healthy; <kbd>!</kbd> opens the details.
- **Pulses** (`:pulses`): a tile per kind of object with healthy and unhealthy counts and their history.
- Everything is read with **your own rights**, so you only see what they allow.

<p align="center">
<img src="images/overview.png" alt="Cluster overview with summary tiles and cards" width="800"><br>
<em>The cluster overview.</em>
</p>

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/diagnostic.png" alt="Cluster diagnostic panel with a CrashLoop finding"><br>
<em>Diagnostic panel (<kbd>!</kbd>)</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/pulses.png" alt="Pulses dashboard"><br>
<em>Pulses</em>
</td>
</tr>
</table>

<a name="multi-cluster"></a>

## <img src="images/icon-server.svg" alt="" width="22"> Multi-cluster

- Super-admins **add remote clusters** with a pasted kubeconfig, a token or a client certificate.
- Users switch with `:ctx`, and **each browser tab keeps its own cluster** in the URL.
- Each cluster has its **own access table**.
- A kubeconfig that cannot impersonate works too, in [shared identity](Users-Roles-and-Access#shared-identity) mode with a role ceiling per namespace.

<p align="center">
<img src="images/cluster-edit.png" alt="Edit cluster dialog in the admin console" width="800"><br>
<em>A cluster in the admin console: connection, access, mark and test.</em>
</p>

<a name="access"></a>

## <img src="images/icon-user-check.svg" alt="" width="22"> Access control

- **Local users and groups:** `k9w:viewer`, `k9w:editor` and `k9w:super-admin` are built in.
- **Roles per cluster**, on all or listed namespaces: viewer, editor, admin, custom or cluster-admin.
- **k9w cluster admins** manage the accounts of their own clusters.
- **k9w's own namespace is protected** from everyone but super-admins. In a namespace shared with other software, only k9w's own objects are hidden and the namespace is read-only.
- **Editors and Secrets:** editors read no Secrets unless you set the chart value `rbac.editorSecrets`. k9w's own Secrets stay hidden from them.

<p align="center">
<img src="images/roles-compare-dark.png" alt="Role comparison table" width="800"><br>
<em>Compare what each role can do.</em>
</p>

<a name="sign-in"></a>

## <img src="images/icon-key-round.svg" alt="" width="22"> Sign-in security

- **A second factor is mandatory:** an authenticator app (TOTP) or a passkey (WebAuthn), with recovery codes.
- **Step-up:** writes, shells, Secret reveals and new port forwards ask for a fresh verification.
- **Sessions** have idle and absolute timeouts; `:sessions` lists them and ends them.
- **Failed sign-ins** make the next attempts wait; no account is locked for good.
- Passkeys need HTTPS at a host name, or `localhost`.

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/totp.png" alt="Two-factor prompt with six code boxes"><br>
<em>Second factor at sign-in</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/step-up.png" alt="Step-up verification dialog"><br>
<em>Step-up before a risky action</em>
</td>
</tr>
</table>

<a name="ai"></a>

## <img src="images/icon-hand.svg" alt="" width="22"> AI Assistant (opt-in)

- **Providers:** Anthropic, OpenAI and OpenAI-compatible endpoints such as Ollama or vLLM.
- **Keys and limits:** shared or personal keys, with request and token limits per group and user.
- **Read tools with your permissions:** objects, events, logs, usage, Helm history, and optionally Prometheus metrics.
- **It cannot write.** A fix is a proposal card with the real change, which you confirm or reject.
- **Refusal policy:** no privilege escalation and no vulnerability hunting, for anyone, enforced on the server.

> [!WARNING]
> When it is on, cluster data you can read is sent to the model provider. It has been tested only against scripted model servers.

<p align="center">
<img src="images/ai-proposal.png" alt="Assistant panel with a proposal to scale a deployment" width="800"><br>
<em>A proposal waiting for your decision (scripted model server).</em>
</p>

<a name="admin"></a>

## <img src="images/icon-shield-check.svg" alt="" width="22"> Admin console

- Open it with `:admin`. Super-admins see **Users, Clusters, Security, Server, AI, Backup, Statistics and Audit log**.
- k9w cluster admins see Users, Clusters, Statistics and Audit log, for their own clusters.
- Changes need a second-factor verification from the last 5 minutes.
- In a cluster, Security and Server are read-only (they come from chart values).

<p align="center">
<img src="images/admin-users.png" alt="Admin console: users and groups" width="800"><br>
<em>Users and groups.</em>
</p>

<a name="audit"></a>

## <img src="images/icon-scroll-text.svg" alt="" width="22"> Audit, statistics and backup

- **Audit log:** every action is recorded, to standard output and optionally a volume or a webhook.
- **Statistics:** assistant use, logins, active sessions, audited actions, refused requests and time of use per user.
- **Backup and restore** the whole state as one encrypted file (`k9w backup`, `k9w restore` or the console), with a safety backup before a restore.
- **Scheduled backups** to S3-compatible storage, encrypted to age public keys (optional).
- **No database:** in a cluster the state is kept in Secrets, so several replicas can share it (new, not tested under load).

<p align="center">
<img src="images/admin-audit.png" alt="Admin console: audit log" width="800"><br>
<em>The audit log with its filters.</em>
</p>

<p align="center">
<img src="images/stats-activity.png" alt="Activity charts in the Statistics section" width="800"><br>
<em>Statistics: activity.</em>
</p>

<a name="look"></a>

## <img src="images/icon-eye.svg" alt="" width="22"> Look and feel

- **k9s keys:** <kbd>j</kbd> <kbd>k</kbd> move, <kbd>Enter</kbd> drills down, <kbd>Esc</kbd> goes back, <kbd>?</kbd> shows the keys of the view.
- **Command bar** (<kbd>:</kbd>) with completion, and namespace shortcuts on <kbd>0</kbd> to <kbd>9</kbd>.
- **Right-click a row** for a menu of its actions with their keys.
- **43 themes** (`:theme`), starting with the k9s dark skin.
- **Settings follow your account**, such as theme, line wrap and pane sizes.
- **Built-in guide** (`:guide`) that shows only what your role and the server's features allow.

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/command-prompt.png" alt="Command bar with completion"><br>
<em>Command bar</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/pods-light.png" alt="Pods view in a light theme"><br>
<em>A light theme</em>
</td>
</tr>
</table>

<a name="deploy"></a>

## <img src="images/icon-cpu.svg" alt="" width="22"> Deploy options

- **Helm chart** (`oci://ghcr.io/quanblue/charts/k9w`) or **Kustomize**, for Kubernetes 1.28+.
- **Local mode** with accounts on your own machine, or **dev mode** without login on `127.0.0.1`.
- **Images** for amd64 and arm64, signed with cosign ([verify](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#verify-the-image)).
- **The `k9w` program** for Linux, macOS and Windows is attached to releases.
- **Self-contained:** one static binary, no database, no CDN, no telemetry.

## Compared with k9s

k9w follows k9s conventions where a browser allows it. The main deliberate differences:

| Topic | In k9w |
|---|---|
| Wide columns | <kbd>w</kbd>, because browsers reserve <kbd>Ctrl</kbd>+<kbd>w</kbd> |
| `:ctx` | Switches among the clusters an admin added, not the contexts of your kubeconfig |
| <kbd>Ctrl</kbd>+<kbd>a</kbd> | Marks every row shown; there is no aliases view |
| Port forward (<kbd>Shift</kbd>+<kbd>f</kbd>) | Makes a link, not a local port |
| Closing a shell | <kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>x</kbd>, `exit` or <kbd>Ctrl</kbd>+<kbd>d</kbd> |
| Themes | Picked in the page with a preview, not read from skin files |

The full list is in [keybindings.md](https://github.com/QuanBlue/k9w/blob/master/docs/keybindings.md#deliberate-differences-from-k9s). k9w is an independent project, not affiliated with or endorsed by the k9s project.

**Next:** try it with [Getting Started](Getting-Started), or see what changed in [Releases](Releases).

---

<div align="center">

[← Home](Home) &nbsp;|&nbsp; [Getting Started →](Getting-Started)

</div>
