// Start page preference (k9w.start): an internal /ns/... or /c/... route opened when the app is
// visited at the root address "/". Validated against both the server's rules (internal/prefs/prefs.go)
// and bookmarks.ts routeOf; anything invalid falls back to the overview. Never passed to location.href.

import { createSignal } from "solid-js";
import { stripBase } from "./base";
import { describeRoute, routeOf, type Bookmark } from "./bookmarks";
import type { Opt } from "./listbox";
import { OVERVIEW_RES, PULSES_RES } from "./names";
import { prefChanged } from "./prefsBus";
import { PROFILE_RES } from "./profile";
import { ALL_NS, DEFAULT_ROUTE, formatRoute, type Route } from "./router";

export const START_KEY = "k9w.start";
/** Matches internal/prefs/prefs.go startRoute limit (512 bytes). */
export const MAX_START_BYTES = 512;
export const PULSES_START = `/ns/${ALL_NS}/${PULSES_RES}`;
export const OVERVIEW_START = formatRoute(DEFAULT_ROUTE);
/** Sentinel option value in the Preferences picker for "Use the last page I viewed". */
export const LAST_VIEWED_VALUE = "__last__";

const CONTROL = /[\u0000-\u001f\u007f]/;
const encoder = typeof TextEncoder !== "undefined" ? new TextEncoder() : null;

type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;

function browserStore(): Store | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    return null;
  }
}

function byteLength(s: string): number {
  return encoder ? encoder.encode(s).length : s.length;
}

/**
 * True when `raw` is a valid internal start route accepted by both the server (internal/prefs/prefs.go)
 * and the router (bookmarks.ts routeOf). Rejects schemes, protocol-relative URLs, backslashes,
 * fragments, control characters, dot segments (raw or percent-encoded) and overlong paths.
 */
export function isValidStartPath(raw: unknown): raw is string {
  if (typeof raw !== "string" || raw.length === 0 || byteLength(raw) > MAX_START_BYTES) return false;
  if (!raw.startsWith("/ns/") && !raw.startsWith("/c/")) return false;
  if (raw.includes("//") || raw.includes("\\") || raw.includes("#") || CONTROL.test(raw)) return false;
  const q = raw.indexOf("?");
  const pathPart = q < 0 ? raw : raw.slice(0, q);
  const segs = pathPart.slice(1).split("/");
  if (segs.length < 2) return false;
  for (const seg of segs) {
    if (seg === "" || seg === "." || seg === "..") return false;
    let dec: string;
    try {
      dec = decodeURIComponent(seg);
    } catch {
      return false;
    }
    if (dec === "." || dec === ".." || dec.includes("/") || dec.includes("\\") || CONTROL.test(dec)) return false;
  }
  return routeOf(raw) !== null;
}

/** Parses a stored k9w.start value through routeOf, or null when absent or invalid. */
export function parseStartRoute(raw: unknown): Route | null {
  return isValidStartPath(raw) ? routeOf(raw) : null;
}

/** Reads the saved k9w.start path, or "" when unset, overview, or invalid. */
export function readStartPath(store: Pick<Storage, "getItem"> | null = browserStore()): string {
  try {
    const raw = store?.getItem(START_KEY) ?? null;
    if (!isValidStartPath(raw)) return "";
    return raw === OVERVIEW_START ? "" : raw;
  } catch {
    return "";
  }
}

/** Reads the saved k9w.start as a validated Route, or null for the default overview. */
export function readStartRoute(store: Pick<Storage, "getItem"> | null = browserStore()): Route | null {
  const path = readStartPath(store);
  return path ? parseStartRoute(path) : null;
}

/**
 * Stores a start page route under k9w.start ("" or overview clears it to default) and triggers prefs sync.
 * Returns false and changes nothing when path is invalid.
 */
export function writeStartPath(path: string, store: Store | null = browserStore()): boolean {
  const v = path.trim();
  if (v === "" || v === OVERVIEW_START) {
    try {
      store?.removeItem(START_KEY);
    } catch {
      // storage disabled
    }
    prefChanged();
    return true;
  }
  if (!isValidStartPath(v)) return false;
  try {
    store?.setItem(START_KEY, v);
  } catch {
    // storage disabled
  }
  prefChanged();
  return true;
}

/** True only when the page was opened at the app's root address "/" with no query string. */
export function isRootLocation(pathname: string, search = "", base = ""): boolean {
  const inner = stripBase(pathname, base);
  return (inner === "/" || inner === "") && search === "";
}

// Last non-profile page viewed in this tab (in memory only): powers "Use the last page I viewed".
const [lastViewed, setLastViewed] = createSignal<string | null>(null);

/** Records the most recently viewed non-profile page so Preferences can save it as the start page. */
export function noteLastViewedRoute(r: Route): void {
  if (r.resource === PROFILE_RES) return;
  const path = formatRoute(r);
  if (isValidStartPath(path)) setLastViewed(path);
}

/** The canonical path of the last non-profile page viewed in this tab, or null if none yet. */
export const lastViewedStartPath = (): string | null => lastViewed();

/** Clears the remembered last-viewed page (tests and sign-out). */
export function clearLastViewedRoute(): void {
  setLastViewed(null);
}

/** Human-readable label for a start route path. */
export function describeStartPath(path: string): string {
  if (!path || path === OVERVIEW_START) return "Overview";
  if (path === PULSES_START) return "Pulses";
  const r = parseStartRoute(path);
  if (!r) return path;
  if (r.resource === OVERVIEW_RES && !r.name) return r.cluster ? `Overview (@${r.cluster})` : "Overview";
  if (r.resource === PULSES_RES && !r.name) {
    const scope = r.ns === ALL_NS ? "all namespaces" : r.ns;
    return r.cluster ? `Pulses (${scope}, @${r.cluster})` : `Pulses (${scope})`;
  }
  const d = describeRoute(r);
  const parts = [d.resource];
  if (d.ns !== "-") parts.push(d.ns);
  if (d.filter) parts.push(`/${d.filter}`);
  if (r.cluster) parts.push(`@${r.cluster}`);
  return parts.join(" · ");
}

/** Options for the Start page Select in Profile > Preferences. */
export function startPageOptions(current: string, bookmarks: readonly Bookmark[], lastPath: string | null = lastViewed()): Opt[] {
  const out: Opt[] = [
    { value: "", label: "Overview (default)" },
    { value: PULSES_START, label: "Pulses", note: PULSES_START },
  ];
  const seen = new Set<string>(["", OVERVIEW_START, PULSES_START]);

  for (const b of bookmarks) {
    if (!isValidStartPath(b.path) || seen.has(b.path)) continue;
    seen.add(b.path);
    out.push({ value: b.path, label: `Bookmark: ${b.name}`, note: b.path });
  }

  if (current && isValidStartPath(current) && !seen.has(current)) {
    seen.add(current);
    out.push({ value: current, label: describeStartPath(current), note: current });
  }

  if (lastPath && isValidStartPath(lastPath) && lastPath !== OVERVIEW_START && lastPath !== current) {
    out.push({
      value: LAST_VIEWED_VALUE,
      label: `Use the last page I viewed (${describeStartPath(lastPath)})`,
      note: lastPath,
    });
  }

  return out;
}
