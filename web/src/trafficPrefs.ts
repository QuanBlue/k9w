// How a person arranged the traffic map: graph or table, by namespace or by role, the namespaces hidden, and where
// panels and cards were dragged. Kept in this browser per base path, account and cluster (it names
// workloads, so the next account on a shared browser must not get it), not synced to the account.

import { BASE } from "./base";
import { isNamespace } from "./names";
import { isMoved, NOT_MOVED, type Moved } from "./trafficNsLayout";

export type GroupBy = "ns" | "role";
export interface TrafficPrefs {
  /** The graph unless the table was chosen. */
  view: "graph" | "table";
  by: GroupBy;
  hidden: string[];
  /** With one namespace open: also its calls to and from the others. */
  others: boolean;
  /** Per scope (all, one namespace, one focused object), the one changed last at the end. */
  moved: Record<string, Moved>;
}

const MAX_SCOPES = 20;
const MAX_HIDDEN = 500;

export const trafficPrefsKey = (user: string, cluster: string, base: string = BASE): string => `k9w.traffic:${base || "/"}:${user}:${cluster}`;

const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);

function places(v: unknown): Moved["groups"] {
  if (!isObj(v)) return {};
  const ok = (p: unknown): p is [number, number] => Array.isArray(p) && p.length === 2 && p.every((n) => typeof n === "number" && Math.abs(n) < 1e6);
  return Object.fromEntries(Object.entries(v).filter((e): e is [string, [number, number]] => ok(e[1])));
}

/** What was stored; anything that is not sane is left out. */
export function parseTrafficPrefs(raw: string | null): TrafficPrefs {
  let v: unknown;
  try {
    v = JSON.parse(raw ?? "null");
  } catch {
    v = null;
  }
  const o = isObj(v) ? v : {};
  const moved = isObj(o.moved) ? o.moved : {};
  return {
    view: o.view === "table" ? "table" : "graph",
    by: o.by === "role" ? "role" : "ns",
    hidden: Array.isArray(o.hidden) ? o.hidden.filter((n): n is string => typeof n === "string" && isNamespace(n)).slice(0, MAX_HIDDEN) : [],
    others: o.others === true,
    moved: Object.fromEntries(Object.entries(moved).map(([k, m]) => [k, isObj(m) ? { groups: places(m.groups), cards: places(m.cards) } : NOT_MOVED])),
  };
}

export function loadTrafficPrefs(key: string): TrafficPrefs {
  try {
    return parseTrafficPrefs(localStorage.getItem(key));
  } catch {
    return parseTrafficPrefs(null);
  }
}

export function saveTrafficPrefs(key: string, p: TrafficPrefs): void {
  try {
    localStorage.setItem(key, JSON.stringify(p));
  } catch {
    // storage full or blocked: it lasts until the page closes
  }
}

/** The preferences with the places of one scope replaced; the scopes changed longest ago go first. */
export function withMoved(p: TrafficPrefs, scope: string, m: Moved): TrafficPrefs {
  const rest = Object.entries(p.moved).filter(([k]) => k !== scope);
  return { ...p, moved: Object.fromEntries([...rest, ...(isMoved(m) ? [[scope, m] as const] : [])].slice(-MAX_SCOPES)) };
}
