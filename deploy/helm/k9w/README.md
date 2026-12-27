# k9w

**k9s web UI:** a self-hosted, keyboard-first Kubernetes web UI in a browser tab.
A lightweight Kubernetes Dashboard, Lens, and Headlamp alternative packaged as a single
static binary (Go backend + embedded frontend) with multi-cluster RBAC, a built-in Helm
release manager, and an optional AI assistant. Read-only by default, Kubernetes RBAC
decides, no database, no CDN, no telemetry.

[Website](https://k9w.dev/) · [Wiki](https://github.com/QuanBlue/k9w/wiki) ·
[Comparison](https://github.com/QuanBlue/k9w/wiki/Comparison) ·
[GitHub](https://github.com/QuanBlue/k9w) ·
[Deploy guide](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md) ·
[Security](https://github.com/QuanBlue/k9w/blob/master/docs/security.md)

![k9w cluster overview](https://k9w.dev/img/overview.webp)

> k9w can read Secrets and open shells, and it has had no
> independent security review. Read the
> [security notes](https://github.com/QuanBlue/k9w/blob/master/docs/security.md) before you
> expose it to anyone.

## What it does

- **The k9s keys in a browser:** `j`/`k`, `/` to filter, `:` for any resource (CRDs too),
  `Enter` to drill down, `l` for logs, `Shift-d` for `kubectl debug` (ephemeral containers, copy pod,
  and node debug, opt-in), `shift-x` for the XRay of a workload.
- **Kubernetes RBAC decides:** each request impersonates the signed-in user with the groups
  of the cluster's access table. Built-in roles: viewer, editor, super-admin, and cluster
  admins who manage only their own clusters.
- **Editors read no Secrets by default.** `--set rbac.editorSecrets=namespaces` (in
  `rbac.namespaces`) or `all` lets `k9w:editor` read them, never write, never k9w's own; `all`
  relies on k9w hiding its own Secrets, so use it only when people reach the cluster through
  k9w ([Editors and Secrets](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#editors-and-secrets)).
- **Accounts with two-factor** (TOTP or passkey), a fresh second factor for every write, an
  audit log, an admin console and encrypted backups.
- **AI assistant** (off by default): investigates with your own permissions, cannot write,
  and proposes fixes you confirm or reject.

## Install

Kubernetes 1.28 or later, and TLS in front of k9w (an Ingress or Gateway API).

```sh
helm install k9w oci://ghcr.io/quanblue/charts/k9w -n k9w --create-namespace \
  --set ingress.enabled=true --set ingress.host=k9w.example.com \
  --set ingress.className=<class> --set ingress.tls.secretName=k9w-tls

# Prints a one-time link: open it to set your password and two-factor.
kubectl -n k9w exec deploy/k9w -- k9w user add alice --group k9w:super-admin
```

To share a domain, add a sub path: `--set ingress.path=/k9w` serves k9w at
`https://<host>/k9w`. With Gateway API, set `httpRoute.enabled=true`, `httpRoute.hostname`
(and `httpRoute.path`) and `httpRoute.parentRefs` instead of the `ingress` values.

No Ingress yet? For a quick trial, leave out the `ingress` values, set
`externalURL=http://localhost:8080`, and run `kubectl -n k9w port-forward svc/k9w 8080:80`.
k9w only answers for the host in `externalURL`.

## Main values

| Value | Default | Purpose |
|---|---|---|
| `ingress.host`, `ingress.path` | `""` | Domain and optional sub path; the address becomes `https://<host><path>` |
| `externalURL` | `""` | Only without an Ingress/HTTPRoute, e.g. `http://localhost:8080` |
| `features.readOnly` | `true` | Set `false` to allow edit, delete, scale, restart, drain |
| `features.exec` | `false` | Shell into containers |
| `features.secretReveal` | `false` | Show Secret values |
| `features.portForward` | `false` | Port forwarding from the browser |
| `features.debug` | `false` | Global master switch for debug containers (`Shift-d`; when `false`, debug is off on every cluster; needs `features.exec: true`; adds `pods/ephemeralcontainers` to `<release>-edit` on the primary cluster). Per-cluster switches live in `debug.clusters` and **Admin > Clusters > Edit > Debug** |
| `debug.images` | `[{image: busybox:1.36, description: basic shell tools}, {image: nicolaka/netshoot:v0.13, description: network troubleshooting}, {image: alpine:3.21, description: apk package manager}]` | Allowed OCI images offered in the debug dialog (`{image, description}` objects or plain strings; first entry is the default; max 32, no duplicates; users may pick only from this list). Debug containers use the target pod's `imagePullSecrets` (node debug pods have none); in air-gapped clusters, mirror the images to an internal registry and list their internal references here |
| `debug.sysadminProfile` | `false` | Allow the privileged `sysadmin` debug profile |
| `debug.node.enabled`, `debug.node.namespace` | `false`, `default` | Primary cluster (`default`) defaults for admin / cluster-admin node debug pods (overridden per cluster by `debug.clusters.default.node` or **Admin > Clusters > Edit > Debug**) |
| `debug.clusters` | `{}` | Optional per-cluster debug defaults by cluster id (`default` or remote cluster id): `{enabled, node: {enabled, namespace}}`. Console overrides in **Admin > Clusters > Edit > Debug** win per cluster |
| `debug.podTTL` | `1h` | `activeDeadlineSeconds` safety-net TTL for copy/node debug pods (`5m`–`24h`) |
| `debug.sweeper.enabled` | `false` | Optional sweeper deleting finished/expired `k9w.io/debug` pods managed by `k9w` (grants `list, delete` on pods to k9w's SA only when `true`; shown read-only in **Admin > Server > Debug**) |
| `ai.enabled` | `false` | The AI assistant (needs a model provider) |
| `history.enabled` | `true` | Record how objects change (History view), also changes made outside k9w; k9w's account then lists and watches those kinds cluster-wide. `history.retentionDays` (30), `history.maxVersions` (50, per object) |
| `history.secrets` | `false` | Let k9w's account list and watch Secrets, **so its token can read every Secret**. Needed for the Secret history, which an administrator also turns on in Admin > Security; only key names and a keyed hash per key are stored |
| `rightsizing.enabled` | `false` | Sizing report and suggestions for requests and limits (`:rightsizing`); the default of the switch in Admin > Clusters, which wins over it at runtime. With `true` the chart renders the ClusterRole k9w lists pods and pod metrics with |
| `rightsizing.sampleInterval`, `rightsizing.retentionDays` | `1m`, `30` | Sampling of metrics-server when no Prometheus is connected |
| `metrics.clusters` | `{}` | Declarative per-cluster Prometheus-compatible (`url`, optional `direct`, optional PromQL `filter`) sources by cluster id (`default` for primary); credentials go into `auth.secret` / `metrics.secrets` (stored in Secret `<fullname>-metrics-secrets`), `metrics.existingSecrets`, or `auth.existingSecret`. Console overrides in Admin > Clusters (`p`) win per cluster |
| `alerts.enabled` | `false` | Per-cluster Telegram and Mattermost-compatible alerts with optional read-only assistant chat; default of the primary cluster's switch in Admin > Clusters (`n`), where per-cluster bot tokens, channels (via link code), rules and limits are set. Declarative per-cluster settings and tokens go under `alerts.telegram.clusters` / `alerts.telegram.existingSecrets` (optional `chatId`, optional `name`, optional `receive: false` for a send-only channel) and `alerts.mattermostCompatible.clusters` / `alerts.mattermostCompatible.existingSecrets` (`apiUrl`, optional `wsUrl`, optional `channelId`, optional `delivery`, optional `name`, `token`/`existingSecret`; deprecated alias `alerts.mattermost.*`) and win over console values |
| `alerts.sendResolved` | `false` | Chat message when an alert resolves, for every cluster; `false` leaves it to each cluster's **Resolved messages** switch in the console (off by default). `sendResolved` of a channel in `alerts.telegram.clusters.<id>` or `alerts.mattermostCompatible.clusters.<id>` wins |
| `trafficMap.enabled`, `trafficMap.source` | `false`, `auto` | Service-to-service traffic map (`:traffic` / `:tm`) from existing Prometheus metrics (`auto` uses OTel first and lets OBI fill gaps, or pin `otel` / `obi`; values set here lock the fields in **Admin > Clusters > Edit > General**) |
| `trafficMap.obi.enabled` | `false` | Install OpenTelemetry eBPF Instrumentation (DaemonSet, host network, `CAP_BPF` + `CAP_NET_RAW` + `CAP_PERFMON`) that serves the bytes between workloads to Prometheus |
| `trafficMap.obi.serviceMonitor.enabled`, `.labels`, `.namespace`, `.interval` | `false`, `{}`, `""`, `""` | Create a ServiceMonitor so that a Prometheus Operator scrapes OBI by itself; set `labels` to what your Prometheus selects, e.g. `release: kube-prometheus-stack` |
| `volumeStats.enabled` | `false` | Show `USED` / `%USED` of PVCs and PVs from kubelet `/stats/summary` via a dedicated minimal ServiceAccount (`nodes` + `nodes/stats` only) |
| `pulses.history` | `true` | Keep 24 h of `:pulses` resource health counts using a read-only ClusterRole (`list` on core/apps/batch kinds) |
| `clusters.remote` | `[]` | Declarative remote clusters (`--clusters-config`); read-only in Admin > Clusters, credentials kept in `existingSecret` or `<fullname>-clusters-creds` |
| `rbac.namespaces`, `rbac.editorSecrets` | `[]`, `none` | Namespaces where `k9w:editor` may write (`[]` = read-only), and whether editors may read Secrets (`none`, `namespaces`, `all`) |
| `rbac.accessNamespaces`, `rbac.accessBindings` | `[]`, `false` | Namespaces allowed for per-namespace access-table rows (list of names, or `"all-existing"` alone/in the list to list existing namespaces at install/upgrade time via Helm `lookup`, excluding `kube-system`, `kube-public`, `kube-node-lease` and the release namespace; never a wildcard; new namespaces need `helm upgrade`, and `lookup` returns nothing in `helm template`/dry-run; only adds impersonation of `k9w:ns:<ns>:<role>`, never limits global or admin roles), and whether to create viewer/editor RoleBindings in those namespaces (never the release namespace) |
| `backup.objectStorage.enabled` | `false` | Scheduled age-encrypted backups to S3-compatible storage (`backup.objectStorage.*`) |
| `audit.persistence.enabled`, `audit.webhook.url` | `false`, `""` | Extra audit sinks besides stdout: a PVC (`replicaCount: 1` only) or an HTTPS webhook |
| `audit.webhook.format` | `ndjson` | `loki` sends to the push API of a Grafana Loki (`audit.webhook.lokiTenant`; `audit.webhook.allowHTTP` for one inside the cluster) |
| `audit.reads` | `off` | Record who listed or opened what: `objects` or `all`. Reads the cluster refuses are always recorded. Stdout and webhook only |
| `logLevel`, `timezone` | `info`, `""` | Log verbosity (`debug`–`error`) and display IANA timezone (`""` = browser local); both live-editable in **Admin > Server** |
| `imagePullSecrets` | `[]` | Registry pull Secret references (`[{name: ...}]`) for air-gapped or private registries |
| `ingress.*`, `httpRoute.*` | off | How traffic reaches k9w |
| `replicaCount` | `1` | Pods, 1 to 10; state is kept in Secrets, no database |
| `security.enabled`, `security.schedule` | `false`, `0 2 * * *` | Cluster security checks and their deployment schedule (02:00 UTC by default). With the default schedule, a super-admin can change it live in **Admin > Security > Security scans**. A custom Helm value locks the row. Use `off` for manual scans only |
| `security.probe.enabled`, `security.skipNamespaces` | `true`, `[]` | Probe workload endpoints when security checks are enabled, skipping these namespaces |
| `security.scanner.enabled`, `security.scanner.schedule` | `false`, `30 0 * * *` | Optional scanner CronJob |
| `networkPolicy.enabled` | `true` | Limit the pod's ports |
| `protect.releaseNamespace` | `auto` | `namespace` hides k9w's whole namespace from everyone but `k9w:super-admin`; `objects` (for a namespace shared with other software) shows it read-only and hides only k9w's own objects; `auto` picks `namespace` in a namespace named like the release or `k9w`, `objects` elsewhere |
| `stateGuard.enabled`, `uninstall.keepData` | `true`, `false` | Protect k9w's state Secrets from accidental wipe/delete (Kubernetes 1.30+), and whether `helm uninstall` keeps k9w data |

Every value is described in `values.yaml` and checked by `values.schema.json`; the full
reference is the [deploy guide](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#values).

A `k9w:super-admin` can change runtime settings (`features.*`, global `debug.images` / `debug.sysadminProfile` / `debug.podTTL`, `auth.sessionIdleTimeout`,
`auth.sessionAbsoluteTimeout`, `execIdleTimeout`, `terminal.maxSessions`, `terminal.fileMaxBytes`, `state.readTimeout`, `state.unreadableAfter`, `logLevel`, `timezone`) live in **Admin > Security** and
**Admin > Server** (stored in Secret `k9w-settings`, synced across replicas without restarting
pods), and per-cluster debug switches (`enabled`, `node.enabled`, `node.namespace`) in **Admin > Clusters > Edit > Debug**;
deployment settings (`ingress.*`, `externalURL`, `trustedProxies`, `auth.groups`,
`ai.enabled` startup, `debug.sweeper.enabled`) still use `helm upgrade`.

`helm uninstall` also deletes the data k9w stored in the cluster (accounts, settings); set
`uninstall.keepData=true` to keep it.

## Image vulnerability scanning

Set `security.enabled: true` for k9w to use any Trivy Operator reports it can
read. Set `security.scanner.enabled: true` to install a scanner that fills gaps
and supplies CISA KEV and FIRST EPSS data. k9w writes the image inventory to
`k9w-security-images` during a security check. Allow a scanner run after the
first check to populate that Secret. Missing and stale scans appear as coverage
gaps.

The init container copies Trivy from the image under `security.scanner.image`.
The image is pinned by its OCI index digest. The chart refuses Trivy tags 0.69.4,
0.69.5 and 0.69.6 covered by the [Trivy supply-chain advisory](https://github.com/aquasecurity/trivy/security/advisories/GHSA-69fq-xp46-6x23).

For private images, list existing `kubernetes.io/dockerconfigjson` Secrets in
`security.scanner.registrySecrets`. The scanner mounts them read-only in the
release namespace. If several configs contain the same registry entry, the first
listed Secret wins. The scanner ServiceAccount can only get and update
`k9w-security-images`. The Trivy cache uses a size-limited temporary volume by
default. Set `security.scanner.cache.existingClaim` to reuse an existing PVC.

With NetworkPolicy enabled, the scanner can reach DNS, the API server and TCP
443 for registries, Trivy databases and feeds. Set `security.scanner.proxyEnv`
to supply `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` when required. Use a proxy
reachable within the scanner's egress policy, and include the Kubernetes API
address in `NO_PROXY` if it needs a direct connection. Tune
`security.scanner.resources`, `nodeSelector` or `tolerations` for the scanner pod.

When the check and endpoint probes are enabled, the k9w NetworkPolicy also
allows probed workload traffic. In strict mode set `networkPolicy.security.to`
to the required workload peers.

## Verify

The chart on GHCR is signed with cosign (keyless) by the release workflow:
[how to verify](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#verify-the-chart).

---

Open source, Apache-2.0. Inspired by k9s. Not affiliated with k9s.
