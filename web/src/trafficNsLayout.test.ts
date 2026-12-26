import { describe, expect, it } from "vitest";
import type { TrafficEdge, TrafficNode } from "./traffic";
import { cardAt, cardToward, dragCard, dragGroup, dropCard, dropGroup, isMoved, layoutByNamespace, NOT_MOVED, nudge, type NsLayout } from "./trafficNsLayout";
import { parseTrafficPrefs, trafficPrefsKey, withMoved } from "./trafficPrefs";

const wl = (ns: string, name: string): TrafficNode => ({ id: `Deployment/${ns}/${name}`, kind: "Deployment", namespace: ns, name, traced: true });
const call = (from: TrafficNode, to: TrafficNode): TrafficEdge => ({ from: from.id, to: to.id, kind: "request", rps: 5, source: "otel", directed: true });
const user: TrafficNode = { id: "UntracedCaller", kind: "UntracedCaller", traced: false };
const ext: TrafficNode = { id: "External", kind: "External", traced: false };
const gw = wl("edge", "gw");
const web = wl("shop", "web");
const pay = wl("shop", "pay");
const mail = wl("shop", "mail");
const db = wl("data", "pg");
const dns = wl("kube-system", "coredns");
const NODES = [user, ext, gw, web, pay, mail, db, dns];
const EDGES = [call(user, gw), call(gw, web), call(web, pay), call(web, mail), call(pay, db), call(mail, ext), call(web, dns)];

const zone = (l: NsLayout, id: string) => l.zones.find((z) => z.id === id)!;
const spots = (l: NsLayout) => Object.fromEntries(l.nodes.map((n) => [n.id, [n.x, n.y]]));
function expectTidy(l: NsLayout) {
  for (const a of l.zones) for (const b of l.zones) if (a !== b) expect(a.x + a.width <= b.x || b.x + b.width <= a.x || a.y + a.height <= b.y || b.y + b.height <= a.y, `${a.id} over ${b.id}`).toBe(true);
  for (const n of l.nodes) {
    const z = zone(l, l.groupOf.get(n.id)!);
    expect(n.x - n.width / 2 >= z.x && n.x + n.width / 2 <= z.x + z.width && n.y - n.height / 2 >= z.y && n.y + n.height / 2 <= z.y + z.height, `${n.id} inside`).toBe(true);
    for (const o of l.nodes) if (o !== n) expect(Math.abs(o.x - n.x) >= n.width || Math.abs(o.y - n.y) >= n.height, `${n.id} over ${o.id}`).toBe(true);
  }
}

