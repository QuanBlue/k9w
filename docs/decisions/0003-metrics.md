# 0003 — Resource usage columns and header figures

Status: accepted
Date: 2026-11-28

## Context

The kickoff prompt lists "metrics charts/graphs" as a non-goal. The owner asked for the
usage figures k9s shows: CPU/MEM in the header and CPU, MEM, percentages and GPU columns
in the pod and node tables.

## Decision

1. Show current figures only, as k9s does. Still no charts, no history, no storage.
2. Source: `metrics.k8s.io` (metrics-server) through the impersonated client, so RBAC
   applies. The aggregated `view` role already grants it. No Prometheus.
3. Computed on the server and delivered as extra table columns and a `stats` stream, so
   the frontend stays generic. Polled every 15 s (the metrics-server default resolution)
   only while someone views pods, nodes or the header.
4. Requests, limits, allocatable and capacity come from the objects at list/watch time
   and are reduced to a few integers per row; full objects are not retained.
5. Without metrics-server everything still works and usage cells show `n/a`.

Contract: `docs/api.md`, appendix C.
