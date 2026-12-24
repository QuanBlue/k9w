import { describe, expect, it } from "vitest";
import type { TrafficEdge, TrafficNode, TrafficNodeKind } from "./traffic";
import { classifyZones, edgePathD, layoutTrafficGraph, nodeBeside, type TrafficLayout } from "./trafficLayout";

const wl = (name: string, ns = "shop", kind: TrafficNodeKind = "Deployment"): TrafficNode => ({ id: `${kind}/${ns}/${name}`, kind, namespace: ns, name, traced: true });
const other = (kind: TrafficNodeKind, name?: string): TrafficNode => ({ id: name ? `${kind}/${name}` : kind, kind, name, traced: false });
const call = (from: TrafficNode, to: TrafficNode, more: Partial<TrafficEdge> = {}): TrafficEdge => ({
  from: from.id,
  to: to.id,
  kind: "request",
  rps: 5,
  source: "otel",
  directed: true,
  ...more,
});

const user = other("UntracedCaller");
const gw = wl("api-gateway");
const web = wl("web");
const api = wl("api");
const db = wl("ledger", "shop", "StatefulSet");
const redis = wl("redis-main");
const pgGw = wl("pg-gateway");
const mail = other("External", "mail");
const dns = wl("coredns", "kube-system");
const NODES = [user, gw, web, api, db, redis, pgGw, mail, dns];
const EDGES = [
  call(user, gw),
  call(gw, web),
  call(web, api),
  call(api, db, { kind: "database" }),
  call(api, redis),
  call(api, pgGw),
  call(pgGw, db),
  call(api, mail),
  call(web, dns, { kind: "network", source: "obi", directed: false, rps: undefined, bytesPerSec: 900 }),
];
const at = (l: TrafficLayout, n: TrafficNode) => l.nodes.find((x) => x.id === n.id)!;
const spots = (l: TrafficLayout) => Object.fromEntries(l.nodes.map((n) => [n.id, [n.x, n.y]]));

describe("traffic zones", () => {
  it("places by what the edges say, then by name", () => {
    const z = classifyZones(NODES, EDGES);
    expect(NODES.map((n) => z.get(n.id))).toEqual(["outside", "entry", "services", "services", "data", "data", "services", "external", "platform"]);
  });

  it("takes a gateway behind the ingress as an entry point, not one behind a service", () => {
    const ingress = wl("ingress-nginx-controller", "ingress-nginx");
    const bff = wl("app-bff");
    const z = classifyZones([ingress, bff, api, pgGw, db], [call(ingress, bff), call(bff, api), call(api, pgGw), call(pgGw, db)]);
    expect([ingress, bff, api, pgGw].map((n) => z.get(n.id))).toEqual(["entry", "entry", "services", "services"]);
  });

  it("puts a shared node on the side it is used from", () => {
    const o = other("OtherNamespaces");
    expect(classifyZones([o, web], [call(o, web)]).get(o.id)).toBe("outside");
    expect(classifyZones([o, web], [call(web, o)]).get(o.id)).toBe("external");
  });

  it("does not push everything to the platform row when only system workloads are shown", () => {
    const m = wl("metrics-server", "kube-system");
    expect([...classifyZones([dns, m], [call(m, dns)]).values()]).toEqual(["services", "services"]);
  });
});

