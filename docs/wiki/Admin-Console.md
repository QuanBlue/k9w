# Admin Console

> Users, clusters, settings, alerts, backups, statistics and the audit log, in `:admin`.

**On this page:** [1. Users](#1-users) · [2. Clusters](#2-clusters) · [3. Security](#3-security) · [4. Server](#4-server) · [5. AI](#5-ai) · [6. Backup](#6-backup) · [7. Statistics](#7-statistics) · [8. Audit log](#8-audit-log)

The k9w Admin Console (`:admin`, or the Admin button) manages users, multi-cluster connections, per-cluster RBAC, Prometheus/VictoriaMetrics sources, Telegram and Mattermost-compatible chat alerts, AI providers, encrypted backups, usage statistics and the audit log. It exists in local and in-cluster mode, not in dev mode. See also [Where each setting lives](Configuration-Sources) (Helm vs Admin Console precedence and `helm upgrade` behavior), [Chat Alerts Setup](Chat-Alerts-Setup), [Users, Roles and Access](Users-Roles-and-Access), [Backup and Restore](Backup-and-Restore) and [Security](Security).

- Members of `k9w:super-admin` see all eight sections (`1`–`8`).
- A [k9w cluster admin](Users-Roles-and-Access#k9w-cluster-admin) sees four sections — Users, Clusters, Statistics and Audit log (`1`–`4`) — limited to its clusters.

Number keys jump between sections, <kbd>Tab</kbd> moves between the sidebar and the content, and <kbd>?</kbd> in the bottom bar lists the keys for the current section. Option help across admin forms and dialogs sits behind `ⓘ` tips (shown on hover, keyboard focus, or tap).

> [!IMPORTANT]
> Changes need a second-factor verification from the last 5 minutes.

| # | Section | Local mode | In a cluster |
|---|---|---|---|
| 1 | Users | Full, groups included | Users; groups are read-only (from `auth.groups`) |
| 2 | Clusters | Full | Full (`clusters.remote` declarative clusters read-only; `ALERTS` status column included) |
| 3 | Security | Editable (plus Secret history switch) | Runtime timeouts & Secret history switch live-editable (`k9w-settings`); `auth.groups` & `totpIssuer` read-only |
| 4 | Server | Editable | Runtime features, log level & timezone live-editable (`k9w-settings`); deployment flags read-only |
| 5 | AI | Editable | Editable |
| 6 | Backup | Full | Export and restore; storage settings read-only |
| 7 | Statistics | Full | Full |
| 8 | Audit log | From `audit.jsonl` | From a volume (`audit.persistence`), else recent events in memory |

## 1. Users

Add users (one-time enrollment link), edit groups, disable, reset password or 2FA, sign out, unlock, delete. `i` explains what each group can do. You cannot change your own account here.

<p align="center">
<img src="images/admin-users.png" alt="Admin console: users and groups" width="800"><br>
<em>Users, grouped by group, with 2FA state and status.</em>
</p>

## 2. Clusters

<p align="center">
<img src="images/cluster-edit.png" alt="Cluster editor and its settings tabs" width="960"><br>
<em>Select a cluster and press <kbd>e</kbd> to open its settings.</em>
</p>

The primary cluster (`default`) and remote clusters. Shows status, version, nodes, CPU, memory and latency.

- The toolbar has `add cluster (a)` (super-admin only) and `ⓘ Columns (i)` for the column legend. Notices (RBAC manifest out of date, shared identity) appear under the table after the selected row's last error.
- Add remote clusters with a pasted kubeconfig, a token or a client certificate (`exec` and `auth-provider` plugins are refused). Users switch clusters with `:ctx`.
- Right-clicking a row opens the action menu: **Open**, **Edit**, **Test connection**, and **Delete**. Each row also has an `edit` button.
- Pressing <kbd>e</kbd> (or clicking `edit`) opens the unified tabbed **Edit cluster** modal (**General**, **Access**, **Metrics source**, **Debug**, and **Alerts**; a k9w cluster admin sees General without Right-sizing/AI, Access, read-only Metrics source, Debug, and Alerts). Switch tabs with <kbd>1</kbd>–<kbd>5</kbd>, <kbd>[</kbd>/<kbd>]</kbd> or arrow keys; dirty tabs show `*` and pill buttons in `<SaveBar>`; a single save bar (`<s> Save`, `<d> Discard`) validates connections/tokens before saving every changed tab in a safe order. On the **Access** tab, when the cluster is the in-cluster primary and Helm `rbac.accessNamespaces` is known, the namespace picker offers only namespaces in `rbac.accessNamespaces` (marking listed-but-missing ones `does not exist`), disables adding namespace-scoped rows when empty (all-namespaces rows stay available), shows a copyable `helm upgrade` snippet and `rbac.accessBindings: true` note when empty or when typing an unlisted namespace, keeps existing stale rows with `⚠` across saves, and rejects new rows outside the list with `400 namespace_not_in_helm` (remote clusters, shared-identity clusters, and unknown lists stay unrestricted). Each saved namespace-scoped chip is also checked non-blockingly when the tab opens, after Save, and via `<Recheck>` (<kbd>r</kbd>) — marking `✓` ready, `⚠` not allowed by Helm `rbac.accessNamespaces` (with snippet on in-cluster primary) or missing RoleBinding (with `rbac.accessBindings: true` / `y` guidance), or `?` unknown (cached 2 minutes per cluster, works for remote clusters too). Below the table, `<Copy>`, `<Download>` and `<Applied>` appear in the RBAC YAML viewer (which includes `k9w-metrics-proxy` for remote `*.svc` metrics sources).
- **Metrics source** (<kbd>p</kbd>): configure one Prometheus-compatible URL per cluster (Prometheus, VictoriaMetrics single or cluster `/select/<tenant>/prometheus`, Thanos, Mimir) with optional `direct` routing (remote `*.svc` URLs proxy through that cluster's API server by default with `authType: none`), optional PromQL label `filter` for shared servers, `none`/`basic`/`bearer` auth, optional CA and connection validation on Save. Credentials are sealed and write-only; super-admins edit and test (cluster admins see only the source summary). Shared by Right-sizing and AI metrics. A field the deployment sets (badge `Helm`, or `file`/`flag`/`env` outside a cluster) is disabled, and the others edit directly; the same rule holds for Debug, Right-sizing, the primary Alerts switch, Admin > Server / Security / Backup rows and Admin > AI (see [Set by Helm, set in the console](Configuration-Sources#set-by-helm-set-in-the-console)).
- **Traffic map** (**General** tab, super-admin): switches `:traffic` on for the cluster and picks its source (`auto`, `otel`, `obi`). Needs a metrics source. See [Traffic Map](Traffic-Map).
- **Right-sizing & AI Assistant models** (<kbd>Shift-r</kbd>): folded into **General** (super-admin only). Toggle right-sizing per cluster without a restart (overriding `rightsizing.enabled`) and choose per-cluster AI access (`all` configured models, `selected` models only, or `off`).
- **Debug**: switch-first layout (**Debug containers** switch first, revealing **Node debug**, which reveals **Node debug namespace**). **Node debug namespace** is a dropdown of the cluster's namespaces (typing a custom name is still allowed), alongside a read-only **Test** button for namespace, Pod Security Admission, and `pods/ephemeralcontainers` RBAC readiness.
- **Alerts** (<kbd>n</kbd>): the **ALERTS** column shows the cluster switch (`on` or `off`). A dash means the summary is unavailable. The **MARK** cell keeps its configured colour when selected. Press `n` to open **Edit > Alerts**. The tab starts with the cluster's **Alerts** enable switch, followed by a **Channels** overview with name, type, status and target. Choose **Open** to edit one channel, **Add channel** to add another or **Test all** to check delivery. Use [Sources](Alertmanager) for incoming alerts from Prometheus-compatible senders. With the default routing, alerts go to every enabled channel. Custom routing uses the receiver bindings. A channel failure leaves the other channels eligible to send, and **Delivery log** shows each channel’s result. Old single-channel and `"both"` setups migrate automatically to one or two channels. **Super-admins** manage channel tokens and URLs (Helm deployment values map to the primary Telegram / Mattermost-compatible channel and appear read-only as `deployment`), link or unlink alert groups/channels via one-time codes (<kbd>l</kbd> / <kbd>u</kbd>), configure the group/channel assistant, and toggle **Private Secret links** (`privateSecrets`, off by default; Secret values are never sent to Mattermost-compatible channels). **k9w cluster admins** and super-admins can toggle the cluster's switch, edit rules, severity, thresholds, namespace filters, default repeat interval and hourly cap, and send a test message (<kbd>t</kbd>). Super-admins can also view and unpair users' personal chat pairings from **Admin > Users**. Full walkthrough and Helm examples: [Chat Alerts Setup](Chat-Alerts-Setup).
- **Alerts sections for the Alertmanager engine** (in the same tab): **Sources** (receiver status, token list, copyable Prometheus, vmalert and amtool snippets; super-admin), **Rules**, **Routing** (route tree, receivers, inhibit rules, time intervals as a form or YAML, import and export, test labels against the saved configuration), **Silences** and **History** (7 days, up to 2000 events per cluster). Helm can lock individual top-level YAML sections or the receiver bindings. Details in [Alertmanager](Alertmanager).
- In a cluster, allow egress to remote API servers with `networkPolicy.egressToClusters` and to metrics sources with `networkPolicy.metrics`.

| Key | Action |
|---|---|
| <kbd>Enter</kbd> | Open cluster |
| <kbd>a</kbd> | Add remote cluster (super-admin) |
| <kbd>e</kbd> | Edit cluster modal (General tab) |
| <kbd>m</kbd> | Edit > General tab (Label & colour) |
| <kbd>x</kbd> | Edit > Access tab |
| <kbd>y</kbd> | Edit > Access tab (RBAC YAML) |
| <kbd>p</kbd> | Edit > Metrics source tab |
| <kbd>Shift-r</kbd> | Edit > General tab (per-cluster Right-sizing switch, super-admin) |
| <kbd>n</kbd> | Edit > Alerts tab |
| <kbd>t</kbd> | Test connection |
| <kbd>Ctrl-d</kbd> | Delete remote cluster (super-admin) |
| <kbd>i</kbd> | Columns legend |

## 3. Security

Session timeouts, the `groups` allowlist, and **Record Secret history** (<kbd>h</kbd>, under `OBJECT CHANGE HISTORY` in the same <kbd>j</kbd>/<kbd>k</kbd> list). **Record Secret history** is off by default, applies immediately across replicas without a restart (super-admin, step-up), and records only which keys changed (never values); in a cluster it also requires `history.secrets=true`.

## 4. Server

Feature switches, display `timezone`, and network settings (`listen`, `external-url`, `trusted-proxies`, `log-level`). In local mode a save with network changes restarts k9w in the process (confirm within 60 seconds or rolled back). Inside a cluster, runtime-safe switches, `exec-idle-timeout`, `log-level`, and `timezone` apply live via Secret `k9w-settings`.

Under **State**, a super-admin can change `state-read-timeout` (default `20s`) and `state-unreadable-after` (default `2m`). The first limits each restore check. The second controls how long failed polls can continue before k9w pauses new requests. Both apply live in a cluster. Writes always require a fresh successful keys read.

Locked out in local mode:

```sh
k9w settings reset --users-file ~/.config/k9w/users.json
```

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/admin-security.png" alt="Admin console: Security section"><br>
<em>Security (local mode)</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/admin-server.png" alt="Admin console: Server section"><br>
<em>Server (local mode)</em>
</td>
</tr>
</table>

## 5. AI

Switch-first layout (**AI assistant** switch first, then providers, models, shared keys, allowed groups, limits and usage; per-cluster metrics sources and per-cluster model access live in Admin > Clusters). With the switch turned on but not saved yet, clicking **`<Add provider>`** saves the switch (k9w may restart) and then adds a provider row. Option help sits behind `ⓘ` tips (hover, focus, tap). A configuration saved here replaces the `--ai-config` file until you reset it. See [AI Assistant](AI-Assistant).

<p align="center">
<img src="images/ai-providers.png" alt="Admin console: AI section" width="800"><br>
<em>AI providers and models (test provider).</em>
</p>

## 6. Backup

<p align="center">
<img src="images/backup.webp" alt="Scheduled backup settings for object storage" width="960"><br>
<em>Check the endpoint, bucket and retention before enabling scheduled backups.</em>
</p>

Built on the Settings layout (matching Security): uppercase sections (`BACKUP`, `RESTORE`, `SCHEDULED BACKUPS`, `BUCKET BACKUPS`, `OBJECT STORAGE`), a single <kbd>j</kbd>/<kbd>k</kbd> cursor, small row action icons, inline object-storage rows and one `<s> Save` / `<d> Discard` bar.

- Export (<kbd>e</kbd>), import and restore (<kbd>i</kbd>), run a scheduled backup now (<kbd>n</kbd>), refresh bucket backups (<kbd>r</kbd>) or jump to object-storage settings (<kbd>c</kbd>).
- In local mode, object-storage rows are editable inline with a **Test** action (<kbd>t</kbd>); in a cluster they are read-only and include a copyable **Helm values** snippet. See [Backup and Restore](Backup-and-Restore).

## 7. Statistics

Charts for 24 hours (<kbd>d</kbd>), 7 days (<kbd>w</kbd>) or 30 days (<kbd>m</kbd>), with <kbd>r</kbd> to refresh (timestamps follow the configured `timezone` with a UTC toggle): assistant questions, tokens and estimated cost, turn times and errors, logins, active sessions, audited actions, refused requests and time of use per user. Only counts and durations are kept here, for 90 days.

- **Users**: one row per account with use, tokens, sign-ins, actions and refusals; <kbd>Enter</kbd> opens its page with charts and a timeline.
- **Refused**: what k9w refused in the last 30 days, with user, time, address or chat, object and reason. A super-admin also reads the refused question; **Admin > AI > Guardrails > Question log** sets which are kept (`refused only`, `all questions`, `off`). Reads are audited, and users are told in the assistant.

- **Security events** (super-admin): counts likely attacks and deliberate sabotage — failed sign-ins and 2FA, lockouts, overreach and refusals (excluding ordinary cluster read refusals), abnormal requests (CSRF, bad origin, dead session, refused WebSocket, malformed body), bursts of deletes and refused assistant requests — over time, by kind, top suspicious IPs and top suspicious users.
- An IP or user crossing a threshold (in 10 minutes, or 10 destructive actions in 5 minutes) is highlighted in red and writes one `suspected_attack` audit line (and notifies a linked Telegram group or configured Mattermost-compatible channel if its Suspected attack rule is enabled). Nothing is automatically blocked. Clicking an IP or user row opens the Audit log filtered to it.

## 8. Audit log

Filter by user, action, outcome, or client IP (when opened from Statistics); search; `Enter` shows an event in full. The log always goes to standard output too. Without a volume (`audit.persistence`), a pod keeps only the latest 5000 events in memory, and with several replicas you see the events of the one that answered.

- `write_start` is written before a change is sent; the line of the outcome has the same `op`. One without the other means the outcome is unknown: check the object.
- Reads (`object_read`, with `audit.reads` in Helm) are not on this page. They go to standard output and the webhook.

<p align="center">
<img src="images/admin-audit.png" alt="Admin console: audit log" width="800"><br>
<em>The audit log with its user, action and outcome filters.</em>
</p>

---

<div align="center">

[← Chat Alerts Setup](Chat-Alerts-Setup) &nbsp;|&nbsp; [Backup and Restore →](Backup-and-Restore)

</div>
