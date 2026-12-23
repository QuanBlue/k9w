# Plan: traffic map (which service calls which)

Status: built 2026-12-23 (P0 to P4 and P6), released in v0.19.0. Decision record: [ADR 0030](../decisions/0030-traffic-map.md).
The approval covers the full feature, so the `obi` adapter (P6) ships in the same release.

## 1. Decisions taken (2026-12-22)

| Question | Decision |
|---|---|
| Source | **The existing OpenTelemetry Collector first, OBI later.** The Collector turns traces into Prometheus metrics; k9w reads Prometheus. This replaces the earlier choice of reading Jaeger directly |
| Collector | `contrib` 0.128.0, a Deployment with several pods |
| Coverage | The main services send traces; the secondary ones do not |
| Jaeger | One shared Jaeger. k9w never queries it |
| Services without traces | Shown dimmed, labelled "not traced" |
| Callers in a namespace the person cannot see | "Other namespaces", without a name |
| Default | Off, switched on per cluster |
| First release | Table, graph, and the "still called" warning on delete and scale to 0. OBI follows, the AI tool is not planned yet |

k9w captures no packets: it documents the Collector change and reads the result. Only the optional OBI DaemonSet is installed by the chart.

## 2. What a real installation looks like

Checked read-only on an existing tracing setup before the design:

| Found | Consequence |
|---|---|
| Spans carry the namespace and Deployment | No Collector change needed for that part |
| `server.address` holds the Service's short name | Untraced services are resolved in the caller's namespace |
| One cluster's Collector may forward its spans to another's | **Duplicate and mislabelled edges unless handled**, see below |
| The ingress controller sends server spans only | `ingress → service` is missing from the metrics |
| Databases and caches sit outside the cluster | Shown as "External" with the kind, without the address |
| Many workloads send no traces | Shown as "not traced"; OBI fills the gap (P6) |

## 3. How the data flows

```
 traced apps --OTLP--> Collector, existing pods          Collector "graph", 1 pod
                       k8s_attributes            traceID  service_graph connector
                       |-- existing pipeline --> Jaeger    |
                       +-- load_balancing ---------------> +--> :8889 --> Prometheus --> k9w
```

**Why a second Collector.** `service_graph` pairs the caller's span with the callee's in memory. With
several pods the two halves land on different ones and the pair is lost. The existing pods therefore
send a copy to one small Collector dedicated to the graph. The Jaeger pipeline is not touched, and if
the graph Collector fails, only the map goes stale.

**One graph Collector per cluster.** k9w filters a shared metrics store by a cluster label (ADR 0022). A
single graph Collector would label every edge with its own cluster and mix them up. Each cluster therefore
runs its own, fed only by that cluster's applications; spans forwarded from another cluster are filtered
out on `cluster.name`. A call between clusters ends at an "External" node.

One replica is enough to start. With more, `load_balancing` with `routing_key: traceID` keeps each trace
on one pod; it is used from the start so that scaling is only a replica change.

### Configuration to document (draft, tested in P0)

Existing Collector, added parts:

```yaml
processors:
  k8s_attributes:
    extract:
      metadata: [k8s.namespace.name, k8s.deployment.name, k8s.statefulset.name, k8s.daemonset.name, k8s.pod.name]
exporters:
  load_balancing:
    routing_key: traceID
    protocol: { otlp: { tls: { insecure: true } } }
    resolver: { dns: { hostname: otel-graph-headless.observability.svc.cluster.local, port: "4317" } }   # the port is a string
service:
  pipelines:
    traces/graph:            # a separate pipeline: the one to Jaeger is unchanged
      receivers: [otlp]
      processors: [memory_limiter, k8s_attributes]
      exporters: [load_balancing]
```

Graph Collector:

```yaml
connectors:
  service_graph:
    dimensions: [cluster.name, k8s.namespace.name, k8s.deployment.name, k8s.statefulset.name, k8s.daemonset.name]
    virtual_node_peer_attributes: [peer.service, server.address, net.peer.name, db.name, db.system]
    virtual_node_extra_label: true
    store: { ttl: 10s, max_items: 10000 }
exporters:
  prometheus: { endpoint: "0.0.0.0:8889" }
service:
  pipelines:
    traces:  { receivers: [otlp], processors: [memory_limiter], exporters: [service_graph] }
    metrics: { receivers: [service_graph], exporters: [prometheus] }
```

