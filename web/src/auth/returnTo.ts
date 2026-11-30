// Where to go after signing in again. When the sign-in screen appears because
// the session ended or was missing, the page remembers the address it was at;
// after a full login the app goes back there. The remembered value is only
// ever a path of this app, so it cannot be turned into an open redirect.

import { BASE, stripBase } from "../base";

const LONGEST = 2048;
/** A host that is never real: a value that parses to another origin was not a plain path. */
const PROBE = "http://k9w.invalid";

/**
 * The path (with query) to return to, or null when raw is not a safe one: it
 * must start with a single "/", have no scheme, backslash, control character
 * or space, and stay inside the base path once dot segments are resolved.
 * Paths that belong to the API are refused too.
 */
export function safeReturnTo(raw: unknown, base: string = BASE): string | null {
  if (typeof raw !== "string" || raw === "" || raw.length > LONGEST) return null;
  if (raw[0] !== "/" || raw[1] === "/") return null;
  if (/[\\\u0000- \u007f]/.test(raw)) return null;
  const q = raw.indexOf("?");
  const path = q < 0 ? raw : raw.slice(0, q);
  // No scheme or port-like part in the path; encoded backslashes, control characters and slashes
  // are how a "//host" or "/\host" gets past a naive prefix check.
  if (path.includes(":") || /%(5c|2f|0[0-9a-f]|1[0-9a-f]|7f)/i.test(path)) return null;
  // Dot segments (plain or encoded) are refused instead of resolved: a link that climbs is not ours.
  if (path.split("/").some((s) => /^(\.|%2e){1,2}$/i.test(s))) return null;
  let u: URL;
  try {
    u = new URL(raw, PROBE);
  } catch {
    return null;
  }
  if (u.origin !== PROBE) return null;
  const inner = stripBase(u.pathname, base);
  if (inner === null || inner === "/ws" || inner === "/api" || inner.startsWith("/api/")) return null;
  return u.pathname + u.search;
}

let remembered: string | null = null;

/** Called when the sign-in screen shows because the session ended or was missing. */
export function rememberReturnTo(loc: { pathname: string; search: string }, base: string = BASE): void {
  remembered = safeReturnTo(loc.pathname + loc.search, base);
}

/** The remembered path, once: the next call gets null. */
export function takeReturnTo(): string | null {
  const r = remembered;
  remembered = null;
  return r;
}

/** Forget it (an explicit sign-out must not send the next person anywhere). */
export function clearReturnTo(): void {
  remembered = null;
}
