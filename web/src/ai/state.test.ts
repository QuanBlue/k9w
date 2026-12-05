import { describe, expect, it } from "vitest";
import { emptyConv, GONE, GONE_NOTE, MAX_SHOWN, pendingProposal, pendingQuestion, reduce, shownItems, type Act, type ConvState } from "./state";
import type { AiEvent, Card, Item, Snapshot } from "./wire";

const play = (s: ConvState, ...acts: Act[]) => acts.reduce(reduce, s);
const ev = (e: AiEvent): Act => ({ type: "event", ev: e });

const card: Card = {
  id: "p1",
  kind: "scale",
  gvr: "apps/v1/deployments",
  namespace: "default",
  name: "web",
  reason: "r",
  risk: "k",
  undo: "u",
  executable: true,
  typeName: false,
  replicasFrom: 1,
  replicasTo: 3,
  expires: "2026-11-29T10:10:00Z",
};

const tool = (state: "start" | "ok" | "error", note?: string) => ({ call: "c1", name: "logs", target: "logs web-0/app", state, ...(note ? { note } : {}) });

/** A whole turn as the server plays it: question first, then (after the answer) a proposal. */
const turn1: Act[] = [
  { type: "asked", text: "why does web-0 restart?" },
  ev({ ev: "conv", conv: "c-1" }),
  ev({ ev: "text", text: "Looking" }),
  ev({ ev: "text", text: " at the logs." }),
  ev({ ev: "tool", tool: tool("start") }),
  ev({ ev: "tool", tool: tool("ok", "200 lines") }),
  ev({ ev: "text", text: "It is OOMKilled." }),
  ev({ ev: "question", question: { id: "q1", text: "Was memory changed?", options: ["yes", "no"] } }),
  ev({ ev: "done", end: "question", usage: { in: 100, out: 20 } }),
];
const turn2: Act[] = [
  { type: "answered", text: "no" },
  ev({ ev: "proposal", proposal: card }),
  ev({ ev: "done", end: "proposal", usage: { in: 50, out: 10 } }),
];