Points to know:

- `k8s_attributes` runs in the **first** Collector. In the second, every connection comes from the first,
  so the pod can no longer be found by its IP.
- The connector is *alpha* and exists only in the `contrib` and `k8s` distributions. In 0.128.0 it is named
  `servicegraph` and the exporter `loadbalancing`; newer versions use `service_graph` and `load_balancing`,
  as in the drafts here. The guide gives both.
- Virtual nodes (untraced services and callers) are on by default in 0.128.0.
- `server.address` in the peer list is what makes an untraced secondary service appear. It can also
  create many series if applications call many external hosts; the guide says how to drop them.
- If metrics are written by remote write instead of scraped, each replica needs its own label, otherwise
  their series overwrite each other.
- Filters in the existing pipeline that drop spans must not remove one half of a call.
- A NetworkPolicy may have to allow Collector to Collector and Prometheus to port 8889.

### Jaeger's load

This change adds nothing to Jaeger, and removes nothing either. To reduce it, sample **in the Collector,
on the Jaeger pipeline only** (`probabilistic_sampler`, for example 10 %). The map still counts every
span the applications send. Sampling in the applications instead would also lower the map's figures.

## 4. What the map shows

| Shown | Source metric |
|---|---|
| Calls per second | `traces_service_graph_request_total` |
| Failed share | `traces_service_graph_request_failed_total` |
| p50, p95 | `traces_service_graph_request_server`, else `_client` |
| Kind: request, database, messaging | `connection_type` |

Exact metric names, including unit suffixes, are recorded in P0 for the version tested.

| Case | Shown as |
|---|---|
| Both services traced | Full edge |
| Traced service calls an untraced one | Edge to a "not traced" node, resolved from the address |
| Untraced service calls a traced one | The connector reports the caller as `user`: shown as "Untraced caller", which can be another service or someone outside |
| Untraced calls untraced | **Invisible** until OBI is added |

If applications sample their traces, the rates are of sampled calls. The admin can enter the ratio as a
note shown on the map; k9w does not multiply by it.

No arrow means "not seen", **never** "not used". Every view and warning says so.

## 5. From series to edges

Fixed query templates; no user text enters PromQL. Everything passes through `PromEndpoint.Query`, so the
cluster's address policy, secret and label filter (ADR 0022) apply.

```promql
sum by (client, server, connection_type, virtual_node,
        client_k8s_namespace_name, client_k8s_deployment_name,
        server_k8s_namespace_name, server_k8s_deployment_name)
  (rate(traces_service_graph_request_total[15m]))
```

- StatefulSet and DaemonSet labels are added the same way.
- Windows: `15m` (default), `1h`, `24h`, `7d`. The last two run only when chosen or by the delete warning.
- Percentiles are read only for the open node or edge.
- Limits: 6 queries at once, 30 s each, 8 MiB per answer, 2,000 edges. A cut is always reported.
- Cache: 30 s up to `1h`, 5 min above, shared between people *before* the rights filter. The single-flight
  collector of right-sizing moves to `internal/promcache` with a TTL per caller.

### Which Kubernetes object is it?

1. Namespace and workload labels: used as they are, checked against the cluster.
2. A virtual node's address: `name.namespace[.svc...]`, a short name in the caller's namespace, or a
   ClusterIP, looked up among Services, then the workloads they select.
3. A name that looks external: one node "External", address not shown.
4. Otherwise **unresolved**.

A Jaeger or OpenTelemetry service name that merely equals a Deployment's name is not proof: the same name can
exist in two namespaces.

```go
type Edge struct {
    From, To    NodeID   // Kind, Namespace, Name; or External, Untraced, Unresolved
    Kind        string   // request, db, messaging
    RPS         *float64 // nil = not measured by this source; never 0
    FailedRatio *float64
    BytesPerSec *float64 // OBI only
    Source      string   // otel, obi
}
```

