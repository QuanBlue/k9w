// The trend chart of the traffic detail: points to paths, and the point under the pointer.

import { hasNumber, type TrafficEdgePoint } from "./traffic";

export const TREND_W = 600;
export const TREND_H = 160;
const TOP = 6;
const BOTTOM = 4;

export interface TrendPoint {
  ms: number;
  x: number;
  /** Absent: nothing was measured then. Never read it as 0. */
  value?: number;
  /** Failed calls per second, on the same scale as the calls. */
  bad?: number;
  failed?: number;
}

export interface Trend {
  metric: "rps" | "bytes";
  max: number;
  points: TrendPoint[];
  y: (v: number) => number;
  line: string;
  area: string;
  /** The failed calls as the lowest part of all calls; "" when nothing failed. */
  failLine: string;
  failArea: string;
  /** Round figures for the axis, 0 first; the last is the top of the chart. */
  ticks: number[];
  peak: number;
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

/** Three or four round steps that hold `max`; bytes step in powers of 1024. */
export function niceTicks(max: number, bytes = false): number[] {
  const unit = bytes ? 1024 ** Math.max(0, Math.floor(Math.log(max) / Math.log(1024))) : 1;
  const raw = max / unit / 3;
  const pow = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((k) => k * pow).find((s) => s >= raw * 0.999)!;
  const n = Math.max(1, Math.ceil(max / unit / step - 1e-6));
  return Array.from({ length: n + 1 }, (_, i) => Number((i * step * unit).toPrecision(12)));
}

const f = (n: number) => n.toFixed(1);

export function buildTrend(raw: readonly TrafficEdgePoint[]): Trend | null {
  if (raw.length < 2) return null;
  const rps = raw.some((p) => hasNumber(p.rps));
  if (!rps && !raw.some((p) => hasNumber(p.bytesPerSec))) return null;
  const t0 = raw[0]!.t;
  const span = raw[raw.length - 1]!.t - t0 || 1;
  const points = raw.map(
    (p): TrendPoint => ({ ms: p.t * 1000, x: ((p.t - t0) / span) * TREND_W, value: rps ? p.rps : p.bytesPerSec, bad: hasNumber(p.rps) && hasNumber(p.failedRatio) ? p.rps * Math.min(1, Math.max(0, p.failedRatio)) : undefined, failed: p.failedRatio }),
  );
  const peak = Math.max(...points.map((p) => (hasNumber(p.value) ? p.value : 0)), 0);
  const ticks = niceTicks(peak || 1, !rps);
  const max = ticks[ticks.length - 1]!;
  const h = TREND_H - TOP - BOTTOM;
  const y = (v: number) => TOP + h - (v / max) * h;
  const path = (r: [number, number][], at: (v: number) => number) =>
    // One lone point is still a dot: the round cap of a line to itself.
    r.map(([x, v], i) => `${i ? "L" : "M"}${f(x)},${f(at(v))}`).join(" ") + (r.length === 1 ? ` L${f(r[0]![0])},${f(at(r[0]![1]))}` : "");
  const under = (rs: [number, number][][]) =>
    rs
      .filter((r) => r.length > 1)
      .map((r) => `${path(r, y)} L${f(r[r.length - 1]![0])},${f(y(0))} L${f(r[0]![0])},${f(y(0))} Z`)
      .join(" ");
  const vals = runs(points, (p) => p.value);
  const bad = runs(points, (p) => p.bad);
  const failed = points.some((p) => hasNumber(p.failed) && p.failed > 0);
  return {
    metric: rps ? "rps" : "bytes",
    max,
    points,
    y,
    line: vals.map((r) => path(r, y)).join(" "),
    area: under(vals),
    failLine: failed ? bad.map((r) => path(r, y)).join(" ") : "",
    failArea: failed ? under(bad) : "",
    ticks,
    peak,
  };
}

/** The index of the point nearest to a place across the chart, 0 (left) to 1 (right). */
export function nearestPoint(t: Trend, at: number): number {
  const x = at * TREND_W;
  let best = 0;
  for (let i = 1; i < t.points.length; i++) if (Math.abs(t.points[i]!.x - x) < Math.abs(t.points[best]!.x - x)) best = i;
  return best;
}
