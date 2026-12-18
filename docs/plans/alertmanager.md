# Plan: k9w as an Alertmanager

Decision record: [ADR 0029](../decisions/0029-alertmanager.md). One release for all phases.

## Today

`internal/alerts` checks 20 built-in rules per cluster (`check*.go`), keeps open findings in the
cluster's `runtime` state (`state.go`, at most 500), groups them by kind and sends them to
Telegram and Mattermost-compatible channels (`engine.go`, `channels.go`, `messenger.go`), with
`RepeatHours`, `MaxPerHour`, object mutes (`mutes.go`), a delivery log of 50 and "Ask AI".
The leader replica runs the engine; other replicas pass security events through `Inbox`.
State is a Kubernetes Secret of at most 1 MiB (`store/capacity.go`).

## Target

```
Prometheus / vmalert --push :9094--> ingest ---------------\
Prometheus /api/v1/alerts <--pull-- poller (remote) -------+--> provider/mem (per cluster, leader)
built-in rules (Kubernetes) -> alerts with labels ---------/            |
                                                    inhibit + silence + time intervals
                                                                        |
                                                 dispatch (route tree, groups, timers)
                                                                        |
                         notify pipeline: k9w limit stage -> nflog -> receivers
                              receivers: k9w channels (Telegram, Mattermost-compatible), webhook
```

Package: `internal/alerts/am` (engine glue around upstream), `internal/alerts/amapi` (API v2 and
ingest handlers). Existing channel code stays and implements `notify.Notifier`.

## State (new keys, each capped)

| Key (per cluster) | Content | Cap |
|---|---|---|
| `amconfig` | Alertmanager YAML (route, receivers, inhibit_rules, time_intervals) + k9w receiver bindings (channel IDs, template) | 64 KiB |
| `extalerts` | External alerts (labels, annotations, startsAt, endsAt, generatorURL, source) | 2000 alerts |
| `silences` | `silence` snapshot | 1000 silences, 120 h retention after expiry |
| `nflog` | `nflog` snapshot | entries expire after the longest `repeat_interval` |
| `amhistory` | Lifecycle records | 7 days, 2000 records |
| `amtokens` | Hashes of ingest/read/silence tokens | 10 per cluster |

P1 checks how `store.Backend` keys map to Secrets and puts these in their own Secret
(`k9w-alertmanager`) if they would otherwise share the 1 MiB of the alerts Secret.

## Phases

### P0 — decisions and spike (done)
ADR 0029; upstream v0.35.1 builds with Go 1.27; `silence` and `nflog` take a `SnapshotReader`
and write `Snapshot(io.Writer)`, so their state can live in k9w's store.

### P1 — model and engine on upstream, no visible change
- Add the upstream modules. Build `am.Engine` per cluster on the leader: `provider/mem`,
  `inhibit`, `silence`, `nflog`, `dispatch`, notify pipeline.
- Built-in findings become alerts: `alertname="K9w<Rule>"`, `severity` (new per-rule setting,
  defaults per rule), `namespace`, object label (`pod`, `deployment`, `node`, `persistentvolumeclaim`,
  ...), `k9w_source="builtin"`, `k9w_kind`. `endsAt` = now + 3 × check interval; security events
  fire once with a short `endsAt`.
- Default config generated from today's settings: receiver `default` = every enabled channel,
  `group_by: [alertname]`, `repeat_interval` = `RepeatHours`, `group_wait: 30s`,
  `group_interval: 5m`. A k9w stage enforces `MaxPerHour`.
- k9w channels implement `notify.Notifier`; default templates reproduce today's Telegram HTML and
  Mattermost Markdown, buttons and "Ask AI" included. Delivery log fed from the pipeline.
- Migrate object mutes to silences; migrate `runtime.Open` sent state so nothing is re-sent.
- Snapshots of silences and nflog saved on change and every minute; a new leader loads them.
- Tests: golden messages identical to today; migration tests; leader hand-over keeps silences and
  does not re-send; all existing `internal/alerts` tests still pass.

### P2 — ingest
- Listener on `--alerts-listen` (default `:9094`, off unless enabled), routes
  `POST /alertmanager/{cluster}/api/v2/alerts` (`models.PostableAlerts`) and
  `POST /alertmanager/{cluster}/webhook` (Alertmanager webhook body). No session or CSRF
  middleware on this listener; token middleware only.
- Ingest tokens: create, list (prefix, created by, last used), rotate, revoke; super-admin with
  step-up; constant-time check of the hash; audited.
