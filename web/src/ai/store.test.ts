import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCsrfToken } from "../api";
import { DEFAULT_CLUSTER, setCurrentCluster } from "../cluster";
import type { StreamFrame } from "../ws/protocol";
import type { StreamHandlers, WsClient } from "../ws/client";
import { PROPOSAL_HEADER } from "./propose";
import { pendingProposal } from "./state";
import { aiStore, disposeAiStore, refreshAiInfo } from "./store";
import type { AiEvent, Card } from "./wire";

const card: Card = {
  id: "prop-1",
  kind: "apply",
  gvr: "v1/configmaps",
  namespace: "default",
  name: "cm",
  before: "a: 1\n",
  after: "a: 2\n",
  reason: "",
  risk: "",
  undo: "",
  executable: true,
  typeName: false,
  expires: new Date(Date.now() + 600_000).toISOString(),
};

interface Opened {
  open: { op: string; ai?: { kind: string; proposal?: string; outcome?: string; detail?: string } };
  h: StreamHandlers;
}

function fakeWs() {
  const opened: Opened[] = [];
  const ws = {
    openStream(open: Opened["open"], h: StreamHandlers) {
      opened.push({ open, h });
      return { close() {} };
    },
  } as unknown as WsClient;
  const emit = (ev: AiEvent) => opened.at(-1)!.h.onFrame({ id: "1", t: "ai", ...ev } as StreamFrame);
  return { ws, opened, emit };
}

interface Call {
  url: string;
  headers: Record<string, string>;
  body: string | undefined;
}
function fakeFetch(answers: Response[]) {
  const calls: Call[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    calls.push({ url, headers: init.headers as Record<string, string>, body: init.body as string | undefined });
    return answers.shift() ?? new Response("{}", { status: 200 });
  });
  return calls;
}
const err = (status: number, code: string, message = code) => new Response(JSON.stringify({ error: { code, message } }), { status });

/** A store with an apply card waiting for the person. */
function withCard() {
  const f = fakeWs();
  const st = aiStore(f.ws);
  st.ask("change it");
  f.emit({ ev: "conv", conv: "c1" });
  f.emit({ ev: "proposal", proposal: card });
  f.emit({ ev: "done", end: "proposal" });
  expect(pendingProposal(st.state())?.id).toBe("prop-1");
  return { ...f, st };
}

