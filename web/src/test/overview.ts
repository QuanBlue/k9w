// A canned GET /api/overview report for the tests of overview.ts and the view.
import type { OverviewReport } from "../overview";

export const NOW = Date.parse("2026-12-04T12:00:00Z");
export const at = (s: number) => new Date(NOW - s * 1000).toISOString();

export const REPORT: OverviewReport = {
  at: at(2),
  limited: false,
  attention: [
    { severity: "crit", kind: "Pod", namespace: "shop", name: "web-1", reason: "CrashLoopBackOff", message: "container app restarts in a loop (9 restarts)", since: at(300) },
    { severity: "warn", kind: "Node", name: "n2", reason: "Cordoned", message: "cordoned", since: at(7200) },
  ],
  namespaces: [
    { name: "shop", pods: 4, failing: 1, workloads: 2, cpu: 1500, mem: 3 * 2 ** 30 },
    { name: "empty", pods: 0, failing: 0, workloads: 0 },
  ],
  cluster: { version: "v1.31.0", nodes: 3, ready: 3, cordoned: 1, cpu: { used: 1000, alloc: 4000 }, mem: { used: 7 * 2 ** 30, alloc: 8 * 2 ** 30 }, health: { severity: "warn", sections: { nodes: "info", pods: "warn", api: "ok", events: "no_access" }, failingPods: 1 } },
  events: [{ reason: "BackOff", count: 2, occurrences: 7, newest: at(60), object: { kind: "Pod", namespace: "shop", name: "web-1" }, message: "Back-off restarting" }],
  changes: [{ kind: "Deployment", namespace: "shop", name: "web", what: "scaled to 3", by: "kubectl", at: at(600) }],
  notes: [],
};
