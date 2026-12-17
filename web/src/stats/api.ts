// GET /api/admin/stats: the numbers of the Statistics section. The server leaves out
// nothing, but a field a newer or older server omits must not break the page: the
// parser fills every missing piece with zero or an empty list.

import { request } from "../api";
import { chartZone } from "./chart";

export type Range = "24h" | "7d" | "30d";
export const RANGES: readonly Range[] = ["24h", "7d", "30d"];
export const DEFAULT_RANGE: Range = "7d";

export interface StatPoint {
  t: number;
  questions: number;
  turns: number;
  tokensIn: number;
  tokensOut: number;
  cost: number;
  /** Milliseconds; 0 when there was no turn. */
  p50: number;
  p95: number;
  outcomes: Record<string, number>;
  toolCalls: number;
  loginsOk: number;
  loginsFailed: number;
  sessions: number;
  actions: number;
  refused: number;
}

export interface TopRow {
  name: string;
  questions: number;
  tokensIn: number;
  tokensOut: number;
  cost: number;
}

export interface TopCount {
  name: string;
  count: number;
}

export interface UseRow {
  name: string;
  /** Seconds in the range. */
  seconds: number;
  sessions: number;
  /** UTC days with any use. */
  days: number;
  perSession: number;
  /** Seconds on an average day of use. */
  perDay: number;
}

/** Time of use by user; every duration is in seconds. */
export interface UseStats {
  users: UseRow[];
  activeUsers: number;
  seconds: number;
  avgPerUser: number;
  /** The average time of one user on a day they used k9w. */
  avgPerDay: number;
}

export interface SecurityRow {
  name: string;
  count: number;
  /** Crossed a threshold in the range. */
  flagged: boolean;
}

/** Likely attacks and sabotage; empty for a cluster admin. */
export interface SecurityStats {
  total: number;
  flagged: boolean;
  points: { t: number; kinds: Record<string, number> }[];
  kinds: TopCount[];
  ips: SecurityRow[];
  users: SecurityRow[];
}

export interface StatsView {
  /** Set for a k9w cluster admin: the numbers are counted from the audit events of these clusters only. */
  clusters?: string[];
  range: Range;
  step: "hour" | "day";
  from: number;
  to: number;
  now: number;
  points: StatPoint[];
  totals: StatPoint & { errorRate: number; activeSessions: number };
  top: { users: TopRow[]; models: TopRow[]; tools: TopCount[]; actions: TopCount[]; refused: TopCount[]; proposals: TopCount[] };
  persisted: boolean;
  /** Where the totals are: "secret" (the whole deployment), "file" or "memory". */
  store: string;
  /** The central totals could not be read just now. */
  stale: boolean;
  since: number;
  priced: boolean;
  unpricedTokens: number;
  ai: boolean;
  use: UseStats;
  security: SecurityStats;
}

const num = (v: unknown): number => (typeof v === "number" && Number.isFinite(v) ? v : 0);
const str = (v: unknown): string => (typeof v === "string" ? v : "");
const arr = <T>(v: unknown, f: (x: Record<string, unknown>) => T): T[] => (Array.isArray(v) ? v.filter((x) => x && typeof x === "object").map((x) => f(x as Record<string, unknown>)) : []);

function rec(v: unknown): Record<string, number> {
  const out: Record<string, number> = {};
  if (v && typeof v === "object") for (const [k, x] of Object.entries(v)) out[k] = num(x);
  return out;
}

function point(o: Record<string, unknown>): StatPoint {
  return {
    t: num(o.t),
    questions: num(o.questions),
    turns: num(o.turns),
    tokensIn: num(o.tokensIn),
    tokensOut: num(o.tokensOut),
    cost: num(o.cost),
    p50: num(o.p50),
    p95: num(o.p95),
    outcomes: rec(o.outcomes),
    toolCalls: num(o.toolCalls),
    loginsOk: num(o.loginsOk),
    loginsFailed: num(o.loginsFailed),
    sessions: num(o.sessions),
    actions: num(o.actions),
    refused: num(o.refused),
  };
}

const topRow = (o: Record<string, unknown>): TopRow => ({ name: str(o.name), questions: num(o.questions), tokensIn: num(o.tokensIn), tokensOut: num(o.tokensOut), cost: num(o.cost) });
const topCount = (o: Record<string, unknown>): TopCount => ({ name: str(o.name), count: num(o.count) });

