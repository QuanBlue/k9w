// What a tool line shows when it is opened: whether the read really ran, what it was
// about and how long it took. Never the data that was read: the browser does not get it.

import type { ToolEvent } from "./wire";

/** 0 ms is "under 1 ms"; 1500 is "1.5 s"; a minute and more is "2m 05s". */
export function formatMs(ms: number): string {
  if (!(ms > 0)) return "under 1 ms";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)} s`;
  const s = Math.round(ms / 1000);
  return `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`;
}

/** A running count: "0.4s", "12.3s", "1m 05s". */
export function formatSecs(ms: number): string {
  if (ms < 60_000) return `${(Math.max(0, ms) / 1000).toFixed(1)}s`;
  const s = Math.floor(ms / 1000);
  return `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`;
}

export interface ToolFact {
  k: string;
  v: string;
}

/** The rows of the details: status, tool, target, result, time. */
export function toolFacts(t: ToolEvent): ToolFact[] {
  const status = t.state === "start" ? "running" : t.state === "ok" ? "ran, ok" : "failed";
  const facts: ToolFact[] = [
    { k: "status", v: status },
    { k: "tool", v: t.name },
    { k: "target", v: t.target || "-" },
  ];
  if (t.state !== "start") facts.push({ k: t.state === "error" ? "error" : "result", v: t.note || (t.state === "ok" ? "ok" : "no detail") });
  if (t.state !== "start") facts.push({ k: "took", v: t.ms === undefined ? "-" : formatMs(t.ms) });
  return facts;
}