describe("conflict state of a proposal card", () => {
  beforeEach(() => setCsrfToken("csrf-1"));
  afterEach(() => {
    disposeAiStore();
    setCsrfToken("");
    vi.unstubAllGlobals();
  });

  it("an apply_conflict keeps the proposal open: the message is kept, nothing is decided, the model is not told", async () => {
    const { st, opened } = withCard();
    const calls = fakeFetch([err(409, "apply_conflict", 'conflict with "kubectl": .data.mode')]);
    await st.confirm();
    expect(st.conflicts()).toEqual({ "prop-1": 'conflict with "kubectl": .data.mode' });
    expect(st.details()).toEqual({});
    expect(st.executing()).toBe(false);
    expect(pendingProposal(st.state())?.id).toBe("prop-1");
    expect(st.state().waiting).toBe("proposal");
    expect(st.state().running).toBe(false);
    expect(opened).toHaveLength(1); // no result turn
    expect(calls).toHaveLength(1);
  });

  it("force is refused when no conflict was seen: nothing is sent", async () => {
    const { st, opened } = withCard();
    const calls = fakeFetch([]);
    await st.confirm(true);
    expect(calls).toHaveLength(0);
    expect(opened).toHaveLength(1);
    expect(pendingProposal(st.state())).not.toBeNull();
  });

  it("the forced retry goes with the same proposal, then the outcome is decided and reported", async () => {
    const { st, opened } = withCard();
    const calls = fakeFetch([err(409, "apply_conflict", "conflict"), new Response("{}", { status: 200 })]);
    await st.confirm();
    await st.confirm(true);
    expect(calls).toHaveLength(2);
    expect(calls[1]!.url).toBe(calls[0]!.url + "&force=true");
    expect(calls[1]!.body).toBe(calls[0]!.body);
    expect(calls[1]!.headers[PROPOSAL_HEADER]).toBe("prop-1");
    expect(pendingProposal(st.state())).toBeNull();
    expect(st.state().items.find((i) => i.kind === "proposal")!.outcome).toBe("done");
    expect(st.state().running).toBe(true);
    expect(opened).toHaveLength(2);
    expect(opened[1]!.open.ai).toMatchObject({ kind: "result", proposal: "prop-1", outcome: "done" });
  });

  it("a second conflict on the forced retry is a plain failure, reported to the model", async () => {
    const { st, opened } = withCard();
    fakeFetch([err(409, "apply_conflict", "c1"), err(409, "apply_conflict", "c2")]);
    await st.confirm();
    await st.confirm(true);
    expect(st.state().items.find((i) => i.kind === "proposal")!.outcome).toBe("failed");
    expect(st.details()["prop-1"]).toContain("c2");
    expect(st.conflicts()["prop-1"]).toBe("c1"); // not replaced: the card is decided
    expect(opened[1]!.open.ai).toMatchObject({ kind: "result", outcome: "failed" });
    expect(opened[1]!.open.ai!.detail).toContain("c2");
  });

  it("proposal_stale and proposal_mismatch decide the card as failed with the server's text", async () => {
    for (const [code, text, detail] of [
      ["proposal_stale", "the object changed after this proposal was made", "the object changed after this proposal was made"],
      ["proposal_mismatch", "differs", "this proposal is no longer valid"],
    ] as const) {
      const { st, opened } = withCard();
      fakeFetch([err(409, code, text)]);
      await st.confirm();
      expect(st.conflicts()).toEqual({});
      expect(st.state().items.find((i) => i.kind === "proposal")!.outcome).toBe("failed");
      expect(st.details()["prop-1"]).toBe(detail);
      expect(opened.at(-1)!.open.ai).toMatchObject({ kind: "result", outcome: "failed", detail });
      disposeAiStore();
    }
  });

  it("a new conversation forgets the conflicts", async () => {
    const { st } = withCard();
    fakeFetch([err(409, "apply_conflict", "c")]);
    await st.confirm();
    expect(Object.keys(st.conflicts())).toEqual(["prop-1"]);
    st.newConversation();
    expect(st.conflicts()).toEqual({});
    expect(st.state().items).toEqual([]);
  });

  it("cancelling step-up during confirm leaves the proposal pending and retryable", async () => {
    const { st } = withCard();
    fakeFetch([err(401, "stepup_required")]);
    const p = st.confirm();
    const { finishStepUp, stepUpPending } = await import("../auth/stepup");
    await vi.waitFor(() => expect(stepUpPending()).toBe(true));
    finishStepUp(false);
    await p;
    expect(st.state().items.find((i) => i.kind === "proposal")!.outcome).toBeUndefined();
    expect(st.state().waiting).toBe("proposal");
    disposeAiStore();
  });

  it("stopping a turn keeps the text that was already shown, then the note", () => {
    const f = fakeWs();
    const st = aiStore(f.ws);
    st.ask("talk");
    f.emit({ ev: "text", text: "slow0 slow1 " });
    st.stop();
    expect(st.state().items.map((i) => [i.kind, i.text])).toEqual([
      ["user", "talk"],
      ["text", "slow0 slow1 "],
      ["note", "Stopped."],
      ["summary", expect.stringMatching(/^Stopped after \d+s$/)],
    ]);
  });
});

describe("/compact", () => {
  it("sends a compact turn for the open conversation, and only when idle", () => {
    const f = fakeWs();
    const st = aiStore(f.ws);
    st.compact(); // no conversation yet
    expect(f.opened).toHaveLength(0);
    st.ask("q");
    f.emit({ ev: "conv", conv: "c1" });
    st.compact(); // a turn is running
    expect(f.opened).toHaveLength(1);
    f.emit({ ev: "done", end: "answer" });
    st.compact();
    expect(f.opened).toHaveLength(2);
    expect(f.opened[1]!.open).toMatchObject({ op: "ai", ai: { kind: "compact", conv: "c1", text: "" } });
    expect(st.state().running).toBe(true);
    f.emit({ ev: "sys", text: "context compacted: ~10 → ~5 tokens" });
    f.emit({ ev: "done", end: "answer", ctx: { used: 5, max: 100 } });
    expect(st.state().items.at(-1)).toEqual({ kind: "sys", text: "context compacted: ~10 → ~5 tokens" });
    expect(st.state().ctx).toEqual({ used: 5, max: 100 });
  });
});

