// The traffic map by namespace: one panel per namespace, its workloads inside by call depth. The
// panels run left to right in the order they call each other, the platform namespaces underneath.
// The user can move a panel, or a card inside its panel; what was moved stays, the rest makes room.

import { edgeRowId, isDescribableNode, type TrafficEdge, type TrafficNode } from "./traffic";
import {
  classifyZones,
  freshSlots,
  isPlatformNs,
  keptSlots,
  MARGIN,
  NODE_HEIGHT,
  NODE_WIDTH,
  routeEdges,
  ROW,
  serviceLayers,
  ZONE_PAD,
  zoneText,
  type LayoutNode,
  type LayoutZone,
  type Slot,
  type TrafficLayout,
  type ZoneId,
} from "./trafficLayout";

/** Where the user put things: panels on the map, cards inside their panel (both top left). */
export interface Moved {
  groups: Record<string, readonly [number, number]>;
  cards: Record<string, readonly [number, number]>;
}
export const NOT_MOVED: Moved = { groups: {}, cards: {} };
export const isMoved = (m: Moved): boolean => Object.keys(m.groups).length + Object.keys(m.cards).length > 0;

export interface NsLayout extends TrafficLayout {
  /** The panel of every card. */
  groupOf: Map<string, string>;
  /** The slots of each panel, and where each panel wants to be before the others push it. */
  inner: Map<string, Map<string, Slot>>;
  wanted: Map<string, readonly [number, number]>;
}

interface Box {
  x: number;
  y: number;
  w: number;
  h: number;
}

const HEAD = 38;
/** Tighter than by role: a chain through several namespaces is wide enough. */
const COL_GAP = 68;
const ZONE_GAP = 60;
/** Wider than this against its height, the map puts the outside under the last column. */
const WIDE = 2;
const PANEL_GAP = 28;
const CARD_GAP = 12;
/** An edge this close to that of a neighbour snaps to it. */
const SNAP = 8;

const nsGroup = (ns: string) => `ns:${ns}`;
/** The namespace of a panel; undefined for the callers and the dependencies outside. */
export const groupNs = (group: string): string | undefined => (group.startsWith("ns:") ? group.slice(3) : undefined);

const overlaps = (a: Box, b: Box, gap: number) => a.x < b.x + b.w + gap && b.x < a.x + a.w + gap && a.y < b.y + b.h + gap && b.y < a.y + a.h + gap;

/** Moves a box down until it is clear of the others. */
function pushDown(box: Box, others: readonly Box[], gap: number): Box {
  let at = box;
  for (let hit: Box | undefined; (hit = others.find((o) => overlaps(at, o, gap))); ) at = { ...at, y: hit.y + hit.h + gap };
  return at;
}

/** The free place nearest to where a box was dropped, its edges in line with a close neighbour. */
function nearestFree(box: Box, others: readonly Box[], gap: number, min: number): Box {
  const snap = (v: number, to: number[]) => to.filter((t) => Math.abs(t - v) <= SNAP).sort((a, b) => Math.abs(a - v) - Math.abs(b - v))[0] ?? v;
  const at = { ...box, x: Math.max(min, Math.round(snap(box.x, others.map((o) => o.x)))), y: Math.max(min, Math.round(snap(box.y, others.map((o) => o.y)))) };
  const spots: Box[] = [at];
  for (const o of others) {
    const xs = [o.x - box.w - gap, o.x + o.w + gap];
    const ys = [o.y - box.h - gap, o.y + o.h + gap];
    for (const x of xs) spots.push({ ...at, x }, ...ys.map((y) => ({ ...at, x, y })));
    for (const y of ys) spots.push({ ...at, y });
  }
  const far = (s: Box) => Math.hypot(s.x - at.x, s.y - at.y);
  const free = spots.filter((s) => s.x >= min && s.y >= min && !others.some((o) => overlaps(s, o, gap))).sort((a, b) => far(a) - far(b));
  return free[0] ?? pushDown(at, others, gap);
}

