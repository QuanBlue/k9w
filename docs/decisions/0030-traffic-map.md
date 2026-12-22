# 0030. Traffic map from existing metrics

Status: accepted (2026-12-22). Plan: [docs/plans/traffic-map.md](../plans/traffic-map.md).

## Context

The Kubernetes API knows which pods a Service selects, not which workload calls which. Traces, a
service mesh or an eBPF agent know. k9w already reads a Prometheus-compatible source per cluster (0022).

## Decision

1. **k9w reads metrics and captures nothing.** Sources: `traces_service_graph_*` from the OpenTelemetry
   Collector's service graph connector (`otel`), and `obi_network_flow_bytes_total` from OpenTelemetry
   eBPF Instrumentation (`obi`). The chart can install OBI (`trafficMap.obi.enabled`, off by default).
   k9w never queries Jaeger.
2. **`otel` wins.** `obi` only adds edges that `otel` lacks. Figures of the two are never summed.
3. **Not measured is not zero.** A figure a source does not have is absent. No arrow means "not seen",
   never "not used", and the interface says so.
4. **The rights filter is k9w's.** The source answers for the whole cluster. A namespace is visible only
   if the person can list its Services and workloads with their own identity, and it is not protected for
   them. One visible end: the other becomes "Other namespaces", without a name or a count. None: dropped,
   also from totals and notes. Names that cannot be resolved go only to people who read every namespace.
5. **Off by default**, switched per cluster by a super-admin or by Helm (`trafficMap.enabled`).
6. **Fixed query templates.** No text of the person enters PromQL. Label values are untrusted.

## Consequences

- The Collector needs a separate graph instance per cluster behind trace ID load balancing.
- A caller that is traced but whose span does not reach the graph Collector (another cluster, sampling)
  gives no edge: the connector reports `user` only for a call without a parent span.
- OBI reports a call between two nodes from both agents. k9w takes the maximum over agents, so the
  bytes of workloads spread over several nodes are a lower bound.