describe("revision of the conversation (ADR 0014)", () => {
  afterEach(() => {
    disposeAiStore();
    vi.unstubAllGlobals();
  });

  it("sends the revision of the last done, and reloads the conversation after a conflict", async () => {
    const f = fakeWs();
    const st = aiStore(f.ws);
    st.ask("q1");
    expect(f.opened[0]!.open.ai).not.toHaveProperty("rev");
    f.emit({ ev: "conv", conv: "c1" });
    f.emit({ ev: "done", end: "answer", rev: "1.aa" });
    expect(st.state().rev).toBe("1.aa");
    st.ask("q2");
    expect(f.opened[1]!.open).toMatchObject({ op: "ai", ai: { conv: "c1", rev: "1.aa" } });

    // Another tab went on: the server refuses, the store reads the conversation again.
    const snap = { id: "c1", rev: "3.cc", model: "p/m", items: [{ kind: "user", text: "from the other tab" }], waiting: "", running: false, usage: { in: 1, out: 1 } };
    const calls = fakeFetch([new Response(JSON.stringify(snap), { status: 200 })]);
    f.emit({ ev: "done", end: "error", code: "conflict", note: "This conversation was just updated in another tab or window. Reload it to continue." });
    await vi.waitFor(() => expect(st.state().rev).toBe("3.cc"));
    expect(calls[0]!.url).toContain("/api/ai/conversations/c1");
    expect(st.state().items[0]).toEqual({ kind: "user", text: "from the other tab" });
    expect(st.state().items.at(-1)).toMatchObject({ kind: "note" });
    st.ask("q3");
    expect(f.opened[2]!.open).toMatchObject({ ai: { conv: "c1", rev: "3.cc" } });
  });
});

describe("the conversation a reload takes back", () => {
  afterEach(() => {
    disposeAiStore();
    vi.unstubAllGlobals();
  });

  /** A Storage over a map, as the tests run without a browser. */
  function memStorage(): Storage {
    const m = new Map<string, string>();
    return {
      get length() {
        return m.size;
      },
      clear: () => m.clear(),
      getItem: (k) => m.get(k) ?? null,
      key: (i) => [...m.keys()][i] ?? null,
      removeItem: (k) => void m.delete(k),
      setItem: (k, v) => void m.set(k, String(v)),
    };
  }

  // The store reads the conversation of the tab after the panel opens; the person may act first.
  function slowLoad() {
    const session = memStorage();
    session.setItem("k9w.ai.conv", "old");
    vi.stubGlobal("sessionStorage", session);
    vi.stubGlobal("localStorage", memStorage());
    let release!: () => void;
    const held = new Promise<void>((r) => (release = r));
    const snap = { id: "old", rev: "1.aa", model: "p/m", items: [{ kind: "user", text: "the old question" }], waiting: "", running: false, usage: { in: 1, out: 1 } };
    vi.stubGlobal("fetch", async (url: string) => {
      if (url.includes("/api/ai/config")) return new Response(JSON.stringify({ models: [{ ref: "p/m", label: "m" }] }), { status: 200 });
      await held;
      return new Response(JSON.stringify(snap), { status: 200 });
    });
    return release;
  }

  it("is taken back when the person has not acted yet", async () => {
    slowLoad()();
    const st = aiStore(fakeWs().ws);
    await st.load();
    expect(st.state().conv).toBe("old");
  });

  it("does not replace a goal set, a new conversation or a question asked before it arrived", async () => {
    const acts: ((st: ReturnType<typeof aiStore>) => void)[] = [
      (st) => st.scope({ goal: "keep it up" }),
      (st) => st.newConversation(),
      (st) => st.ask("a new question"),
    ];
    for (const act of acts) {
      const release = slowLoad();
      const st = aiStore(fakeWs().ws);
      const loading = st.load();
      await vi.waitFor(() => expect(st.info()).toBeTruthy());
      act(st);
      release();
      await loading;
      expect(st.state().conv).not.toBe("old");
      expect(st.state().items.some((i) => "text" in i && i.text === "the old question")).toBe(false);
      disposeAiStore();
    }
  });
});