describe("conversation reducer", () => {
  it("builds a transcript from a scripted turn", () => {
    let s = play(emptyConv("claude/opus"), ...turn1);
    expect(s.conv).toBe("c-1");
    expect(s.running).toBe(false);
    expect(s.waiting).toBe("question");
    expect(s.items.map((i) => i.kind)).toEqual(["user", "text", "tool", "text", "question"]);
    // deltas merged into one item, the tool replaced in place
    expect(s.items[1]).toEqual({ kind: "text", text: "Looking at the logs." });
    expect(s.items[2]!.tool).toEqual(tool("ok", "200 lines"));
    expect(pendingQuestion(s)?.id).toBe("q1");
    expect(s.usage).toEqual({ in: 100, out: 20 });

    s = play(s, ...turn2);
    expect(s.waiting).toBe("proposal");
    expect(pendingQuestion(s)).toBeNull();
    expect(pendingProposal(s)?.id).toBe("p1");
    expect(s.items.map((i) => i.kind).slice(-3)).toEqual(["question", "answer", "proposal"]);
    expect(s.usage).toEqual({ in: 150, out: 30 });

    s = play(s, { type: "decided", outcome: "done" });
    expect(s.running).toBe(true);
    expect(s.waiting).toBe("");
    expect(pendingProposal(s)).toBeNull();
    expect(s.items.at(-1)).toEqual({ kind: "proposal", proposal: card, outcome: "done" });

    s = play(s, ev({ ev: "text", text: "Scaled." }), ev({ ev: "done", end: "answer", usage: { in: 10, out: 5 } }));
    expect(s.running).toBe(false);
    expect(s.items.at(-1)).toEqual({ kind: "text", text: "Scaled." });
    expect(s.items.filter((i) => i.kind === "note")).toEqual([]);
  });

  it("drops a conversation the server no longer has, and keeps the transcript", () => {
    let s = play(emptyConv("claude/opus"), ...turn1, ...turn2);
    s = play(s, { type: "scope", ns: "default" }, { type: "decided", outcome: "failed" });
    // Another replica answers: it never heard of c-1.
    s = play(s, ev({ ev: "done", end: "error", code: GONE, note: "That conversation does not exist (any more)." }));
    expect(s.conv).toBe("");
    expect(s.running).toBe(false);
    expect(s.waiting).toBe("");
    expect(pendingProposal(s)).toBeNull();
    expect(s.usage).toEqual({ in: 0, out: 0 });
    expect(s.ctx).toBeNull();
    expect(s.ns).toBe("default"); // the next question carries the scope along
    expect(s.items[0]).toMatchObject({ kind: "user" });
    expect(s.items.at(-1)).toEqual({ kind: "note", text: GONE_NOTE });
    // The next question starts a conversation of its own.
    s = play(s, { type: "asked", text: "again" }, ev({ ev: "conv", conv: "c-2" }));
    expect(s.conv).toBe("c-2");
  });

  it("a read that fails replaces its start line with the error", () => {
    const s = play(emptyConv(), { type: "asked", text: "x" }, ev({ ev: "tool", tool: tool("start") }), ev({ ev: "tool", tool: tool("error", "forbidden") }));
    expect(s.items.filter((i) => i.kind === "tool")).toHaveLength(1);
    expect(s.items.at(-1)!.tool).toMatchObject({ state: "error", note: "forbidden" });
  });

  it("text after a tool starts a new item; a second tool call stays separate", () => {
    const s = play(
      emptyConv(),
      ev({ ev: "text", text: "a" }),
      ev({ ev: "tool", tool: { ...tool("ok"), call: "x" } }),
      ev({ ev: "text", text: "b" }),
      ev({ ev: "tool", tool: { ...tool("start"), call: "y" } }),
    );
    expect(s.items.map((i) => i.kind)).toEqual(["text", "tool", "text", "tool"]);
  });

  it.each([
    ["limit", "limit reached"],
    ["refusal", "declined"],
    ["stopped", "Stopped."],
    ["error", "provider"],
  ] as const)("done with end %s adds a note and clears waiting", (end, text) => {
    const s = play(emptyConv(), { type: "asked", text: "x" }, ev({ ev: "tool", tool: tool("start") }), ev({ ev: "done", end }));
    expect(s.running).toBe(false);
    expect(s.waiting).toBe("");
    expect(s.items.at(-1)!.kind).toBe("note");
    expect(s.items.at(-1)!.text).toContain(text);
    // a read that never finished is not left spinning
    expect(s.items.find((i) => i.kind === "tool")!.tool!.state).toBe("error");
  });

  it("the note of the server wins over the default", () => {
    const s = play(emptyConv(), ev({ ev: "done", end: "error", note: "provider said: overloaded", code: "provider" }));
    expect(s.items.at(-1)).toEqual({ kind: "note", text: "provider said: overloaded" });
  });

  it("done with end answer adds no note", () => {
    const s = play(emptyConv(), ev({ ev: "text", text: "hi" }), ev({ ev: "done", end: "answer" }));
    expect(s.items).toHaveLength(1);
  });

  it("a broken stream ends the turn with a note; stop does too", () => {
    const f = play(emptyConv(), { type: "asked", text: "x" }, { type: "failed", note: "connection lost" });
    expect(f.running).toBe(false);
    expect(f.items.at(-1)).toEqual({ kind: "note", text: "connection lost" });
    const st = play(emptyConv(), { type: "asked", text: "x" }, { type: "stopped" });
    expect(st.running).toBe(false);
    expect(st.items.at(-1)!.kind).toBe("note");
  });

  it("a snapshot restores what the live events built", () => {
    const live = play(emptyConv("claude/opus"), ...turn1, ...turn2, { type: "decided", outcome: "rejected", detail: "no thanks" });
    const done = play(live, ev({ ev: "text", text: "OK, leaving it." }), ev({ ev: "done", end: "answer" }));
    // what the server stores for the same conversation
    const items: Item[] = [
      { kind: "user", text: "why does web-0 restart?" },
      { kind: "text", text: "Looking at the logs." },
      { kind: "tool", tool: tool("ok", "200 lines") },
      { kind: "text", text: "It is OOMKilled." },
      { kind: "question", question: { id: "q1", text: "Was memory changed?", options: ["yes", "no"] } },
      { kind: "answer", text: "no" },
      { kind: "proposal", proposal: card, outcome: "rejected" },
      { kind: "text", text: "OK, leaving it." },
    ];
    const snap: Snapshot = { id: "c-1", model: "claude/opus", items, waiting: "", running: false, usage: { in: 150, out: 30 } };
    expect(reduce(emptyConv(), { type: "restore", snap })).toEqual(done);
  });

  it("restoring a conversation that waits shows the pending question and proposal", () => {
    const q = reduce(emptyConv(), {
      type: "restore",
      snap: { id: "c", model: "m", items: [{ kind: "question", question: { id: "q", text: "t", options: [] } }], waiting: "question", running: false, usage: { in: 0, out: 0 } },
    });
    expect(pendingQuestion(q)?.id).toBe("q");
    const p = reduce(emptyConv(), {
      type: "restore",
      snap: { id: "c", model: "m", items: [{ kind: "proposal", proposal: card }], waiting: "proposal", running: false, usage: { in: 0, out: 0 } },
    });
    expect(pendingProposal(p)?.id).toBe("p1");
  });

  it("a decided proposal is no longer pending even if waiting says so", () => {
    const s = reduce(emptyConv(), {
      type: "restore",
      snap: { id: "c", model: "m", items: [{ kind: "proposal", proposal: card, outcome: "expired" }], waiting: "proposal", running: false, usage: { in: 0, out: 0 } },
    });
    expect(pendingProposal(s)).toBeNull();
  });

  it("reset keeps the model, model changes the next turn's model", () => {
    const s = play(emptyConv("a/b"), ...turn1, { type: "reset" });
    expect(s).toEqual(emptyConv("a/b"));
    expect(play(s, { type: "model", model: "c/d" }).model).toBe("c/d");
  });

  it("draws at most MAX_SHOWN items and says how many it hides", () => {
    expect(shownItems(new Array(10))).toEqual({ hidden: 0, from: 0 });
    expect(shownItems(new Array(MAX_SHOWN + 25))).toEqual({ hidden: 25, from: 25 });
  });

  it("scope keeps the namespace and the goal; restore takes them from the server; reset clears them", () => {
    let s = reduce(emptyConv("m"), { type: "scope", ns: "prod" });
    s = reduce(s, { type: "scope", goal: "keep it up" });
    expect(s).toMatchObject({ ns: "prod", goal: "keep it up" });
    s = reduce(s, { type: "scope", ns: "" });
    expect(s).toMatchObject({ ns: "", goal: "keep it up" });
    const r = reduce(s, { type: "restore", snap: { id: "c1", model: "m", items: [], waiting: "", running: false, usage: { in: 0, out: 0 }, ns: "dev", goal: "g" } });
    expect(r).toMatchObject({ conv: "c1", ns: "dev", goal: "g" });
    expect(reduce(r, { type: "reset" })).toMatchObject({ conv: "", ns: "", goal: "" });
  });
});

