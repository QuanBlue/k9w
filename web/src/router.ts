// History router for [/c/<cluster>]/ns/<namespace>/<resource>[/<name>[/<view>]][?c=<container>&prev=1].
// A list (and the pods or containers view of an object) also carries its filter and order:
// ?filter=<text, -l selector or -f text>&sort=[-]<COLUMN>.
// The optional /c/<cluster> prefix names a remote cluster; without it the primary one ("default")
// is meant, so every older URL keeps working. Navigation keeps the cluster you are in unless a
// route names another. The admin console is cluster-independent but keeps the prefix too, so
// Esc and the breadcrumbs stay in the cluster you came from.
// Namespace segment: a namespace name, "_all" for all namespaces, "_" for
// cluster-scoped resources. The navigation stack (for Esc and breadcrumbs)
// travels in history.state, so back/forward restore it; deep links derive it.

import { createSignal, type Accessor } from "solid-js";
import { stripBase } from "./base";
import { clusterOfRoute, DEFAULT_CLUSTER, isClusterId, setCurrentCluster } from "./cluster";
import { isNamespace, isResourceName, OVERVIEW_RES, XRAY_RES } from "./names";

export const VIEWS = ["describe", "yaml", "pods", "containers", "logs", "shell", "debug", "edit", "decode", "history", "values", "rules", "jobs", "xray", "changes", "diff"] as const;
export type View = (typeof VIEWS)[number];

export const ALL_NS = "_all";
export const CLUSTER_NS = "_";

export interface Route {
  /** A remote cluster's id; absent: the primary cluster ("default"). */
  cluster?: string;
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
  /** The filter of a list, as typed after "/". */
  filter?: string;
  /** The order of a list: a column name in upper case, "-" first for descending; absent: the default. */
  sort?: string;
  /** A detail of the overview (/ns/_/overview/<block>): its preset, a reason or "failing". */
  only?: string;
  /** The other object of a YAML diff (view "diff"): group/version/resource/ns/name with "_" placeholders. */
  with?: string;
}

/** The page k9w opens on (an address without a page, and :ctx): the cluster overview. */
export const DEFAULT_ROUTE: Route = { ns: "_", resource: OVERVIEW_RES };

const OBJECT_NAME = /^[^\s/\\\u0000-\u001f\u007f]{1,253}$/;
const CONTAINER = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
/** "?c=*": the logs of all containers of a pod. No container can have this name. */
export const ALL_CONTAINERS = "*";
const CONTROL = /[\u0000-\u001f\u007f]/;
/** Longer than any selector the server takes ("-l " and 1024 characters). */
export const MAX_FILTER = 1100;
/** The preset of an overview detail: a reason ("CrashLoopBackOff") or "failing". */
const ONLY = /^[A-Za-z][A-Za-z0-9._-]{0,62}$/;
/** The other object of a diff: five segments of ordinary path characters ("_" placeholders included). */
const OBJECT_WITH = /^[A-Za-z0-9._~-]{1,120}(\/[A-Za-z0-9._~-]{1,120}){4}$/;

/** Routes whose view is a table that keeps its filter and order in the address (not the xray, a tree). */
export function hasListState(r: Pick<Route, "name" | "view">): boolean {
  return r.name === undefined || r.view === "pods" || r.view === "jobs" || r.view === "containers";
}

/** The same view without its filter and order: what identifies the page being shown. */
export function withoutListState(r: Route): Route {
  const { filter: _f, sort: _s, ...rest } = r;
  return rest;
}

export function isNsSegment(s: string): boolean {
  return s === ALL_NS || s === CLUSTER_NS || isNamespace(s);
}

