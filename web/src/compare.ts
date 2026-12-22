// The object picked for a YAML comparison (shift-y on one row, then shift-y on
// another): kept in the page's memory only, like the marks of a list — it does
// not travel to another tab, person or cluster.

import { createSignal } from "solid-js";

export interface ComparePick {
  /** The object as `group/version/resource/ns/name` with "_" placeholders, not URL-encoded. */
  path: string;
  /** What to call it in messages, as rowText() says it: `Kind ns/name`. */
  label: string;
  /** The cluster the object was picked in; a comparison stays inside one cluster. */
  cluster: string;
}

const [pick, setPick] = createSignal<ComparePick | null>(null);

export const comparePick = pick;
export const pickForCompare = (p: ComparePick) => setPick(p);
export const clearCompare = () => setPick(null);
