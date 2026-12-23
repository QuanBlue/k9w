// The address of a tab of Admin > Statistics, carried in the query of /ns/_/admin/stats so that Back,
// a reload and a shared link work: ?tab=users[&user=<name>] or ?tab=refused[&user=&type=&cluster=&channel=&q=].
// No tab is the Overview. The router only carries the query; it is read here, in the chunk of the console.

import { adminRoute } from "./admin";
import type { Route } from "./router";

export type StatsTab = "overview" | "users" | "refused";

export interface StatsAddr {
  tab: "users" | "refused";
  /** On "users" the user whose page is open; on "refused" a filter. */
  user?: string;
  type?: string;
  cluster?: string;
  channel?: string;
  q?: string;
}

const CONTROL = /[\u0000-\u001f\u007f]/;
const WORD = /^[a-z0-9_]{1,40}$/;
const FIELDS = ["user", "type", "cluster", "channel", "q"] as const;
export const MAX_SEARCH = 200;

const valid = (k: (typeof FIELDS)[number], v: string): boolean => {
  if (CONTROL.test(v)) return false;
  if (k === "type" || k === "channel") return WORD.test(v);
  return v.length <= (k === "q" ? MAX_SEARCH : 253);
};

/** The tab a query names; undefined (the Overview) for none. A value the page cannot mean is dropped. */
export function parseStatsAddr(search: string): StatsAddr | undefined {
  const p = new URLSearchParams(search);
  const tab = p.get("tab");
  if (tab !== "users" && tab !== "refused") return undefined;
  const out: StatsAddr = { tab };
  for (const k of tab === "users" ? (["user"] as const) : FIELDS) {
    const v = p.get(k);
    if (v && valid(k, v)) out[k] = v;
  }
  return out;
}

/** The route of a tab or a user page; without an argument the Overview. The fields go in a fixed order. */
export function statsRoute(a?: StatsAddr): Route {
  if (!a) return adminRoute("stats");
  const q = new URLSearchParams({ tab: a.tab });
  for (const k of a.tab === "users" ? (["user"] as const) : FIELDS) if (a[k]) q.set(k, a[k]!);
  return { ...adminRoute("stats"), stats: q.toString() };
}