## 6. Authorization

The riskiest part: Prometheus answers for the whole cluster, whoever asks.

1. A namespace is *visible* only if the person can list its Services and workloads with their own identity.
2. Both ends visible: full edge.
3. One end visible: the other becomes a single node "Other namespaces", without name or number of peers.
   Figures are summed.
4. No end visible: dropped before the answer is built, and absent from totals and notes.
5. Unresolved names are shown only to people who can read every namespace; others see "Unresolved service".
6. Protected namespaces count as not visible; asking for one is `403 namespace_protected`, with an audit entry.
7. The filtered map is cached per identity only.
8. Labels are untrusted: length-limited, checked, rendered as text only.
9. Shared-identity clusters use the same path, with k9w's per-namespace grants.

No new Kubernetes permission and no new connection or secret: the cluster's metrics source is reused.

The switch is per cluster, changed by `k9w:super-admin` with step-up, stored with the right-sizing switch.
Helm: `trafficMap.enabled`, `trafficMap.source: auto|otel|obi`. Fields set by Helm are locked in the console.

## 7. API

| Route | Answer |
|---|---|
| `GET /api/traffic?namespace=&window=` | Nodes, edges, source, age, notes |
| `GET /api/traffic/focus?kind=&namespace=&name=&hops=1\|2&window=` | Same, around one object |
| `GET /api/traffic/edge?from=&to=&window=` | p50, p95 and a 60-point series |
| `GET /api/traffic/callers?kind=&namespace=&name=` | Short list for the delete and scale dialogs |
| `GET`, `PUT /api/admin/clusters/{id}/traffic` | Switch, source, detection result |

Shapes (`?` = may be absent; an absent figure is "not measured"):

```
Map   { supported, code?: "no_source"|"no_series"|"no_labels"|"no_traffic"|"unreachable", message?, source?: "otel"|"obi"|"otel+obi",
        window, windows: [], asOf?, stale?, truncated?, notes?: [], focus?: id, nodes: [Node], edges: [Edge], quiet: [Node] }
Node  { id, kind: "Deployment"|"StatefulSet"|"DaemonSet"|"Service"|"External"|"OtherNamespaces"|"UntracedCaller"|"Unresolved",
        namespace?, name?, traced }
Edge  { from: id, to: id, kind: "request"|"database"|"messaging"|"network", rps?, failedRatio?, bytesPerSec?, source: "otel"|"obi", directed }
Detail{ from, to, window, supported, p50?, p95?, points: [{ t: unix seconds, rps?, failedRatio?, bytesPerSec? }] }
Callers{ supported, code?, message?, window: "24h", callers: [{ node: Node, rps?, bytesPerSec? }], otherNamespaces, untracedCaller }
Admin { cluster, enabled, enabledSource: "web"|"deployment", deploymentEnabled, writable,
        source: "auto"|"otel"|"obi", sourceSource: "web"|"deployment", deploymentSource, helmSource: bool, detected?: { otel, obi, labels, error? } }
```

A node ID is `Kind/namespace/name` for an object, else the kind alone. `quiet` lists visible workloads without
an edge. `PUT` takes `{ enabled?, source? }`. The feature flag in `/api/me` is `trafficmap`, live per cluster.

Errors: `403 feature_disabled`, `403 namespace_protected`, `400 bad_request`. A source without these
metrics is `200` with `supported: false` and a message.

## 8. User interface

`:traffic [ns|all]` (alias `:tm`), or `Shift-V` on a Service or workload for its own map.

```
+-- Traffic(shop)[5] -- 15m -- otel -----------------------------------------+
| FROM         TO                    KIND      RPS     FAILED                |
| web          checkout              request   41.2    0.2%                  |
| checkout     payment               request   12.0    7.6%                  |
| checkout     postgres              db        38.1    0.0%                  |
| checkout     mailer (not traced)   request   0.3     0.0%                  |
| (other ns)   checkout              request   0.8     0.0%                  |
+----------------------------------------------------------------------------+
```