describe("aiStore full lifecycle and edge cases", () => {
  afterEach(() => {
    disposeAiStore();
    setCsrfToken("");
    vi.unstubAllGlobals();
  });

  function memStorage(): Storage {
    const m = new Map<string, string>();
    return {
      get length() {
        return m.size;
      },
      clear: () => m.clear(),
      getItem: (k) => m.get(k) ?? null,
      key: (i) => [...m.keys()][i] ?? null,
      removeItem: (k) => void m.delete(k),
      setItem: (k, v) => void m.set(k, String(v)),
    };
  }

  it("handles storage getters and writes throwing without crashing", async () => {
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      get() {
        throw new Error("blocked");
      },
    });
    Object.defineProperty(globalThis, "sessionStorage", {
      configurable: true,
      get() {
        throw new Error("blocked");
      },
    });
    const f = fakeWs();
    const st = aiStore(f.ws);
    st.setModel("p/m");
    st.ask("hi");
    f.emit({ ev: "conv", conv: "c1" });
    expect(st.state().conv).toBe("c1");
    delete (globalThis as any).localStorage;
    delete (globalThis as any).sessionStorage;

    const throwing: Storage = {
      length: 0,
      clear: () => {},
      getItem: () => null,
      key: () => null,
      setItem: () => {
        throw new Error("quota");
      },
      removeItem: () => {
        throw new Error("quota");
      },
    };
    vi.stubGlobal("localStorage", throwing);
    vi.stubGlobal("sessionStorage", throwing);
    st.setModel("p/m2");
    st.newConversation();
    expect(st.state().model).toBe("p/m2");
  });

  it("keeps the conversation of the tab when it cannot be read for a moment", async () => {
    const session = memStorage();
    session.setItem("k9w.ai.conv", "c1");
    vi.stubGlobal("localStorage", memStorage());
    vi.stubGlobal("sessionStorage", session);
    vi.stubGlobal("fetch", async (url: string) =>
      url.includes("/api/ai/config") ? new Response(JSON.stringify({ models: [{ ref: "p/m1", label: "M1" }] }), { status: 200 }) : err(503, "unavailable", "try again"),
    );
    await aiStore(fakeWs().ws).load();
    expect(session.getItem("k9w.ai.conv")).toBe("c1");
  });

  it("loads info, handles feature_disabled, errors with retry, refresh, and refreshAiInfo", async () => {
    await expect(refreshAiInfo()).resolves.toBeUndefined();

    const local = memStorage();
    const session = memStorage();
    session.setItem("k9w.ai.conv", "bad-conv");
    vi.stubGlobal("localStorage", local);
    vi.stubGlobal("sessionStorage", session);

    let step = 0;
    vi.stubGlobal("fetch", async (url: string) => {
      if (url.includes("/api/ai/config")) {
        step++;
        if (step === 1) return err(500, "internal", "boom");
        if (step === 2) return new Response(JSON.stringify({ models: [{ ref: "p/m1", label: "M1" }, { ref: "p/m2", label: "M2" }] }), { status: 200 });
        if (step === 3) return new Response(JSON.stringify({ models: [{ ref: "p/m1", label: "M1", unavailable: true }, { ref: "p/m2", label: "M2" }] }), { status: 200 });
        if (step === 4) return err(500, "internal", "refresh-err");
        return err(403, "feature_disabled", "off");
      }
      return err(404, "not_found", "gone");
    });

    const f = fakeWs();
    const st = aiStore(f.ws);
    await st.load();
    expect(st.loadError()).toContain("boom");

    await st.load();
    expect(st.loadError()).toBe("");
    expect(st.model()?.ref).toBe("p/m1");
    expect(session.getItem("k9w.ai.conv")).toBeNull();

    await st.load();
    await vi.waitFor(() => expect(st.state().model).toBe("p/m2"));

    await refreshAiInfo();
    expect(st.state().model).toBe("p/m2");

    await st.refresh();
    expect(st.info()).toBeNull();
    expect(st.state().model).toBe("");

    const f2 = fakeWs();
    const st2 = aiStore(f2.ws);
    expect(st2).not.toBe(st);
    expect(aiStore(f2.ws)).toBe(st2);
    await st2.load();
    expect(st2.info()).toBeNull();
  });

  it("handles disconnect resync, conflict reload, GONE, and post-dispose frames", async () => {
    const session = memStorage();
    vi.stubGlobal("sessionStorage", session);
    const f = fakeWs();
    const st = aiStore(f.ws);

    st.ask("q0");
    f.opened.at(-1)!.h.onFrame({ id: "1", t: "err", code: "bad", message: "bad msg" } as unknown as StreamFrame);
    expect(st.state().items.at(-1)).toMatchObject({ kind: "summary" });

    st.ask("q0b");
    f.opened.at(-1)!.h.onFrame({ id: "1", t: "err", code: "E42" } as unknown as StreamFrame);
    expect(st.state().items.some((i) => i.kind === "note" && i.text === "error E42")).toBe(true);

    st.ask("q0c");
    f.opened.at(-1)!.h.onFrame({ id: "1", t: "ping" } as unknown as StreamFrame);
    expect(st.state().running).toBe(true);

    f.opened.at(-1)!.h.onFrame({ id: "1", t: "err", code: "x", reason: "disconnected" } as unknown as StreamFrame);
    expect(st.state().running).toBe(false);

    st.ask("q0d");
    f.emit({ ev: "done", end: "error", code: "conflict", note: "c" });

    st.ask("q1");
    f.emit({ ev: "conv", conv: "c1" });
    expect(session.getItem("k9w.ai.conv")).toBe("c1");
    const snap = { id: "c1", rev: "2.bb", model: "p/m", items: [{ kind: "user", text: "resynced" }], waiting: "", running: false, usage: { in: 1, out: 1 } };
    fakeFetch([new Response(JSON.stringify(snap), { status: 200 })]);
    f.opened.at(-1)!.h.onFrame({ id: "1", t: "err", code: "x", reason: "disconnected" } as unknown as StreamFrame);
    await vi.waitFor(() => expect(st.state().rev).toBe("2.bb"));

    st.ask("q2");
    fakeFetch([err(404, "not_found")]);
    f.opened.at(-1)!.h.onFrame({ id: "1", t: "err", code: "x", reason: "disconnected" } as unknown as StreamFrame);
    await vi.waitFor(() => expect(st.state().conv).toBe(""));
    expect(session.getItem("k9w.ai.conv")).toBeNull();

    st.ask("q3");
    f.emit({ ev: "conv", conv: "c3" });
    fakeFetch([err(500, "internal")]);
    f.opened.at(-1)!.h.onFrame({ id: "1", t: "err", code: "x", reason: "disconnected" } as unknown as StreamFrame);
    await vi.waitFor(() => expect(st.state().running).toBe(false));
    expect(st.state().conv).toBe("c3");

    st.ask("q4");
    fakeFetch([err(404, "not_found")]);
    f.emit({ ev: "done", end: "error", code: "conflict", note: "conflict" });
    await vi.waitFor(() => expect(st.state().conv).toBe(""));

    st.ask("q5");
    f.emit({ ev: "conv", conv: "c5" });
    fakeFetch([err(500, "internal")]);
    f.emit({ ev: "done", end: "error", code: "conflict", note: "conflict" });
    await Promise.resolve();
    expect(st.state().conv).toBe("c5");

    st.ask("q6");
    f.emit({ ev: "done", end: "error", code: "not_found", note: "gone" });
    expect(session.getItem("k9w.ai.conv")).toBeNull();

    const lastHandler = f.opened.at(-1)!.h;
    st.dispose();
    lastHandler.onFrame({ id: "1", t: "ai", ev: "text", text: "ignored" } as StreamFrame);
  });

  it("covers ask guards/options, answer, reject, stop guard, confirm guard, and open()", async () => {
    const session = memStorage();
    vi.stubGlobal("sessionStorage", session);
    const f = fakeWs();
    const st = aiStore(f.ws);

    st.ask("   ");
    st.answer("x");
    st.reject("no");
    await st.confirm();
    st.stop();
    expect(f.opened).toHaveLength(0);

    st.scope({ ns: "prod", goal: "fix pods" });
    st.ask("check it", { kind: "pod", name: "web-1" } as any, [{ kind: "Pod", name: "web-1", namespace: "prod" } as any]);
    expect(f.opened[0]!.open.ai).toMatchObject({ kind: "ask", ns: "prod", goal: "fix pods", mentions: [{ kind: "Pod", name: "web-1", namespace: "prod" }] });
    st.ask("second");
    expect(f.opened).toHaveLength(1);

    f.emit({ ev: "conv", conv: "c1" });
    f.emit({ ev: "question", question: { id: "q1", text: "Which?", options: ["optA", "optB"] } });
    f.emit({ ev: "done", end: "question" });
    st.answer("", 0);
    expect(f.opened.at(-1)!.open.ai).toMatchObject({ kind: "answer", question: "q1", choice: 0, text: "" });
    expect(st.state().items.some((i) => i.kind === "answer" && i.text === "optA")).toBe(true);

    f.emit({ ev: "question", question: { id: "q2", text: "Which?", options: ["optA"] } });
    f.emit({ ev: "done", end: "question" });
    st.answer("", 5);
    expect(st.state().items.some((i) => i.kind === "answer" && i.text === "6")).toBe(true);

    f.emit({ ev: "question", question: { id: "q3", text: "Free?", options: [] } });
    f.emit({ ev: "done", end: "question" });
    st.answer("custom text");
    expect(f.opened.at(-1)!.open.ai).toMatchObject({ kind: "answer", question: "q3", text: "custom text" });

    f.emit({ ev: "proposal", proposal: card });
    f.emit({ ev: "done", end: "proposal" });
    st.reject("  not now  ");
    expect(st.details()["prop-1"]).toBe("not now");
    expect(f.opened.at(-1)!.open.ai).toMatchObject({ kind: "result", proposal: "prop-1", outcome: "rejected", detail: "not now" });

    f.emit({ ev: "proposal", proposal: { ...card, id: "prop-2" } });
    f.emit({ ev: "done", end: "proposal" });
    st.reject();
    expect(st.details()["prop-2"]).toBeUndefined();
    expect(f.opened.at(-1)!.open.ai).toMatchObject({ kind: "result", proposal: "prop-2", outcome: "rejected", detail: "" });

    fakeFetch([
      new Response(JSON.stringify({ models: [{ ref: "p/m1", label: "M1" }] }), { status: 200 }),
      new Response(JSON.stringify({ id: "c-open", rev: "1.a", model: "p/m1", items: [], waiting: "", running: false, usage: { in: 0, out: 0 } }), { status: 200 }),
      new Response(JSON.stringify({ id: "c-open2", rev: "1.b", model: "unknown/m", items: [], waiting: "", running: false, usage: { in: 0, out: 0 } }), { status: 200 }),
    ]);
    await st.load();
    await st.open("c-open");
    expect(st.state().conv).toBe("c-open");
    expect(st.state().model).toBe("p/m1");
    expect(session.getItem("k9w.ai.conv")).toBe("c-open");

    await st.open("c-open2");
    expect(st.state().conv).toBe("c-open2");
    expect(st.state().model).toBe("p/m1");
  });

  it("handles disposal mid-flight in load, open, and confirm", async () => {
    let release!: () => void;
    const held = new Promise<void>((r) => (release = r));
    vi.stubGlobal("fetch", async () => {
      await held;
      return new Response(JSON.stringify({ models: [{ ref: "p/m", label: "M" }] }), { status: 200 });
    });
    const st1 = aiStore(fakeWs().ws);
    const p1 = st1.load();
    st1.dispose();
    release();
    await p1;
    expect(st1.info()).toBeUndefined();

    let release2!: () => void;
    const held2 = new Promise<void>((r) => (release2 = r));
    vi.stubGlobal("fetch", async () => {
      await held2;
      return new Response(JSON.stringify({ id: "c9", rev: "1", model: "p/m", items: [], waiting: "", running: false, usage: { in: 0, out: 0 } }), { status: 200 });
    });
    const st2 = aiStore(fakeWs().ws);
    const p2 = st2.open("c9");
    st2.dispose();
    release2();
    await p2;
    expect(st2.state().conv).toBe("");

    setCsrfToken("csrf-1");
    let release3!: () => void;
    const held3 = new Promise<void>((r) => (release3 = r));
    const { st: st3 } = withCard();
    vi.stubGlobal("fetch", async () => {
      await held3;
      return new Response("{}", { status: 200 });
    });
    const p3 = st3.confirm();
    st3.dispose();
    release3();
    await p3;
    expect(st3.executing()).toBe(true);
  });
});

