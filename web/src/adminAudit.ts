// The audit log section: query building, table rows, merging a refreshed first page.

import type { AuditEvent, AuditPage, AuditQuery } from "./api";
import { formatYMDHMS } from "./timezone";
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
  { name: "DETAIL", priority: 1 },
];

export const AUDIT_PAGE = 200;

/** A filter another section asks the audit log to open with. */
export interface AuditPreset {
  user?: string;
  ip?: string;
  /**
   * A time window, RFC 3339: events at or after `after` and strictly before `before`. Statistics
   * hands over the range it counted, so that the log shows the events of the card clicked.
   */
  after?: string;
  before?: string;
}

/** The window of a Statistics range (unix seconds, `to` exclusive) as an audit preset. */
export function auditWindow(from: number, to: number): Pick<AuditPreset, "after" | "before"> {
  const iso = (s: number) => new Date(s * 1000).toISOString();
  return from > 0 && to > from ? { after: iso(from), before: iso(to) } : {};
}

/** The upper bound of a page: the cursor (older than the last event loaded), else the window's end. */
export function pageBefore(cursor: string | undefined, windowEnd: string): string | undefined {
  if (!cursor) return windowEnd || undefined;
  if (!windowEnd) return cursor;
  return Date.parse(cursor) < Date.parse(windowEnd) ? cursor : windowEnd;
}

let preset: AuditPreset | null = null;

export function presetAuditFilter(p: AuditPreset): void {
  preset = p;
}

/** The filter handed over, once. */
export function takeAuditPreset(): AuditPreset {
  const p = preset ?? {};
  preset = null;
  return p;
}

/** Query string of a request: only the filters that are set. */
export function auditQueryString(q: AuditQuery): string {
  const p = new URLSearchParams();
  p.set("limit", String(q.limit ?? AUDIT_PAGE));
  if (q.before) p.set("before", q.before);
  if (q.after) p.set("after", q.after);
  for (const k of ["user", "action", "outcome", "ip", "q"] as const) {
    const v = q[k];
    if (v) p.set(k, v);
  }
  return p.toString();
}

/** Formatted "YYYY-MM-DD HH:MM:SS" in the configured server timezone (or browser local); the text as it came when it is not a date. */
export function shortTime(iso: string): string {
  return formatYMDHMS(iso, undefined, iso);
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
    cells: [shortTime(e.time), e.user, e.action, e.resource, e.namespace ?? "", e.name ?? "", e.outcome, e.sourceIP ?? "", e.detail ?? ""],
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
 * file on a volume), what it covers, and where the whole log is. Null for the file of local
 * mode, which is the whole log.
 */
export function auditSourceNote(page: Pick<AuditPage, "source" | "since" | "cluster" | "webhook" | "replica" | "replicas"> | null | undefined): string | null {
  if (!page) return null;
  const replicas = page.replicas ?? 1;
  const stdout =
    replicas > 1
      ? "the stdout of the pods (kubectl -n <namespace> logs -l app.kubernetes.io/name=k9w --prefix)"
      : "the pod's stdout (kubectl -n <namespace> logs deploy/k9w)";
  const full = page.webhook ? `The full log goes to the webhook at ${page.webhook} and to ${stdout}.` : `The full log is ${stdout}.`;
  if (page.source === "memory") {
    const since = page.since ? ` (${shortTime(page.since)})` : "";
    const what =
      replicas > 1
        ? `Recent events of this replica only (${page.replica}, 1 of ${replicas}) since it started${since}`
        : `Events since this pod started${since}`;
    return `${what}: the latest ${AUDIT_MEMORY_NOTE_LIMIT} are kept in memory and a restart clears them. ${full}`;
  }
  if (page.source !== "file" || !page.cluster) return null;
  return `Read from the audit file on k9w's volume; old events rotate out. ${full}`;
}

/** Where the reads are while k9w records them (Me.auditReads): not in this list. */
export function auditReadsNote(reads: string | undefined, webhook: string | undefined): string {
  if (!reads) return "";
  return `Reads (object_read) are not in this list: they go to standard output${webhook ? " and the webhook" : ""} only.`;
}

/** The size of the pod's memory log, as the note says it (the server's audit.RingSize). */
const AUDIT_MEMORY_NOTE_LIMIT = 5000;

/** The next value of a picker: "" (all), then each option, then all again; backwards with dir -1. */
export function cycle(options: readonly string[], cur: string, dir: 1 | -1 = 1): string {
  const all = ["", ...options];
  const i = Math.max(all.indexOf(cur), 0);
  return all[(i + dir + all.length) % all.length]!;
}