describe("context and compaction", () => {
  it("done carries the context estimate, which later events keep", () => {
    const s = play(emptyConv(), { type: "asked", text: "x" }, ev({ ev: "text", text: "a" }), ev({ ev: "done", end: "answer", ctx: { used: 2300, max: 10000 } }));
    expect(s.ctx).toEqual({ used: 2300, max: 10000 });
    expect(play(s, { type: "asked", text: "y" }).ctx).toEqual({ used: 2300, max: 10000 });
    expect(reduce(s, { type: "reset" }).ctx).toBeNull();
  });
  it("a reloaded conversation has its context", () => {
    const snap: Snapshot = { id: "c", model: "m", items: [], waiting: "", running: false, usage: { in: 0, out: 0 }, ctx: { used: 5, max: 10 } };
    expect(reduce(emptyConv(), { type: "restore", snap }).ctx).toEqual({ used: 5, max: 10 });
  });
  it("/compact runs a turn whose sys line is a dim item, not a warning", () => {
    const s = play(emptyConv(), { type: "compacting" });
    expect(s.running).toBe(true);
    const done = play(s, ev({ ev: "sys", text: "context compacted: ~9000 → ~2000 tokens" }), ev({ ev: "done", end: "answer", ctx: { used: 2000, max: 10000 } }));
    expect(done.running).toBe(false);
    expect(done.items).toEqual([{ kind: "sys", text: "context compacted: ~9000 → ~2000 tokens" }]);
  });
});

describe("timing a turn", () => {
  const T = 1_700_000_000_000;
  it("stamps items and closes the turn with a summary line when it has a clock", () => {
    let s = reduce(emptyConv("m"), { type: "asked", text: "hi", at: T });
    expect(s.turn).toEqual({ t0: T, last: T, chars: 0 });
    s = reduce(s, { type: "event", ev: { ev: "tool", tool: tool("start") }, at: T + 1000 });
    s = reduce(s, { type: "event", ev: { ev: "tool", tool: { ...tool("ok", "3 lines"), ms: 400 } }, at: T + 1500 });
    s = reduce(s, { type: "event", ev: { ev: "text", text: "Hello" }, at: T + 2000 });
    s = reduce(s, { type: "event", ev: { ev: "text", text: " there" }, at: T + 3000 });
    expect(s.turn).toEqual({ t0: T, last: T + 3000, chars: 11 });
    expect(s.items[1]).toMatchObject({ kind: "tool", at: T + 1000, end: T + 1500 });
    expect(s.items[2]).toMatchObject({ kind: "text", text: "Hello there", at: T + 2000, end: T + 3000 });
    s = reduce(s, { type: "event", ev: { ev: "done", end: "answer", usage: { in: 10, out: 5 } }, at: T + 4000 });
    expect(s.turn).toBeNull();
    expect(s.items.at(-1)).toMatchObject({ kind: "summary", tone: "ok", at: T, end: T + 4000, usage: { in: 10, out: 5 } });
    expect(s.items.at(-1)!.text).toMatch(/^Worked for 4s · done \d\d:\d\d$/);
  });
  it("says stopped and failed, and skips the line for a refused input", () => {
    const asked = () => reduce(emptyConv("m"), { type: "asked", text: "hi", at: T });
    expect(reduce(asked(), { type: "stopped", at: T + 4000 }).items.at(-1)).toMatchObject({ kind: "summary", text: "Stopped after 4s", tone: "stop" });
    expect(reduce(asked(), { type: "failed", note: "x", at: T + 3000 }).items.at(-1)).toMatchObject({ kind: "summary", text: "Failed after 3s", tone: "fail" });
    const blocked = reduce(asked(), { type: "event", ev: { ev: "done", end: "answer", code: "blocked", note: "no" }, at: T + 100 });
    expect(blocked.items.some((i) => i.kind === "summary")).toBe(false);
  });
});

