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

/** 1234 -> "1.2k", 128000 -> "128k", 1500000 -> "1.5M"; below a thousand the plain number. */
export function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n < 0) return "0";
  const trim = (x: number) => (x >= 100 ? String(Math.round(x)) : x.toFixed(1).replace(/\.0$/, ""));
  if (n < 1000) return String(Math.round(n));
  if (n < 999_950) return trim(n / 1000) + "k";
  return trim(n / 1_000_000) + "M";
}

/** "context 9% \u00b7 11.7k / 128k": the next request against the model's window. */
export function ctxLabel(c: CtxInfo | undefined | null): string {
  const p = ctxPercent(c);
  return p === null ? "" : `context ${p}% \u00b7 ${fmtTokens(c!.used)} / ${fmtTokens(c!.max)}`;
}

/** "used 86.9k in / 13.0k out": every model call of the session added up (each call resends the history). */
export function usageLabel(u: { in: number; out: number } | undefined | null): string {
  if (!u || u.in + u.out <= 0) return "";
  return `used ${fmtTokens(u.in)} in / ${fmtTokens(u.out)} out`;
}

export const usageTitle =
  "Tokens billed over the whole session, added up across every model call: input (the question, the history and tool results, resent on each call) and output (the answers). " +
  "This is not the context size, so it can exceed the window.";

export const ctxWarn = (c: CtxInfo | undefined | null): boolean => (ctxPercent(c) ?? 0) > CTX_WARN;

/** The tooltip: the numbers behind the percent. */
export function ctxTitle(c: CtxInfo | undefined | null): string {
  if (!c || ctxPercent(c) === null) return "";
  return (
    `Context: about ${c.used.toLocaleString("en-US")} of ${c.max.toLocaleString("en-US")} tokens of the model's window ` +
    "are taken by the next request (instructions, history, tool results); the percent is that share. " +
    "Older turns are summarised automatically; /compact does it now."
  );
}
