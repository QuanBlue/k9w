// GET /api/auth/stats: the signed-in account's own activity statistics over 24h, 7d or 30d.
// Pure parsing and helpers so unit tests cover every case without DOM.

import { shortTime } from "../adminAudit";
import { request } from "../api";
import { RANGES, type Range, type TopCount } from "./api";

export interface UserStatPoint {
  t: number;
  loginsOk: number;
  loginsFailed: number;
  writes: number;
  secretReveals: number;
  execs: number;
  portForwards: number;
  aiQuestions: number;
}

export interface UserStatTotals {
  loginsOk: number;
  loginsFailed: number;
  writes: number;
  secretReveals: number;
  execs: number;
  portForwards: number;
  aiQuestions: number;
  refused: number;
}

export interface UserStatsView {
  range: Range;
  step: "hour" | "day";
  from: number;
  to: number;
  now: number;
  points: UserStatPoint[];
  totals: UserStatTotals;
  writes: TopCount[];
  source: string;
  since?: string;
  truncated: boolean;
}

const num = (v: unknown): number => (typeof v === "number" && Number.isFinite(v) ? v : 0);
const str = (v: unknown): string => (typeof v === "string" ? v : "");
const arr = <T>(v: unknown, f: (x: Record<string, unknown>) => T): T[] =>
  Array.isArray(v) ? v.filter((x) => x && typeof x === "object").map((x) => f(x as Record<string, unknown>)) : [];

function point(o: Record<string, unknown>): UserStatPoint {
  return {
    t: num(o.t),
    loginsOk: num(o.loginsOk),
    loginsFailed: num(o.loginsFailed),
    writes: num(o.writes),
    secretReveals: num(o.secretReveals),
    execs: num(o.execs),
    portForwards: num(o.portForwards),
    aiQuestions: num(o.aiQuestions),
  };
}

function totals(o: Record<string, unknown>): UserStatTotals {
  return {
    loginsOk: num(o.loginsOk),
    loginsFailed: num(o.loginsFailed),
    writes: num(o.writes),
    secretReveals: num(o.secretReveals),
    execs: num(o.execs),
    portForwards: num(o.portForwards),
    aiQuestions: num(o.aiQuestions),
    refused: num(o.refused),
  };
}

/** Turns the JSON of GET /api/auth/stats into a UserStatsView; anything missing becomes zero or empty. */
export function normalizeUserStats(raw: unknown, range: Range): UserStatsView {
  const o = (raw && typeof raw === "object" ? raw : {}) as Record<string, unknown>;
  const tot = (o.totals && typeof o.totals === "object" ? o.totals : {}) as Record<string, unknown>;
  const r = RANGES.includes(o.range as Range) ? (o.range as Range) : range;
  return {
    range: r,
    step: o.step === "hour" ? "hour" : "day",
    from: num(o.from),
    to: num(o.to),
    now: num(o.now),
    points: arr(o.points, point),
    totals: totals(tot),
    writes: arr(o.writes, (x) => ({ name: str(x.name), count: num(x.count) })),
    source: str(o.source),
    since: typeof o.since === "string" && o.since ? o.since : undefined,
    truncated: o.truncated === true,
  };
}

export const userStatsPath = (range: Range) => `/api/auth/stats?range=${encodeURIComponent(range)}`;

/** Read only: no CSRF header, no step-up. `background` keeps a refresh from extending the session. */
export async function getUserStats(range: Range, o: { background?: boolean } = {}): Promise<UserStatsView> {
  return normalizeUserStats(await request<unknown>(userStatsPath(range), o), range);
}

/** True when the user has no recorded activity in the selected period. */
export function isUserStatsEmpty(v: UserStatsView): boolean {
  const t = v.totals;
  return (
    t.loginsOk === 0 &&
    t.loginsFailed === 0 &&
    t.writes === 0 &&
    t.secretReveals === 0 &&
    t.execs === 0 &&
    t.portForwards === 0 &&
    t.aiQuestions === 0 &&
    t.refused === 0
  );
}

/** Explanatory note describing the source and bounds of the user's statistics. */
export function userStatsNote(v: Pick<UserStatsView, "source" | "since" | "truncated">): string {
  const base =
    v.source === "memory"
      ? v.since
        ? `Counts from your own audit events kept in memory by this k9w pod since ${shortTime(v.since)}.`
        : "Counts from your own audit events kept in memory by this k9w pod since it started."
      : "Counts from your own audit events on this server.";
  return v.truncated ? `${base} Showing the latest 5,000 events in this period.` : base;
}
