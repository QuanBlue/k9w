// The look of a running and a finished turn, like a terminal assistant: a spinner and a verb
// while it works, a dim summary line after it, and the words of a hover. Pure, so it is tested
// without a browser. Times are milliseconds since the epoch; the caller passes the clock.

import { formatHM, formatHMS } from "../timezone";
import type { End, Item, ToolEvent, Waiting } from "./wire";

/** The frames of the spinner glyph, in the order they cycle. */
export const SPINNER = ["·", "✢", "✳", "✶", "✻", "✽"];
/** The glyph shown instead when the person prefers less motion. */
export const SPINNER_STILL = "✻";

export function spinnerFrame(i: number, still = false): string {
  return still ? SPINNER_STILL : SPINNER[((i % SPINNER.length) + SPINNER.length) % SPINNER.length]!;
}

/** What the status line calls the work; one is picked per turn. */
export const VERBS = ["Pondering", "Pontificating", "Ruminating", "Cogitating", "Deliberating", "Mulling", "Musing", "Percolating", "Untangling", "Sleuthing", "Noodling", "Reasoning"];

export function verbFor(seed: number): string {
  return VERBS[Math.abs(Math.trunc(seed)) % VERBS.length]!;
}

/** Nothing arrived for this long: the turn may be stuck. */
export const STALL_MS = 20_000;

/** Whole seconds: "0s", "12s", "2m 05s". */
export function formatElapsed(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 60) return `${s}s`;
  return `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`;
}

/** Configured or local "HH:MM". */
export function clock(at: number): string {
  return formatHM(at);
}
/** Configured or local "HH:MM:SS". */
export function clockSec(at: number): string {
  return formatHMS(at);
}

/** An estimate of the tokens in some text (about four characters each). */
export function approxTokens(chars: number): number {
  return chars > 0 ? Math.max(1, Math.round(chars / 4)) : 0;
}

/** The turn in flight, as the reducer keeps it. */
export interface TurnClock {
  /** The person sent the question (or answer, or decision). */
  t0: number;
  /** The last frame that arrived. */
  last: number;
  /** Characters of the answer text received so far. */
  chars: number;
}

export interface Phase {
  /** "thinking", "running read_logs", "writing", "waiting for you". */
  label: string;
  /** No frame arrived for STALL_MS: the label is the warning, "no response for 24s". */
  stalled: boolean;
}

/** What the turn is doing now, from what the transcript ends with and when something last arrived. */
export function phaseOf(items: readonly Item[], waiting: Waiting, turn: TurnClock | null, now: number): Phase {
  const quiet = turn ? now - turn.last : 0;
  const stalled = quiet > STALL_MS;
  const stall = (label: string): Phase => ({ label: stalled ? `${label} · no response for ${Math.floor(quiet / 1000)}s` : label, stalled });
  if (waiting !== "") return { label: "waiting for you", stalled: false };
  const last = items[items.length - 1];
  if (last?.kind === "tool" && last.tool?.state === "start") return stall(`running ${last.tool.name}`);
  if (last?.kind === "text" && quiet < 2000) return stall("writing");
  return stall("thinking");
}

/** "3s · ↓ ~76 tokens · thinking" without the parentheses. */
export function statusDetail(turn: TurnClock, items: readonly Item[], waiting: Waiting, now: number): { text: string; stalled: boolean } {
  const p = phaseOf(items, waiting, turn, now);
  const parts = [formatElapsed(now - turn.t0)];
  const tok = approxTokens(turn.chars);
  if (tok > 0) parts.push(`↓ ~${tok} tokens`);
  parts.push(p.label);
  return { text: parts.join(" · "), stalled: p.stalled };
}

export type Tone = "ok" | "stop" | "fail";

/** The dim line after a turn: "Worked for 12s · done 19:09", "Stopped after 4s", "Failed after 3s". */
export function summaryLine(end: End | "failed", ms: number, at: number): { text: string; tone: Tone } {
  const took = formatElapsed(ms);
  if (end === "stopped") return { text: `Stopped after ${took}`, tone: "stop" };
  if (end === "error" || end === "refusal" || end === "limit" || end === "failed") return { text: `Failed after ${took}`, tone: "fail" };
  return { text: `Worked for ${took} · done ${clock(at)}`, tone: "ok" };
}

/** The hover of a tool line: its state and how long it took. */
export function toolHover(it: Item, now: number): string {
  const t: ToolEvent | undefined = it.tool;
  if (!t) return "";
  const at = it.at;
  if (t.state === "start") return at ? `running · ${formatElapsed(now - at)} so far` : "running";
  const label = t.state === "ok" ? "done" : "failed";
  const parts = [label];
  const took = t.ms !== undefined ? formatMsShort(t.ms) : it.end && at ? formatMsShort(it.end - at) : "";
  if (took) parts.push(took);
  if (it.end) parts.push(clockSec(it.end));
  return parts.join(" · ");
}

/** "1.2s" / "340 ms" for the hover. */
export function formatMsShort(ms: number): string {
  if (!(ms > 0)) return "under 1 ms";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 10_000) return `${(ms / 1000).toFixed(1)}s`;
  return formatElapsed(ms);
}

/** The hover of an answer's text block; `live` is the block still being written. */
export function textHover(it: Item, live: boolean, now: number): string {
  const at = it.at;
  if (live && at) return `writing · ${formatElapsed(now - at)} so far`;
  const parts = ["answer"];
  if (at && it.end) parts.push(`${formatElapsed(it.end - at)} total`);
  const tok = approxTokens((it.text ?? "").length);
  if (tok > 0) parts.push(`~${tok} tokens`);
  return parts.join(" · ");
}

/** The hover of the summary line. */
export function summaryHover(it: Item): string {
  const parts = [it.tone === "stop" ? "stopped" : it.tone === "fail" ? "failed" : "done"];
  if (it.at && it.end) parts.push(`${formatElapsed(it.end - it.at)} total`);
  if (it.usage && it.usage.in + it.usage.out > 0) parts.push(`${it.usage.in} in / ${it.usage.out} out tokens`);
  if (it.end) parts.push(clockSec(it.end));
  return parts.join(" · ");
}

/** The dim "└" line under a tool: what it ran on, and what came of it. */
export function toolBrief(t: ToolEvent): string {
  // Some targets start with the tool's own name ("events in default"): say it once.
  const named = !!t.name && (t.target === t.name || t.target.startsWith(`${t.name} `));
  const parts = [named ? "" : t.name, t.target].filter((x) => x && x !== "-");
  const head = parts.join(" ");
  if (t.state === "start") return head ? `${head} …` : "…";
  const res = t.note || (t.state === "ok" ? "ok" : "failed");
  return head ? `${head} → ${res}` : res;
}
