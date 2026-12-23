// The trend chart of the traffic detail: points to paths, and the point under the pointer.

import { hasNumber, type TrafficEdgePoint } from "./traffic";

export const TREND_W = 600;
export const TREND_H = 130;
const TOP = 6;
const BOTTOM = 4;

export interface TrendPoint {
  ms: number;
  x: number;
  /** Absent: nothing was measured then. Never read it as 0. */
  value?: number;
  failed?: number;
}

export interface Trend {
  metric: "rps" | "bytes";
  max: number;
  points: TrendPoint[];
  y: (v: number) => number;
  line: string;
  area: string;
  /** The failed share on its own 0 to 100% scale; "" when nothing failed. */
  failLine: string;
}

/** Runs of points with a figure: a gap breaks the line. */
function runs(points: readonly TrendPoint[], get: (p: TrendPoint) => number | undefined): [number, number][][] {
  const out: [number, number][][] = [];
  let cur: [number, number][] | null = null;
  for (const p of points) {
    const v = get(p);
    if (!hasNumber(v)) {
      cur = null;
      continue;
    }
    if (!cur) out.push((cur = []));
    cur.push([p.x, v]);
  }
  return out;
}

const f = (n: number) => n.toFixed(1);

export function buildTrend(raw: readonly TrafficEdgePoint[]): Trend | null {
  if (raw.length < 2) return null;
  const rps = raw.some((p) => hasNumber(p.rps));
  if (!rps && !raw.some((p) => hasNumber(p.bytesPerSec))) return null;
  const t0 = raw[0]!.t;
  const span = raw[raw.length - 1]!.t - t0 || 1;
  const points = raw.map(
    (p): TrendPoint => ({ ms: p.t * 1000, x: ((p.t - t0) / span) * TREND_W, value: rps ? p.rps : p.bytesPerSec, failed: p.failedRatio }),
  );
  const max = Math.max(...points.map((p) => (hasNumber(p.value) ? p.value : 0)), 0) || 1;
  const h = TREND_H - TOP - BOTTOM;
  const y = (v: number) => TOP + h - (v / max) * h;
  const path = (r: [number, number][], at: (v: number) => number) =>
    // One lone point is still a dot: the round cap of a line to itself.
    r.map(([x, v], i) => `${i ? "L" : "M"}${f(x)},${f(at(v))}`).join(" ") + (r.length === 1 ? ` L${f(r[0]![0])},${f(at(r[0]![1]))}` : "");
  const vals = runs(points, (p) => p.value);
  const failed = points.some((p) => hasNumber(p.failed) && p.failed > 0);
  return {
    metric: rps ? "rps" : "bytes",
    max,
    points,
    y,
    line: vals.map((r) => path(r, y)).join(" "),
    area: vals
      .filter((r) => r.length > 1)
      .map((r) => `${path(r, y)} L${f(r[r.length - 1]![0])},${f(y(0))} L${f(r[0]![0])},${f(y(0))} Z`)
      .join(" "),
    failLine: failed ? runs(points, (p) => p.failed).map((r) => path(r, (v) => TOP + h - Math.min(1, Math.max(0, v)) * h)).join(" ") : "",
  };
}

/** The index of the point nearest to a place across the chart, 0 (left) to 1 (right). */
export function nearestPoint(t: Trend, at: number): number {
  const x = at * TREND_W;
  let best = 0;
  for (let i = 1; i < t.points.length; i++) if (Math.abs(t.points[i]!.x - x) < Math.abs(t.points[best]!.x - x)) best = i;
  return best;
}
