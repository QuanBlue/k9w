// The audit log section: query building, table rows, merging a refreshed first page.

import type { AuditEvent, AuditPage, AuditQuery } from "./api";
import type { Col, Row } from "./ws/protocol";

export const AUDIT_COLS: Col[] = [
  { name: "TIME", priority: 0 },
  { name: "USER", priority: 0 },
  { name: "ACTION", priority: 0 },
  { name: "RESOURCE", priority: 0 },
  { name: "NAMESPACE", priority: 0 },
  { name: "NAME", priority: 0 },
  { name: "OUTCOME", priority: 0 },
  { name: "SOURCE", priority: 1 },
];

export const AUDIT_PAGE = 200;

/** Query string of a request: only the filters that are set. */
export function auditQueryString(q: AuditQuery): string {
  const p = new URLSearchParams();
  p.set("limit", String(q.limit ?? AUDIT_PAGE));
  if (q.before) p.set("before", q.before);
  for (const k of ["user", "action", "outcome", "q"] as const) {
    const v = q[k];
    if (v) p.set(k, v);
  }
  return p.toString();
}

const pad = (n: number) => String(n).padStart(2, "0");

/** Local "MM-DD HH:MM:SS"; the text as it came when it is not a date. */
export function shortTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

/**
 * One row per event, in the order given (newest first). The row name is the position,
 * which keeps the table's own order the server's; the cursor follows the event, see eventKey.
 */
export function auditRows(events: readonly AuditEvent[]): Row[] {
  return events.map((e, i) => ({
    uid: String(i),
    ns: "",
    name: String(i),
    cells: [shortTime(e.time), e.user, e.action, e.resource, e.namespace ?? "", e.name ?? "", e.outcome, e.sourceIP ?? ""],
  }));
}

/** What identifies an event across refreshes. */
export const eventKey = (e: AuditEvent): string => [e.time, e.user, e.action, e.resource, e.namespace, e.name, e.outcome].join("\u0000");

/** Colour class of an OUTCOME cell: success green, denied and failure red, anything else amber. */
export function outcomeClass(outcome: string): "oc-ok" | "oc-err" | "oc-warn" {
  if (outcome === "success") return "oc-ok";
  if (outcome === "denied" || outcome === "failure") return "oc-err";
  return "oc-warn";
}

const ms = (iso: string) => Date.parse(iso);

/**
 * A refreshed first page over what is loaded: the fetched events, then the loaded ones that
 * are older than the oldest fetched. `more` says whether anything older than the result exists.
 */
export function mergeHead(loaded: readonly AuditEvent[], loadedMore: boolean, fetched: readonly AuditEvent[], fetchedMore: boolean): { events: AuditEvent[]; more: boolean } {
  const last = fetched[fetched.length - 1];
  if (!fetchedMore || !last) return { events: [...fetched], more: fetchedMore };
  const edge = ms(last.time);
  const rest = loaded.filter((e) => ms(e.time) < edge);
  return rest.length === 0 ? { events: [...fetched], more: fetchedMore } : { events: [...fetched, ...rest], more: loadedMore };
}

/**
 * The note above the log in a cluster: which source it shows (this pod's memory, or the audit
 * files on a volume), what it covers, and where the whole log is. Null for the file of local
 * mode, which is the whole log.
 */
export function auditSourceNote(page: Pick<AuditPage, "source" | "since" | "files" | "replica" | "replicas"> | null | undefined): string | null {
  if (!page) return null;
  const replicas = page.replicas ?? 1;
  const full =
    replicas > 1
      ? "The full log is the stdout of the pods: kubectl -n <namespace> logs -l app.kubernetes.io/name=k9w --prefix"
      : "The full log is the pod's stdout: kubectl -n <namespace> logs deploy/k9w";
  if (page.source === "memory") {
    const since = page.since ? shortTime(page.since) : "";
    const what = replicas > 1 ? `Events of one replica only (${page.replica}, 1 of ${replicas}) since it started` : "Events since this pod started";
    return `${what}${since ? ` (${since})` : ""}: the latest ${AUDIT_MEMORY_NOTE_LIMIT} are kept in memory and a restart clears them. ${full}`;
  }
  // The server counts the files only in a cluster.
  if (page.source !== "file" || page.files === undefined) return null;
  const files = `${page.files} audit file${page.files === 1 ? "" : "s"}`;
  const what =
    replicas > 1
      ? `Read from ${files} on the volume of ${page.replica}, merged by time: only replicas that write to this volume are in it (${replicas} replicas).`
      : `Read from ${files} on k9w's volume; old events rotate out.`;
  return `${what} ${full}`;
}

/** The size of the pod's memory log, as the note says it (the server's audit.RingSize). */
const AUDIT_MEMORY_NOTE_LIMIT = 5000;

/** The next value of a picker: "" (all), then each option, then all again; backwards with dir -1. */
export function cycle(options: readonly string[], cur: string, dir: 1 | -1 = 1): string {
  const all = ["", ...options];
  const i = Math.max(all.indexOf(cur), 0);
  return all[(i + dir + all.length) % all.length]!;
}