const useRow = (o: Record<string, unknown>): UseRow => ({ name: str(o.name), seconds: num(o.seconds), sessions: num(o.sessions), days: num(o.days), perSession: num(o.perSession), perDay: num(o.perDay) });

const securityRow = (o: Record<string, unknown>): SecurityRow => ({ name: str(o.name), count: num(o.count), flagged: o.flagged === true });

function securityStats(v: unknown): SecurityStats {
  const o = (v && typeof v === "object" ? v : {}) as Record<string, unknown>;
  return {
    total: num(o.total),
    flagged: o.flagged === true,
    points: arr(o.points, (p) => ({ t: num(p.t), kinds: rec(p.kinds) })),
    kinds: arr(o.kinds, topCount),
    ips: arr(o.ips, securityRow),
    users: arr(o.users, securityRow),
  };
}

/** Turns the JSON of the server into a StatsView; anything missing becomes empty. */
export function normalizeStats(raw: unknown, range: Range): StatsView {
  const o = (raw && typeof raw === "object" ? raw : {}) as Record<string, unknown>;
  const tot = (o.totals && typeof o.totals === "object" ? o.totals : {}) as Record<string, unknown>;
  const top = (o.top && typeof o.top === "object" ? o.top : {}) as Record<string, unknown>;
  const use = (o.use && typeof o.use === "object" ? o.use : {}) as Record<string, unknown>;
  const r = RANGES.includes(o.range as Range) ? (o.range as Range) : range;
  return {
    range: r,
    step: o.step === "hour" ? "hour" : "day",
    from: num(o.from),
    to: num(o.to),
    now: num(o.now),
    points: arr(o.points, point),
    totals: { ...point(tot), errorRate: num(tot.errorRate), activeSessions: num(tot.activeSessions) },
    top: { users: arr(top.users, topRow), models: arr(top.models, topRow), tools: arr(top.tools, topCount), actions: arr(top.actions, topCount), refused: arr(top.refused, topCount), proposals: arr(top.proposals, topCount) },
    persisted: o.persisted === true,
    store: str(o.store),
    stale: o.stale === true,
    since: num(o.since),
    priced: o.priced === true,
    unpricedTokens: num(o.unpricedTokens),
    ai: o.ai === true,
    use: { users: arr(use.users, useRow), activeUsers: num(use.activeUsers), seconds: num(use.seconds), avgPerUser: num(use.avgPerUser), avgPerDay: num(use.avgPerDay) },
    security: securityStats(o.security),
  };
}

/** What the numbers cover and where they are kept; since is a formatted time. */
export function storeNote(v: Pick<StatsView, "persisted" | "store" | "stale">, since: string): string {
  const note = !v.persisted
    ? "Counts and durations only. There is no data directory here, so these numbers are kept in memory and are lost when k9w restarts."
    : v.store === "secret"
      ? `Counts and durations only: one total for all of k9w, kept for 90 days in the Secret k9w-stats (since ${since}). Another pod's last half minute may not be in yet.`
      : `Counts and durations only, kept for 90 days in stats.json (since ${since} on this server).`;
  return v.stale ? `${note} The stored totals cannot be read just now, so these may be out of date.` : note;
}

/** The path of a range; `tz` (an IANA name, UTC when empty) is where the server cuts the days. */
export const statsPath = (range: Range, tz = "") =>
  `/api/admin/stats?range=${encodeURIComponent(range)}${tz && tz !== "UTC" ? `&tz=${encodeURIComponent(tz)}` : ""}`;

/**
 * Read only: no CSRF header, no step-up. `background` keeps a refresh from extending the session.
 * The days are those of the timezone picked in k9w (chartZone), UTC when none is.
 */
export async function getStats(range: Range, o: { background?: boolean; tz?: string } = {}): Promise<StatsView> {
  const { tz = chartZone(), ...rest } = o;
  return normalizeStats(await request<unknown>(statsPath(range, tz), rest), range);
}

/** True when there is nothing to draw: no AI turn, no login, no action and no security event in the range. */
export function isEmpty(v: StatsView): boolean {
  const t = v.totals;
  return t.turns === 0 && t.loginsOk === 0 && t.loginsFailed === 0 && t.actions === 0 && t.refused === 0 && t.toolCalls === 0 && v.security.total === 0;
}
