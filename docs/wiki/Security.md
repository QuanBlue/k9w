# Security

> The safe defaults, the controls and their limits, and how to report a vulnerability.

**On this page:** [Reporting a vulnerability](#reporting-a-vulnerability) · [Safe defaults](#safe-defaults) · [Controls](#controls) · [Threat model in brief](#threat-model-in-brief) · [What you must do](#what-you-must-do) · [Known limits](#known-limits) · [Not verified yet](#not-verified-yet) · [Verify what you run](#verify-what-you-run)

k9w is designed to run read-only by default, with mandatory two-factor authentication (TOTP or passkeys), Kubernetes RBAC impersonation, sealed sessions, and no external database or telemetry. This page summarizes [docs/security.md](https://github.com/QuanBlue/k9w/blob/master/docs/security.md), which describes the full threat model, every control and its limits. See also [Users, Roles and Access](Users-Roles-and-Access), [Admin Console](Admin-Console) and [Installation](Installation).

> [!WARNING]
> k9w can read Secrets and open shells. It has had **no independent security review or penetration test**.

## Reporting a vulnerability

> [!IMPORTANT]
> Report **privately**; do not open a public issue.

Go to the repository's **Security** tab, choose **Report a vulnerability**, and include the affected version or commit, steps to reproduce and the impact. See [SECURITY.md](https://github.com/QuanBlue/k9w/blob/master/SECURITY.md).

Fixes go to the default branch (and `edge`) and the next release; older releases are not patched.

## Safe defaults

| Capability | Default |
|---|---|
| Writes | Off (read-only) |
| Shell | Off |
| Debug containers (ephemeral & copy pod) | Off (`feature-debug` / `features.debug`; also needs `feature-exec`) |
| Node debug | Off (per cluster in Admin > Clusters > Edit > Debug, Helm `debug.clusters` / `debug.node.enabled`; also needs `feature-debug` and `feature-exec`; admin / cluster-admin only) |
| Secret values | Masked on the server |
| Port forwarding | Off |
| AI assistant | Off |
| Right-sizing | Off (per-cluster runtime switch in Admin > Clusters > General; `rightsizing.enabled`) |
| Alerts (Telegram & Mattermost-compatible) | Off (per cluster; `alerts.enabled` sets primary default; `privateSecrets` off by default) |
| Secret change history | Off (`history.secrets=true` and Admin > Security switch; values never stored) |
| Two-factor | Required when login is on |

<p align="center">
<img src="images/secret-masked.png" alt="Secret YAML with masked values" width="800"><br>
<em>Secret values stay masked when reveal is off.</em>
</p>

## Controls

- **Accounts:** argon2id passwords, TOTP or passkeys, waits after failed sign-ins.
- **Sessions:** sealed `HttpOnly`, `Secure`, `SameSite=Strict` cookies, idle and absolute timeouts.
- **Requests:** CSRF token, exact `Origin` check for the WebSocket, `Host` check, strict Content Security Policy.
- **Step-up:** a fresh second factor for writes, shells, reveals, port forwards and admin changes.
- **Authorisation:** impersonation of one fixed user `k9w:install:<name>` with the groups of the access table; Kubernetes RBAC decides. k9w adds its own refusals (feature flags, protected namespaces).
- **Self-protection:** k9w's own namespace or objects — including **k9w's own Secrets** (`k9w-users`, `k9w-keys`, `k9w-clusters`, `k9w-ai`, `k9w-alerts`, `k9w-rightsizing`, `k9w-security`, `k9w-security-images`, `k9w-history-*`, `k9w-conv-*`, and any existing Secrets mounted by the chart in `objects` mode) — are **never readable by non-super-admins** through k9w, in both `namespace` and `objects` protection modes, across reads, lists, watches, reveal, XRay, object change history (k9w's own objects have no history and history requests for protected Secrets are refused before reaching the API server) and the AI assistant. User records and `settings.json` carry an integrity MAC.
- **Sealed write-only secrets:** remote cluster credentials, AI provider keys, **per-cluster metrics source credentials** (bound with AAD to the cluster and server fingerprint, cleared if the server changes) and **per-cluster Telegram and Mattermost-compatible bot tokens** (sealed with separate cluster-bound AADs, or mounted from `alerts.telegram.*` / `alerts.mattermostCompatible.*`) are encrypted with AES-256-GCM, write-only (never returned by the API or written to logs, errors or audit), and require `k9w:super-admin` plus two-factor step-up to change.
- **Metrics isolation and per-cluster AI policy:** remote `*.svc` metrics URLs route through the target cluster's API server (`services/proxy`, `authType: none`, strict sub-path validation rejecting dot segments and percent-encoding, super-admin + step-up only, least-privilege `k9w-metrics-proxy` Role); direct URLs pass `netguard`. Shared monitoring servers use a fail-closed PromQL parser to inject the cluster's label `filter` into every query (including raw PromQL) and refuse widening matchers. Per-cluster AI policies (`all`, `selected`, `off`) fail closed on unreadable or corrupt store records across web chat, open conversations, proposals and Telegram.
- **Secret history policy:** object change history (`history.enabled`, on by default for k9w's own cluster) grants k9w's ServiceAccount `list` and `watch` on tracked non-Secret kinds only. **Secrets are not recorded by default:** enabling Secret history requires both `history.secrets=true` in the chart and **Record Secret history** turned on in Admin > Security (super-admin, step-up). Even when on, **Secret values are never stored** — only key names and a keyed truncated HMAC-SHA256 per key — Helm release and ServiceAccount token Secrets are skipped, and Secrets cannot be restored.
- **Security events (`suspected_attack`):** Admin > Statistics counts likely attacks and deliberate sabotage (credential guessing, probing/overreach, abnormal requests, mass deletes and AI misuse). Crossing a threshold (in 10 minutes, or 10 destructive actions in 5 minutes) flags the IP or user in red and writes one `suspected_attack` audit entry (once per window across replicas). It marks and audits only — nothing is automatically blocked — and can alert a linked Telegram group when its Suspected attack rule is enabled.
- **Debug containers:** off by default (`feature-debug` master switch); images are checked server-side strictly against the admin allowlist (`debug-images`), privileged `sysadmin` profile is off (`debug-sysadmin-profile`), node debug (off per cluster until enabled in Admin > Clusters > Edit > Debug) is restricted to cluster-wide `k9w:admin` and per-cluster `k9w:cluster-admin` by default and can be narrowed to cluster admins or super-admins only (`debug-node-role`), copy/node pods are deleted on exit and bounded by `activeDeadlineSeconds`, ephemeral containers cannot be removed (Kubernetes API), and the AI assistant and chat channels can never create debug containers or pods. See [Debug Containers](Debug-Containers).
- **Alerts receiver:** off by default; own port (9094) with no session or UI, only the two ingest routes, each with a per-cluster token (shown once, only the SHA-256 stored, audited, never the secret). API v2 takes a session or a `read`/`silence` token. Sessions see alerts within their namespace access, and cluster admins can also see alerts without a namespace. Each token grants its access for the entire cluster. Silences follow the editor and cluster admin rules. The network guard checks webhook URLs on save and delivery, and the chart uses `networkPolicy.alertWebhooks` for egress. See [Alertmanager](Alertmanager).
- **Audit:** logins, writes, reveals (including `via=telegram`), shells, debug sessions (`debug_start`/`debug_end`), port forwards, `suspected_attack` signals, Telegram questions/pairings/security notices/OTP/Secret requests/changes, metrics source changes and admin changes, on standard output. Pair codes, OTPs, link tokens, bot tokens and Secret values are never logged or audited.
- **Reads and interrupted changes:** `audit.reads` records who listed or opened what (off by default; users are told in Profile > Activity). A read that the cluster refuses is always recorded. A `write_start` line comes before each change, so one cut off by a dying pod is visible. Content and filters are never logged.
- **Account security notices & Mattermost-compatible Secret rule:** paired accounts receive private Telegram and/or Mattermost-compatible notices for new-browser sign-ins, credential/factor changes, lockouts, chat app pair/unpair and admin account changes (strictly to the paired private chat of the current account ID, never to cluster channels, independent of cluster alert switches and TOTP, without admin IPs or links/buttons). On Mattermost-compatible platforms where the bot owner can read a log of everything the bot sent, **k9w never sends Secret values to chat** — `secret` always uses a one-time browser link only. CLI `k9w user …` commands run in another process and send no notice.
- **No telemetry.** Besides your API servers, k9w calls only what you configure: AI providers, Prometheus/VictoriaMetrics metrics sources, `api.telegram.org` (outbound long polling only, when alerts are enabled), your configured Mattermost-compatible server/bot gateway (outbound HTTPS/WebSocket only, silent in unconfigured channels), audit webhook, object storage and kubelets.

<p align="center">
<img src="images/step-up.png" alt="Two-factor step-up dialog before opening a shell" width="800"><br>
<em>Step-up: opening a shell asks for a fresh code.</em>
</p>

## Threat model in brief

Protected against: unauthenticated clients, malicious web pages (CSRF, cross-site WebSocket, DNS rebinding), password guessing and phishing (with passkeys).

Out of scope: a compromised browser or machine, a malicious cluster administrator, a compromised API server or unencrypted etcd, denial of service by many connections, and what a model provider does with the data.

## What you must do

- Put k9w behind TLS, on a **dedicated host**, and set `trustedProxies`.
- Treat the release namespace like `kube-system`: it is a cluster-admin boundary.
- Turn on [encryption at rest](https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data/) for Secrets and limit who can read k9w's Secrets.
- Use a strict NetworkPolicy; the default does not restrict egress addresses.
- Enforce Pod Security admission where editors can create pods.
- Do not bind anything to `system:authenticated` that you would not give every k9w user.
- Send the audit log to a store the k9w operator cannot edit.

## Known limits

- Only core `v1` Secrets are masked. ConfigMaps, pod `env` literals, logs and shells show what they hold.
- Whoever has a port-forward link can use that pod port until the forward ends.
- In shared-identity mode, k9w alone enforces roles.
- With `rbac.editorSecrets=all`, only k9w keeps editors from its own Secrets.
- Setting `history.secrets=true` or `alerts.certificateExpiry=true` widens k9w's ServiceAccount to read Secrets cluster-wide.
- With Telegram alerts on, alert messages and group assistant answers leave the network to Telegram; any member of a linked group can ask questions under that cluster's group identity (read-only, never reads Secrets, but pod logs or plain env vars may contain sensitive text).
- Redaction for the AI assistant is best effort.

## Not verified yet

Managed Kubernetes services, replicas under load, proxies other than Envoy Gateway, real passkey hardware, real AI providers, scheduled backups against AWS S3, R2 and GCS ([full list](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#not-implemented-or-not-verified-yet)).

## Verify what you run

Images, the chart and the downloadable program are signed with cosign (keyless): [image](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#verify-the-image), [chart](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#verify-the-chart), [program](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#verify-the-program).

---

<div align="center">

[← Users, Roles and Access](Users-Roles-and-Access) &nbsp;|&nbsp; [Development →](Development)

</div>
