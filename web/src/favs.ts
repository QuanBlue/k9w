// Namespace hotkeys: <0> all, <1> default, <2>-<9> most recently used, per cluster.
// Only namespace names are persisted (localStorage); nothing sensitive.

import { createSignal } from "solid-js";
import { DEFAULT_CLUSTER } from "./cluster";
import { isNamespace } from "./names";

const KEY = "k9w.recentNamespaces";
const MAX = 8;

// The cluster the recents belong to: another cluster has other namespaces.
let cluster = DEFAULT_CLUSTER;
/** The storage key of a cluster's recents; the primary cluster keeps the old key. */
export const recentKey = (c: string): string => (c === DEFAULT_CLUSTER ? KEY : `${KEY}.${c}`);

function load(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(recentKey(cluster)) ?? "[]") as unknown;
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string" && isNamespace(x) && x !== "default").slice(0, MAX) : [];
  } catch {
    return [];
  }
}

const [recent, setRecent] = createSignal<string[]>(typeof localStorage === "undefined" ? [] : load());

/** The page switched to cluster c: its own recents from now on. */
export function setRecentCluster(c: string) {
  if (c === cluster) return;
  cluster = c;
  setRecent(typeof localStorage === "undefined" ? [] : load());
}

export function touchRecent(list: readonly string[], ns: string): string[] {
  if (!isNamespace(ns) || ns === "default") return [...list];
  return [ns, ...list.filter((x) => x !== ns)].slice(0, MAX);
}

export function useNamespace(ns: string) {
  const next = touchRecent(recent(), ns);
  if (next.join() === recent().join()) return;
  setRecent(next);
  try {
    localStorage.setItem(recentKey(cluster), JSON.stringify(next));
  } catch {
    // storage disabled: keep in memory
  }
}

/** Sign-out, or another account on this browser. */
export function forgetRecent() {
  setRecent([]);
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const k = localStorage.key(i);
      if (k === KEY || k?.startsWith(`${KEY}.`)) localStorage.removeItem(k);
    }
  } catch {
    // storage disabled: nothing was kept
  }
}

// The namespaces a user whose roles are all namespace-scoped is limited to; null: no limit. The
// server refuses the others anyway (the cluster's RBAC does), this only keeps them out of the lists.
const [limit, setLimit] = createSignal<string[] | null>(null);
export const namespaceLimit = limit;
export const setNamespaceLimit = (ns: string[] | null): void => {
  const cur = limit();
  if (cur === ns || (cur && ns && cur.join() === ns.join())) return;
  setLimit(ns);
};

/** Index 0 = "" (all namespaces), 1 = default, then recents; for a limited user only its namespaces. */
export function favourites(): string[] {
  const lim = limit();
  if (!lim) return ["", "default", ...recent()];
  return [...new Set([...lim, ...recent().filter((n) => lim.includes(n))])];
}
