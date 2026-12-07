// Whole-row state colouring, as k9s does: healthy, pending/in progress,
// error/failed, completed (dimmed), terminating.

import { cellText, type Col } from "../ws/protocol";

const ERROR = /err|backoff|fail|oomkilled|evicted|unknown|invalid|lost|deadline|notready|unhealthy|unreachable|^false$|^under\b/i;
const OK = /^(running|active|bound|ready|available|true|healthy|established|complete|deployed|ok)$/i;
const DONE = /^(completed|succeeded|released|superseded|uninstalled)$|^collecting data /i;

export type RowState = "st-ok" | "st-warn" | "st-err" | "st-done" | "st-term";

export function statusClass(text: string): RowState {
  if (ERROR.test(text)) return "st-err";
  if (text === "Terminating") return "st-term";
  if (OK.test(text)) return "st-ok";
  if (DONE.test(text)) return "st-done";
  if (/schedulingdisabled/i.test(text)) return "st-warn";
  return "st-warn"; // Pending, ContainerCreating, Init:0/1, PodInitializing...
}

/** Column indexes the row state is derived from, computed once per cols frame. */
export interface StateCols {
  status: number;
  ready: number;
  type: number;
  completions: number;
}

export function stateCols(cols: readonly Col[]): StateCols {
  const at = (...names: string[]) => cols.findIndex((c) => names.includes(c.name.toUpperCase()));
  return { status: at("STATUS", "PHASE", "STATE"), ready: at("READY"), type: at("TYPE"), completions: at("COMPLETIONS") };
}

function ratio(s: string): [number, number] | null {
  const m = /^(\d+)\/(\d+)$/.exec(s.trim());
  return m ? [Number(m[1]), Number(m[2])] : null;
}

export function rowState(sc: StateCols, cells: readonly unknown[]): RowState {
  if (sc.status >= 0) {
    const s = cellText(cells[sc.status]);
    const st = statusClass(s);
    // A Running pod that is not fully ready is still in progress.
    if (st === "st-ok" && sc.ready >= 0) {
      const rt = cellText(cells[sc.ready]);
      const r = ratio(rt);
      if ((r && r[0] < r[1]) || rt === "false") return "st-warn";
    }
    return st;
  }
  if (sc.type >= 0 && cellText(cells[sc.type]) === "Warning") return "st-err";
  if (sc.completions >= 0) {
    const r = ratio(cellText(cells[sc.completions]));
    if (r) return r[0] >= r[1] ? "st-done" : "st-warn";
  }
  if (sc.ready >= 0) {
    const r = ratio(cellText(cells[sc.ready]));
    if (r && r[0] < r[1]) return "st-warn";
  }
  return "st-ok";
}
