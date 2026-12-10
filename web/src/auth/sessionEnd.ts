// When the login ends, as /api/me last said. The page shows it ("session ends
// 18:42"), warns before it, and re-checks with the server when it passes.

import { createSignal } from "solid-js";
import { formatHM } from "../timezone";

/** The warning appears this long before the end. */
export const WARN_BEFORE_MS = 10 * 60 * 1000;

export interface SessionTimes {
  expiresAt?: string;
  idleExpiresAt?: string;
}

/** Epoch ms of the earlier of the two ends; undefined when /api/me gave none (dev mode). */
export function endOf(t: SessionTimes): number | undefined {
  const ms = [t.expiresAt, t.idleExpiresAt].map((s) => (s ? Date.parse(s) : NaN)).filter((n) => !Number.isNaN(n));
  return ms.length ? Math.min(...ms) : undefined;
}

const [end, setEnd] = createSignal<number | undefined>(undefined);
const [absEnd, setAbsEnd] = createSignal<number | undefined>(undefined);
const [idleEnd, setIdleEnd] = createSignal<number | undefined>(undefined);
/** Epoch ms when the session ends, or undefined. */
export const sessionEnd = end;

function parseOptTime(s: string | undefined): number | undefined {
  if (!s) return undefined;
  const n = Date.parse(s);
  return Number.isNaN(n) ? undefined : n;
}

/** Records the end from a /api/me answer. */
export function noteSession(t: SessionTimes | undefined): void {
  if (!t) {
    setAbsEnd(undefined);
    setIdleEnd(undefined);
    setEnd(undefined);
    return;
  }
  setAbsEnd(parseOptTime(t.expiresAt));
  setIdleEnd(parseOptTime(t.idleExpiresAt));
  setEnd(endOf(t));
}

/**
 * True when the approaching limit is the sliding idle timeout while the absolute
 * login lifetime still has more than a minute left (so a user action can extend it).
 */
export function canExtend(now = Date.now()): boolean {
  const abs = absEnd();
  const idle = idleEnd();
  return abs !== undefined && idle !== undefined && abs - Math.max(now, idle) > 60_000;
}

export type SessionPhase = "none" | "ok" | "warn" | "over";

export function phaseAt(endMs: number | undefined, now: number): SessionPhase {
  if (endMs === undefined) return "none";
  if (now >= endMs) return "over";
  return endMs - now <= WARN_BEFORE_MS ? "warn" : "ok";
}

/** "18:42": the configured or local time of day, 24 hours. */
export function clockText(ms: number): string {
  return formatHM(ms);
}

/** "1:59:08", "9:05", "0:00": the time left, for the countdown under the logo. */
export function countdownText(endMs: number, now: number): string {
  const s = Math.max(0, Math.floor((endMs - now) / 1000));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const ss = String(s % 60).padStart(2, "0");
  return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${ss}` : `${m}:${ss}`;
}

/** "9 min", "1 min", "less than a minute": how long is left, for the warning. */
export function leftText(endMs: number, now: number): string {
  const min = Math.ceil((endMs - now) / 60_000);
  if (min <= 0) return "less than a minute";
  return min === 1 ? "1 minute" : `${min} minutes`;
}