- **Table first**, `v` for the graph: callers left, the object in the middle, dependencies right.
- Failures use the warn and error colours *and* text. A missing figure is `-`, never `0`.
- "Not traced" workloads are dimmed. Those without any arrow are listed under the graph, not in it.
- Above 150 nodes or 400 edges only the table is offered, with a hint to filter. A refresh does not move nodes.

Keys: `Enter` focus or edge detail, `v` table or graph, `t` window, `e` only failing, `/` filter,
`d` describe, `Esc` back. Final keys are checked against the shared tables in P3.

**Delete and scale to 0**: "Called by `web`, `checkout` in the last 24 h". With nothing seen: "No caller
seen in 24 h. Callers without tracing are not visible, so this does not prove it is unused." It informs
and never blocks.

Graph: k9w's own zone layout (`web/src/trafficLayout.ts`, no library; it replaced `@dagrejs/dagre`), SVG
drawn by k9w, in a lazy chunk. The first bundle stays under its 150 KB budget.

Empty states, each with the next step: feature off; no metrics source; no service graph metrics (link to
the Collector guide); namespace labels missing (`k8s_attributes` or `dimensions` not set); no traffic in
the window; source unreachable (last map kept and marked stale).

## 9. Where it plugs in

| Area | Files |
|---|---|
| Engine | new `internal/traffic`: `model.go`, `detect.go`, `otel.go`, `resolve.go`, `scope.go`; `obi.go` in P6 |
| Query cache | new `internal/promcache`, from `internal/rightsizing/report.go` |
| HTTP | new `internal/server/traffic.go`; admin in `internal/app/metricsapi.go` |
| Settings | `internal/metricsrc`, `internal/config`, Helm values |
| Web | new `traffic.ts`, `trafficLayout.ts`, `views/TrafficView.tsx`; names, command, keys, App, help |
| Admin UI | `clusterEdit/MetricsTab.tsx`, with Save and Discard, help behind the info icon |
| Docs | api, features, keybindings, security, guide, wiki, site; new page "Traffic map with OpenTelemetry" |

## 10. Phases

| Phase | Content | Done when |
|---|---|---|
| **P0 Spike** | On kind: Collector with 3 pods, graph Collector, Prometheus; the owner's Collector version, one cluster forwarding to another; a demo app with a traced chain, an untraced service, a database and a queue. Record the series as fixtures | Each real call gives one edge in the right direction with 3 Collector pods; the draft configuration is corrected; ADR 0030 written |
| **P1 Engine** | `promcache`, `otel` adapter, resolver, detection | Fixture tests pass; right-sizing unchanged |
| **P2 API and rights** | Scope, routes, switch, Helm | The matrix in section 11 passes. **Security review before the UI merges** |
| **P3 Table** | View, admin tab, empty states | Works from the keyboard and at 396 px |
| **P4 Graph and warning** | Focus and namespace graph, delete and scale dialogs | Limits hold; bundle under budget |
| **P5 Release** | Docs, guide, site, full local gate, trial on the owner's staging | One release with everything |
| **P6 OBI** | `obi` adapter, install guide | Decided after the owner has seen how many services are missing |

P0 needs no access to the owner's cluster. The owner can apply the Collector change on staging in
parallel; it is useful in Grafana even without k9w.

### P6: OBI in short

A DaemonSet, network mode only: bytes per second between workloads, for every pod, without changing or
restarting applications and without sending anything to Jaeger. It needs Linux 5.8 or later with BTF
(RHEL family from 4.18), `CAP_BPF` and `CAP_NET_RAW` at least (the documented examples use privileged
mode), read access to pods, services, nodes and replicasets, and a Prometheus scrape. Its cost per node
must be measured on staging: no reliable figure was found. It gives no errors or latency.

**Trial on kind, 2026-12-22** (one node, OBI 1.0.1, installed from the chart option `trafficMap.obi.enabled`, off by
default; sample calls `report -> api`, `web -> api -> cache`):

