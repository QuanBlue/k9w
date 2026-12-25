// Zone layout of the traffic map: who calls from outside on the left, then the entry points, the
// services, the data stores and what is outside the cluster; the platform workloads lie underneath.
// Every node keeps its slot on refresh, so nothing jumps while the user reads the map.

import { edgeRowId, formatBytesPerSec, formatFailed, formatRps, hasNumber, isDescribableNode, type TrafficEdge, type TrafficNode } from "./traffic";

export const NODE_WIDTH = 176;
export const NODE_HEIGHT = 46;
export const ROW = NODE_HEIGHT + 20;
/** Between two columns of one zone, and between two zones: the room the arrows bend in. */
export const COL_GAP = 92;
export const ZONE_GAP = 72;
export const ZONE_PAD = 14;
const ZONE_HEAD = 50;
export const MARGIN = 16;
/** A map of three workloads still gets panels, not a strip. */
const MIN_ROWS = 4;
const MAX_LAYERS = 4;

export type ZoneId = "outside" | "entry" | "services" | "data" | "external" | "platform";

const ZONES: readonly { id: ZoneId; title: string; hint: string }[] = [
  { id: "outside", title: "Callers", hint: "not a known workload" },
  { id: "entry", title: "Entry", hint: "ingress, gateways" },
  { id: "services", title: "Services", hint: "callers left, callees right" },
  { id: "data", title: "Data", hint: "databases, caches, queues" },
  { id: "external", title: "Dependencies", hint: "outside this view" },
  { id: "platform", title: "Platform", hint: "system and monitoring namespaces" },
];

export const zoneText = (id: ZoneId): { title: string; hint: string } => {
  const { title, hint } = ZONES.find((z) => z.id === id)!;
  return { title: title.toUpperCase(), hint };
};

export interface LayoutNode {
  id: string;
  node: TrafficNode;
  x: number; // center x
  y: number; // center y
  width: number;
  height: number;
}

export interface LayoutPoint {
  x: number;
  y: number;
}

export interface LayoutEdge {
  id: string;
  edge: TrafficEdge;
  /** The start, then two control points and an end for each cubic curve that follows. */
  points: LayoutPoint[];
  labelX: number;
  labelY: number;
  labelWidth: number;
  label: string;
}

