// Namespace hotkeys: <0> all, <1> default, <2>-<9> most recently used.
// Only namespace names are persisted (localStorage); nothing sensitive.

import { createSignal } from "solid-js";
import { isNamespace } from "./names";

const KEY = "k9w.recentNamespaces";
const MAX = 8;

function load(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(KEY) ?? "[]") as unknown;
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string" && isNamespace(x) && x !== "default").slice(0, MAX) : [];
  } catch {
    return [];
  }
}

const [recent, setRecent] = createSignal<string[]>(typeof localStorage === "undefined" ? [] : load());

export function touchRecent(list: readonly string[], ns: string): string[] {
  if (!isNamespace(ns) || ns === "default") return [...list];
  return [ns, ...list.filter((x) => x !== ns)].slice(0, MAX);
}

export function useNamespace(ns: string) {
  const next = touchRecent(recent(), ns);
  if (next.join() === recent().join()) return;
  setRecent(next);
  try {
    localStorage.setItem(KEY, JSON.stringify(next));
  } catch {
    // storage disabled: keep in memory
  }
}

/** Index 0 = "" (all namespaces), 1 = default, then recents. */
export function favourites(): string[] {
  return ["", "default", ...recent()];
}
