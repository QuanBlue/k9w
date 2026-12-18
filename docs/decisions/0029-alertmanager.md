# 0029. k9w as an Alertmanager for Prometheus and VictoriaMetrics

Status: accepted (2026-12-18). Plan: [docs/plans/alertmanager.md](../plans/alertmanager.md).

## Context

k9w already sends alerts: 20 built-in rules read Kubernetes per cluster, findings are grouped by
kind and sent to Telegram and Mattermost-compatible channels with a repeat interval, an hourly
limit, object mutes and an "Ask AI" button. It cannot take alerts from Prometheus or vmalert, and
it has no labels, routing tree, silences by matcher or inhibition. Teams that run
kube-prometheus-stack or VictoriaMetrics want one place that receives their rule alerts, adds
k9w's own checks, and handles both the way Alertmanager does, so the tools they know (amtool,
Grafana's Alertmanager data source, Karma) keep working.

## Decision

1. **Follow the Alertmanager standard.** Alert model, fingerprints, `alertmanager.yml` shape
   (`route`, `receivers`, `inhibit_rules`, `time_intervals`), dispatch timing (`group_by`,
   `group_wait`, `group_interval`, `repeat_interval`, `continue`), silence and inhibition semantics,
   and API v2 are those of Alertmanager. Not taken: clustering by gossip (k9w has its lease and
   central state) and receiver types other than k9w channels and `webhook_configs`.
2. **Use the upstream packages, not a rewrite.** `github.com/prometheus/alertmanager`
   (`config`, `dispatch`, `inhibit`, `silence`, `nflog`, `notify`, `notify/webhook`, `template`,
   `provider/mem`, `pkg/labels`, `timeinterval`, `api/v2/models`) and `prometheus/common/model`.
   The spike (v0.35.1) adds about 230 modules to `go.sum`, among them the AWS SDK through
   `prometheus/common/config`, but little binary size. k9w provides what the packages leave to the
   caller: storage of snapshots in its state, the lease, its own notifiers and authorization.
3. **One engine per cluster, on the leader replica.** A `provider/mem` alert store, inhibitor,
   silences, notification log and dispatcher run per cluster where the alerts lease is held.
   Built-in findings become alerts with labels (`alertname="K9w<Rule>"`, `severity`, `namespace`,
   object labels, `k9w_source="builtin"`) put into the same store, so routing, silences and
   inhibition treat both sources alike. Built-in rules keep their switch, threshold and namespace
   filters, and gain a severity.
4. **Ingest.** `POST /alertmanager/{cluster}/api/v2/alerts` (and an Alertmanager `webhook_config`
   body at `/alertmanager/{cluster}/webhook`) is served on its own port, 9094, not on the ingress
   unless `ingress.alertsReceiver` is set. A per-cluster **ingest token** (bearer or basic auth,
   hashed, shown once, rotatable, super-admin with step-up) binds the request to its cluster.
   Limits: 1 MiB per body, 1000 alerts per request, 40 labels, clipped values, a rate limit per
   token and 2000 active external alerts per cluster. Any replica accepts; writes to the state are
   batched and made only on change. Prometheus' `endsAt` resend semantics resolve alerts.
5. **Pull for remote clusters.** Where Prometheus cannot reach k9w, k9w reads
   `/api/v1/alerts` of the cluster's metrics source (Prometheus, or vmalert through vmselect),
   with the service proxy and label filter of 0022. Firing alerts only.
6. **API v2 for tools.** Status, receivers, alerts, alert groups and silences under
   `/alertmanager/{cluster}/api/v2/` on the main port. Callers are a signed-in user, who sees only
   alerts of namespaces they may read (cluster-scoped alerts: cluster admin and up), or a
   **read** or **silence** token.
7. **Silences.** Editors may silence when a matcher pins `namespace` to namespaces they may
   edit. Silences without such a matcher, or with a regex on `namespace`, need cluster admin.
   A silence token is created by a super-admin and acts as cluster admin. Object mutes migrate to
   silences, and the mute buttons in chat create silences. Expired silences are kept 120 hours.
8. **Configuration.** Per cluster, the Alertmanager sections above, edited as a form or as YAML,
   imported from an existing `alertmanager.yml` and exported, validated by `config.Load`.
   Receivers reference k9w channels by ID outside the YAML, so no secret is in it. Each receiver
   may carry its own message template (Alertmanager template data) or use the default one.
   The defaults reproduce today's behaviour: one receiver with every channel, grouped by
   `alertname`, `repeat_interval` from `RepeatHours`. `MaxPerHour` stays as a k9w limit in the
   notification pipeline. Values set by Helm lock their fields.
9. **Duplicates.** Default `inhibit_rules` let a kube-prometheus alert suppress the built-in alert
   for the same object (for example `KubePodCrashLooping` over `K9wCrashLoop` on `namespace`,
   `pod`). They are ordinary rules the admin may change.
10. **History.** Every alert's lifecycle (fired, resolved, silenced, inhibited, sent to which
    receiver) is kept 7 days, at most 2000 records per cluster, apart from the engine state.
11. **Not now.** PromQL rules run by k9w itself, and email, Slack or other receiver types.

## Consequences

Prometheus and vmalert point at k9w as they would at Alertmanager. amtool, Grafana and Karma read
and silence through API v2. k9w carries more dependencies and must follow Alertmanager releases
(Renovate). The binary grows from about 42 MB to about 68 MB (15 to 22 MB compressed), so the
image budget of ADR 0007 and 0008 rises from 25 MiB to 32 MiB (`IMAGE_MAX_SIZE`); the resident
memory budget is measured again in the load test. The state grows by the snapshots, the external alerts and the history, each with its
own cap so a flood cannot fill the store used by logins and settings. Webhook receivers make
outbound calls, which go through `netguard` and the NetworkPolicy egress like other outbound
traffic.
