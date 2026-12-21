# Installation

> Install, upgrade and uninstall k9w with Helm, behind TLS.

**On this page:** [Requirements](#requirements) · [Helm](#helm) · [Images](#images) · [Behind an Ingress](#behind-an-ingress) · [Behind a Gateway (Gateway API)](#behind-a-gateway-gateway-api) · [Sub path](#sub-path) · [NetworkPolicy](#networkpolicy) · [Upgrade](#upgrade) · [Uninstall](#uninstall) · [Replicas and memory](#replicas-and-memory)

Deploy k9w in a Kubernetes cluster using the signed OCI Helm chart behind TLS (Ingress or Gateway API). Helm is the only in-cluster install (the Kustomize base was removed in v0.1.4); to keep plain manifests, render the chart with `helm template`. For local trials see [Getting Started](Getting-Started), for chart values see [Configuration](Configuration), and review [Security](Security) before exposing k9w. Full detail: [docs/deploy.md](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md).

## Requirements

- Kubernetes **1.28 or later** (the state guard admission policy needs 1.30).
- TLS in front of k9w: an Ingress controller or a Gateway API implementation that ends TLS and forwards the request **path unchanged**.
- An external URL that browsers use, for example `https://k9w.example.com`.
- Optional: metrics-server, for CPU and memory.

> [!IMPORTANT]
> Install **one release per namespace**, preferably a namespace made for k9w: whoever can start a pod there can reach k9w's ServiceAccount and Secrets.

## Helm

```sh
helm install k9w oci://ghcr.io/quanblue/charts/k9w --version 0.17.0 \
  -n k9w --create-namespace -f values.yaml
```

Each GitHub release also attaches the packaged chart (`k9w-<version>.tgz`). The chart is signed with cosign: [how to verify](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#verify-the-chart). It is listed on [Artifact Hub](https://artifacthub.io/packages/helm/k9w/k9w).

Recommended: label the namespace with the `restricted` Pod Security Standard (check other workloads there first).

```sh
kubectl label namespace k9w pod-security.kubernetes.io/enforce=restricted \
  pod-security.kubernetes.io/warn=restricted pod-security.kubernetes.io/audit=restricted
```

<p align="center">
<img src="images/helm-list.png" alt="Helm releases view in k9w" width="800"><br>
<em>Once k9w runs, <code>:helm</code> lists releases (here: test releases).</em>
</p>

## Images

See [Performance](Performance) for the compressed layers by architecture, executable sizes and memory measurements. The default 192Mi limit can be too low for several users watching 20,000 pods. For that workload, start with 512Mi and measure your own cluster.

| Tag | Meaning |
|---|---|
| `ghcr.io/quanblue/k9w:0.17.0` | The release; the chart's default (its appVersion). linux/amd64 and arm64 |
| `ghcr.io/quanblue/k9w:edge` | Follows `master`. It moves: pin it with `image.digest`, or set `image.pullPolicy=Always` |

Images are signed with cosign: [verify the image](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#verify-the-image).

> [!NOTE]
> If you install the chart from a **checkout of `master`** (`deploy/helm/k9w`), set `image.tag=edge`, because that chart can be ahead of the last release.

## Behind an Ingress

TLS is required; rendering fails without `ingress.tls.secretName`.

```yaml
ingress:
  enabled: true
  host: k9w.example.com
  className: <class>
  tls:
    secretName: k9w-tls
trustedProxies: [10.244.0.0/16]   # the addresses your proxy connects from
```

`externalURL` is derived from `ingress.host` and `ingress.path`.

> [!IMPORTANT]
> **Set `trustedProxies`** whenever a proxy is in front. Without it every user shares one sign-in limit.

The community ingress-nginx controller is retired; for new installs use Gateway API or another maintained controller.

## Behind a Gateway (Gateway API)

```yaml
httpRoute:
  enabled: true
  hostname: k9w.example.com
  parentRefs:
    - {name: public, namespace: gateway-system, sectionName: https}
```

The Gateway's HTTPS listener holds the certificate. See the Envoy Gateway example in [docs/deploy.md](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#gateway-api).

## Sub path

`ingress.path` (or `httpRoute.path`) serves k9w at `https://<host><path>`. Do not add rewrite or strip-prefix rules.

> [!WARNING]
> A sub path shares the browser origin with every other application on the host. Use a dedicated host when writes, the shell or Secret reveal are on ([why](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#sub-path-and-a-shared-origin)).

## NetworkPolicy

The default policy limits ports, **not addresses**. For production use [a strict policy](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#a-strict-policy). When enabling right-sizing with a metrics source or chat alerts, configure `networkPolicy.metrics`, `networkPolicy.telegram`, and `networkPolicy.mattermostCompatible` (see [Configuration](Configuration#networkpolicy) and [Chat Alerts Setup](Chat-Alerts-Setup#helm-examples)).

## Upgrade

1. Make a [backup](Backup-and-Restore) first.
2. Run `helm upgrade k9w oci://ghcr.io/quanblue/charts/k9w --version <version> -n k9w -f values.yaml`.

> [!IMPORTANT]
> **Upgrading to v0.7.0:** Alerts move to a channel list per cluster. Existing Telegram and Mattermost-compatible settings migrate on first use, and the alerts store becomes schema 3: going back to v0.6.0 or older needs the `k9w-alerts` Secret (or a backup) from before the upgrade, so make a [backup](Backup-and-Restore) first. In the chart, `alerts.mattermost` and `networkPolicy.mattermost` are now `alerts.mattermostCompatible` and `networkPolicy.mattermostCompatible`; the old keys still work (with a hint in `NOTES.txt`), setting both fails.
>
> **Upgrading to v0.6.0:** Debug containers are new and off by default. `features.debug: true` (with `features.exec: true`) turns them on for the primary cluster; remote clusters stay off until enabled in Admin > Clusters > Edit > Debug or Helm `debug.clusters`. The chart schema is stricter: `imagePullSecrets` entries must be `{name: ...}`, `timezone` must be an IANA name or empty, and `podSecurityContext.seccompProfile.type` must be `RuntimeDefault` or `Localhost`. Metrics sources on a remote `*.svc` URL with `auth` now need `direct: true` (they failed at startup before).
>
> **Upgrading to v0.5.0:** Existing `alerts.telegram` values keep working without breaking changes. Both `alerts.telegram` and the **Mattermost-compatible** `alerts.mattermostCompatible` channel (previously `alerts.mattermost`, kept as a deprecated alias along with `networkPolicy.mattermost`) share the `clusters:` map + `existingSecrets` shape; see [Chat Alerts Setup](Chat-Alerts-Setup) for the exact legacy Telegram migration YAML, Mattermost-compatible setup, link codes, DM-only mode and strict NetworkPolicy rules.
>
> **Upgrading to v0.3.0:** `backup.objectStorage.prefix: ""` now means the root of the bucket; set `k9w/` to keep the old place. Helm values that were ignored before now apply (`alerts.publicURL`, `alerts.rateLimit`, `alerts.telegram.pollTimeout`, and the defaults in Admin > Server and Security), so check them. Without `networkPolicy.strict`, the NetworkPolicy opens the ports of `metrics.clusters` and `ai.config` by itself. People who paired Telegram get security messages about their account in the private chat; each can turn them off in `:profile`.
>
> **Upgrading to v0.2.0:** Move keys out of `ai.apiKeys` first (to `ai.config.providers[].apiKey`, `ai.existingSecret` or Admin > AI): the chart refuses values that still have it. `ai.metrics.prometheus` and `networkPolicy.prometheus` are deprecated but still work for the primary cluster; use `metrics.clusters.default` and `networkPolicy.metrics`. The pod does not start when Secret `k9w-settings` cannot be read. A backup made by v0.2.0 cannot be restored by an older k9w. For remote clusters with a `*.svc` metrics address, apply the cluster's RBAC YAML again.
>
> **Upgrading to v0.1.5:** Live runtime Admin overrides store their state in Secret `k9w-settings` (created automatically by the chart). Top-level `persistence.*` audit volume keys are deprecated in favour of `audit.persistence.*` (existing `persistence.*` values still apply with a chart note).
>
> **Upgrading to v0.1.4:** Object change history (`history.enabled`) is **on** by default, so k9w's ServiceAccount gains a read-only ClusterRole (`<cluster>-history`) with `list` and `watch` cluster-wide on the tracked resource kinds (Deployments, StatefulSets, DaemonSets, CronJobs, Jobs, ConfigMaps, Services, ServiceAccounts, PVCs, Ingresses, NetworkPolicies, HPAs, Roles, RoleBindings, ClusterRoles and ClusterRoleBindings) — **without Secrets**. Setting `history.secrets=true` adds Secrets to that role (letting k9w's token read every Secret); setting `history.enabled=false` grants nothing.

With one replica there is a short outage. Sessions, statistics, port forwards and conversations survive; open shells and a running assistant turn do not. Read the [upgrade notes](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#upgrade-and-uninstall) and, before going back, [rolling back](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#rolling-back-to-an-older-release).

<p align="center">
<img src="images/helm-history.png" alt="Revision history of a Helm release" width="800"><br>
<em>Release history in <code>:helm</code>; <code>r</code> rolls back when writes are on.</em>
</p>

## Uninstall

```sh
helm uninstall k9w -n k9w
```

> [!CAUTION]
> **This deletes everything k9w stored in the cluster**: accounts, keys, saved clusters, AI settings and conversations, statistics and the volumes the chart created.

To keep the data, set `uninstall.keepData=true` with an upgrade **before** uninstalling. RBAC you applied from k9w's manifests and backups in object storage are not removed ([list](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#what-no-uninstall-removes)).

## Replicas and memory

- `replicaCount` is 1 to 10, with no database. Turn on cookie affinity in your ingress or gateway. Do not use `kubectl scale` or an autoscaler.
- The default memory limit is `192Mi`. Large clusters or several users watching all namespaces need `512Mi` or more.

---

<div align="center">

[← Getting Started](Getting-Started) &nbsp;|&nbsp; [Configuration →](Configuration)

</div>