describe("revision", () => {
  it("comes from done and from a snapshot, and goes with a gone conversation", () => {
    let s = play(emptyConv("m"), { type: "asked", text: "q" }, ev({ ev: "conv", conv: "c-1" }), ev({ ev: "done", end: "answer", rev: "1.a" }));
    expect(s.rev).toBe("1.a");
    s = play(s, { type: "asked", text: "q2" }, ev({ ev: "done", end: "error", code: "busy", note: "busy" }));
    expect(s.rev).toBe("1.a"); // a refused turn keeps it
    s = play(s, { type: "restore", snap: { id: "c-1", rev: "4.d", model: "m", items: [], waiting: "", running: false, usage: { in: 0, out: 0 } } });
    expect(s.rev).toBe("4.d");
    s = play(s, { type: "asked", text: "q3" }, ev({ ev: "done", end: "error", code: GONE }));
    expect(s.rev).toBe("");
  });
});

describe("state remaining edge cases", () => {
  it("covers defaultNote default, pendingProposalIndex/pendingQuestion empty cases, and unknown event", async () => {
    const { defaultNote, pendingProposalIndex, pendingQuestion } = await import("./state");
    expect(defaultNote("answer")).toBe("");

    const base = emptyConv();
    expect(pendingProposalIndex({ ...base, waiting: "proposal", items: [{ kind: "text", text: "x" }] })).toBe(-1);
    expect(pendingQuestion({ ...base, waiting: "question", items: [{ kind: "answer", text: "yes" }] })).toBeNull();
    expect(pendingQuestion({ ...base, waiting: "question", items: [{ kind: "text", text: "x" }] })).toBeNull();

    const same = reduce(base, { type: "event", ev: { ev: "unknown_ev" } as any });
    expect(same).toBe(base);

    // withText on a last text item with undefined text and undefined at
    const t1 = reduce({ ...base, items: [{ kind: "text" }] }, { type: "event", ev: { ev: "text", text: "hi" }, at: 100 });
    expect(t1.items[0]).toEqual({ kind: "text", text: "hi", at: 100, end: 100 });

    // pendingProposal / pendingQuestion when item lacks payload
    expect(pendingProposal({ ...base, waiting: "proposal", items: [{ kind: "proposal" }] })).toBeNull();
    expect(pendingQuestion({ ...base, waiting: "question", items: [{ kind: "question" }] })).toBeNull();

    // onEvent with missing payloads is a no-op; text event with turn & missing text; done with missing end & guard_blocked
    const withTurn = { ...base, turn: { t0: 10, last: 10, chars: 0 } };
    expect(reduce(withTurn, { type: "event", ev: { ev: "conv" }, at: 20 }).conv).toBe("");
    expect(reduce(withTurn, { type: "event", ev: { ev: "text" }, at: 20 }).items).toEqual([]);
    expect(reduce(withTurn, { type: "event", ev: { ev: "tool" }, at: 20 }).items).toEqual([]);
    expect(reduce(withTurn, { type: "event", ev: { ev: "question" }, at: 20 }).items).toEqual([]);
    expect(reduce(withTurn, { type: "event", ev: { ev: "proposal" }, at: 20 }).items).toEqual([]);
    expect(reduce(withTurn, { type: "event", ev: { ev: "sys" }, at: 20 }).items).toEqual([]);
    const doneNoEnd = reduce(withTurn, { type: "event", ev: { ev: "done" }, at: 20 });
    expect(doneNoEnd.running).toBe(false);
    const blocked = reduce(withTurn, { type: "event", ev: { ev: "done", end: "error", code: "blocked", note: "blocked" }, at: 20 });
    expect(blocked.items[0]).toEqual({ kind: "notice", text: "blocked" });

    // restore with missing optional fields
    const restored = reduce(base, { type: "restore", snap: { id: "c1", running: false } as any });
    expect(restored.items).toEqual([]);
    expect(restored.waiting).toBe("");
    expect(restored.usage).toEqual({ in: 0, out: 0 });

    // decided when there is no pending proposal
    const dec = reduce(base, { type: "decided", outcome: "rejected" });
    expect(dec.items).toEqual([]);
  });
});