describe("traffic layout", () => {
  it("runs left to right through the zones, the platform underneath, nothing overlaps", () => {
    const l = layoutTrafficGraph(NODES, EDGES);
    expect(l.zones.map((z) => z.id)).toEqual(["outside", "entry", "services", "data", "external", "platform"]);
    const xs = [user, gw, web, api, db, mail].map((n) => at(l, n).x);
    expect([...xs].sort((a, b) => a - b)).toEqual(xs);
    expect(at(l, dns).y).toBeGreaterThan(Math.max(...l.nodes.filter((n) => n.id !== dns.id).map((n) => n.y)));
    for (const a of l.nodes) {
      for (const b of l.nodes) if (a !== b) expect(Math.abs(a.x - b.x) >= a.width || Math.abs(a.y - b.y) >= a.height).toBe(true);
      const inside = l.zones.filter((z) => a.x - a.width / 2 >= z.x && a.x + a.width / 2 <= z.x + z.width && a.y - a.height / 2 >= z.y && a.y + a.height / 2 <= z.y + z.height);
      expect(inside).toHaveLength(1);
    }
    expect(l.edges).toHaveLength(EDGES.length);
    expect(edgePathD(l.edges[0]!.points)).toMatch(/^M [\d.]+ [\d.]+ C /);
  });

  it("survives call cycles and a call to itself", () => {
    const l = layoutTrafficGraph([web, api, pgGw], [call(web, api), call(api, pgGw), call(pgGw, web), call(web, web)]);
    expect(l.nodes).toHaveLength(3);
    expect(l.edges.flatMap((e) => e.points).every((p) => Number.isFinite(p.x) && Number.isFinite(p.y))).toBe(true);
  });

  it("holds 150 nodes without an overlap", () => {
    const many = Array.from({ length: 150 }, (_, i) => wl(`svc-${i}`));
    const l = layoutTrafficGraph(many, many.slice(1).map((n, i) => call(many[Math.floor(i / 3)]!, n)));
    expect(new Set(l.nodes.map((n) => `${n.x},${n.y}`)).size).toBe(150);
  });

  it("keeps every node where it was on refresh, when one comes and when one goes", () => {
    const first = layoutTrafficGraph(NODES, EDGES);
    const again = layoutTrafficGraph(NODES, EDGES.map((e) => ({ ...e, rps: 99 })), { previous: first });
    expect(spots(again)).toEqual(spots(first));
    const extra = wl("mailer");
    const more = layoutTrafficGraph([...NODES, extra], [...EDGES, call(web, extra)], { previous: first });
    expect(spots(more)).toMatchObject(spots(first));
    expect(more.nodes).toHaveLength(NODES.length + 1);
    const fewer = layoutTrafficGraph(NODES.filter((n) => n !== db), EDGES.filter((e) => e.to !== db.id), { previous: more });
    expect(spots(first)).toMatchObject(spots(fewer));
    const back = layoutTrafficGraph(NODES, EDGES, { previous: fewer });
    expect(spots(back)).toEqual(spots(first));
  });

  it("starts over when most nodes are new, and never grows one endless column", () => {
    const many = Array.from({ length: 120 }, (_, i) => wl(`svc-${i}`));
    const calls = many.slice(1).map((n, i) => call(many[Math.floor(i / 3)]!, n));
    const fresh = layoutTrafficGraph(many, calls);
    const two = layoutTrafficGraph(many.slice(0, 2), calls.slice(0, 1));
    expect(spots(layoutTrafficGraph(many, calls, { previous: two }))).toEqual(spots(fresh));
    // Fewer than half are new: those go below or beside, the others stay.
    const first = layoutTrafficGraph(many.slice(0, 70), calls.slice(0, 69));
    const more = layoutTrafficGraph(many, calls, { previous: first });
    expect(spots(more)).toMatchObject(spots(first));
    expect(new Set(more.nodes.map((n) => `${n.x},${n.y}`)).size).toBe(120);
    expect(more.height).toBeLessThan(fresh.height * 1.5);
  });

  it("never runs an arrow behind a card it does not belong to", () => {
    const [a, b, c, d] = ["a", "b", "c", "d"].map((x) => wl(x));
    const out = other("External");
    // a > b > c > d in one row, and the calls that skip columns.
    const l = layoutTrafficGraph([a!, b!, c!, d!, out], [call(a!, b!), call(b!, c!), call(c!, d!), call(a!, c!), call(a!, d!), call(a!, out), call(b!, out), call(d!, a!)]);
    for (const e of l.edges) {
      for (let i = 0; i + 3 < e.points.length; i += 3) {
        const p = e.points.slice(i, i + 4);
        for (let t = 0; t <= 1; t += 0.05) {
          const w = [(1 - t) ** 3, 3 * (1 - t) ** 2 * t, 3 * (1 - t) * t * t, t ** 3];
          const x = w.reduce((s, k, j) => s + k * p[j]!.x, 0);
          const y = w.reduce((s, k, j) => s + k * p[j]!.y, 0);
          const hit = l.nodes.filter((n) => n.id !== e.edge.from && n.id !== e.edge.to && Math.abs(x - n.x) < n.width / 2 && Math.abs(y - n.y) < n.height / 2);
          expect(hit.map((n) => `${e.id} behind ${n.id}`)).toEqual([]);
        }
      }
    }
  });

  it("puts the label of a self call on no card", () => {
    const l = layoutTrafficGraph([web, api, pgGw], [call(web, web), call(api, api), call(pgGw, pgGw)]);
    for (const e of l.edges) for (const n of l.nodes) expect(Math.abs(e.labelX - n.x) >= (e.labelWidth + n.width) / 2 || Math.abs(e.labelY - n.y) >= (18 + n.height) / 2).toBe(true);
  });

  it("steps to the nearest card of the next column", () => {
    const l = layoutTrafficGraph(NODES, EDGES);
    expect(nodeBeside(l, user.id, 1)).toBe(gw.id);
    expect(nodeBeside(l, gw.id, -1)).toBe(user.id);
    expect(nodeBeside(l, user.id, -1)).toBeUndefined();
    expect(nodeBeside(l, null, 1)).toBeUndefined();
  });
});

describe("maps the server describes sparsely", () => {
  it("zones nodes that have no name or namespace", () => {
    const nameless: TrafficNode = { id: "Deployment//x", kind: "Deployment", traced: true };
    const l = layoutTrafficGraph([nameless, web], [call(nameless, web)]);
    expect(l.nodes).toHaveLength(2);
  });

  it("keeps the platform panel's row length only while most nodes are known", () => {
    const before = layoutTrafficGraph([web], []);
    const next = layoutTrafficGraph(NODES, EDGES, { previous: before });
    expect(spots(next)).toEqual(spots(layoutTrafficGraph(NODES, EDGES)));
  });
});
