// Left-to-right graph layout for the traffic map using @dagrejs/dagre.
// Kept in its own module so dagre only loads inside the lazy graph chunk.
// Preserves existing node coordinates on refresh so nodes never jump around.

import { Graph, layout } from "@dagrejs/dagre";
import { edgeRowId, formatBytesPerSec, formatFailed, formatRps, hasNumber, nodeBaseLabel, type TrafficEdge, type TrafficNode } from "./traffic";

export const NODE_WIDTH = 176;
export const NODE_HEIGHT = 50;
const RANK_SEP = 148;
const NODE_SEP = 38;
const MARGIN = 32;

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
  points: LayoutPoint[];
  labelX: number;
  labelY: number;
  label: string;
}

export interface TrafficLayout {
  nodes: LayoutNode[];
  edges: LayoutEdge[];
  width: number;
  height: number;
  positions: Map<string, LayoutPoint>;
}

/** Short summary shown on a graph edge: RPS (+ fail %), or bytes/s for OBI. */
export function edgeGraphLabel(e: TrafficEdge): string {
  const parts: string[] = [];
  if (hasNumber(e.rps)) parts.push(`${formatRps(e.rps)} rps`);
  if (hasNumber(e.failedRatio) && e.failedRatio > 0) parts.push(formatFailed(e.failedRatio, false));
  if (parts.length === 0 && hasNumber(e.bytesPerSec)) parts.push(formatBytesPerSec(e.bytesPerSec));
  return parts.join(" · ");
}

function nodeWidthFor(n: TrafficNode, routeNs?: string, showNs?: boolean): number {
  const text = nodeBaseLabel(n, n.id, { routeNs, showNs });
  const len = Math.min(28, Math.max(12, text.length));
  return Math.max(NODE_WIDTH, Math.round(len * 8.2 + 32));
}

/** True geometric midpoint along a polyline (by arc length), so labels stay centered between nodes. */
function polylineMidpoint(points: readonly LayoutPoint[]): LayoutPoint {
  if (points.length === 0) return { x: 0, y: 0 };
  if (points.length === 1) return points[0]!;
  let total = 0;
  const lens: number[] = [];
  for (let i = 1; i < points.length; i++) {
    const dx = points[i]!.x - points[i - 1]!.x;
    const dy = points[i]!.y - points[i - 1]!.y;
    const len = Math.hypot(dx, dy);
    lens.push(len);
    total += len;
  }
  if (total === 0) return points[0]!;
  let target = total / 2;
  for (let i = 0; i < lens.length; i++) {
    const seg = lens[i]!;
    if (target <= seg || i === lens.length - 1) {
      const t = seg > 0 ? target / seg : 0.5;
      const a = points[i]!;
      const b = points[i + 1]!;
      return { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t };
    }
    target -= seg;
  }
  return points[Math.floor(points.length / 2)]!;
}

/** Compute an orthogonal/curved route between two fixed node boxes when reusing positions. */
function routeBetween(
  from: LayoutNode,
  to: LayoutNode,
  slotIndex: number,
  slotCount: number,
): { points: LayoutPoint[]; labelX: number; labelY: number } {
  if (from.id === to.id) {
    // Self-loop above the node.
    const x = from.x;
    const top = from.y - from.height / 2;
    const loopH = 28 + slotIndex * 14;
    const pts: LayoutPoint[] = [
      { x: x - 18, y: top },
      { x: x - 18, y: top - loopH },
      { x: x + 18, y: top - loopH },
      { x: x + 18, y: top },
    ];
    return { points: pts, labelX: x, labelY: top - loopH - 8 };
  }
  const leftToRight = from.x <= to.x;
  const startX = leftToRight ? from.x + from.width / 2 : from.x - from.width / 2;
  const endX = leftToRight ? to.x - to.width / 2 : to.x + to.width / 2;
  const spread = slotCount > 1 ? (slotIndex - (slotCount - 1) / 2) * 18 : 0;
  const startY = from.y + spread * 0.4;
  const endY = to.y + spread * 0.4;
  const midX = (startX + endX) / 2;
  const midY = (startY + endY) / 2 + spread;
  const pts: LayoutPoint[] = [
    { x: startX, y: startY },
    { x: midX, y: midY },
    { x: endX, y: endY },
  ];
  return { points: pts, labelX: midX, labelY: midY - 6 };
}