- Validation and limits from ADR 0029 item 4; drops counted and shown, never a crash. Missing
  `endsAt` = now + `resolve_timeout` (5m). Writes batched every 5 s and only on change.
- Helm: `alerts.receiver.enabled`, `port`, `ingress.alertsReceiver`, NetworkPolicy ingress from
  `alerts.receiver.from` (default: namespaces labelled `k9w.io/alerts-sender=true`), Service port.
- Docs: Prometheus `alerting.alertmanagers`, kube-prometheus-stack `additionalAlertManagerConfigs`,
  vmalert `-notifier.url`, VMAlert `notifiers`.
- Tests: unit (limits, token, endsAt), e2e in kind with real Prometheus and vmalert firing
  `vector(1)` and resolving it.

### P3 — silences, inhibition, routing as configured
- Config store and `config.Load` validation of the allowed sections; refuse `global` keys other
  than `resolve_timeout`, receiver types other than `webhook_configs`, and `templates` files.
- Default `inhibit_rules`: `K9wClusterUnreachable` over everything of the cluster;
  `K9wNodeNotReady` over pod alerts on that `node`; `severity=critical` over `warning` with equal
  `alertname`, `namespace`; kube-prometheus over built-in (`KubePodCrashLooping`/`K9wCrashLoop`,
  `KubePodNotReady`/`K9wPodPending`, `KubeDeploymentReplicasMismatch`/`K9wWorkloadUnavailable`,
  `KubeJobFailed`/`K9wJobFailed`, `KubeNodeNotReady`/`K9wNodeNotReady`,
  `KubePersistentVolumeFillingUp`/`K9wPVCUsage`, `KubeHpaMaxedOut`/`K9wHPAMaxed`,
  `KubeContainerWaiting`/`K9wImagePull`), equal on the object labels.
- Webhook receiver through `notify/webhook`, HTTP client dialing through `netguard`;
  NetworkPolicy egress `networkPolicy.alertWebhooks`.
- Per-receiver templates: Alertmanager template data and functions, execution timeout, output cap.
- Rule "alert source silent": a source that sent before and is quiet for N minutes, or a missing
  `Watchdog`, fires `K9wAlertSourceSilent`.
- Tests: the upstream test cases run against k9w's config path; chat mute → silence.

### P4 — API v2
- `GET /alertmanager/{cluster}/api/v2/status|receivers|alerts|alerts/groups|silences|silence/{id}`,
  `POST /silences`, `DELETE /silence/{id}` with `api/v2/models` bodies.
- Callers: session (namespace filter, silence rights of ADR 0029 item 7) or read/silence token.
  Same 404 for a cluster that does not exist and one the caller cannot see.
- Tests: amtool (`alert query`, `silence add/expire`, `config routes test` on exported YAML),
  Grafana Alertmanager data source, Karma, in e2e.

### P5 — admin UI (Admin > Clusters > Edit > Alerts)
Tabs: Sources (URLs, tokens, pull switch, received/dropped per minute, last error, copyable
config snippets), Rules (built-in rules with severity), Routing (tree form, YAML, import/export,
"test labels" showing receiver, groups and timers), Inhibit, Silences, Templates. SettingsView with
Save/Discard; option help behind ⓘ; Helm-set fields disabled.

### P6 — `:alerts` view
k9s-style list of alert groups across sources for the current cluster: filter by severity,
source, namespace, state (active, silenced, inhibited); keys to silence (matchers prefilled),
"Ask AI", open the object, show labels and annotations; history tab (7 days). Menus follow the
overlay rule.

### P7 — pull
Per cluster switch; reads `/api/v1/alerts` of the metrics source every 30 s (proxy and label
filter of ADR 0022), firing only, `endsAt` = now + 3 × interval; source shown in Sources.

### P8 — release
Docs (`configuration.md`, `deploy.md`, `api.md`, `features.md`, site), CHANGELOG, load test
(5000 alerts/min, 2 replicas, leader hand-over), pentest (token guessing, oversize bodies,
matcher ReDoS, HTML/Markdown injection into messages, prompt injection through annotations,
forged `cluster` label, store flooding, SSRF through webhook URLs), full gates, one release.

## Work split

Backend P1–P4, P7: Codex. UI P5–P6: Gemini, after the P4 API is fixed. Claude orchestrates and
reviews each phase. P1 lands first; P2 and the UI start after it.

## Risks

- Upstream API changes between Alertmanager releases: pin the version, Renovate PRs run the
  conformance tests.
- Store size: each key capped; usage shown in Admin > State like other Secrets.
- Message parity: golden tests in P1 before any behaviour changes.
