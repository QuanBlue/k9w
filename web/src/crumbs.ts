// Breadcrumb chips for the navigation stack: "pods › web-0 › logs".

import { CANI_RES } from "./cani";
import { BOOKMARKS_RES } from "./command";
import { OVERVIEW_RES, TRAFFIC_RES, XRAY_RES } from "./names";
import { PROFILE_RES } from "./profile";
import { parseRoute, type Loc, type Route } from "./router";

export interface Crumb {
  label: string;
  /** Stack index to jump back to; -1 for the current view. */
  at: number;
}

function routeOf(path: string): Route | null {
  const [p, q] = path.split("?") as [string, string?];
  return parseRoute(p, q ? `?${q}` : "");
}

function labels(r: Route, prev: Route | null): string[] {
  if (r.resource === BOOKMARKS_RES) return ["bookmarks"];
  if (r.resource === OVERVIEW_RES && r.ns === "_") return r.name === undefined ? ["overview"] : [r.name];
  if (r.resource === XRAY_RES) return ["xray", r.name ?? ""];
  if (r.resource === TRAFFIC_RES) return ["traffic"];
  if (r.resource === CANI_RES) return r.name === undefined ? [CANI_RES] : [CANI_RES, r.name];
  if (r.resource === PROFILE_RES && r.ns === "_" && !r.view) return r.name === undefined ? ["profile"] : ["profile", r.name];
  const res = r.resource.split(".")[0]!;
  if (r.name === undefined) return [res];
  // The admin console: "admin › audit", not an object with a view.
  if (r.resource === "admin" && r.ns === "_" && !r.view) return [res, r.name];
  let view = r.view === "logs" && r.previous ? "logs(previous)" : (r.view ?? "describe");
  // Helm release views: describe shows the notes, yaml the manifest.
  if (res === "helm") view = ({ describe: "notes", yaml: "manifest" } as Record<string, string>)[view] ?? view;
  const sameObj = prev?.resource === r.resource && prev?.ns === r.ns && prev?.name === r.name;
  if ((r.view === "logs" || r.view === "shell") && r.container === "*") view = "logs(all)";
  else if ((r.view === "logs" || r.view === "shell") && r.container) {
    if (sameObj) return [r.container, view];
    return [r.name, r.container, view];
  }
  return sameObj ? [view] : [r.name, view];
}

export function crumbsFor(loc: Loc): Crumb[] {
  const out: Crumb[] = [];
  const all = [...loc.stack.map(routeOf), loc.route];
  let prev: Route | null = null;
  all.forEach((r, i) => {
    if (!r) return;
    const at = i === all.length - 1 ? -1 : i;
    // A list followed by its own object view is implied by the object crumb's parent.
    for (const l of labels(r, prev)) out.push({ label: l, at });
    prev = r;
  });
  return out;
}