describe("traffic layout by namespace", () => {
  it("draws one panel per namespace, callers left, platform underneath", () => {
    const l = layoutByNamespace(NODES, EDGES);
    expectTidy(l);
    expect(l.zones.map((z) => z.id).sort()).toEqual(["external", "ns:data", "ns:edge", "ns:kube-system", "ns:shop", "outside"]);
    const xs = ["outside", "ns:edge", "ns:shop", "ns:data", "external"].map((g) => zone(l, g).x);
    expect([...xs].sort((a, b) => a - b)).toEqual(xs);
    // A long chain: what is outside goes under the last panel, not further right.
    expect(zone(l, "external").x).toBe(zone(l, "ns:data").x);
    expect(zone(l, "ns:kube-system").y).toBeGreaterThan(zone(l, "ns:shop").y + zone(l, "ns:shop").height);
    expect(l.edges).toHaveLength(EDGES.length);
  });

  it("keeps everything in place on refresh and makes room for a new workload", () => {
    const first = layoutByNamespace(NODES, EDGES);
    expect(spots(layoutByNamespace(NODES, EDGES, { previous: first }))).toEqual(spots(first));
    const more = layoutByNamespace([...NODES, wl("shop", "new"), wl("late", "one")], EDGES, { previous: first });
    expectTidy(more);
    expect(spots(more)[web.id]).toEqual(spots(first)[web.id]);
  });

  it("moves one panel and leaves the others; dropped on another it goes beside it", () => {
    const l = layoutByNamespace(NODES, EDGES);
    const free = dropGroup(l, NOT_MOVED, "ns:data", 3000, 2000);
    const after = layoutByNamespace(NODES, EDGES, { moved: free });
    expect(zone(after, "ns:data")).toMatchObject({ x: 3000, y: 2000 });
    for (const g of ["ns:shop", "ns:edge", "outside"]) expect(zone(after, g)).toMatchObject({ x: zone(l, g).x, y: zone(l, g).y });
    const onto = dropGroup(l, NOT_MOVED, "ns:data", zone(l, "ns:shop").x + 20, zone(l, "ns:shop").y + 20);
    expectTidy(layoutByNamespace(NODES, EDGES, { moved: onto }));
  });

  it("moves a card inside its panel, which grows, and never out of it", () => {
    const l = layoutByNamespace(NODES, EDGES);
    const m = dropCard(l, NOT_MOVED, pay.id, 900, 300);
    const after = layoutByNamespace(NODES, EDGES, { moved: m });
    expect(cardAt(after, pay.id)).toEqual([900, 300]);
    expect(cardAt(after, web.id)).toEqual(cardAt(l, web.id));
    expect(zone(after, "ns:shop").width).toBeGreaterThan(zone(l, "ns:shop").width);
    expectTidy(after);
    expect(cardAt(layoutByNamespace(NODES, EDGES, { moved: dropCard(l, NOT_MOVED, pay.id, -500, 400) }), pay.id)).toEqual([0, 400]);
    const [x, y] = cardAt(l, web.id);
    expectTidy(layoutByNamespace(NODES, EDGES, { moved: dropCard(l, NOT_MOVED, pay.id, x + 9, y + 9) }));
    // Without the previous layout too, as after a reload.
    expect(spots(layoutByNamespace(NODES, EDGES, { moved: m }))).toEqual(spots(after));
  });

  it("lets what is dragged lie over the others without moving them", () => {
    const l = layoutByNamespace(NODES, EDGES);
    const shop = zone(l, "ns:shop");
    const held = dragGroup(l, "ns:data", shop.x, shop.y);
    expect(zone(held, "ns:data")).toMatchObject({ x: shop.x, y: shop.y });
    expect(zone(held, "ns:shop")).toMatchObject({ x: shop.x, y: shop.y });
  });

  it("opens a panel sideways while a card is dragged, and pushes the neighbours away", () => {
    const l = layoutByNamespace(NODES, EDGES);
    const shop = zone(l, "ns:shop");
    const [x, y] = cardAt(l, pay.id);
    for (const dx of [500, -500]) {
      const d = dragCard(l, pay.id, x + dx, y);
      expect(zone(d, "ns:shop").width).toBeGreaterThan(shop.width);
      const kept = layoutByNamespace(NODES, EDGES, { previous: l, moved: dropCard(l, NOT_MOVED, pay.id, x + dx, y) });
      expect(zone(kept, "ns:shop").width).toBeGreaterThan(shop.width);
      expectTidy(kept);
    }
    // What the drag does not touch is the same object, so it is not drawn again.
    const near = dragCard(l, pay.id, x + 2, y);
    expect(near.nodes.filter((n) => l.nodes.includes(n)).length).toBeGreaterThan(l.nodes.length / 2);
  });

  it("moves by key past what is in the way, and opens the panel upwards", () => {
    const l = layoutByNamespace(NODES, EDGES);
    const top = [pay, mail].sort((a, b) => cardAt(l, a.id)[1] - cardAt(l, b.id)[1]);
    const down = layoutByNamespace(NODES, EDGES, { moved: nudge(l, NOT_MOVED, top[0]!.id, 0, 1) });
    expectTidy(down);
    expect(cardAt(down, top[0]!.id)[1]).toBeGreaterThan(cardAt(down, top[1]!.id)[1]);
    const up = layoutByNamespace(NODES, EDGES, { previous: l, moved: nudge(l, NOT_MOVED, top[0]!.id, 0, -1) });
    expectTidy(up);
    expect(zone(up, "ns:shop").height).toBeGreaterThan(zone(l, "ns:shop").height);
    expectTidy(layoutByNamespace(NODES, EDGES, { moved: nudge(l, NOT_MOVED, "ns:edge", 1, 0) }));
  });

  it("holds 150 workloads in 30 namespaces, quickly enough to drag", () => {
    const many = Array.from({ length: 150 }, (_, i) => wl(`team-${i % 30}`, `svc-${i}`));
    const edges = Array.from({ length: 400 }, (_, i) => call(many[(i * 7) % 150]!, many[(i * 13 + 1) % 150]!));
    const l = layoutByNamespace(many, edges);
    expectTidy(l);
    expect(l.width / l.height).toBeLessThan(6);
    const t = performance.now();
    for (let i = 0; i < 5; i++) layoutByNamespace(many, edges, { previous: l });
    expect((performance.now() - t) / 5).toBeLessThan(500);
  });

  it("steps to a card on the asked side", () => {
    const l = layoutByNamespace(NODES, EDGES);
    expect(cardToward(l, user.id, 1)).toBe(gw.id);
    expect(cardToward(l, user.id, -1)).toBeUndefined();
  });
});

describe("traffic preferences", () => {
  it("drops what is not sane and keeps accounts and clusters apart", () => {
    expect(parseTrafficPrefs('{"others":1}').others).toBe(false);
    expect(parseTrafficPrefs("{")).toEqual({ view: "graph", by: "ns", hidden: [], others: false, moved: {} });
    expect(parseTrafficPrefs('{"view":"table"}').view).toBe("table");
    expect(parseTrafficPrefs('{"view":"pie"}').view).toBe("graph");
    const p = parseTrafficPrefs(JSON.stringify({ by: "role", hidden: ["shop", "Not A Name", 4], moved: { all: { groups: { "ns:a": [1, 2], "ns:b": ["x", 1] }, cards: null }, bad: 3 } }));
    expect(p).toMatchObject({ by: "role", hidden: ["shop"], moved: { all: { groups: { "ns:a": [1, 2] }, cards: {} } } });
    expect(new Set([trafficPrefsKey("a", "x"), trafficPrefsKey("b", "x"), trafficPrefsKey("a", "y")]).size).toBe(3);
  });

  it("keeps the 20 scopes changed last and forgets a reset one", () => {
    let p = parseTrafficPrefs(null);
    for (let i = 0; i < 25; i++) p = withMoved(p, `ns:n${i}`, { groups: { "ns:a": [i, i] }, cards: {} });
    expect(Object.keys(p.moved)).toHaveLength(20);
    expect(p.moved["ns:n24"] && isMoved(p.moved["ns:n24"]!)).toBe(true);
    expect(withMoved(p, "ns:n24", NOT_MOVED).moved["ns:n24"]).toBeUndefined();
  });
});
