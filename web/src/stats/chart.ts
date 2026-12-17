// Pure helpers of the Statistics charts: scales, ticks, number and time formats, the
// geometry of bars and lines. No DOM, so the unit tests cover them.

import { currentTimezone, formatHM, formatYMD, formatYMDHM, isUtcOverride, timezoneOffsetLabel } from "../timezone";

/** A "nice" axis: ticks from 0 up to a rounded maximum (1, 2, 2.5, 5 times a power of ten). */
export function niceTicks(max: number, want = 4, minStep = 0): { max: number; ticks: number[] } {
  if (!Number.isFinite(max) || max <= 0) return { max: Math.max(1, minStep), ticks: [0, Math.max(1, minStep)] };
  const raw = Math.max(max / Math.max(want, 1), minStep);
  const pow = 10 ** Math.floor(Math.log10(raw));
  const f = raw / pow;
  const step = (f <= 1 ? 1 : f <= 2 ? 2 : f <= 2.5 ? 2.5 : f <= 5 ? 5 : 10) * pow;
  const top = Math.ceil(max / step - 1e-9) * step;
  const ticks: number[] = [];
  for (let v = 0; v <= top + step / 1e6; v += step) ticks.push(Math.round(v / step) * step);
  return { max: top, ticks };
}

/** 950 -> "950", 1234 -> "1.2k", 3 400 000 -> "3.4M". */
export function fmtCount(n: number): string {
  if (!Number.isFinite(n)) return "0";
  const a = Math.abs(n);
  const unit = (v: number, s: string) => `${v >= 100 ? Math.round(v) : Math.round(v * 10) / 10}${s}`;
  if (a < 1000) return String(Math.round(n));
  if (a < 1e6) return unit(n / 1e3, "k");
  if (a < 1e9) return unit(n / 1e6, "M");
  return unit(n / 1e9, "G");
}

/** 0 -> "$0", 0.0042 -> "$0.0042", 12.3456 -> "$12.35", 1234.5 -> "$1.2k". */
export function fmtCost(usd: number): string {
  if (!Number.isFinite(usd) || usd <= 0) return "$0";
  if (usd < 0.01) return `$${usd.toPrecision(2)}`;
  if (usd < 1000) return `$${usd.toFixed(2)}`;
  return `$${fmtCount(usd)}`;
}