export function parseRoute(pathname: string, search = ""): Route | null {
  let segs = pathname.split("/").filter(Boolean);
  let cluster: string | undefined;
  if (segs[0] === "c") {
    // /c/<cluster>/ns/...; "default" is the same as no prefix (resolve() redirects to the short form).
    const id = segs[1];
    if (id === undefined || !isClusterId(id)) return null;
    cluster = clusterOfRoute(id);
    segs = segs.slice(2);
    // /c/<cluster> alone: the overview of that cluster.
    if (segs.length === 0) return cluster ? { cluster, ...DEFAULT_ROUTE } : null;
  }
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
  if (cluster) r.cluster = cluster;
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
      const all = c === ALL_CONTAINERS && r.view === "logs";
      if (!all && (!CONTAINER.test(c) || c.length > 63)) return null;
      r.container = c;
    }
    // All containers are followed live: there is no "previous" of them.
    if (r.view === "logs" && r.container !== ALL_CONTAINERS && q.get("prev") === "1") r.previous = true;
  }
  if (r.view === "values") {
    const rev = new URLSearchParams(search).get("rev");
    if (rev !== null) {
      if (!/^[1-9]\d{0,6}$/.test(rev)) return null;
      r.revision = Number(rev);
    }
  }
  if (r.view === "diff") {
    // The object to compare with, `with=<group>/<version>/<resource>/<ns>/<name>` ("_": none).
    const w = new URLSearchParams(search).get("with");
    if (!w || !OBJECT_WITH.test(w)) return null;
    r.with = w;
  }
  if (r.resource === OVERVIEW_RES && r.name !== undefined) {
    const o = new URLSearchParams(search).get("only");
    if (o && ONLY.test(o)) r.only = o;
  }
  if (hasListState(r)) {
    const q = new URLSearchParams(search);
    // A value the address bar cannot mean (too long, control characters) is dropped, not an error.
    const f = q.get("filter");
    if (f && f.length <= MAX_FILTER && !CONTROL.test(f)) r.filter = f;
    const s = q.get("sort");
    if (s && s.length <= 65 && !CONTROL.test(s)) r.sort = s;
  }
  return r;
}

