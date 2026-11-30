// The conversation as a pure reducer: server events and the person's actions in, the list
// of transcript items out. No framework, no network, so a whole scripted turn can be
// replayed in a test. A Snapshot (GET /api/ai/conversations/{id}) restores the same shape.

import type { AiEvent, Card, CtxInfo, End, Item, ItemOutcome, Outcome, Question, Snapshot, ToolEvent, Usage, Waiting } from "./wire";

export interface ConvState {
  /** Conversation id; "" until the first turn names it. */
  conv: string;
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
}

export type Act =
  | { type: "restore"; snap: Snapshot }
  | { type: "model"; model: string }
  /** /ns and /goal: what the next question carries. */
  | { type: "scope"; ns?: string; goal?: string }
  | { type: "reset"; model?: string }
  /** The person asked something: a new turn starts. */
  | { type: "asked"; text: string }
  /** The person answered the pending question. */
  | { type: "answered"; text: string }
  /** /compact: a compaction turn starts. */
  | { type: "compacting" }
  /** The person decided on the pending proposal; the turn goes on. */
  | { type: "decided"; outcome: Outcome; detail?: string }
  | { type: "event"; ev: AiEvent }
  /** The stream broke (socket lost, error frame): the turn is over. */
  | { type: "failed"; note: string }
  /** The person pressed stop. */
  | { type: "stopped" };

/** done.code of a turn the input guard refused, or that fell in the cooldown after repeated refusals. */
export const BLOCKED = "blocked";

export const emptyUsage = (): Usage => ({ in: 0, out: 0 });

export function emptyConv(model = ""): ConvState {
  return { conv: "", model, items: [], running: false, waiting: "", usage: emptyUsage(), ns: "", goal: "", ctx: null };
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

function withTool(items: Item[], t: ToolEvent): Item[] {
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i]!;
    if (it.kind === "tool" && it.tool?.call === t.call) {
      const next = items.slice();
      next[i] = { kind: "tool", tool: t };
      return next;
    }
  }
  return [...items, { kind: "tool", tool: t }];
}

function withText(items: Item[], delta: string): Item[] {
  const last = items[items.length - 1];
  if (last && last.kind === "text") return [...items.slice(0, -1), { kind: "text", text: (last.text ?? "") + delta }];
  return [...items, { kind: "text", text: delta }];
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

function onEvent(s: ConvState, ev: AiEvent): ConvState {
  switch (ev.ev) {
    case "conv":
      return ev.conv ? { ...s, conv: ev.conv } : s;
    case "text":
      return ev.text ? { ...s, items: withText(s.items, ev.text) } : s;
    case "tool":
      return ev.tool ? { ...s, items: withTool(s.items, ev.tool) } : s;
    case "question":
      return ev.question ? { ...s, items: [...s.items, { kind: "question", question: ev.question }], waiting: "question" } : s;
    case "proposal":
      return ev.proposal ? { ...s, items: [...s.items, { kind: "proposal", proposal: ev.proposal }], waiting: "proposal" } : s;
    case "sys":
      return ev.text ? { ...s, items: [...s.items, { kind: "sys", text: ev.text }] } : s;
    case "done": {
      const end = ev.end ?? "answer";
      let items = settle(s.items);
      const text = end === "answer" || end === "question" || end === "proposal" ? "" : ev.note || defaultNote(end);
      if (text) items = [...items, { kind: ev.code === BLOCKED ? "notice" : "note", text }];
      const usage = ev.usage ? { in: s.usage.in + ev.usage.in, out: s.usage.out + ev.usage.out } : s.usage;
      const waiting: Waiting = end === "question" ? "question" : end === "proposal" ? "proposal" : "";
      return { ...s, items, running: false, waiting, usage, ctx: ev.ctx ?? s.ctx };
    }
  }
  return s;
}

export function reduce(s: ConvState, a: Act): ConvState {
  switch (a.type) {
    case "restore":
      return {
        conv: a.snap.id,
        model: a.snap.model || s.model,
        items: a.snap.items ?? [],
        running: a.snap.running,
        waiting: a.snap.waiting ?? "",
        usage: a.snap.usage ?? emptyUsage(),
        ns: a.snap.ns ?? "",
        goal: a.snap.goal ?? "",
        ctx: a.snap.ctx ?? null,
      };
    case "model":
      return { ...s, model: a.model };
    case "scope":
      return { ...s, ns: a.ns ?? s.ns, goal: a.goal ?? s.goal };
    case "reset":
      return emptyConv(a.model ?? s.model);
    case "asked":
      return { ...s, items: [...s.items, { kind: "user", text: a.text }], running: true, waiting: "" };
    case "compacting":
      return { ...s, running: true, waiting: "" };
    case "answered":
      return { ...s, items: [...s.items, { kind: "answer", text: a.text }], running: true, waiting: "" };
    case "decided": {
      const i = pendingProposalIndex(s);
      const items = s.items.slice();
      if (i >= 0) items[i] = { ...items[i]!, outcome: a.outcome as ItemOutcome };
      return { ...s, items, running: true, waiting: "" };
    }
    case "event":
      return onEvent(s, a.ev);
    case "failed":
      return { ...s, items: [...settle(s.items), { kind: "note", text: a.note }], running: false };
    case "stopped":
      return { ...s, items: [...settle(s.items), { kind: "note", text: defaultNote("stopped") }], running: false, waiting: "" };
  }
}

/** How many items the transcript draws; older ones are summarised by one line. */
export const MAX_SHOWN = 300;

export function shownItems(items: readonly Item[]): { hidden: number; from: number } {
  const hidden = Math.max(0, items.length - MAX_SHOWN);
  return { hidden, from: hidden };
}
