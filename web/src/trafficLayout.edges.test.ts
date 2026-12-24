// Corners of the traffic layouts and of the panel's figures: empty maps, platform rows, ties,
// ids that are gone.
import { describe, expect, it } from "vitest";
import type { TrafficEdge, TrafficNode } from "./traffic";
import { classifyZones, keptSlots, layoutTrafficGraph, nodeBeside, type Slot } from "./trafficLayout";
import { cardToward, dropCard, dropGroup, layoutByNamespace, NOT_MOVED, nudge } from "./trafficNsLayout";
import { askAboutNode, nodeTraffic } from "./trafficNode";
import { buildTrend } from "./trafficTrend";

const wl = (ns: string, name: string): TrafficNode => ({ id: `Deployment/${ns}/${name}`, kind: "Deployment", namespace: ns, name, traced: true });
const out = (kind: TrafficNode["kind"], name: string): TrafficNode => ({ id: `${kind}/${name}`, kind, name, traced: false });
const call = (from: TrafficNode, to: TrafficNode, o: Partial<TrafficEdge> = {}): TrafficEdge => ({ from: from.id, to: to.id, kind: "request", rps: 3, source: "otel", directed: true, ...o });

describe("layout by role", () => {
  it("lays nothing out for no nodes", () => {
    expect(layoutTrafficGraph([], [])).toMatchObject({ nodes: [], edges: [], zones: [], width: 0, height: 0, perRow: 1 });
  });

  it("leaves a peer outside where it is when only system workloads are shown", () => {
    const dns = wl("kube-system", "coredns");
    const peer = out("External", "up");
    const zones = classifyZones([dns, peer], [call(dns, peer)]);
    expect([zones.get(dns.id), zones.get(peer.id)]).toEqual(["services", "external"]);
  });

  it("wraps the platform row, joins platform cards from their tops and walks them by line", () => {
    const web = wl("shop", "web");
    const sys = Array.from({ length: 7 }, (_, i) => wl("monitoring", `agent-${i}`));
    const l = layoutTrafficGraph([web, ...sys], [call(sys[0]!, sys[1]!), call(sys[0]!, web), call(web, sys[1]!, { rps: undefined }), call(web, sys[2]!), call(web, sys[2]!, { kind: "network" })]);
    const at = (id: string) => l.nodes.find((n) => n.id === id)!;
    expect(new Set(sys.map((s) => at(s.id).y)).size).toBe(2);
    const e = (from: TrafficNode, to: TrafficNode) => l.edges.find((x) => x.edge.from === from.id && x.edge.to === to.id)!;
    // Between platform cards the arrow leaves and arrives at the top; to a service it starts at the top too.
    expect(e(sys[0]!, sys[1]!).points[0]!.y).toBe(at(sys[0]!.id).y - 23);
    expect(e(sys[0]!, web).points[0]!.y).toBe(at(sys[0]!.id).y - 23);
    // An arrow without figures has no label.
    expect(e(web, sys[1]!).label).toBe("");
    const first = l.nodes.find((n) => n.id !== web.id)!;
    expect(at(nodeBeside(l, first.id, 1)!).y).toBe(first.y);
    expect(nodeBeside(l, first.id, -1)).toBeUndefined();
  });

  it("puts a new card below the shortest column once its depth is full", () => {
    const ids = Array.from({ length: 10 }, (_, i) => `s${i}`);
    const zones = new Map(ids.map((id) => [id, "services" as const]));
    const prev = new Map<string, Slot>(ids.slice(0, 9).map((id, i) => [id, { zone: "services", col: i < 8 ? 0 : 1, row: i < 8 ? i : 0, layer: i < 8 ? 0 : 1 }]));
    // Depth not known counts as 0; its column is full, so the other one takes it.
    expect(keptSlots(prev, ids, zones, new Map()).get("s9")).toEqual({ zone: "services", col: 1, row: 1, layer: 1 });
    // Deeper than every column: a new one.
    expect(keptSlots(prev, ids, zones, new Map([["s9", 3]])).get("s9")).toEqual({ zone: "services", col: 2, row: 0, layer: 3 });
  });
});

