# Alerts from Prometheus and VictoriaMetrics

> k9w can act as an Alertmanager: Prometheus and vmalert send their alerts to it, k9w adds its own checks, and one routing tree, one set of silences and one history serve both. amtool, Grafana and Karma keep working.

**On this page:** [What it is](#what-it-is) · [Push: send alerts to k9w](#push-send-alerts-to-k9w) · [Tokens](#tokens) · [Helm values and NetworkPolicy](#helm-values-and-networkpolicy) · [Pull: remote clusters](#pull-remote-clusters) · [Routing, receivers and inhibition](#routing-receivers-and-inhibition) · [Silences](#silences) · [History](#history) · [Built-in rules](#built-in-rules) · [The alerts view](#the-alerts-view-alerts) · [amtool, Grafana and Karma](#amtool-grafana-and-karma) · [Limits](#limits) · [Troubleshooting](#troubleshooting)

## What it is

k9w uses the upstream Alertmanager packages for the alert model, configuration, silence store and inhibition ([ADR 0029](https://github.com/QuanBlue/k9w/blob/master/docs/decisions/0029-alertmanager.md)).

- the engine uses Alertmanager grouping and timing and reads routing, receivers, inhibit rules and time intervals from `alertmanager.yml`;
- API v2 is served for each cluster, so the tools you know can read and silence;
- the built-in rules (see [Chat Alerts Setup](Chat-Alerts-Setup)) become alerts with labels and go through the same engine as the external ones.

What is **not** there: clustering by gossip (k9w has its own lease and central state), and receiver types other than k9w channels (Telegram, Mattermost-compatible) and `webhook_configs`. k9w does not evaluate PromQL rules itself; Prometheus or vmalert do.

Each cluster has its own engine. One alerts lease elects the replica that runs all of them. The receiver is **off by default**.

## Push: send alerts to k9w

<p align="center">
<img src="images/alerts-sources.png" alt="Sources showing the receiver, four active alerts and the Prometheus configuration" width="960"><br>
<em>Open Admin → Clusters → Edit → Alerts → Sources. Check Last received after sending a test alert. This demo uses port 19094. The Helm default is 9094.</em>
</p>

1. Enable the receiver in Helm (`alerts.receiver.enabled=true`, see [below](#helm-values-and-networkpolicy)).
2. Make an **ingest token** for the cluster ([Tokens](#tokens)).
3. Point the sender at k9w. The path is `/alertmanager/<cluster>` where `<cluster>` is `default` (the cluster k9w runs in) or the id of a remote cluster. The in-cluster address is `http://<fullname>.<namespace>.svc:9094`.
4. Enable alerts for the cluster and configure [one or more channels](Chat-Alerts-Setup). The default receiver fans out to enabled channels. For selective delivery, bind channels to receivers under **Routing**.
5. Fire a test rule at the sender. Check **Sources → Last received** for ingestion, **History** for the alert and **Delivery log** for each destination. Group wait, silences and inhibition can delay or suppress delivery.

Prometheus-compatible senders must support the Alertmanager v2 alert format. Use the prefix above when the sender appends the API path. For a client that posts JSON directly, use the full endpoint below. A metrics scrape or remote-write request has a different payload.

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

Prometheus periodically re-sends firing alerts, which keeps them alive. An alert without `endsAt` lasts 5 minutes; one with an `endsAt` in the past is resolved. Stop sending and the alerts resolve on their own.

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

API v2 for tools is always on the web port; only the ingest routes depend on the Ingress setting. Webhook URLs go through the network guard when saved and when called. With the chart NetworkPolicy enabled, set `networkPolicy.alertWebhooks.enabled: true` to allow the egress. It defaults to TCP port 443, and strict mode requires `networkPolicy.alertWebhooks.to`.

Where each setting lives: [Where Each Setting Lives](Configuration-Sources).

## Pull: remote clusters

<p align="center">
<img src="images/metrics-source.png" alt="Metrics source with a Prometheus service URL and the Test button" width="960"><br>
<em>Test the metrics source before enabling pull. Saving the address alone leaves pull off.</em>
</p>

When the Prometheus or VictoriaMetrics of a cluster cannot reach k9w, k9w asks it. A super-admin switches **alerts pull** on with `PUT /api/admin/clusters/<id>/alerts/pull` and `{"enabled":true}` (off by default, step-up required). With the alerts lease running, the leader reads `GET <metrics source>/api/v1/alerts` every 30 seconds and feeds the same engine. The shared Alertmanager store makes the pulled alerts visible in API v2 and `:alerts` on every replica. The pull status, including the last success and error, is also shared.

- It uses the cluster's **metrics source** (URL, authentication, TLS, label filter). For a remote cluster with an in-cluster `*.svc` URL the request goes through the API server's service proxy.
- Only `firing` alerts are taken; `pending` ones are ignored. The label filter drops alerts that do not match.
- An alert missing from two reads in a row is resolved. If the reads fail, alerts resolve on their own after 90 seconds, so watch `lastError` in the status.
- **Prometheus:** uses `/api/v1/alerts`.
- **VictoriaMetrics:** vmselect and single-node answer it only with `-vmalert.proxyURL=<vmalert address>`; otherwise point vmalert at the receiver, or set the metrics source to vmalert itself (`http://vmalert:8880`).

## Routing, receivers and inhibition

<p align="center">
<img src="images/alerts-routing.png" alt="Routing form showing the root route, grouping and receiver settings" width="960"><br>
<em>Choose a receiver for the root route. Add a sub-route to send a subset of alerts elsewhere.</em>
</p>

In **Admin > Clusters > Edit > Alerts > Routing** the cluster's Alertmanager configuration is edited as a form or as YAML, with **Import** (an existing `alertmanager.yml`) and **Export**. k9w validates the supported sections with Alertmanager and checks the channel bindings and webhook URLs. **Test labels** uses the saved configuration and current alerts and silences. It shows matching routes, their receivers and timers, whether the time intervals mute each route now, and what would silence or inhibit the alert.

- **Route tree:** `group_by`, `group_wait`, `group_interval`, `repeat_interval`, `continue`, matchers and time intervals, as in Alertmanager.
- **Receivers:** each one is bound to **k9w channels** (Telegram, Mattermost-compatible, chosen by ID in the bindings, with bot tokens kept in the channel settings) and/or **`webhook_configs`** URLs. A receiver may customize the chat title and text using Alertmanager template data and functions. Each template is limited to 8 KiB of input and 2 seconds per execution, with output caps of 4096 bytes for Telegram and 16,000 bytes for Mattermost-compatible channels. A receiver with no custom title or text uses the default message. Templates range over data at most two levels deep and cannot define or call other templates. On error k9w uses the default message and records the template error in the routing status.
- **Defaults:** the generated receiver `default` sends to every enabled channel. It uses `group_by: [alertname]`, `group_wait: 30s`, `group_interval: 5m`, and the cluster’s **Repeat interval** for `repeat_interval` (`RepeatHours`, 4 hours by default). The hourly message limit still applies.
- **Inhibit rules:** the generated configuration includes the rules below. A custom configuration uses the rules it lists. The editor offers the defaults when there are no rules.
- **Time intervals:** define named schedules in top-level `time_intervals` and refer to them on child routes with `mute_time_intervals` or `active_time_intervals`.
- **Helm locks:** `alerts.clusters.<id>.config` locks only the top-level sections it sets (`route`, `receivers`, `inhibit_rules`, `time_intervals`, or `global`). `alerts.clusters.<id>.bindings` locks the receiver bindings, including channels and templates. Other sections stay editable. The API returns `409 helm_managed` if a save supplies a different value for a locked section or bindings.

The generated configuration has three built-in inhibit rules:

- `K9wClusterUnreachable` inhibits other alerts in the unreachable cluster's engine.
- `K9wNodeNotReady` inhibits alerts with a nonempty `pod` label and the same `node`.
- A `critical` alert inhibits a `warning` alert with the same `alertname` and `namespace`.

A rule whose source is an alert named `K9w…` takes only the alerts that k9w itself raised. Labels that start with `k9w_` are dropped from alerts that come from outside.

It also pairs these kube-prometheus alerts with built-in alerts:

| Source | Target | Equal labels |
|---|---|---|
| `KubePodCrashLooping` | `K9wCrashLoop` | `namespace`, `pod` |
| `KubePodNotReady` | `K9wPodPending` | `namespace`, `pod` |
| `KubeDeploymentReplicasMismatch` | `K9wWorkloadUnavailable` | `namespace`, `deployment` |
| `KubeJobFailed` | `K9wJobFailed` | `namespace`, `job_name` |
| `KubeNodeNotReady` | `K9wNodeNotReady` | `node` |
| `KubePersistentVolumeFillingUp` | `K9wPVCUsage` | `namespace`, `persistentvolumeclaim` |
| `KubeHpaMaxedOut` | `K9wHPAMaxed` | `namespace`, `horizontalpodautoscaler` |
| `KubeContainerWaiting` | `K9wImagePull` | `namespace`, `pod` |

## Silences

<p align="center">
<img src="images/alerts-silence-form.png" alt="New silence with the billing namespace and PodRestarting alert selected" width="960"><br>
<em>Select an alert in <code>:alerts</code> and press <kbd>s</kbd>. Review the matchers, duration and comment before choosing Create.</em>
</p>

| Who | May silence |
|---|---|
| Editor | an alert pinned by exactly one `namespace` matcher, an equality for a namespace they may edit. Other label matchers are allowed |
| Cluster admin and up | any silence. A session caller needs write access under the protected-namespace policy when the silence pins a namespace |
| `silence` token | any silence (acts as a cluster admin) |

- In `:alerts`, **s** opens a new silence prefilled with the alert’s labels. Telegram mute buttons and the reply-based mute command in Mattermost-compatible channels create object silences for built-in alerts.
- On upgrade, existing active object mutes migrate to silences.
- Expired silences are kept for up to 120 hours after they end and count toward the limit of 1000 silences per cluster. The API sets `createdBy` to the account name or `token:<name>` and audits silence changes as `alert_silence`.
- Others see only silences that pin a namespace they may read.

<p align="center">
<img src="images/alerts-silences.png" alt="An active silence for PodRestarting in billing with start and end times" width="960"><br>
<em>Use Silences to check which matchers are active and when they expire. Switch to History to review past events.</em>
</p>

## History

**Admin > Clusters > Edit > Alerts > History** shows what happened to each alert in the last **7 days**: fired, resolved, silenced, inhibited, sent and failed, with the receiver and delivery details when applicable. On each write, k9w prunes records older than 7 days and keeps up to 2000 records and 256 KiB compressed per cluster. Filter the loaded records by alert name and event. Use **Older** for the next page, including events at the same time.

## Built-in rules

<p align="center">
<img src="images/alerts-rules.png" alt="Rule switches and severity choices for crash loops, OOM kills and pod failures" width="960"><br>
<em>Use the switch to turn a rule on or off. Select Edit to narrow its scope.</em>
</p>

The 21 built-in rules keep their switches, thresholds and namespace filters and now produce alerts with labels: `alertname="K9w<Rule>"` (for example `K9wCrashLoop`, `K9wOOMKilled`, `K9wNodeNotReady`), a `severity`, a `namespace` for namespaced alerts, the object (`pod`, `deployment`, `node`, …) and `k9w_source="builtin"`. Routing, silences and inhibition treat them like external alerts. Each rule can set `critical`, `warning` or `info`. Node not ready, Cluster unreachable, Suspected attack and k9w backup failed default to `critical`. The other rules default to `warning`. The rule list is in [Chat Alerts Setup](Chat-Alerts-Setup#alert-rules).

## The alerts view (`:alerts`)

<p align="center">
<img src="images/alerts-view.png" alt="Four external alerts with their namespaces, severity, object and summary" width="960"><br>
<em>Example alerts from three namespaces. Choose a row and press Enter to see its labels and receivers.</em>
</p>

`:alerts` (or `:alert`) lists the alerts of the cluster you are on, from API v2, within the namespaces you may read. Alerts without a namespace are visible to cluster admins and super-admins. Columns: state, severity, alert, namespace, object, summary, age, source (`builtin` or `external`).

| Key | Action |
|---|---|
| <kbd>Enter</kbd> / <kbd>d</kbd> | Details: labels, annotations, receivers, what silences or inhibits it |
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
| Pulled alerts per cluster | 2000, including retained resolutions |
| History | 7 days, 2000 records and 256 KiB compressed per cluster |

Ingest drops are counted by reason and shown in the Sources section. The pull status has its own dropped count.

## Troubleshooting

<p align="center">
<img src="images/alerts-details.png" alt="Details for a silenced billing alert showing its receiver, labels and silence ID" width="960"><br>
<em>When a notification is missing, check State and Silenced by before changing the route.</em>
</p>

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
| Same problem alerted twice | Check the default pair for the incoming alert name and whether the labels in its Equal labels column match. |
| A webhook receiver never fires | Check `networkPolicy.alertWebhooks` and the outbound address rules. |

More in [Troubleshooting and FAQ](Troubleshooting-and-FAQ). Reference: [docs/deploy.md](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#alerts-from-prometheus-and-vmalert), [docs/api.md](https://github.com/QuanBlue/k9w/blob/master/docs/api.md#alertmanager-api-v2), [docs/security.md](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#alerts-receiver).
