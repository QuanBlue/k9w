# Configuration


Commands:

| Command | What it does |
|---|---|
| `k9w serve` | Run the web server |
| `k9w user` | Manage accounts: `add`, `link`, `list`, `passwd`, `disable`, `enable`, `reset-2fa`, `unlock`, `delete` |
| `k9w cluster` | Manage clusters from the command line: `list`, `add`, `delete`, `test`, `access`, `look`, `rbac` |
| `k9w settings show\|reset` | Print or remove the settings saved in the admin console (local mode) |
| `k9w ai check` | Send one small request to each configured model |
| `k9w backup`, `k9w restore` | Write an encrypted backup of the whole state, or replace the state with one ([deploy.md](deploy.md#backup-and-restore)). `k9w backup keygen` makes an age key, `k9w backup list` lists a bucket |
| `k9w port-forward` | On your own computer: the local end of a TCP port forward made in the web UI |
| `k9w version` | Print version information |

The mode follows from the flags: `--dev-kubeconfig` is dev mode, `--kubeconfig` with `--users-file` is local mode, and neither inside a pod is in-cluster mode. Main `serve` flags (`k9w serve -h` lists all of them):

| Flag | Default | Purpose |
|---|---|---|
| `--listen` | `127.0.0.1:8080` | Address to listen on (dev mode: `127.0.0.1` only) |
| `--external-url` | none | URL browsers use, may include a sub path; required outside dev mode; `https` unless loopback |
| `--context` | current | Kubeconfig context (dev and local mode) |
| `--groups` | the three built-in groups | Allowlist of groups k9w may impersonate |
| `--access-namespaces` | none | In-cluster: comma-separated namespaces allowed for per-namespace access-table impersonation (`K9W_ACCESS_NAMESPACES`, Helm `rbac.accessNamespaces`); used to warn in Admin > Clusters and build the Helm upgrade snippet |
| `--session-idle-timeout` | `30m` | End idle sessions (never above the absolute timeout) |
| `--session-absolute-timeout` | `12h` | End sessions this long after login |
| `--exec-idle-timeout` | `15m` | Close a shell with no input |
| `--exec-max-lifetime` | `4h` | Close a shell that has been open this long |
| `--terminal-max-sessions` | `8` | Terminals (shells and debug sessions) one user may have open at once across all browser tabs, on each replica, 1 to 32 (`K9W_TERMINAL_MAX_SESSIONS`; setting `terminal-max-sessions`, Helm `terminal.maxSessions`). `--max-shells-per-user` is a deprecated alias, used only when this is not set |
| `--terminal-file-max-bytes` | `20971520` | Largest file one terminal upload or download may move, 1 MiB to 1 GiB (`K9W_TERMINAL_FILE_MAX_BYTES`; setting `terminal-file-max-bytes`, Helm `terminal.fileMaxBytes`) |
| `--feature-debug` | `false` | Global master switch for debug containers: when off, debug is off on every cluster (`K9W_FEATURE_DEBUG`; also requires `--feature-exec`; runtime setting `feature-debug`, Helm `features.debug`). Per-cluster on/off switches live in **Admin > Clusters > Edit > Debug** or `--debug-clusters` |
| `--debug-images` | `busybox:1.36` ("basic shell tools"), `nicolaka/netshoot:v0.13` ("network troubleshooting"), `alpine:3.21` ("apk package manager") | OCI image allowlist offered in the debug dialog (users may pick only from this list): JSON array of `{"image","description"}` objects (at most 32 entries, no duplicates after `docker.io/library/` normalisation, optional description ≤ 80 printable chars; first entry is the default) or a legacy comma-separated list of image refs (`K9W_DEBUG_IMAGES`; setting `debug-images`, Helm `debug.images`). Debug containers use the target pod's `imagePullSecrets` (node debug pods have none); in air-gapped clusters, mirror the images into an internal registry and list the internal references |
| `--debug-sysadmin-profile` | `false` | Offer the privileged `sysadmin` kubectl debug profile (`K9W_DEBUG_SYSADMIN_PROFILE`; setting `debug-sysadmin-profile`, Helm `debug.sysadminProfile`) |
| `--debug-node-role` | `admin` | Who may run node debug: `admin` (default: cluster-wide `k9w:admin` and per-cluster `k9w:cluster-admin`), `cluster-admin` (only the cluster admins of that cluster, and super-admins with admin rights there) or `super-admin` (only super-admins with admin rights on that cluster) (`K9W_DEBUG_NODE_ROLE`; setting `debug-node-role`, Helm `debug.nodeRole`) |
| `--debug-node-enabled` | `false` | Primary cluster (`default`) deployment default for node debug pods (`K9W_DEBUG_NODE_ENABLED`; Helm `debug.node.enabled`). Per-cluster web overrides in **Admin > Clusters > Edit > Debug** and `--debug-clusters` win; old global web key `debug-node-enabled` is retired and migrated once on startup |
| `--debug-node-namespace` | `default` | Primary cluster (`default`) deployment default namespace for node debug pods (`K9W_DEBUG_NODE_NAMESPACE`; DNS-1123 label; Helm `debug.node.namespace`). Per-cluster web overrides in **Admin > Clusters > Edit > Debug** and `--debug-clusters` win; old global web key `debug-node-namespace` is retired and migrated once on startup |
| `--debug-clusters` | none | JSON map of per-cluster deployment defaults keyed by cluster id (`default` or remote id): `{"default":{"enabled":true,"node":{"enabled":true,"namespace":"ops"}},"prod":{"enabled":true}}` (`K9W_DEBUG_CLUSTERS`; Helm `debug.clusters`). Console overrides in **Admin > Clusters > Edit > Debug** win per cluster |
| `--debug-pod-ttl` | `1h` | `activeDeadlineSeconds` safety-net TTL for copy and node debug pods, `5m` to `24h` (`K9W_DEBUG_POD_TTL`; setting `debug-pod-ttl`, Helm `debug.podTTL`) |
| `--debug-sweeper` | `false` | Deployment-only (shown read-only in **Admin > Server > Debug** with last run, pods removed, total since start, and last error): every 10 min delete finished or expired (`> 2×TTL`) pods carrying both `k9w.io/debug` and `app.kubernetes.io/managed-by=k9w` using k9w's own ServiceAccount (`K9W_DEBUG_SWEEPER`; Helm `debug.sweeper.enabled`) |
| `--state-read-timeout` | `20s` | Allow 5s to 2m to read the keys for each restore check (`K9W_STATE_READ_TIMEOUT`) |
| `--state-unreadable-after` | `2m` | Pause new requests after continuous keys read failures, 30s to 15m and at least the read timeout (`K9W_STATE_UNREADABLE_AFTER`) |
| `--stream-recheck-interval` | `60s` | How often open shells, log follows and watches are checked against RBAC again |
| `--port-forward-origin` | none | Separate origin for the pages of port forwards, routed to the same server (`https`, no path; recommended with `--feature-port-forward`) |
| `--replicas` | `1` | In a cluster: how many replicas run; above 1 they learn of each other's sign-outs and settings and divide the per-minute limits. The chart sets it from `replicaCount` |
| `--audit-file` | none | In a cluster with one replica: also write the audit log to this file on a volume |
| `--audit-webhook-url` | none | Also post audit events to this `https` URL; `--audit-webhook-token-file`, `--audit-webhook-ca-file` |
| `--audit-webhook-format` | `ndjson` | `loki`: the URL is the push API of Grafana Loki (`https://<loki>/loki/api/v1/push`), with `--audit-webhook-loki-tenant` for its tenant. `--audit-webhook-allow-http` accepts plain `http`, without a token |
| `--audit-reads` | `off` | Record who listed or opened what: `objects` or `all` (`K9W_AUDIT_READS`). Standard output and the webhook only |
| `--backup-s3-bucket` | none | Turn on scheduled backups to S3-compatible storage; with `--backup-s3-endpoint`, `--backup-recipients` (age public keys), `--backup-s3-credentials-dir` or `--backup-s3-role-arn`, `--backup-schedule` (default `0 2 * * *` UTC), `--backup-keep` (14), `--backup-catchup` (6h). The chart sets them from `backup.objectStorage` |
| `--trusted-proxies` | none | CIDRs whose `X-Forwarded-For` is trusted |
| `--ai-config` | none | Assistant configuration file; optional with accounts, required in dev mode with `--feature-ai` |
| `--metrics-config` | none | Declarative per-cluster Prometheus-compatible metrics sources YAML/JSON file (Helm `metrics.clusters`; env `K9W_METRICS_CONFIG`). Re-read on rotation; console overrides in Admin > Clusters win per cluster |
| `--volume-stats` | off | Show `USED` and `%USED` of volumes, read from the kubelets with a token that can only read node statistics ([docs](security.md#volume-statistics)); `--volume-stats-token-file`, `--volume-stats-ca-file`, `--volume-stats-insecure-skip-tls-verify`, `--volume-stats-port` and `--volume-stats-interval` tune it |
| `--history` | on | Record how objects change ([docs](security.md#object-change-history)); `--history-retention-days` (30, 1 to 365) and `--history-max-versions` (50 per object, 2 to 500). Env `K9W_HISTORY`, `K9W_HISTORY_RETENTION_DAYS`, `K9W_HISTORY_MAX_VERSIONS`. Secrets are recorded only when an administrator turns that on in Admin > Security (off by default) |
| `--rightsizing` | off | Default of the per-cluster right-sizing switch (a super-admin switches right-sizing per cluster in Admin > Clusters > General at runtime, and that wins); right-sizing suggestions ([docs](deploy.md#right-sizing)); `--rightsizing-sample-interval` (`1m`), `--rightsizing-retention-days` (`30`). Env `K9W_RIGHTSIZING`, `K9W_RIGHTSIZING_SAMPLE_INTERVAL`, `K9W_RIGHTSIZING_RETENTION_DAYS` |
| `--security` | off | Enable the security check by default (`K9W_SECURITY`, Helm `security.enabled`). A super-admin can enable individual clusters in Admin > Clusters. Deployment-enabled clusters have a locked switch. |
| `--security-schedule` | `CRON_TZ=UTC 0 2 * * *` | Five-field cron schedule with an optional `CRON_TZ` prefix, or `off` for manual scans only (`K9W_SECURITY_SCHEDULE`, Helm `security.schedule`). Cron without a timezone runs in UTC. |
| `--security-skip-namespaces` | empty | Comma-separated namespaces whose endpoints are skipped (`K9W_SECURITY_SKIP_NAMESPACES`). k9w also skips its own namespace when deployed in a cluster. |
| `--security-probe` | true | Enable the fixed endpoint checks during a security scan (`K9W_SECURITY_PROBE`). When off, missing endpoint coverage is recorded as a gap. |
| `--alerts` | off | Default of the primary cluster's per-cluster alerts switch (Telegram and/or Mattermost-compatible, managed per cluster in Admin > Clusters → Alerts); shared config file: `--alerts-config` (`K9W_ALERTS_CONFIG`, JSON for declarative per-cluster Telegram `chatId` and Mattermost-compatible `apiUrl`/`wsUrl`/`channelId`/`delivery`, never tokens); Telegram flags: `--alerts-telegram-token-file`, `--alerts-telegram-tokens-dir`, `--alerts-public-url`, `--alerts-telegram-poll-timeout` (`30s`), `--alerts-questions-per-hour` (`20`), `--alerts-questions-per-user-minute` (`5`); Mattermost-compatible flags (Helm `alerts.mattermostCompatible.*`): `--alerts-mattermost-tokens-dir` (`K9W_ALERTS_MATTERMOST_TOKENS_DIR`), `--alerts-mattermost-requests-per-minute` (`60`, `K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE`), `--alerts-mattermost-burst` (`10`, `K9W_ALERTS_MATTERMOST_BURST`), `--alerts-mattermost-posts-per-minute` (`20`, `K9W_ALERTS_MATTERMOST_POSTS_PER_MINUTE`), `--alerts-mattermost-edit-interval` (`10s`, `K9W_ALERTS_MATTERMOST_EDIT_INTERVAL`), `--alerts-mattermost-suspend-duration` (`15m`, `K9W_ALERTS_MATTERMOST_SUSPEND_DURATION`). Per-cluster **Private Secret links** (`privateSecrets`, off by default, `k9w:super-admin` only) also requires `--feature-secret-reveal` (`feature-secret-reveal`) |
| `--alerts-send-resolved` | off | Also send the chat channels of every cluster a message when an alert resolves (env `K9W_ALERTS_SEND_RESOLVED`; Helm `alerts.sendResolved`). Off, each cluster's **Resolved messages** switch in Admin > Clusters > Edit > Alerts > Limits decides, itself off by default |
| `--alerts-listen` | empty (off) | Address of the listener that receives alerts from Prometheus and vmalert, for example `:9094` (env `K9W_ALERTS_LISTEN`; Helm `alerts.receiver.enabled` sets `:9094`). It serves only `POST /alertmanager/<cluster>/api/v2/alerts` and `POST /alertmanager/<cluster>/webhook`, with an ingest token of that cluster and no session; it has no base path. Needs accounts (not in dev mode); must differ from `--listen`. See [Alerts from Prometheus and vmalert](deploy.md#alerts-from-prometheus-and-vmalert) |
| `--alerts-ingest-on-main` | `false` | Also serve the two alert-ingest routes (`POST /alertmanager/<cluster>/api/v2/alerts` and `.../webhook`) on the main listener, under its base path, with the same tokens and limits (env `K9W_ALERTS_INGEST_ON_MAIN`; Helm `ingress.alertsReceiver.enabled`). Needs `--alerts-listen`. The API v2 routes for tools are always on the main listener |
| `--log-level` | `info` | `debug`, `info`, `warn`, `error` |
| `--timezone` | none | Display timezone: IANA name (e.g. `Asia/Ho_Chi_Minh`, `UTC`), or empty for browser local (`K9W_TIMEZONE`; setting `timezone`, Helm `timezone`) |

Most flags also have a `K9W_*` environment variable (for example `K9W_FEATURE_EXEC`); flags win. In a cluster, set the matching [chart values](deploy.md#values). Assistant setup: [in a cluster](deploy.md#ai-assistant), [on your machine](local-mode.md#enable-the-ai-assistant).

### Security scan schedule

When the security check is enabled for the deployment or at least one cluster, a super-admin can open **Admin > Security > Security scans**. Choose **Off** for manual scans only, **Daily** or **Weekly** with a time and timezone, or **Custom cron**. The schedule applies to all clusters with the check enabled. The next scan is shown in the app's display timezone.

In an in-cluster deployment using the default Helm schedule (`0 2 * * *`, 02:00 UTC), **Save** stores the change in Secret `k9w-settings` and applies it across replicas without pod restarts. The row's reset action removes the override and restores the deployment schedule. A different Helm schedule locks the row. Local mode follows the usual settings file and restart flow, and an explicit flag or environment value locks the row.

### Security check alerts

The built-in `security-finding` rule inherits the selected cluster's security check switch until an administrator saves a rule override. The cluster's alert switch and notification routing also apply. The first completed scan sends one summary if it found critical findings. Later scans send alerts for new, unaccepted critical findings. The rule uses `K9wSecurityFinding` as its Alertmanager name and defaults to the `critical` alert severity.

To set a deployment override, configure `alerts.clusters.<id>.rules.security-finding` with an `enabled` boolean and optional `include`, `exclude` and `severity` fields. Alertmanager routing can match `k9w_kind="security-finding"`. Time-based mutes and silences apply.
