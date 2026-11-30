// How full the model's context window is, as the status line shows it. The server estimates the
// next request (about four bytes a token) at the end of every turn and sends it with done and
// with a reloaded conversation.

import type { CtxInfo } from "./wire";

/** The warning colour starts above this share of the window (the server compacts at 75% by default). */
export const CTX_WARN = 75;

/** The share of the window in use, 0..100 (more is shown as 100), or null when it is not known. */
export function ctxPercent(c: CtxInfo | undefined | null): number | null {
  if (!c || !(c.max > 0) || c.used < 0) return null;
  return Math.min(100, Math.round((c.used / c.max) * 100));
}

export function ctxLabel(c: CtxInfo | undefined | null): string {
  const p = ctxPercent(c);
  return p === null ? "" : `context ${p}%`;
}

export const ctxWarn = (c: CtxInfo | undefined | null): boolean => (ctxPercent(c) ?? 0) > CTX_WARN;

/** The tooltip: the numbers behind the percent. */
export function ctxTitle(c: CtxInfo | undefined | null): string {
  if (!c || ctxPercent(c) === null) return "";
  return `About ${c.used.toLocaleString("en-US")} of ${c.max.toLocaleString("en-US")} tokens of the model's context window are in use. ` + "Older turns are summarised automatically; /compact does it now.";
}
