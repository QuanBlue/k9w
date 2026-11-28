// Helm releases (docs/api.md appendix E): the virtual "helm" resource, the history
// table, and the texts the views use. Values are as sensitive as Secrets.

import type { Features, HelmRevision } from "./api";
import type { Action } from "./keys";
import type { Col, Row } from "./ws/protocol";

/** Group of the virtual resource the server adds to discovery. */
export const HELM_GROUP = "helm.w9s.io";

export const isHelmRes = (r: { group: string }) => r.group === HELM_GROUP;

export const HISTORY_COLS: Col[] = ["REVISION", "UPDATED", "STATUS", "CHART", "APP VERSION", "DESCRIPTION"].map((name) => ({ name, priority: 0 }));

const pad = (n: number) => String(n).padStart(2, "0");

/** "2026-11-28 16:02:11" in the browser's time zone; "<unknown>" when the server has no time. */
export function formatUpdated(iso: string): string {
  const d = new Date(iso);
  if (!iso || Number.isNaN(d.getTime())) return "<unknown>";
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

/** Table rows of a release's history: the row name is the revision number. */
export function historyRows(ns: string, revs: readonly HelmRevision[]): Row[] {
  return revs.map((r) => ({
    uid: String(r.revision),
    ns,
    name: String(r.revision),
    cells: [r.revision, formatUpdated(r.updated), r.status, r.chart, r.appVersion, r.description],
  }));
}

/** Key for the "armed" reveal of a release's values (see writes.ts armReveal). */
export const valuesKey = (ns: string, name: string) => `helm-values:${ns}/${name}`;

/** The newest revision number, or 0 for an empty history. */
export function latestRevision(revs: readonly HelmRevision[]): number {
  return revs.reduce((m, r) => Math.max(m, r.revision), 0);
}

/** Frame title and indicator text of a values view. */
export function valuesTitle(all: boolean): string {
  return all ? "Values (all)" : "Values";
}

/** Helm actions this server refuses: left out of the hints, marked in the help. */
export function helmHidden(f: Features): Action[] {
  const out: Action[] = [];
  if (!f.secretReveal) out.push("values");
  if (f.readOnly) out.push("delete", "rollback");
  return out;
}