describe("aiStore remaining branch coverage", () => {
  afterEach(() => {
    disposeAiStore();
    vi.unstubAllGlobals();
  });

  it("keeps existing valid model on load/refresh, restores unknown snap model, handles !alive on load error, and open() before load()", async () => {
    const m = new Map<string, string>([["k9w.ai.conv", "c-old"]]);
    vi.stubGlobal("sessionStorage", {
      length: 1,
      clear: () => m.clear(),
      getItem: (k: string) => m.get(k) ?? null,
      key: () => null,
      removeItem: (k: string) => void m.delete(k),
      setItem: (k: string, v: string) => void m.set(k, v),
    });

    const f = fakeWs();
    const st = aiStore(f.ws);
    st.setModel("p/m1");
    vi.stubGlobal("fetch", async (url: string) => {
      if (url.includes("/api/ai/config")) return new Response(JSON.stringify({ models: [{ ref: "p/m1", label: "M1" }] }), { status: 200 });
      return new Response(JSON.stringify({ id: "c-old", rev: "1", model: "gone/m", items: [], waiting: "", running: false, usage: { in: 0, out: 0 } }), { status: 200 });
    });
    await st.load();
    expect(st.state().model).toBe("p/m1");
    expect(st.state().conv).toBe("c-old");

    // refresh when current model is still usable -> does not dispatch model change
    await st.refresh();
    expect(st.state().model).toBe("p/m1");

    // open() when info() is undefined (before load)
    const f2 = fakeWs();
    const st2 = aiStore(f2.ws);
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ id: "c-early", rev: "1", model: "p/m1", items: [], waiting: "", running: false, usage: { in: 0, out: 0 } }), { status: 200 }));
    await st2.open("c-early");
    expect(st2.state().conv).toBe("c-early");

    // !alive when doLoad throws
    let release!: () => void;
    const held = new Promise<void>((r) => (release = r));
    vi.stubGlobal("fetch", async () => {
      await held;
      return err(500, "boom", "fail");
    });
    const st3 = aiStore(fakeWs().ws);
    const p = st3.load();
    st3.dispose();
    release();
    await p;
    expect(st3.loadError()).toBe("");

    // !alive when resync() and reload() resolve
    let relGet!: () => void;
    vi.stubGlobal("fetch", async (url: string) => {
      if (url.includes("/api/ai/config")) return new Response(JSON.stringify({ models: [{ ref: "p/m", label: "M", provider: "p", redact: false }], readOnly: false, toolCallsPerTurn: 10, userKeys: false }), { status: 200 });
      await new Promise<void>((r) => (relGet = r));
      return { ok: true, status: 200, text: async () => JSON.stringify({ id: "c1", running: false, items: [] }) } as any;
    });
    const fw = fakeWs();
    const st4 = aiStore(fw.ws);
    await st4.load();
    st4.ask("hi");
    fw.emit({ ev: "conv", conv: "c1" });
    fw.opened.at(-1)!.h.onFrame({ id: "1", t: "err", code: "x", message: "cut", reason: "disconnected" } as unknown as StreamFrame);
    st4.dispose();
    relGet();
    for (let i = 0; i < 6; i++) await Promise.resolve();

    const fw2 = fakeWs();
    const st5 = aiStore(fw2.ws);
    await st5.load();
    st5.ask("hi");
    fw2.emit({ ev: "conv", conv: "c1" });
    fw2.emit({ ev: "done", end: "error", code: "conflict" });
    st5.dispose();
    relGet();
    for (let i = 0; i < 6; i++) await Promise.resolve();
  });

  it("isolates conversations across cluster switches and clears state when cluster AI is disabled", async () => {
    const sess = new Map<string, string>();
    vi.stubGlobal("sessionStorage", {
      length: 0,
      clear: () => sess.clear(),
      getItem: (k: string) => sess.get(k) ?? null,
      key: () => null,
      removeItem: (k: string) => void sess.delete(k),
      setItem: (k: string, v: string) => void sess.set(k, v),
    });

    const f = fakeWs();
    setCurrentCluster(DEFAULT_CLUSTER);
    const stDef = aiStore(f.ws);
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ models: [{ ref: "p/m1", label: "M1" }] }), { status: 200 }));
    await stDef.load();
    stDef.ask("on default");
    f.emit({ ev: "conv", conv: "c-def" });
    f.emit({ ev: "done", end: "answer" });
    expect(sess.get("k9w.ai.conv")).toBe("c-def");

    // Switching cluster with the same ws creates a fresh store keyed by cluster.
    setCurrentCluster("prod");
    const stProd = aiStore(f.ws);
    expect(stProd).not.toBe(stDef);
    expect(stProd.state().conv).toBe("");
    // Delayed cleanup for the old cluster must not dispose the new cluster's store.
    disposeAiStore(DEFAULT_CLUSTER);
    expect(aiStore(f.ws)).toBe(stProd);

    await stProd.load();
    stProd.ask("on prod");
    f.emit({ ev: "conv", conv: "c-prod" });
    expect(sess.get("k9w.ai.conv.prod")).toBe("c-prod");

    // Refresh receiving 403 (cluster AI turned off) clears info and model and stops the stream.
    vi.stubGlobal("fetch", async () => err(403, "feature_disabled", "off"));
    await stProd.refresh();
    expect(stProd.info()).toBeNull();
    expect(stProd.state().model).toBe("");

    // resync and reload receiving 403 reset the conversation and clear info.
    const f2 = fakeWs();
    const stR = aiStore(f2.ws);
    vi.stubGlobal("fetch", async (url: string) => {
      if (url.includes("/api/ai/config")) return new Response(JSON.stringify({ models: [{ ref: "p/m1", label: "M1" }] }), { status: 200 });
      return err(403, "feature_disabled", "off");
    });
    await stR.load();
    stR.ask("hi");
    f2.emit({ ev: "conv", conv: "c-r" });
    f2.opened.at(-1)!.h.onFrame({ id: "1", t: "err", code: "x", message: "cut", reason: "disconnected" } as unknown as StreamFrame);
    await vi.waitFor(() => expect(stR.info()).toBeNull());
    expect(stR.state().conv).toBe("");

    const f3 = fakeWs();
    const stC = aiStore(f3.ws);
    await stC.load();
    stC.ask("hi");
    f3.emit({ ev: "conv", conv: "c-c" });
    f3.emit({ ev: "done", end: "error", code: "conflict" });
    await vi.waitFor(() => expect(stC.info()).toBeNull());
    expect(stC.state().conv).toBe("");

    // !alive when refresh() resolves
    let relRefresh!: () => void;
    vi.stubGlobal("fetch", async () => {
      await new Promise<void>((r) => (relRefresh = r));
      return new Response(JSON.stringify({ models: [{ ref: "p/m1", label: "M1" }] }), { status: 200 });
    });
    const st6 = aiStore(fakeWs().ws);
    const pRef = st6.refresh();
    st6.dispose();
    relRefresh();
    await pRef;
    expect(st6.info()).toBeUndefined();

    setCurrentCluster(DEFAULT_CLUSTER);
  });
});

describe("askFinding", () => {
  afterEach(() => {
    disposeAiStore();
    vi.unstubAllGlobals();
  });

  it("starts a new conversation and sends only the finding id", () => {
    const f = fakeWs();
    const st = aiStore(f.ws);
    st.ask("why is it slow?");
    expect(st.askFinding("aabb")).toBe(false);
    expect(f.opened).toHaveLength(1);
    f.emit({ ev: "conv", conv: "c1" });
    f.emit({ ev: "done", end: "answer" });

    expect(st.askFinding("aabb")).toBe(true);
    expect(f.opened.at(-1)!.open).toEqual({ op: "ai", ai: { kind: "ask", text: "", findingId: "aabb", conv: "", model: st.state().model } });
    expect(st.state().running).toBe(true);
    expect(st.state().items).toHaveLength(1);
  });

  it("sends the id again when the same words are asked again", () => {
    const f = fakeWs();
    const st = aiStore(f.ws);
    st.askFinding("aabb");
    f.emit({ ev: "conv", conv: "c1" });
    f.emit({ ev: "done", end: "error" });
    st.ask("Explain this security finding.");
    expect(f.opened.at(-1)!.open).toMatchObject({ ai: { findingId: "aabb", text: "" } });
  });
});
