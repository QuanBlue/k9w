// Log range presets (k9s keys 0-6) and the text for mark, copy and save.

import type { LogBuffer } from "./buffer";

export interface Preset {
  label: string;
  /** What the flash line says when it is chosen. */
  says: string;
  tailLines?: number;
  sinceSeconds?: number;
  /** From the start of the log; the stream stops once the buffer is full. */
  head?: boolean;
}

export const TAIL_LINES = 200;

export const PRESETS: readonly Preset[] = [
  { label: "tail", says: `last ${TAIL_LINES} lines`, tailLines: TAIL_LINES },
  { label: "head", says: "from the start", head: true },
  { label: "1m", says: "since 1m", sinceSeconds: 60 },
  { label: "5m", says: "since 5m", sinceSeconds: 300 },
  { label: "15m", says: "since 15m", sinceSeconds: 900 },
  { label: "30m", says: "since 30m", sinceSeconds: 1800 },
  { label: "1h", says: "since 1h", sinceSeconds: 3600 },
];

/** The range part of a logs request. */
export function rangeOf(p: Preset): { tailLines?: number; sinceSeconds?: number } {
  if (p.tailLines !== undefined) return { tailLines: p.tailLines };
  if (p.sinceSeconds !== undefined) return { sinceSeconds: p.sinceSeconds };
  return {};
}

/** How many of n new lines a head stream may still take, given what it already holds. */
export function headRoom(held: number, cap: number, n: number): number {
  return Math.max(0, Math.min(n, cap - held));
}

const pad = (n: number) => String(n).padStart(2, "0");
const hms = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;

/** The separator "m" inserts (what a copy or save holds; the view draws it as a full-width rule). */
export function markLine(d: Date): string {
  return `── mark ${hms(d)} ──`;
}

/** The label of a separator line ("── stream ended ──" gives "stream ended"), or undefined for any other line. */
export function ruleLabel(text: string): string | undefined {
  const m = /^─{1,}\s(.+?)\s─{1,}$/.exec(text);
  return m ? m[1] : undefined;
}

/** The visible (filtered) lines as text, with timestamps and "pod/container" tags when they are shown. */
export function linesText(buf: Pick<LogBuffer, "length" | "at">, withTs: boolean, withTags = false): string {
  const out: string[] = [];
  for (let i = 0; i < buf.length; i++) {
    const l = buf.at(i)!;
    const tag = withTags && l.tag ? `${l.tag.text} ` : "";
    out.push(tag + (withTs && l.ts ? `${l.ts} ${l.text}` : l.text));
  }
  return out.length ? out.join("\n") + "\n" : "";
}

/** "<pod>-<container>-20261128-153000.log" */
export function saveName(pod: string, container: string, d: Date): string {
  const stamp = `${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}${pad(d.getSeconds())}`;
  const safe = (s: string) => s.replace(/[^\w.-]+/g, "_");
  return `${[pod, container].filter(Boolean).map(safe).join("-")}-${stamp}.log`;
}
