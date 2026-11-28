// History router for /ns/<namespace>/<resource>[/<name>[/<view>]][?c=<container>&prev=1].
// Namespace segment: a namespace name, "_all" for all namespaces, "_" for
// cluster-scoped resources. The navigation stack (for Esc and breadcrumbs)
// travels in history.state, so back/forward restore it; deep links derive it.

import { createSignal, type Accessor } from "solid-js";
import { stripBase } from "./base";
import { isNamespace, isResourceName } from "./names";

export const VIEWS = ["describe", "yaml", "pods", "containers", "logs", "shell", "edit", "decode", "history", "values"] as const;
export type View = (typeof VIEWS)[number];

export const ALL_NS = "_all";
export const CLUSTER_NS = "_";

export interface Route {
  ns: string;
  resource: string;
  name?: string;
  view?: View;
  /** Container, for logs and shell. */
  container?: string;
  /** Previous container instance, for logs. */
  previous?: boolean;
  /** Helm revision, for the values view; absent: the latest. */
  revision?: number;
}

export const DEFAULT_ROUTE: Route = { ns: "default", resource: "pods" };

const OBJECT_NAME = /^[^\s/\\\u0000-\u001f\u007f]{1,253}$/;
const CONTAINER = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function isNsSegment(s: string): boolean {
  return s === ALL_NS || s === CLUSTER_NS || isNamespace(s);
}

export function parseRoute(pathname: string, search = ""): Route | null {
  const segs = pathname.split("/").filter(Boolean);
  if (segs.length < 3 || segs.length > 5 || segs[0] !== "ns") return null;
  let dec: string[];
  try {
    dec = segs.map((s) => decodeURIComponent(s));
  } catch {
    return null;
  }
  const [, ns, resource, name, view] = dec as [string, string, string, string?, string?];
  if (!isNsSegment(ns) || !isResourceName(resource)) return null;
  const r: Route = { ns, resource };
  if (name !== undefined) {
    if (!OBJECT_NAME.test(name)) return null;
    r.name = name;
  }
  if (view !== undefined) {
    if (!(VIEWS as readonly string[]).includes(view)) return null;
    r.view = view as View;
  }
  if (r.view === "logs" || r.view === "shell") {
    const q = new URLSearchParams(search);
    const c = q.get("c");
    if (c) {
      if (!CONTAINER.test(c) || c.length > 63) return null;
      r.container = c;
    }
    if (r.view === "logs" && q.get("prev") === "1") r.previous = true;
  }
  if (r.view === "values") {
    const rev = new URLSearchParams(search).get("rev");
    if (rev !== null) {
      if (!/^[1-9]\d{0,6}$/.test(rev)) return null;
      r.revision = Number(rev);
    }
  }
  return r;
}

export function formatRoute(r: Route): string {
  let p = `/ns/${encodeURIComponent(r.ns)}/${encodeURIComponent(r.resource)}`;
  if (r.name !== undefined) {
    p += `/${encodeURIComponent(r.name)}`;
    if (r.view) p += `/${r.view}`;
  }
  const q: string[] = [];
  if ((r.view === "logs" || r.view === "shell") && r.container) q.push(`c=${encodeURIComponent(r.container)}`);
  if (r.view === "logs" && r.previous) q.push("prev=1");
  if (r.view === "values" && r.revision) q.push(`rev=${r.revision}`);
  return q.length ? `${p}?${q.join("&")}` : p;
}

/** Resolves a location to a route, or to the canonical path to redirect to. */
export function resolve(pathname: string, search = ""): { route: Route; redirect?: string } {
  const r = parseRoute(pathname, search);
  if (!r) return { route: DEFAULT_ROUTE, redirect: formatRoute(DEFAULT_ROUTE) };
  const canonical = formatRoute(r);
  return canonical === pathname + search ? { route: r } : { route: r, redirect: canonical };
}

/** The list a route belongs to. */
export function listOf(r: Route): Route {
  return { ns: r.ns, resource: r.resource };
}

/** Ancestors for a route that arrived without history state (deep link, reload). */
export function deriveStack(r: Route): string[] {
  if (r.name === undefined) return [];
  const list = formatRoute(listOf(r));
  if ((r.view === "logs" || r.view === "shell") && r.container && r.resource === "pods") {
    return [list, formatRoute({ ns: r.ns, resource: r.resource, name: r.name, view: "containers" })];
  }
  return [list];
}

export function sameRoute(a: Route, b: Route): boolean {
  return formatRoute(a) === formatRoute(b);
}

