// What an empty table says: a filter that hides every row, or nothing to list.

import { parseTableFilter } from "../filter";

export interface EmptyInput {
  /** The namespace of the list, when the cluster has no namespace of that name. */
  missingNs?: string;
  /** Rows before the filter. */
  total: number;
  /** The active filter text ("" when none). */
  filter: string;
  /** The title of the list, e.g. "HorizontalPodAutoscalers". */
  what: string;
  /** Where the list looks: "namespace team-a", "any namespace", "k9w-e2e/multi"; absent for cluster-scoped lists. */
  where?: string;
}

export interface EmptyText {
  text: string;
  /** A key that changes what is listed. */
  hint?: string;
}

export function emptyText(e: EmptyInput): EmptyText {
  if (e.missingNs && e.total === 0) return { text: `Namespace "${e.missingNs}" not found`, hint: "<0> lists all namespaces, :ns the ones that exist" };
  if (e.filter && e.total > 0) {
    return { text: `No match for /${e.filter} (${e.total} ${e.total === 1 ? "row" : "rows"} hidden)`, hint: "<esc> clears the filter" };
  }
  const where = e.where ? ` in ${e.where}` : "";
  // The server applied a label filter: no row arrived at all.
  if (e.total === 0 && parseTableFilter(e.filter)?.kind === "label") return { text: `No ${e.what} match /${e.filter}${where}`, hint: "<esc> clears the filter" };
  return { text: `No ${e.what}${where}` };
}

/** "where" for a list scope as the frame title shows it: "all", a namespace, or another scope. */
export function whereOf(scope: string | undefined, namespaced: boolean): string | undefined {
  if (scope === undefined || scope === "") return undefined;
  if (scope === "all") return "any namespace";
  return namespaced && !scope.includes("/") ? `namespace ${scope}` : scope;
}
