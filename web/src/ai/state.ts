// The conversation as a pure reducer: server events and the person's actions in, the list
// of transcript items out. No framework, no network, so a whole scripted turn can be
// replayed in a test. A Snapshot (GET /api/ai/conversations/{id}) restores the same shape.

import { summaryLine, type TurnClock } from "./turn";
import type { AiEvent, Card, CtxInfo, End, FileInfo, Item, ItemOutcome, Outcome, Question, Snapshot, ToolEvent, Usage, Waiting } from "./wire";

export interface ConvState {
  /** Conversation id; "" until the first turn names it. */
  conv: string;
  /** The revision of the conversation on screen ("" until a turn or a snapshot gives one). */
  rev: string;
  /** "<provider>/<model>" chosen for the next turn. */
  model: string;
  items: Item[];
  /** A turn is in flight (events may still arrive). */
  running: boolean;
  /** What the conversation waits for from the person. */
  waiting: Waiting;
  usage: Usage;
  /** The namespace this conversation is scoped to ("": none) and its pinned goal ("": none). */
  ns: string;
  goal: string;
  /** The context window in use, from the last done (null: not known yet). */
  ctx: CtxInfo | null;
  /** The turn in flight: when it started and when a frame last arrived (null when the caller gave no clock). */
  turn: TurnClock | null;
}

export type Act =
  | { type: "restore"; snap: Snapshot }
  /** The conversation was read again after a "conflict": restore it and say why. */
  | { type: "reloaded"; snap: Snapshot }
  | { type: "model"; model: string }
  /** /ns and /goal: what the next question carries. */
  | { type: "scope"; ns?: string; goal?: string }
  | { type: "reset"; model?: string }
  /** The person asked something: a new turn starts. */
  | { type: "asked"; text: string; files?: FileInfo[]; at?: number }
  /** The person answered the pending question. */
  | { type: "answered"; text: string; files?: FileInfo[]; at?: number }
  /** /compact: a compaction turn starts. */
  | { type: "compacting" }
  /** The person decided on the pending proposal; the turn goes on. */
  | { type: "decided"; outcome: Outcome; detail?: string; at?: number }
  | { type: "event"; ev: AiEvent; at?: number }
  /** The stream broke (socket lost, error frame): the turn is over. */
  | { type: "failed"; note: string; at?: number }
  /** The person pressed stop. */
  | { type: "stopped"; at?: number };

/** done.code of a turn the input guard refused, or that fell in the cooldown after repeated refusals. */
export const BLOCKED = "blocked";

/**
 * done.code of a turn for a conversation the server does not have any more: it was deleted
 * (here or in another tab, by retention after 7 days unused or beyond 10 per account, or
 * with the account). The transcript stays on screen, the id is dropped, and the next
 * question starts a new conversation.
 */
export const GONE = "not_found";
export const GONE_NOTE = "This conversation is gone from the server (it was deleted, or not used for 7 days). Your next question starts a new one, without what was said above.";

/**
 * done.code of a turn sent from a transcript that is no longer the latest: another tab or
 * window continued the conversation. The store reads it again (CONFLICT_NOTE).
 */
export const CONFLICT = "conflict";
export const CONFLICT_NOTE = "This conversation was updated in another tab or window and was reloaded. Ask again.";

export const emptyUsage = (): Usage => ({ in: 0, out: 0 });

export function emptyConv(model = ""): ConvState {
  return { conv: "", rev: "", model, items: [], running: false, waiting: "", usage: emptyUsage(), ns: "", goal: "", ctx: null, turn: null };
}

/** What a note says when the server sent none. */
export function defaultNote(end: End): string {
  switch (end) {
    case "limit":
      return "limit reached: the assistant stopped reading. Ask it to go on, or start a new conversation";
    case "refusal":
      return "the model declined to answer";
    case "stopped":
      return "Stopped."; // the server's own words, so a reload shows the same line
    case "error":
      return "the model provider returned an error";
    default:
      return "";
  }
}

/** Marks reads that never finished (the turn ended under them) as failed. */
function settle(items: Item[]): Item[] {
  if (!items.some((it) => it.kind === "tool" && it.tool?.state === "start")) return items;
  return items.map((it) => (it.kind === "tool" && it.tool?.state === "start" ? { ...it, tool: { ...it.tool, state: "error" as const, note: "interrupted" } } : it));
}

function withTool(items: Item[], t: ToolEvent, at?: number): Item[] {
  const stamp = (from?: number): Partial<Item> => (at === undefined ? {} : { at: from ?? at, ...(t.state === "start" ? {} : { end: at }) });
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i]!;
    if (it.kind === "tool" && it.tool?.call === t.call) {
      const next = items.slice();
      next[i] = { kind: "tool", tool: t, ...stamp(it.at) };
      return next;
    }
  }
  return [...items, { kind: "tool", tool: t, ...stamp() }];
}

function withText(items: Item[], delta: string, at?: number): Item[] {
  const last = items[items.length - 1];
  if (last && last.kind === "text") return [...items.slice(0, -1), { kind: "text", text: (last.text ?? "") + delta, ...(at === undefined ? {} : { at: last.at ?? at, end: at }) }];
  return [...items, { kind: "text", text: delta, ...(at === undefined ? {} : { at, end: at }) }];
}

/** A new turn begins at `at`; without a clock there is nothing to time. */
function begin(at?: number): TurnClock | null {
  return at === undefined ? null : { t0: at, last: at, chars: 0 };
}

/** The dim summary line closing a turn (only when the turn was timed). */
function summary(turn: TurnClock | null, end: Parameters<typeof summaryLine>[0], at: number | undefined, usage?: Usage): Item[] {
  if (!turn || at === undefined) return [];
  const { text, tone } = summaryLine(end, at - turn.t0, at);
  return [{ kind: "summary", text, tone, at: turn.t0, end: at, ...(usage ? { usage } : {}) }];
}