export interface HistoryLike {
  state: unknown;
  pushState(data: unknown, unused: string, url: string): void;
  replaceState(data: unknown, unused: string, url: string): void;
  back(): void;
  go(delta: number): void;
}

interface HState {
  w9s: 1;
  /** Ancestor paths, outermost first. */
  stack: string[];
  /** True when this entry was pushed as a child of the previous entry. */
  child: boolean;
}

function readState(s: unknown): HState | null {
  const o = s as Partial<HState> | null;
  return o && o.w9s === 1 && Array.isArray(o.stack) ? (o as HState) : null;
}

export interface Loc {
  route: Route;
  /** Ancestor paths, outermost first. */
  stack: string[];
}

export interface NavOpts {
  /** Open as a child of the current view (drill-down, describe...). Default: a new top-level view. */
  child?: boolean;
  replace?: boolean;
}

export interface Router {
  loc: Accessor<Loc>;
  route: Accessor<Route>;
  navigate(r: Route, opts?: NavOpts): void;
  /** Esc: pop one level. Returns false at the top of the stack. */
  back(): boolean;
  /** Jump to stack entry i (breadcrumb click). */
  popTo(i: number): void;
  /** Call on popstate. */
  sync(pathname: string, search: string, state: unknown): void;
}

/**
 * base is the path the app is served under ("" or "/a/w9s"): history URLs
 * carry it, routes and history.state stacks do not.
 */
export function createRouter(history: HistoryLike, initialPath: string, initialSearch = "", base = ""): Router {
  const url = (p: string) => base + p;
  const inner = (pathname: string) => stripBase(pathname, base) ?? "/";
  const first = resolve(inner(initialPath), initialSearch);
  const prior = readState(history.state);
  const stack0 = prior && !first.redirect ? prior.stack : deriveStack(first.route);
  const firstState: HState = { w9s: 1, stack: stack0, child: prior?.child ?? false };
  history.replaceState(firstState, "", url(first.redirect ?? formatRoute(first.route)));
  const [loc, setLoc] = createSignal<Loc>({ route: first.route, stack: stack0 });
  let child = firstState.child;

  const router: Router = {
    loc,
    route: () => loc().route,
    navigate(r, opts = {}) {
      const path = formatRoute(r);
      const cur = loc();
      const curPath = formatRoute(cur.route);
      if (curPath === path && !opts.replace) return;
      let stack: string[];
      if (opts.replace) stack = cur.stack;
      else if (opts.child) stack = [...cur.stack, curPath];
      else stack = [];
      const isChild = opts.replace ? child : !!opts.child;
      const st: HState = { w9s: 1, stack, child: isChild };
      if (opts.replace) history.replaceState(st, "", url(path));
      else history.pushState(st, "", url(path));
      child = isChild;
      setLoc({ route: r, stack });
    },
    back() {
      const cur = loc();
      if (cur.stack.length === 0) return false;
      if (child) {
        history.back(); // popstate restores the parent with its own stack
        return true;
      }
      const parentPath = cur.stack[cur.stack.length - 1]!;
      const [p, q] = parentPath.split("?") as [string, string?];
      const parent = parseRoute(p, q ? `?${q}` : "") ?? DEFAULT_ROUTE;
      const stack = cur.stack.slice(0, -1);
      history.replaceState({ w9s: 1, stack, child: false } satisfies HState, "", url(parentPath));
      child = false;
      setLoc({ route: parent, stack });
      return true;
    },
    popTo(i) {
      const cur = loc();
      if (i < 0 || i >= cur.stack.length) return;
      if (i === cur.stack.length - 1) {
        router.back();
        return;
      }
      const path = cur.stack[i]!;
      const [p, q] = path.split("?") as [string, string?];
      const target = parseRoute(p, q ? `?${q}` : "") ?? DEFAULT_ROUTE;
      const stack = cur.stack.slice(0, i);
      history.pushState({ w9s: 1, stack, child: false } satisfies HState, "", url(path));
      child = false;
      setLoc({ route: target, stack });
    },
    sync(pathname, search, state) {
      const res = resolve(inner(pathname), search);
      const s = readState(state);
      const stack = s && !res.redirect ? s.stack : deriveStack(res.route);
      child = s?.child ?? false;
      if (res.redirect || !s) history.replaceState({ w9s: 1, stack, child } satisfies HState, "", url(res.redirect ?? formatRoute(res.route)));
      setLoc({ route: res.route, stack });
    },
  };
  return router;
}
