// The version this bundle was built with, against the one the server reports in /api/me: after
// a redeploy a tab can keep running old JavaScript for days. A different version only raises a
// notice (main.tsx); nothing reloads by itself.

import { createSignal } from "solid-js";

declare const __K9W_VERSION__: string | undefined;

/** Normalizes a build-time version string to "dev" when missing or empty. */
export function resolveBundleVersion(v: unknown): string {
  return typeof v === "string" && v !== "" ? v : "dev";
}

/** The version baked in by the build (K9W_VERSION, set by `make web`); "dev" when none was given. */
export const BUNDLE_VERSION: string = resolveBundleVersion(__K9W_VERSION__);

const UNKNOWN = new Set(["", "dev", "unknown", "n/a"]);

/** The server runs another build than this bundle. Versions that say nothing ("dev", empty) never count. */
export function versionStale(bundle: string | undefined | null, server: string | undefined | null): boolean {
  const b = (bundle ?? "").trim();
  const s = (server ?? "").trim();
  if (UNKNOWN.has(b.toLowerCase()) || UNKNOWN.has(s.toLowerCase())) return false;
  return b !== s;
}

const [stale, setStale] = createSignal(false);

/** True once any answer of /api/me came from another build. It stays true: only a reload clears it. */
export const updateAvailable = stale;

/** Called with the version of every /api/me answer. */
export function noteServerVersion(server: string | undefined | null, bundle: string = BUNDLE_VERSION): void {
  if (versionStale(bundle, server)) setStale(true);
}

export const UPDATE_TEXT = "k9w was updated — press Ctrl+Shift+R (or click) to reload";
