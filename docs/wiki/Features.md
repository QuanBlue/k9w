# Features

> Everything k9w does: a keyboard-first Kubernetes web UI to browse, operate and secure multiple clusters from a browser tab.

**On this page:** [Feature map](#feature-map) · [Browse](#browse) · [Operate](#operate) · [Overview](#overview) · [Traffic map](#traffic-map) · [Security check](#security-check) · [Right-sizing](#rightsizing) · [Multi-cluster](#multi-cluster) · [Access control](#access) · [Sign-in](#sign-in) · [AI Assistant](#ai) · [Chat alerts](#alerts) · [Admin console](#admin) · [Audit and backup](#audit) · [Look and feel](#look) · [Deploy](#deploy) · [Compared with k9s](#compared-with-k9s)

k9w is a self-hosted Kubernetes web UI shipped as one static binary with a Go backend and an embedded SolidJS frontend. It follows the k9s keyboard workflow while keeping every action clickable, runs read-only by default, and enforces per-cluster permissions through Kubernetes RBAC impersonation. See [Comparison](Comparison) for how k9w compares with k9s, Kubernetes Dashboard, Lens and Headlamp, [Installation](Installation) to deploy with Helm, and [Security](Security) for the threat model.

> [!NOTE]
> Writes, shell, debug containers, Secret reveal, port forwarding, right-sizing, chat alerts, Secret change history, the traffic map, the security check and the AI assistant are **off** until you turn them on. Accounts, the admin console and two-factor exist in local and in-cluster mode, not in dev mode.

## Feature map

| Area | What you get | Read more |
|---|---|---|
| [Browse](#browse) | Any resource with live updates, filters, XRay, change history, logs, YAML | [Keybindings](Keybindings) · [Filters](https://k9w.dev/kubernetes-regex-filter/) · [XRay](https://k9w.dev/kubernetes-xray-dependency-tree/) · [Deep links](https://k9w.dev/kubernetes-deep-links-urls/) |
| [Operate](#operate) | Shell, debug containers (`Shift-d`), edit, scale, drain, port forwarding, Helm, restore (opt-in) | [Debug Containers](Debug-Containers) · [YAML &amp; apply](https://k9w.dev/kubernetes-yaml-server-side-apply/) · [Helm](https://k9w.dev/helm-releases-web-ui/) · [Bulk](https://k9w.dev/kubernetes-bulk-actions/) |
| [Overview](#overview) | What needs attention, nodes, events, Pulses, diagnostic | [Keybindings](Keybindings) · [Live usage](https://k9w.dev/kubernetes-live-resource-usage/) |
| [Traffic map](#traffic-map) | Which workloads call which, with rates, failures and latency (opt-in) | [Traffic Map](Traffic-Map) · [Traffic map guide](https://k9w.dev/kubernetes-traffic-map/) |
| [Security check](#security-check) | Exposed endpoints, image CVEs, unsafe settings and wide rights from inside (opt-in) | [Security Check](Security-Check) · [Security check guide](https://k9w.dev/kubernetes-security-check/) |
| [Right-sizing](#rightsizing) | Sizing report (workloads, volumes, nodes, projection), XLSX/CSV export | [Configuration](Configuration) |
| [Multi-cluster](#multi-cluster) | Remote clusters, one per browser tab, per-cluster metrics source | [Admin Console](Admin-Console) · [Multi-cluster guide](https://k9w.dev/kubernetes-multi-cluster-web-ui/) |
| [Access control](#access) | Users, groups, roles per cluster and namespace | [Users, Roles and Access](Users-Roles-and-Access) |
| [Sign-in](#sign-in) | TOTP, passkeys, recovery codes, step-up, personal profile & activity | [Security](Security) |
| [AI Assistant](#ai) | Investigates and proposes, cannot write; right-sizing tool and chat assistant | [AI Assistant](AI-Assistant) · [AI guide](https://k9w.dev/kubernetes-ai-assistant/) |
| [Chat alerts](#alerts) | Many Telegram and Mattermost-compatible channels per cluster plus read-only group/channel assistant | [Chat Alerts Setup](Chat-Alerts-Setup) · [Admin Console](Admin-Console) |
| [Alertmanager](#alertmanager) | Receives alerts from Prometheus and vmalert, routing tree, silences, inhibition, history; API v2 for amtool, Grafana, Karma | [Alertmanager](Alertmanager) |
| [Admin console](#admin) | Eight sections for accounts, clusters, alerts and settings | [Admin Console](Admin-Console) |
| [Audit and backup](#audit) | Audit log, usage & security statistics, encrypted backups | [Backup and Restore](Backup-and-Restore) |
| [Look and feel](#look) | k9s keys, command bar, 45 themes, right-click menu | [Keybindings](Keybindings) · [Command bar](https://k9w.dev/kubernetes-command-bar-aliases/) · [Drill down](https://k9w.dev/kubernetes-drill-down-navigation/) · [45 themes](https://k9w.dev/kubernetes-web-ui-themes/) |
| [Deploy](#deploy) | Helm chart, local mode, signed images | [Installation](Installation) |

<a name="browse"></a>

## <img src="images/icon-terminal.svg" alt="" width="22"> Browse like k9s

- **Any resource**, custom resources included, with live watches and a virtualised table.
- **Filter and sort:** <kbd>/</kbd> takes text or a regular expression (`!` inverts), `/-l app=web` a label selector, `/-f` a fuzzy name ([filter guide](https://k9w.dev/kubernetes-regex-filter/)).
- **Drill down** from deployment to pods, containers and logs, with breadcrumbs and [links you can share](https://k9w.dev/kubernetes-deep-links-urls/) ([drill-down guide](https://k9w.dev/kubernetes-drill-down-navigation/)). <kbd>Shift</kbd>+<kbd>j</kbd> jumps to the owner.
- **XRay** (<kbd>Shift</kbd>+<kbd>x</kbd>, `:xray`; [guide](https://k9w.dev/kubernetes-xray-dependency-tree/)): tree of a workload, pod or Service. Rooted at a pod, its controller owner chain (`Deployment ← ReplicaSet ← Pod`, `CronJob ← Job ← Pod`, `StatefulSet`, `DaemonSet`) sits above it with the cursor focused on the pod. Each pod shows its `Node` (openable when node reads are permitted, otherwise by name only), matching `Service` objects in the same namespace, init, regular and ephemeral containers with `RESTARTS`, `IMAGE` and failure/termination reasons with exit codes, and referenced ServiceAccounts, ConfigMaps, Secrets and PVCs. Healthy workloads, Services and Nodes stay in normal text, passive references and completed items are dim, and amber or red appears only when something is degraded, pending or failing.
- **Object change history** (<kbd>Shift</kbd>+<kbd>h</kbd>): tracks how objects of k9w's own cluster changed — time, author (the k9w account, or `outside k9w` with the field manager) and YAML diff — across Deployments, StatefulSets, DaemonSets, CronJobs, Jobs, ConfigMaps, Secrets, Services, Ingresses, HPAs, PVCs, NetworkPolicies, ServiceAccounts, Roles and Bindings (30 days and 50 versions per object by default, sealed in `k9w-history-0`…`7`). <kbd>r</kbd> restores an earlier version through the normal write checks. **Secret history is off by default**: it requires both `history.secrets=true` and **Record Secret history** in Admin > Security; values are never stored (only key names and a keyed hash per key), and Secrets cannot be restored.
- **Logs** of one container, or of all pods of a workload or Service (up to 20 containers).
- **Describe and YAML**, [CPU and memory columns](https://k9w.dev/kubernetes-live-resource-usage/) (needs metrics-server), and `:can-i` to check rights.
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

- **Shell** in a container (`--feature-exec`): Ubuntu-style colored `user@host:path$` (`#` for root) prompt kept in any `bash` started later (such as `chroot /host` in node debug), `ls` colors and `ll` when missing, and ghost command suggestions from commands typed in this session plus built-ins (`Tab` or `→` accepts, `Esc` dismisses). Switch off input methods that compose characters while typing in the terminal.
- **Debug containers** (`Shift-d`, `--feature-debug`, then per-cluster Debug and Node debug switches in Admin > Clusters > Edit > Debug with a switch-first layout and a cluster-namespace dropdown; needs `--feature-exec`): `kubectl debug` in the browser — attach ephemeral containers (`busybox`, `netshoot`, `alpine`) to distroless pods without a shell, debug CrashLoop pods with a copy pod, or launch admin-only node debug pods (run `chroot /host` for node tools; on a control-plane node `kubectl` needs `--kubeconfig /etc/kubernetes/admin.conf`). Dropdowns in the Debug dialog explain each choice inside the open list (**Mode**, **Profile**, **Target container**, **Replace command**, **Attach to**), while other fields use `ⓘ` tips. See [Debug Containers](Debug-Containers) and [kubectl debug in the browser](https://k9w.dev/kubectl-debug-in-browser/).
- **Multi-terminal** (`:term`) opens pod shells and debug sessions in compact tabs across clusters. Press `alt-t` to add a session and `alt-\` to compare two panes. Reopening split view restores equal widths. Drag a file into Upload or download by container path. Leaving the view keeps sessions running. Ended tabs disappear and reloading clears the list. [Controls](Keybindings#terminal-tabs-term) · [Limits](Configuration#terminal-limits)
- **Writes** (`--read-only=false`): [edit YAML in a vim editor](https://k9w.dev/kubernetes-yaml-server-side-apply/), delete, scale, restart, set image, rollout undo, trigger or suspend CronJobs. A concurrent change is never overwritten.
- **Nodes:** cordon, uncordon and drain through the Eviction API, so PodDisruptionBudgets hold.
- **Bulk actions** ([guide](https://k9w.dev/kubernetes-bulk-actions/)): mark rows with <kbd>Space</kbd>, then act on all of them.
- **Port forwarding** (`--feature-port-forward`): HTTP and WebSocket in the browser, raw TCP through `k9w port-forward`.
- **Helm releases** (`:helm`; [guide](https://k9w.dev/helm-releases-web-ui/)): list, history, notes and manifest. Values need the reveal flag; rollback and uninstall need writes.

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

<a name="traffic-map"></a>

## <img src="images/icon-gauge.svg" alt="" width="22"> Traffic map (opt-in)

- **Who calls whom** (`:traffic`, `:tm`): the calls between workloads as a table or a graph, with requests per second, failures, latency or bytes per second.
- **From metrics you have:** the service graph of an OpenTelemetry Collector, OBI (eBPF) network flows, or both, in Prometheus or VictoriaMetrics. k9w captures no traffic itself.
- **One panel per namespace** that you can drag and hide, details of a workload beside the graph, and the graph as a PNG.
- **Around one object** with <kbd>Shift</kbd>+<kbd>v</kbd>, and its callers of the last 24 hours in the Delete and Scale to 0 dialogs.
- **Your own rights apply:** callers in namespaces you cannot list appear as "Other namespaces", without a name.

Setup, keys and limits: [Traffic Map](Traffic-Map).

<p align="center">
<img src="images/traffic-map.webp" alt="Traffic map with one panel per namespace (sample data)" width="800"><br>
<em>Traffic map (sample data).</em>
</p>

<a name="security-check"></a>

## <img src="images/icon-shield-check.svg" alt="" width="22"> Security check (opt-in)

- **Check from inside (`:security`):** ordered worst first across Endpoints, Images, Settings and Access, with Accepted and Resolved tabs.
- **Honest coverage:** everything k9w could not read, understand or probe stays visible in the **Not checked** gaps notice. k9w does not test from outside the cluster, does not see rules at a proxy outside, and no finding does not mean secure.
- **Evidence and fixes:** detail panel shows risk, evidence, edge-to-service route chain (`Via`), inside and public paths, image CVE tables with KEV and EPSS, copyable fix samples, verification steps and Secrets/ConfigMaps to rotate.
- **Strict rights:** off by default, enabled per cluster in **Admin > Clusters > Edit > General > Security check** (or Helm `security.enabled`). Visible only to `k9w:super-admin` and the cluster admins of that cluster; only super-admins scan or accept risks (up to 180 days, two-factor step-up). New critical findings can notify chat via the `security-finding` alert rule.

Setup, keys and limits: [Security Check](Security-Check).

<a name="rightsizing"></a>

## <img src="images/icon-gauge.svg" alt="" width="22"> Right-sizing and sizing report (opt-in)

- **Off by default** (`rightsizing.enabled: false`, `--rightsizing` false). A super-admin can switch it on or off per cluster at runtime in Admin > Clusters (**General** tab) without a restart; that per-cluster switch overrides the chart.
- **Four tabs** in `:rightsizing` (`:rsz`): <kbd>1</kbd> **Workloads** (CPU and memory requests/limits vs p95 and peak use, `over`/`under` flags for waste, OOM or throttling risk, and estimated savings), <kbd>2</kbd> **Volumes** (PVC capacity, growth and suggested size), <kbd>3</kbd> **Nodes** (capacity, requests, usage and worker counts for a machine size) and <kbd>4</kbd> **Projection** (linear scaling to user counts per quarter and per namespace, with per-user figures and workers needed).
- **Grouping and options:** <kbd>v</kbd> groups rows by namespace or StorageClass; the frame title shows the active grouping (`workload`, `namespace`, `PVC`, `StorageClass`, `node`), while period, headroom, horizon, source and savings sit in a compact bar above the table. <kbd>o</kbd> adjusts headroom (default 20%, `p95 × (1 + headroom)`), volume horizon, machine size and target utilisation (kept in the browser).
- **Apply and export:** on a workload row, <kbd>u</kbd> (or <kbd>Enter</kbd>) previews the container diff and patches the workload through the normal write checks (audited as `set_resources`). <kbd>x</kbd> (or the `export (x)` toolbar button) exports an **XLSX** workbook (one sheet per section, subtotals, `SUM` formulas, frozen headers and filters), the active tab's **CSV**, or a zip of all CSVs (`k9w-sizing-<cluster>-<period>-<date>`, built in the browser with no Secrets or tokens).
- **Per-cluster metrics source:** super-admins configure one unified Grafana-style Prometheus-compatible URL per cluster in Admin > Clusters (<kbd>p</kbd>) or declaratively in `metrics.clusters` (supports Prometheus, VictoriaMetrics single/cluster `/select/<tenant>/prometheus`, remote `*.svc` API-server proxy or `direct`, and PromQL label `filter`). Without one, the primary cluster falls back to k9w's own metrics-server samples (up to 30 days in `k9w-rightsizing`). <kbd>p</kbd> cycles periods (`1d`, `7d`, `30d`, plus `90d` and `180d` with Prometheus/VictoriaMetrics).

<a name="multi-cluster"></a>

## <img src="images/icon-server.svg" alt="" width="22"> Multi-cluster

- Super-admins **add remote clusters** with a pasted kubeconfig, a token or a client certificate.
- Users switch with `:ctx`, and **each browser tab keeps its own cluster** in the URL.
- Each cluster has its **own access table**, **metrics source** (<kbd>p</kbd>), **debug settings** (Debug containers, Node debug, and node namespace dropdown), and **chat alerts** (<kbd>n</kbd>), managed from the unified tabbed **Edit cluster** modal.
- A kubeconfig that cannot impersonate works too, in [shared identity](Users-Roles-and-Access#shared-identity) mode with a role ceiling per namespace.

<p align="center">
<img src="images/cluster-edit.png" alt="Edit cluster dialog in the admin console" width="800"><br>
<em>Clusters in the admin console.</em>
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
- **Personal profile (`:profile`, `:me`):** available to every role (including viewers). Includes an **Overview** with cluster roles and a security checklist; **Security** for password, self-service authenticator app setup/move/removal, recovery code regeneration, passkeys (`:passkeys`) and sessions (`:sessions`); **Telegram** pairing (`:telegram`); **Preferences** (theme, personal display timezone, start page at `/`, line wrap, reset to defaults — synced across browsers); **AI** default model, answer language (same as the question by default, or English, Vietnamese and about 90 other common languages. The web assistant uses your preference, and chat apps use it when the asker has a paired account), personal API keys (`:aikeys`, shown when at least one provider allows them) and bulk conversation cleanup; **Activity** (`:activity`) to inspect your own recent sign-ins, security events and changes; and **Statistics** (`:profile stats`) for your own sign-ins, writes by kind, Secret reveals, shells, port forwards and AI questions over 24 h, 7 d or 30 d.
- **Step-up:** writes, shells, Secret reveals, factor changes and new port forwards ask for a fresh verification.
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
- **Read tools with your permissions:** objects, events, logs, usage, Helm history, right-sizing suggestions (when right-sizing is on), and optionally Prometheus or VictoriaMetrics metrics.
- **It cannot write.** A fix is a proposal card with the real change, which you confirm or reject.
- **Chat group/channel assistant:** linked Telegram groups and Mattermost-compatible channels can ask read-only questions via `/ask`, mentions, replies or **Ask AI** under an alert (see [AI Assistant](AI-Assistant#telegram-group-assistant)).
- **Refusal policy:** no privilege escalation and no vulnerability hunting, for anyone, enforced on the server.

> [!WARNING]
> When it is on, cluster data you can read is sent to the model provider. It has been tested only against scripted model servers.

<p align="center">
<img src="images/ai-proposal.png" alt="Assistant panel with a proposal to scale a deployment" width="800"><br>
<em>A proposal waiting for your decision (scripted model server).</em>
</p>

<a name="alerts"></a>

## <img src="images/icon-scroll-text.svg" alt="" width="22"> Per-cluster chat alerts (opt-in)

- **Many channels per cluster** in **Admin > Clusters > Edit > Alerts** (<kbd>n</kbd>): after the **Alerts** enable switch, `<Add channel>` adds rows with **Name**, **Type** (`Telegram` | `Mattermost-compatible`), only that type's fields, per-channel on/off, test (`▶`), and remove (`×`). Several channels of the same type are allowed; old single-channel and `"both"` setups migrate automatically to 1 or 2 channels; Helm values populate the primary Telegram and/or Mattermost-compatible channel (`deployment`).
- **Fan-out and delivery log:** every alert goes to every enabled channel on the cluster, one failing channel does not block others, and **Delivery log** shows which channel received each message (`sent`, `failed`, or `held`).
- **Rules:** crash loops, OOM kills, failed or Pending pods, image pull failures, unavailable workloads, autoscalers at maximum, failed Jobs, missed CronJob starts, NotReady nodes, node pressure, full or Pending volume claims, expiring TLS certificates and suspected attacks. See [Alert rules](Chat-Alerts-Setup#alert-rules) for defaults and permissions. Grouped within 2 minutes, repeated while open, followed by a "resolved" message. Message footers name the cluster only. **Open in k9w** opens the object of the alert, or the list filtered to its objects.
- **Outbound connections only:** Telegram long polling to `api.telegram.org` and a Mattermost-compatible WebSocket (`wss://…/api/v4/websocket`), one connection per unique bot token.
- **Group and channel assistant:** members of a linked group or channel can ask `/ask <question>` (Telegram), `@<bot> <question>`, reply to a bot message, or use **Ask AI** under an alert. While investigating, the bot edits a live `Thinking…` message in place with throttled step updates matching the web assistant, then replaces it with a formatted answer (or a clear error message). Read-only under the cluster's configured group role (`viewer` by default) and namespace scope, never reads Secrets, cannot propose or make changes, rate limited and audited without message text.
- **Several Telegram bots in one group:** make every k9w bot a group admin (no rights needed) or disable privacy mode so every form (`/ask@<bot> …`, `/ask @<bot> …`, `/ask … @<bot>`, `@<bot> …`) reaches the named bot while others stay quiet, and an unnamed `/ask …` is answered only by the bot users talked to last (fresh group: one bot only; without group admin in privacy mode, use `/ask@<bot> …` with no space — see [Several bots in one group](Chat-Alerts-Setup#several-bots-in-one-group)).
- **Private Secret links and paired chat (opt-in):** paired users (`:telegram`, **Profile > Chat apps**) can verify with a 6-digit TOTP code in private chat for a 30-minute window to ask questions and prepare change proposals as their own k9w identity (approved in k9w, never in chat) and, when a super-admin turns on **Private Secret links** (`privateSecrets`, off by default) alongside `feature-secret-reveal`, request one-time 60-second `#tgsecret=` browser links via `/secret [cluster] <ns>/<name>` or `secret [cluster] <ns>/<name>`. With **Secrets in private chat** (`secretsInChat`, off by default) the Telegram bot sends values and deletes them after a minute; Mattermost-compatible DMs have their own switch (`mmSecretsInChat`, off by default) and otherwise send a one-time link.

<a name="alertmanager"></a>

### Alertmanager-compatible alert hub

- **Push:** Prometheus, kube-prometheus-stack, vmalert and the VMAlert resource send alerts to `/alertmanager/<cluster>` with a per-cluster ingest token (off by default, own port 9094).
- **Pull:** k9w reads firing alerts from `/api/v1/alerts` of the cluster’s metrics source. Pulled alerts are visible on every replica.
- **Alertmanager engine per cluster:** route tree, Alertmanager grouping and timing, receivers (k9w channels and webhooks), inhibit rules, time intervals, silences and a 7-day history (up to 2000 events per cluster); built-in rules carry `K9w*` alert names, labels and severity.
- **Tools:** API v2 for amtool, Grafana's Alertmanager data source and Karma; the `:alerts` view lists, silences and asks the assistant about alerts.
- Not included: gossip clustering and receiver types other than k9w channels and webhooks. See [Alertmanager](Alertmanager) and [the feature page](https://k9w.dev/prometheus-alertmanager-web-ui/).
- See also [Multi-terminal](https://k9w.dev/kubernetes-multi-terminal/).
- **Account security notices:** paired users (`:telegram`) receive personal security notices in every paired private chat by default: new-browser sign-ins, password, authenticator, passkey and recovery-code changes, lockouts, pairing events, and administrator resets, disables, enables or group changes. Turning them off requires a step-up and sends one last notice; CLI `k9w user …` commands run in another process and send none.

<a name="admin"></a>

## <img src="images/icon-shield-check.svg" alt="" width="22"> Admin console

- Open it with `:admin`. Super-admins see **Users, Clusters, Security, Server, AI, Backup, Statistics and Audit log** (`1`–`8`).
- k9w cluster admins see **Users, Clusters, Statistics and Audit log** (`1`–`4`), for their own clusters.
- Changes need a second-factor verification from the last 5 minutes.
- Option help across admin forms and dialogs is behind `ⓘ` tips (hover, focus, or tap).
- **Admin > AI** uses a switch-first layout: if the **AI assistant** switch is turned on without saving yet, **`<Add provider>`** saves the switch (k9w may restart) and then adds a provider row.
- In a cluster, runtime-safe **Security** and **Server** settings apply live across replicas via Secret `k9w-settings`; deployment/Helm-only values remain read-only.

<p align="center">
<img src="images/admin-users.png" alt="Admin console: users and groups" width="800"><br>
<em>Users and groups.</em>
</p>

<a name="audit"></a>

## <img src="images/icon-scroll-text.svg" alt="" width="22"> Audit, statistics and backup

- **Audit log:** every action is recorded, to standard output and optionally a volume, a webhook or Grafana Loki. A line is written before each change is sent, so a pod that dies halfway leaves a trace. Who opened what can be recorded too (`audit.reads`, off by default).
- **Statistics:** assistant use, logins, active sessions, audited actions, refused requests, time of use per user, and **Security events** (failed sign-ins/2FA, lockouts, overreach/refusals, abnormal requests, mass deletes and AI misuse, with threshold alerts flagged in red, `suspected_attack` audit entries and click-through to the filtered audit log).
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

- Cluster marks keep their colour on selected rows. A slow API server has a separate badge under the logo. Success, information, warning and error messages float above the footer. Click a notification to read the full message.

- **k9s keys:** <kbd>j</kbd> <kbd>k</kbd> move, <kbd>Enter</kbd> drills down, <kbd>Esc</kbd> goes back, <kbd>?</kbd> shows the keys of the view.
- **Command bar** (<kbd>:</kbd>; [guide](https://k9w.dev/kubernetes-command-bar-aliases/)) with completion, and namespace shortcuts on <kbd>0</kbd> to <kbd>9</kbd>.
- **Right-click a row** for a menu of its actions with their keys.
- **45 themes** (`:theme`; [guide](https://k9w.dev/kubernetes-web-ui-themes/)), starting with a balanced-contrast `k9s` dark skin and including **Teleport** and **Teleport Light**.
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

- **Helm chart** (`oci://ghcr.io/quanblue/charts/k9w`) for Kubernetes 1.28+. Helm is the only in-cluster install; render plain manifests with `helm template` if needed.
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

The full list is in [keybindings.md](https://github.com/QuanBlue/k9w/blob/master/docs/keybindings.md#deliberate-differences-from-k9s). For a full comparison against k9s, Kubernetes Dashboard, Lens / OpenLens and Headlamp, see [Comparison](Comparison). k9w is an independent project, not affiliated with or endorsed by the k9s project.

**Next:** see [Comparison](Comparison), try it with [Getting Started](Getting-Started), or see what changed in [Releases](Releases).

---

<div align="center">

[← Home](Home) &nbsp;|&nbsp; [Comparison →](Comparison)

</div>