/** Index of the proposal waiting for a decision, or -1. */
export function pendingProposalIndex(s: ConvState): number {
  if (s.waiting !== "proposal") return -1;
  for (let i = s.items.length - 1; i >= 0; i--) {
    const it = s.items[i]!;
    if (it.kind === "proposal") return it.outcome ? -1 : i;
  }
  return -1;
}

export function pendingProposal(s: ConvState): Card | null {
  const i = pendingProposalIndex(s);
  return i < 0 ? null : (s.items[i]!.proposal ?? null);
}

/** The question waiting for an answer, or null. */
export function pendingQuestion(s: ConvState): Question | null {
  if (s.waiting !== "question") return null;
  for (let i = s.items.length - 1; i >= 0; i--) {
    const it = s.items[i]!;
    if (it.kind === "question") return it.question ?? null;
    if (it.kind === "answer") return null;
  }
  return null;
}

function onEvent(s: ConvState, ev: AiEvent, at?: number): ConvState {
  const turn = s.turn && at !== undefined ? { ...s.turn, last: at, chars: s.turn.chars + (ev.ev === "text" ? (ev.text ?? "").length : 0) } : s.turn;
  s = turn === s.turn ? s : { ...s, turn };
  switch (ev.ev) {
    case "conv":
      return ev.conv ? { ...s, conv: ev.conv } : s;
    case "text":
      return ev.text ? { ...s, items: withText(s.items, ev.text, at) } : s;
    case "tool":
      return ev.tool ? { ...s, items: withTool(s.items, ev.tool, at) } : s;
    case "question":
      return ev.question ? { ...s, items: [...s.items, { kind: "question", question: ev.question }], waiting: "question" } : s;
    case "proposal":
      return ev.proposal ? { ...s, items: [...s.items, { kind: "proposal", proposal: ev.proposal }], waiting: "proposal" } : s;
    case "sys":
      return ev.text ? { ...s, items: [...s.items, { kind: "sys", text: ev.text }] } : s;
    case "done": {
      const end = ev.end ?? "answer";
      let items = settle(s.items);
      const gone = ev.code === GONE;
      const text = end === "answer" || end === "question" || end === "proposal" ? "" : gone ? GONE_NOTE : ev.note || defaultNote(end);
      if (text) items = [...items, { kind: ev.code === BLOCKED ? "notice" : "note", text }];
      if (ev.code !== BLOCKED) items = [...items, ...summary(s.turn, end, at, ev.usage)];
      const usage = ev.usage ? { in: s.usage.in + ev.usage.in, out: s.usage.out + ev.usage.out } : s.usage;
      const waiting: Waiting = end === "question" ? "question" : end === "proposal" ? "proposal" : "";
      const done = { ...s, items, running: false, waiting, usage, ctx: ev.ctx ?? s.ctx, turn: null, rev: ev.rev || s.rev };
      return gone ? { ...done, conv: "", rev: "", usage: emptyUsage(), ctx: null } : done;
    }
  }
  return s;
}

export function reduce(s: ConvState, a: Act): ConvState {
  switch (a.type) {
    case "restore":
      return {
        conv: a.snap.id,
        rev: a.snap.rev ?? "",
        model: a.snap.model || s.model,
        items: a.snap.items ?? [],
        running: a.snap.running,
        waiting: a.snap.waiting ?? "",
        usage: a.snap.usage ?? emptyUsage(),
        ns: a.snap.ns ?? "",
        goal: a.snap.goal ?? "",
        ctx: a.snap.ctx ?? null,
        turn: null,
      };
    case "reloaded": {
      const r = reduce(s, { type: "restore", snap: a.snap });
      return { ...r, items: [...r.items, { kind: "note", text: CONFLICT_NOTE }] };
    }
    case "model":
      return { ...s, model: a.model };
    case "scope":
      return { ...s, ns: a.ns ?? s.ns, goal: a.goal ?? s.goal };
    case "reset":
      return emptyConv(a.model ?? s.model);
    case "asked":
      return { ...s, items: [...s.items, { kind: "user", text: a.text, ...(a.files ? { files: a.files } : {}), ...(a.at === undefined ? {} : { at: a.at }) }], running: true, waiting: "", turn: begin(a.at) };
    case "compacting":
      return { ...s, running: true, waiting: "" };
    case "answered":
      return { ...s, items: [...s.items, { kind: "answer", text: a.text, ...(a.files ? { files: a.files } : {}), ...(a.at === undefined ? {} : { at: a.at }) }], running: true, waiting: "", turn: begin(a.at) };
    case "decided": {
      const i = pendingProposalIndex(s);
      const items = s.items.slice();
      if (i >= 0) items[i] = { ...items[i]!, outcome: a.outcome as ItemOutcome };
      return { ...s, items, running: true, waiting: "", turn: begin(a.at) };
    }
    case "event":
      return onEvent(s, a.ev, a.at);
    case "failed":
      return { ...s, items: [...settle(s.items), { kind: "note", text: a.note }, ...summary(s.turn, "failed", a.at)], running: false, turn: null };
    case "stopped":
      return { ...s, items: [...settle(s.items), { kind: "note", text: defaultNote("stopped") }, ...summary(s.turn, "stopped", a.at)], running: false, waiting: "", turn: null };
  }
}

/** How many items the transcript draws; older ones are summarised by one line. */
export const MAX_SHOWN = 300;

export function shownItems(items: readonly Item[]): { hidden: number; from: number } {
  const hidden = Math.max(0, items.length - MAX_SHOWN);
  return { hidden, from: hidden };
}
