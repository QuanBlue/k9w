// GET /api/admin/stats/users and /users/{user}: the statistics per user (docs/plans/user-statistics.md,
// section 10). Times are unix seconds. Anything a server leaves out reads as zero or empty.

import { request } from "../api";
import { RANGES, type Range, type TopCount } from "./api";
import { chartZone } from "./chart";

export type UserKind = "account" | "deleted" | "chat" | "other";

export interface UserRow {
  name: string;
  kind: UserKind;
  lastSeen: number;
  useSeconds: number;
  questions: number;
  turns: number;
  tokensIn: number;
  tokensOut: number;
  cost: number;
  errorRate: number;
  loginsOk: number;
  loginsFailed: number;
  actions: number;
  refused: number;
  security: number;
  flags: string[];
}

interface Envelope {
  range: Range;
  from: number;
  to: number;
  now: number;
  /** When counting per user started. */
  since: number;
  stale: boolean;
  /** False with an old chart: the Secrets of the counters are missing. */
  available: boolean;
  /** A cluster admin: its clusters only. */
  scoped: boolean;
}

export interface UsersView extends Envelope {
  users: UserRow[];
}

export interface UserDetail extends UserRow {
  role: string;
  groups: string[];
  disabled: boolean;
  lastIp: string;
}

export interface UserPoint {
  t: number;
  questions: number;
  turns: number;
  tokensIn: number;
  tokensOut: number;
  useSeconds: number;
  p95: number;
  outcomes: Record<string, number>;
  loginsOk: number;
  loginsFailed: number;
  actions: number;
  refused: number;
}

export interface UserModel {
  name: string;
  questions: number;
  tokensIn: number;
  tokensOut: number;
  cost: number;
}

export interface UserPage extends Envelope {
  step: "hour" | "day";
  user: UserDetail;
  points: UserPoint[];
  p50: number;
  p95: number;
  outcomes: Record<string, number>;
  proposals: Record<string, number>;
  signIns: { ok: number; failed: number; failed_2fa: number; lockout: number };
  models: UserModel[];
  tools: TopCount[];
  actions: TopCount[];
  refused: TopCount[];
  security: TopCount[];
}

type Obj = Record<string, unknown>;
const obj = (v: unknown): Obj => (v && typeof v === "object" && !Array.isArray(v) ? (v as Obj) : {});
const num = (v: unknown): number => (typeof v === "number" && Number.isFinite(v) ? v : 0);
const str = (v: unknown): string => (typeof v === "string" ? v : "");
const strs = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []);
const arr = <T>(v: unknown, f: (x: Obj) => T): T[] => (Array.isArray(v) ? v.filter((x) => x && typeof x === "object").map((x) => f(x as Obj)) : []);
const rec = (v: unknown): Record<string, number> => Object.fromEntries(Object.entries(obj(v)).map(([k, x]) => [k, num(x)]));
const count = (o: Obj): TopCount => ({ name: str(o.name), count: num(o.count) });
const KINDS: readonly string[] = ["account", "deleted", "chat", "other"];

function row(o: Obj): UserRow {
  return {
    name: str(o.name),
    kind: KINDS.includes(str(o.kind)) ? (o.kind as UserKind) : "account",
    lastSeen: num(o.lastSeen),
    useSeconds: num(o.useSeconds),
    questions: num(o.questions),
    turns: num(o.turns),
    tokensIn: num(o.tokensIn),
    tokensOut: num(o.tokensOut),
    cost: num(o.cost),
    errorRate: num(o.errorRate),
    loginsOk: num(o.loginsOk),
    loginsFailed: num(o.loginsFailed),
    actions: num(o.actions),
    refused: num(o.refused),
    security: num(o.security),
    flags: strs(o.flags),
  };
}

function envelope(o: Obj, range: Range): Envelope {
  return {
    range: RANGES.includes(o.range as Range) ? (o.range as Range) : range,
    from: num(o.from),
    to: num(o.to),
    now: num(o.now),
    since: num(o.since),
    stale: o.stale === true,
    available: o.available !== false,
    scoped: o.scoped === true,
  };
}

export function normalizeUsers(raw: unknown, range: Range): UsersView {
  const o = obj(raw);
  return { ...envelope(o, range), users: arr(o.users, row) };
}

export function normalizeUserPage(raw: unknown, range: Range): UserPage {
  const o = obj(raw);
  const u = obj(o.user);
  const s = obj(o.signIns);
  return {
    ...envelope(o, range),
    step: o.step === "hour" ? "hour" : "day",
    user: { ...row(u), role: str(u.role), groups: strs(u.groups), disabled: u.disabled === true, lastIp: str(u.lastIp) },
    points: arr(o.points, (p) => ({
      t: num(p.t),
      questions: num(p.questions),
      turns: num(p.turns),
      tokensIn: num(p.tokensIn),
      tokensOut: num(p.tokensOut),
      useSeconds: num(p.useSeconds),
      p95: num(p.p95),
      outcomes: rec(p.outcomes),
      loginsOk: num(p.loginsOk),
      loginsFailed: num(p.loginsFailed),
      actions: num(p.actions),
      refused: num(p.refused),
    })),
    p50: num(o.p50),
    p95: num(o.p95),
    outcomes: rec(o.outcomes),
    proposals: rec(o.proposals),
    signIns: { ok: num(s.ok), failed: num(s.failed), failed_2fa: num(s.failed_2fa), lockout: num(s.lockout) },
    models: arr(o.models, (m) => ({ name: str(m.name), questions: num(m.questions), tokensIn: num(m.tokensIn), tokensOut: num(m.tokensOut), cost: num(m.cost) })),
    tools: arr(o.tools, count),
    actions: arr(o.actions, count),
    refused: arr(o.refused, count),
    security: arr(o.security, count),
  };
}

const query = (range: Range, tz: string) => `?range=${encodeURIComponent(range)}${tz && tz !== "UTC" ? `&tz=${encodeURIComponent(tz)}` : ""}`;
export const usersPath = (range: Range, tz = "") => `/api/admin/stats/users${query(range, tz)}`;
export const userPagePath = (user: string, range: Range, tz = "") => `/api/admin/stats/users/${encodeURIComponent(user)}${query(range, tz)}`;

export async function getUsers(range: Range, o: { background?: boolean } = {}): Promise<UsersView> {
  return normalizeUsers(await request<unknown>(usersPath(range, chartZone()), o), range);
}

export async function getUserPage(user: string, range: Range, o: { background?: boolean } = {}): Promise<UserPage> {
  return normalizeUserPage(await request<unknown>(userPagePath(user, range, chartZone()), o), range);
}
