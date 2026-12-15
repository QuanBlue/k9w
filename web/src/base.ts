// Base path the app is served under (docs/api.md D.1): "" at the root, else
// "/a/k9w". The server puts <base href="<base>/"> in index.html; the Vite dev
// server does not, and then the base is "".

export function readBase(doc: { querySelector?(s: string): unknown; baseURI?: string } | undefined): string {
  if (!doc || typeof doc.querySelector !== "function" || !doc.baseURI || !doc.querySelector("base[href]")) return "";
  return new URL(doc.baseURI).pathname.replace(/\/+$/, "");
}

export const BASE = readBase(typeof document === "undefined" ? undefined : document);

/** Prefixes a root-relative path ("/api/me") with the base path. */
export const withBase = (path: string, base = BASE) => base + path;

/** Appends the base path to a host ("monitoring.example.com" -> "monitoring.example.com/k9w"). */
export const appHost = (host: string, base = BASE) => host + base;

/** The path inside the app, or null when pathname is outside the base path. */
export function stripBase(pathname: string, base = BASE): string | null {
  if (!base) return pathname;
  if (pathname === base) return "/";
  return pathname.startsWith(base + "/") ? pathname.slice(base.length) : null;
}
