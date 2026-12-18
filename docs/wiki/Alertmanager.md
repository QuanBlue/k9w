# Alerts from Prometheus and VictoriaMetrics

> k9w can act as an Alertmanager: Prometheus and vmalert send their alerts to it, k9w adds its own checks, and one routing tree, one set of silences and one history serve both. amtool, Grafana and Karma keep working.

**On this page:** [What it is](#what-it-is) · [Push: send alerts to k9w](#push-send-alerts-to-k9w) · [Tokens](#tokens) · [Helm values and NetworkPolicy](#helm-values-and-networkpolicy) · [Pull: remote clusters](#pull-remote-clusters) · [Routing, receivers and inhibition](#routing-receivers-and-inhibition) · [Silences](#silences) · [History](#history) · [Built-in rules](#built-in-rules) · [The alerts view](#the-alerts-view-alerts) · [amtool, Grafana and Karma](#amtool-grafana-and-karma) · [Limits](#limits) · [Troubleshooting](#troubleshooting)

## What it is

k9w follows the Alertmanager standard and uses the upstream Alertmanager packages ([ADR 0029](https://github.com/QuanBlue/k9w/blob/master/docs/decisions/0029-alertmanager.md)):

- the alert model and fingerprints, `alertmanager.yml` (`route`, `receivers`, `inhibit_rules`, `time_intervals`), grouping and timers, silences and inhibition work as in Alertmanager;
- API v2 is served for each cluster, so the tools you know can read and silence;
- the built-in rules (see [Chat Alerts Setup](Chat-Alerts-Setup)) become alerts with labels and go through the same engine as the external ones.

What is **not** there: clustering by gossip (k9w has its own lease and central state), and receiver types other than k9w channels (Telegram, Mattermost-compatible) and `webhook_configs`. k9w does not evaluate PromQL rules itself; Prometheus or vmalert do.

Each cluster has its own engine, run by the replica that holds the alerts lease. The receiver is **off by default**.

## Push: send alerts to k9w

1. A super-admin switches the receiver on (`alerts.receiver.enabled=true`, see [below](#helm-values-and-networkpolicy)).
2. Make an **ingest token** for the cluster ([Tokens](#tokens)).
3. Point the sender at k9w. The path is `/alertmanager/<cluster>` where `<cluster>` is `default` (the cluster k9w runs in) or the id of a remote cluster. The in-cluster address is `http://<fullname>.<namespace>.svc:9094`.

Two routes are served: `POST /alertmanager/<cluster>/api/v2/alerts` (what Prometheus and vmalert send) and `POST /alertmanager/<cluster>/webhook` (the body of an Alertmanager `webhook_config`).

**Prometheus**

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

**kube-prometheus-stack** (the Secret `k9w-alerts-token` has the key `token`):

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

**vmalert**

```text
-notifier.url=http://k9w.k9w.svc:9094/alertmanager/default
-notifier.bearerTokenFile=/etc/vmalert/k9w/token
```

**VMAlert resource** (VictoriaMetrics operator):

```yaml
spec:
  notifiers:
    - url: http://k9w.k9w.svc:9094/alertmanager/default
      bearerTokenSecret: {name: k9w-alerts-token, key: token}
```

> [!NOTE]
> A `cluster` label in an alert is only a label. The path and the token choose the cluster.

Prometheus re-sends firing alerts every minute, which keeps them alive. An alert without `endsAt` lasts 5 minutes; one with an `endsAt` in the past is resolved. Stop sending and the alerts resolve on their own.

## Tokens

| Kind | Lets the holder | Typical use |
|---|---|---|
| `ingest` | send alerts to the receiver | Prometheus, vmalert |
| `read` | read alerts, silences and the status through API v2 (`GET` only) | amtool, Grafana, Karma |
| `silence` | read, and create and expire silences; acts as a cluster admin | automation, amtool `silence add` |

- Only a **super-admin** makes, rotates or revokes a token, with a step-up. In the console: **Admin > Clusters > Edit > Alerts > Sources** (it also shows copyable snippets for Prometheus, vmalert and amtool, and the receiver status).
- The secret (`k9wa_…`) is **shown once**. k9w keeps only its SHA-256.
- A token belongs to one cluster, at most 10 per cluster. Rotating replaces the secret at once; revoking works on every replica within 10 seconds.
- Creating, rotating and revoking are audited (`alertmanager_token`, never the secret).
- Send it as `Authorization: Bearer <token>`, or as the password of basic authentication (any user name).

```sh
kubectl -n monitoring create secret generic k9w-alerts-token --from-literal=token=k9wa_...
```

## Helm values and NetworkPolicy

```yaml
alerts:
  receiver:
    enabled: true     # listens on its own port and adds the Service port
    port: 9094        # 1024 to 65535, not 8080
    from: []          # empty: namespaces labelled k9w.io/alerts-sender=true
ingress:
  alertsReceiver:
    enabled: false    # also serve the two ingest routes on the web port
```

The NetworkPolicy allows the port from the namespaces labelled `k9w.io/alerts-sender=true`, or from `alerts.receiver.from`:

```sh
kubectl label ns monitoring k9w.io/alerts-sender=true
```

| | Port 9094 (`alerts.receiver.enabled`) | Web port (`ingress.alertsReceiver.enabled`) |
|---|---|---|
| Reached by | senders inside the cluster | senders outside, through the normal Ingress (TLS, host) |
| Base path | none | follows `ingress.path` |
| Serves | only the two ingest routes | the ingest routes **and** API v2 |
| Flags | `--alerts-listen` | `--alerts-ingest-on-main` |

API v2 for tools is always on the web port; only the ingest routes depend on the Ingress setting. Webhook receivers make outbound calls, which go through the network guard and the egress rules like other outbound traffic (see `networkPolicy.alertWebhooks` in the chart values).

Where each setting lives: [Where Each Setting Lives](Configuration-Sources).

## Pull: remote clusters

When the Prometheus or VictoriaMetrics of a cluster cannot reach k9w, k9w asks it. A super-admin switches **alerts pull** on for the cluster (off by default). Every 30 seconds the leader reads `GET <metrics source>/api/v1/alerts` and feeds the same engine.

- It uses the cluster's **metrics source** (URL, authentication, TLS, label filter). For a remote cluster with an in-cluster `*.svc` URL the request goes through the API server's service proxy.
- Only `firing` alerts are taken; `pending` ones are ignored. The label filter drops alerts that do not match.
- An alert missing from two reads in a row is resolved. If the reads fail, alerts resolve on their own after 90 seconds, so watch `lastError` in the status.
- **Prometheus:** `/api/v1/alerts` always works.
- **VictoriaMetrics:** vmselect and single-node answer it only with `-vmalert.proxyURL=<vmalert address>`; otherwise point vmalert at the receiver, or set the metrics source to vmalert itself (`http://vmalert:8880`).

## Routing, receivers and inhibition

In **Admin > Clusters > Edit > Alerts > Routing** the cluster's Alertmanager configuration is edited as a form or as YAML, with **Import** (an existing `alertmanager.yml`) and **Export**. It is validated as Alertmanager validates it. A "test labels" probe shows which routes an alert would take and whether it would be silenced or inhibited.

- **Route tree:** `group_by`, `group_wait`, `group_interval`, `repeat_interval`, `continue`, matchers and time intervals, as in Alertmanager.
- **Receivers:** each one is bound to **k9w channels** (Telegram, Mattermost-compatible, chosen by ID outside the YAML, so no secret is in it) and/or **`webhook_configs`** URLs. A receiver may have its own message template (Alertmanager template data); empty uses the default message.
- **Defaults** reproduce the old behaviour: one receiver with every channel, grouped by `alertname`, `repeat_interval` from the repeat hours of the cluster. The hourly limit stays a k9w limit.
- **Inhibit rules:** by default a kube-prometheus alert suppresses the built-in alert for the same object (for example `KubePodCrashLooping` over `K9wCrashLoop`, equal on `namespace`, `pod`), so you are not told twice. They are ordinary rules; change them if you like.
- **Time intervals** work as in Alertmanager (`mute_time_intervals`, `active_time_intervals`).
- Values set by Helm lock their fields in the console.

> [!NOTE]
> Receiver types other than k9w channels and webhooks (email, Slack and so on) are not available.

## Silences

| Who | May silence |
|---|---|
| Editor | an alert pinned by **one equality matcher on `namespace`** of a namespace they may edit |
| Cluster admin and up | any silence, including without a `namespace` matcher or with a regex on it (protected namespaces stay refused) |
| `silence` token | any silence (acts as a cluster admin) |

- In the chat mute buttons and in the `:alerts` view, **s** creates a silence with the alert's labels.
- Earlier object mutes become silences.
- Expired silences are kept 120 hours. `createdBy` is always the account name or `token:<name>`. Every change is audited (`alert_silence`).
- Others see only silences that pin a namespace they may read.

## History

**Admin > Clusters > Edit > Alerts > History** shows what happened to each alert in the last **7 days** (at most 2000 records per cluster): fired, resolved, silenced, inhibited, sent (to which receiver) and failed. Filter by alert name and event.

## Built-in rules

The 20 built-in rules keep their switches, thresholds and namespace filters and now produce alerts with labels: `alertname="K9w<Rule>"` (for example `K9wCrashLoop`, `K9wOOMKilled`, `K9wNodeNotReady`), a `severity`, `namespace`, the object (`pod`, `deployment`, `node`, …) and `k9w_source="builtin"`. Routing, silences and inhibition treat them like external alerts. The rule list is in [Chat Alerts Setup](Chat-Alerts-Setup#alert-rules).

## The alerts view (`:alerts`)

`:alerts` (or `:alert`) lists the alerts of the cluster you are on, from API v2, within the namespaces you may read. Columns: state, severity, alert, object, summary, age, source (`builtin` or `external`).

| Key | Action |
|---|---|
| <kbd>d</kbd> | Details: labels, annotations, receivers, what silences or inhibits it |
| <kbd>s</kbd> | Silence (a new silence with the alert's labels) |
| <kbd>a</kbd> | Ask the assistant about the alert |
| <kbd>o</kbd> | Open the object of the alert |
| <kbd>m</kbd> | Alerts or alert groups |
| <kbd>v</kbd> | Filter by severity (cycle) |
| <kbd>t</kbd> | Filter by state: active, silenced, inhibited (cycle) |
| <kbd>r</kbd> | Read again |

## amtool, Grafana and Karma

API v2 is served on the **web port** at `https://<k9w>/alertmanager/<cluster>/api/v2/`. Use a `read` or `silence` token, or sign in. With a sub path (`ingress.path=/k9w`) the URL is `https://k9w.example.com/k9w/alertmanager/default`.

**amtool** (the URL has no `/api/v2`):

```yaml
# amtool-http.yml
authorization:
  type: Bearer
  credentials_file: /home/me/.config/k9w-alerts-token
```

```sh
amtool --alertmanager.url=https://k9w.example.com/alertmanager/default \
  --http.config.file=amtool-http.yml alert query
amtool --alertmanager.url=https://k9w.example.com/alertmanager/default \
  --http.config.file=amtool-http.yml silence add alertname=KubePodCrashLooping namespace=team-a -c "maintenance" -d 2h
```

**Grafana:** Connections > Data sources > Alertmanager, URL `https://k9w.example.com/alertmanager/default`, custom header `Authorization: Bearer <token>`. Turn *Receive Grafana Alerts* off; k9w does not take alerts from Grafana.

**Karma:**

```yaml
alertmanager:
  servers:
    - name: k9w-default
      uri: https://k9w.example.com/alertmanager/default
      proxy: true
      headers:
        Authorization: Bearer <token>
```

A limit of 300 requests a minute per token or user applies.

## Limits

| Limit | Value |
|---|---|
| Body | 1 MiB |
| Alerts per request | 1000 |
| Labels / annotations per alert | 40 each; values cut to 1 KiB / 4 KiB |
| Rate per ingest token | 20 requests a second, burst 40 |
| Active external alerts per cluster | 2000 (a new one beyond that is dropped and counted; known ones still update) |
| Tokens per cluster | 10 |
| API v2 | 300 requests a minute per token or user |
| History | 7 days, 2000 records per cluster |

Every drop is counted by reason and shown in the Sources section.

## Troubleshooting

| Symptom | Likely cause and fix |
|---|---|
| `401` | No token, a wrong or revoked token, or a token of another cluster (all answer the same on purpose). Check `path_prefix` and the token file. |
| `403` | The token has the wrong kind: `ingest` cannot read, `read` and `silence` cannot send. |
| `413` | Body over 1 MiB. Lower the batch size of the sender. |
| `429` | Over 20 requests a second per token. Honour `Retry-After`; check for several senders sharing one token. |
| Nothing arrives | Receiver off; NetworkPolicy blocks the port (label the sender's namespace `k9w.io/alerts-sender=true`); wrong `<cluster>` in the path; look at the receiver status for dropped counts by reason. |
| `404` on the web port | `ingress.alertsReceiver.enabled` is off, so the ingest routes are only on port 9094. |
| Works on 9094, not through the Ingress | The base path: the web port follows `ingress.path`; port 9094 has none. |
| Pull shows `lastError` | Metrics source unreachable, or vmselect without `-vmalert.proxyURL`. |
| Same problem alerted twice | Check the inhibit rules; the defaults cover kube-prometheus names only. |
| A webhook receiver never fires | Egress is blocked by the NetworkPolicy or the network guard (private addresses). |

More in [Troubleshooting and FAQ](Troubleshooting-and-FAQ). Reference: [docs/deploy.md](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#alerts-from-prometheus-and-vmalert), [docs/api.md](https://github.com/QuanBlue/k9w/blob/master/docs/api.md#alertmanager-api-v2), [docs/security.md](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#alerts-receiver).
