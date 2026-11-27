// Live AGE cells. The Table API sends ages as text computed when the row was
// listed ("38s", "8m50s", "3d2h"); k9s keeps them ticking. We add the time
// since the row arrived and format it the way the API server does.

import { parseAge } from "./sort";

/** Columns whose cells are ages. */
export const AGE_COLS = new Set(["AGE", "LAST SEEN"]);

/** k8s.io/apimachinery/pkg/util/duration.HumanDuration, for seconds. */
export function humanDuration(sec: number): string {
  const s = Math.floor(sec);
  if (s < 0) return "0s";
  if (s < 120) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 10) return s % 60 === 0 ? `${m}m` : `${m}m${s % 60}s`;
  if (m < 180) return `${m}m`;
  const h = Math.floor(s / 3600);
  if (h < 8) return m % 60 === 0 ? `${h}h` : `${h}h${m % 60}m`;
  if (h < 48) return `${h}h`;
  if (h < 24 * 8) return h % 24 === 0 ? `${Math.floor(h / 24)}d` : `${Math.floor(h / 24)}d${h % 24}h`;
  if (h < 24 * 365 * 2) return `${Math.floor(h / 24)}d`;
  const d = Math.floor(h / 24);
  if (h < 24 * 365 * 8) return d % 365 === 0 ? `${Math.floor(d / 365)}y` : `${Math.floor(d / 365)}y${d % 365}d`;
  return `${Math.floor(d / 365)}y`;
}

/** The age text now, given the text and when it was received. Unknown forms are returned as is. */
export function liveAge(text: string, receivedAt: number, now: number): string {
  const base = parseAge(text);
  if (!Number.isFinite(base)) return text;
  const elapsed = Math.max(0, Math.floor((now - receivedAt) / 1000));
  return elapsed === 0 ? text : humanDuration(base + elapsed);
}
