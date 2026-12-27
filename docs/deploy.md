# Deploying k9w in a cluster

k9w runs as one pod (or [several](#replicas)) with a ServiceAccount that may only impersonate
one user, `k9w:install:<release namespace>`, and the allowlisted groups, read and update its own
Secrets, read node health, and list and watch the kinds of the object change history (`history`
below; Secrets only with `history.secrets=true`), and list the kinds the Pulses view counts (`pulses.history`). Every request a user makes goes to the API server as that user with the groups the
cluster's access table gives the account, and the account's name in the user extra `k9w.io/user`,
so Kubernetes RBAC decides what each user can do. The release namespace is a cluster-admin
boundary: see [security.md](security.md#impersonation). See [security.md](security.md) for the threat model.

The Helm chart in `deploy/helm/k9w` is the only in-cluster install. For plain manifests,
render it with `helm template`.

## Requirements

- Kubernetes 1.28 or later (the state guard policy needs 1.30).
- TLS in front of k9w: an Ingress controller or a Gateway API implementation that ends
  TLS and forwards the request **path unchanged** (no prefix stripping, no rewrite).
- An external URL that browsers use, for example `https://k9w.example.com` (or `https://monitoring.example.com/k9w` under a sub path). It is
  required: the `Origin` check, the cookie and the routes are derived from it.
- Optional: metrics-server, for the CPU and memory columns.

## Install with Helm

The chart's default image tag is its appVersion: `ghcr.io/quanblue/k9w:1.0.0`
(linux/amd64 and arm64). This page describes `master`, and the chart in a checkout of
`master` is ahead of that release, so set `image.tag=edge` with it: `edge` follows the
`master` branch. It moves, so pin it with `image.digest`, or set `image.pullPolicy=Always`
to get the newest build when the pod restarts. To run a release instead, use its chart
(below) and the docs at its tag. Images are signed: [verify the image](security.md#verify-the-image).

Each GitHub release also has the packaged chart (`k9w-<version>.tgz`); `helm install`
takes it in place of `deploy/helm/k9w`. From the release after 0.1.0 the package is signed:
[verify the chart](security.md#verify-the-chart). The released chart is also on GHCR as an
OCI artifact, listed on [Artifact Hub](https://artifacthub.io/):
`helm install k9w oci://ghcr.io/quanblue/charts/k9w --version <version> -n k9w --create-namespace`.

**(A) Local trial (`kubectl port-forward`)** — fastest way to try k9w without setting up TLS or an Ingress:

```sh
helm install k9w deploy/helm/k9w -n k9w --create-namespace \
  --set image.tag=edge \
  --set externalURL=http://localhost:8080

kubectl -n k9w port-forward svc/k9w 8080:80
```

**(B) Production with Ingress** (TLS is required; rendering fails without `ingress.tls.secretName`):

```sh
helm install k9w deploy/helm/k9w -n k9w --create-namespace \
  --set image.tag=edge \
  --set ingress.enabled=true --set ingress.host=k9w.example.com \
  --set ingress.className=<class> --set ingress.tls.secretName=k9w-tls
```

`ingress.host` (with `ingress.path` for a sub path) sets the address: `externalURL` is
derived from it as `https://<host><path>` and can stay empty. If you terminate TLS outside
the chart (an external load balancer or reverse proxy without an Ingress or HTTPRoute), set
`--set externalURL=https://k9w.example.com` and route it to `Service k9w:80`.

With Gateway API instead, see [Gateway API](#gateway-api).

Install one release per namespace: the names of [k9w's Secrets](#where-k9w-keeps-its-data)
are fixed in the binary. Cluster-scoped objects carry the namespace and release name
(`<namespace>-<release>-impersonate`), so several releases in different namespaces do
not collide.

Everything k9w knows is in those Secrets. Set up [scheduled backups](#scheduled-backups-to-object-storage)
(or export a [backup](#backup-and-restore) by hand) right after the install, and again before
an upgrade: a deleted namespace or Secret is only recovered from a backup.

**Pod Security.** The k9w pod meets the `restricted` Pod Security Standard, and the namespace
it runs in deserves it: whoever can start a pod there can reach k9w's ServiceAccount and
Secrets. The chart does not label the namespace; do it yourself:

```sh
kubectl label namespace k9w pod-security.kubernetes.io/enforce=restricted \
  pod-security.kubernetes.io/warn=restricted pod-security.kubernetes.io/audit=restricted
```

`enforce` applies to every pod of the namespace, so check anything else you run there first.

## Create the first user

There is no default account and no password in values or manifests. Create users with
the CLI inside the pod. `add` prints a one-time enrollment link: open it to choose the
password and set up the second factor (72 hours, once).

```sh
kubectl -n k9w exec deploy/k9w -- k9w user add alice --group k9w:super-admin
# non-interactive, with a password you provide: one line on stdin
printf '%s\n' "$PASSWORD" | kubectl -n k9w exec -i deploy/k9w -- k9w user add bob --group k9w:viewer --password
kubectl -n k9w exec deploy/k9w -- k9w user list
```

The groups must be in `auth.groups` (the CLI reads the same `K9W_GROUPS` as the server).
The first login asks to enroll a second factor, an authenticator app (TOTP) or a passkey
(one is mandatory; `auth.totpIssuer` is the name an authenticator shows). Each CLI action
writes an audit line to the container log, visible with `kubectl -n k9w logs deploy/k9w`.

The link uses `externalURL`. Other commands: `link` (a new link), `passwd`, `disable`, `enable`, `reset-2fa`, `delete`
(`k9w user -h`).

### Passkeys

There is nothing to configure. The relying party is the host of `externalURL`:

- It must be a host name over HTTPS (or `localhost`). With an IP address or a one-word
  name, passkeys are off; the pod's startup log and the UI say why.
- A passkey belongs to that host name. **Changing the host name makes every passkey
  unusable**; people sign in with TOTP or a recovery code, or an admin resets their
  two-factor sign-in. Plan it: before the change, make sure every account, an admin first,
  has TOTP or recovery codes. After it, k9w's startup log and the Users section name the
  accounts left with no second factor.
- Registration and step-up need a passkey that verifies its user (PIN, fingerprint, face).
- Give k9w a host name of its own: a passkey works for everything on that host. Under a sub path, other applications on the same host can ask the browser for a k9w
  passkey. See [Sub path and a shared origin](security.md#sub-path-and-a-shared-origin).
- Passkeys are stored in `k9w-users`, sealed with the key in `k9w-keys`. A passkey usually
  adds under 1 KiB; a Secret holds 1 MiB for all accounts.
- **Before going back to an older release**, see
  [Rolling back to an older release](#rolling-back-to-an-older-release).

Running `k9w user add` or `passwd` hashes the password with argon2id (64 MiB) in a
second process in the pod. See [Memory](#memory).

## Admin console in a cluster

Members of `k9w:super-admin` open it with `:admin`; a k9w cluster admin (a `cluster-admin` row in a cluster's access table) opens its Users, Clusters, Statistics and Audit log sections, limited to its clusters. In a cluster its **Users**, **AI**,
**Clusters**, **Statistics** and **Backup** sections work: manage accounts, set up the
assistant, add remote clusters (stored in the Secret `k9w-clusters`, with the credentials
encrypted), read the usage charts, and export or restore the whole state ([Backup and restore](#backup-and-restore)).

- **Audit log.** Without a volume there is no audit file in a pod, so the section shows the
  latest 5000 events the pod kept **in memory**, since the pod started (the section says so).
  The same filters and paging work as in local mode. A restart of the pod clears the list. With
  one replica and a volume ([audit](#audit-log) or [persistence](#persistence)) the section
  reads the audit file. With [several replicas](#replicas) there are no audit files: the section
  shows the recent events of the replica that answered, names it, and names the host of the
  [webhook](#a-webhook). The full log is the pods' standard output
  (`kubectl -n k9w logs -l app.kubernetes.io/name=k9w --prefix`, or wherever you ship it) and
  the webhook.
- **Statistics.** Counts and durations of assistant turns, tool calls, logins, audited actions
  and refused requests, as charts (see [keybindings.md](keybindings.md#statistics-admin-stats-stats-section-7)).
  They are one set of totals for the whole install, kept for 90 days in the Secret `k9w-stats`,
  so restarts, upgrades and new pods keep them. A pod writes what it counted every 30 seconds
  and when it stops; a pod that dies without a shutdown loses at most that.
- **Security** and **Server.** Super-admins can change runtime settings, including
  session and state timeouts and the security scan schedule, without restarting pods. The overrides in `k9w-settings`
  take precedence over Helm values until reset. Change deployment settings such as
  `auth.groups` and `externalURL` with `helm upgrade`. For the full Helm-vs-console
  precedence matrix and what `helm upgrade` changes in each area, see
  [Where each setting lives](wiki/Configuration-Sources.md).
- **Groups.** Creating or deleting groups, and changing their members, is for local mode.
  In a cluster the console says so (`409 groups_managed`): set the allowlist with
  `auth.groups` and make your own RBAC bindings. A user's groups can still be edited in
  **Users**.

## Who may use a cluster: the access table

Every cluster has an access table in the admin console (Admin > Clusters, `x` on the row): which user or group may use it, with which role (`viewer`, `editor`, `admin`, `cluster-admin`) and in which namespaces. An account that no entry names has no access: the cluster is hidden for it and its API answers `403`. A row for a user replaces what the user's groups give on that cluster, except for `k9w:super-admin` and `cluster-admin` rows of a group. k9w impersonates the groups the table gives, `k9w:viewer`, `k9w:editor` or `k9w:admin` (for an admin row) for a role on all namespaces, `k9w:cluster-admin` for a k9w cluster admin, and `k9w:ns:<namespace>:<role>` for a role in a namespace, and the cluster's RBAC does the enforcing. `k9w:super-admin` is admin on all namespaces unless the table has a `k9w:super-admin` row of its own; a `cluster-admin` row makes its subject the k9w cluster admin of that cluster, who gives others only `viewer` and `editor` rows in listed namespaces and manages the accounts of that cluster ([the k9w cluster admin](security.md#k9w-cluster-admin), [who may give cluster rights](security.md#who-may-change-a-cluster-administrator)). A new row, and every viewer or editor row of the migration, has no namespace until you assign some (the console warns when you pick all namespaces). The same table can be shown and set from a shell: `kubectl -n <ns> exec deploy/<release>-k9w -- k9w cluster access default` (add `--set -` and the JSON on standard input to replace it; restart k9w afterwards). The model and its limits are in [security.md](security.md#authorisation-per-cluster-user-and-group); the contract is api.md G.5. A remote cluster whose credentials cannot impersonate is served with a shared identity, where k9w enforces the roles and caps them to what the credentials can do (api.md G.6).

In a cluster, the primary cluster is the one k9w runs in, and what k9w may impersonate and what the groups may do there is the chart's RBAC:

- **Cluster-wide roles work as before.** The chart binds `k9w:viewer`, `k9w:editor` and `k9w:admin` (`rbac.defaultBindings`; `k9w:admin` is the group impersonated for an admin row on all namespaces, kept under its old name so applied bindings keep working), so a table with viewer, editor or admin on all namespaces needs nothing more. The `cluster-admin` role (the k9w cluster admin, not the Kubernetes ClusterRole) is impersonated as `k9w:cluster-admin`, which the chart may impersonate but does not bind: apply the manifest that Admin > Clusters generates for that cluster (`y`), the primary one included, before the role works (it binds the ClusterRoles `admin` and `k9w-cluster-read`).
- **Namespace roles need two things you provide.** Set `rbac.accessNamespaces` to the namespaces you will use (`helm upgrade --set 'rbac.accessNamespaces={team-a,team-b}'`), or to `"all-existing"` (alone or inside the list: `--set rbac.accessNamespaces=all-existing` or `--set 'rbac.accessNamespaces={all-existing,team-a}'`), so that k9w may impersonate `k9w:ns:team-a:viewer` and so on, and bind those groups to roles in the namespaces. When `"all-existing"` is set, the chart uses Helm `lookup` at install/upgrade time to list every existing namespace except `kube-system`, `kube-public`, `kube-node-lease`, and the k9w release namespace — it never emits a wildcard, newly created namespaces need a `helm upgrade` to be picked up, and Helm `lookup` returns nothing during `helm template` or client-side `--dry-run`. **`rbac.accessNamespaces` only adds impersonation of namespace-scoped groups**: it never limits `k9w:super-admin`, admin rows on all namespaces (`k9w:admin`), cluster admins (`k9w:cluster-admin`), or global viewer/editor rows (`k9w:viewer`, `k9w:editor`). For the RoleBindings you can either apply the manifest the console builds (`GET /api/admin/clusters/default/rbac.yaml`, or `y` on the `default` row — its impersonator `ClusterRole` is named `k9w-impersonator` too: apply only the bindings from it, or let it replace the chart's role if you manage the allowlist yourself), or set `rbac.accessBindings=true` so the chart creates the `viewer` and `editor` RoleBindings in each `rbac.accessNamespaces` namespace automatically (never the release namespace; `k9w:ns:<ns>:admin` is not bound by `rbac.accessBindings` and still comes from `y` on the row when needed). The chart passes `rbac.accessNamespaces` to the pod as `K9W_ACCESS_NAMESPACES`. On an in-cluster primary cluster where this list is known, **Admin > Clusters > Edit > Access** (and the standalone Access dialog) restricts the namespace picker to `rbac.accessNamespaces` (marking listed namespaces that do not exist in the cluster as `does not exist`), disables adding namespace-scoped rows when the list is empty (all-namespaces rows stay available), shows a copyable `helm upgrade` snippet and `rbac.accessBindings: true` note when empty or when typing an unlisted namespace, and rejects saving new namespace-scoped rows outside the list with `400 namespace_not_in_helm`. Existing rows whose namespace was later removed from `rbac.accessNamespaces` are kept, marked `⚠`, and preserved across saves; remote clusters, shared-identity clusters, and installs without a known list remain unrestricted. **Admin > Clusters > Edit > Access** also verifies each saved namespace-scoped `(namespace, role)` entry live via impersonated `SelfSubjectAccessReview` (`GET /api/admin/clusters/<id>/access/check`, cached for 2 minutes, `<Recheck>` or `r` to refresh, requiring no extra RBAC on k9w's ServiceAccount) and marks each namespace chip `✓` (ready), `⚠` (not allowed by Helm `rbac.accessNamespaces` / impersonator ClusterRole, or missing RoleBinding), or `?` (unknown/timed out) on both primary and remote clusters.
- **After a change in the table the console says "RBAC manifest out of date"** until you apply the manifest and press Applied. Until then the cluster does not know the new bindings.
- **Upgrade.** A cluster with no stored table gets one from the `auth.groups` allowlist (the primary cluster) or `allowedGroups` (a remote one). Since assess-1, `k9w:viewer` and `k9w:editor` become rows **without namespaces**: viewers and editors of such a cluster see nothing until you assign namespaces, `k9w:super-admin` keeps admin on all namespaces, and any other allowlisted group is kept as it is. A table you saved before keeps its rows. See [Upgrading to the install user](#upgrading-to-the-install-user).
- **Remote clusters** get their own manifest from the console (`y` on the row); in it the impersonator role names exactly the groups the table can produce.

## Values

| Value | Default | Meaning |
|---|---|---|
| `externalURL` | `""` | URL browsers use. Empty: derived from `ingress.host`/`ingress.path` or `httpRoute.hostname`/`httpRoute.path`; set it only without them (a port-forward trial) or to the same address. `https://`; `http://` only for a loopback host. May carry a base path. Its host name is what [passkeys](#passkeys) belong to |
| `replicaCount` | `1` | Number of pods, 1 to 10; see [Replicas](#replicas) |
| `history.enabled` / `secrets` / `retentionDays` / `maxVersions` | `true` / `false` / `30` / `50` | The [object change history](security.md#object-change-history): the permissions it grants k9w, how long and how many versions per object are kept. **`secrets: true` lets k9w's token read every Secret**; Secrets are recorded only when an administrator also turns on Record Secret history in Admin > Security |
| `rightsizing.enabled` / `sampleInterval` / `retentionDays` | `false` / `1m` / `30` | [Right-sizing](#right-sizing) suggestions, and the ClusterRole to list pods and pod metrics |
| `metrics.clusters` / `secrets` / `existingSecrets` | `{}` / `{}` / `""` | Declarative per-cluster Prometheus-compatible metrics sources (`--metrics-config`) for Right-sizing and AI; see [Metrics (Prometheus)](#metrics-prometheus) and [Right-sizing](#right-sizing) |
| `trafficMap.enabled` / `source` | `false` / `auto` | [Traffic map](#traffic-map) (`:traffic` / `:tm`) default switch and source (`auto`, `otel`, `obi`); non-default values lock the field in the console |
| `trafficMap.obi.enabled` | `false` | Installs OBI, a DaemonSet that serves the bytes between workloads to Prometheus; see [Traffic map](#traffic-map) |
| `trafficMap.obi.image.repository` / `tag` / `digest` / `pullPolicy` | `ghcr.io/open-telemetry/opentelemetry-ebpf-instrumentation/ebpf-instrument` / `v1.0.1` / `""` / `IfNotPresent` | OBI image; a digest wins over the tag |
| `trafficMap.obi.port` | `8999` | Metrics port, open on the address of every node |
| `trafficMap.obi.resources` | requests 50m/128Mi, limit 512Mi | Per node |
| `trafficMap.obi.nodeSelector` / `trafficMap.obi.tolerations` | `{}` / `[]` | Nodes OBI runs on; tainted nodes need a toleration |
| `trafficMap.obi.serviceMonitor.enabled` | `false` | Create a ServiceMonitor and its headless Service, so a Prometheus Operator scrapes OBI by itself. Needs the CRD `monitoring.coreos.com/v1` |
| `trafficMap.obi.serviceMonitor.labels` | `{}` | Extra labels of the ServiceMonitor: what `serviceMonitorSelector` of your Prometheus asks for, e.g. `{release: kube-prometheus-stack}` |
| `trafficMap.obi.serviceMonitor.namespace` | `""` | Namespace of the ServiceMonitor; empty = the release's |
| `trafficMap.obi.serviceMonitor.interval` | `""` | Scrape interval, e.g. `30s`; empty = the default of Prometheus |
| `volumeStats.enabled` / `port` / `interval` / `insecureSkipTLSVerify` / `caConfigMap` | `false` / `10250` / `60s` / `false` / `""` | PVC/PV `USED` and `%USED` from kubelet `/stats/summary` via a dedicated minimal ServiceAccount; see [Volume statistics](#volume-statistics) |
| `alerts.enabled` | `false` | [Telegram alerts](#telegram-alerts) and [Mattermost-compatible alerts](#mattermost-compatible-alerts) (per cluster, with optional read-only assistant chat). Default of the primary cluster's switch in Admin > Clusters (`n`), which overrides it until it is set back to this value; remote clusters default to off |
| `alerts.sendResolved` | `false` | Send the chat channels of every cluster a message when an alert resolves (`--alerts-send-resolved`). `true` locks **Resolved messages** in Admin > Clusters > Edit > Alerts > Limits; `false` leaves it to that switch, off by default. `sendResolved` of a channel (`alerts.telegram.clusters.<id>`, `alerts.mattermostCompatible.clusters.<id>`) wins. Webhooks follow their own `send_resolved` |
| `alerts.telegram.clusters` | `{}` | Map keyed by cluster id (`default` for primary cluster, or remote cluster id): each entry sets `token` (moved to `<fullname>-alerts-tokens`), per-cluster `existingSecret` (+ optional `secretKey`, default `token`), and/or optional declarative group `chatId` (negative int64; rendered into `<fullname>-alerts-config`, wins over `/link`), plus optional display `name` (trimmed, max 64 chars, no control chars; rendered into `<fullname>-alerts-config`, wins over console name; cannot be set alone), plus optional `receive` (default `true`; `false` = send-only: k9w never reads the bot for this channel so one bot can serve several installs, needs `chatId`), plus optional `sendResolved` (`true` / `false`: this channel gets / does not get a message when an alert resolves, whatever `alerts.sendResolved` and the console say; unset follows them). Wins over legacy Telegram keys for the same cluster |
| `alerts.telegram.existingSecrets` | `""` | Existing Secret in the release namespace whose keys are cluster ids holding Telegram bot tokens, mounted at `/etc/k9w/alerts/tokens/` (`--alerts-telegram-tokens-dir`). Excludes inline `clusters.<id>.token` (and legacy `token`/`tokens`) |
| `alerts.telegram.pollTimeout` | `30s` | Telegram `getUpdates` long-poll timeout (`1s` to `50s`) |
| `alerts.telegram.token` / `tokens` / `existingSecret` / `tokenKey` / `existingTokensSecret` | `""` / `{}` / `""` / `token` / `""` | Legacy Telegram token keys (deprecated; still supported for upgrades; migrate to `alerts.telegram.clusters.<id>` and `alerts.telegram.existingSecrets`) |
| `alerts.mattermostCompatible.clusters` | `{}` | Map keyed by cluster id (`default` for primary cluster, or remote cluster id): `apiUrl` (`https://…`), optional `wsUrl` (`wss://…`; empty derives from `apiUrl`), optional `channelId` (26 chars; empty = DM-only mode or link via code), optional `delivery` (`""`, `telegram`, `mattermost`, `both`; empty sends to every configured channel), optional display `name` (trimmed, max 64 chars, no control chars; wins over console name), optional `sendResolved` (`true` / `false`: this channel gets / does not get a message when an alert resolves, whatever `alerts.sendResolved` and the console say; unset follows them), plus `token` (moved to `<fullname>-alerts-mm-tokens`) or per-cluster `existingSecret` (+ optional `secretKey`). Non-secret fields go into ConfigMap `<fullname>-alerts-config` (`--alerts-config`, read-only in Admin > Clusters). Deprecated alias `alerts.mattermost.*` still works for upgrades (cannot be combined with `alerts.mattermostCompatible.*`) |
| `alerts.mattermostCompatible.existingSecrets` | `""` | Existing Secret in the release namespace whose keys are cluster ids holding Mattermost-compatible bot tokens, mounted at `/etc/k9w/alerts/mm-tokens/` (`--alerts-mattermost-tokens-dir`). Excludes inline `clusters.<id>.token` |
| `alerts.mattermostCompatible.requestsPerMinute` / `burst` / `postsPerMinute` | `60` / `10` / `20` | Per-bot-token REST request rate (`1`–`600`), burst (`1`–`100`), and new-post rate (`1`–`300`) limits for Mattermost-compatible servers/gateways |
| `alerts.mattermostCompatible.editInterval` / `suspendDuration` | `10s` / `15m` | Minimum interval between progress edits per message (`1s`–`5m`) and pause duration after 3× HTTP 429 in 5 minutes or a suspension response (`1m`–`24h`) |
| `alerts.rateLimit.questionsPerHour` / `questionsPerUserPerMinute` | `20` / `5` | Questions of the group to the assistant |
| `alerts.receiver.enabled` / `port` / `from` | `false` / `9094` / `[]` | Receive alerts from Prometheus and vmalert as Alertmanager does ([below](#alerts-from-prometheus-and-vmalert)): k9w listens on its own port (`--alerts-listen`, `port` is 1024 to 65535 and not 8080), and the chart adds the container and Service port and a NetworkPolicy rule from `from` (empty: the namespaces labelled `k9w.io/alerts-sender=true`). The ingest tokens are made per cluster in Admin > Clusters > Edit > Alerts > Sources, or with the admin API |
| `ingress.alertsReceiver.enabled` | `false` | Serves the two alert-ingest routes (`POST /alertmanager/<cluster>/api/v2/alerts` and `.../webhook`) on the web port too (`--alerts-ingest-on-main`, env `K9W_ALERTS_INGEST_ON_MAIN`), so that the normal Ingress (or Gateway route) carries them together with the [API v2](#alertmanager-api-v2-amtool-grafana-karma), for a Prometheus outside the cluster. Needs `alerts.receiver.enabled`. The tokens, limits and answers are those of the receiver port; the paths follow `ingress.path`. There is no second Ingress |
| `alerts.publicURL` | `""` | The link in the messages; empty: `externalURL` |
| `alerts.clusters` | `{}` | Alert routing per cluster id: `config` (top-level sections of the Alertmanager YAML, at most 64 KiB) and `bindings` (`{<receiver>: {channels, template}}`); what is set is locked in the console ([Alert routing](#alert-routing)) |
| `pulses.history` | `true` | Pulses history: k9w's own account may `list` pods, events, persistentvolumes, deployments, replicasets, statefulsets, daemonsets and jobs cluster-wide, to keep 24 h of Pulses counts; a person sees only what they may list. `false`: the view samples only while it is open |
| `alerts.certificateExpiry` | `false` | The certificate rule: k9w's own account may then `list` the Secrets of every namespace |
| `networkPolicy.telegram.enabled` / `to` / `ports` | `true` / `[]` / `[443]` | Egress to `api.telegram.org`, used with `alerts.enabled` or any `alerts.telegram` cluster/token source. `networkPolicy.strict` needs `to` |
| `networkPolicy.mattermostCompatible.enabled` / `to` / `ports` | `false` / `[]` / `[443]` | Egress to a Mattermost-compatible chat server or bot gateway (opened when `enabled: true`, `to` is non-empty, or any `alerts.mattermostCompatible.clusters` / `existingSecrets` entry is set). `networkPolicy.strict` needs `to`. Deprecated alias `networkPolicy.mattermost.*` still works for upgrades (cannot be combined with `networkPolicy.mattermostCompatible.*`) |
| `image.repository` / `tag` / `digest` / `pullPolicy` | `ghcr.io/quanblue/k9w` / appVersion / `""` / `IfNotPresent` | A digest wins over the tag |
| `imagePullSecrets` | `[]` | |
| `auth.totpIssuer` | `k9w` | Account name prefix an authenticator app shows (1 to 64 characters, no `:`); deployment-only (`helm upgrade`) |
| `auth.sessionIdleTimeout` | `30m` | Go duration, never above the absolute timeout; live-editable in **Admin > Security** (Secret `k9w-settings`, no pod restart) |
| `auth.sessionAbsoluteTimeout` | `12h` | At most 12 hours; live-editable in **Admin > Security** (Secret `k9w-settings`, no pod restart) |
| `auth.groups` | `[k9w:viewer, k9w:editor, k9w:super-admin]` | Group allowlist (deployment-only, `helm upgrade`): `K9W_GROUPS` and the `resourceNames` of the impersonate ClusterRole (with `k9w:super-admin` it also lists `k9w:admin` and `k9w:cluster-admin`, the groups impersonated for admin and cluster-admin rows). The old names `k9w:admin` and `k9w:app-admin` in values of an older release are migrated: `k9w:admin` is read as `k9w:super-admin`, `k9w:app-admin` is dropped. `system:*` and `kubeadm:*` are refused |
| `ai.allowCidrs` / `ai.denyCidrs` | `[]` / `[]` | Where a model provider may be (`K9W_AI_ALLOW_CIDRS`, `K9W_AI_DENY_CIDRS`). Link-local and cloud metadata addresses are always refused, loopback and k9w's own cluster unless allowed; private addresses are allowed so a model server on the LAN works (list the pod and service networks in `denyCidrs` if no provider lives there, or the word `private`). A proxy from `HTTPS_PROXY` is honoured and checked |
| `clusters.allowCidrs` / `denyCidrs` | `[]` / `[]` | Where a remote cluster's API server may be (`K9W_CLUSTER_ALLOW_CIDRS`, `K9W_CLUSTER_DENY_CIDRS`; also read by `k9w cluster` in the pod). Link-local (metadata service) and unspecified addresses are always refused; loopback and k9w's own API server are refused unless allowed. The word `private` in `denyCidrs` refuses the private ranges (10/8, 172.16/12, 192.168/16, 100.64/10, fc00::/7) |
| `clusters.remote` | `[]` | Declarative remote clusters (`K9W_CLUSTERS_CONFIG`, `--clusters-config`). Credentials stay in `existingSecret` or `<fullname>-clusters-creds` (never in the ConfigMap); declared clusters are read-only in Admin > Clusters and win over stored ones with the same `id`. The mounted credential files are read again every few seconds, so a rotated `existingSecret` applies without a restart (once the kubelet has updated the mount, about a minute); new credentials end what is open on that cluster |
| `networkPolicy.egressToClusters` | `[]` | Egress to remote clusters' API servers: a list of `{cidrs: [...], ports: [...]}` (ports default to `[443, 6443]`) |
| `features.readOnly` | `true` | `false` enables edit, delete, scale, restart, set image, rollout undo, cordon, uncordon, drain, CronJob trigger and suspend, and Helm rollback and uninstall |
| `features.exec` | `false` | Shell into containers |
| `features.secretReveal` | `false` | Reveal Secret values and Helm release values |
| `features.portForward` | `false` | Port forwarding to pods and Services over HTTP (`K9W_FEATURE_PORT_FORWARD`). See [Port forwarding](#port-forwarding) |
| `features.debug` | `false` | Global master switch for debug containers (`K9W_FEATURE_DEBUG`; also requires `features.exec: true`). When `false`, debug is off on every cluster. When `true`, `<release>-edit` adds `get, patch, update` on `pods/ephemeralcontainers` on the primary cluster; per-cluster on/off switches live in `debug.clusters` and **Admin > Clusters > Edit > Debug**. Live-editable in **Admin > Server > Debug** (`feature-debug`) |
| `debug.images` | `[{image: busybox:1.36, description: basic shell tools}, {image: nicolaka/netshoot:v0.13, description: network troubleshooting}, {image: alpine:3.21, description: apk package manager}]` | OCI image allowlist offered in the debug dialog — users may pick only from this list (`{image, description}` objects or plain image strings for compatibility; first entry is the default; at most 32 entries, no duplicates; `K9W_DEBUG_IMAGES`; setting `debug-images`). Debug containers have no separate `imagePullSecret` field: ephemeral containers and copy pods use the target pod's `imagePullSecrets`, and node debug pods have none (in air-gapped clusters, mirror the images into an internal registry and list the internal references; pull credentials come from the pod or node registry config) |
| `debug.sysadminProfile` | `false` | Allow the privileged `sysadmin` kubectl debug profile (`K9W_DEBUG_SYSADMIN_PROFILE`; setting `debug-sysadmin-profile`) |
| `debug.nodeRole` | `admin` | Who may run node debug: `admin` (default: cluster-wide `k9w:admin` and per-cluster `k9w:cluster-admin`), `cluster-admin` (only the cluster admins of that cluster, and super-admins with admin rights there) or `super-admin` (only super-admins with admin rights on that cluster) (`K9W_DEBUG_NODE_ROLE`; setting `debug-node-role`, live in Admin > Server > Debug) |
| `debug.node.enabled` | `false` | Primary cluster (`default`) default for node debug pods (`K9W_DEBUG_NODE_ENABLED`; overridden per cluster by `debug.clusters.default.node.enabled` or **Admin > Clusters > Edit > Debug**) |
| `debug.node.namespace` | `default` | Primary cluster (`default`) default namespace where node debug pods are created (`K9W_DEBUG_NODE_NAMESPACE`; overridden per cluster by `debug.clusters.default.node.namespace` or **Admin > Clusters > Edit > Debug**) |
| `debug.clusters` | `{}` | Optional per-cluster debug defaults keyed by cluster id (`default` or remote cluster id): `{enabled, node: {enabled, namespace}}` (`K9W_DEBUG_CLUSTERS`). Console overrides in **Admin > Clusters > Edit > Debug** win per cluster. Without an entry, the primary cluster `default` has pod debug on (it follows `features.debug`) and node debug from `debug.node.*`; remote clusters default to both switches off and namespace `default` |
| `debug.podTTL` | `1h` | `activeDeadlineSeconds` safety-net TTL for copy and node debug pods (`5m`–`24h`; `K9W_DEBUG_POD_TTL`; setting `debug-pod-ttl`) |
| `debug.sweeper.enabled` | `false` | Deployment-only background sweeper (every 10 min) deleting finished or expired (`> 2×podTTL`) pods carrying both `k9w.io/debug` and `app.kubernetes.io/managed-by=k9w` (`K9W_DEBUG_SWEEPER`). Grants `list, delete` on `pods` to k9w's ServiceAccount only when `true`. Shown read-only in **Admin > Server > Debug** with last run and pod counts |
| `portForwardOrigin` | `""` | With `features.portForward`: a separate origin for the forwarded pages, such as `https://pf.example.com` (`K9W_PORT_FORWARD_ORIGIN`; `https`, no path). Route that host to the same Service |
| `execIdleTimeout` | `15m` | Close a shell without input |
| `execMaxLifetime` | `4h` | Close a shell that has been open this long, busy or not (`K9W_EXEC_MAX_LIFETIME`; 1s to 24h) |
| `maxShellsPerUser` | `null` | Deprecated: use `terminal.maxSessions`. Applies (cut to 32) only while that is left at 8 (`K9W_MAX_SHELLS_PER_USER`; 1 to 100) |
| `terminal.maxSessions` | `8` | Terminals (shells and debug sessions) one user may have open at once over all their browser tabs, on each replica (`K9W_TERMINAL_MAX_SESSIONS`; 1 to 32). Live in Admin > Server > Features while left at 8 |
| `terminal.fileMaxBytes` | `20971520` | Largest file uploaded to or downloaded from a container through a terminal, in bytes (`K9W_TERMINAL_FILE_MAX_BYTES`; 1048576 to 1073741824). Live in Admin > Server > Features while left at the default |
| `state.readTimeout` | `20s` | Time allowed for each restore check to read `k9w-keys` (5s to 2m, `K9W_STATE_READ_TIMEOUT`) |
| `state.unreadableAfter` | `2m` | Continuous failed polls before new requests get `503 state_unreadable` (30s to 15m, at least `state.readTimeout`, `K9W_STATE_UNREADABLE_AFTER`) |
| `streamRecheckInterval` | `60s` | How often open shells, log follows and watches are checked against RBAC again (`K9W_STREAM_RECHECK_INTERVAL`; 5s to 10m) |
| `ai.enabled` | `false` | The AI assistant (`K9W_FEATURE_AI`, `K9W_AI_CONFIG`). Sends cluster data to a model provider. See [AI assistant](#ai-assistant) |
| `ai.config` | `{}` | Optional. The assistant configuration as YAML (providers, models, `allowedGroups`, `limits`, `ownKeyLimits`, `groupLimits`, `userLimits`), stored in a ConfigMap and mounted at `/etc/k9w/ai/config.yaml`. No API keys. If set, it needs at least one provider. Empty: an admin configures the assistant in the admin console |
| `ai.config.providers[].apiKey` | | The provider's API key, written in the provider (the simplest way). The chart moves it out of the ConfigMap into the Secret `<fullname>-ai-apikeys` and gives the provider `apiKeyFile: /etc/k9w/ai/keys/<id>`. Excludes `apiKeyFile`, `apiKeyEnv` and `ai.existingSecret`. The key is also in the Helm release Secret: keep such values files out of git |
| `ai.existingSecret` | `""` | A Secret in the release namespace; each key is mounted read-only as a file under `/etc/k9w/ai/keys/` |
| `ai.env` | `[]` | Extra container environment variables: a key for `apiKeyEnv`, or `HTTPS_PROXY` |
| `trustedProxies` | `[]` | CIDRs or IPs whose `X-Forwarded-For` is trusted. Set to the ingress or gateway pods, or rate limits key on the proxy address. `0.0.0.0/0`, prefixes wider than an IPv4 /8 or IPv6 /7, and lists larger than two IPv4 /8s are refused. k9w warns (log, admin console, `:diag`) when a peer that is not listed sends forwarding headers. See [Trusted proxies](#trusted-proxies) |
| `logLevel` | `info` | `debug`, `info`, `warn`, `error` |
| `timezone` | `""` | Display timezone (`K9W_TIMEZONE`): IANA name such as `Asia/Ho_Chi_Minh` or `UTC`, or `""` for browser local; live-editable in **Admin > Server** |
| `rbac.createDefaultBindings` | `true` | Create the ClusterRoleBindings below |
| `rbac.viewNodes` | `false` | The groups bound to `view` and `edit` may also read nodes and node metrics. The built-in `view` role of Kubernetes has none, so viewers, editors and the Telegram group get `403` on nodes without it |
| `rbac.nodeHealth` | `true` | k9w's own account may list nodes and node metrics (read-only), for the node and usage columns of the primary cluster in Admin > Clusters |
| `rbac.defaultBindings` | `k9w:viewer: view`, `k9w:editor: edit`, `k9w:admin: cluster-admin` | group to ClusterRole; only groups in `auth.groups` are bound. `view` and `edit` mean the chart's `<release>-view` and `<release>-edit` (the built-ins without Secrets); see [Protecting k9w from its own users](security.md#protecting-k9w-from-its-own-users) |
| `rbac.namespaces` | `[]` | Namespaces where `k9w:editor` gets `<release>-edit` through a RoleBinding. Empty: editors only read. The release namespace is refused |
| `rbac.editorClusterWide` | `false` | Bind `<release>-edit` cluster-wide instead (still no Secrets unless `rbac.editorSecrets`) |
| `rbac.editorSecrets` | `none` | Whether the group `k9w:editor` (the groups of `rbac.defaultBindings` bound to `edit`) may read Secrets: `get`, `list`, `watch` through the ClusterRole `<cluster>-secrets-read`, never a write. `none`: no. `namespaces`: in each namespace of `rbac.namespaces` (RoleBindings `<fullname>-editor-secrets`); the template fails with `rbac.editorClusterWide`. `all`: in every namespace (one ClusterRoleBinding), which Kubernetes cannot narrow, so k9w's own Secrets are hidden by k9w itself (both `protect.releaseNamespace` modes); read the limit in [Editors and Secrets](security.md#editors-and-secrets). It does not bind `k9w:ns:<ns>:editor` (namespace rows of the access table) or remote clusters |
| `rbac.accessNamespaces` | `[]` | Namespaces for the [access table](#who-may-use-a-cluster-the-access-table) (`K9W_ACCESS_NAMESPACES`): accepts a list of namespace names, or the string `"all-existing"` (alone or inside the list) to list namespaces existing at install/upgrade time via Helm `lookup`, excluding `kube-system`, `kube-public`, `kube-node-lease` and the release namespace (never a wildcard; new namespaces require `helm upgrade`, and `lookup` returns nothing in `helm template` or client-side `--dry-run`). Each namespace adds `k9w:ns:<namespace>:viewer`, `:editor` and `:admin` to the groups the impersonate ClusterRole allows. **Only adds impersonation of namespace-scoped groups**; never limits `k9w:super-admin`, admin rows on all namespaces (`k9w:admin`), cluster admins (`k9w:cluster-admin`) or global viewer/editor rows. Without it a namespace-scoped entry on the primary cluster is refused by the API server (`403 impersonation_not_allowed`). By default the chart creates no bindings for these groups (set `rbac.accessBindings: true` or apply `y` from Admin > Clusters) |
| `rbac.accessBindings` | `false` | When `true`, create RoleBindings in each `rbac.accessNamespaces` namespace binding `k9w:ns:<ns>:viewer` to `<cluster>-view` and `k9w:ns:<ns>:editor` to `<cluster>-view` and `<cluster>-edit` (no Secrets). Refuses the release namespace and duplicates. Does not bind `k9w:ns:<ns>:admin` (built-in `admin` includes Secrets and namespace RBAC; apply it from Admin > Clusters, `y`, when needed) |
| `protectedNamespaces` | `[]` | Extra namespaces only `k9w:super-admin` may reach through k9w, hidden whole (`K9W_PROTECTED_NAMESPACES`); unless the release namespace is shared (`protect.releaseNamespace`) k9w also hides the namespace it runs in (`POD_NAMESPACE`); the variable is only set when this list is not empty. A namespace listed here stays hidden whole in both modes |
| `protect.systemNamespaces` | `true` | Only `k9w:super-admin` reaches `kube-system`, `kube-public` and `kube-node-lease` through k9w, on every cluster (`K9W_PROTECT_SYSTEM_NAMESPACES`, set only when `false`). `false` lets Kubernetes RBAC decide. See [Protected namespaces](security.md#1-protected-namespaces-enforced-in-k9w) |
| `protect.releaseNamespace` | `auto` | How k9w keeps its own namespace from everyone but `k9w:super-admin` (`K9W_PROTECT_RELEASE_NAMESPACE`). `namespace`: the whole namespace is hidden. `objects`: for a namespace shared with other software (`monitoring`): the namespace is listed and readable but **read-only** (no write, shell, port forward, drain eviction or rollback in it, whatever the roles), and only k9w's own objects are hidden. `auto`: `namespace` when the namespace is named like the release or `k9w`, `objects` anywhere else. See [Protecting k9w from its own users](security.md#1-protected-namespaces-enforced-in-k9w) |
| `serviceAccount.name` | `""` | Run as this existing ServiceAccount of the release namespace: the chart creates none and binds its roles (and the state guard exemption) to it. Every pod that runs as it gets k9w's rights, which include impersonating the groups of `auth.groups`, so use an account of its own; `default` is refused |
| `serviceAccount.annotations` | `{}` | Of the account the chart creates; refused with `serviceAccount.name` |
| `extraEnv` | `[]` | More environment variables of the container. `K9W_*`, `POD_NAME` and `POD_NAMESPACE` are refused: use the values above |
| `extraVolumes` / `extraVolumeMounts` | `[]` / `[]` | More volumes and mounts (not `hostPath`), such as a corporate CA bundle: see [Extra volumes](#extra-volumes) |
| `terminationGracePeriodSeconds` | `45` | How long a stopping pod may take; at least 35, which k9w uses for writes already sent and open shells |
| `createNamespace` | `false` | Render a Namespace |
| `service.type` / `port` / `annotations` | `ClusterIP` / `80` / `{}` | |
| `ingress.enabled` / `className` / `annotations` | `false` / `""` / `{}` | `pathType: Prefix` |
| `ingress.host` / `ingress.path` | `""` / `""` | The domain and an optional sub path (`/k9w`); `externalURL` becomes `https://<host><path>`. Empty host: host and path come from `externalURL` |
| `ingress.tls.secretName` | `""` | Required when the Ingress is enabled |
| `httpRoute.enabled` / `annotations` / `parentRefs` | `false` / `{}` / `[]` | Gateway API route; `parentRefs` required when enabled |
| `httpRoute.hostname` / `httpRoute.path` | `""` / `""` | As `ingress.host` / `ingress.path`, for the HTTPRoute |
| `networkPolicy.enabled` | `true` | |
| `security.enabled` | `false` | Enable the cluster security check and its read-only ClusterRole |
| `security.schedule` | `0 2 * * *` | Deployment schedule for enabled security checks, daily at 02:00 UTC. The default can be changed live in **Admin > Security > Security scans**. A custom Helm value locks the row. Use `off` for manual scans only |
| `security.skipNamespaces` | `[]` | Namespaces excluded from probing |
| `security.probe.enabled` | `true` | Probe workload endpoints from inside the cluster when the check is enabled |
| `security.scanner.enabled` | `false` | Install the image scanner when the security check is enabled |
| `security.scanner.schedule` | `30 0 * * *` | CronJob schedule in UTC, ahead of the security check by default |
| `security.scanner.image` | Pinned Trivy image in `values.yaml` | Trivy repository, version label and required OCI index digest. Versions 0.69.4–0.69.6 are refused |
| `security.scanner.registrySecrets` | `[]` | Names of existing Docker config Secrets in the release namespace |
| `security.scanner.resources.requests.cpu` | `100m` | Scanner CPU request |
| `security.scanner.resources.requests.memory` | `256Mi` | Scanner memory request |
| `security.scanner.resources.limits.memory` | `1Gi` | Scanner memory limit |
| `security.scanner.cache.sizeLimit` | `4Gi` | Size limit for the scanner's temporary Trivy cache |
| `security.scanner.cache.existingClaim` | `""` | Existing PVC for the Trivy cache |
| `security.scanner.proxyEnv` | `[]` | HTTP_PROXY, HTTPS_PROXY and NO_PROXY environment entries for the scanner |
| `security.scanner.tolerations` | `[]` | Tolerations for the scanner pod |
| `security.scanner.nodeSelector` | `{}` | Node selector for the scanner pod |
| `networkPolicy.security.to` | `[]` | Workload peers for security probes when the security check and probe are enabled. Strict mode requires explicit peers |
| `networkPolicy.ingressFrom` | `[]` | NetworkPolicy peers allowed to reach port 8080; empty allows any source (`helm install` prints a warning) |
| `networkPolicy.apiServer.cidrs` / `ports` | `[]` / `[443, 6443]` | Egress to the API server; empty `cidrs` allows any address on those ports (warning) |
| `networkPolicy.dns.enabled` / `to` / `ports` | `true` / kube-dns in kube-system / `[53]` | DNS egress; see [DNS elsewhere](#dns-elsewhere) |
| `networkPolicy.ai.enabled` / `to` / `ports` | `false` / `[]` / `[443]` | Egress to the model provider, used only with `ai.enabled`. The ports of the providers in `ai.config` are open anyway, except with `strict`. Empty `to`: any address on the ports |
| `networkPolicy.metrics.enabled` / `to` / `ports` | `false` / `[]` / `[9090, 8428]` | Egress to per-cluster metrics sources (`metrics.clusters` or Admin > Clusters). Ports of directly reached `metrics.clusters` URLs open automatically except with `strict`; remote `*.svc` URLs proxy through the target cluster's API server unless `direct: true` |
| `networkPolicy.audit.enabled` / `to` / `ports` | `false` / `[]` / `[443]` | Egress to the audit webhook, used only with `audit.webhook.url`. Empty `to`: any address on `ports` |
| `networkPolicy.alertWebhooks.enabled` / `to` / `ports` | `false` / `[]` / `[443]` | Egress to the `webhook_configs` URLs of the alert routing. Empty `to`: any address on `ports` (`strict` refuses it) |
| `networkPolicy.kubelet.cidrs` | `[]` | Node address ranges the pod may reach on `volumeStats.port` when `volumeStats.enabled` is true; empty allows any address on that port (`strict` refuses it) |
| `networkPolicy.extraEgress` | `[]` | More egress rules |
| `networkPolicy.strict` | `false` | `true` makes the chart refuse to render when `ingressFrom`, `apiServer.cidrs` or the `to` (or `kubelet.cidrs`) of an egress rule in use (`ai`, `metrics`, `prometheus`, `audit`, `telegram`, `mattermostCompatible`, `kubelet`, `objectStorage` and its `stsTo`) is empty, instead of only warning in the install notes |
| `persistence.*` | off | *(Deprecated)* Legacy volume for the data dir, one replica only; prefer `audit.persistence.*` for audit logs ([Persistence](#persistence)) |
| `audit.persistence.enabled` / `size` / `storageClass` / `accessModes` / `existingClaim` | `false` / `1Gi` / `""` / `[ReadWriteOnce]` / `""` | A volume for the audit log; see [Audit log](#audit-log) |
| `audit.reads` | `off` | Record who listed or opened what: `off`, `objects` or `all`; see [Reads](#reads) |
| `audit.webhook.format` / `lokiTenant` / `allowHTTP` | `ndjson` / `""` / `false` | `loki` for the push API of Grafana Loki, its tenant, and plain `http://` inside the cluster; see [Loki](#loki) |
| `audit.webhook.url` / `tokenSecret.name` / `tokenSecret.key` / `caConfigMap` | `""` / `""` / `token` / `""` | Post audit events to an HTTP endpoint; see [Audit log](#audit-log) |
| `backup.objectStorage.enabled` | `false` | Scheduled backups to S3-compatible storage (`--backup-s3-bucket` turns it on). Off: the other `backup.*` and `networkPolicy.objectStorage.*` values are not used. See [Scheduled backups](#scheduled-backups-to-object-storage) |
| `backup.objectStorage.endpoint` / `bucket` | `""` / `""` | Both required when enabled. `endpoint` is `https://…`, or `http://…` with `allowHTTP` (`K9W_BACKUP_S3_ENDPOINT`, `K9W_BACKUP_S3_BUCKET`) |
| `backup.objectStorage.prefix` | `k9w/` | Key prefix in the bucket, ending with `/`; `""` is the root of the bucket. Give each installation its own |
| `backup.objectStorage.region` | `us-east-1` | The region requests are signed for; `auto` for R2 and GCS, anything for MinIO |
| `backup.objectStorage.pathStyle` / `allowHTTP` | `false` / `false` | Bucket in the path instead of the host name (MinIO, Ceph); accept an `http://` endpoint (signed, not encrypted: for an in-cluster MinIO) |
| `backup.objectStorage.caConfigMap` | `""` | A ConfigMap with `ca.crt`, trusted for the storage instead of the system roots (not for STS) |
| `backup.objectStorage.schedule` | `0 2 * * *` | Five-field cron line in UTC, or `@hourly`, `@daily`, `@weekly` |
| `backup.objectStorage.keep` | `14` | How many scheduled backups stay, 1 to 1000. Older ones are deleted after a good upload |
| `backup.objectStorage.catchup` | `6h` | A slot missed while k9w was down runs once after the start if it is less late than this (1 minute to 168 hours) |
| `backup.objectStorage.recipients` | `[]` | The age public keys (`age1…`) the backups are encrypted to: required when enabled, at most 16. The chart checks their checksum, so a mistyped key fails `helm upgrade` instead of the rollout |
| `backup.objectStorage.includeConversations` | `false` | Include the stored assistant conversations ([ADR 0019](decisions/0019-backup-conversations-opt-in.md)) |
| `backup.objectStorage.credentials.existingSecret` / `accessKeyIdKey` / `secretAccessKeyKey` | `""` / `access-key-id` / `secret-access-key` | A Secret with an access key, mounted as files and read for every request. Exclusive with `webIdentity.roleArn`; one of the two is required |
| `backup.objectStorage.webIdentity.roleArn` / `audience` / `stsEndpoint` | `""` / `sts.amazonaws.com` / `""` | AWS IRSA: the role to assume, the audience of the projected token (never an API server audience: see [below](#object-storage-web-identity-audience)), and the STS URL (`https`, default `https://sts.<region>.amazonaws.com`, `….amazonaws.com.cn` for the `cn-` regions) |
| `backup.objectStorage.webIdentity.apiAudiences` | `[]` | The audiences of your API server, if you set `--api-audiences`: never accepted as `audience` ([below](#object-storage-web-identity-audience)) |
| `backup.objectStorage.webIdentity.stsCaConfigMap` | `""` | A ConfigMap with `ca.crt`, added to the system roots for the STS endpoint only (an STS with a private CA). `caConfigMap` is the storage's CA and does not apply to STS |
| `networkPolicy.objectStorage.to` / `ports` / `stsTo` | `[]` / `[]` / `[]` | Egress to the storage and, with a web identity, to STS. Empty `ports`: the port of `endpoint`. Empty `to`: any address on those ports (`networkPolicy.strict=true` refuses it) |
| `resources` | requests `cpu: 20m, memory: 96Mi`, limit `memory: 192Mi` | Requests and limits, either may be removed; a memory limit below `128Mi` is refused. See [Memory](#memory); large clusters need a higher limit |
| `uninstall.keepData` | `false` | `true`: `helm uninstall` keeps the state Secrets and volumes. See [Uninstall](#uninstall) |
| `stateGuard.enabled` | `true` | Admission policy that refuses to empty or delete k9w's Secrets (Kubernetes 1.30). See [What protects the state](#what-protects-the-state) |
| `startupProbe.enabled` / `periodSeconds` / `failureThreshold` / `timeoutSeconds` | `true` / `2` / `60` / `3` | `GET /healthz`; liveness and readiness start once it has succeeded |
| `podDisruptionBudget.enabled` / `minAvailable` / `maxUnavailable` | `true` / `""` / `""` | With `replicaCount` above 1. Both empty: `minAvailable: 1`; set at most one |
| `strategy` | `{}` | Replaces the Deployment strategy (default: `Recreate` with one replica, else `RollingUpdate` with `maxUnavailable: 0`, `maxSurge: 1`). `RollingUpdate` is refused with one replica |
| `topologySpreadConstraints` | `[]` | Added to the pod. A constraint without `labelSelector` selects the k9w pods |
| `podSecurityContext` | non-root UID/GID 65532, seccomp `RuntimeDefault` | `runAsNonRoot: false` is refused |
| `securityContext` | no privilege escalation, read-only root, drop `ALL` | Weakening any of these is refused by the schema, and so is `runAsUser: 0` |
| `podAnnotations`, `podLabels`, `priorityClassName`, `nodeSelector`, `tolerations`, `affinity` | empty | |
| `hostAliases` | `[]` | Extra `/etc/hosts` entries in the k9w pod (`[{ip, hostnames: [...]}]`), for a remote cluster, metrics source, S3 or chat API reached by a name without DNS |

`values.schema.json`
rejects unknown keys, an empty or non-https `externalURL`, unknown feature flags,
`system:*` or comma-separated groups, malformed durations and CIDRs, and weakened
container settings.

**Pod Security admission on the namespaces editors can change.** The chart's
`<release>-edit` role is the built-in `edit` without Secrets. It keeps `create` on pods,
`pods/exec` and `serviceaccounts`, so an editor of a namespace in `rbac.namespaces` (every
namespace with `rbac.editorClusterWide`, `kube-system` included) can start a pod, and
without Pod Security admission that pod may be privileged, mount `hostPath` or use the
namespace's ServiceAccounts, which reaches past the [protect layer](security.md#protecting-k9w-from-its-own-users).
Enforce the `restricted` (or at least `baseline`) Pod Security Standard on those
namespaces, for example `kubectl label ns <namespace> pod-security.kubernetes.io/enforce=restricted`,
and do not use `rbac.editorClusterWide` on a cluster where system namespaces
cannot take that label. An access-table `admin` row on all namespaces is cluster-admin and
is not limited by this.

**Editors and Secrets.** By default editors cannot read Secrets. `rbac.editorSecrets=namespaces`
lets `k9w:editor` read them in `rbac.namespaces` (cannot go with `rbac.editorClusterWide`; use `all`).
`all` binds a ClusterRoleBinding across every namespace (Kubernetes cannot leave a namespace out),
which is safe only because k9w hides its own Secrets from editors in both `protect.releaseNamespace`
modes — that is k9w's check, not Kubernetes': anyone using the editor group's identity on the
cluster directly (`kubectl` or another impersonating client) is not stopped by it, and editors can
read every Secret of other namespaces including ServiceAccount token Secrets and Helm release values.
Use `all` only when people reach the cluster through k9w alone ([the limit](security.md#editors-and-secrets)).
Values stay masked in k9w; `x` shows them when `features.secretReveal` is on, after a second factor,
as for admins.

**Protecting the release namespace (`protect.releaseNamespace=objects`).** In a shared namespace,
k9w hides its own objects from everyone except `k9w:super-admin`: objects named like the chart's
fullname, `k9w` or `k9w-...`, Helm release Secrets, and the existing ServiceAccount, claims and
mounted Secrets named in `serviceAccount.name`, `imagePullSecrets`, `audit.persistence.existingClaim`
(or legacy `persistence.existingClaim`), `ai.existingSecret`, `metrics.existingSecrets`,
`metrics.clusters.<id>.auth.existingSecret`, `alerts.telegram.existingSecrets`,
`alerts.telegram.clusters.<id>.existingSecret` (and legacy `alerts.telegram.existingSecret` /
`existingTokensSecret`), `alerts.mattermostCompatible.existingSecrets`,
`alerts.mattermostCompatible.clusters.<id>.existingSecret` (and deprecated `alerts.mattermost.*`),
`clusters.remote[].existingSecret`, `backup.objectStorage.credentials.existingSecret`,
`audit.webhook.tokenSecret.name`, and `ingress.tls.secretName`. Do not name other software's objects
like these; name any extra Secret of k9w's you mount (`extraVolumes`, `extraEnv`) `k9w-...` or keep
it out of the shared namespace.

Not set on purpose: `GOMEMLIMIT`. k9w sets its Go memory limit to 90% of the cgroup
memory limit by itself.

Deliberately unmapped `k9w serve` flags: `--dev-kubeconfig`, `--kubeconfig`, `--context`,
`--users-file` and `--ignore-settings` are for dev or local mode outside a cluster; `--require-2fa`
is removed (two-factor is always required with accounts); `--volume-stats-token-file` is the local
alternative to the chart's dedicated `<fullname>-volstats` ServiceAccount (`K9W_VOLUME_STATS_SERVICE_ACCOUNT`);
and `--backup-enabled` is controlled in Helm by `backup.objectStorage.enabled`. Non-`K9W_*`
environment variables such as `HTTPS_PROXY`, `NO_PROXY`, and `SSL_CERT_DIR` go in `extraEnv` (or `ai.env`).

### Declarative remote clusters

Remote clusters can be declared in `clusters.remote` (`--clusters-config`) instead of or alongside
console-managed clusters. Declared clusters appear read-only in **Admin > Clusters** and override
console-added clusters with the same `id`. Inline credentials move into `<fullname>-clusters-creds`
(never into the ConfigMap); for GitOps, prefer `existingSecret`:

```yaml
clusters:
  remote:
    # Existing Secret holding a kubeconfig:
    - id: prod
      displayName: Production
      label: PROD
      color: red
      existingSecret: k9w-cluster-prod
      kubeconfigKey: kubeconfig   # default: kubeconfig
      access:
        - {subject: group, name: k9w:viewer, role: viewer, namespaces: [default, app]}
        - {subject: user, name: alice, role: editor, namespaces: [app]}
    # Or server + token / CA in an existing Secret:
    - id: staging
      displayName: Staging
      server: https://staging-api.example.com:6443
      existingSecret: k9w-cluster-staging
      tokenKey: token
      caKey: ca.crt
```

### Extra volumes

A corporate CA that signs the API servers of remote clusters or a proxy can be added to the
system roots with a ConfigMap (`ca.crt`) and `SSL_CERT_DIR`:

```yaml
extraVolumes:
  - {name: corp-ca, configMap: {name: corp-ca}}
extraVolumeMounts:
  - {name: corp-ca, mountPath: /etc/corp-ca, readOnly: true}
extraEnv:
  - {name: SSL_CERT_DIR, value: "/etc/ssl/certs:/etc/corp-ca"}
```

Where a feature has its own CA value (`caConfigMap` of the audit webhook, Prometheus, object
storage and volume statistics), use that one.

## Enabling features

```sh
helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values --set features.exec=true
```

Each feature is also checked by the backend (`403 feature_disabled` when off), and the
shell, every write, Secret reveal and new port forward require a two-factor step-up (a TOTP code or a
passkey) within 15
minutes. Kubernetes RBAC still decides: a `k9w:viewer` gets `403` from the API server for
a delete even with `readOnly=false`.

Enable write actions, shell or Secret reveal only on a dedicated host, not under a
shared sub path (next section).

### Debug containers across multiple clusters

Global debug defaults (`features.debug`, `debug.images`, `debug.sysadminProfile`, `debug.podTTL`)
live under **Admin > Server > Debug**, while each cluster controls its own pod debug switch,
node debug switch, and node debug namespace in **Admin > Clusters > Edit > Debug** (or
declaratively via `debug.clusters.<id>`):

```yaml
features:
  exec: true
  debug: true
debug:
  clusters:
    default:
      enabled: true
      node:
        enabled: true
        namespace: ops-debug
    staging:
      enabled: true
      node:
        enabled: false
```

`debug.node.enabled` and `debug.node.namespace` remain supported as defaults for the primary
cluster (`default`). Console overrides in **Admin > Clusters > Edit > Debug** win per cluster.
Use the **Test** button on each cluster's Debug tab to verify (read-only) that the node debug
namespace exists, is not protected in k9w, allows privileged pods under Pod Security Admission
(`pod-security.kubernetes.io/enforce: privileged` or absent), and that remote clusters added by
kubeconfig have `pods/ephemeralcontainers` granted on their editor role (apply the generated
manifest from **Admin > Clusters > Edit > Access > RBAC YAML**).

The optional sweeper (`debug.sweeper.enabled: true`) is deployment-only (grants `list, delete` on
`pods` to k9w's ServiceAccount) and is shown read-only with its last-run stats in **Admin > Server > Debug**.

## Port forwarding

```sh
helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values \
  --set features.portForward=true --set portForwardOrigin=https://pf.example.com
```

`shift-f` on a pod or Service then gives a link to one of its ports, served by k9w itself
([security.md](security.md#port-forwarding), ADR [0010](decisions/0010-port-forward.md)).
The default bindings give `pods/portforward` to editors (in `rbac.namespaces`, or
everywhere with `rbac.editorClusterWide`) and admins, not to viewers.

- **Use `portForwardOrigin`.** Without it a hostile application is shown under k9w's own
  host name, where it can imitate the sign-in page, and k9w logs a warning at start (outside
  dev mode) to say so. The chart only sets the variable: its Ingress and HTTPRoute do **not** route
  the second host. Add your own rule that sends it, over TLS, to the same Service, keeps
  the `Host` header and allows WebSocket upgrades. That host serves only forwards and the
  health checks.
- **Your proxy sees the links.** The token is in the path, so an ingress or gateway writes
  it to its access log. Treat that log as secret, or drop paths under `/_pf/` from it.
- The proxy's own limits on body size, timeouts and buffering apply to forwarded traffic.
  Large downloads, event streams and WebSockets need them relaxed.
- NetworkPolicy needs no change: k9w reaches pods through the API server.
- Forwards are listed in the Secret `k9w-portforwards`, so a link works on every replica and
  goes on working after a restart or an upgrade, until it expires, is idle too long, is
  stopped or its session ends ([security.md](security.md#port-forwarding)).

## AI assistant

The assistant reads the cluster with the user's identity, cannot write, and turns a fix into a proposal that a person confirms (ADR [0008](decisions/0008-ai-assistant.md), [security.md](security.md#ai-assistant)). **When it is on, cluster data a user can read is sent to the model provider.** It is off by default, and the chart renders nothing for it unless `ai.enabled=true`. Keep `ai.enabled: true` to initialize the assistant at pod start (required before toggling `feature-ai` live in **Admin > Security**); when off at start, turning it on requires `helm upgrade`.

There are two ways to set the assistant up. They can be mixed: the file gives the starting point, and a configuration saved in the admin console replaces it completely until an admin resets it.

- **In the admin console (no `ai.config`).** Install with `--set ai.enabled=true`, sign in as an admin and open section AI (key `5` in the console, or `:aiadmin`). Add providers, models, allowed groups and limits, and set an API key per provider (or let users add their own). Nothing is restarted. The chart creates the Secret `k9w-ai` empty for this and lets k9w `get` and `update` it by name; k9w never creates it, so without the chart's Secret the page is read-only and says so. The key `5` and `feature-ai` are explained in [keybindings.md](keybindings.md#ai-admin-section-aiadmin-section-5).
- **In the chart values (`ai.config`)**, the steps below.

1. Put each API key in a Secret in the release namespace (or set `apiKey` directly in the provider and keep the values file out of git). Each key of the Secret becomes a file:

   ```sh
   kubectl -n k9w create secret generic k9w-ai-keys --from-file=anthropic=./anthropic.key
   ```

2. Describe the providers in `ai.config` and point `apiKeyFile` at the mounted file. A values file:

   ```yaml
   ai:
     enabled: true
     existingSecret: k9w-ai-keys
     config:
       providers:
         - id: claude
           type: anthropic            # anthropic, openai, or openai-compatible
           apiKeyFile: /etc/k9w/ai/keys/anthropic
           # baseURL: ""              # optional gateway/proxy; default: the provider's API
           models:
             - {id: claude-opus-5-5, label: Claude Opus 5.5}
             - {id: claude-haiku-5-5, label: Claude Haiku 5.5}
         - id: local                  # local model server, no key needed
           type: openai-compatible
           baseURL: http://ollama.ai:11434/v1   # required for openai-compatible
           allowInsecure: true        # needed for an http:// baseURL
           models:
             - {id: qwen3}
       allowedGroups: [k9w:editor, k9w:super-admin]
   networkPolicy:
     ai:
       enabled: true
   ```

   ```sh
   helm upgrade --install k9w deploy/helm/k9w -n k9w --reuse-values -f ai-values.yaml
   ```

3. Check the keys and the connection from inside the pod:

   ```sh
   kubectl -n k9w exec deploy/k9w -- k9w ai check
   ```

   It sends one tiny request to every model and prints `ok` or `FAIL` with a reason for each. It reads `K9W_AI_CONFIG`, which the chart sets, so it checks the file configuration only; use the check button of the admin console for a configuration saved on the web.

What the chart does when `ai.enabled=true`:

- Creates the ConfigMap `<fullname>-ai` (`k9w-ai` for a release called `k9w`; not the Secret of the same name) with `ai.config`, mounted read-only at `/etc/k9w/ai/config.yaml`, only when `ai.config` is not empty.
- Mounts `ai.existingSecret`, or the Secret it makes from `ai.config.providers[].apiKey`, read-only at `/etc/k9w/ai/keys/`, if set.
- Sets `K9W_FEATURE_AI=true`, and `K9W_AI_CONFIG=/etc/k9w/ai/config.yaml` when `ai.config` is set, then your `ai.env`.
- Adds a checksum of the ConfigMap to the pod annotations (`checksum/ai-config`), so a changed `ai.config` restarts the pod. A changed Secret value does not: run `kubectl -n k9w rollout restart deploy/k9w`.
- Refuses to render an `ai.config` without `providers`. With no `ai.config` at all it renders: there is simply no provider until an admin adds one. The configuration file itself is checked by k9w at start; a bad file, a missing key file or an empty environment variable stops the pod with a message that names the provider and the field, never the key.

Notes:

- **The Secret `k9w-ai` is part of the install.** The chart always creates it (empty, `helm.sh/resource-policy: keep`) and grants `get` and `update` on it by name, as for `k9w-users` and `k9w-keys`, with no `create`. API keys set in the admin console or by users are stored in it, sealed with the `ai-key` of `k9w-keys` (added by k9w at its next start when the Secret lacks it). Read access to both Secrets can decrypt them; see [security.md](security.md#ai-assistant).
- **Usage counters are in the Secret `k9w-ai-usage`.** The admin console shows one total, and daily token limits hold over restarts and over all replicas, give or take about 10 seconds of use ([details](security.md#keys-and-settings-stored-on-the-web)). Conversations are stored encrypted in the Secrets `k9w-conv-0` … `k9w-conv-15` (key `conv-key` in `k9w-keys`) for up to 7 days without use, at most 10 per user; any replica continues them and a restart keeps them ([ADR 0014](decisions/0014-central-conversations.md)).
- **API keys never go into the ConfigMap.** It is readable by anyone who can read ConfigMaps in the namespace. A provider's `apiKey` in the values is moved by the chart into a Secret; the file format itself has no key field. Use `apiKey` in the provider, `apiKeyFile` (with `ai.existingSecret`) or `apiKeyEnv` (with `ai.env` and a `secretKeyRef`).
- **Egress.** `networkPolicy.ai.enabled=true` adds a rule for TCP on `networkPolicy.ai.ports` (default 443); with `networkPolicy.ai.to` empty it allows any address, because a public provider has no stable address. Narrow it with `networkPolicy.ai.to` (an `ipBlock` for a provider range, or a `namespaceSelector` and `podSelector` for a model inside the cluster, with the matching `ports`, such as 11434 for Ollama). The ports of the `baseURL`s in `ai.config.providers` are added by themselves (not with `networkPolicy.strict`); a provider added later in Admin > AI is not seen by the chart, so its port goes in `ai.ports`. **On the default values the switch changes nothing for a provider on 443 or 6443:** the API server rule has no `networkPolicy.apiServer.cidrs`, so it already lets the pod reach any address on those ports, and `ai.to` does not narrow them. Only once `apiServer.cidrs` is set does the AI rule decide: then, with `networkPolicy.ai.enabled=false`, the assistant cannot reach its provider (unless `extraEgress` allows it). If you reach the provider through a proxy, set `HTTPS_PROXY` and `NO_PROXY` in `ai.env`, and allow egress to the proxy instead.
- **Who may use it.** `allowedGroups` in the file (default `k9w:editor` and `k9w:super-admin`, every entry starting with `k9w:`). Groups should also be in `auth.groups`, or nobody has them.
- **Writes.** With `features.readOnly=true` (the default), a proposal is shown as an explanation and cannot be confirmed. With `readOnly=false` a person can confirm it, after a two-factor step-up.
- **Cost.** `limits.requestsPerMinute` and `limits.tokensPerDay` default to 20 requests per minute and 2 000 000 tokens per day per user when the configuration does not set them; an admin can change both in the console (section AI). Written as `0` a limit means unlimited, which is what configurations saved before these defaults hold. Set a spending cap at the provider too.
- **Memory.** The assistant adds nothing to idle memory. A conversation holds up to 1 MiB (long ones are compacted before that), and a pod keeps at most 100 in memory; the `192Mi` limit needs no change.

### Metrics (Prometheus)

The assistant and Right-sizing share one Prometheus-compatible metrics source per cluster (Prometheus, Thanos, VictoriaMetrics, Mimir) for CPU, memory, restarts, throttling, OOM kills, network, disk and volume history. Without one, the assistant still works using what the API server gives (`usage`, events, logs). **What it needs there:** cAdvisor (the kubelet's `/metrics/cadvisor`), kube-state-metrics and node-exporter scraped by that server (kube-prometheus-stack and most agents do). If a series is missing, the answer is "no data" and the assistant says an exporter may be missing.

If that server also scrapes systems outside the cluster (a MongoDB exporter, node-exporter on virtual machines, blackbox probes), the assistant finds them by the labels of their `up` and `probe_success` series and reads their metrics. Give targets labels that people and alerts use, such as the host name. A `filter` on the source applies to them too: a host whose series lack the filtered label is not found.

**PromQL does not know Kubernetes permissions**, so k9w never lets the model write a query: it fills fixed templates and, before each query, checks that the person may list the pods (or nodes) it names. Node metrics show every namespace's load on the node. See [security.md](security.md#metrics-from-a-prometheus) before you turn it on. Raw PromQL for `k9w:super-admin` (`allowRawPromQL: true`) is a separate per-cluster switch, off by default.

```yaml
metrics:
  clusters:
    default:
      url: http://prometheus-server.monitoring.svc:9090
      auth:
        type: bearer                 # none, bearer or basic
        existingSecret: prom-token   # key `token` of this Secret, mounted as a file
      # caConfigMap: prom-ca         # a ConfigMap with ca.crt, for an https url with a private CA
    prod:
      url: http://prometheus.monitoring.svc:9090   # remote *.svc routes through prod's API server (services/proxy; auth.type: none)
    staging:
      url: https://mimir.example.com/prometheus
      direct: true                   # dial directly from k9w instead of services/proxy
      filter: 'cluster="staging"'    # injected into every selector on a shared server
      auth:
        type: bearer
  existingSecrets: k9w-metrics-creds # optional Secret keyed by cluster id (e.g. staging)
networkPolicy:
  metrics:
    enabled: true
    ports: [9090, 443]
    to:
      - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: monitoring}}
```

| Value | Default | Meaning |
|---|---|---|
| `networkPolicy.metrics.enabled`, `.to`, `.ports` | `false`, `[]`, `[9090, 8428]` | Egress to the per-cluster metrics sources (`metrics.clusters` or set per cluster in Admin > Clusters). The ports of the URLs in `metrics.clusters` are open by themselves, except with `networkPolicy.strict`; for a source set in the console, switch this on and add its port (such as `8481` for VictoriaMetrics `vmselect`). Remote `*.svc` URLs proxy through the target cluster API server automatically without needing direct Prometheus egress; set `direct: true` when reaching an ingress or central multi-cluster server |

Direct URLs are checked like a model provider's (`ai.allowCidrs`, `ai.denyCidrs`): in a cluster, loopback and k9w's own API server are refused, private addresses (the usual place of a Prometheus) are allowed, and no redirect is followed. Declarative sources render into ConfigMap `<fullname>-metrics` (mounted at `/etc/k9w/metrics/config.yaml`, `--metrics-config`) and Secret `<fullname>-metrics-secrets` (for inline `auth.secret` or `metrics.secrets`, never in the ConfigMap), and rotated files are re-read safely without restarting the pod. A source saved in **Admin > Clusters** (`p`) wins for that cluster until `<Reset to Helm values>`, and turns `allowRawPromQL` off. Per-cluster AI model access (`all`, `selected`, or `off`) is set in **Admin > Clusters > General**.

**Upgrading from 0.1.5:** `ai.metrics.prometheus` and `networkPolicy.prometheus` in Helm values are deprecated but still read for the primary cluster (with deprecation notes in `NOTES.txt`) until you move to `metrics.clusters.default` and `networkPolicy.metrics`. A Prometheus saved earlier in **Admin > AI** (`k9w-ai`) also keeps working for both Right-sizing and the assistant on the primary cluster until replaced in **Admin > Clusters** or `metrics.clusters.default`.

### When a Helm value seems to have no effect

Most values are defaults that the console can replace without a restart. What was saved there wins, also
over a later `helm upgrade`:

| Values | Replaced by | Back to the Helm value |
|---|---|---|
| `metrics.clusters.<id>` | Admin > Clusters > Metrics | `<Reset to Helm values>`, then Save |
| `alerts.enabled`, `rightsizing.enabled`, `trafficMap.enabled`, `trafficMap.source` | The per-cluster switch or source | Set the field back to the Helm value |
| `ai.config` (all of it) | Any save in Admin > AI | `<Reset to Helm values>` there (`r`) |
| `features.*`, `debug.images`, `debug.sysadminProfile`, `debug.nodeRole`, `debug.podTTL`, session and shell timeouts, `logLevel`, `timezone` | Admin > Server and Security | `↺` on the row, then Save |
| `debug.clusters.<id>`, `debug.node.*` | Admin > Clusters > Edit > Debug | Set back to deployment value in Debug tab, or clear override |

A field you set in the Helm values is disabled in the console (badge `Helm`, its tooltip gives the
`helm upgrade --set` key) and the server refuses to change it; the fields you leave out edit in the console
directly. See [Set by Helm, set in the console](wiki/Configuration-Sources.md#set-by-helm-set-in-the-console).

A pod reads its Secrets and CA ConfigMaps given by name (`alerts.telegram.existingSecrets`, `alerts.mattermostCompatible.existingSecrets`, per-cluster `existingSecret`, legacy `alerts.telegram.existingSecret`/`existingTokensSecret`, `ai.existingSecret`,
`audit.webhook.*`, `clusters.remote[].existingSecret`) at its start. After changing one of them outside Helm, run
`kubectl -n k9w rollout restart deploy/k9w`. The Secrets of `metrics` and of the scheduled backups are re-read.

## Right-sizing

Off by default (it was on before 0.1.4). The chart value (`rightsizing.enabled` / `--rightsizing`) is only the default: a `k9w:super-admin` switches right-sizing on or off **per cluster** in **Admin > Clusters > General** (`ClusterEditModal`, or shortcut `R`), with a step-up, audited as `rightsizing_switch` and stored in `k9w-clusters`, so every replica follows within seconds without a restart and that choice wins over the chart until it is set back to the chart's value. When off on a cluster, k9w does no metrics-server sampling (on the primary cluster) and no Prometheus query, hides `:rightsizing`/`:rsz` and the assistant's `rightsizing` tool on that cluster, and answers `403 feature_disabled` ("right-sizing is off"). Stored hourly samples stay in `k9w-rightsizing` so switching back on continues them. The chart renders the ClusterRole for pod metrics only with `rightsizing.enabled=true` (a Prometheus-compatible source needs no such role). The view `:rightsizing` compares the requests and limits of Deployments, StatefulSets and DaemonSets with their real use and suggests values; applying one needs `features.readOnly=false` and the right to patch the workload.

Each cluster's metrics source uses a single Grafana-style Prometheus-compatible URL (`http://prometheus:9090`, `http://victoria-metrics:8428`, `http://vmselect:8481/select/<tenant>/prometheus`, Thanos, Mimir). On remote clusters, in-cluster `*.svc` addresses automatically proxy through the target cluster's Kubernetes API server (`services/proxy`, requiring `auth.type: none` and re-applying `rbac.yaml` to install the `k9w-metrics-proxy` Role/RoleBinding), whereas central/ingress/LB monitoring servers set `direct: true` and an optional PromQL label `filter` (e.g. `cluster="prod"`) injected into every Right-sizing and AI query. Without a metrics source on the primary cluster, k9w samples `metrics-server` itself into `k9w-rightsizing` (up to 30 days).

| Value | Default | Meaning |
|---|---|---|
| `metrics.clusters` | `{}` | Declarative per-cluster Prometheus-compatible sources (`default` for primary cluster, or remote cluster id), used by Right-sizing and AI `query_metrics`. Console overrides in Admin > Clusters (`p`) win per cluster |
| `metrics.clusters.<id>.url` | required | http or https URL (include `/select/<tenant>/prometheus` directly for VictoriaMetrics cluster) |
| `metrics.clusters.<id>.direct` | `false` | Dial URL directly from k9w instead of proxying remote `*.svc` addresses through the target cluster's API server |
| `metrics.clusters.<id>.filter` | `""` | Optional PromQL label matcher list (e.g. `cluster="prod"`) injected into every query on shared monitoring servers |
| `metrics.clusters.<id>.auth.type` / `.username` | `none` / `""` | `none`, `bearer` or `basic` (with `username`) |
| `metrics.clusters.<id>.auth.secret` | `""` | Inline token or password; non-empty values move automatically into Secret `<fullname>-metrics-secrets` |
| `metrics.secrets` | `{}` | Map `{<cluster id>: <token or password>}` stored in Secret `<fullname>-metrics-secrets` (excludes `metrics.existingSecrets` and duplicate `auth.secret`) |
| `metrics.existingSecrets` | `""` | Existing Secret whose keys are cluster ids holding tokens or passwords, mounted at `/etc/k9w/metrics/secrets/` |
| `metrics.clusters.<id>.auth.existingSecret` / `.secretKey` | `""` / `token` | Per-cluster existing Secret holding the credential at `secretKey` |
| `metrics.clusters.<id>.caConfigMap` | `""` | Existing ConfigMap with key `ca.crt` for self-signed https metrics servers |
| `metrics.clusters.<id>.insecureSkipTLSVerify` | `false` | Skip TLS certificate verification (excludes `caConfigMap`; prefer a CA) |
| `metrics.clusters.<id>.timeout` | `10s` | Query timeout, 1s to 60s |
| `metrics.clusters.<id>.allowRawPromQL` | `false` | Let `k9w:super-admin` run raw PromQL on this cluster through the AI assistant |
| `rightsizing.enabled` | `false` | The default of the switch, and the ClusterRole to list pods and pod metrics |
| `rightsizing.sampleInterval` | `1m` | How often metrics-server is sampled (30s to 10m) |
| `rightsizing.retentionDays` | `30` | How long own samples are kept (1 to 30); 30 serves the 30d period |

## Telegram alerts

> [!TIP]
> For a unified walkthrough covering Telegram, Mattermost-compatible channels, copy-pasteable Helm examples, DM-only mode and troubleshooting, see the wiki guide [Chat alerts and assistant setup](https://github.com/QuanBlue/k9w/wiki/Chat-Alerts-Setup).

k9w can send alerts to Telegram **per cluster** and let each cluster's linked group ask the AI
assistant read-only questions. Each cluster has its own on/off switch, bot token, linked group,
alert rules, repeat/hourly limits and assistant identity. If you want several clusters to share a
bot or a Telegram group, enter the same bot token and link the same group on each cluster (k9w
runs one Telegram poller per unique bot token and tags every message with the cluster name). k9w
only makes outbound HTTPS requests to `api.telegram.org` (long polling): nothing has to reach k9w
from the internet. Read [security.md](security.md#telegram-alerts) first: what is sent leaves your
network, and everyone in the group reads it.

1. In Telegram, talk to `@BotFather`: `/newbot`, pick a name, keep the token.
2. Give k9w the token(s) in one of three ways.

   **In the admin console** (no Secret, no restart, works for primary and every remote cluster):
   open **Admin > Clusters**, pick a cluster and press `n` (or click its alerts button). Turn on the cluster's switch, paste its bot token under *Switch
   & bot*, and press `s` (*Save*). In a cluster, still set `alerts.enabled: true` in the Helm
   values when you want the chart to create the primary cluster's read-only ClusterRole and the
   Telegram egress NetworkPolicy (leave the `alerts.telegram` token values empty). Setting or
   clearing a bot token, linking/unlinking a group, and changing the group assistant settings need
   `k9w:super-admin` with a second factor; a cluster's own `k9w:cluster-admin` may view its alerts,
   toggle its switch, edit its rules and limits, and send a test message. Changes are audited with
   `cluster=<id>` (`alert_token`, `alert_switch`, `alert_settings`, without the token). Each
   cluster's token is sent once, kept sealed (AES-256-GCM bound to that cluster, under the key of
   the assistant's API keys) in the Secret `k9w-alerts`, and never returned by any route: the
   dialog only says that a token is set and where it comes from. Changes apply within seconds, on
   every replica.

   **In the Helm values** (map keyed by cluster id — `default` for the primary cluster, or remote
   cluster id — mirroring `metrics.clusters`): inline `token` values are moved into the
   chart-managed Secret `<fullname>-alerts-tokens` and mounted read-only at
   `/etc/k9w/alerts/tokens/`. You can also set an optional declarative `chatId` (negative int64
   Telegram group chat ID; rendered into ConfigMap `<fullname>-alerts-config`, winning over
   `/link` and shown read-only as `Set in the deployment (Helm)` in the console). Keep values files
   with tokens out of git, or pass them on the command line:

   ```sh
   helm upgrade --install k9w ... \
     --set alerts.telegram.clusters.default.token="$PRIMARY_BOT_TOKEN" \
     --set alerts.telegram.clusters.prod.token="$PROD_BOT_TOKEN"
   ```

   **From existing Secrets of k9w's namespace** (GitOps / External Secrets friendly; keep tokens
   out of shell history and Helm release Secrets): use top-level `alerts.telegram.existingSecrets`
   (one Secret whose keys are cluster ids) or per-cluster `alerts.telegram.clusters.<id>.existingSecret`
   (with optional `secretKey`, default `token`):

   ```sh
   # One shared Secret: one key per cluster id ("default" for the primary cluster)
   kubectl -n k9w create secret generic k9w-telegram-tokens \
     --from-file=default=./primary-bot-token.txt \
     --from-file=prod=./prod-bot-token.txt
   ```

   **Precedence & migration from legacy keys.** For any cluster, a deployment token or `chatId`
   **wins** over console values (`409 token_from_file` / `409 config_from_file`). Clusters without
   a deployment entry keep using their console settings. Legacy keys from v0.4 (`alerts.telegram.token`,
   `alerts.telegram.tokens`, `alerts.telegram.existingSecret` + `tokenKey`, and
   `alerts.telegram.existingTokensSecret`) remain supported for upgrades with a deprecation warning
   in `NOTES.txt`; `alerts.telegram.clusters.<id>` wins over legacy keys for the same cluster:

   - `alerts.telegram.token` → `alerts.telegram.clusters.default.token`
   - `alerts.telegram.tokens.<id>` → `alerts.telegram.clusters.<id>.token`
   - `alerts.telegram.existingSecret` + `tokenKey` → `alerts.telegram.clusters.default.existingSecret` + `secretKey`
   - `alerts.telegram.existingTokensSecret` → `alerts.telegram.existingSecrets`

   All chart-created and referenced alert token Secrets are treated as k9w's own Secrets and hidden
   from non-super-admins.

3. Turn it on. `alerts.enabled` (`--alerts`) is the default of the primary cluster's switch (remote
   clusters default to off); once an admin uses a cluster's switch in the console, the stored
   switch wins for that cluster across every replica without a restart. The rest of the values:

   ```yaml
   alerts:
     enabled: true
     telegram:
       existingSecrets: ""               # optional: existing Secret with keys named by cluster id
       clusters:
         default:
           token: ""                     # moved to <fullname>-alerts-tokens
           # name: "Ops Telegram"        # optional display name (max 64 chars; wins over console)
           # chatId: -1001234567890      # optional declarative group chat ID (wins over /link)
           # receive: true               # false = send-only, needs chatId (one bot for several installs)
           # existingSecret: ""          # optional per-cluster Secret (excludes token)
           # secretKey: token
         prod:
           existingSecret: tg-prod-bot
       pollTimeout: 30s
     rateLimit:
       questionsPerHour: 20
       questionsPerUserPerMinute: 5
     publicURL: ""              # the link in messages; empty: externalURL
     certificateExpiry: false   # see below
   ```

4. Add the bot to the group.
5. Link the group in one of three ways:
   - **Link code (console):** generate a one-time link code (`l` or **`Link code`**) in **Admin > Clusters > Edit > Alerts > Channels** (`n`) and send `/link <code>` in the group within 10 minutes.
   - **Chat ID (console):** paste the numeric chat ID directly into **Group / chat** (e.g. `-1001234567890`; find the number in the URL on `web.telegram.org` and prefix `-100` for supergroups; positive IDs work for a private chat with the bot) and save. Clearing the input on a web-linked channel unlinks it on Save.
   - **Helm:** set `alerts.telegram.clusters.<id>.chatId` in Helm (wins over console links; group title is resolved lazily via `getChat`).
   Press `t` (or the `▶` channel button) to send a test message.

**One bot for several k9w installs.** Telegram lets only one program read a bot's messages
(`getUpdates`); a second reader makes the channel show `Another program reads this bot's messages
(Telegram allows only one) … (telegram: 409 Conflict)`. Sending has no such limit. To share one bot,
keep **Receive messages** on in one place only and turn it off on the other channels (console: the
**Receive messages** row of the Telegram channel; Helm: `alerts.telegram.clusters.<id>.receive: false`).
A send-only channel needs a **Chat ID** (`chatId` in Helm; saving without one is refused) and only
sends alerts: k9w never calls `getUpdates` for it, so the link code, bot commands, the assistant in
Telegram (and the **Ask AI** button) and private pairing / Secret view through that bot are off for it.
If another channel of the same k9w uses the same bot with **Receive messages** on, k9w reads that bot
once, for that channel. Or give each k9w its own bot. Mattermost-compatible channels are not affected.

**Privacy mode and several bots in one group.** With BotFather's privacy mode on (the default), a
bot in a group receives `/cmd@thisbot`, replies to its own messages, and general `/cmd` only when it
was the last bot to post. When several k9w bots share one Telegram group, make every k9w bot a
group admin (no rights needed) or disable privacy mode in `@BotFather`: every form (`/ask@bot …`,
`/ask @bot …` with any spaces, `/ask … @bot`, and `@bot …`) then reaches the named bot, and an
unnamed `/ask …` (or bare `/ask`) is answered only by the bot users addressed most recently in that
group (remembered for 24 hours across restarts; in a fresh group, only the bot administrator with
the lowest Telegram user ID answers). As an alternative without group admin (privacy mode on),
an unnamed `/ask …` goes only to the bot that posted last, `/ask@bot …` (no space, or picked from
the command list) always reaches the named bot, and a bot that receives `/ask @otherbot …` in
privacy mode replies (at most once a minute per group) advising either making each k9w bot a group
admin or using `/ask@otherbot …` with no space. Reply to any message in the group with `/ask@botname …` to ask about
it, even if k9w never received the original separately. With **Reply in another chat**, select the
text to quote first because Telegram only sends k9w the quoted part. When several clusters share a
group under one bot, replying to a cluster's alert message routes the follow-up to that cluster
automatically; for a new question, start with `<cluster-id> <question>` (for example
`/ask <cluster-id> …` or `@botname <cluster-id> …`) to pick a cluster.

**Codes sent to the group by mistake.** The bot cancels a `/pair` code it sees in a group and points
to the private chat. To let it also delete the message, make the bot a group admin with the right to
delete messages.

**Private chat.** After `:telegram` pairing and a 6-digit code, a person can ask questions and ask for
changes with their own rights. A change is only prepared there: `Review in k9w` opens it, and it is
approved in k9w ([ADR 0023](decisions/0023-changes-from-telegram.md)). Two switches of the cluster
(Admin > Clusters, `n`) are for Secrets, both off by default: `Private Secret links` answers `/secret`
with a one-time link, and `Secrets in private chat` with the values, in a message deleted after a minute.

**The rules** are configured per cluster and run an independent watcher for every cluster whose
switch is on (nothing runs for clusters with alerts off). On the primary cluster, the chart gives
k9w's own ServiceAccount `get` and `list` on pods, nodes, persistent volume claims, Deployments,
StatefulSets, DaemonSets, Jobs, CronJobs and HorizontalPodAutoscalers (ClusterRole
`<cluster>-alerts`). Remote clusters use their configured client, which needs `list` on the
resources checked by its enabled rules. See [Alerts settings](api.md#appendix-o-alerts) for rule defaults.
Two rules need more:

- *Volume almost full* (`pvcusage`) needs `volumeStats.enabled` ([Volume statistics](#volume-statistics)),
  available on the primary cluster only.
- *Certificate expiring* (`certexpiry`) needs `alerts.certificateExpiry: true` on the primary
  cluster (which gives k9w's own ServiceAccount `list` on the Secrets of every namespace), or
  `secrets: list` on a remote cluster's credential. It reads the end date of certificates of type
  `kubernetes.io/tls` and keeps nothing else.

Objects in protected namespaces, and k9w's own, are never named in the group.

**The assistant** in each cluster's group needs `ai.enabled` and a model with a shared key. It uses
the same limits and records as any account, under the name `_telegram` for the primary cluster and
`_telegram-<cluster>` for remote clusters.

**Without `alerts.enabled`** (and without a primary-cluster token/config entry or shared
`existingSecrets` in Helm), the chart does not give k9w the rights to read primary-cluster pods and
nodes. If no `alerts.telegram` token values or Secrets are set either, it also leaves out Telegram
egress, so turning a cluster's switch on in the console cannot reach Telegram until `alerts.enabled:
true` or a token source is configured (and you can still turn the primary cluster's switch off in
the console).

**NetworkPolicy.** With `alerts.enabled` or any `alerts.telegram` token source, the policy allows
TCP 443 for Telegram (`networkPolicy.telegram`). `networkPolicy.strict` needs
`networkPolicy.telegram.to`, for example Telegram's published ranges (check them, they can change):

```yaml
networkPolicy:
  telegram:
    to:
      - ipBlock: {cidr: 149.154.160.0/20}
      - ipBlock: {cidr: 91.108.4.0/22}
```

Behind an egress proxy, set `HTTPS_PROXY` through `extraEnv` and point `to` at the proxy.

**Replicas.** One replica leads the alert watchers and Telegram pollers: the one holding a claim in
the Secret `k9w-alerts`. When it stops, another takes over (at once on a clean shutdown, else
within about a minute). Switch and settings changes made on any replica are picked up by the leader
within seconds. Rate limits of questions are counted by the leader and start again when it changes.

**Upgrade from older releases.** On first start against a v1 `k9w-alerts` Secret or `alerts.json`
file, k9w automatically migrates the previous global settings, sealed bot token (re-sealed with
cluster-bound AAD), linked group, switch and runtime state to the primary cluster (`default`). In
local mode, k9w writes a `0600` backup of the original file to `alerts.json.v1.bak` before saving
the v2 format.

**Outside a cluster** (local mode): start `k9w` with accounts and configure each cluster's switch,
bot token, group and rules in Admin > Clusters (`n`) (sealed tokens are stored
in `alerts.json` next to the users file), or pass
`k9w --alerts --alerts-telegram-token-file=./token` for the primary cluster (the file wins for the
primary cluster). The state is in `alerts.json` next to the users file.

## Alerts from Prometheus and vmalert

k9w can receive the alerts of Prometheus and vmalert as Alertmanager does ([ADR 0029](decisions/0029-alertmanager.md)).
The receiver is off by default. With `alerts.receiver.enabled=true` k9w listens on port `9094` (`--alerts-listen`), apart
from the web port: no session, no UI, only these routes, each with an **ingest token** of one cluster:

- `POST /alertmanager/<cluster>/api/v2/alerts` — what Prometheus 2.x and 3.x and vmalert send;
- `POST /alertmanager/<cluster>/webhook` — the body of an Alertmanager `webhook_config` (version `4`).

`<cluster>` is `default` for the primary cluster or the id of a remote cluster. A `cluster` label in the alerts is only a
label.

1. **Make a token.** A super-admin calls the
   [API](api.md#alerts) (`POST /api/admin/clusters/<id>/alerts/tokens`, with a step-up). The secret (`k9wa_…`) is shown
   once; k9w keeps only its SHA-256. A cluster has at most 10 tokens; a token can be rotated (the old secret stops at once)
   and revoked (on every replica within 10 seconds). Creating, rotating and revoking are in the audit log without the secret.
   Put the secret in a Secret of the sender's namespace.
2. **Let the sender reach the port.** The NetworkPolicy allows the port from the namespaces labelled
   `k9w.io/alerts-sender=true` (`kubectl label ns monitoring k9w.io/alerts-sender=true`), or from `alerts.receiver.from`.
   From outside the cluster set `ingress.alertsReceiver.enabled=true`: the same two routes are then also served on the web port, so the normal Ingress (with its TLS) carries them; point the sender at its host and `ingress.path`.
3. **Point the sender at k9w.** In the cluster, the address is `http://<fullname>.<namespace>.svc:9094` (the Service has the
   port `alerts`).

Prometheus:

```yaml
alerting:
  alertmanagers:
    - scheme: http
      path_prefix: /alertmanager/default      # or /alertmanager/<cluster id>
      authorization:
        type: Bearer
        credentials_file: /etc/prometheus/secrets/k9w-alerts/token
      static_configs:
        - targets: ['k9w.k9w.svc:9094']
```

kube-prometheus-stack (`values.yaml`; the token Secret `k9w-alerts-token` has the key `token` and is mounted with
`prometheus.prometheusSpec.secrets`):

```yaml
prometheus:
  prometheusSpec:
    secrets: [k9w-alerts-token]
    additionalAlertManagerConfigs:
      - scheme: http
        path_prefix: /alertmanager/default
        authorization:
          type: Bearer
          credentials_file: /etc/prometheus/secrets/k9w-alerts-token/token
        static_configs:
          - targets: ['k9w.k9w.svc:9094']
```

vmalert (Prometheus' port is not involved; the notifier is k9w):

```text
-notifier.url=http://k9w.k9w.svc:9094/alertmanager/default
-notifier.bearerTokenFile=/etc/vmalert/k9w/token
```

The VMAlert resource of the VictoriaMetrics operator:

```yaml
spec:
  notifiers:
    - url: http://k9w.k9w.svc:9094/alertmanager/default
      bearerTokenSecret: {name: k9w-alerts-token, key: token}
```

Limits (every drop is counted by reason and shown by `GET /api/admin/clusters/<id>/alerts/receiver`):
a body of 1 MiB, 1000 alerts per request, 40 labels and 40 annotations per alert, label values cut to 1 KiB and
annotations to 4 KiB, `alertname` required, 20 requests a second per token (burst 40), and 2000 active external alerts
per cluster. An alert without `endsAt` lasts 5 minutes (`resolve_timeout`); one with an `endsAt` in the past is resolved.
Prometheus periodically re-sends firing alerts, which keeps them alive. When sends stop, they resolve on their own.

Any replica accepts requests. The external alerts and the hashed tokens are kept in the Secret `k9w-alertmanager`, written
every 5 seconds and only when something changed, so a restart or another replica loses nothing. The receiver paths on the `--alerts-listen`
listener have no base path: a sub path for k9w (`ingress.path`) does not apply to it, but does to the same routes on the web port
(`ingress.alertsReceiver`). The Secret is
shared by all clusters (1 MiB, compressed values, at most 512 KiB per cluster before the write is refused with a message in
the receiver status), so keep the number of external alerts reasonable. The silences, the notification log, the alert
routing of each cluster and its history are kept in the same Secret. Silences and the notification log move there from
`k9w-alerts` on upgrade. A backup of the Alertmanager store holds the routing and silences of each cluster.

### Alert routing

k9w's own alerts and the received ones go through the same Alertmanager engine, per cluster: routing, grouping, silences,
inhibition and time intervals, with Alertmanager grouping and timing. Without a configuration of its own, a cluster uses the one k9w
generates from its alert settings: one receiver `default` that sends to every enabled channel, `group_by: [alertname]`,
`group_wait: 30s`, `group_interval: 5m`, `repeat_interval` the repeat hours of the settings, and these inhibit rules:

- `K9wClusterUnreachable` mutes the other alerts of the cluster k9w cannot reach;
- `K9wNodeNotReady` mutes the alerts of the pods on that node (`equal: [node]`);
- a `critical` alert mutes the `warning` alert of the same `alertname` and `namespace`;
- a kube-prometheus alert mutes k9w's alert on the same object (`KubePodCrashLooping` → `K9wCrashLoop`, `KubeJobFailed` →
  `K9wJobFailed` on `job_name`, `KubeDeploymentReplicasMismatch` → `K9wWorkloadUnavailable`, `KubeHpaMaxedOut`,
  `KubePersistentVolumeFillingUp`, `KubeNodeNotReady`, `KubePodNotReady`, `KubeContainerWaiting`).

A cluster admin or super-admin can replace it in the [API](api.md#appendix-o-alerts) with an `alertmanager.yml` that has
`route`, `receivers`, `inhibit_rules`, `time_intervals` and `global.resolve_timeout` only (64 KiB at most). A receiver
sends to its `webhook_configs` and to the k9w channels bound to it, optionally with its own title and text (Alertmanager
template data and functions; cut at 4096 characters for Telegram and 16 000 for Mattermost-compatible, 2 seconds at most;
when it fails, the default message is sent and the error is in the status). A template loops only over the data (`range
.Alerts`, at most two levels) and cannot define or call other templates. The generated configuration has the inhibit
rules above; one of your own has only those it lists (the view offers them).

With Helm, `alerts.clusters.<id>.config` sets top-level sections of a cluster's YAML (any of `route`, `receivers`,
`inhibit_rules`, `time_intervals`, `global`) and locks just those sections. The value `alerts.clusters.<id>.bindings` locks the whole map of receiver bindings
(`{<receiver>: {channels: [<channelId>], template: {title, text}}}`). Other sections come from the console or the
generated configuration. Saving a different locked value returns `409 helm_managed`.

```yaml
alerts:
  clusters:
    default:
      config: |
        route:
          receiver: ops
          group_by: [alertname, namespace]
          routes:
            - matchers: [severity="critical"]
              receiver: oncall
              repeat_interval: 1h
        receivers:
          - name: ops
          - name: oncall
            webhook_configs:
              - url: https://oncall.example.com/k9w
networkPolicy:
  alertWebhooks:
    enabled: true
    to: [{ipBlock: {cidr: 203.0.113.10/32}}]
    ports: [443]
```

Webhook URLs follow the outbound address rules of k9w when saved and when called; with a NetworkPolicy, open them with
`networkPolicy.alertWebhooks` (with `networkPolicy.strict`, `to` is required). The rule **Alert source silent** (off by
default) fires when a cluster received external alerts in the last day and then nothing for 15 minutes; keep an
always-firing alert (the `Watchdog` of kube-prometheus) to use it.

### Pull: clusters whose Prometheus cannot reach k9w

When the Prometheus or VictoriaMetrics of a cluster cannot send to k9w (another network, no route to port `9094`), k9w can
ask it instead ([ADR 0029](decisions/0029-alertmanager.md), item 5). A super-admin switches **alerts pull** on for the
cluster (`PUT /api/admin/clusters/<id>/alerts/pull`, with a step-up; off by default). Then every 30 seconds the replica that
runs the alerts of the cluster reads `GET <metrics source>/api/v1/alerts` and puts the alerts into the same engine as the
ones received, so routing, silences and inhibition treat both alike.

What it uses:

- **The metrics source of the cluster** ([Metrics (Prometheus)](#metrics-prometheus), Admin > Clusters or
  `metrics.clusters.<id>`): the same URL, authentication, TLS settings, address policy and timeout. For a remote cluster
  with an in-cluster `*.svc` URL the request goes through the API server's service proxy (RBAC for `services/proxy`, no
  authentication header), as for right-sizing. A cluster with no metrics source shows the error "no metrics source".
- **The label filter** of the source (`cluster="prod"`). `/api/v1/alerts` is not a query, so k9w cannot add the filter to the
  request: it drops the returned alerts whose labels do not satisfy it. Use it when one Prometheus holds alerts of several clusters.

What it takes in:

- Only alerts in the state `firing`; `pending` ones are ignored. Labels and annotations as they are (clipped as for
  the receiver: 40 labels, values to 1 KiB, annotations to 4 KiB, `alertname` required), `startsAt` from `activeAt`, no
  generator URL, at most 2000 alerts per cluster.
- Each read keeps the alert alive for 3 intervals. An alert missing from two reads in a row is resolved at the second
  one; a resolved alert stays 10 minutes so that the receivers hear it, then is dropped. If the reads fail the alerts
  resolve on their own after 90 seconds, which is why `lastError` is worth watching.

What the server must answer:

- **Prometheus:** `/api/v1/alerts` always.
- **VictoriaMetrics:** vmselect (cluster) and single-node answer `/api/v1/alerts` only when started with
  `-vmalert.proxyURL=<vmalert address>`, which forwards it to vmalert (use the same prefix as the query API, for example
  `http://vmselect:8481/select/0/prometheus`). If that path answers 404, k9w tries `<source>/vmalert/api/v1/alerts`, the
  path under which vmselect and single-node serve the vmalert page. Without `-vmalert.proxyURL` neither path exists: point
  vmalert at the [receiver](#alerts-from-prometheus-and-vmalert) instead, or set the metrics source to vmalert itself
  (`http://vmalert:8880`), which answers `/api/v1/alerts`.

One global alerts lease elects the replica that polls all enabled sources. The leader writes gzip-compressed snapshots
and status in a batch to the Alertmanager store (Secret `k9w-alertmanager` or file `alertmanager.json`), under
`cluster.<id>.pullalerts`. A snapshot holds up to 2000 alerts, including recent resolutions, and up to 512 KiB
compressed. Writes follow changes and refresh unchanged snapshots every two poll intervals so that firing alerts
stay current. Every replica can serve pulled alerts through API v2 and `:alerts`, and
`GET /api/admin/clusters/<id>/alerts/pull` shares `lastSuccess`, `lastError`, `lastErrorAt` and alert counts from the
same record. The switch is in the clusters store with the metrics settings and travels with its backup.

### Alert history

The cluster’s alerts history shows fired, resolved, silenced, inhibited, sent and failed events. It keeps up to
7 days, 2000 records and 256 KiB compressed per cluster. When the [history API](api.md#appendix-o-alerts) returns
`nextBefore`, pass it as `before` to continue through events with the same timestamp.

### Alertmanager API v2: amtool, Grafana, Karma

k9w also answers the API v2 of Alertmanager for each cluster on the web port, under its base path:
`https://<k9w>/alertmanager/<cluster>/api/v2/` (`<cluster>` is `default` or a cluster id). Make a token of kind `read`
(read alerts and silences) or `silence` (also create and expire silences; it acts as a cluster admin) the same way as an
ingest token (`POST /api/admin/clusters/<id>/alerts/tokens`, see the [API](api.md#alertmanager-api-v2)). A signed-in user
may call the routes too, within what they may see and silence. A `read` token also reads the status (the configuration).

`amtool` (the URL has no `/api/v2`; the token is in a file for `--http.config.file`):

```yaml
# amtool-http.yml
authorization:
  type: Bearer
  credentials_file: /home/me/.config/k9w-alerts-token
```

```sh
amtool --alertmanager.url=https://k9w.example.com/alertmanager/default --http.config.file=amtool-http.yml alert query
amtool --alertmanager.url=https://k9w.example.com/alertmanager/default --http.config.file=amtool-http.yml \
  silence add alertname=KubePodCrashLooping namespace=team-a -c "maintenance" -d 2h
```

With a sub path (`ingress.path=/k9w`) the URL is `https://k9w.example.com/k9w/alertmanager/default`. Write `silence add` with
`namespace="<name>"` and no regular expression for it, or a cluster admin or `silence` token is needed.

Grafana, **Connections > Data sources > Alertmanager**: Implementation `Alertmanager` (or `Prometheus` for the Prometheus
flavour), URL `https://k9w.example.com/alertmanager/default`, and under *Authentication* a custom HTTP header
`Authorization` with the value `Bearer <token>` (or *Basic auth* with any user and the token as password). Turn
*Receive Grafana Alerts* off: k9w does not take alerts from Grafana here. Provisioning:

```yaml
apiVersion: 1
datasources:
  - name: k9w alerts
    type: alertmanager
    url: https://k9w.example.com/alertmanager/default
    access: proxy
    jsonData: {implementation: prometheus, handleGrafanaManagedAlerts: false}
    secureJsonData: {httpHeaderValue1: "Bearer <token>"}
    # httpHeaderName1: Authorization goes in jsonData
```

Karma (`karma.yaml`):

```yaml
alertmanager:
  servers:
    - name: k9w-default
      uri: https://k9w.example.com/alertmanager/default
      proxy: true
      headers:
        Authorization: Bearer <token>
```

A request limit of 300 a minute per token applies; Karma and Grafana poll far less often.

## Mattermost-compatible alerts

> [!TIP]
> For a unified walkthrough covering both Telegram and Mattermost-compatible channels — including two-URL diagrams, copy-pasteable Helm examples, DM-only mode and troubleshooting — see the wiki guide [Chat alerts and assistant setup](https://github.com/QuanBlue/k9w/wiki/Chat-Alerts-Setup).

k9w supports a second per-cluster alert and assistant channel that works with **Mattermost** and
with **chat platforms built on the Mattermost API v4** ([ADR 0026](decisions/0026-mattermost-channel.md)).
By default, **delivery** is automatic (`""`): alerts go to every channel configured for the cluster
(Telegram group, Mattermost-compatible channel, or both when both are set). A `k9w:super-admin` can
optionally restrict delivery to `telegram` or `mattermost` (or keep `both`) in **Admin > Clusters**
(`n`) or per cluster in Helm. k9w makes outbound HTTPS and WebSocket connections only — nothing has
to reach k9w from the chat server. Read [security.md](security.md#mattermost-compatible-alerts) first.

> [!NOTE]
> Most deployments only need **API URL** (the WebSocket URL is derived automatically). Some chat
> platforms built on the Mattermost API v4 route REST calls through a separate **bot gateway URL**
> while the real-time WebSocket stays on the **chat server**, so k9w lets you set both URLs per
> cluster. Also, on such platforms the bot's owner can read a log of everything the bot sent, so
> **k9w never sends Secret values to this channel** — Secrets are only served through one-time
> browser links (`#tgsecret=`), never inline in chat.

### Setup steps

1. Create a bot account on your Mattermost-compatible chat platform, keep its bearer token, and
   add the bot to each alert channel it will post in (for direct-message-only mode, no alert
   channel is needed).
2. Configure k9w either **in the admin console** or **declaratively in Helm**:

   **In the admin console** (**Admin > Clusters** `n`, *Mattermost-compatible* section,
   `k9w:super-admin` with a second-factor step-up):

   - **API URL:** the chat server URL (for example `https://chat.example.com`), or the bot gateway
     URL if your platform uses one (for example `https://bot-gateway.example.com`).
   - **WebSocket URL (optional):** leave empty to derive it automatically from the API URL
     (`https://` → `wss://…/api/v4/websocket`); set it only when the WebSocket lives on a separate
     chat server host (for example `wss://chat.example.com/api/v4/websocket`).
   - **Bot token:** write-only; sealed with AES-256-GCM bound to that cluster in `k9w-alerts` (or
     `alerts.json` in local mode) and never shown again.
   - **Alert channel (optional):** leave empty for **direct-message-only mode** (pairing, private
     assistant, Secret one-time links and account security notices work; cluster alerts are not
     posted to a channel and channel messages stay silent). To link an alert channel after saving,
     press `#` on the *Alert channel* row to generate a one-time code and send `@<bot> link <code>`
     in the channel (codes are shown without hyphens and accepted as displayed; optional hyphens
     are tolerated only on Mattermost-compatible channels; `×` unlinks back to DM-only mode). You
     can also paste a 26-character Channel ID from the channel menu > **View Info** as an optional
     advanced field.

   Press **Test** (checks `/users/me`, plus `/channels/{id}` when a channel is set), turn the
   cluster's alerts switch on, and press `s` (*Save*). Press `t` (*Send test*) once a channel is
   linked.

   **In Helm values (`alerts.mattermostCompatible.clusters`)** — follows the same per-cluster map +
   `existingSecrets` pattern as `metrics:` and `alerts.telegram:` (the old v0.5.0/v0.6.0 alias
   `alerts.mattermost.*` remains accepted with a deprecation note in `NOTES.txt`, and setting both
   fails). Non-secret target fields render
   into ConfigMap `<fullname>-alerts-config` (`--alerts-config` / `K9W_ALERTS_CONFIG`, shown
   read-only as `Set in the deployment (Helm)` in the console; tokens are **never** placed in the
   ConfigMap or `NOTES.txt`):

   ```yaml
   # Simplest install (plain Mattermost, derived WS, link channel later via code or DM-only):
   alerts:
     enabled: true
     mattermostCompatible:
       clusters:
         default:
           apiUrl: https://chat.example.com
           token: ""                       # or pass via --set / existingSecret / existingSecrets
   ```

   ```yaml
   # Bot gateway + separate WebSocket URL + declarative channelId + remote cluster with per-cluster Secret:
   alerts:
     enabled: true
     mattermostCompatible:
       # existingSecrets: k9w-mm-tokens    # optional shared Secret (keys = cluster ids; excludes inline token)
       clusters:
         default:
           # name: "Ops Mattermost"                # optional display name (max 64 chars; wins over console)
           apiUrl: https://bot-gateway.example.com
           wsUrl: wss://chat.example.com/api/v4/websocket
           channelId: chan000000000000000alerts0   # optional; empty = DM-only or link via @bot link <code>
           delivery: ""                            # optional; empty sends alerts to every configured channel
           existingSecret: mm-primary-bot          # optional per-cluster Secret
           secretKey: token
         prod:
           apiUrl: https://chat.example.com
           existingSecret: mm-prod-bot
       requestsPerMinute: 60               # 1 to 600 per bot token
       burst: 10                           # 1 to 100 per bot token
       postsPerMinute: 20                  # 1 to 300 per bot token
       editInterval: 10s                   # 1s to 5m between progress edits
       suspendDuration: 15m                # 1m to 24h pause after repeated 429s
   ```

   If Helm sets `apiUrl` without `channelId`, the URLs are read-only while link-code linking
   (`@<bot> link <code>`) and unlinking in Admin still work. If Helm sets `channelId`, the channel
   is read-only too (`409 config_from_file`).

   **In local mode**, pass `--alerts-config=/path/to/alerts.json` (`K9W_ALERTS_CONFIG`) and/or
   `--alerts-mattermost-tokens-dir=/path/to/dir` (`K9W_ALERTS_MATTERMOST_TOKENS_DIR`), or configure
   everything directly in **Admin > Clusters** (`n`):

   ```json
   {
     "telegram": {
       "clusters": {
         "default": { "name": "Ops Telegram", "chatId": -1001234567890, "receive": true }
       }
     },
     "mattermost": {
       "clusters": {
         "default": {
           "name": "Ops Mattermost",
           "apiUrl": "https://bot-gateway.example.com",
           "wsUrl": "wss://chat.example.com/api/v4/websocket",
           "channelId": "chan000000000000000alerts0"
         }
       }
     }
   }
   ```

### NetworkPolicy

When `networkPolicy.enabled: true`, setting any entry in `alerts.mattermostCompatible.clusters`,
`alerts.mattermostCompatible.existingSecrets`, `networkPolicy.mattermostCompatible.enabled: true`, or
`networkPolicy.mattermostCompatible.to` opens egress on `networkPolicy.mattermostCompatible.ports` (default `[443]`).
The deprecated alias `networkPolicy.mattermost.*` still works for upgrades (setting both fails).
If you configure Mattermost-compatible only in the admin console (no Helm `alerts.mattermostCompatible`
entries), set `networkPolicy.mattermostCompatible.enabled: true`. With `networkPolicy.strict: true`, set
`networkPolicy.mattermostCompatible.to` to the address ranges of both your chat server and (if separate)
your bot gateway:

```yaml
networkPolicy:
  mattermostCompatible:
    enabled: true
    ports: [443]
    to:
      - ipBlock: {cidr: 198.51.100.0/24}
```

> [!IMPORTANT]
> **Mattermost-only install with `networkPolicy.strict: true`:** Because `alerts.enabled: true`
> turns on Telegram egress by default, set `networkPolicy.telegram.enabled: false` if you do not
> use Telegram — otherwise Helm refuses to render until `networkPolicy.telegram.to` is set.

### Bot kinds and direct messages

Platforms built on Mattermost API v4 distinguish between **private** and **public** bots:

- **Private bot:** only the bot's owner can start a direct message (DM) with it. Channel alerts and
  channel assistant questions still work for every member of a configured channel, but personal
  pairing (`pair CODE`), account security notices, and private DM commands work only for the bot's
  owner.
- **Public bot:** other users can DM the bot to pair their k9w accounts, receive account security
  notices, verify with TOTP, and request one-time Secret links. Some platforms also maintain a
  **recipient list** on the bot that limits which users the bot is allowed to message — add users
  there if DMs or security notices return HTTP `403`.

### Channels, reply threads, and commands

- **Configured channels only (plus one-time `link`):** k9w keeps an in-memory set of configured
  channel IDs per bot token. In an unconfigured channel, `@<botname> link <CODE>` is the **only**
  message the bot handles (claiming a pending one-time code from Admin > Clusters > Alerts);
  everything else — including wrong or expired codes, plain mentions, and chatter — stays
  **completely silent** (wrong tries still count toward lockout).
- **Addressing the bot in a configured channel:** the bot responds only when `@mentioned`
  (`@botname …`) or when you reply directly to one of its posts. Plain channel chatter (including
  messages starting with `help …` or `ask …` without a mention or reply) is ignored.
- **Conversations by reply:** every alert and assistant answer starts or continues a Mattermost
  thread (`root_id`). Reply in the thread to ask follow-up questions about that alert or cluster.
- **No interactive buttons:** Mattermost-compatible gateways do not require interactive button
  callbacks, so k9w uses Markdown links (such as `Open in k9w` and `Review in k9w`) and plain reply
  commands instead of inline buttons.
- **Commands** (prefix with `@botname` in a channel, or send directly in a DM):
  - `link <CODE>` (in a channel with `@botname`, never in a DM) — claim a one-time link code from
    **Admin > Clusters > Alerts** to link that channel to the cluster.
  - `help` — list commands and configured clusters.
  - `ask [cluster] <question>` (or `@botname <question>` in a channel, or plain text in an unlocked
    DM) — ask the assistant.
  - `new [cluster]` (or `reset [cluster]`) — start a fresh conversation.
  - `pair <CODE>` — claim a pairing code generated in **Profile > Chat apps** (`:telegram`). Must
    be sent in a **DM**; if sent in a configured channel with a mention or reply to the bot, k9w
    immediately voids the code and attempts to delete the post.
  - `<6-digit TOTP code>` (in a DM) — unlock a 30-minute private window to ask the assistant with
    your own k9w permissions, prepare change proposals (approved in k9w), and request Secret links.
  - `secret [cluster] <namespace>/<name>` (in an unlocked DM, when `feature-secret-reveal` and
    per-cluster `privateSecrets` are enabled) — sends a one-time 60-second `#tgsecret=` browser
    link. Secret values are never posted to chat.
  - `lock` / `unpair` (in a DM) — end the 30-minute TOTP window early, or disconnect your
    Mattermost-compatible pairing.

### Rate limits and suspension

Bot gateways often soft- or hard-suspend bots that exceed burst or per-minute quotas, so k9w
enforces conservative **per-bot-token** client-side limits by default:

- `60` REST requests/minute (`--alerts-mattermost-requests-per-minute`), burst `10`
  (`--alerts-mattermost-burst`).
- `20` new posts/minute (`--alerts-mattermost-posts-per-minute`).
- `10s` minimum interval between progress edits (`--alerts-mattermost-edit-interval`).
- HTTP `429` REST responses wait for `Retry-After` or `X-Ratelimit-Reset` (default `1s`, capped at
  `15m`); WebSocket reconnects use jittered exponential backoff (`1s` to `2m`). Three `429`
  responses within 5 minutes — or a gateway suspension response — pause that bot token for `15m`
  (`--alerts-mattermost-suspend-duration`) and mark its status `suspended` in Admin > Clusters.
- HTTP `401` marks the channel `unauthorized` and stops retrying until the token is updated. HTTP
  `403` indicates the bot is not in the channel or is blocked by the platform's capability or
  recipient policy.

## Traffic map

Off by default. The traffic map (`:traffic`, alias `:tm`, and `Shift-V` on a Service or workload) shows which workloads call which, and adds a 24 h caller notice to Delete and Scale-to-0 dialogs, by reading metrics from the cluster's configured Prometheus-compatible metrics source (`metrics.clusters.<id>` or **Admin > Clusters > Edit > Metrics source**). k9w never queries Jaeger and captures no packets itself.

### Switching it on

- **Per cluster in the console.** A `k9w:super-admin` turns the map on or off and chooses its source (`auto`, `otel`, or `obi`) in **Admin > Clusters > Edit > General > Traffic map** (`GET/PUT /api/admin/clusters/{id}/traffic`), with a two-factor step-up. Changes are audited as `traffic_map_switch`, stored in `k9w-clusters`, and take effect across all replicas without a restart. Setting a field back to the deployment default removes the override.
- **In Helm or flags.** `trafficMap.enabled` (`--traffic-map` / `K9W_TRAFFIC_MAP`, default `false`) enables the map by default on every cluster; `trafficMap.source` (`--traffic-map-source` / `K9W_TRAFFIC_MAP_SOURCE`, default `auto`) sets the source. Setting `trafficMap.enabled=true` or a non-default `trafficMap.source` (`otel` or `obi`) locks that field in the console (`409 helm_managed`).
- **Read-only mode.** Reading the traffic map needs no write permission, so `features.readOnly: true` does not turn it off.
- **Interpretation.** No arrow means **not seen**, never **not used**. Workloads without traces appear dimmed as `(not traced)` when called by a traced service, and calls between two untraced workloads are invisible until OBI is enabled.

### OpenTelemetry Collector (`otel`)

k9w reads the `traces_service_graph_*` metrics produced by the OpenTelemetry Collector's `service_graph` connector and scraped by Prometheus or VictoriaMetrics.

```text
traced apps --OTLP--> existing Collector pods           graph Collector (1 pod)
                      k8s_attributes           traceID  service_graph connector
                      |-- existing pipeline --> Jaeger   |
                      +-- load_balancing --------------> +--> :8889 --> Prometheus --> k9w
```

- **Why a second Collector.** `service_graph` pairs a caller's client span with the callee's server span in memory. When the existing Collector runs several pods, the two halves of a call land on different pods and the pair is lost. Forwarding a copy via `load_balancing` (`routing_key: traceID`) to a dedicated graph Collector keeps every trace on one pod, leaves the existing Jaeger pipeline untouched, and isolates failures (if the graph Collector stops, only the traffic map goes stale). Starting with 1 replica is enough; using `load_balancing` from the start means scaling later is just a replica change.
- **One graph Collector per cluster.** Shared Prometheus or VictoriaMetrics stores separate clusters by a cluster label (`metrics.clusters.<id>.filter`). A single shared graph Collector would label every edge with its own cluster and mix clusters together. Run one graph Collector per cluster fed only by that cluster's applications, and filter out spans forwarded from another cluster on `cluster.name`; cross-cluster calls then end at an **External** node instead of duplicating or mislabelling edges.

**1. Existing Collector (added parts).** Run `k8s_attributes` in the first Collector (in the second Collector every connection comes from the first Collector's IP, so pods can no longer be resolved by IP) and add a separate `traces/graph` pipeline pointing at a headless Service for the graph Collector. Note that `resolver.dns.port` **must be a quoted string** (`"4317"`):

```yaml
processors:
  k8s_attributes:
    extract:
      metadata:
        - k8s.namespace.name
        - k8s.deployment.name
        - k8s.statefulset.name
        - k8s.daemonset.name
        - k8s.pod.name
exporters:
  load_balancing:
    routing_key: traceID
    protocol:
      otlp:
        tls:
          insecure: true
    resolver:
      dns:
        hostname: otel-graph-headless.observability.svc.cluster.local
        port: "4317"   # must be a quoted string
service:
  pipelines:
    traces/graph:      # separate pipeline: the existing Jaeger pipeline is unchanged
      receivers: [otlp]
      processors: [memory_limiter, k8s_attributes]
      exporters: [load_balancing]
```

**2. Graph Collector.** Deploy a single-replica Collector with a headless Service on port `4317` and scrape port `8889` from Prometheus:

```yaml
connectors:
  service_graph:
    dimensions:
      - cluster.name
      - k8s.namespace.name
      - k8s.deployment.name
      - k8s.statefulset.name
      - k8s.daemonset.name
    virtual_node_peer_attributes:
      - peer.service
      - server.address
      - net.peer.name
      - db.name
      - db.system
    virtual_node_extra_label: true
    store:
      ttl: 10s
      max_items: 10000
exporters:
  prometheus:
    endpoint: "0.0.0.0:8889"
service:
  pipelines:
    traces:
      receivers: [otlp]
      processors: [memory_limiter]
      exporters: [service_graph]
    metrics:
      receivers: [service_graph]
      exporters: [prometheus]
```

**Collector version and operational notes:**

- **Component names (`0.128.0` vs newer).** The connector is *alpha* and is included only in the `contrib` and `k8s` Collector distributions. In Collector **0.128.0**, the component names have no underscores: use `servicegraph` instead of `service_graph` and `loadbalancing` instead of `load_balancing`. Newer releases use `service_graph` and `load_balancing` as shown above. Virtual nodes are enabled by default in 0.128.0.
- **Untraced targets and series cardinality.** Including `server.address` in `virtual_node_peer_attributes` lets k9w resolve untraced Services in the caller's namespace. Never add `k8s.pod.name` to `dimensions`. If applications call many distinct external hosts, drop or normalize external `server.address` attributes before the connector to keep Prometheus cardinality bounded.
- **Metrics written by remote write.** If you push metrics via remote write instead of scraping `:8889`, attach a unique per-replica label so multiple pods do not overwrite each other's series.
- **NetworkPolicy and sizing.** Allow existing Collector pods to reach the graph Collector on TCP `4317` and Prometheus to scrape TCP `8889`. Tested with 3 existing Collector pods and 1 graph pod (`contrib` 0.128.0), each pod used about `3m` CPU and `35–60 MiB` RAM at a few calls per second; size the graph Collector on staging for your span rate.
- **Sampling (Jaeger pipeline only).** Adding `traces/graph` adds no load to Jaeger. To cut Jaeger volume, place `probabilistic_sampler` **in the Collector on the Jaeger pipeline only** (not in the applications) so the traffic map still counts every span.
- **Filtered callers give no arrow.** If a caller's spans are dropped before reaching the graph Collector (for example, spans forwarded from another cluster dropped by a `cluster.name` filter, or spans dropped by a filter or application-side sampling), calls from that caller produce **no arrow** at all. The connector emits `user` ("Untraced caller") only for a server span that has no parent span.
- **How to undo.** Remove `traces/graph` and the `load_balancing` exporter from the existing Collector configuration and roll it out, then delete the graph Collector Deployment and headless Service. The existing Jaeger pipeline is unaffected throughout.

### OBI (eBPF network flows)

As an alternative to tracing — or to fill in edges for workloads that do not emit traces — `--set trafficMap.obi.enabled=true` installs [OpenTelemetry eBPF Instrumentation](https://opentelemetry.io/docs/zero-code/obi/network/) (OBI) in network mode: one pod per node that counts bytes per second between workloads without changing or restarting applications and without sending anything to Jaeger.

When both OTel and OBI metrics are present and `trafficMap.source` is `auto`, `otel` figures win and `obi` only adds edges that `otel` does not have; the two are never summed. Set `trafficMap.source: obi` (or select OBI in the console) to read OBI alone.

- **No database.** The figures are kept in Prometheus or VictoriaMetrics. It must scrape the pods: they carry the `prometheus.io/scrape`, `port` and `path` annotations; with a Prometheus Operator, let the chart create a ServiceMonitor instead (no change to Prometheus itself):

  ```yaml
  trafficMap:
    obi:
      enabled: true
      serviceMonitor:
        enabled: true
        labels: {release: kube-prometheus-stack}   # what serviceMonitorSelector of your Prometheus asks for
  ```

  Find the labels with `kubectl get prometheus -A -o yaml | grep -A4 serviceMonitorSelector`. The cluster needs the ServiceMonitor CRD, or the install fails with `no matches for kind "ServiceMonitor"`. `namespace` and `interval` are optional. A Prometheus with a hand-written `scrape_configs` and no Operator ignores ServiceMonitors: use the annotations there.
- **Metric.** `obi_network_flow_bytes_total`, with namespace, name and type of both workloads and the `direction`. No pod names, addresses or ports. No request count, errors or latency.
- **Double counting and directions.** A call through a Service is reported twice, once for the Service and once for the workload behind it (k9w drops rows where either owner type is `Service`). `direction="response"` runs from the callee back to the caller (k9w swaps it rather than drawing a second arrow). `direction="unknown"` covers UDP such as DNS and connections that were already open when OBI started (shown without an arrow head).
- **DNS and nodes.** Lookups to CoreDNS are drawn only in the map of `kube-system` and around CoreDNS itself, because every workload makes them. Traffic of a node (kubelet probes, `hostNetwork` pods) appears as External, and does not count as a caller in the Delete and Scale to 0 dialogs.
- **Multi-node lower bound.** A call between two nodes is reported by the agents on both nodes with the same bytes, while a call inside a node is reported once. k9w takes the maximum over agents (`instance`), never the sum; for workloads spread across several nodes, the reported bytes per second are therefore a **lower bound**.
- **Rights.** Not privileged: `CAP_BPF`, `CAP_NET_RAW` and `CAP_PERFMON`, as root, on the host network. Its own ServiceAccount reads pods, services, nodes and replicasets. A namespace that enforces the `baseline` or `restricted` Pod Security Standard refuses these pods. See [security.md](security.md#traffic-map).
- **Firewall warning.** The metrics port (`trafficMap.obi.port`, default `8999`) is open on the address of every node without authentication, and NetworkPolicies usually do not apply to `hostNetwork` pods. Limit port `8999` to Prometheus in your node firewall.
- **Nodes.** Linux 5.8 or later with BTF (RHEL family from 4.18).
- **This cluster only.** Remote clusters need their own OBI install.

For a trial, label one node and set `trafficMap.obi.nodeSelector` to that label, then watch the CPU and memory of the pod.

## Volume statistics

Off by default. `--set volumeStats.enabled=true` adds `USED` and `%USED` to the PersistentVolumeClaims and PersistentVolumes tables, from the kubelets' `/stats/summary`. The chart creates:

- a ServiceAccount `<fullname>-volstats` (no mounted token) with a ClusterRole of `nodes: get, list` and `nodes/stats: get` and nothing else (never `nodes/proxy`: it also allows running commands in pods), and its binding;
- a Role and RoleBinding in the release namespace that let k9w's own ServiceAccount create tokens (`serviceaccounts/token`, `create`) for that one account, by `resourceNames`. k9w uses 15 minute tokens and renews them;
- egress to the kubelet port in the NetworkPolicy (`networkPolicy.kubelet.cidrs`);
- `K9W_VOLUME_STATS*` in the Deployment.

| Value | Default | Meaning |
|---|---|---|
| `volumeStats.enabled` | `false` | The feature |
| `volumeStats.port` | `10250` | Kubelet port |
| `volumeStats.interval` | `60s` | How often the kubelets are asked while a volume table is open (at least 10s) |
| `volumeStats.caConfigMap` | `""` | Existing ConfigMap with key `ca.crt`, the CA that signed the kubelet certificates. Default: the cluster CA |
| `volumeStats.insecureSkipTLSVerify` | `false` | Do not verify kubelet certificates (self-signed ones, as in kind and kubeadm). The stats-only token is sent to whatever answers on the node address; excludes `caConfigMap` |
| `networkPolicy.kubelet.cidrs` | `[]` | Node address ranges the pod may reach on the kubelet port; empty is any address on that port |

If every row shows `n/a`, read the log of the pod: `volume stats unavailable` names the cause (usually `x509: certificate signed by unknown authority`: see `caConfigMap` or `insecureSkipTLSVerify`; or a NetworkPolicy or firewall between the pod and the node). A volume also shows `n/a` when no running pod mounts the claim or its storage type reports nothing (hostPath, local-path). Volumes of remote clusters always show `n/a`. The threat model is in [security.md](security.md#volume-statistics).

## Sub paths

Set `ingress.path` (or `httpRoute.path`) to share a domain with other applications;
the address becomes `https://<host><path>`. With `externalURL` instead, its path is the
base path.

| `externalURL` | Route host | Route path | Cookie |
|---|---|---|---|
| `https://k9w.a.com` | `k9w.a.com` | `/` | `__Host-k9w; Path=/` |
| `https://admin.a.com/k9w` | `admin.a.com` | `/k9w` (Prefix) | `__Secure-k9w; Path=/k9w` |
| `https://admin.a.com/a/k9w` | `admin.a.com` | `/a/k9w` (Prefix) | `__Secure-k9w; Path=/a/k9w` |

```sh
helm install k9w deploy/helm/k9w -n k9w --create-namespace \
  --set ingress.enabled=true --set ingress.host=admin.a.com --set ingress.path=/a/k9w \
  --set ingress.tls.secretName=admin-tls
```

The proxy must forward the full path, `/a/k9w/api/me` stays `/a/k9w/api/me`. Do not
add `rewrite-target`, `strip-prefix` or an HTTPRoute `URLRewrite` filter; k9w answers
404 outside its base path. `/healthz` and `/readyz` are also answered at the root for
the kubelet probes.

Two instances can share one host under different paths (for example `/a/k9w` and
`/m/k9w`, in two namespaces). Their cookies have different paths and are sealed with
different keys, so a session of one is not accepted by the other.

**Shared host warning.** A sub path shares the browser origin (`https://admin.a.com`)
with every other application on that host. The browser's security boundary is the
origin, not the path. If any other application on `admin.a.com` is compromised, for
example through an XSS bug, its script can call the k9w API with the signed-in user's
session and read the answers. `HttpOnly`, the cookie path and the CSRF token do not stop
script from the same origin. Use a dedicated host such as `k9w.a.com` when write
actions, the shell or Secret reveal are enabled, or when the other applications on the
host are not equally trusted. (ADR [0004](decisions/0004-base-path.md).)

## TLS

k9w serves plain HTTP on port 8080 and expects TLS to end at the ingress or gateway.
The session cookie is always `Secure`, so a plain `http://` URL works only for a
loopback host (port-forward for testing).

- **Ingress**: TLS is required. Set `ingress.tls.secretName` to a `kubernetes.io/tls`
  Secret in the release namespace. With cert-manager, add its annotation
  (`ingress.annotations."cert-manager.io/cluster-issuer"`) and it creates that Secret.
- **Gateway API**: the Gateway's HTTPS listener holds the certificate; the HTTPRoute
  carries no TLS settings.

### Trusted proxies

**Set `trustedProxies` whenever an Ingress, a Gateway or another proxy is in front of k9w.**
Left empty, k9w takes the address of the connection, which is the proxy's: every user shares
one sign-in limit, and a single client that keeps trying can keep everyone from signing in.
The install notes warn when the chart creates an Ingress or HTTPRoute and the value is empty.

It lists the addresses the proxy *connects from*. k9w then reads the client address from
`X-Forwarded-For` of those peers only. Take the pod addresses of the controller, or the pod
CIDR they come from (or the node addresses, for a controller on the host network):

```sh
# ingress-nginx
kubectl -n ingress-nginx get pods -l app.kubernetes.io/component=controller -o wide
# Envoy Gateway (the data plane)
kubectl -n envoy-gateway-system get pods -l gateway.envoyproxy.io/owning-gateway-name -o wide
# Traefik
kubectl -n traefik get pods -l app.kubernetes.io/name=traefik -o wide
```

```yaml
# Pod addresses change with every restart, so use the range they come from.
trustedProxies: [10.244.0.0/16]
```

All three add `X-Forwarded-For` by default. A pod in a trusted range can claim any client
address, so keep the range as narrow as your network allows and set
`networkPolicy.ingressFrom` to the proxy as well. If the proxy itself sees only node or load
balancer addresses, fix that first (`externalTrafficPolicy: Local`, or the PROXY protocol).

## Gateway API

The HTTPRoute is the modern alternative to the Ingress. Example with Envoy Gateway. `gateway.yaml` is
a Gateway with an HTTPS listener that routes from namespace `k9w`:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: envoy
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: public
  namespace: gateway-system
spec:
  gatewayClassName: envoy
  listeners:
    - name: https
      protocol: HTTPS
      port: 443
      hostname: "k9w.example.com"
      tls:
        mode: Terminate
        certificateRefs:
          - name: k9w-tls
      allowedRoutes:
        namespaces:
          from: Selector
          selector:
            matchLabels:
              kubernetes.io/metadata.name: k9w
```

```sh
helm install eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.0 \
  -n envoy-gateway-system --create-namespace
kubectl apply -f gateway.yaml   # the Gateway below; edit the host, create k9w-tls first
helm install k9w deploy/helm/k9w -n k9w --create-namespace \
  --set externalURL=https://k9w.example.com \
  --set httpRoute.enabled=true \
  --set 'httpRoute.parentRefs[0].name=public' \
  --set 'httpRoute.parentRefs[0].namespace=gateway-system' \
  --set 'httpRoute.parentRefs[0].sectionName=https' \
  --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=envoy-gateway-system'
```

The route matches `PathPrefix` on the base path and forwards it unchanged. k9w pings
every WebSocket every 30 seconds, so the default idle timeouts of common proxies do not
cut the connection.

## ingress-nginx status

The community **ingress-nginx controller is retired**. Kubernetes SIG Network and the
Security Response Committee announced in November 2025 that best-effort maintenance
would end in March 2026, with no releases, bug fixes or security updates afterwards; the
Steering and Security Response Committees repeated this in January 2026. The last
releases are from 19 March 2026 (chart 4.15.1) and the
[repository](https://github.com/kubernetes/ingress-nginx) is archived. Existing
installations keep working but get no security fixes.

Sources: [Ingress NGINX Retirement: What You Need to Know](https://kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/),
[Statement from the Kubernetes Steering and Security Response Committees](https://kubernetes.io/blog/2026/01/29/ingress-nginx-statement/).

The chart's Ingress works with ingress-nginx for clusters that still run it. It needs no annotation:
no rewrite, and the default 60 s proxy timeouts are longer than the WebSocket ping
interval. For new installs use Gateway API with a maintained implementation
(`httpRoute`), or the chart's Ingress with another maintained controller.

## NetworkPolicy

> **The default policy does not restrict egress.** It limits the ports, not the addresses: the
> pod may connect to *any* address on TCP 443 and 6443, so a compromised pod could send its
> token, k9w's keys and cluster data anywhere. Any pod of the cluster may also reach port 8080.
> The chart cannot know your API server addresses or your proxy, so it cannot do better on its
> own. Use [the strict values](#a-strict-policy) in production.

The chart renders one NetworkPolicy for the k9w pod:

- **Ingress**: TCP 8080 only, from `networkPolicy.ingressFrom`. Set it to the namespace
  (and pods) of your ingress controller or gateway data plane. Left empty, any pod can
  reach port 8080 (still behind the login); the install notes warn about it, and `networkPolicy.strict=true` turns the warning into an error.
- **Egress**: DNS to kube-dns, and the API server. A NetworkPolicy cannot select the API
  server by name. Most CNIs evaluate egress after the `kubernetes` Service is translated
  to the endpoint addresses, so the rule must name the endpoint IPs and their port
  (usually 6443, not 443):

  ```sh
  kubectl get endpointslices -n default -l kubernetes.io/service-name=kubernetes \
    -o jsonpath='{range .items[*].endpoints[*]}{.addresses[0]}{"\n"}{end}'
  helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values \
    --set 'networkPolicy.apiServer.cidrs={172.18.0.2/32}'
  ```

  With `cidrs` empty, egress is allowed to any address on ports 443 and 6443 only. On a
  managed control plane whose address changes, use a CIDR that covers it, or a
  CNI-specific policy (Cilium `toEntities: [kube-apiserver]`).
- **Remote clusters** (admin console, Clusters, or declarative `clusters.remote` via `--clusters-config`): the API servers k9w dials are not reachable
  until you allow them, one entry per rule, with their CIDRs and TCP ports (default 443 and 6443):

  ```sh
  helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values \
    --set 'networkPolicy.egressToClusters[0].cidrs={203.0.113.10/32}' \
    --set 'networkPolicy.egressToClusters[0].ports={6443}'
  ```
- **Audit webhook** (`audit.webhook.url`): blocked until you set `networkPolicy.audit.enabled=true`
  (with `to` and `ports`) or add your own rule in `extraEgress`.
- **Object storage** (`backup.objectStorage.enabled`): the chart opens egress to the storage on
  the port of its endpoint (or `networkPolicy.objectStorage.ports`), and, with a web identity,
  to STS on 443. Narrow it with `networkPolicy.objectStorage.to` and `stsTo`; see
  [Scheduled backups](#scheduled-backups-to-object-storage).
- **Kubelets** (`volumeStats.enabled`): egress to TCP `volumeStats.port` (10250). `networkPolicy.kubelet.cidrs`
  limits it to the node address ranges (`networkPolicy.strict=true` requires it); see [Volume statistics](#volume-statistics).
- The AI rule (`networkPolicy.ai`) and the others only add to what the API server rule allows. While
  `apiServer.cidrs` is empty, that rule already allows any address on ports 443 and 6443.
- Otherwise k9w needs nothing but the API server and DNS: logs, exec and metrics go through the API server, and replicas
  do not talk to each other. The exceptions are the AI assistant, which calls the model provider (see
  [AI assistant](#ai-assistant) for `networkPolicy.ai`), the audit webhook, the object storage of the scheduled
  backups and the kubelets for volume statistics.
- NetworkPolicy has effect only if the CNI enforces it. kind's default CNI (kindnet,
  kind v0.30) does: in `hack/kind-install-e2e.sh` a pod in `default` cannot reach k9w,
  a pod in `envoy-gateway-system` can, and the app works with egress locked to the API
  server endpoint (port 6443) and DNS.

### A strict policy

With `strict: true` the chart refuses to render while a rule that is in use is open. Change
the three marked places, keep it in your values file:

```yaml
networkPolicy:
  strict: true
  ingressFrom:                       # CHANGE: your ingress controller or gateway pods
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: envoy-gateway-system
  apiServer:
    cidrs: [172.18.0.2/32]           # CHANGE: the API server endpoint addresses
    ports: [6443]                    # CHANGE: and their port
  dns:
    to:
      - namespaceSelector:
          matchLabels:
            kubernetes.io/metadata.name: kube-system
        podSelector:
          matchLabels:
            k8s-app: kube-dns
```

Each feature that connects elsewhere then needs its own `to` (or `cidrs`): `networkPolicy.ai`,
`metrics` (or legacy `prometheus`), `audit`, `telegram`, `mattermostCompatible`, `objectStorage` (and `stsTo`), `kubelet`, and one
`egressToClusters` entry per remote cluster. `strict` does not check `dns.to`: keep it set,
or DNS may go to any address.

### DNS elsewhere

The default `dns.to` selects the pods labelled `k8s-app: kube-dns` in `kube-system`. Where DNS
is answered by something else, a policy that is enforced leaves k9w without name resolution.
`to` is a list, so your value replaces the default.

- **NodeLocal DNSCache** answers on a link-local address of the node. Add it beside the default:

  ```yaml
  networkPolicy:
    dns:
      to:
        - ipBlock: {cidr: 169.254.20.10/32}
        - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: kube-system}}
          podSelector: {matchLabels: {k8s-app: kube-dns}}
  ```
- **OpenShift** runs DNS in `openshift-dns`, on port 5353 of its pods:

  ```yaml
  networkPolicy:
    dns:
      ports: [5353]
      to:
        - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: openshift-dns}}
          podSelector: {matchLabels: {dns.operator.openshift.io/daemonset-dns: default}}
  ```

Check which of these your cluster uses before relying on the example.

## Where k9w keeps its data

The chart creates these Secrets in the release namespace, empty, whatever the values (with
Helm, in a hook, and only when one is missing: see [What protects the state](#what-protects-the-state)),
and the Role grants `get` and `update` on exactly these names. k9w cannot create or delete a Secret.
All have `helm.sh/resource-policy: keep`; [uninstalling](#uninstall) deletes them. It uses them the same way with one replica and with
several, and needs no database and no volume.

| Secret | What is in it | In a backup |
|---|---|---|
| `k9w-users` | Accounts, password hashes, TOTP secrets and passkeys (encrypted) | yes |
| `k9w-keys` | The application keys (TOTP, session, CSRF, integrity, assistant, conversations), the installation ID, the list of signed-out sessions, and the lock a restore holds while it writes | yes (the lock is left out) |
| `k9w-ai` | Assistant settings and API keys (encrypted) | yes |
| `k9w-clusters` | Remote clusters (credentials encrypted) and access tables | yes |
| `k9w-stats` | Statistics of the admin console, 90 days, compressed, at most 900 KiB | yes |
| `k9w-user-stats` | Statistics per user (counts and names only), at most 900 KiB. A pod starts without it | yes |
| `k9w-ai-usage` | Tokens per user and day (2 days), cooldowns | yes |
| `k9w-logins` | Failed sign-ins and lockouts, names as keyed hashes | no |
| `k9w-activity` | Sessions in use and when they were last used, and the state of the scheduled backups (the claimed slot, the last runs) | no |
| `k9w-portforwards` | Open port forwards (what is needed to serve them is encrypted) | no |
| `k9w-challenges` | Passkey requests waiting for an answer (encrypted, 2 minutes) | no |
| `k9w-prefs` | The UI preferences of each account (theme, line wrap, panel sizes, guide hint, assistant model), at most 8 KiB each. A pod starts without it; each browser then keeps its own | yes |
| `k9w-rightsizing` | Hourly CPU and memory p95 and peak per container, for [right-sizing](#right-sizing), compressed, at most 900 KiB. A pod starts without it | yes |
| `k9w-alerts` | Per-cluster alert switches, rules, linked Telegram groups, poller offsets and open alerts (up to 50 deliveries per cluster). Per-cluster bot tokens when set in the console, sealed with cluster-bound AAD | yes |
| `k9w-alertmanager` | Hashed Alertmanager tokens, compressed pushed and pulled alerts, pull status, routing, silences, notification log, and alert history. The shared Secret holds up to 1 MiB | routing and silences |
| `k9w-security` | Security findings and accepted risks, sealed | yes |
| `k9w-security-images` | Image inventory, scanner results and CVE feeds. The scanner can rebuild it | no |
| `k9w-settings` | Live-editable runtime Admin overrides (`features.*`, session, exec and state timeouts, security scan schedule, log level, timezone) shared across replicas without restarting pods. A pod does not start while it exists but cannot be read, since it may be stricter than the values | yes |
| `k9w-conv-0` … `k9w-conv-15` | Assistant conversations and their waiting proposals (encrypted with `conv-key`, 7 days, at most 900 KiB each) | only when included (`--include-conversations`, the console's checkbox, `includeConversations`) |
| `k9w-history-0` … `k9w-history-7` | The object change history (compressed and encrypted, `history.retentionDays`, at most 900 KiB each, plus the **Record Secret history** switch in `k9w-history-0`). Without them the history is off | yes |
| `k9w-events-0` … `k9w-events-7` | What k9w refused and, as far as `ai.config.questionLog` allows, the questions behind it (encrypted with a key derived from `conv-key`, 30 days, at most 900 KiB each). A pod starts without them | with the conversations only |

A pod does not start when one of those it needs cannot be read. Writes are small and rare:
at most two statistics updates and six usage updates a minute from a pod that has something to
count (more near a daily token limit), a write per sign-in attempt, per port forward made or
ended and per passkey step, and about one per finished assistant turn (to the conversation's shard).

**Capacity.** A Secret holds 1 MiB. In a cluster `k9w-users` takes roughly 2,000 to 2,800
accounts (fewer with long names or passkeys) and `k9w-clusters` a few hundred clusters. When a
Secret k9w has read or written is 80% full, administrators get a `StateAlmostFull` warning in
the header diagnostic, and `GET /api/admin/backup` lists the usage. A write the API server
refuses for size answers `507 state_full` and names the Secret; reads and sign-ins of enrolled
users keep working. To make room delete unused accounts, passkeys or clusters. A cluster record
is bounded: CA data 64 KiB, client certificate 32 KiB, key and token 16 KiB.

## Upgrade and uninstall

### Upgrading to the install user

From assess-1 on, k9w impersonates `k9w:install:<release namespace>` (in local mode `k9w:install:local`, or
`--install-name`) instead of `k9w:<username>`, and sends the account in the user extra `k9w.io/user`.

1. **The chart's ClusterRole changes with the upgrade.** Nothing to do for the primary cluster.
2. **Remote clusters:** open Admin > Clusters, `y` on each remote row, and apply the new manifest there
   (`kubectl apply -f`), then press Applied. Until then the old impersonator role refuses the new user
   name: the cluster shows as reachable but every request is `403`. The connection test (`t`) says
   whether the credentials can impersonate the install user, and warns if they may impersonate any user.
3. **Bindings to `k9w:<username>`.** A `RoleBinding` or `ClusterRoleBinding` whose subject is a `User`
   named `k9w:<someone>` no longer applies. List them with
   `kubectl get rolebindings,clusterrolebindings -A -o json | jq -r '.items[] | select(any(.subjects[]?; .kind=="User" and (.name|startswith("k9w:")))) | "\(.kind) \(.metadata.namespace // "-") \(.metadata.name)"'`
   and replace each with a user row in the cluster's access table, then delete it.
4. **Viewers and editors.** On a cluster with no saved table they have no namespace until you assign some:
   Admin > Clusters, `x`, then for each row type namespaces or click `none` to make it `all`.
   From a shell: `printf '%s' '[{"subject":"group","name":"k9w:viewer","role":"viewer","namespaces":[]}]' | kubectl -n <ns> exec -i deploy/<release>-k9w -- k9w cluster access default --set -`
   (then restart k9w).
5. **Administrators.** `k9w:super-admin` (the old `k9w:admin`) keeps admin on all namespaces of every cluster. To lower
   every super-admin on a production cluster, add a `k9w:super-admin` row with role `viewer` to that cluster's table.
   `k9w:app-admin` no longer exists: an upgrade removes it from its members and logs a warning naming them
   (`upgrade: k9w:app-admin no longer exists`); give each a `cluster-admin` row on the clusters they should
   administer, or put them in `k9w:super-admin`.
6. **`kubeadm:` groups** are refused in `auth.groups`, `--groups` and accounts, like `system:` ones.

```sh
helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values
```

To check which settings an upgrade changes versus which ones stay overridden in the Admin Console (or locked by Helm), see [Where each setting lives](wiki/Configuration-Sources.md).

With one replica the Deployment uses `strategy: Recreate`: the old pod stops before the new
one starts, so a short outage on every upgrade is expected. Sessions, lockouts, statistics,
token budgets, port forwards and assistant conversations survive it (a turn that is running is
lost); open shells and the limit per client address start over. With [several replicas](#replicas) the pods are replaced one by
one and there is no outage.

Upgrading from a release without the newer Secrets: `helm upgrade` creates them and extends the
Role in the same step. A `stats.json` on a
[data volume](#persistence) is added to `k9w-stats` at the first start.

**Hand-written manifests.** A release with stored assistant conversations needs the Secrets
`k9w-conv-0` … `k9w-conv-15` (empty, type `Opaque`) and `get`/`update` on them in the Role,
when the assistant is on. Without them a pod with the assistant on does not start. Render them with
`helm template`, or create them:

```sh
for i in $(seq 0 15); do kubectl -n k9w create secret generic k9w-conv-$i; done
```

and add `k9w-conv-0` … `k9w-conv-15` to the `resourceNames` of the Role rule for the other
k9w Secrets. `conv-key` is added to `k9w-keys` at the first start.

### Uninstall

```sh
helm uninstall k9w -n k9w
```

**This deletes everything k9w stored in the cluster**: accounts, keys, saved clusters (and their
credentials), assistant settings and conversations, statistics, and the volumes the chart
created. There is no way back, so make a [backup](#backup-and-restore) first if in doubt, and
keep it outside the cluster.

The state Secrets and volumes carry `helm.sh/resource-policy: keep`, so no upgrade or rollback
can delete them. A `pre-delete` hook does, which only an uninstall starts: a Job
`<release>-k9w-cleanup` running the k9w image, with a ServiceAccount that may `patch` and `delete`
those Secrets and claims by name (it cannot read a Secret) and list Deployments. The Job, its
ServiceAccount, Role, RoleBinding and NetworkPolicy are removed once it succeeds.

| What | After `helm uninstall` |
|---|---|
| Secrets `k9w-users`, `k9w-keys`, `k9w-ai`, `k9w-clusters`, `k9w-logins`, `k9w-activity`, `k9w-stats`, `k9w-user-stats`, `k9w-ai-usage`, `k9w-portforwards`, `k9w-challenges`, `k9w-prefs`, `k9w-rightsizing`, `k9w-alerts`, `k9w-alertmanager`, `k9w-settings`, `k9w-security`, `k9w-security-images`, `k9w-conv-0` … `15`, `k9w-history-0` … `7`, `k9w-events-0` … `7` | deleted by the hook |
| Claims `<release>-k9w-data` and `-audit` the chart created (also when persistence is off by now) | deleted by the hook. A volume with `reclaimPolicy: Retain` stays: `kubectl get pv` |
| Deployment, Service, ServiceAccounts, Ingress or HTTPRoute, NetworkPolicy, PodDisruptionBudget, ConfigMap, Roles and bindings, ClusterRoles and bindings, admission policy | deleted by Helm |
| The namespace | kept: `kubectl delete namespace k9w` if nothing else is in it |
| `persistence.existingClaim`, `audit.persistence.existingClaim`, and your Secrets and ConfigMaps (TLS, `ai.existingSecret`, backup credentials, webhook token, CA bundles) | kept: they are yours. A claim of yours may hold `audit.jsonl` and `stats.json` |

To keep the data, for a later install in the same namespace, set `uninstall.keepData=true` with an
install or upgrade **before** you uninstall (`helm upgrade k9w deploy/helm/k9w -n k9w
--reuse-values --set uninstall.keepData=true`), or run `helm uninstall --no-hooks`. A new install
in that namespace (Helm, under the same or another release name) then uses the same
accounts, keys and clusters. A second release beside a running one is refused, since the two would
share them; the hook also removes nothing while another k9w Deployment is in the namespace.

- **Installing over kept data.** Helm uninstalls, and so runs the hook, when `helm install
  --atomic` fails, and Flux does with an install remediation. Set `uninstall.keepData=true` for
  such an install.
- **The Job fails** (no image, no quota, a policy of the namespace): the uninstall stops and the
  release stays. Read `kubectl -n k9w logs job/k9w-cleanup`, fix it and uninstall again, or use
  `--no-hooks` and delete by hand as below.
- **The image** must be one that has `k9w uninstall-cleanup`: with an older `image.tag` the Job
  fails the same way.
- **Tools that render the chart themselves** (`helm template`, GitOps tools
  without Helm hooks) get no Job, and their delete keeps the data or removes it as they do any
  object. The Job is only rendered when Helm can read the cluster.
- `--keep-history` keeps the release record, not the data: a rollback of it does not bring
  accounts back.

#### Without Helm

Deleting the namespace of manifests you rendered with `helm template` removes the namespace and everything in it, the Secrets and
claims included (the admission policy allows deletes of a namespace that is going away). To keep
the namespace, delete the admission policy first, wait some seconds, then delete by name (add the
claims you made):

```sh
kubectl delete validatingadmissionpolicybinding,validatingadmissionpolicy k9w-k9w-state
kubectl -n k9w delete secret k9w-users k9w-keys k9w-ai k9w-clusters k9w-logins \
  k9w-activity k9w-stats k9w-user-stats k9w-ai-usage k9w-portforwards k9w-challenges k9w-prefs k9w-rightsizing k9w-alerts k9w-alertmanager k9w-settings k9w-security k9w-security-images \
  $(printf 'k9w-conv-%d ' $(seq 0 15)) $(printf 'k9w-history-%d ' $(seq 0 7)) \
  $(printf 'k9w-events-%d ' $(seq 0 7))
kubectl -n k9w delete deployment,service,serviceaccount,configmap,networkpolicy,role,rolebinding \
  -l app.kubernetes.io/name=k9w
kubectl delete clusterrole,clusterrolebinding -l app.kubernetes.io/name=k9w,app.kubernetes.io/instance=k9w
```

The last line also matches a Helm release named `k9w` in another namespace: check with
`kubectl get clusterrole,clusterrolebinding -l app.kubernetes.io/name=k9w` and delete by name then.
While the policy exists, one Secret can be deleted after
`kubectl -n k9w annotate secret <name> k9w.io/allow-wipe=true`.

#### What no uninstall removes

- **RBAC you applied from k9w's manifest**, on this cluster or on clusters added in the console
  (k9w itself creates nothing there). Another k9w that serves the same cluster uses the same names,
  so check first. On each such cluster:

  ```sh
  kubectl delete rolebindings --all-namespaces -l app.kubernetes.io/managed-by=k9w-access
  kubectl delete clusterrolebindings,clusterroles -l app.kubernetes.io/managed-by=k9w-access
  # clusters added in the console: the impersonator and its ServiceAccount with its tokens
  kubectl delete clusterrolebinding,clusterrole k9w-impersonator
  kubectl delete namespace k9w-system
  ```

  Local mode can also have made bindings for groups created in the console:
  `-l app.kubernetes.io/managed-by=k9w`. Delete credentials of other kinds you gave k9w too.
- **Backups in object storage**: delete the objects below `backup.objectStorage.prefix`
  (`aws s3 rm s3://<bucket>/k9w/ --recursive`, plus old versions if the bucket is versioned or
  locked), and the access key or IAM role. Backup files you downloaded are yours to delete, as are
  the age private keys.
- **Copies elsewhere**: pod logs and the audit lines in your log system, the receiver of
  `audit.webhook`, what model providers received, etcd snapshots and volume snapshots, and the API
  server's audit log.

`hack/uninstall-e2e.sh` checks on a kind cluster that nothing of a release is left.

### Rolling back to an older release

An older k9w does not know what a newer one stored. Before going back:

- **Settings changed in the admin console (local mode).** From this release on, k9w keeps keys
  it does not know and applies the others. Releases before it (v0.1.0 included) set the **whole**
  file aside as `settings.json.failed` when it holds one unknown key, such as
  `feature-port-forward`, so session timeouts, the group allowlist and trusted proxies silently
  go back to the flags and defaults. Reset newer settings first, or repeat the old values as
  flags. After rolling forward again, check for `settings.json.failed` and rename it back.
- **Accounts.** Newer account records carry a newer schema number, and an older k9w disables
  an account it cannot read ("the account is disabled (delete and recreate it)"). **Do not
  delete it**: the newer release accepts it again. This hits accounts with a passkey (a
  release without passkeys) and accounts with a pending enrollment link. Before going back,
  let the owner use the link, or set a password with `k9w user passwd <name> --temporary`; for
  passkeys run `k9w user reset-2fa` (`k9w user list` shows both). Keep one administrator with
  TOTP only until you are sure you will not roll back.
- **Alerts (multi-channel, schema v3).** Once a cluster's channels are migrated or edited, the
  alerts store (`k9w-alerts` Secret or `alerts.json`) is upgraded to schema version `3`, stores
  channels under `cluster.<id>.channels`, and deletes legacy single-channel keys (`.token`,
  `.link`, `.mm`, `.mmtoken`). An older release (`<=` the previous release before multi-channel)
  cannot read schema `3` (`ErrNewerSchema`) and will not see channels from legacy keys. Rolling back
  to that earlier release therefore requires restoring the pre-upgrade `k9w-alerts` Secret (or
  `alerts.json`) / `.k9wb` backup, or re-setting up alerts after clearing/resetting the alerts
  store.
- **Backups.** A backup made by this release cannot be restored by an older one. Restoring a
  backup brings back links that were pending when it was made, until they expire.
- **AI budgets.** An older release may neither count nor keep the daily token usage, so limits
  restart from zero while it runs.
- **Stored conversations.** A release without them shows none and does not delete those of
  accounts you delete or disable; they are readable again after rolling forward.
- **Restores.** An older replica ignores the restore lock. Do not restore while replicas run
  different releases.
- **Helm.** `helm rollback` brings back old values too. To change only the image, use
  `helm upgrade --reuse-values --set image.tag=<old>`.

### What protects the state

> Earlier versions of the chart listed the Secrets, empty, in every release, and
> **`helm upgrade --force` or `helm rollback --force` then wiped every account, key and
> cluster.** Upgrade to this chart before using `--force`. The upgrade itself is safe, with or
> without `--force`: existing Secrets keep their data.

- **Helm never writes a Secret that exists.** The chart leaves it out of the release. A missing
  one is created by a `pre-install` and `pre-upgrade` hook, which is part of no release either,
  so `upgrade` and `rollback`, forced or not, have nothing to replace. `helm get manifest` does
  not show the Secrets (`helm get hooks` shows those a hook created). Do not install with
  `--no-hooks`: the pod would not start for want of its Secrets. `helm upgrade` creates again a
  Secret someone removed, empty: restore its content from a backup.
- **An admission policy refuses the rest** (`stateGuard`, Kubernetes 1.30 or later): a request
  that would leave one of these Secrets without data, and any delete of one. This covers
  `kubectl replace`, `kubectl replace --force`, a GitOps "replace" or "force" sync, and
  `rollback --force` to an old release. k9w's own writes are not affected, nor is deleting the
  whole namespace. On an older cluster, or without the right to create admission policies
  (`stateGuard.enabled=false`), nothing refuses them: never replace or force manifests that
  contain the Secrets. The policy and its binding are cluster-scoped: a deployer with limited
  rights (a CI role, an Argo CD project's resource allow list) needs these two kinds too.
- **Tools that render the chart** (`helm template`, Argo CD) see plain
  Secrets without data, as before. Applying them keeps what is in them. Leave "replace" and
  "force" off for them; with the policy such a sync fails instead of erasing.
- **Rolling back to an earlier chart version** fails the first time with
  `no Secret with the name "k9w-users" found`, and changes none of the Secrets. Run the same
  command again, **without `--force`**. The admission policy stays behind (the old release does
  not know it); to remove it: `kubectl delete validatingadmissionpolicy,validatingadmissionpolicybinding
  <name>`, the one ending in `-state` that `kubectl get validatingadmissionpolicy` lists.
- An upgrade is refused when one of these Secrets lacks `helm.sh/resource-policy: keep`
  (re-created by hand): Helm could delete it. The message gives the command that adds it.

## Backup and restore

`k9w backup` writes the whole state into one encrypted file; `k9w restore` checks such a file,
shows what would change, and replaces everything with it
([ADR 0016](decisions/0016-backup-restore.md)). The file holds the Secrets marked *yes* in
[the table above](#where-k9w-keeps-its-data) (the stored AI conversations only with
`--include-conversations`), a manifest, and reference Helm values derived from the running configuration, without
secrets. It is encrypted with a passphrase of at least 16 characters (argon2id,
XChaCha20-Poly1305 in 1 MiB chunks). Keep the passphrase apart from the file: nothing else opens it.

### Runbook

1. **Every night, automatically.** Turn on
   [scheduled backups to object storage](#scheduled-backups-to-object-storage): make two age
   keys, keep both identities outside the cluster, put the public keys in
   `backup.objectStorage.recipients`. Check the first run in the Backup section (`:backup`, panel
   Object storage) or with `k9w backup list`.
2. **Before an upgrade or a risky change.** Export by hand: the console's **Export** (`e`), or
   `kubectl -n k9w exec -i deploy/k9w -- k9w backup --out - --passphrase-file - < pass.txt > k9w.k9wb`.
   Then `k9w restore --dry-run` on it: a backup you cannot open is not one.
3. **Restore into the same installation** (data lost, a bad change). Look first with `--dry-run`
   or **Import** (`i`); read the preview; restore. In the console the safety backup downloads
   before anything is written; with the CLI, name it with `--safety-out`. Then follow
   [what happens to sessions](#what-happens-to-sessions) and check the pods.
4. **Restore into another environment** (cluster to cluster, another namespace, local mode to a
   cluster and back). Install the chart there first (it creates the empty Secrets; k9w must be at
   least the version that made the backup), then restore. The preview shows what differs.
   Things that do not travel: Helm values (only shown), settings saved in a local-mode console,
   and passkeys when the external URL differs (those users use TOTP or a recovery code and
   register a passkey again). The backup's remote clusters are tested from where you run it:
   check `networkPolicy.egressToClusters` for the new place.
5. **Restore from the bucket.** `k9w backup list s3://BUCKET/PREFIX/`, then
   `k9w restore --from s3://BUCKET/KEY --identity FILE` (`--dry-run` first), or the console's
   Object storage panel, where you paste the identity for that one request. The identity is the
   only thing that opens the backup: with every identity lost, the backups are lost.
6. **After a restore**, delete the safety backup once the result is checked. It is as sensitive
   as any backup.

#### What happens to sessions

A restore **signs everyone out**, the admin who ran it included, also when the keys did not
change. For about 15 seconds every pod answers `503 restore_in_progress` (the liveness probe
excepted), cuts shells, log and watch streams, port forwards and running assistant turns, and
drops conversation changes it had not saved. The restored accounts, groups, clusters and
conversations are the backup's: an account created after the backup is gone, one deleted
after it is back. Sign-in counts, session activity, port forwards and passkey requests are not
in a backup: a restore leaves them as they are (the sessions and forwards they name have ended).
Statistics and token counters are the backup's. Each pod reloads
by itself; one that cannot start with the restored state exits so that Kubernetes starts it
again.

A backup made before you deleted an account, or revoked an API key or a cluster credential,
brings them back: rotate such credentials at their source after a restore.

### Manual backup and restore

**Back up** from inside the pod (its ServiceAccount already reads the Secrets), the passphrase
on the first line of standard input:

```sh
kubectl -n k9w exec -i deploy/k9w -- k9w backup --out - --passphrase-file - < pass.txt > k9w-backup.k9wb
```

or from your machine with a kubeconfig that may `get` and `update` the `k9w-*` Secrets (the
passphrase is asked twice):

```sh
k9w backup --namespace k9w            # writes k9w-backup-<UTC time>.k9wb here, mode 0600
```

**Stored AI conversations** are left out unless you add `--include-conversations`
([ADR 0019](decisions/0019-backup-conversations-opt-in.md)): they hold cluster data people read
and what they asked, and whoever has the file and its passphrase reads them all. A restore of a
backup without them deletes the conversations stored at that time (the preview says so). The event
log (`k9w-events-*`) holds questions too and follows the same choice; a backup without it leaves the
log as it is when it was made with the same keys, and clears it otherwise.

**Restore** — always look first; `--dry-run` decrypts, checks and shows, and writes nothing:

```sh
k9w restore --namespace k9w --in k9w-backup-20261202-101500.k9wb --dry-run
k9w restore --namespace k9w --in k9w-backup-20261202-101500.k9wb   # asks you to type the namespace
```

or through the pod (there is no disk there: the safety backup comes back on standard output):

```sh
(cat pass.txt; cat k9w-backup.k9wb) | kubectl -n k9w exec -i deploy/k9w -- \
  k9w restore --in - --passphrase-file - --yes-i-typed k9w --safety-out - > k9w-safety.k9wb
```

What a restore does:

1. **Checks, before anything is written**: the file is a k9w backup of a format this release
   reads, no byte was changed, added or cut, every part matches the SHA-256 of the manifest,
   keys, users, assistant settings and clusters are all there, the records are of formats this
   release reads (a backup of a **newer** k9w is refused: upgrade first), and they verify with
   the keys inside the backup. A wrong passphrase or a damaged file stops here.
2. **Shows** backup and installation side by side (users and admins, clusters, conversations
   or "not in this backup", AI providers, settings), the reference values that differ (never applied: change the Helm
   values yourself), whether the backup's remote clusters answer, and warnings. **A different
   external URL makes passkeys useless** (they are bound to the address): those users sign in
   with TOTP or a recovery code and register a new passkey.
3. **Asks for the namespace** to be typed (`restore` in local mode), or `--yes-i-typed`.
4. **Writes**: takes a lock. Every k9w pod answers `503` (the liveness probe excepted), closes
   its live streams and port forwards, drops unsaved conversation changes and refuses to write
   anything of the state it had. After 6 seconds (every pod has seen the lock) the restore saves a
   **safety backup** of the current state with the same passphrase, writes every Secret, the keys
   last, and lets go. The whole restore takes about 15 seconds.
   Every pod reloads by itself; one that cannot start with the restored state retries for about
   15 seconds, then exits so Kubernetes restarts it (it never goes back to the old settings).
   **Everyone is signed out**. Parts the backup does not have (the conversations of a
   backup made without them, statistics) are emptied: a restore replaces everything. The
   command prints `Written:` and what it wrote; check the pods (`kubectl get pods`) to see them
   back.

A restore that fails halfway names what it wrote and leaves the lock; each pod ignores it 10
minutes after it first saw it. Restore the safety backup, and `k9w restore --namespace k9w
--unlock` removes the lock if needed. A safety backup holds the state as it was, damaged or not:
if it does not pass the checks, `k9w restore --force` restores it anyway (only safety backups;
user records that do not verify stay refused). Keep the safety backup until you have checked the
result, then delete it.

**A restore trusts the file completely**: it replaces the signing keys, users and settings with
the backup's. Restore only files you made, kept where only admins can write. The preview shows
the installation the backup comes from and warns when it is another one.

A backup restores anywhere ([runbook, step 4](#runbook)): `--users-file` selects local mode,
`--namespace` a cluster. The pods pick the restored state up without a restart.

**In the admin console.** The **Backup** section (`:backup`, `k9w:super-admin` and a two-factor
verification) does the same from the browser, through the pod's own ServiceAccount. **Export**
(`e`) downloads the file; the stored AI conversations go in only when you check **Include
stored AI conversations** (unchecked by default). **Import** (`i`) uploads one (at most 64 MiB; a larger one, or a
damaged safety backup (`--force`), needs the CLI), shows the same preview, with a red warning
when the backup was not made by this installation, and restores after you type the namespace
and verify again. The safety backup comes down to your browser before anything is written (a
pod has no disk that survives); if it cannot be delivered, nothing is written. The answer asks
proxies not to buffer it (`X-Accel-Buffering: no`, honoured by ingress-nginx); behind a proxy
that buffers anyway, restore with the CLI. With several replicas the import's check lives in
one pod: the confirmation needs session affinity, or it asks you to upload again. Then every pod
answers `503` for a few seconds and reloads, everyone is signed out, and the page leads to the
sign-in. A restore that fails part way names the parts written; restore the safety backup with
the CLI. Upload and check happen in the pod's memory (argon2 takes up to 128 MiB): one at a
time per pod, and one checked backup per pod, which fits the chart's 192 MiB memory limit for
usual states; raise it if your state nears the 64 MiB upload limit.

Store backups with the same care as cluster credentials: a backup and its passphrase give every
key k9w has (sessions, TOTP secrets, API keys, cluster credentials, and the conversations when
included).

### Troubleshooting slow reads of k9w-keys

If the log shows `restore: the keys cannot be read ... context deadline exceeded`
or `restore: cannot read the keys` with a timed-out `GET secret <namespace>/k9w-keys`,
check API server latency and connectivity from the pod. A timeout alone does not mean
a restore is running.

For a slow API server, raise `state.readTimeout` (for example, to `45s`). To keep serving
reads through longer outages, raise `state.unreadableAfter` (for example, to `3m`).
A super-admin can change both in **Admin > Server > State** and save without restarting
pods. The equivalent Helm options are `--set state.readTimeout=45s --set state.unreadableAfter=3m`.

Each write still requires a fresh successful keys read, even during a brief outage.
A shorter request deadline still applies. If slow reads also delay pod startup, check
that `startupProbe.failureThreshold` and `startupProbe.periodSeconds` allow time for
multiple keys reads. The first failed poll starts the outage window.
Once it expires, failed polls trigger `503 state_unreadable` on all routes except
`/healthz`. A successful poll clears the outage unless a restore is in progress.

## Scheduled backups to object storage

k9w can upload a backup on a schedule to S3-compatible storage (AWS S3, MinIO, Ceph, Cloudflare
R2, or GCS through its interoperability API)
([ADR 0017](decisions/0017-object-storage-backups.md)). It is off by default.

The backups are encrypted to **age public keys**, so k9w can write them but cannot read them.
The private keys stay with you, outside the cluster. Someone who reads the bucket, or the
cluster's Secrets, learns nothing from the backups.

In a cluster the admin console's **Backup** section shows these settings read-only (`c`, members
of `k9w:super-admin`): each value with the source `helm`, never a secret, and the values snippet that
gives them, with the `networkPolicy.objectStorage` entries and the credentials Secret or IRSA
role to fill in. There is no web override in a cluster, so the app and the chart never disagree:
change them with `helm upgrade`. In local mode they are editable there
([local-mode.md](local-mode.md#scheduled-backups-to-object-storage)).

How it runs:

- Exactly one pod makes each scheduled backup: daily at 02:00 UTC by default, a slot missed
  while k9w was down runs once after the start if it is less than 6 h late, and a failure is
  retried twice, 15 minutes apart.
- After a successful upload, the backups beyond the newest 14 (`keep`) are deleted. This counts the
  backups of this installation directly under the prefix that are named `k9w-backup-YYYYMMDD-HHMMSS.k9wb`
  and carry its origin tag: the scheduled ones and those of `k9w backup --to s3://BUCKET/PREFIX/`
  (the default name). To keep a CLI backup for good, give it a name of its own
  (`--to s3://BUCKET/PREFIX/before-upgrade.k9wb`) or another prefix; retention never touches those.
  Objects without the tag (uploaded by hand or by another tool) are never deleted.
- The stored AI conversations are left out unless `includeConversations: true`; whoever holds a
  backup and a private key then reads every user's conversations. Restoring a backup without
  them deletes the conversations stored at that time.
- Failures show in the pod log, the audit log (`backup_upload`), and, for admins, in the header
  diagnostic.

**1. Make the keys** where the backups will be restored: your machine, or a vault. Keep two
identities, in two places. Losing every identity loses every backup.

```sh
age-keygen -o k9w-backup-1.txt          # or: k9w backup keygen --out k9w-backup-1.txt
age-keygen -o k9w-backup-2.txt          # a second one, kept offline
grep 'public key' k9w-backup-*.txt       # the age1... lines go into the values
```

**2a. MinIO** (or Ceph, R2, GCS HMAC): a bucket, and a user that may only use it:

```sh
mc mb myminio/k9w-backups
cat > k9w-backup-policy.json <<'EOF'
{"Version": "2012-10-17", "Statement": [
  {"Effect": "Allow", "Action": ["s3:ListBucket"], "Resource": ["arn:aws:s3:::k9w-backups"]},
  {"Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"],
   "Resource": ["arn:aws:s3:::k9w-backups/k9w/*"]}]}
EOF
mc admin policy create myminio k9w-backup k9w-backup-policy.json
mc admin user add myminio k9w-backup "$(openssl rand -hex 20)"   # note the secret
mc admin policy attach myminio k9w-backup --user k9w-backup
kubectl -n k9w create secret generic k9w-backup-s3 \
  --from-literal=access-key-id=k9w-backup --from-literal=secret-access-key=<the secret>
```

```yaml
backup:
  objectStorage:
    enabled: true
    endpoint: http://minio.minio:9000      # https://... for a MinIO with TLS (caConfigMap for a private CA)
    allowHTTP: true                        # in-cluster http only: the requests are signed, not encrypted
    pathStyle: true
    bucket: k9w-backups
    recipients: [age1..., age1...]
    credentials:
      existingSecret: k9w-backup-s3
networkPolicy:
  objectStorage:
    to:
      - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: minio}}
```

With `networkPolicy.objectStorage.ports` empty, the egress port is the endpoint's port: 9000
here, 443 for an https URL without a port. Key rotation: update the Secret. It is read for every
request, so no restart is needed. On **GCS**, create an HMAC key for a service account that
holds `roles/storage.objectAdmin` on the bucket. Use `endpoint: https://storage.googleapis.com`
and `region: auto`. GKE Workload Identity does not issue S3 credentials. On **R2**, use
`endpoint: https://<account>.r2.cloudflarestorage.com` and `region: auto`.

**2b. AWS S3 with IRSA** (no stored key):

1. The cluster's OIDC provider must be an IAM identity provider (`eksctl utils
   associate-iam-oidc-provider --cluster <name> --approve`).
2. Create a role whose trust policy lets the k9w ServiceAccount assume it, and grant it the
   bucket:

```json
{"Version": "2012-10-17", "Statement": [{"Effect": "Allow",
  "Principal": {"Federated": "arn:aws:iam::<account>:oidc-provider/oidc.eks.<region>.amazonaws.com/id/<id>"},
  "Action": "sts:AssumeRoleWithWebIdentity",
  "Condition": {"StringEquals": {
    "oidc.eks.<region>.amazonaws.com/id/<id>:sub": "system:serviceaccount:k9w:k9w",
    "oidc.eks.<region>.amazonaws.com/id/<id>:aud": "sts.amazonaws.com"}}}]}
```

The `sub` is `system:serviceaccount:<namespace>:<name of the k9w ServiceAccount>`: the release's
full name (`k9w` above), or `serviceAccount.name` when you set it.

Permissions: `s3:ListBucket` on the bucket, and `s3:GetObject`, `s3:PutObject` and
`s3:DeleteObject` on `arn:aws:s3:::<bucket>/k9w/*`.

```yaml
backup:
  objectStorage:
    enabled: true
    endpoint: https://s3.eu-west-1.amazonaws.com
    region: eu-west-1
    bucket: k9w-backups
    recipients: [age1..., age1...]
    webIdentity:
      roleArn: arn:aws:iam::<account>:role/k9w-backup
```

The chart projects a ServiceAccount token with the audience `sts.amazonaws.com` into the pod.
k9w exchanges it with STS for credentials that last one hour. The EKS pod identity webhook is
not needed. If the webhook injects `AWS_ROLE_ARN` anyway and `credentials.existingSecret` is
set, the Secret is used and the log says the role is ignored. The NetworkPolicy then also allows
STS, on the port of `webIdentity.stsEndpoint` (443 by default; it must be https), and
`networkPolicy.objectStorage.stsTo` narrows it, for example to a VPC endpoint. Turn on **versioning** or **Object Lock** on the
bucket: then a stolen key cannot erase your backups.

<a id="object-storage-web-identity-audience"></a>
**The audience of the token is never an API server's.** The projected token goes to the STS
endpoint, and whoever runs that endpoint, or sits on the connection to it, holds it for its hour.
Keep `webIdentity.audience` to the audience your cloud's identity provider trusts
(`sts.amazonaws.com` on AWS). Never set one that the cluster's API server accepts (its default
audience, `https://kubernetes.default.svc`, or any in its `--api-audiences`): the token would then
also work as the `k9w` ServiceAccount against the API server. Both the chart and k9w refuse it:

- the chart refuses an empty audience, the default audiences of common distributions
  (`https://kubernetes.default.svc…`, `api`, `k3s`, `rke2`, GKE's
  `https://container.googleapis.com/…`) and those you list in `webIdentity.apiAudiences`;
- k9w reads the token itself, at start and before every exchange, so hand-written manifests
  are checked too. It also refuses a token with no audience, one whose audience
  is its own issuer (the default of `--api-audiences`) or is shared with the token of the pod's
  ServiceAccount (the API server's own audiences), and those named in `--api-audiences` (env
  `K9W_API_AUDIENCES`, comma-separated; CLI `--s3-api-audiences`). It does not start with such a
  token file.

In plain manifests, give the projected token an `audience` of its own and, if your API server
has several audiences, name them:

```yaml
env:
  - {name: K9W_API_AUDIENCES, value: "https://my-api.example.com"}
volumes:
  - name: backup-token
    projected:
      sources:
        - serviceAccountToken: {audience: sts.amazonaws.com, expirationSeconds: 3600, path: token}
```

k9w also refuses an `http` STS endpoint
(the check is in the exchange itself, also for `k9w backup --s3-sts-endpoint`), and never follows a
redirect with the token.

**Trust of the STS endpoint.** The exchange trusts the system roots, not `caConfigMap`: the CA of
the storage does not vouch for the endpoint that receives the token. An STS endpoint with a private CA
(MinIO's, an internal gateway) needs `webIdentity.stsCaConfigMap` (a ConfigMap with `ca.crt`; env
`K9W_BACKUP_S3_STS_CA_FILE`, flag `--backup-s3-sts-ca-file`, CLI `--s3-sts-ca-file`), which is added to
the system roots for STS only. `region` is letters, digits and `-` only (`auto` for R2): it is part of the STS and S3 host names.

The other values (`schedule`, `keep`, `catchup`, `prefix`, `conversations`) are in the
[values table](#values). Give each installation its own `prefix`: two installations that share
one still delete only their own old backups (each upload names its installation in the object
metadata), but `keep` applies to each and the console lists both. With plain manifests, set the same as `K9W_BACKUP_*` variables (`k9w serve -h` lists them) and mount
the Secret as a directory at `K9W_BACKUP_S3_CREDENTIALS_DIR`.

**Check it.**

- Run one now: admin API `POST /api/admin/backup/bucket/run`, or
  `kubectl -n k9w exec deploy/k9w -- k9w backup --to s3://k9w-backups/k9w/manual/`. In the pod,
  the storage settings and recipients come from its environment.
- The status (last run, next run, warning): `GET /api/admin/backup/bucket`.
- What is in the bucket: `k9w backup list s3://k9w-backups/k9w/`.

**Restore from the bucket** with an identity: the same checks, preview and confirmation as
[above](#backup-and-restore).

```sh
export K9W_BACKUP_S3_ENDPOINT=https://s3.eu-west-1.amazonaws.com K9W_BACKUP_S3_REGION=eu-west-1
export AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=...     # credentials that may read the bucket and write k9w/safety/ (AWS_SESSION_TOKEN too
                                                           # for temporary ones; ~/.aws profiles are not read)
k9w backup list s3://k9w-backups/k9w/
k9w restore --namespace k9w --from s3://k9w-backups/k9w/k9w-backup-20261202-020000.k9wb \
  --identity k9w-backup-1.txt --dry-run
k9w restore --namespace k9w --from s3://k9w-backups/k9w/k9w-backup-20261202-020000.k9wb \
  --identity k9w-backup-1.txt              # asks you to type the namespace
```

`--users-file` restores into local mode instead. The safety backup of the state being replaced
goes to `k9w/safety/` in the same bucket, encrypted to the identity's public key (`--safety-out FILE` keeps it
local instead); retention never deletes it. The admin API does the same from a browser
([api.md, Appendix J](api.md#appendix-j-backups-to-object-storage)). There the identity is sent
in the request body for that request only, and is never stored.

**In the admin console.** The **Backup** section (`:backup`) has an **Object storage** panel below the file
tools. It shows the endpoint, bucket and prefix (never a credential), the schedule and next run, how many
backups are kept, the age public keys, the last run and the warning of a failed upload. `n` runs a backup
now (a two-factor verification may be asked), `j` `k` move along the backups in the bucket and `r` reads
them again. `Enter` on one asks for its age secret key, shows the preview (nothing is written), asks for
the typed namespace and a new verification (made after the preview) and restores, then signs everyone out, as with a file. The key is not stored by the
server. When the feature is off, the panel says how to turn it on. See [keybindings](keybindings.md#backup-backup-section-6).

Memory: a backup is built in memory before the upload (a few MiB for most installations; at
most the size of the `k9w-*` Secrets). The default 192Mi limit has room for it.

## etcd encryption at rest

`k9w-keys` holds the TOTP encryption key, the session sealing key and the CSRF key in
plain form; `k9w-users` holds password hashes, encrypted TOTP secrets and passkeys. Someone with
both can forge sessions. `k9w-ai` holds the assistant's API keys, and `k9w-clusters` the
credentials of remote clusters, and `k9w-conv-0` … `k9w-conv-15` the assistant's conversations
(YAML and logs the users read), each encrypted with a key that is also in `k9w-keys`:
someone who can read both Secrets can decrypt them. The other Secrets hold user names, usage
counts and the targets of port forwards. Enable
[encryption at rest](https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data/)
for Secrets, preferably with a KMS provider, and keep `get` on Secrets in the k9w
namespace limited to the k9w ServiceAccount and cluster administrators.

## Persistence (deprecated)

> **Deprecated:** `persistence.*` is a legacy alias kept for existing single-replica installs (and migrating `stats.json`). New installs should use [`audit.persistence.*`](#audit-log) instead.

Off by default: the pod writes nothing to disk (the root filesystem is read-only). With one
replica, turn [`audit.persistence`](#audit-log) (or legacy `persistence`) on to keep the audit log
of the admin console across restarts. Statistics need no volume
([they are in a Secret](#where-k9w-keeps-its-data)).

```bash
helm upgrade --install k9w deploy/helm/k9w -n k9w --reuse-values \
  --set audit.persistence.enabled=true --set audit.persistence.size=1Gi
```

| Value | Default | |
|---|---|---|
| `persistence.enabled` | `false` | *(Deprecated)* Mount a volume at `/var/lib/k9w` and tell k9w (`--data-dir`, `K9W_DATA_DIR`); prefer `audit.persistence.enabled` |
| `persistence.size` | `1Gi` | Size of the PersistentVolumeClaim the chart creates |
| `persistence.storageClass` | `""` | Empty is the cluster's default StorageClass |
| `persistence.accessModes` | `[ReadWriteOnce]` | |
| `persistence.existingClaim` | `""` | Use this claim instead of creating one |

With it on (and `audit.persistence.enabled=false`), k9w writes `audit.jsonl` there (the audit log, also on standard output, rotated to
`audit.jsonl.1` above 10 MiB, so at most about 20 MiB; when
[`audit.persistence`](#audit-log) is on, the audit log goes to `/var/lib/k9w-audit` instead). The Audit log section reads the file instead of the
5000 events in memory.

A `stats.json` that an earlier version wrote there is added to the Secret `k9w-stats` once, at
the first start, and renamed to `stats.json.imported`.

The chart sets `fsGroup` to the pod's group (65532) so the non-root user can write, and keeps
`readOnlyRootFilesystem`. A PVC the chart creates carries `helm.sh/resource-policy: keep`, so no
upgrade removes it; [uninstalling](#uninstall) deletes it unless `uninstall.keepData` is set. Outside Helm, pass
`--data-dir` to a writable directory.

The chart refuses a volume with [several replicas](#replicas): nothing shared is kept on one.
To keep the statistics of a `stats.json` when you move to several replicas, upgrade once with
one replica and the volume on, then set `persistence.enabled=false` and the new `replicaCount`.

## Audit log

Every event is a JSON line on the pod's standard output ([fields](security.md#audit-log)).
Two more sinks are optional; they can be used together.

### A volume

Keeps the audit log across restarts. One replica only:

```sh
helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values \
  --set audit.persistence.enabled=true --set audit.persistence.size=1Gi
```

| Value | Default | |
|---|---|---|
| `audit.persistence.enabled` | `false` | Mount a volume at `/var/lib/k9w-audit` and write `audit.jsonl` there (`--audit-file`, `K9W_AUDIT_FILE`) |
| `audit.persistence.size` | `1Gi` | Size of the PersistentVolumeClaim `<release>-audit` |
| `audit.persistence.storageClass` | `""` | Empty is the cluster's default StorageClass |
| `audit.persistence.accessModes` | `[ReadWriteOnce]` | |
| `audit.persistence.existingClaim` | `""` | Use this claim instead of creating one |

The file is rotated to `audit.jsonl.1` above 10 MiB, so it uses at most about 20 MiB. With
`persistence.enabled` too, the audit log goes to this volume only, and an `audit.jsonl` left on
the data volume is not read any more. With several replicas the chart refuses both volumes (and
k9w refuses `--audit-file`): the full log is the pods' standard output, and the webhook below.

### A webhook

Posts every event to a collector, in batches of JSON lines (`application/x-ndjson`):

```sh
kubectl -n k9w create secret generic k9w-audit-token --from-file=token=./token
helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values \
  --set audit.webhook.url=https://logs.example.com/k9w \
  --set audit.webhook.tokenSecret.name=k9w-audit-token \
  --set networkPolicy.audit.enabled=true \
  --set 'networkPolicy.audit.to[0].ipBlock.cidr=203.0.113.0/24'
```

| Value | Default | |
|---|---|---|
| `audit.webhook.url` | `""` | `https://`; `http://` for a loopback address (a sidecar), or with `allowHTTP`. No credentials, query or fragment (`--audit-webhook-url`) |
| `audit.webhook.format` | `ndjson` | `ndjson` or `loki` (`--audit-webhook-format`) |
| `audit.webhook.lokiTenant` | `""` | `X-Scope-OrgID` of a Loki with several tenants (`--audit-webhook-loki-tenant`) |
| `audit.webhook.allowHTTP` | `false` | Accept plain `http://`. Refused together with a token (`--audit-webhook-allow-http`) |
| `audit.webhook.tokenSecret.name` / `key` | `""` / `token` | A Secret with the bearer token, mounted as a file; a rotated token is picked up (`--audit-webhook-token-file`) |
| `audit.webhook.caConfigMap` | `""` | A ConfigMap with `ca.crt`, trusted instead of the system roots; read at start (`--audit-webhook-ca-file`) |

k9w never waits for the collector: up to 10 000 events queue in memory, failed requests are
retried, and what does not fit is dropped and counted in the pod log (`audit webhook: events
were dropped`). What the receiver can rely on, and which addresses are refused, is in
[security.md](security.md#audit-sinks). Outside Helm the same flags work in every mode.

### Loki

`audit.webhook.format=loki` posts to the push API of Grafana Loki, without an agent in between:

```sh
helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values \
  --set audit.webhook.url=http://loki-gateway.monitoring.svc/loki/api/v1/push \
  --set audit.webhook.format=loki \
  --set audit.webhook.allowHTTP=true \
  --set networkPolicy.audit.enabled=true \
  --set 'networkPolicy.audit.ports={8080}'
```

The port in `networkPolicy.audit.ports` is the one of the pod behind the Service: 8080 for the
gateway of the Loki chart, 3100 for Loki itself. Use `https` and a token for a Loki outside the
cluster. The labels are `app="k9w"` and `log="audit"` or `log="reads"`; everything else is in the
line:

```logql
{app="k9w", log="audit"} | json | user="alice" | outcome="denied"
```

If an agent such as Promtail or Alloy already sends the pods' standard output to Loki, the audit
log is there already, and the webhook would store it twice.

### Reads

`audit.reads` records who opened what (`object_read`): `objects` for YAML, describe and the like,
`all` for each list and overview too. Reads that the cluster refuses are always recorded. What a
line holds is in [security.md](security.md#reads-in-the-audit-log).

- **Where:** standard output and the webhook only. The audit page, the volume and the pod's memory
  keep changes and sign-ins, so reads cannot push those out, and need no volume of their own.
- **How much:** about 300 bytes a line. 50 people who open 1000 to 2000 views a day each write 15 to
  30 MB a day before compression.
- **Keep it in a log system.** The log of a pod is rotated by the kubelet and deleted with the pod.
  k9w warns at start when reads are on without a webhook.
- **Shorter retention for reads in Loki** (needs the compactor with `retention_enabled`):

```yaml
limits_config:
  retention_period: 8760h
  retention_stream:
    - selector: '{app="k9w", log="reads"}'
      priority: 1
      period: 720h
```

## Replicas

One replica is the default. Several keep k9w up through upgrades, node drains and the loss of a
node. They need no database: what must be shared is already in
[Secrets of the release namespace](#where-k9w-keeps-its-data). Only in a cluster; dev and local
mode are one process.

```sh
helm upgrade k9w deploy/helm/k9w -n k9w --reuse-values --set replicaCount=3
```

Above 1 the chart:

- tells the pods how many they are (`K9W_REPLICAS`, `--replicas`) and their names (`POD_NAME`);
- replaces `Recreate` with `RollingUpdate` (`maxUnavailable: 0`, `maxSurge: 1`), adds a
  PodDisruptionBudget (`minAvailable: 1`; `podDisruptionBudget` changes or removes it) and,
  unless you set `affinity`, prefers different nodes (`topologySpreadConstraints` spreads them
  further, over zones for example);
- sets `sessionAffinity: ClientIP` (3 hours) on the Service;
- refuses `persistence.enabled` and `audit.persistence.enabled`.

Read the guarantees and limits in [security.md](security.md#replicas) first. In short: accounts,
sign-outs, lockouts, statistics, token budgets, port forwards, passkey requests and assistant
conversations are shared, and an admin sees one set of totals; the audit page's recent events
belong to one replica.

### Keep a browser on one replica

Open tables, shells and an assistant turn that is running are one WebSocket to one pod. The Service's `ClientIP` affinity works only where the Service picks the pod: most
ingress controllers and Gateways send to pod addresses themselves, often from few addresses.
Turn their cookie affinity on. Without it everything still works: a reconnecting socket may
reach another pod, which reads the conversation from its Secret, so a follow-up question and a
confirmed proposal work on any pod.

ingress-nginx (see [its status](#ingress-nginx-status)):

```yaml
ingress:
  annotations:
    nginx.ingress.kubernetes.io/affinity: cookie
    nginx.ingress.kubernetes.io/affinity-mode: persistent
    nginx.ingress.kubernetes.io/session-cookie-name: k9w-affinity
    nginx.ingress.kubernetes.io/session-cookie-samesite: Strict
```

Gateway API has no stable field for this; use your implementation's policy. For Envoy Gateway
(not covered by k9w's test scripts):

```yaml
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: BackendTrafficPolicy
metadata:
  name: k9w-affinity
  namespace: k9w
spec:
  targetRefs:
    - group: gateway.networking.k8s.io
      kind: HTTPRoute
      name: k9w
  loadBalancer:
    type: ConsistentHash
    consistentHash:
      type: Cookie
      cookie:
        name: k9w-affinity
        ttl: 12h
```

### Changing the number

- Change it with `replicaCount` only. **Do not use `kubectl scale` or a
  HorizontalPodAutoscaler**: the pods would not know how many they are, and pods added to a
  release of one replica would share nothing.
- From 1 to more: the old pod runs for a moment beside the new ones and does not see their
  sign-outs. If that matters, stop it first
  (`kubectl -n k9w scale deploy/k9w --replicas=0`), then upgrade.
- Back to 1: `--set replicaCount=1`. Nothing is lost.

### What it costs

Each replica is a full pod (see [Memory](#memory)). Each also reads the shared Secrets: with 3
replicas and 200 active users, at most about 30 reads a minute per replica of the revoked
sessions (up to 120 while many requests run longer than a second), 30 a minute per replica for
clusters and assistant settings, 2 activity writes a minute per replica (none with the default
timeouts), 2 writes per login attempt, and the account reads of a single replica. The
[central counts](#where-k9w-keeps-its-data) add a few writes a minute per replica. Every replica
monitors the clusters and, with `volumeStats`, asks the kubelets while its users look at volume
tables.

## Memory

| `resources.limits.memory` | |
|---|---|
| below `128Mi` | refused by the chart; k9w started with such a cgroup limit warns in its log |
| `128Mi` | the least: a few users, and no `k9w user` commands while people sign in |
| `192Mi` (default) | a few users on a small cluster |
| `512Mi` and up | thousands of pods, or several users with all-namespace views |

No limit is allowed but not recommended.

**Large clusters need a higher limit.** At 20,000 pods and 50 viewers across five accounts, peak RSS was 319.9 MiB. A separate [run with GOMEMLIMIT=172MiB](https://github.com/QuanBlue/k9w/blob/master/hack/bench/results/2026-12-19-6dcb99283ccf-large50-gomemlimit172.json) reached 236.6 MiB. The Go limit is a soft target. Both runs were outside a pod and exceeded the chart’s default 192Mi memory limit. For this load, start with 512Mi and measure under your own workload.

The [v0.16.3 benchmark](benchmark.md) recorded median idle RSS of 59.9 MiB. A password login adds an argon2id
hash, which uses 64 MiB for a moment; the server runs one at a time. `k9w user add` or
`passwd` in `kubectl exec` is a second process in the same container with its own 64 MiB
hash.

In an earlier test on kind (cgroup v2) with an older build, one `k9w user add`
overlapping logins got the container `OOMKilled` at a 128Mi limit, and not at 192Mi.

On cgroup v2 the kubelet kills the whole container on an OOM, not just the CLI process,
so the server restarts, its limit per client address starts over and the counts of the last
seconds are lost. That reset is a security cost, so the chart sets the limit to **192Mi**. It requests
**96Mi**, well above the idle use, so that k9w is not scheduled onto a full node and then
evicted first under memory pressure, with the same reset. Two `k9w user`
commands at the same time as a login can still exceed 192Mi; run CLI commands one at a
time.

**Sizing.** Leave the defaults for a few users on a small cluster. For more users with
all-namespace views, or thousands of pods, raise `resources.limits.memory` first (`512Mi` for
five users on 20,000 pods) and `requests.memory` with it. CPU has no limit on purpose: a
password hash and a large list are short bursts. Both `requests` and `limits` can be removed
(`--set resources.limits=null`); without a memory limit k9w sets no Go memory limit and only the
node bounds it, which is not recommended.

To run with 128Mi anyway, do not run `k9w user` while users log in, or run it from a
separate one-off pod with the same image, ServiceAccount and `K9W_GROUPS`, so its hash
is not charged to the server's container.

## Testing the deployment

- `hack/helm-lint.sh`: `helm lint`, renders with several value sets, input the schema
  and templates must refuse, and `kubeconform` on all of it, with the assistant on and off
  (the default render must not change when it is off). Runs in CI.
- `hack/replicas-it.sh`: the state replicas share, on a test cluster given by `E2E_KUBECONFIG`:
  two of each service (sign-in and passkeys, statistics, the assistant's token budget, port
  forward records) on real Secrets with the chart's Role, in a namespace of its own.
- `hack/objbackup-it.sh`: the scheduled backups against a MinIO container of its own: a run
  every minute with `keep` 2, retention, a missing bucket, `k9w backup --to`, and a restore
  from the bucket into local mode and into a kind namespace. Needs docker; kind and helm unless
  `NO_KIND=1`.
- `hack/kind-install-e2e.sh` (which also forces an upgrade and a rollback and tries to
  replace a state Secret): kind cluster `k9w-helm`, metrics-server, Envoy Gateway, a
  test CA and certificate generated at run time, `helm install`, `k9w user add` through
  `kubectl exec`, and a scripted client (`hack/kindclient`) that logs in through the
  gateway over HTTPS, enrolls TOTP, lists pods over the WebSocket as `k9w:viewer` and
  tries a delete. Also: upgrade, uninstall with `uninstall.keepData`, two releases under `/a/k9w` and `/m/k9w` on one host, the runtime
  security settings, NetworkPolicy enforcement and memory.