/** encodeURIComponent, and "'" too: browsers encode it in a query, and the address must come back unchanged. */
const encodeQuery = (v: string) => encodeURIComponent(v).replace(/'/g, "%27");

function clusterPrefix(id: string | undefined): string {
  const c = clusterOfRoute(id);
  return c ? `/c/${encodeURIComponent(c)}` : "";
}

export function formatRoute(r: Route): string {
  let p = `${clusterPrefix(r.cluster)}/ns/${encodeURIComponent(r.ns)}/${encodeURIComponent(r.resource)}`;
  if (r.name !== undefined) {
    p += `/${encodeURIComponent(r.name)}`;
    if (r.view) p += `/${r.view}`;
  }
  const q: string[] = [];
  if ((r.view === "logs" || r.view === "shell") && r.container) q.push(`c=${encodeURIComponent(r.container)}`);
  if (r.view === "logs" && r.previous) q.push("prev=1");
  if (r.view === "values" && r.revision) q.push(`rev=${r.revision}`);
  if (r.view === "diff" && r.with) q.push(`with=${encodeQuery(r.with)}`);
  if (r.only && r.resource === OVERVIEW_RES && r.name !== undefined) q.push(`only=${encodeQuery(r.only)}`);
  if (r.filter && hasListState(r)) q.push(`filter=${encodeQuery(r.filter)}`);
  if (r.sort && hasListState(r)) q.push(`sort=${encodeQuery(r.sort)}`);
  return q.length ? `${p}?${q.join("&")}` : p;
}

/** Resolves a location to a route, or to the canonical path to redirect to. unknown: k9w has no such page. */
export function resolve(pathname: string, search = "", start?: Route | null): { route: Route; redirect?: string; unknown?: string } {
  const r = parseRoute(pathname, search);
  if (!r) {
    const root = (pathname === "/" || pathname === "") && search === "";
    const target = root && start ? start : DEFAULT_ROUTE;
    return { route: target, redirect: formatRoute(target), unknown: pathname === "/" || pathname === "" ? undefined : pathname };
  }
  const canonical = formatRoute(r);
  return canonical === pathname + search ? { route: r } : { route: r, redirect: canonical };
}

/** The list a route belongs to. */
export function listOf(r: Route): Route {
  return r.cluster ? { cluster: r.cluster, ns: r.ns, resource: r.resource } : { ns: r.ns, resource: r.resource };
}

/** Ancestors for a route that arrived without history state (deep link, reload). */
export function deriveStack(r: Route): string[] {
  // The xray of a whole resource has no list above it.
  if (r.name === undefined || r.resource === XRAY_RES) return [];
  const list = formatRoute(listOf(r));
  if ((r.view === "logs" || r.view === "shell") && r.container && r.resource === "pods") {
    return [list, formatRoute({ ...listOf(r), name: r.name, view: "containers" })];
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
  k9w: 1;
  /** Ancestor paths, outermost first. */
  stack: string[];
  /** True when this entry was pushed as a child of the previous entry. */
  child: boolean;
}

function readState(s: unknown): HState | null {
  const o = s as Partial<HState> | null;
  return o && o.k9w === 1 && Array.isArray(o.stack) ? (o as HState) : null;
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

/**
 * Asked before the router leaves the current view, by any route: navigate, Esc, a breadcrumb,
 * the browser's back and forward. true: go ahead. false: stay; the guard may call proceed()
 * later (after a dialog) to make the same move, which is then not asked again.
 */
export type LeaveGuard = (to: Route, proceed: () => void) => boolean;

export interface Router {
  loc: Accessor<Loc>;
  route: Accessor<Route>;
  /** The cluster of the current route: "default" for the primary one. */
  cluster: Accessor<string>;
  /** True when the page was opened at the root address "/" with no query string. */
  readonly openedAtRoot: boolean;
  /** True once any navigation, back, popTo or popstate sync has occurred since creation. */
  hasNavigated(): boolean;
  /** Replaces the landing route (for k9w.start) without marking the user as having navigated. */
  applyStart(r: Route): void;
  /** Moves to a route; one without a cluster stays in the current one (cluster: "default" leaves it). */
  navigate(r: Route, opts?: NavOpts): void;
  /** Esc: pop one level. Returns false at the top of the stack. */
  back(): boolean;
  /** Jump to stack entry i (breadcrumb click). */
  popTo(i: number): void;
  /** Call on popstate. */
  sync(pathname: string, search: string, state: unknown): void;
  /** Installs the guard (one at a time); the returned function removes it, unless another took its place. */
  setGuard(g: LeaveGuard): () => void;
  /** Runs go once the guard allows it: for leaving the view without a move, as signing out does. */
  leave(go: () => void): void;
  /** The address the page was opened on, when k9w has no such page; told once. */
  takeUnknownPath(): string | undefined;
}

/**
 * base is the path the app is served under ("" or "/a/k9w"): history URLs
 * carry it, routes and history.state stacks do not.
 */
export function createRouter(history: HistoryLike, initialPath: string, initialSearch = "", base = "", start?: Route | null): Router {
  const url = (p: string) => base + p;
  const inner = (pathname: string) => stripBase(pathname, base) ?? "/";
  const innerInitial = inner(initialPath);
  const openedAtRoot = (innerInitial === "/" || innerInitial === "") && initialSearch === "";
  const first = resolve(innerInitial, initialSearch, start);
  const prior = readState(history.state);
  const stack0 = prior && !first.redirect ? prior.stack : deriveStack(first.route);
  const firstState: HState = { k9w: 1, stack: stack0, child: prior?.child ?? false };
  history.replaceState(firstState, "", url(first.redirect ?? formatRoute(first.route)));
  const [loc, setLoc] = createSignal<Loc>({ route: first.route, stack: stack0 });
  setCurrentCluster(first.route.cluster);
  /** Every move goes through here, so the API client always reads the cluster of the URL. */
  const put = (l: Loc) => {
    setCurrentCluster(l.route.cluster);
    setLoc(l);
  };
  let unknownPath = first.unknown;
  let child = firstState.child;
  let navigated = false;
  let guard: LeaveGuard | null = null;
  /** The next popstate is the one back() asked for after the guard said yes. */
  let popAllowed = false;

  /** Runs go now, or once the guard allows a move to `to` (not asked when `to` is where we are). */
  function guarded(to: Route, go: () => void): void {
    if (!guard || sameRoute(to, loc().route)) return go();
    if (guard(to, go)) go();
  }

  function applySync(pathname: string, search: string, state: unknown, force: boolean) {
    const res = resolve(inner(pathname), search);
    const s = readState(state);
    const stack = s && !res.redirect ? s.stack : deriveStack(res.route);
    child = s?.child ?? false;
    if (force || res.redirect || !s) history.replaceState({ k9w: 1, stack, child } satisfies HState, "", url(res.redirect ?? formatRoute(res.route)));
    put({ route: res.route, stack });
  }

  const router: Router = {
    takeUnknownPath() {
      const p = unknownPath;
      unknownPath = undefined;
      return p;
    },
    loc,
    route: () => loc().route,
    cluster: () => loc().route.cluster ?? DEFAULT_CLUSTER,
    openedAtRoot,
    hasNavigated: () => navigated,
    applyStart(to) {
      const cluster = clusterOfRoute(to.cluster);
      const { cluster: _drop, ...rest } = to;
      const r: Route = cluster ? { cluster, ...rest } : rest;
      if (sameRoute(r, loc().route)) return;
      const stack = deriveStack(r);
      const st: HState = { k9w: 1, stack, child: false };
      history.replaceState(st, "", url(formatRoute(r)));
      child = false;
      put({ route: r, stack });
    },
    setGuard(g) {
      guard = g;
      return () => {
        if (guard === g) guard = null;
      };
    },
    leave(go) {
      if (!guard || guard(loc().route, go)) go();
    },
    navigate(to, opts = {}) {
      const cur = loc();
      // A route that does not name a cluster stays in the one we are in; "default" names the primary one.
      const cluster = to.cluster === undefined ? cur.route.cluster : clusterOfRoute(to.cluster);
      const { cluster: _drop, ...rest } = to;
      const r: Route = cluster ? { cluster, ...rest } : rest;
      const path = formatRoute(r);
      const curPath = formatRoute(cur.route);
      if (curPath === path && !opts.replace) return;
      guarded(r, () => {
        navigated = true;
        let stack: string[];
        if (opts.replace) stack = cur.stack;
        else if (opts.child) stack = [...cur.stack, curPath];
        else stack = [];
        const isChild = opts.replace ? child : !!opts.child;
        const st: HState = { k9w: 1, stack, child: isChild };
        if (opts.replace) history.replaceState(st, "", url(path));
        else history.pushState(st, "", url(path));
        child = isChild;
        put({ route: r, stack });
      });
    },
    back() {
      const cur = loc();
      if (cur.stack.length === 0) return false;
      const parentPath = cur.stack[cur.stack.length - 1]!;
      const [p, q] = parentPath.split("?") as [string, string?];
      const parent = parseRoute(p, q ? `?${q}` : "") ?? DEFAULT_ROUTE;
      guarded(parent, () => {
        navigated = true;
        if (child) {
          popAllowed = true;
          history.back(); // popstate restores the parent with its own stack
          return;
        }
        const stack = cur.stack.slice(0, -1);
        history.replaceState({ k9w: 1, stack, child: false } satisfies HState, "", url(parentPath));
        child = false;
        put({ route: parent, stack });
      });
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
      guarded(target, () => {
        navigated = true;
        const stack = cur.stack.slice(0, i);
        history.pushState({ k9w: 1, stack, child: false } satisfies HState, "", url(path));
        child = false;
        put({ route: target, stack });
      });
    },
    sync(pathname, search, state) {
      navigated = true;
      const allowed = popAllowed;
      popAllowed = false;
      if (guard && !allowed) {
        const res = resolve(inner(pathname), search);
        if (!sameRoute(res.route, loc().route)) {
          const cur = loc();
          if (!guard(res.route, () => applySync(pathname, search, state, true))) {
            // The browser already moved: put the page we stay on back as the newest entry.
            history.pushState({ k9w: 1, stack: cur.stack, child } satisfies HState, "", url(formatRoute(cur.route)));
            return;
          }
        }
      }
      applySync(pathname, search, state, false);
    },
  };
  return router;
}
