// Bulk actions on marked rows (k9s: space marks, then ctrl-d, ctrl-k, r, s...).
// There is no bulk request: every row is the ordinary single write, so it passes
// the same server gates and gets its own audit line. This file decides which
// actions a list offers, what the confirm dialog says and asks, and runs the rows
// one after the other.

import { ApiError } from "./api";
import { isNodeRes, isPodRes, isRestartable, isScalable, writeErrorText } from "./writes";

export type BulkAction = "delete" | "kill" | "restart" | "scale" | "cordon" | "uncordon";

export interface BulkRow {
  /** The table's key of the row, to unmark it. */
  key: string;
  ns: string;
  name: string;
}

type Res = { group: string; resource: string; scalable?: boolean };

/** The write keys that mean something else than "one row" and are not offered for marks. */
export const SINGLE_ONLY = new Set(["drain", "setImage", "trigger", "suspend"]);

export function isBulkAction(a: string, r: Res): a is BulkAction {
  switch (a) {
    case "delete":
      return true;
    case "kill":
      return isPodRes(r);
    case "restart":
      return isRestartable(r);
    case "scale":
      return isScalable(r);
    case "cordon":
    case "uncordon":
      return isNodeRes(r);
    default:
      return false;
  }
}

export const VERBS: Record<BulkAction, { title: string; done: string }> = {
  delete: { title: "Delete", done: "deleted" },
  kill: { title: "Kill", done: "killed" },
  restart: { title: "Restart", done: "restarted" },
  scale: { title: "Scale", done: "scaled" },
  cordon: { title: "Cordon", done: "cordoned" },
  uncordon: { title: "Uncordon", done: "uncordoned" },
};

/** The namespaces the rows are in. A Namespace object stands for its namespace; "" is cluster-scoped. */
export function namespaceCounts(rows: readonly BulkRow[], r: Res): [string, number][] {
  const isNs = r.group === "" && r.resource === "namespaces";
  const m = new Map<string, number>();
  for (const row of rows) {
    const ns = isNs ? row.name : row.ns;
    m.set(ns, (m.get(ns) ?? 0) + 1);
  }
  return [...m].sort((a, b) => a[0].localeCompare(b[0]));
}

export function isSystemNamespace(ns: string): boolean {
  return ns.startsWith("kube-") || ns === "openshift" || ns.startsWith("openshift-");
}

/** The namespaces among the rows' that need extra care: the cluster's own and the protected ones. */
export function riskyNamespaces(rows: readonly BulkRow[], r: Res, protectedNs: readonly string[] = []): string[] {
  return namespaceCounts(rows, r)
    .map(([ns]) => ns)
    .filter((ns) => ns !== "" && (isSystemNamespace(ns) || protectedNs.includes(ns)));
}

/** More rows than this ask for the typed count even for a mild action. */
export const BULK_TYPED_OVER = 5;

/** What must be typed to confirm (the number of objects), or undefined when a click is enough.
 * Delete and kill always ask, as the single-object dialogs ask for the name. */
export function confirmWord(action: BulkAction, rows: readonly BulkRow[], r: Res, protectedNs: readonly string[] = []): string | undefined {
  const typed = action === "delete" || action === "kill" || rows.length > BULK_TYPED_OVER || riskyNamespaces(rows, r, protectedNs).length > 0;
  return typed ? String(rows.length) : undefined;
}

export type BulkStatus = "pending" | "running" | "done" | "failed" | "unknown" | "skipped";

export interface BulkResult {
  status: BulkStatus;
  message?: string;
}

export interface RunBulkOptions {
  action: BulkAction;
  rows: readonly BulkRow[];
  /** The single write of one row (already wrapped in the step-up retry). */
  run(row: BulkRow): Promise<unknown>;
  onResult(row: BulkRow, result: BulkResult): void;
  /** True once the person stopped the batch: the rows left are skipped. */
  stopped(): boolean;
}

/** A failure that would hit every later row the same way: stop there. */
function stopsAll(e: unknown): boolean {
  return e instanceof ApiError && e.status === 401;
}

/** Writes the rows one after the other; one failing row does not stop the others. */
export async function runBulk(o: RunBulkOptions): Promise<void> {
  let why: string | undefined;
  for (const row of o.rows) {
    if (why === undefined && o.stopped()) why = "stopped";
    if (why !== undefined) {
      o.onResult(row, { status: "skipped", message: why });
      continue;
    }
    o.onResult(row, { status: "running" });
    try {
      await o.run(row);
      o.onResult(row, { status: "done" });
    } catch (e) {
      const unknown = e instanceof ApiError && e.code === "outcome_unknown";
      o.onResult(row, { status: unknown ? "unknown" : "failed", message: writeErrorText(VERBS[o.action].title.toLowerCase(), e) });
      if (stopsAll(e)) why = "not sent: the sign-in or two-factor check did not pass";
    }
  }
}

/** The line under the results, and in the status line. */
export function summary(action: BulkAction, results: readonly BulkResult[]): { ok: boolean; text: string } {
  const n = (s: BulkStatus) => results.filter((r) => r.status === s).length;
  const parts = [`${n("done")} of ${results.length} ${VERBS[action].done}`];
  if (n("failed")) parts.push(`${n("failed")} failed`);
  if (n("unknown")) parts.push(`${n("unknown")} unknown`);
  if (n("skipped")) parts.push(`${n("skipped")} skipped`);
  return { ok: n("done") === results.length, text: parts.join(", ") };
}
