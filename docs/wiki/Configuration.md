# Configuration

> The chart values, flags and environment variables that people change most.

**On this page:** [Address](#address) · [Features (all safe by default)](#features-all-safe-by-default) · [Debug containers (debug)](#debug-containers-debug) · [Terminal limits](#terminal-limits) · [Sign-in (auth)](#sign-in-auth) · [RBAC and protection](#rbac-and-protection) · [AI](#ai) · [Right-sizing (rightsizing)](#right-sizing-rightsizing) · [Traffic map (trafficMap)](#traffic-map-trafficmap) · [Object change history (history)](#object-change-history-history) · [Chat alerts (alerts)](#chat-alerts-alerts) · [NetworkPolicy](#networkpolicy) · [Backup (backup.objectStorage)](#backup-backupobjectstorage) · [Statistics, metrics and volume usage](#statistics-metrics-and-volume-usage) · [Audit log](#audit-log) · [Running outside Helm](#running-outside-helm)

This page lists the settings people change most. The full lists are the [chart README](https://github.com/QuanBlue/k9w/blob/master/deploy/helm/k9w/README.md), [values.yaml](https://github.com/QuanBlue/k9w/blob/master/deploy/helm/k9w/values.yaml), the [values table](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#values) and `k9w serve -h`. To see which settings live in Helm versus the Admin Console, which ones lock or override each other, and what `helm upgrade` changes, see [Where each setting lives](Configuration-Sources).

> [!NOTE]
> Unknown chart keys are refused.

## Address

| Value | Default | Purpose |
|---|---|---|
| `ingress.host`, `ingress.path` | `""` | Domain and optional sub path |
| `externalURL` | `""` | Only without an Ingress or HTTPRoute |
| `trustedProxies` | `[]` | Proxy addresses whose `X-Forwarded-For` is trusted |

## Features (all safe by default)

| Value | Default | Flag | Purpose |
|---|---|---|---|
| `features.readOnly` | `true` | `--read-only=false` | Allow edit, delete, scale, restart, drain and more |
| `features.exec` | `false` | `--feature-exec` | Shell into containers |
| `features.debug` | `false` | `--feature-debug` | Master switch for debug containers (`Shift-d`; ephemeral, copy pod, and node; also needs `features.exec`; see [Debug Containers](Debug-Containers)) |
| `features.secretReveal` | `false` | `--feature-secret-reveal` | Show Secret and Helm values |
| `features.portForward` | `false` | `--feature-port-forward` | Port forwarding; set `portForwardOrigin` to a separate host |
| `ai.enabled` | `false` | `--feature-ai` | The AI assistant |
| `rightsizing.enabled` | `false` | `--rightsizing` | Right-sizing and sizing report (default of the runtime switch in Admin > Clusters) |
| `alerts.enabled` | `false` | `--alerts` | Primary cluster's default alerts switch (Telegram / Mattermost-compatible), primary alert RBAC and Telegram egress |
| `alerts.sendResolved` | `false` | `--alerts-send-resolved` | Chat message when an alert resolves, for every cluster (`false`: each cluster's **Resolved messages** switch, off by default). `sendResolved` of a channel in `alerts.telegram.clusters.<id>` or `alerts.mattermostCompatible.clusters.<id>` wins |
| `timezone` | `""` | `--timezone` | Display IANA timezone across Statistics, Audit log, Alerts, History, Backup and Logs |

A disabled feature is refused by the server, not only hidden.

<p align="center">
<img src="images/admin-server.png" alt="Server settings with the feature switches" width="800"><br>
<em>The feature switches in Admin &gt; Server (local mode; read-only in a cluster).</em>
</p>

## Debug containers (`debug`)

All debug modes require `features.exec` (`--feature-exec`), global `features.debug` (`--feature-debug`), and the cluster's own Debug switch in **Admin > Clusters > Edit > Debug** (switch-first layout with a dropdown of the cluster's namespaces for **Node debug namespace**; all off by default). Global settings (`feature-debug`, `debug-images`, `debug-sysadmin-profile`, `debug-node-role`, `debug-pod-ttl`) live under **Admin > Server > Debug** alongside a read-only **Sweeper** status block; per-cluster switches (`enabled`, `node.enabled`, `node.namespace`) live in **Admin > Clusters > Edit > Debug** (or `debug.clusters`). See [Debug Containers](Debug-Containers).

| Helm value | Setting / UI | Flag / Env | Default | Purpose |
|---|---|---|---|---|
| `features.debug` | `feature-debug` (Admin > Server > Debug) | `--feature-debug` / `K9W_FEATURE_DEBUG` | `false` | Global master switch for debug containers (`Shift-d`); when off, debug is off on every cluster; adds `pods/ephemeralcontainers` to `<release>-edit` on the primary cluster |
| `debug.images` | `debug-images` (Admin > Server > Debug) | `--debug-images` / `K9W_DEBUG_IMAGES` | `busybox:1.36` ("basic shell tools"), `nicolaka/netshoot:v0.13` ("network troubleshooting"), `alpine:3.21` ("apk package manager") | Ordered OCI image allowlist — users may pick only from this list (`{image, description}` objects, or plain strings / legacy comma list; first row is the default; max 32, no duplicates). Uses the target pod's `imagePullSecrets` (node debug pods have none); mirror images to an internal registry in air-gapped clusters |
| `debug.sysadminProfile` | `debug-sysadmin-profile` (Admin > Server > Debug) | `--debug-sysadmin-profile` / `K9W_DEBUG_SYSADMIN_PROFILE` | `false` | Offer the privileged `sysadmin` kubectl profile |
| `debug.nodeRole` | `debug-node-role` (Admin > Server > Debug) | `--debug-node-role` / `K9W_DEBUG_NODE_ROLE` | `admin` | Who may run node debug: `admin`, `cluster-admin` or `super-admin` |
| `debug.podTTL` | `debug-pod-ttl` (Admin > Server > Debug) | `--debug-pod-ttl` / `K9W_DEBUG_POD_TTL` | `1h` | `activeDeadlineSeconds` TTL for copy/node debug pods (`5m`–`24h`) |
| `debug.clusters.<id>` | Admin > Clusters > Edit > Debug | `--debug-clusters` / `K9W_DEBUG_CLUSTERS` | primary `{enabled: true, node: {enabled: false, namespace: "default"}}`; added clusters `{enabled: false, …}` | Per-cluster debug defaults (`default` or remote cluster id); console overrides in Admin > Clusters > Edit > Debug win per cluster |
| `debug.node.enabled` | *(primary cluster default)* | `--debug-node-enabled` / `K9W_DEBUG_NODE_ENABLED` | `false` | Primary cluster (`default`) deployment default for node debug pods (admin / cluster-admin only; overridden by `debug.clusters.default.node` or Admin > Clusters > Edit > Debug) |
| `debug.node.namespace` | *(primary cluster default)* | `--debug-node-namespace` / `K9W_DEBUG_NODE_NAMESPACE` | `default` | Primary cluster (`default`) deployment default namespace for node debug pods (DNS-1123 label) |
| `debug.sweeper.enabled` | *(read-only in Admin > Server > Debug)* | `--debug-sweeper` / `K9W_DEBUG_SWEEPER` | `false` | Deployment-only: delete finished or expired (`> 2×podTTL`) pods carrying both `k9w.io/debug` and `app.kubernetes.io/managed-by=k9w` every 10 min |

## Terminal limits

| Helm value | Flag | Default | Range |
|---|---|---|---|
| `terminal.maxSessions` | `--terminal-max-sessions` | 8 | 1–32 running sessions per user per replica, across browser tabs |
| `terminal.fileMaxBytes` | `--terminal-file-max-bytes` | 20971520 (20 MiB) | 1048576–1073741824 (1 MiB–1 GiB) per upload or download |

Shell and debug sessions share these limits. Check the ingress body size and request timeout before raising the transfer limit. See [terminal controls](Keybindings#terminal-tabs-term).

## Sign-in (`auth`)

| Value | Default |
|---|---|
| `auth.groups` | `[k9w:viewer, k9w:editor, k9w:super-admin]` (the allowlist) |
| `auth.sessionIdleTimeout` | `30m` |
| `auth.sessionAbsoluteTimeout` | `12h` (maximum) |
| `auth.totpIssuer` | `k9w` |

> [!NOTE]
> Two-factor is always required with login on and cannot be turned off.

<p align="center">
<img src="images/admin-security.png" alt="Security settings with session timeouts and groups" width="800"><br>
<em>Session timeouts and the group allowlist in Admin &gt; Security.</em>
</p>

## RBAC and protection

| Value | Default | Purpose |
|---|---|---|
| `rbac.createDefaultBindings` | `true` | Create the bindings for the built-in groups |
| `rbac.namespaces` | `[]` | Where editors may write. Empty: editors only read |
| `rbac.editorClusterWide` | `false` | Editors write in every namespace |
| `rbac.editorSecrets` | `none` | `namespaces` or `all`: editors may read Secrets, never write. See [Editors and Secrets](Users-Roles-and-Access#editors-and-secrets) |
| `rbac.accessNamespaces` | `[]` | Namespaces for per-namespace access rows (list of names, or `"all-existing"` alone/in the list to discover existing namespaces via Helm `lookup` at install/upgrade time, excluding `kube-system`, `kube-public`, `kube-node-lease` and the release namespace; never a wildcard) |
| `rbac.viewNodes` | `false` | Viewers, editors and the Telegram group may read nodes and node metrics (the Kubernetes `view` role has none) |
| `rbac.nodeHealth` | `true` | Node columns of the primary cluster in Admin > Clusters |
| `protectedNamespaces` | `[]` | Extra namespaces only `k9w:super-admin` may see |
| `protect.releaseNamespace` | `auto` | How k9w's own namespace is protected |

### `protect.releaseNamespace`

| Value | Effect |
|---|---|
| `namespace` | The whole release namespace is hidden from everyone but `k9w:super-admin` |
| `objects` | For a namespace shared with other software. It is listed and readable but read-only; only k9w's own objects are hidden |
| `auto` | `namespace` when the namespace is named like the release or `k9w`, otherwise `objects` |

> [!WARNING]
> Where editors can write, enforce Pod Security admission: an editor may create pods and use exec.

## AI

The simplest way is `ai.enabled=true`, then configure it in [Admin console > AI](Admin-Console). You can also give `ai.config` (providers, models and optional `apiKey`) or `ai.existingSecret`. Keys never go into the ConfigMap. Metrics history comes from each cluster's **Metrics source** in Admin > Clusters (`p`) or `metrics.clusters` in Helm; per-cluster enabled models can be narrowed in Admin > Clusters > **General**. See [AI Assistant](AI-Assistant).

## Right-sizing (`rightsizing`)

Off by default. A super-admin can switch right-sizing on or off per cluster at runtime in Admin > Clusters (**General** tab) without a restart; that per-cluster switch overrides `rightsizing.enabled`.

| Value | Default | Flag | Purpose |
|---|---|---|---|
| `rightsizing.enabled` | `false` | `--rightsizing` | Default of the runtime switch, and whether the chart renders the pod-metrics ClusterRole for metrics-server sampling (a Prometheus or VictoriaMetrics source needs none) |
| `rightsizing.sampleInterval` | `1m` | `--rightsizing-sample-interval` | Metrics-server sampling interval (`30s` to `10m`) when no Prometheus/VictoriaMetrics is set |
| `rightsizing.retentionDays` | `30` | `--rightsizing-retention-days` | Days of metrics-server samples kept in `k9w-rightsizing` (`1` to `30`) |

Configure a per-cluster Prometheus or VictoriaMetrics source declaratively in Helm (`metrics.clusters`, rendered to ConfigMap/Secret and loaded with `--metrics-config` / `K9W_METRICS_CONFIG`, with tokens/passwords in `auth.secret`, `metrics.secrets`, `metrics.existingSecrets` or `auth.existingSecret`) or live in Admin > Clusters (`p`); if `networkPolicy.enabled` is true, allow egress with `networkPolicy.metrics`. Legacy `ai.metrics.prometheus` and `networkPolicy.prometheus` remain supported for the primary cluster with deprecation notices until migrated.

## Traffic map (`trafficMap`)

Off by default; a super-admin can also switch it per cluster in **Admin > Clusters > Edit > General**. It needs a metrics source. Full guide: [Traffic Map](Traffic-Map).

| Value | Default | Meaning |
|---|---|---|
| `trafficMap.enabled` | `false` | Turns the map on for every cluster (`--traffic-map`, `K9W_TRAFFIC_MAP`); `true` locks the switch in the console |
| `trafficMap.source` | `auto` | `auto`, `otel` or `obi` (`--traffic-map-source`, `K9W_TRAFFIC_MAP_SOURCE`) |
| `trafficMap.obi.enabled` | `false` | Installs OBI (eBPF), one pod per node; read the [security notes](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#traffic-map) first |
| `trafficMap.obi.serviceMonitor.enabled` | `false` | Creates a ServiceMonitor so that a Prometheus Operator scrapes OBI by itself. Set `.labels` to what your Prometheus selects |

## Object change history (`history`)

On by default for k9w's own cluster (remote clusters have no history). Sealed in Secrets `k9w-history-0`…`7`.

| Value | Default | Flag | Purpose |
|---|---|---|---|
| `history.enabled` | `true` | `--history` | Record object changes through k9w and from cluster-wide watches (`list`/`watch` on tracked non-Secret kinds) |
| `history.secrets` | `false` | — | Grants k9w's ServiceAccount `list`/`watch` on Secrets cluster-wide; also requires **Record Secret history** turned on in Admin > Security (off by default; values are never stored) |
| `history.retentionDays` | `30` | `--history-retention-days` | Days to retain versions (`1` to `365`) |
| `history.maxVersions` | `50` | `--history-max-versions` | Maximum versions kept per object (`2` to `500`) |

> [!WARNING]
> Setting `history.secrets=true` lets k9w's ServiceAccount token read every Secret in the cluster, even while **Record Secret history** is off in the console.

## Chat alerts (`alerts`)

Configured per cluster in **Admin > Clusters > Edit > Alerts** (`n`) — with an **Alerts** switch and a **Channels** list supporting many **Telegram** and **Mattermost-compatible** (API v4) channels per cluster (including several of the same type) — or declaratively in Helm for each cluster's primary Telegram and Mattermost-compatible channel. Legacy `delivery` (`alerts.mattermostCompatible.clusters.<id>.delivery`) applies to unmigrated/default settings and is superseded by per-channel on/off switches once channels are saved in the console. For step-by-step setup, verified Helm examples, legacy Telegram key migration, DM-only mode and troubleshooting, see [Chat Alerts Setup](Chat-Alerts-Setup).

| Value | Default | Flag | Purpose |
|---|---|---|---|
| `alerts.enabled` | `false` | `--alerts` | Default of the primary cluster's switch (console switch overrides; remote clusters default off), primary alert RBAC and Telegram egress |
| `alerts.sendResolved` | `false` | `--alerts-send-resolved` | Chat message when an alert resolves, for every cluster (`false`: each cluster's **Resolved messages** switch, off by default). `sendResolved` of a channel in `alerts.telegram.clusters.<id>` or `alerts.mattermostCompatible.clusters.<id>` wins |
| `alerts.telegram.clusters`, `existingSecrets` | `{}` / `""` | `--alerts-telegram-tokens-dir`, `--alerts-config` | Per-cluster Telegram bot tokens (`token` / `existingSecret` / `existingSecrets`) and optional declarative `chatId` (wins over `/link`; legacy keys still work for upgrades) |
| `alerts.telegram.pollTimeout` | `30s` | `--alerts-telegram-poll-timeout` | Telegram `getUpdates` long-poll timeout (`1s` to `50s`) |
| `alerts.mattermostCompatible.clusters`, `existingSecrets` | `{}` / `""` | `--alerts-config`, `--alerts-mattermost-tokens-dir` | Per-cluster Mattermost-compatible targets (`apiUrl`, optional `wsUrl`, optional `channelId`, optional `delivery`) and bot tokens (`token` / `existingSecret` / `existingSecrets`); deprecated alias `alerts.mattermost.*` |
| `alerts.mattermostCompatible.requestsPerMinute`, `burst`, `postsPerMinute` | `60` / `10` / `20` | `--alerts-mattermost-requests-per-minute`, `--alerts-mattermost-burst`, `--alerts-mattermost-posts-per-minute` | Per-bot-token REST (`1`–`600`), burst (`1`–`100`) and new-post (`1`–`300`) limits |
| `alerts.mattermostCompatible.editInterval`, `suspendDuration` | `10s` / `15m` | `--alerts-mattermost-edit-interval`, `--alerts-mattermost-suspend-duration` | Progress edit interval (`1s`–`5m`) and pause after 3× HTTP 429 in 5m or suspension (`1m`–`24h`) |
| `alerts.rateLimit.questionsPerHour` | `20` | `--alerts-questions-per-hour` | Group/channel assistant limit per hour (`1` to `1000`) |
| `alerts.rateLimit.questionsPerUserPerMinute` | `5` | `--alerts-questions-per-user-minute` | Group/channel assistant limit per chat user per minute (`1` to `100`) |
| `alerts.publicURL` | `""` | `--alerts-public-url` | Base URL for links in chat messages (empty: `externalURL`) |
| `alerts.certificateExpiry` | `false` | — | Grants k9w's ServiceAccount `list` on Secrets cluster-wide to check TLS certificate expiry dates |

Per-cluster **Private Secret links** (`privateSecrets`, off by default) is toggled live by a `k9w:super-admin` in Admin > Clusters → Alerts and also requires `features.secretReveal` (`--feature-secret-reveal`) to redeem links.

## Alerts receiver (`alerts.receiver`, `ingress.alertsReceiver`)

Receives alerts from Prometheus and vmalert as Alertmanager does. Off by default. Full guide: [Alertmanager](Alertmanager).

| Value | Default | Meaning |
|---|---|---|
| `alerts.receiver.enabled` | `false` | Listens on its own port (flag `--alerts-listen`, env `K9W_ALERTS_LISTEN`) and adds the container and Service port |
| `alerts.receiver.port` | `9094` | 1024 to 65535, not 8080 |
| `alerts.receiver.from` | `[]` | NetworkPolicy sources of that port; empty: namespaces labelled `k9w.io/alerts-sender=true` |
| `ingress.alertsReceiver.enabled` | `false` | Also serves the two ingest routes on the web port (flag `--alerts-ingest-on-main`, env `K9W_ALERTS_INGEST_ON_MAIN`), for senders outside the cluster. Needs `alerts.receiver.enabled` |

Ingest, read and silence tokens are made per cluster in **Admin > Clusters > Edit > Alerts > Sources**. Edit the cluster’s routing in **Routing**. Helm values in `alerts.clusters.<id>.config` lock the top-level sections they set and `alerts.clusters.<id>.bindings` locks receiver bindings. Saves with different locked values return `409 helm_managed`.

## Declarative remote clusters (`clusters`)

| Value | Default | Flag | Purpose |
|---|---|---|---|
| `clusters.allowCidrs`, `denyCidrs` | `[]` | `--cluster-allow-cidrs`, `--cluster-deny-cidrs` | Allowed and refused remote Kubernetes API CIDR ranges |
| `clusters.remote` | `[]` | `--clusters-config` | Declarative remote clusters with optional `existingSecret`, per-cluster `access` rows, `label` and `color` (read-only in Admin > Clusters) |

## NetworkPolicy

By default (`networkPolicy.enabled: true`), the chart restricts egress ports only, not addresses; set `networkPolicy.strict=true` with explicit `to` rules for production.

| Value | Default | Purpose |
|---|---|---|
| `networkPolicy.metrics` | `enabled: false`, `ports: [9090, 8428]` | Egress to metrics sources set in the console. The ports of `metrics.clusters` URLs are open by themselves, except with `strict`, which requires this rule and its `to` |
| `networkPolicy.telegram` | `enabled: true`, `ports: [443]` | Egress to `api.telegram.org` (with `alerts.enabled`; `strict` requires `to`) |
| `networkPolicy.mattermostCompatible` | `enabled: false`, `ports: [443]` | Egress to a Mattermost-compatible chat server or bot gateway (opened when `enabled: true`, `to` is set, or any `alerts.mattermostCompatible.clusters` / `existingSecrets` entry is set; `strict` requires `to`; deprecated alias `networkPolicy.mattermost`) |
| `networkPolicy.alertWebhooks` | `enabled: false`, `ports: [443]` | Egress to routing webhooks. Strict mode requires `to`. Webhook URLs also pass the network guard. |
| `networkPolicy.egressToClusters` | `[]` | Egress CIDRs and ports for remote Kubernetes API servers |
| `networkPolicy.ai`, `networkPolicy.audit` | `enabled: false` | Egress to AI providers (the ports in `ai.config` are open by themselves, except with `strict`) and audit webhooks (per-cluster metrics sources use `networkPolicy.metrics`) |

## Backup (`backup.objectStorage`)

| Value | Default |
|---|---|
| `enabled` | `false` |
| `endpoint`, `bucket` | required when enabled |
| `prefix` | `k9w/` |
| `schedule` | `0 2 * * *` (UTC) |
| `keep` | `14` |
| `recipients` | age public keys, required when enabled |
| `credentials.existingSecret` or `webIdentity.roleArn` | one is required |

See [Backup and Restore](Backup-and-Restore).

## Statistics, metrics and volume usage

- **Statistics** of the admin console need no setting: they are kept for 90 days in the Secret `k9w-stats`.
- **CPU and memory** columns need metrics-server in the cluster.
- **Volume usage** (`USED`, `%USED`): `volumeStats.enabled=false` by default. It reads the kubelets with a token that can only list nodes and read `nodes/stats`.

## Audit log

Always on standard output. Optional: `audit.persistence.enabled` (a volume, one replica) and `audit.webhook.url` (https).

| Value | Default | Purpose |
|---|---|---|
| `audit.reads` | `off` | Record who listed or opened what: `objects` (YAML, describe, ...) or `all` (lists too). Reads the cluster refuses are always recorded |
| `audit.webhook.format` | `ndjson` | `loki` sends to `<loki>/loki/api/v1/push` |
| `audit.webhook.lokiTenant` | `""` | `X-Scope-OrgID` of a Loki with several tenants |
| `audit.webhook.allowHTTP` | `false` | Plain `http://`, for a receiver inside the cluster; not with a token |

Reads go to standard output and the webhook only, so keep them in a log system: a pod's log is deleted with the pod. [Loki example and sizes](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#loki).

## Running outside Helm

Main `serve` flags:

| Flag | Default |
|---|---|
| `--listen` | `127.0.0.1:8080` |
| `--external-url` | required outside dev mode; `https` unless loopback |
| `--kubeconfig`, `--users-file` | local mode |
| `--context` | current context |
| `--log-level` | `info` |

Most flags have a `K9W_*` environment variable; flags win.

<details>
<summary>Examples of environment variables</summary>

- `K9W_LISTEN`
- `K9W_EXTERNAL_URL`
- `K9W_USERS_FILE`
- `K9W_GROUPS`
- `K9W_READ_ONLY`
- `K9W_FEATURE_EXEC`
- `K9W_FEATURE_SECRET_REVEAL`
- `K9W_FEATURE_PORT_FORWARD`
- `K9W_FEATURE_AI`
- `K9W_AI_CONFIG`
- `K9W_HISTORY`, `K9W_HISTORY_RETENTION_DAYS`, `K9W_HISTORY_MAX_VERSIONS`
- `K9W_RIGHTSIZING`, `K9W_RIGHTSIZING_SAMPLE_INTERVAL`, `K9W_RIGHTSIZING_RETENTION_DAYS`
- `K9W_ALERTS`, `K9W_ALERTS_CONFIG`, `K9W_ALERTS_TELEGRAM_TOKEN_FILE`, `K9W_ALERTS_TELEGRAM_TOKENS_DIR`, `K9W_ALERTS_TELEGRAM_POLL_TIMEOUT`, `K9W_ALERTS_MATTERMOST_TOKENS_DIR`, `K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE`, `K9W_ALERTS_MATTERMOST_BURST`, `K9W_ALERTS_MATTERMOST_POSTS_PER_MINUTE`, `K9W_ALERTS_MATTERMOST_EDIT_INTERVAL`, `K9W_ALERTS_MATTERMOST_SUSPEND_DURATION`, `K9W_ALERTS_PUBLIC_URL`, `K9W_ALERTS_QUESTIONS_PER_HOUR`, `K9W_ALERTS_QUESTIONS_PER_USER_MINUTE`
- `K9W_TRUSTED_PROXIES`

</details>

In the chart, `extraEnv` refuses `K9W_*` names: use the values instead.

Commands: `k9w serve`, `user`, `cluster`, `settings`, `ai check`, `backup`, `restore`, `port-forward`, `version` ([reference](https://github.com/QuanBlue/k9w/blob/master/docs/configuration.md)).

---

<div align="center">

[← Installation](Installation) &nbsp;|&nbsp; [Keybindings →](Keybindings)

</div>