- Every sample call appeared, with the right workload names and direction, with `CAP_BPF` and `CAP_NET_RAW` only.
  Correction, 2026-12-23: that kernel was 6.18 (WSL). Kernel 6.8 refuses the program without `CAP_PERFMON`, so the chart grants it.
- About 5 s of CPU in 2 h 46 min and 71 MB resident, 43 series. The traffic was very light, so this says nothing about a busy node.
- **Double count:** the same bytes appear once for the Service and once for the workload. The adapter drops the
  rows where either owner type is `Service`.
- **Response rows** run from the callee to the caller. The adapter swaps them, it does not draw a second arrow.
- **`direction="unknown"`** covers UDP, and every connection opened before OBI started: after an OBI restart a
  long-lived connection lost its direction. The adapter shows such a pair as one line without an arrow head, or
  reuses the direction seen earlier for the same pair.
- **Two nodes, tested:** a call between nodes is reported by the agents of both with the same bytes; a call
  inside a node once. The adapter takes the maximum over agents (`instance`), never the sum. For workloads
  spread over several nodes that is a lower bound.

When both exist, `otel` figures win and `obi` only adds edges that `otel` does not have; they are never summed.

### P0 results (kind, Collector contrib 0.128.0, 3 pods and 1 graph pod, 2026-12-22)

| Real call | Real | Counted |
|---|---|---|
| `web -> checkout` | 42 | 40 |
| `checkout -> payment` (StatefulSet, 30 % failing) | 63 | 61, of which 20 failed |
| `checkout -> api` in another namespace | 63 | 61 |
| `checkout -> mailer`, not traced | 63 | 62, virtual node named by `server.address` |
| `cron -> checkout`, caller not traced | 21 | 21, as `user` |

The small gaps are calls in flight when the figures were read. Facts for the adapter:

- Latency metrics are `traces_service_graph_request_{server,client}_seconds` histograms.
- `connection_type` is empty for a request and `virtual_node` for **every** virtual node, databases and queues
  included. `database` appears only when the span has `db.name`; then that name is `server`.
- A virtual end has no namespace or workload label. `virtual_node` says which end: `client` or `server`.
- `request_total` carries `failed`, so both values must be summed.
- Spans forwarded from another cluster are dropped by the filter. Their calls then give **no** edge.
- Each pod used about 3m CPU and 35 to 60 MiB at a few calls per second.

## 11. Tests

- **Adapter**: fixtures from P0; `user` callers, virtual nodes, missing labels, counter resets, NaN, a cut answer.
- **Resolver**: same name in two namespaces, deleted workload, StatefulSet, headless Service, ClusterIP, external host.
- **Rights**: super-admin, cluster-admin, namespace editor and viewer, no grant, protected namespace,
  shared identity; on every route. **No hidden name anywhere in the raw JSON**, unresolved ones included.
- **Cache**: two people with different rights at the same time get different maps.
- **Browser**: extend `hack/e2e/fake-prom.mjs`; a `dev-traffic` spec and cases in `local-authz.spec.mjs`.
- **Scale**: 500 workloads, 2,000 edges: under 2 s cold, under 100 ms warm.

## 12. Risks

| Risk | Answer |
|---|---|
| Spans of one trace split between Collector pods | Graph Collector behind `load_balancing`, proven in P0 with 3 pods |
| A Collector change breaks existing tracing | Separate pipeline, staging first; the guide includes how to undo it |
| The first Collector uses more CPU and memory for the copy | `memory_limiter`, measured in P0 and on staging |
| "No arrow" read as "unused" | Wording everywhere, "not traced" label, OBI in P6 |
| A name leaks from another namespace | Section 6, tested on raw JSON |
| Edges doubled or put in the wrong cluster | One graph Collector per cluster, forwarded spans filtered out, tested in P0 |
| Alpha connector changes names | One small adapter, fixtures that name the version |
| Too many series | Workload labels only, never pod names; guide to drop external hosts |

## 13. Later

Istio, Cilium Hubble and Linkerd adapters; a link from an edge to Jaeger's search page; read-only AI tool;
NetworkPolicy proposals; an alert on a new cross-namespace edge.