/** The first arrangement: panels by who calls whom, in columns of about the same height. */
function arrange(groups: readonly string[], size: Map<string, { w: number; h: number }>, groupOf: Map<string, string>, edges: readonly TrafficEdge[], platform: ReadonlySet<string>): Map<string, [number, number]> {
  const main = groups.filter((g) => groupNs(g) !== undefined && !platform.has(g));
  const links = edges.map((e) => ({ ...e, from: groupOf.get(e.from)!, to: groupOf.get(e.to)! })).filter((e) => e.from !== e.to);
  const depth = serviceLayers(main, links);
  const area = main.reduce((s, g) => s + (size.get(g)!.w + ZONE_GAP) * (size.get(g)!.h + PANEL_GAP), 0);
  const tall = Math.max(Math.sqrt(area / 1.6), ...main.map((g) => size.get(g)!.h));
  const cols: string[][] = [groups.filter((g) => g === "outside")];
  const rank = new Map<string, number>();
  for (let d = 0; d <= Math.max(0, ...depth.values()); d++) {
    // Next to the panels on the left that call it.
    const near = (g: string) => {
      const at = links.filter((e) => e.to === g || e.from === g).map((e) => rank.get(e.to === g ? e.from : e.to)).filter((v) => v !== undefined);
      return at.length ? at.reduce((a, b) => a + b, 0) / at.length : 0;
    };
    const layer = main.filter((g) => depth.get(g) === d).sort((a, b) => near(a) - near(b) || size.get(b)!.h - size.get(a)!.h || (a < b ? -1 : 1));
    let col: string[] = [];
    let h = 0;
    for (const g of layer) {
      if (col.length && h + size.get(g)!.h > tall) {
        cols.push(col);
        col = [];
        h = 0;
      }
      col.push(g);
      h += size.get(g)!.h + PANEL_GAP;
    }
    cols.push(col);
    layer.forEach((g, i) => rank.set(g, (i + 0.5) / layer.length));
  }
  const height = (c: string[]) => c.reduce((s, g) => s + size.get(g)!.h + PANEL_GAP, -PANEL_GAP);
  const width = (c: string[]) => Math.max(0, ...c.map((g) => size.get(g)!.w + ZONE_GAP));
  const used = cols.filter((c) => c.length);
  if (groups.includes("external")) {
    const wide = used.reduce((s, c) => s + width(c), 0) + size.get("external")!.w > WIDE * Math.max(...used.map(height), size.get("external")!.h);
    if (wide && used.length > 1) used[used.length - 1]!.push("external");
    else used.push(["external"]);
  }
  const full = Math.max(0, ...used.map(height));
  const out = new Map<string, [number, number]>();
  let x = MARGIN;
  for (const c of used) {
    let y = MARGIN + Math.round((full - height(c)) / 2);
    for (const g of c) {
      out.set(g, [x, y]);
      y += size.get(g)!.h + PANEL_GAP;
    }
    x += Math.max(...c.map((g) => size.get(g)!.w)) + ZONE_GAP;
  }
  const right = Math.max(x - ZONE_GAP, 4 * (NODE_WIDTH + ZONE_GAP));
  let y = used.length ? MARGIN + full + 44 : MARGIN;
  let line = 0;
  x = MARGIN;
  for (const g of groups.filter((o) => platform.has(o))) {
    const s = size.get(g)!;
    if (x > MARGIN && x + s.w > right) {
      x = MARGIN;
      y += line + PANEL_GAP;
      line = 0;
    }
    out.set(g, [x, y]);
    x += s.w + PANEL_GAP;
    line = Math.max(line, s.h);
  }
  return out;
}

/**
 * Lays the map out by namespace. `previous` keeps panels and cards where they were on refresh;
 * `loose` is the panel or card under the pointer, which may lie over others until it is dropped.
 */
