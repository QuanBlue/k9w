# Admin Console

> Users, clusters, settings, backups, statistics and the audit log, in `:admin`.

**On this page:** [1. Users](#1-users) · [2. Clusters](#2-clusters) · [3. Security](#3-security) · [4. Server](#4-server) · [5. AI](#5-ai) · [6. Backup](#6-backup) · [7. Statistics](#7-statistics) · [8. Audit log](#8-audit-log)

Open it with `:admin` (or the Admin button). It exists in local and in-cluster mode, not in dev mode.

- Members of `k9w:super-admin` see all eight sections.
- A [k9w cluster admin](Users-Roles-and-Access#k9w-cluster-admin) sees Users, Clusters, Statistics and Audit log, limited to its clusters.

Number keys jump between sections, <kbd>Tab</kbd> moves between the sidebar and the content, <kbd>?</kbd> lists the keys.

> [!IMPORTANT]
> Changes need a second-factor verification from the last 5 minutes.

| # | Section | Local mode | In a cluster |
|---|---|---|---|
| 1 | Users | Full, groups included | Users; groups are read-only (from `auth.groups`) |
| 2 | Clusters | Full | Full |
| 3 | Security | Editable | Read-only (chart values) |
| 4 | Server | Editable | Read-only (chart values) |
| 5 | AI | Editable | Editable |
| 6 | Backup | Full | Export and restore; storage settings read-only |
| 7 | Statistics | Full | Full |
| 8 | Audit log | From `audit.jsonl` | From a volume, else recent events in memory |

## 1. Users

Add users (one-time enrollment link), edit groups, disable, reset password or 2FA, sign out, unlock, delete. `i` explains what each group can do. You cannot change your own account here.

<p align="center">
<img src="images/admin-users.png" alt="Admin console: users and groups" width="800"><br>
<em>Users, grouped by group, with 2FA state and status.</em>
</p>

## 2. Clusters

The primary cluster (`default`) and remote clusters. Shows status, version, nodes, CPU, memory and latency.

- Add with a pasted kubeconfig, a token or a client certificate. `exec` and `auth-provider` plugins are refused.
- Users switch clusters with `:ctx`.
- In a cluster, allow egress to remote API servers with `networkPolicy.egressToClusters`.

| Key | Action |
|---|---|
| <kbd>t</kbd> | Test |
| <kbd>x</kbd> | Access table |
| <kbd>y</kbd> | RBAC manifest |
| <kbd>m</kbd> | Label and colour |

## 3. Security

Session timeouts and the `groups` allowlist.

## 4. Server

Feature switches and network settings (`listen`, `external-url`, `trusted-proxies`, `log-level`). In local mode a save restarts k9w in the process. Network changes must be confirmed within 60 seconds or they are rolled back.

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

Providers, models, shared keys, allowed groups, limits, usage and the Prometheus connection. A configuration saved here replaces the `--ai-config` file until you reset it. See [AI Assistant](AI-Assistant).

<p align="center">
<img src="images/ai-providers.png" alt="Admin console: AI section" width="800"><br>
<em>AI providers and models (test provider).</em>
</p>

## 6. Backup

Export (`e`) and import (`i`) the whole state, and see or run scheduled backups. See [Backup and Restore](Backup-and-Restore).

## 7. Statistics

Charts for 24 hours, 7 or 30 days: assistant questions, tokens and estimated cost, turn times and errors, logins, active sessions, audited actions, refused requests and time of use per user. Only counts and durations are kept, never text, for 90 days.

## 8. Audit log

Filter by user, action and outcome; search; `Enter` shows an event in full. The log always goes to standard output too. Without a volume, a pod keeps only the latest 5000 events in memory, and with several replicas you see the events of the one that answered.

<p align="center">
<img src="images/admin-audit.png" alt="Admin console: audit log" width="800"><br>
<em>The audit log with its user, action and outcome filters.</em>
</p>

---

<div align="center">

[← AI Assistant](AI-Assistant) &nbsp;|&nbsp; [Backup and Restore →](Backup-and-Restore)

</div>