/** Milliseconds: 0 -> "-", 850 -> "850ms", 2400 -> "2.4s", 75000 -> "1m15s". */
export function fmtMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return "-";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${Math.round(ms / 100) / 10}s`;
  const s = Math.round(ms / 1000);
  return `${Math.floor(s / 60)}m${String(s % 60).padStart(2, "0")}s`;
}

/** Seconds of use: 0 -> "-", 45 -> "45s", 720 -> "12m", 4320 -> "1h 12m", 183600 -> "2d 3h". */
export function fmtDuration(sec: number): string {
  if (!Number.isFinite(sec) || sec <= 0) return "-";
  if (Math.round(sec) < 60) return `${Math.round(sec)}s`;
  const tm = Math.round(sec / 60);
  if (tm < 60) return `${tm}m`;
  const h = Math.floor(tm / 60);
  if (h < 24) return tm % 60 ? `${h}h ${tm % 60}m` : `${h}h`;
  return h % 24 ? `${Math.floor(h / 24)}d ${h % 24}h` : `${Math.floor(h / 24)}d`;
}

/** 0.0312 -> "3.1%"; below 0.1% "<0.1%"; exactly 0 "0%". */
export function fmtPct(r: number): string {
  if (!Number.isFinite(r) || r <= 0) return "0%";
  if (r < 0.001) return "<0.1%";
  const p = r * 100;
  return `${p >= 10 ? Math.round(p) : Math.round(p * 10) / 10}%`;
}

const two = (n: number) => String(n).padStart(2, "0");

/**
 * The timezone of the Statistics: the one picked in k9w (personal, else the server's), UTC
 * under the UTC override or when none is set. The server cuts the days of the series in it
 * (statsTimezone in api.ts), and the charts label them in it.
 */
export function chartZone(): string {
  if (isUtcOverride()) return "UTC";
  const z = currentTimezone().trim();
  return z === "Etc/UTC" ? "UTC" : z || "UTC";
}

const isUtc = (zone: string) => !zone || zone === "UTC" || zone === "Etc/UTC";

/** The axis label of a point: "14:00" for an hour, "11-30" for a day, in the configured timezone (or UTC). */
export function fmtTick(t: number, step: "hour" | "day", tz?: string): string {
  const zone = tz !== undefined ? tz.trim() : chartZone();
  const ms = t * 1000;
  if (!isUtc(zone)) {
    return step === "hour" ? formatHM(ms, zone) : formatYMD(ms, zone).slice(5);
  }
  const d = new Date(ms);
  return step === "hour" ? `${two(d.getUTCHours())}:00` : `${two(d.getUTCMonth() + 1)}-${two(d.getUTCDate())}`;
}

/**
 * The full time of a point for a tooltip: "2026-11-30 14:00 UTC" or "2026-11-30 (UTC day)";
 * in a configured timezone "2026-11-30 21:00 GMT+7" or "2026-11-30 (day in Asia/Ho_Chi_Minh, GMT+7)".
 */
export function fmtWhen(t: number, step: "hour" | "day", tz?: string): string {
  const zone = tz !== undefined ? tz.trim() : chartZone();
  const ms = t * 1000;
  if (!isUtc(zone)) {
    return step === "hour" ? `${formatYMDHM(ms, zone)} ${timezoneOffsetLabel(zone, new Date(ms))}` : `${formatYMD(ms, zone)} (day in ${zone}, ${timezoneOffsetLabel(zone, new Date(ms))})`;
  }
  const d = new Date(ms);
  const day = `${d.getUTCFullYear()}-${two(d.getUTCMonth() + 1)}-${two(d.getUTCDate())}`;
  return step === "hour" ? `${day} ${two(d.getUTCHours())}:00 UTC` : `${day} (UTC day)`;
}

/** Indices that get an axis label: at most `max`, evenly spread, the last one always. */
export function labelIndices(n: number, max: number): number[] {
  if (n <= 0) return [];
  if (n <= max) return Array.from({ length: n }, (_, i) => i);
  const every = Math.ceil(n / max);
  const out: number[] = [];
  for (let i = n - 1; i >= 0; i -= every) out.unshift(i);
  return out;
}

export interface Box {
  w: number;
  h: number;
  /** Space left of, right of, above and below the plot. */
  l: number;
  r: number;
  t: number;
  b: number;
}

export const plotW = (b: Box) => b.w - b.l - b.r;
export const plotH = (b: Box) => b.h - b.t - b.b;

/** The geometry of one stacked column: x, width and the segments from the bottom up. */
export interface Column {
  x: number;
  w: number;
  segs: { y: number; h: number; v: number; s: number }[];
  total: number;
}

/**
 * Stacked columns. `series[s][i]` is the value of series s at point i; `max` is the top of
 * the axis. A column fills its slot minus a gap; a non-zero value is at least 1px high so
 * it stays visible.
 */
export function stackColumns(series: number[][], n: number, max: number, box: Box): Column[] {
  const slot = plotW(box) / Math.max(n, 1);
  const gap = Math.min(4, slot * 0.2);
  const ph = plotH(box);
  const out: Column[] = [];
  for (let i = 0; i < n; i++) {
    let acc = 0;
    const segs: Column["segs"] = [];
    for (let s = 0; s < series.length; s++) {
      const v = series[s]![i] ?? 0;
      if (v <= 0) continue;
      const h = Math.max((v / max) * ph, 1);
      const top = box.t + ph - ((acc + v) / max) * ph;
      segs.push({ y: Math.min(top, box.t + ph - h), h, v, s });
      acc += v;
    }
    out.push({ x: box.l + i * slot + gap / 2, w: Math.max(slot - gap, 1), segs, total: acc });
  }
  return out;
}

/** The path of a line through values (null = no data: the line breaks). */
export function linePath(values: (number | null)[], max: number, box: Box): string {
  const n = values.length;
  const slot = plotW(box) / Math.max(n, 1);
  let d = "";
  let pen = false;
  values.forEach((v, i) => {
    if (v === null || !Number.isFinite(v)) {
      pen = false;
      return;
    }
    const x = box.l + i * slot + slot / 2;
    const y = box.t + plotH(box) - (Math.min(v, max) / max) * plotH(box);
    d += `${pen ? "L" : "M"}${Math.round(x * 10) / 10} ${Math.round(y * 10) / 10}`;
    pen = true;
  });
  return d;
}

/** The share of each part in 0..1; all zero for an empty total. */
export function shares(parts: number[]): number[] {
  const t = parts.reduce((a, b) => a + b, 0);
  return parts.map((p) => (t > 0 ? p / t : 0));
}