export function layoutByNamespace(nodes: readonly TrafficNode[], edges: readonly TrafficEdge[], opts: { previous?: NsLayout; moved?: Moved; loose?: string } = {}): NsLayout {
  const { previous, moved = NOT_MOVED, loose } = opts;
  const sorted = [...nodes].sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
  const sortedEdges = [...edges].sort((a, b) => (edgeRowId(a) < edgeRowId(b) ? -1 : 1));
  const roles = classifyZones(sorted, sortedEdges);
  const groupOf = new Map(sorted.map((n) => [n.id, isDescribableNode(n) ? nsGroup(n.namespace!) : roles.get(n.id)!]));
  const members = new Map<string, TrafficNode[]>();
  for (const n of sorted) members.set(groupOf.get(n.id)!, [...(members.get(groupOf.get(n.id)!) ?? []), n]);
  const groups = [...members.keys()].sort();
  const named = groups.filter((g) => groupNs(g) !== undefined);
  const system = named.filter((g) => isPlatformNs(groupNs(g)!));
  const platform = new Set(system.length < named.length ? system : []);

  // Inside each panel: the card places, from its corner.
  const inner = new Map(previous?.inner);
  const spots = new Map<string, Box>();
  const size = new Map<string, { w: number; h: number }>();
  for (const [g, list] of members) {
    const ids = list.map((n) => n.id);
    const plain = new Map<string, ZoneId>(ids.map((id) => [id, "services"]));
    const layers = serviceLayers(ids, sortedEdges);
    const before = previous?.inner.get(g);
    const known = before ? ids.filter((id) => before.has(id)).length : 0;
    let slots: Map<string, Slot>;
    if (before && known * 2 >= ids.length) slots = keptSlots(before, ids, plain, layers);
    else {
      slots = freshSlots(ids, plain, layers, sortedEdges);
      const top = Math.min(...[...slots.values()].map((s) => s.row));
      slots = new Map([...slots].map(([id, s]) => [id, { ...s, row: s.row - top }]));
    }
    inner.set(g, slots);
    const boxOf = (id: string): Box => {
      const s = slots.get(id)!;
      const [x, y] = moved.cards[id] ?? [s.col * (NODE_WIDTH + COL_GAP), s.row * ROW];
      return { x, y, w: NODE_WIDTH, h: NODE_HEIGHT };
    };
    const taken: Box[] = [];
    for (const id of [...ids].sort((a, b) => Number(!moved.cards[a]) - Number(!moved.cards[b]))) {
      const at = id === loose ? boxOf(id) : pushDown(boxOf(id), taken, CARD_GAP);
      if (id !== loose) taken.push(at);
      spots.set(id, at);
    }
    const all = ids.map((id) => spots.get(id)!);
    size.set(g, { w: Math.max(...all.map((b) => b.x + b.w)) + 2 * ZONE_PAD, h: HEAD + Math.max(...all.map((b) => b.y + b.h)) + ZONE_PAD });
  }

  // The panels: where the user put them, else where they were, else where they fit best.
  const wanted = new Map(previous?.wanted);
  for (const g of groups) if (moved.groups[g]) wanted.set(g, moved.groups[g]!);
  const known = groups.filter((g) => wanted.has(g));
  if (known.length * 2 < groups.length && !groups.some((g) => moved.groups[g])) {
    wanted.clear();
    for (const [g, at] of arrange(groups, size, groupOf, sortedEdges, platform)) wanted.set(g, at);
  } else {
    for (const g of groups) {
      if (wanted.has(g)) continue;
      const others = groups.filter((o) => wanted.has(o)).map((o) => ({ x: wanted.get(o)![0], y: wanted.get(o)![1], ...size.get(o)! }));
      const left = Math.min(...others.map((o) => o.x));
      const top = Math.min(...others.map((o) => o.y));
      if (g === "outside") wanted.set(g, [left - size.get(g)!.w - ZONE_GAP, top]);
      else if (g === "external") wanted.set(g, [Math.max(...others.map((o) => o.x + o.w)) + ZONE_GAP, top]);
      else wanted.set(g, [left, Math.max(...others.map((o) => o.y + o.h)) + PANEL_GAP]);
    }
  }
  const boxes = new Map<string, Box>();
  const order = [...groups].sort((a, b) => wanted.get(a)![1] - wanted.get(b)![1] || wanted.get(a)![0] - wanted.get(b)![0]);
  for (const g of order) {
    const [x, y] = wanted.get(g)!;
    const box = { x, y, ...size.get(g)! };
    boxes.set(g, g === loose ? box : pushDown(box, [...boxes].filter(([o]) => o !== loose).map(([, b]) => b), PANEL_GAP / 2));
  }

  const zones: LayoutZone[] = groups.map((g) => {
    const b = boxes.get(g)!;
    const ns = groupNs(g);
    return { ...(ns === undefined ? zoneText(g as ZoneId) : { title: ns, hint: "" }), id: g, ns, count: members.get(g)!.length, x: b.x, y: b.y, width: b.w, height: b.h, platform: platform.has(g) };
  });
  const placed: LayoutNode[] = sorted.map((node) => {
    const g = boxes.get(groupOf.get(node.id)!)!;
    const s = spots.get(node.id)!;
    return { id: node.id, node, x: g.x + ZONE_PAD + s.x + NODE_WIDTH / 2, y: g.y + HEAD + s.y + NODE_HEIGHT / 2, width: NODE_WIDTH, height: NODE_HEIGHT };
  });
  // Panel by panel from the left, each column by column: the order the keys walk in.
  const at = new Map([...groups].sort((a, b) => boxes.get(a)!.x - boxes.get(b)!.x || boxes.get(a)!.y - boxes.get(b)!.y).map((g, i) => [g, i]));
  const rank = (n: LayoutNode) => at.get(groupOf.get(n.id)!)!;
  placed.sort((a, b) => rank(a) - rank(b) || a.x - b.x || a.y - b.y);

  const all = [...boxes.values()];
  const x0 = all.length ? Math.min(...all.map((b) => b.x)) - MARGIN : 0;
  const y0 = all.length ? Math.min(...all.map((b) => b.y)) - MARGIN : 0;
  return {
    nodes: placed,
    edges: routeEdges(sortedEdges, new Map(placed.map((n) => [n.id, n])), () => false),
    zones,
    x0,
    y0,
    width: all.length ? Math.max(...all.map((b) => b.x + b.w)) + MARGIN - x0 : 0,
    height: all.length ? Math.max(...all.map((b) => b.y + b.h)) + MARGIN - y0 : 0,
    slots: new Map(),
    perRow: 1,
    groupOf,
    inner,
    wanted,
  };
}

