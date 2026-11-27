// Minimal history router for /ns/<namespace>/<resource>.

import { createSignal, type Accessor } from "solid-js";
import { isNamespace, isResourceName } from "./names";

export interface Route {
  ns: string;
  resource: string;
}

export const DEFAULT_ROUTE: Route = { ns: "default", resource: "pods" };

export function parseRoute(pathname: string): Route | null {
  const segs = pathname.split("/").filter(Boolean);
  if (segs.length !== 3 || segs[0] !== "ns") return null;
  let ns: string;
  let resource: string;
  try {
    ns = decodeURIComponent(segs[1]!);
    resource = decodeURIComponent(segs[2]!);
  } catch {
    return null;
  }
  if (!isNamespace(ns) || !isResourceName(resource)) return null;
  return { ns, resource };
}

export function formatRoute(r: Route): string {
  return `/ns/${encodeURIComponent(r.ns)}/${encodeURIComponent(r.resource)}`;
}

/** Resolves a path to a route, or to the canonical path to redirect to. */
export function resolve(pathname: string): { route: Route; redirect?: string } {
  const r = parseRoute(pathname);
  if (!r) return { route: DEFAULT_ROUTE, redirect: formatRoute(DEFAULT_ROUTE) };
  const canonical = formatRoute(r);
  return canonical === pathname ? { route: r } : { route: r, redirect: canonical };
}

export interface HistoryLike {
  pushState(data: unknown, unused: string, url: string): void;
  replaceState(data: unknown, unused: string, url: string): void;
}

export interface Router {
  route: Accessor<Route>;
  navigate(r: Route, opts?: { replace?: boolean }): void;
  /** Call on popstate. */
  sync(pathname: string): void;
}

export function createRouter(history: HistoryLike, initialPath: string): Router {
  const first = resolve(initialPath);
  if (first.redirect) history.replaceState(null, "", first.redirect);
  const [route, setRoute] = createSignal<Route>(first.route, {
    equals: (a, b) => a.ns === b.ns && a.resource === b.resource,
  });
  return {
    route,
    navigate(r, opts) {
      const path = formatRoute(r);
      if (formatRoute(route()) === path && !opts?.replace) return;
      if (opts?.replace) history.replaceState(null, "", path);
      else history.pushState(null, "", path);
      setRoute(r);
    },
    sync(pathname) {
      const res = resolve(pathname);
      if (res.redirect) history.replaceState(null, "", res.redirect);
      setRoute(res.route);
    },
  };
}
