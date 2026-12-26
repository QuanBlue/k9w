# Traffic Map

> See which workloads call which, with rates, failures and latency, from metrics your Prometheus or VictoriaMetrics already holds.

**On this page:** [What it shows](#what-it-shows) · [Turn it on](#turn-it-on) · [Sources](#sources) · [Use the map](#use-the-map) · [Keys](#keys) · [Who sees what](#who-sees-what) · [Troubleshooting](#troubleshooting)

<p align="center">
<img src="images/traffic-map.webp" alt="Traffic map with one panel per namespace (sample data)" width="800"><br>
<em>The graph, one panel per namespace (sample data).</em>
</p>

## What it shows

`:traffic` (or `:tm`) lists the calls between your workloads in all namespaces, `:traffic <namespace>` in one. Each arrow has the figures its source measures: requests per second, the share of failed calls, latency (p50, p95) or bytes per second. A figure that was not measured is `-`, never `0`.

k9w reads metrics only. It captures no traffic and never queries your tracing backend.

> [!IMPORTANT]
> No arrow means **not seen**, not **not used**. A caller without traces or OBI, or one whose spans were sampled away, does not appear.

## Turn it on

The map is off by default.

1. Give the cluster a metrics source: **Admin > Clusters > Edit > Metrics source**.
2. Make sure that source holds one of the [metrics below](#sources).
3. As a super-admin, turn on **Admin > Clusters > Edit > General > Traffic map**. No restart is needed.

With Helm, for every cluster:

| Value | Default | Meaning |
|---|---|---|
| `trafficMap.enabled` | `false` | Turns the map on for every cluster (flag `--traffic-map`, env `K9W_TRAFFIC_MAP`). `true` locks the switch in the console |
| `trafficMap.source` | `auto` | `auto`, `otel` or `obi` (flag `--traffic-map-source`, env `K9W_TRAFFIC_MAP_SOURCE`). A value other than `auto` locks the field |
| `trafficMap.obi.enabled` | `false` | Installs OBI, one pod per node, in the cluster k9w runs in |
| `trafficMap.obi.serviceMonitor.enabled` | `false` | Creates a ServiceMonitor, so a Prometheus Operator scrapes OBI without a change to Prometheus. Set `trafficMap.obi.serviceMonitor.labels` to what your Prometheus selects, for example `release: kube-prometheus-stack` |

## Sources

| | OpenTelemetry Collector (`otel`) | OBI, eBPF (`obi`) |
|---|---|---|
| For | Applications that send traces | Applications without tracing |
| Shows | Requests per second, failures, latency | Bytes per second |
| Needs | The `service_graph` connector in a separate Collector per cluster | One pod per node with `CAP_BPF`, `CAP_NET_RAW` and `CAP_PERFMON`; Linux 5.8 or later |
| Metric | `traces_service_graph_*` | `obi_network_flow_bytes_total` |

With `auto` and both sources, OpenTelemetry figures win and OBI only adds the arrows that are missing. The two are never added up.

- Collector configuration, including the names used by version 0.128.0: [docs/deploy.md](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#traffic-map).
- Before you install OBI, read its [security notes](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#traffic-map): its metrics port (`8999`) is open on every node without authentication, so limit it to Prometheus in your node firewall.

## Use the map

- **Graph:** callers left, callees right, one panel per namespace. Drag panels and cards; a panel opens to any side as you drag a card, and this browser remembers the layout. Above 150 nodes or 400 edges only the table is offered.
- **Table** (<kbd>v</kbd>, remembered): failing calls first, then the busiest. <kbd>Enter</kbd> opens the detail of an arrow with a trend.
- **Direction:** the dashes of a selected card's arrows move from the caller to the callee. A line without an arrowhead stays still: network metrics saw bytes between the two, not which side called.
- **Details:** click a card for its failed calls, callers and callees, and questions for the [assistant](AI-Assistant) when it is on. **Describe**, **Pods** and **Logs** open in the same panel, beside the map; drag its edge for more room, or use **Full page**.
- **Around one object:** <kbd>Shift</kbd>+<kbd>v</kbd> on a Service, Deployment, StatefulSet or DaemonSet in its list.
- **One namespace** (`:traffic <ns>`): only the calls inside it and to hosts outside the cluster. <kbd>o</kbd> or the **other namespaces** button adds its calls with other namespaces.
- **Hide namespaces** with the `✕` of a panel or <kbd>n</kbd>. The hidden ones are named above the map; click one to show it again.
- **Before you delete:** with the map on, Delete and Scale to 0 list the workloads that called the target in the last 24 hours. The check never blocks the dialog.

<p align="center">
<img src="images/traffic-details.webp" alt="Details of a workload beside the graph (sample data)" width="800"><br>
<em>Details of a workload beside the graph (sample data).</em>
</p>

## Keys

| Key | Action |
|---|---|
| <kbd>v</kbd> | Table or graph |
| <kbd>t</kbd> | Time window: 15m, 1h, 24h, 7d |
| <kbd>e</kbd> | Only failing calls, or all |
| <kbd>Enter</kbd> | Details of the arrow (table) or the card (graph) |
| <kbd>f</kbd> / <kbd>h</kbd> | Map around the selected object / 1 or 2 hops |
| <kbd>n</kbd> | Show or hide namespaces |
| <kbd>o</kbd> | One namespace: show or leave out its calls with other namespaces |
| <kbd>b</kbd> | Graph by namespace or by role |
| <kbd>i</kbd> / <kbd>c</kbd> | Save the graph as a PNG / copy it |
| <kbd>u</kbd> | Put moved panels and cards back |
| <kbd>+</kbd> <kbd>-</kbd> <kbd>z</kbd> | Zoom in, zoom out, fit |

Press <kbd>?</kbd> in the view for all of them.

## Who sees what

Everyone sees only the namespaces whose Services and workloads they can list with their own Kubernetes rights. A caller or target elsewhere appears as **Other namespaces**, without a name or a count. Protected namespaces stay hidden.

Other special names: **External** (outside the cluster, no address shown), **Untraced caller** (a call without a parent span) and **Unresolved service** (an address that matches no object you can see).

## Troubleshooting

| Symptom | Fix |
|---|---|
| `:traffic` is not offered | The map is off for this cluster |
| No metrics source | Set one in **Admin > Clusters > Edit > Metrics source** |
| Some OBI pods restart with `kernel version 5.4 not supported` | Those nodes run a kernel older than 5.8, which OBI cannot use. Upgrade their kernel, or label the other nodes (`kubectl label node <node> k9w.io/obi=true`) and set `trafficMap.obi.nodeSelector` to `{k9w.io/obi: "true"}`. Calls between two nodes without OBI are then missing from the map |
| The OBI pod restarts with `unknown func bpf_trace_printk#6` | The pod lacks `CAP_PERFMON`: chart versions up to 0.19.1 did not grant it, and kernels such as 6.8 (Ubuntu 24.04) need it. Upgrade the chart; a newer OBI image or another kernel is not needed |
| No traffic series | The source holds neither metric: check that Prometheus scrapes the graph Collector (`8889`) or OBI (`8999`). With `trafficMap.obi.serviceMonitor`, its `labels` must match the `serviceMonitorSelector` of your Prometheus: `kubectl get prometheus -A -o yaml \| grep -A4 serviceMonitorSelector` |
| Missing Kubernetes labels | Add the `k8s.*` names to `dimensions` of the connector, and run `k8s_attributes` in the first Collector |
| The map is empty | Nothing was seen in this window: try all namespaces, or a longer window (<kbd>t</kbd>) |
| One caller is missing | Its spans do not reach the graph Collector (sampling, a filter, another cluster) |

---

<div align="center">

[← Alertmanager](Alertmanager) · [Features](Features)

</div>
