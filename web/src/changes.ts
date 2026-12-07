// The change history of an object (docs/api.md appendix M): the requests, and how the versions
// read in the table.

import { request } from "./api";
import { visible } from "./text/visible";
import type { Col, Row } from "./ws/protocol";

export interface ObjectVersion {
  id: string;
  time: string;
  /** The k9w account; "": changed outside k9w. */
  user: string;
  /** The field manager Kubernetes noted, a hint for a change made outside k9w. */
  manager?: string;
  /** The k9w action: apply, scale, restore... */
  via?: string;
  /** The oldest known state: nobody's change. */
  baseline?: boolean;
  changes: string[];
  hash: string;
  /** "" when the object was too large to keep. */
  yaml: string;
}

export interface ObjectHistory {
  recording: boolean;
  reason?: "disabled" | "remote" | "own";
  watch?: "ok" | "starting" | "forbidden" | "unavailable";
  restorable: boolean;
  current?: { hash: string; yaml: string };
  versions: ObjectVersion[];
}

export const getHistory = (path: string, o: { background?: boolean } = {}) => request<ObjectHistory>(`/api/history/${path}`, o);

export const restoreVersion = (path: string, version: string, current: string) =>
  request<Record<string, never>>(`/api/restore/${path}`, { method: "POST", body: { version, current } });

export const CHANGE_COLS: Col[] = ["TIME", "AUTHOR", "CHANGE"].map((name) => ({ name, priority: 0 }));

export function authorText(v: Pick<ObjectVersion, "user" | "via" | "manager" | "baseline">): string {
  if (v.baseline) return "-";
  if (v.user) return v.via ? `${v.user} (${v.via})` : v.user;
  return v.manager ? `outside k9w (${v.manager})` : "outside k9w";
}

export function changeText(v: Pick<ObjectVersion, "changes" | "baseline">): string {
  if (v.baseline) return "oldest known state";
  return v.changes.join(", ") || "changed";
}

const two = (n: number) => String(n).padStart(2, "0");

/** Local time, in a form that sorts as text. */
export function timeText(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}`;
}

export function changeRows(ns: string, versions: readonly ObjectVersion[]): Row[] {
  return versions.map((v) => ({ uid: v.id, ns, name: v.id, cells: [timeText(v.time), visible(authorText(v)), visible(changeText(v))] }));
}

/** What the view says above the table, or null when everything is recorded. */
export function historyNote(h: ObjectHistory, resource: string): string | null {
  if (!h.recording) {
    switch (h.reason) {
      case "disabled":
        return "object history is turned off on this server";
      case "remote":
        return "history is recorded for the cluster k9w runs in only, not for this one";
      case "own":
        return "k9w's own objects have no history";
      default:
        return "nothing is recorded for this object";
    }
  }
  if (h.watch === "forbidden") return `history of ${resource} is not recorded: k9w may not watch it (changes made through k9w still are)`;
  if (h.watch === "unavailable") return `changes of ${resource} made outside k9w are not seen: k9w cannot watch them right now`;
  return null;
}
