// GET and DELETE /api/admin/stats/events: what was refused, and the questions behind it
// (docs/plans/user-statistics.md, section 10). `t`, `after` and `before` are milliseconds.
// Question text comes from users and is untrusted: show it as text only.

import { ApiError, errorText, request } from "../api";
import type { Range } from "./api";

export type QuestionLog = "off" | "refused" | "all";

export interface StatEvent {
  id: string;
  t: number;
  user: string;
  ip: string;
  channel: string;
  sender: string;
  type: string;
  reason: string;
  cluster: string;
  namespace: string;
  resource: string;
  name: string;
  verb: string;
  question: string;
  /** A cluster admin: there is a question it may not read. */
  questionHidden: boolean;
  hash: string;
  model: string;
  tokensIn: number;
  tokensOut: number;
  ms: number;
  outcome: string;
  count: number;
  /** Of a deleted account of the same name. */
  earlier: boolean;
}

export interface EventPage {
  available: boolean;
  questionLog: QuestionLog;
  retentionDays: number;
  more: boolean;
  /** Some records could not be written yet and are missing. */
  stale: boolean;
  events: StatEvent[];
}

export interface EventQuery {
  user?: string;
  type?: string;
  cluster?: string;
  channel?: string;
  q?: string;
  after?: number;
  before?: number;
  limit?: number;
}

/** The types of a record (internal/events), with the words shown for them. */
export const EVENT_TYPES: Record<string, string> = {
  ai_blocked: "AI blocked",
  ai_policy: "AI policy",
  ai_leak: "AI answer held back",
  ai_refused: "model refused",
  forbidden: "forbidden",
  protected: "protected namespace",
  feature_denied: "feature off",
  rate_limited: "rate limited",
  failed_login: "failed login",
  failed_2fa: "failed 2FA",
  lockout: "lockout",
  abnormal: "abnormal request",
  mass_destructive: "mass destructive",
  ai_question: "question",
};

export const typeLabel = (t: string) => EVENT_TYPES[t] ?? t;

const DAY = 86_400_000;
export const rangeStart = (range: Range, now = Date.now()) => now - { "24h": DAY, "7d": 7 * DAY, "30d": 30 * DAY }[range];

type Obj = Record<string, unknown>;
const num = (v: unknown): number => (typeof v === "number" && Number.isFinite(v) ? v : 0);
const str = (v: unknown): string => (typeof v === "string" ? v : "");

export function normalizeEvents(raw: unknown): EventPage {
  const o = (raw && typeof raw === "object" ? raw : {}) as Obj;
  const level = o.questionLog;
  return {
    available: o.available !== false,
    questionLog: level === "off" || level === "all" ? level : "refused",
    retentionDays: num(o.retentionDays),
    more: o.more === true,
    stale: o.stale === true,
    events: (Array.isArray(o.events) ? o.events : [])
      .filter((e): e is Obj => !!e && typeof e === "object")
      .map((e) => ({
        id: str(e.id),
        t: num(e.t),
        user: str(e.user),
        ip: str(e.ip),
        channel: str(e.channel),
        sender: str(e.sender),
        type: str(e.type),
        reason: str(e.reason),
        cluster: str(e.cluster),
        namespace: str(e.namespace),
        resource: str(e.resource),
        name: str(e.name),
        verb: str(e.verb),
        question: str(e.question),
        questionHidden: e.questionHidden === true,
        hash: str(e.hash),
        model: str(e.model),
        tokensIn: num(e.tokensIn),
        tokensOut: num(e.tokensOut),
        ms: num(e.ms),
        outcome: str(e.outcome),
        count: Math.max(1, num(e.count)),
        earlier: e.earlier === true,
      })),
  };
}

export function eventsPath(q: EventQuery): string {
  const p = new URLSearchParams();
  for (const k of ["user", "type", "cluster", "channel", "q"] as const) if (q[k]) p.set(k, q[k]!);
  if (q.after) p.set("after", String(q.after));
  if (q.before) p.set("before", String(q.before));
  p.set("limit", String(q.limit ?? 50));
  return `/api/admin/stats/events?${p.toString()}`;
}

export async function getEvents(q: EventQuery): Promise<EventPage> {
  return normalizeEvents(await request<unknown>(eventsPath(q)));
}

/** Super-admin only; the server asks for a step-up. */
export const deleteEvents = (user: string) => request<void>(`/api/admin/stats/events/${encodeURIComponent(user)}`, { method: "DELETE", body: {} });

/** A 429 "busy" here is the search limit, not the password check errorText speaks of. */
export function eventsErrorText(e: unknown): string {
  return e instanceof ApiError && e.code === "busy" ? "Two searches are already running on the server. Try again in a moment (r)." : errorText(e);
}