export interface LayoutZone {
  id: string;
  /** Set on the panel of a namespace. */
  ns?: string;
  platform: boolean;
  title: string;
  hint: string;
  count: number;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface Slot {
  zone: ZoneId;
  col: number;
  row: number;
  /** Depth in the call chain the column stands for. */
  layer: number;
}

export interface TrafficLayout {
  nodes: LayoutNode[];
  edges: LayoutEdge[];
  zones: LayoutZone[];
  /** The top left corner of the map. */
  x0: number;
  y0: number;
  width: number;
  height: number;
  slots: Map<string, Slot>;
  /** Cards on one line of the platform panel. */
  perRow: number;
}

/** Short summary shown on a graph edge: requests per second (+ fail %), or bytes/s for OBI. */
export function edgeGraphLabel(e: TrafficEdge): string {
  // Two digits are enough here, and must fit between two columns; the table has the exact figures.
  const parts: string[] = [];
  if (hasNumber(e.rps)) parts.push(`${e.rps >= 10 ? Math.round(e.rps) : formatRps(e.rps)}/s`);
  if (hasNumber(e.failedRatio) && e.failedRatio > 0) parts.push(e.failedRatio >= 0.1 ? `${Math.round(e.failedRatio * 100)}%` : formatFailed(e.failedRatio, false));
  if (parts.length === 0 && hasNumber(e.bytesPerSec)) parts.push(formatBytesPerSec(e.bytesPerSec));
  return parts.join(" · ");
}

// ---- Which zone a node belongs to ----

const PLATFORM_NS = /^(kube-.+|.+-system|local-path-storage|cert-manager|argo-?cd|flux.*|velero|istio-.+|linkerd.*|gatekeeper.*)$|(^|-)(obs|monitoring|observability|logging|tracing)$/;
/** Always an entry point, also when a service calls back through it. */
const ENTRY_NAME = /ingress|traefik|apisix|(^|-)kong($|-)/;
/** An entry point only when no workload but another entry point calls it: a gateway in front of a database is not one. */
const MAYBE_ENTRY_NAME = /gateway|(^|-)(gw|bff|edge|nginx|envoy|haproxy|proxy|lb)($|-)/;
const DATA_NAME =
  /(^|-)(postgres(ql)?|pg|mysql|mariadb|mongo(db)?|redis|valkey|memcached?|cache|kafka|zookeeper|rabbitmq|nats|pulsar|elasticsearch|opensearch|cassandra|scylla|clickhouse|cockroach(db)?|hbase|etcd|minio|vault|influxdb|db|database|queue)($|-|\d)/;

/** The zone of every node, from what the edges say first and from the usual names second. */
export function classifyZones(nodes: readonly TrafficNode[], edges: readonly TrafficEdge[]): Map<string, ZoneId> {
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const calls = new Map<string, number>();
  const called = new Map<string, number>();
  const callers = new Map<string, string[]>();
  const store = new Set<string>();
  for (const e of edges) {
    if (e.kind === "database" || e.kind === "messaging") store.add(e.to);
    if (!e.directed || e.from === e.to) continue;
    calls.set(e.from, (calls.get(e.from) ?? 0) + 1);
    called.set(e.to, (called.get(e.to) ?? 0) + 1);
    if (isDescribableNode(byId.get(e.from))) callers.set(e.to, [...(callers.get(e.to) ?? []), e.from]);
  }
  const out = new Map<string, ZoneId>();
  for (const n of nodes) {
    const name = n.name ?? "";
    let z: ZoneId = "services";
    if (n.kind === "UntracedCaller") z = "outside";
    else if (!isDescribableNode(n)) z = (calls.get(n.id) ?? 0) > (called.get(n.id) ?? 0) ? "outside" : "external";
    else if (ENTRY_NAME.test(name)) z = "entry";
    else if (PLATFORM_NS.test(n.namespace ?? "")) z = "platform";
    else if (store.has(n.id) || (DATA_NAME.test(name) && !calls.has(n.id))) z = "data";
    out.set(n.id, z);
  }
  // A gateway behind a gateway is one too, so this repeats until nothing changes.
  const maybe = nodes.filter((n) => out.get(n.id) === "services" && MAYBE_ENTRY_NAME.test(n.name ?? ""));
  for (let found = true; found; ) {
    found = false;
    for (const n of maybe) {
      if (out.get(n.id) === "entry" || !(callers.get(n.id) ?? []).every((c) => out.get(c) === "entry")) continue;
      out.set(n.id, "entry");
      found = true;
    }
  }
  // Looking at kube-system itself: its workloads are the subject, not the background.
  const zones = new Set([...out].filter(([id]) => isDescribableNode(byId.get(id))).map(([, z]) => z));
  if (zones.size === 1 && zones.has("platform")) for (const [id, z] of out) if (z === "platform") out.set(id, "services");
  return out;
}

/** Depth of each service in the call chain (0 = called by no other service); a cycle is cut where it closes. */
export function serviceLayers(ids: readonly string[], edges: readonly Pick<TrafficEdge, "from" | "to" | "directed">[]): Map<string, number> {
  const next = new Map<string, string[]>(ids.map((id) => [id, []]));
  for (const e of edges) if (e.directed && e.from !== e.to && next.has(e.from) && next.has(e.to)) next.get(e.from)!.push(e.to);
  const state = new Map<string, 1 | 2>();
  const order: string[] = [];
  const kept = new Map<string, string[]>();
  const visit = (id: string) => {
    state.set(id, 1);
    const keep: string[] = [];
    for (const to of next.get(id)!) {
      if (state.get(to) === 1) continue;
      keep.push(to);
      if (!state.has(to)) visit(to);
    }
    kept.set(id, keep);
    state.set(id, 2);
    order.push(id);
  };
  // Start from the services no other service calls, so a cycle is cut at its far end.
  const hasCaller = new Set([...next.values()].flat());
  for (const id of [...ids.filter((i) => !hasCaller.has(i)), ...ids]) if (!state.has(id)) visit(id);
  const depth = new Map<string, number>(ids.map((id) => [id, 0]));
  for (const id of order.reverse()) for (const to of kept.get(id)!) depth.set(to, Math.max(depth.get(to)!, depth.get(id)! + 1));
  for (const [id, d] of depth) depth.set(id, Math.min(d, MAX_LAYERS - 1));
  return depth;
}

export const isPlatformNs = (ns: string): boolean => PLATFORM_NS.test(ns);

// ---- Slots: zone, column, row ----

const maxRowsFor = (count: number) => Math.min(16, Math.max(8, Math.ceil(Math.sqrt(count * 1.5))));

export function freshSlots(ids: readonly string[], zoneOf: Map<string, ZoneId>, layers: Map<string, number>, edges: readonly TrafficEdge[]): Map<string, Slot> {
  const maxRows = maxRowsFor(ids.length);
  const slots = new Map<string, Slot>();
  const cols: { zone: ZoneId; col: number; layer: number; ids: string[] }[] = [];
  for (const z of ZONES) {
    const mine = ids.filter((id) => zoneOf.get(id) === z.id);
    if (z.id === "platform") {
      mine.forEach((id, i) => slots.set(id, { zone: z.id, col: 0, row: i, layer: 0 }));
      continue;
    }
    let col = 0;
    for (let layer = 0; layer < MAX_LAYERS; layer++) {
      const inLayer = mine.filter((id) => (z.id === "services" ? layers.get(id) : 0) === layer);
      const parts = Math.ceil(inLayer.length / maxRows);
      const size = Math.ceil(inLayer.length / (parts || 1));
      for (let i = 0; i < parts; i++) cols.push({ zone: z.id, col: col++, layer, ids: inLayer.slice(i * size, (i + 1) * size) });
    }
  }

  // Order each column by where its neighbours are, a few times, so fewer arrows cross.
  const near = new Map<string, string[]>(ids.map((id) => [id, []]));
  for (const e of edges) {
    near.get(e.from)?.push(e.to);
    near.get(e.to)?.push(e.from);
  }
  const rows = Math.max(MIN_ROWS, ...cols.map((c) => c.ids.length));
  const rowOf = new Map<string, number>();
  const place = (c: { ids: string[] }) => c.ids.forEach((id, i) => rowOf.set(id, (rows - c.ids.length) / 2 + i));
  cols.forEach(place);
  for (let sweep = 0; sweep < 6; sweep++) {
    for (const c of sweep % 2 ? [...cols].reverse() : cols) {
      const own = new Set(c.ids);
      const want = new Map(
        c.ids.map((id) => {
          const at = near.get(id)!.filter((o) => !own.has(o) && rowOf.has(o)).map((o) => rowOf.get(o)!);
          return [id, at.length ? at.reduce((a, b) => a + b, 0) / at.length : rowOf.get(id)!];
        }),
      );
      c.ids.sort((a, b) => want.get(a)! - want.get(b)! || (a < b ? -1 : 1));
      place(c);
    }
  }
  for (const c of cols) for (const id of c.ids) slots.set(id, { zone: c.zone, col: c.col, row: rowOf.get(id)!, layer: c.layer });
  return slots;
}

/**
 * Keeps every known slot (also of a node that is gone, it may come back). A new node goes below a
 * column of its own call depth, else below the shortest one, else into a new column.
 */
export function keptSlots(prev: Map<string, Slot>, ids: readonly string[], zoneOf: Map<string, ZoneId>, layers: Map<string, number>): Map<string, Slot> {
  const slots = new Map(prev);
  const maxRows = maxRowsFor(ids.length);
  for (const id of ids) {
    if (slots.has(id)) continue;
    const zone = zoneOf.get(id)!;
    const layer = zone === "services" ? (layers.get(id) ?? 0) : 0;
    const cols = new Map<number, { layer: number; next: number }>();
    for (const s of slots.values()) {
      if (s.zone === zone) cols.set(s.col, { layer: s.layer, next: Math.max(cols.get(s.col)?.next ?? 0, s.row + 1) });
    }
    const free = [...cols].filter(([, c]) => zone === "platform" || c.next < maxRows).sort((a, b) => a[1].next - b[1].next);
    const deeper = [...cols.values()].every((c) => c.layer < layer);
    const at = free.find(([, c]) => c.layer === layer) ?? (deeper ? undefined : free[0]);
    slots.set(id, at ? { zone, col: at[0], row: at[1].next, layer: at[1].layer } : { zone, col: cols.size ? Math.max(...cols.keys()) + 1 : 0, row: 0, layer });
  }
  return slots;
}

// ---- Edges ----

type Side = "left" | "right" | "top" | "bottom";

function sidesOf(from: LayoutNode, to: LayoutNode, fromPlatform: boolean, toPlatform: boolean): [Side, Side] {
  if (fromPlatform && toPlatform) return ["top", "top"];
  if (toPlatform) return ["bottom", "top"];
  if (fromPlatform) return ["top", "bottom"];
  if (Math.abs(from.x - to.x) < NODE_WIDTH) return ["right", "right"];
  return from.x < to.x ? ["right", "left"] : ["left", "right"];
}

const OUT: Record<Side, LayoutPoint> = { left: { x: -1, y: 0 }, right: { x: 1, y: 0 }, top: { x: 0, y: -1 }, bottom: { x: 0, y: 1 } };

/** The point at t (0..1) of a chain of cubic curves. */
function curveAt(chain: readonly LayoutPoint[], at: number): LayoutPoint {
  const curves = (chain.length - 1) / 3;
  const i = Math.min(curves - 1, Math.floor(at * curves));
  const t = at * curves - i;
  const p = chain.slice(i * 3, i * 3 + 4);
  const u = 1 - t;
  const w = [u * u * u, 3 * u * u * t, 3 * u * t * t, t * t * t];
  return { x: w.reduce((s, k, i) => s + k * p[i]!.x, 0), y: w.reduce((s, k, i) => s + k * p[i]!.y, 0) };
}

export function routeEdges(edges: readonly TrafficEdge[], nodeMap: Map<string, LayoutNode>, isPlatform: (id: string) => boolean): LayoutEdge[] {
  const drawn = edges.filter((e) => nodeMap.has(e.from) && nodeMap.has(e.to));
  // Arrows on one side of a card start apart, in the order of where they go.
  const ports = new Map<string, { key: string; at: number }[]>();
  const sides = drawn.map((e) => {
    const from = nodeMap.get(e.from)!;
    const to = nodeMap.get(e.to)!;
    const s = sidesOf(from, to, isPlatform(e.from), isPlatform(e.to));
    if (e.from !== e.to) {
      const add = (id: string, side: Side, other: LayoutNode, end: string) => {
        const k = `${id}\0${side}`;
        const list = ports.get(k) ?? [];
        list.push({ key: `${edgeRowId(e)}\0${end}`, at: OUT[side].x ? other.y : other.x });
        ports.set(k, list);
      };
      add(e.from, s[0], to, "a");
      add(e.to, s[1], from, "b");
    }
    return s;
  });
  const shift = new Map<string, number>();
  for (const [k, list] of ports) {
    const room = (k.endsWith("top") || k.endsWith("bottom") ? NODE_WIDTH : NODE_HEIGHT) - 16;
    const step = Math.min(10, room / Math.max(1, list.length - 1));
    list.sort((a, b) => a.at - b.at || (a.key < b.key ? -1 : 1));
    list.forEach((p, i) => shift.set(p.key, (i - (list.length - 1) / 2) * step));
  }
  const port = (n: LayoutNode, side: Side, key: string): LayoutPoint => {
    const o = OUT[side];
    const s = shift.get(key) ?? 0;
    return { x: n.x + (o.x * n.width) / 2 + (o.x ? 0 : s), y: n.y + (o.y * n.height) / 2 + (o.x ? s : 0) };
  };

  // An arrow that would run behind a card reads as an arrow of that card: it takes the gaps instead.
  const cards = [...nodeMap.values()].filter((n) => !isPlatform(n.id)).sort((p, q) => p.x - q.x);
  const lanes = new Map<string, number>();
  const around = (a: LayoutPoint, b: LayoutPoint, direct: LayoutPoint[]): LayoutPoint[] => {
    const dir = Math.sign(b.x - a.x);
    // The cards on the way, those that lie over each other sideways as one column.
    const between: { x0: number; x1: number; col: LayoutNode[] }[] = [];
    for (const n of cards) {
      if ((n.x - a.x) * dir <= n.width / 2 || (b.x - n.x) * dir <= n.width / 2) continue;
      const last = between[between.length - 1];
      if (last && n.x - n.width / 2 < last.x1) {
        last.x1 = n.x + n.width / 2;
        last.col.push(n);
      } else between.push({ x0: n.x - n.width / 2, x1: n.x + n.width / 2, col: [n] });
    }
    if (dir < 0) between.reverse();
    const behind = (p: LayoutPoint) => between.some(({ col }) => col.some((n) => Math.abs(p.x - n.x) < n.width / 2 && Math.abs(p.y - n.y) < n.height / 2));
    if (!Array.from({ length: 48 }, (_, i) => curveAt(direct, i / 48)).some(behind)) return direct;
    const out = [a];
    const curveTo = (to: LayoutPoint) => {
      const from = out[out.length - 1]!;
      const mid = (to.x - from.x) / 2;
      out.push({ x: from.x + mid, y: from.y }, { x: to.x - mid, y: to.y }, to);
    };
    for (const { x0, x1, col } of between) {
      const x = (x0 + x1) / 2;
      const from = out[out.length - 1]!;
      const want = from.y + ((b.y - from.y) * (x - from.x)) / (b.x - from.x);
      const free = (y: number) => !col.some((n) => Math.abs(y - n.y) < n.height / 2 + 3);
      const half = ROW / 2;
      const lane = [want, ...col.flatMap((n) => [n.y - half, n.y + half])].sort((p, q) => Math.abs(p - want) - Math.abs(q - want)).find(free) ?? want;
      const key = `${x}\0${Math.round(lane)}`;
      const used = lanes.get(key) ?? 0;
      lanes.set(key, used + 1);
      const y = lane + [0, 4, -4, 7, -7][used % 5]!;
      curveTo({ x: dir > 0 ? x0 : x1, y });
      curveTo({ x: dir > 0 ? x1 : x0, y });
    }
    curveTo(b);
    return out;
  };

  const boxes = [...nodeMap.values()].map((n) => ({ x: n.x, y: n.y, w: n.width, h: n.height }));
  const hits = (x: number, y: number, w: number) => boxes.some((b) => Math.abs(b.x - x) < (b.w + w) / 2 && Math.abs(b.y - y) < (b.h + 18) / 2);
  return drawn.map((e, i) => {
    const from = nodeMap.get(e.from)!;
    const to = nodeMap.get(e.to)!;
    const id = edgeRowId(e);
    const label = edgeGraphLabel(e);
    const labelWidth = Math.max(44, Math.round(label.length * 6.8 + 10));
    let points: LayoutPoint[];
    if (e.from === e.to) {
      const side = from.x + from.width / 2;
      points = [
        { x: side, y: from.y - 14 },
        { x: side + 44, y: from.y - 20 },
        { x: side + 44, y: from.y + 20 },
        { x: side, y: from.y + 14 },
      ];
    } else {
      const [sa, sb] = sides[i]!;
      const a = port(from, sa, `${id}\0a`);
      const b = port(to, sb, `${id}\0b`);
      const gap = OUT[sa].x ? Math.abs(b.x - a.x) : Math.abs(b.y - a.y);
      const pull = sa === sb ? 44 : Math.max(28, Math.min(150, gap / 2));
      points = [a, { x: a.x + OUT[sa].x * pull, y: a.y + OUT[sa].y * pull }, { x: b.x + OUT[sb].x * pull, y: b.y + OUT[sb].y * pull }, b];
      if (OUT[sa].x && sa !== sb) points = around(a, b, points);
    }
    // The first spot along the arrow where the label covers no card and no other label.
    let at = curveAt(points, 0.5);
    if (label) {
      for (let k = 0; k < 41; k++) {
        const t = 0.5 + (k % 2 ? 1 : -1) * Math.ceil(k / 2) * 0.022;
        const p = curveAt(points, t);
        if (hits(p.x, p.y, labelWidth)) continue;
        at = p;
        break;
      }
      boxes.push({ x: at.x, y: at.y, w: labelWidth, h: 18 });
    }
    return { id, edge: e, points, labelX: at.x, labelY: at.y, labelWidth, label };
  });
}

/** An arrow whose ends move while something is dragged: one plain curve, until the drop routes it again. */
export function bendEdge(e: LayoutEdge, from0: LayoutNode, to0: LayoutNode, from: LayoutNode, to: LayoutNode): LayoutEdge {
  const dx = from.x - from0.x;
  const dy = from.y - from0.y;
  if (dx === to.x - to0.x && dy === to.y - to0.y)
    return { ...e, points: e.points.map((p) => ({ x: p.x + dx, y: p.y + dy })), labelX: e.labelX + dx, labelY: e.labelY + dy };
  const [sa, sb] = sidesOf(from, to, false, false);
  const a = { x: from.x + (OUT[sa].x * from.width) / 2, y: from.y + e.points[0]!.y - from0.y };
  const b = { x: to.x + (OUT[sb].x * to.width) / 2, y: to.y + e.points[e.points.length - 1]!.y - to0.y };
  const pull = sa === sb ? 44 : Math.max(28, Math.min(150, Math.abs(b.x - a.x) / 2));
  const points = [a, { x: a.x + OUT[sa].x * pull, y: a.y }, { x: b.x + OUT[sb].x * pull, y: b.y }, b];
  const at = curveAt(points, 0.5);
  return { ...e, points, labelX: at.x, labelY: at.y };
}

/**
 * Lays the nodes out in zones. With `previous` every node that is still there keeps its slot;
 * new nodes go below their column. When most nodes are new (another filter or window) it starts over.
 */
export function layoutTrafficGraph(
  nodes: readonly TrafficNode[],
  edges: readonly TrafficEdge[],
  opts: { previous?: TrafficLayout } = {},
): TrafficLayout {
  if (nodes.length === 0) return { nodes: [], edges: [], zones: [], x0: 0, y0: 0, width: 0, height: 0, slots: new Map(), perRow: 1 };

  // Deterministic ordering so identical inputs always yield identical layouts.
  const sorted = [...nodes].sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
  const sortedEdges = [...edges].sort((a, b) => (edgeRowId(a) < edgeRowId(b) ? -1 : 1));
  const ids = sorted.map((n) => n.id);
  const zoneOf = classifyZones(sorted, sortedEdges);
  const layers = serviceLayers(ids.filter((id) => zoneOf.get(id) === "services"), sortedEdges);
  const prev = opts.previous?.slots;
  const known = prev ? ids.filter((id) => prev.has(id)).length : 0;
  const slots = prev && known * 2 >= ids.length ? keptSlots(prev, ids, zoneOf, layers) : freshSlots(ids, zoneOf, layers, sortedEdges);

  const all = [...slots.values()];
  const upper = all.filter((s) => s.zone !== "platform");
  const rows = upper.length ? Math.max(MIN_ROWS, ...upper.map((s) => Math.ceil(s.row) + 1)) : 0;
  const panelHeight = ZONE_HEAD + rows * ROW - (ROW - NODE_HEIGHT) + ZONE_PAD;
  const count = (z: ZoneId) => ids.filter((id) => slots.get(id)!.zone === z).length;

  const zones: LayoutZone[] = [];
  let x = MARGIN;
  for (const z of ZONES) {
    const mine = z.id === "platform" ? [] : upper.filter((s) => s.zone === z.id);
    if (!mine.length) continue;
    const n = Math.max(...mine.map((s) => s.col)) + 1;
    const width = n * NODE_WIDTH + (n - 1) * COL_GAP + 2 * ZONE_PAD;
    zones.push({ id: z.id, ...zoneText(z.id), platform: false, count: count(z.id), x, y: MARGIN, width, height: panelHeight });
    x += width + ZONE_GAP;
  }
  let bottom = upper.length ? MARGIN + panelHeight : 0;
  let right = upper.length ? x - ZONE_GAP : 0;
  const platform = all.filter((s) => s.zone === "platform");
  const cell = NODE_WIDTH + 24;
  let perRow = 1;
  if (platform.length) {
    const width = Math.max(right - MARGIN, 4 * cell - 24 + 2 * ZONE_PAD);
    const fits = Math.max(1, Math.floor((width - 2 * ZONE_PAD + 24) / cell));
    const before = known * 2 >= ids.length ? (opts.previous?.perRow ?? 0) : 0;
    perRow = before > 1 ? Math.min(before, fits) : fits;
    const lines = Math.floor(Math.max(...platform.map((s) => s.row)) / perRow) + 1;
    const y = bottom + (upper.length ? 44 : MARGIN);
    const height = ZONE_HEAD + lines * ROW - (ROW - NODE_HEIGHT) + ZONE_PAD;
    zones.push({ id: "platform", ...zoneText("platform"), platform: true, count: count("platform"), x: MARGIN, y, width, height });
    bottom = y + height;
    right = Math.max(right, MARGIN + width);
  }

  const zoneBox = new Map(zones.map((z) => [z.id, z]));
  const placed: LayoutNode[] = sorted.map((node) => {
    const s = slots.get(node.id)!;
    const z = zoneBox.get(s.zone)!;
    const grid = s.zone === "platform";
    const col = grid ? s.row % perRow : s.col;
    const row = grid ? Math.floor(s.row / perRow) : s.row;
    return {
      id: node.id,
      node,
      x: z.x + ZONE_PAD + NODE_WIDTH / 2 + col * (grid ? cell : NODE_WIDTH + COL_GAP),
      y: z.y + ZONE_HEAD + NODE_HEIGHT / 2 + row * ROW,
      width: NODE_WIDTH,
      height: NODE_HEIGHT,
    };
  });
  // Column by column, top to bottom, then the platform row: the order the keys walk in.
  const isPlatform = (n: LayoutNode) => Number(slots.get(n.id)!.zone === "platform");
  placed.sort((a, b) => isPlatform(a) - isPlatform(b) || (isPlatform(a) ? a.y - b.y || a.x - b.x : a.x - b.x || a.y - b.y));

  return {
    nodes: placed,
    edges: routeEdges(sortedEdges, new Map(placed.map((n) => [n.id, n])), (id) => slots.get(id)!.zone === "platform"),
    zones,
    x0: 0,
    y0: 0,
    width: right + MARGIN,
    height: bottom + MARGIN,
    slots,
    perRow,
  };
}

/** The nearest node in the next column to the left or right of `id`; undefined at the edge. */
export function nodeBeside(l: TrafficLayout, id: string | null, dir: 1 | -1): string | undefined {
  const cur = l.nodes.find((n) => n.id === id);
  if (!cur) return undefined;
  const ahead = l.nodes.filter((n) => (n.x - cur.x) * dir > 0);
  // The platform cards are on their own grid: from one, the next one on its line comes first.
  const line = ahead.filter((n) => l.slots.get(n.id)!.zone === l.slots.get(cur.id)!.zone && n.y === cur.y);
  const pool = l.slots.get(cur.id)!.zone === "platform" ? line : ahead.filter((n) => l.slots.get(n.id)!.zone !== "platform");
  const x = Math.min(...pool.map((n) => Math.abs(n.x - cur.x)));
  return pool.filter((n) => Math.abs(n.x - cur.x) === x).sort((a, b) => Math.abs(a.y - cur.y) - Math.abs(b.y - cur.y))[0]?.id;
}

/** The SVG path of an edge. */
export function edgePathD(points: readonly LayoutPoint[]): string {
  return points.map((p, i) => `${i === 0 ? "M " : i === 1 ? "C " : ""}${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join(" ");
}
