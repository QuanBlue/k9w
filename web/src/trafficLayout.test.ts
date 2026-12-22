import { describe, expect, it } from "vitest";
import type { TrafficEdge, TrafficNode } from "./traffic";
import { edgePathD, layoutTrafficGraph } from "./trafficLayout";

const NODES: TrafficNode[] = [
  { id: "Deployment/shop/gateway", kind: "Deployment", namespace: "shop", name: "gateway", traced: true },
  { id: "Deployment/shop/web", kind: "Deployment", namespace: "shop", name: "web", traced: true },
  { id: "Deployment/shop/api", kind: "Deployment", namespace: "shop", name: "api", traced: true },
  { id: "StatefulSet/shop/db", kind: "StatefulSet", namespace: "shop", name: "db", traced: false },
];

const EDGES: TrafficEdge[] = [
  { from: "Deployment/shop/gateway", to: "Deployment/shop/web", kind: "request", rps: 40, failedRatio: 0, source: "otel", directed: true },
  { from: "Deployment/shop/web", to: "Deployment/shop/api", kind: "request", rps: 35, failedRatio: 0.01, source: "otel", directed: true },
  { from: "Deployment/shop/api", to: "StatefulSet/shop/db", kind: "database", rps: 25, failedRatio: 0, source: "otel", directed: true },
];

describe("trafficLayout (dagre LR and refresh stability)", () => {
  it("places callers to the left of callees", () => {
    const layout = layoutTrafficGraph(NODES, EDGES);
    const byId = new Map(layout.nodes.map((n) => [n.id, n]));
    expect(byId.get("Deployment/shop/gateway")!.x).toBeLessThan(byId.get("Deployment/shop/web")!.x);
    expect(byId.get("Deployment/shop/web")!.x).toBeLessThan(byId.get("Deployment/shop/api")!.x);
    expect(byId.get("Deployment/shop/api")!.x).toBeLessThan(byId.get("StatefulSet/shop/db")!.x);
    expect(layout.edges).toHaveLength(3);
    expect(edgePathD(layout.edges[0]!.points)).toMatch(/^M /);
  });

  it("keeps exact node coordinates on refresh (same nodes, updated metrics)", () => {
    const first = layoutTrafficGraph(NODES, EDGES);
    const updatedEdges = EDGES.map((e) => ({ ...e, rps: (e.rps ?? 0) * 2 }));
    const second = layoutTrafficGraph(NODES, updatedEdges, { previous: first });

    for (const n of first.nodes) {
      const next = second.nodes.find((x) => x.id === n.id)!;
      expect(next.x).toBe(n.x);
      expect(next.y).toBe(n.y);
    }
  });

  it("keeps existing node coordinates when a refresh adds or removes a node", () => {
    const first = layoutTrafficGraph(NODES, EDGES);
    const extra: TrafficNode = { id: "Deployment/shop/mailer", kind: "Deployment", namespace: "shop", name: "mailer", traced: false };
    const withAdded = layoutTrafficGraph(
      [...NODES, extra],
      [...EDGES, { from: "Deployment/shop/api", to: extra.id, kind: "request", rps: 1.5, source: "otel", directed: true }],
      { previous: first },
    );

    for (const n of first.nodes) {
      const next = withAdded.nodes.find((x) => x.id === n.id)!;
      expect(next.x).toBe(n.x);
      expect(next.y).toBe(n.y);
    }
    expect(withAdded.nodes.some((x) => x.id === extra.id)).toBe(true);

    const withRemoved = layoutTrafficGraph(NODES.slice(0, 3), EDGES.slice(0, 2), { previous: first });
    for (const n of withRemoved.nodes) {
      const orig = first.nodes.find((x) => x.id === n.id)!;
      expect(n.x).toBe(orig.x);
      expect(n.y).toBe(orig.y);
    }
  });
});