const zoneBox = (z: LayoutZone): Box => ({ x: z.x, y: z.y, w: z.width, h: z.height });
/** A card's place inside its panel. */
export function cardAt(l: NsLayout, id: string): [number, number] {
  const n = l.nodes.find((o) => o.id === id)!;
  const z = l.zones.find((o) => o.id === l.groupOf.get(id))!;
  return [n.x - NODE_WIDTH / 2 - z.x - ZONE_PAD, n.y - NODE_HEIGHT / 2 - z.y - HEAD];
}

/** Every panel stays where it is from now on: moving one must not rearrange the others. */
function pinGroups(l: NsLayout, m: Moved): Moved["groups"] {
  return { ...m.groups, ...Object.fromEntries(l.zones.map((z) => [z.id, [z.x, z.y] as const])) };
}

/** Drops a panel at a place; onto another one, it goes to the nearest free place. */
export function dropGroup(l: NsLayout, m: Moved, id: string, x: number, y: number): Moved {
  const z = l.zones.find((o) => o.id === id);
  if (!z) return m;
  const to = nearestFree({ ...zoneBox(z), x, y }, l.zones.filter((o) => o !== z).map(zoneBox), PANEL_GAP / 2, -Infinity);
  return { ...m, groups: { ...pinGroups(l, m), [id]: [to.x, to.y] } };
}

/** Drops a card at a place inside its panel, which grows with it. */
export function dropCard(l: NsLayout, m: Moved, id: string, x: number, y: number): Moved {
  const g = l.groupOf.get(id);
  if (!g) return m;
  const mates = l.nodes.filter((n) => l.groupOf.get(n.id) === g && n.id !== id).map((n) => [n.id, cardAt(l, n.id)] as const);
  const box = (p: readonly [number, number]): Box => ({ x: p[0], y: p[1], w: NODE_WIDTH, h: NODE_HEIGHT });
  const to = nearestFree(box([x, y]), mates.map(([, p]) => box(p)), CARD_GAP, 0);
  return { groups: pinGroups(l, m), cards: { ...m.cards, ...Object.fromEntries(mates), [id]: [to.x, to.y] } };
}

const STEP = 16;
/** Moves a panel or card one step by key, over whatever lies in the way. */
export function nudge(l: NsLayout, m: Moved, id: string, dx: number, dy: number): Moved {
  const z = l.zones.find((o) => o.id === id);
  if (!z && !l.groupOf.has(id)) return m;
  const g = l.groupOf.get(id);
  const from = z ? [z.x, z.y] : cardAt(l, id);
  const size = z ? { w: z.width, h: z.height } : { w: NODE_WIDTH, h: NODE_HEIGHT };
  const others = z
    ? l.zones.filter((o) => o !== z).map(zoneBox)
    : l.nodes.filter((n) => n.id !== id && l.groupOf.get(n.id) === g).map((n) => { const p = cardAt(l, n.id); return { x: p[0], y: p[1], w: NODE_WIDTH, h: NODE_HEIGHT }; });
  const gap = z ? PANEL_GAP / 2 : CARD_GAP;
  for (let k = 1; k <= 400; k++) {
    const x = from[0]! + dx * STEP * k;
    const y = from[1]! + dy * STEP * k;
    if (!z && (x < 0 || y < 0)) return m;
    if (others.some((o) => overlaps({ x, y, ...size }, o, gap))) continue;
    // Not dropCard/dropGroup: their snapping would undo a small step.
    if (z) return { ...m, groups: { ...pinGroups(l, m), [id]: [x, y] } };
    const mates = l.nodes.filter((n) => l.groupOf.get(n.id) === g).map((n) => [n.id, cardAt(l, n.id)] as const);
    return { groups: pinGroups(l, m), cards: { ...m.cards, ...Object.fromEntries(mates), [id]: [x, y] } };
  }
  return m;
}

/** The nearest card to the left or right, wherever the panels lie. */
export function cardToward(l: TrafficLayout, id: string | null, dir: 1 | -1): string | undefined {
  const cur = l.nodes.find((n) => n.id === id);
  if (!cur) return undefined;
  const cost = (n: LayoutNode) => Math.abs(n.x - cur.x) + 2 * Math.abs(n.y - cur.y);
  return l.nodes.filter((n) => (n.x - cur.x) * dir >= NODE_WIDTH / 2).sort((a, b) => cost(a) - cost(b))[0]?.id;
}