/**
 * Lays out traffic nodes left-to-right (callers left, callees right).
 * When `previous` is provided and shares nodes with `nodes`, every existing node keeps its
 * exact (x, y) coordinates so periodic refreshes never jump nodes on screen.
 */
export function layoutTrafficGraph(
  nodes: readonly TrafficNode[],
  edges: readonly TrafficEdge[],
  opts: { previous?: TrafficLayout; showNs?: boolean; routeNs?: string } = {},
): TrafficLayout {
  if (nodes.length === 0) {
    return { nodes: [], edges: [], width: 0, height: 0, positions: new Map() };
  }

  // Deterministic ordering so identical inputs always yield identical layouts.
  const sortedNodes = [...nodes].sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
  const sortedEdges = [...edges].sort((a, b) => {
    const ka = edgeRowId(a);
    const kb = edgeRowId(b);
    return ka < kb ? -1 : ka > kb ? 1 : 0;
  });

  const prevPos = opts.previous?.positions;
  const overlap = prevPos ? sortedNodes.some((n) => prevPos.has(n.id)) : false;

  // Run dagre to get baseline coordinates (and edge routing for fresh layouts).
  const g = new Graph({ multigraph: true });
  g.setGraph({ rankdir: "LR", nodesep: NODE_SEP, ranksep: RANK_SEP, marginx: MARGIN, marginy: MARGIN });
  g.setDefaultEdgeLabel(() => ({}));

  const widths = new Map<string, number>();
  for (const n of sortedNodes) {
    const w = nodeWidthFor(n, opts.routeNs, opts.showNs);
    widths.set(n.id, w);
    g.setNode(n.id, { width: w, height: NODE_HEIGHT });
  }
  for (const e of sortedEdges) {
    if (!widths.has(e.from) || !widths.has(e.to)) continue;
    g.setEdge(e.from, e.to, { minlen: 1 }, edgeRowId(e));
  }
  layout(g);

  const placedNodes: LayoutNode[] = [];
  const positions = new Map<string, LayoutPoint>();
  const placedBoxes: { x: number; y: number; w: number; h: number }[] = [];

  if (overlap && prevPos) {
    // First lock every existing node to its exact prior coordinates.
    for (const n of sortedNodes) {
      const p = prevPos.get(n.id);
      if (!p) continue;
      const w = widths.get(n.id) ?? NODE_WIDTH;
      const ln: LayoutNode = { id: n.id, node: n, x: p.x, y: p.y, width: w, height: NODE_HEIGHT };
      placedNodes.push(ln);
      positions.set(n.id, { x: p.x, y: p.y });
      placedBoxes.push({ x: p.x, y: p.y, w, h: NODE_HEIGHT });
    }
    // Place brand-new nodes from dagre's estimate, nudging vertically if they overlap any locked node.
    for (const n of sortedNodes) {
      if (positions.has(n.id)) continue;
      const dn = g.node(n.id) as { x: number; y: number } | undefined;
      const w = widths.get(n.id) ?? NODE_WIDTH;
      let x = dn?.x ?? MARGIN + w / 2;
      let y = dn?.y ?? MARGIN + NODE_HEIGHT / 2;
      const collides = (cx: number, cy: number) =>
        placedBoxes.some(
          (b) => Math.abs(cx - b.x) < (w + b.w) / 2 + 12 && Math.abs(cy - b.y) < (NODE_HEIGHT + b.h) / 2 + 12,
        );
      let tries = 0;
      while (collides(x, y) && tries < 60) {
        y += NODE_HEIGHT + NODE_SEP;
        tries++;
      }
      const ln: LayoutNode = { id: n.id, node: n, x, y, width: w, height: NODE_HEIGHT };
      placedNodes.push(ln);
      positions.set(n.id, { x, y });
      placedBoxes.push({ x, y, w, h: NODE_HEIGHT });
    }
  } else {
    for (const n of sortedNodes) {
      const dn = g.node(n.id) as { x: number; y: number } | undefined;
      const w = widths.get(n.id) ?? NODE_WIDTH;
      const x = dn?.x ?? MARGIN + w / 2;
      const y = dn?.y ?? MARGIN + NODE_HEIGHT / 2;
      placedNodes.push({ id: n.id, node: n, x, y, width: w, height: NODE_HEIGHT });
      positions.set(n.id, { x, y });
    }
  }

  // Order nodes left-to-right, then top-to-bottom for predictable keyboard traversal.
  placedNodes.sort((a, b) => a.x - b.x || a.y - b.y || (a.id < b.id ? -1 : 1));
  const nodeMap = new Map(placedNodes.map((n) => [n.id, n]));

  // Count parallel edges between identical endpoint pairs for clean separation.
  const pairCounts = new Map<string, number>();
  const pairSeen = new Map<string, number>();
  for (const e of sortedEdges) {
    const pk = e.from <= e.to ? `${e.from}\0${e.to}` : `${e.to}\0${e.from}`;
    pairCounts.set(pk, (pairCounts.get(pk) ?? 0) + 1);
  }

  const placedEdges: LayoutEdge[] = [];
  for (const e of sortedEdges) {
    const from = nodeMap.get(e.from);
    const to = nodeMap.get(e.to);
    if (!from || !to) continue;
    const id = edgeRowId(e);
    const pk = e.from <= e.to ? `${e.from}\0${e.to}` : `${e.to}\0${e.from}`;
    const idx = pairSeen.get(pk) ?? 0;
    pairSeen.set(pk, idx + 1);
    const total = pairCounts.get(pk) ?? 1;

    let points: LayoutPoint[];
    let labelX: number;
    let labelY: number;

    if (!overlap) {
      const de = g.edge(e.from, e.to, id) as { points?: LayoutPoint[] } | undefined;
      if (de?.points && de.points.length >= 2) {
        points = de.points.map((p) => ({ x: p.x, y: p.y }));
        const mid = polylineMidpoint(points);
        labelX = mid.x;
        labelY = mid.y - 10;
      } else {
        const r = routeBetween(from, to, idx, total);
        points = r.points;
        labelX = r.labelX;
        labelY = r.labelY;
      }
    } else {
      const r = routeBetween(from, to, idx, total);
      points = r.points;
      labelX = r.labelX;
      labelY = r.labelY;
    }

    placedEdges.push({
      id,
      edge: e,
      points,
      labelX,
      labelY,
      label: edgeGraphLabel(e),
    });
  }

  let maxX = 0;
  let maxY = 0;
  for (const n of placedNodes) {
    maxX = Math.max(maxX, n.x + n.width / 2 + MARGIN);
    maxY = Math.max(maxY, n.y + n.height / 2 + MARGIN);
  }
  for (const e of placedEdges) {
    for (const p of e.points) {
      maxX = Math.max(maxX, p.x + MARGIN);
      maxY = Math.max(maxY, p.y + MARGIN);
    }
  }

  return {
    nodes: placedNodes,
    edges: placedEdges,
    width: Math.max(320, Math.ceil(maxX)),
    height: Math.max(200, Math.ceil(maxY)),
    positions,
  };
}

/** Converts layout points into a smooth SVG quadratic path string. */
export function edgePathD(points: readonly LayoutPoint[]): string {
  if (points.length === 0) return "";
  if (points.length === 1) return `M ${points[0]!.x.toFixed(1)} ${points[0]!.y.toFixed(1)}`;
  if (points.length === 2) {
    return `M ${points[0]!.x.toFixed(1)} ${points[0]!.y.toFixed(1)} L ${points[1]!.x.toFixed(1)} ${points[1]!.y.toFixed(1)}`;
  }
  const first = points[0]!;
  let d = `M ${first.x.toFixed(1)} ${first.y.toFixed(1)}`;
  for (let i = 1; i < points.length - 1; i++) {
    const p = points[i]!;
    const next = points[i + 1]!;
    const mx = ((p.x + next.x) / 2).toFixed(1);
    const my = ((p.y + next.y) / 2).toFixed(1);
    d += ` Q ${p.x.toFixed(1)} ${p.y.toFixed(1)} ${mx} ${my}`;
  }
  const last = points[points.length - 1]!;
  d += ` L ${last.x.toFixed(1)} ${last.y.toFixed(1)}`;
  return d;
}