describe("layout by namespace", () => {
  it("is empty without nodes", () => {
    expect(layoutByNamespace([], [])).toMatchObject({ nodes: [], zones: [], x0: 0, y0: 0, width: 0, height: 0 });
  });

  it("keeps system namespaces in the columns when there is nothing else", () => {
    const l = layoutByNamespace([wl("kube-system", "a"), wl("monitoring", "b")], []);
    expect(l.zones.map((z) => z.platform)).toEqual([false, false]);
  });

  it("wraps a long row of platform panels and orders equal panels by name", () => {
    const app = wl("shop", "web");
    const twins = [wl("bbb", "x"), wl("ccc", "x"), wl("aaa", "x")];
    const sys = Array.from({ length: 7 }, (_, i) => wl(`ns${i}-system`, "agent"));
    const l = layoutByNamespace([app, ...twins, ...sys], []);
    const zone = (ns: string) => l.zones.find((z) => z.ns === ns)!;
    expect(new Set(sys.map((s) => zone(s.namespace!).y)).size).toBe(2);
    expect(zone("aaa").y).toBeLessThan(zone("bbb").y);
  });

  it("puts the dependencies in their own column of a map that is not wide", () => {
    const a = wl("a", "web");
    const dep = out("External", "db");
    const l = layoutByNamespace([a, dep], [call(a, dep)]);
    const [first, second] = ["ns:a", "external"].map((id) => l.zones.find((z) => z.id === id)!);
    expect(second!.x).toBeGreaterThan(first!.x + first!.width);
  });

  it("puts callers and dependencies that appear beside the panels already placed", () => {
    const nodes = [wl("a", "web"), wl("b", "api")];
    const before = layoutByNamespace(nodes, [call(nodes[0]!, nodes[1]!)]);
    const caller: TrafficNode = { id: "UntracedCaller", kind: "UntracedCaller", traced: false };
    const dep = out("External", "mail");
    const after = layoutByNamespace([...nodes, caller, dep], [call(caller, nodes[0]!), call(nodes[1]!, dep)], { previous: before });
    const x = (id: string) => after.zones.find((z) => z.id === id)!.x;
    expect(x("outside")).toBeLessThan(x("ns:a"));
    expect(x("external")).toBeGreaterThan(x("ns:b"));
  });

  it("lets a dragged card lie over its neighbour, and snaps to the nearer of two edges", () => {
    const nodes = [wl("a", "one"), wl("a", "two"), wl("a", "three")];
    const l = layoutByNamespace(nodes, []);
    const over = layoutByNamespace(nodes, [], { moved: { groups: {}, cards: { [nodes[0]!.id]: [0, 0], [nodes[1]!.id]: [0, 0] } }, loose: nodes[1]!.id });
    const y = (id: string) => over.nodes.find((n) => n.id === id)!.y;
    expect(y(nodes[1]!.id)).toBe(y(nodes[0]!.id));
    const two = layoutByNamespace([wl("a", "x"), wl("b", "x"), wl("c", "x")], [], { moved: { groups: { "ns:a": [100, 100], "ns:b": [106, 600] }, cards: {} } });
    const dropped = dropGroup(two, NOT_MOVED, "ns:c", 105, 1200);
    expect(dropped.groups["ns:c"]).toEqual([106, 1200]);
    expect(l.nodes).toHaveLength(3);
  });

  it("ignores a panel or card that is gone", () => {
    const l = layoutByNamespace([wl("a", "web")], []);
    expect(dropGroup(l, NOT_MOVED, "ns:gone", 1, 1)).toBe(NOT_MOVED);
    expect(dropCard(l, NOT_MOVED, "gone", 1, 1)).toBe(NOT_MOVED);
    expect(nudge(l, NOT_MOVED, "gone", 1, 0)).toBe(NOT_MOVED);
    expect(cardToward(l, "gone", 1)).toBeUndefined();
    expect(cardToward(l, null, 1)).toBeUndefined();
  });
});

describe("workload figures", () => {
  it("has a failed share of 0 when nothing was called, and asks about a peer without namespace or pods", () => {
    const peer = out("External", "mail");
    const t = nodeTraffic(peer.id, [call(wl("a", "web"), peer, { rps: 0, failedRatio: 0.5 })]);
    expect(t.in).toEqual({ rps: 0, failed: 0 });
    const text = askAboutNode("why?", peer, t, (id) => id, "15m");
    expect(text).toContain("workload: External External (mail)");
    expect(text).not.toContain("pods ready");
  });

  it("draws a trend of points at one instant, or of no calls at all", () => {
    const t = buildTrend([{ t: 5, rps: 0 }, { t: 5, rps: 0 }])!;
    expect(t.points.map((p) => p.x)).toEqual([0, 0]);
    expect(t.max).toBeGreaterThan(0);
    expect(t.peak).toBe(0);
  });
});
