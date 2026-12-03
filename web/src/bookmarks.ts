// Bookmarks: named views, kept in this browser only (localStorage, one list per origin, base
// path and account). A bookmark is nothing but a name and a k9w address, so opening one is the same as opening
// a link: the server and the cluster check it like any other. No server state, no object data.

import { BASE } from "./base";
import type { Col, Row } from "./ws/protocol";
import { ALL_NS, CLUSTER_NS, formatRoute, parseRoute, type Route } from "./router";

export const MAX_BOOKMARKS = 100;
export const MAX_NAME = 80;
/** Longer than any address of a view with a filter of the longest length. */
const MAX_PATH = 4000;
const CONTROL = /[\u0000-\u001f\u007f]/;

export interface Bookmark {
  id: string;
  name: string;
  /** The address of the view, without the base path. */
  path: string;
}

type Store = Pick<Storage, "getItem" | "setItem"> & Partial<Pick<Storage, "removeItem">>;

// Whose bookmarks these are: set before the app of a signed-in user is built (userState.ts).
let owner = "";
export const setBookmarkOwner = (user: string): void => {
  owner = user;
};

/** One list per base path and account. "" as the account: the list of releases that kept one per browser. */
export const storageKey = (base: string = BASE, user: string = owner) => `k9w.bookmarks:${base || "/"}${user ? `:${user}` : ""}`;

/** The route a stored address means, or null when it is not one k9w writes. */
export function routeOf(path: string): Route | null {
  if (path.length > MAX_PATH || !path.startsWith("/")) return null;
  const i = path.indexOf("?");
  const r = parseRoute(i < 0 ? path : path.slice(0, i), i < 0 ? "" : path.slice(i));
  return r && formatRoute(r) === path ? r : null;
}

/** A name as it is stored: trimmed, or null when it cannot be one. */
export function cleanName(name: string): string | null {
  const n = name.trim();
  return n && n.length <= MAX_NAME && !CONTROL.test(n) ? n : null;
}

/** The bookmarks of a stored value; whatever is not a valid bookmark is left out. */
export function parseStore(raw: string | null): Bookmark[] {
  let v: unknown;
  try {
    v = JSON.parse(raw ?? "null");
  } catch {
    return [];
  }
  const items = (v as { v?: unknown; items?: unknown } | null)?.v === 1 ? (v as { items?: unknown }).items : null;
  if (!Array.isArray(items)) return [];
  const out: Bookmark[] = [];
  const ids = new Set<string>();
  const paths = new Set<string>();
  for (const x of items as Partial<Bookmark>[]) {
    if (out.length >= MAX_BOOKMARKS) break;
    if (typeof x?.id !== "string" || typeof x.name !== "string" || typeof x.path !== "string") continue;
    const name = cleanName(x.name);
    if (!name || !x.id || x.id.length > 40 || ids.has(x.id) || paths.has(x.path) || !routeOf(x.path)) continue;
    ids.add(x.id);
    paths.add(x.path);
    out.push({ id: x.id, name, path: x.path });
  }
  return out;
}

function browserStore(): Store | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    return null; // storage disabled
  }
}

export function loadBookmarks(store: Store | null = browserStore(), base: string = BASE): Bookmark[] {
  try {
    if (!store) return [];
    let raw = store.getItem(storageKey(base));
    // The list older releases kept per browser goes to the first account that reads it.
    if (raw === null && owner && store.removeItem) {
      raw = store.getItem(storageKey(base, ""));
      if (raw !== null) {
        store.setItem(storageKey(base), raw);
        store.removeItem(storageKey(base, ""));
      }
    }
    return parseStore(raw);
  } catch {
    return [];
  }
}

/** false when this browser does not let k9w keep them. */
export function saveBookmarks(list: readonly Bookmark[], store: Store | null = browserStore(), base: string = BASE): boolean {
  try {
    if (!store) return false;
    store.setItem(storageKey(base), JSON.stringify({ v: 1, items: list }));
    return true;
  } catch {
    return false;
  }
}

export type Change = { list: Bookmark[] } | { error: string };

const newId = () => Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
const NAME_ERROR = `a bookmark needs a name of at most ${MAX_NAME} characters`;

/** Bookmarks an address. One that is bookmarked already gets the new name: an address is listed once. */
export function addBookmark(list: readonly Bookmark[], name: string, path: string, id: () => string = newId): Change {
  const n = cleanName(name);
  if (!n) return { error: NAME_ERROR };
  if (!routeOf(path)) return { error: "this view has no address that can be kept" };
  const old = list.find((b) => b.path === path);
  if (old) return renameBookmark(list, old.id, n);
  if (list.length >= MAX_BOOKMARKS) return { error: `there are ${MAX_BOOKMARKS} bookmarks already: delete one first (:bm)` };
  return { list: [...list, { id: id(), name: n, path }] };
}

export function renameBookmark(list: readonly Bookmark[], id: string, name: string): Change {
  const n = cleanName(name);
  if (!n) return { error: NAME_ERROR };
  if (!list.some((b) => b.id === id)) return { error: "this bookmark no longer exists" };
  return { list: list.map((b) => (b.id === id ? { ...b, name: n } : b)) };
}

export function removeBookmark(list: readonly Bookmark[], id: string): Bookmark[] {
  return list.filter((b) => b.id !== id);
}

// ---- how they read ----

export interface Described {
  cluster: string;
  ns: string;
  resource: string;
  filter: string;
  sort: string;
}

export function describeRoute(r: Route): Described {
  return {
    cluster: r.cluster ?? "default",
    ns: r.ns === ALL_NS ? "all" : r.ns === CLUSTER_NS ? "-" : r.ns,
    resource: [r.resource, r.name, r.view].filter(Boolean).join("/"),
    filter: r.filter ?? "",
    sort: r.sort ? (r.sort.startsWith("-") ? `${r.sort.slice(1)} desc` : r.sort) : "",
  };
}

/** What the name field starts with: "pods default /-l app=web". */
export function defaultName(r: Route): string {
  const d = describeRoute(r);
  const parts = [d.resource.replaceAll("/", " "), d.ns === "-" ? "" : d.ns, r.filter ? `/${r.filter}` : "", r.cluster ? `@${r.cluster}` : ""];
  return parts.filter(Boolean).join(" ").slice(0, MAX_NAME).trim();
}

export const BOOKMARK_COLS: Col[] = ["NAME", "CLUSTER", "NAMESPACE", "RESOURCE", "FILTER", "SORT"].map((name) => ({ name, priority: 0 }));

export function bookmarkRows(list: readonly Bookmark[]): Row[] {
  return list.flatMap((b) => {
    const r = routeOf(b.path);
    if (!r) return [];
    const d = describeRoute(r);
    return [{ uid: b.id, ns: "", name: b.name, cells: [b.name, d.cluster, d.ns, d.resource, d.filter, d.sort] }];
  });
}

/** The table diff that turns the rows of `before` into those of `after`. */
export function rowChanges(before: readonly Row[], after: readonly Row[]): { add: Row[]; upd: Row[]; del: string[] } {
  const old = new Map(before.map((r) => [r.uid, JSON.stringify(r.cells)]));
  const kept = new Set(after.map((r) => r.uid));
  return {
    add: after.filter((r) => !old.has(r.uid)),
    upd: after.filter((r) => old.has(r.uid) && old.get(r.uid) !== JSON.stringify(r.cells)),
    del: before.filter((r) => !kept.has(r.uid)).map((r) => r.uid),
  };
}
