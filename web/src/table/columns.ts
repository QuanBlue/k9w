// Which columns a table shows: the server's priority, the Events additions, and
// what stays on a narrow screen. Column indexes in, column indexes out.

import type { Col } from "../ws/protocol";
import { GAP_CH } from "./layout";

const upper = (c: Col | undefined) => c?.name.toUpperCase() ?? "";

/** The Table of core or events.k8s.io events. */
export function isEventTable(cols: readonly Col[]): boolean {
  const names = new Set(cols.map(upper));
  return ["LAST SEEN", "REASON", "OBJECT", "MESSAGE"].every((n) => names.has(n));
}

/** Priority 0 columns, or all in wide mode. Events also show COUNT, before MESSAGE. */
export function defaultCols(cols: readonly Col[], wide: boolean): number[] {
  const shown = cols.flatMap((c, i) => (wide || c.priority === 0 ? [i] : []));
  if (wide || !isEventTable(cols)) return shown;
  const count = cols.findIndex((c) => upper(c) === "COUNT");
  if (count < 0 || shown.includes(count)) return shown;
  shown.splice(
    shown.findIndex((i) => upper(cols[i]) === "MESSAGE"),
    0,
    count,
  );
  return shown;
}

/** A frame narrower than this (characters) drops columns instead of scrolling. */
export const NARROW_CH = 90;

/** What stays on a narrow screen, most wanted first; other names follow in table order. */
const RANK = ["NAME", "OBJECT", "STATUS", "PHASE", "STATE", "READY", "REASON", "TYPE", "MESSAGE", "NAMESPACE", "RESTARTS", "AGE", "LAST SEEN", "COUNT"];
/** Never dropped. */
const KEEP = new Set(["NAME", "STATUS", "READY"]);
const KEEP_CH = 24;
const MESSAGE_CH = 20;

/**
 * The columns of shown that fit a narrow frame of roomCh characters. A wide
 * enough (or not yet measured) frame keeps them all.
 */
export function narrowCols(cols: readonly Col[], shown: number[], widths: readonly number[], roomCh: number): number[] {
  const width = (i: number) => widths[i] ?? 0;
  if (roomCh <= 0 || roomCh >= NARROW_CH || shown.reduce((a, i) => a + width(i) + GAP_CH, 0) <= roomCh) return shown;
  const names = shown.map((i) => upper(cols[i]));
  const must = shown.filter((_, at) => KEEP.has(names[at]!) || (at === 0 && !names.includes("NAME")));
  const rank = (i: number) => {
    const r = RANK.indexOf(upper(cols[i]));
    return r < 0 ? RANK.length : r;
  };
  const keep = new Set(must);
  let used = must.reduce((a, i) => a + Math.min(width(i), KEEP_CH) + GAP_CH, 0);
  for (const i of shown.filter((i) => !keep.has(i)).sort((a, b) => rank(a) - rank(b) || a - b)) {
    const cost = (upper(cols[i]) === "MESSAGE" ? Math.min(width(i), MESSAGE_CH) : width(i)) + GAP_CH;
    if (used + cost > roomCh) continue;
    used += cost;
    keep.add(i);
  }
  return shown.filter((i) => keep.has(i));
}
