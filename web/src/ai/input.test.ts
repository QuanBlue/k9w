import { describe, expect, it } from "vitest";
import { BINDINGS, bindingFor, bindingsFor, displayKey, type KeyCtx, type KeyEventLike } from "../keys";
import { completions, parseCommand } from "../command";
import { Registry } from "../resources";
import { parseFrame } from "../ws/protocol";
import { aiKey, type AiCmd, type KeyState } from "./input";

const ev = (key: string, mods: Partial<KeyEventLike> = {}): KeyEventLike => ({ key, target: null, ctrlKey: false, metaKey: false, altKey: false, ...mods });
const ctrl = (key: string) => ev(key, { ctrlKey: true });
const idle: KeyState = { typing: false, empty: true, selection: false, running: false, waiting: "", options: 0 };
const typing: KeyState = { ...idle, typing: true };
const key = (k: KeyEventLike, s: KeyState): AiCmd | null => aiKey(k, s);

describe("assistant keys", () => {
  it("Enter sends from the input (shift-enter is a new line), and focuses the input from outside", () => {
    expect(key(ev("Enter"), typing)).toEqual({ cmd: "send" });
    expect(key(ev("Enter", { shiftKey: true }), typing)).toBeNull();
    expect(key(ev("Enter"), idle)).toEqual({ cmd: "input" });
  });

  it("Esc leaves the input and never closes the assistant", () => {
    expect(key(ev("Escape"), typing)).toEqual({ cmd: "leave" });
    expect(key(ev("Escape"), idle)).toEqual({ cmd: "leave" });
  });

  it("Ctrl-c copies a selection, else stops, else empties the input, else closes", () => {
    expect(key(ctrl("c"), { ...typing, running: true })).toEqual({ cmd: "stop" });
    expect(key(ctrl("c"), { ...idle, running: true })).toEqual({ cmd: "stop" });
    expect(key(ctrl("c"), { ...typing, running: true, selection: true })).toBeNull();
    expect(key(ctrl("c"), { ...idle, selection: true })).toBeNull();
    expect(key(ctrl("c"), { ...typing, empty: false })).toEqual({ cmd: "clear" });
    expect(key(ctrl("c"), typing)).toEqual({ cmd: "close" });
    expect(key(ctrl("c"), idle)).toEqual({ cmd: "close" });
  });

  it("digits 1-4 answer a question when the input is empty", () => {
    const q: KeyState = { ...idle, waiting: "question", options: 3 };
    expect(key(ev("1"), q)).toEqual({ cmd: "pick", n: 1 });
    expect(key(ev("3"), q)).toEqual({ cmd: "pick", n: 3 });
    expect(key(ev("4"), q)).toBeNull(); // only three options
    expect(key(ev("2"), { ...q, typing: true, empty: true })).toEqual({ cmd: "pick", n: 2 });
    expect(key(ev("2"), { ...q, typing: true, empty: false })).toBeNull(); // part of what is typed
    expect(key(ev("1"), idle)).toBeNull(); // nothing asked
    expect(key(ev("5"), { ...q, options: 4 })).toBeNull();
  });

  it("y and n act on a proposal only when the input is not focused", () => {
    const p: KeyState = { ...idle, waiting: "proposal" };
    expect(key(ev("y"), p)).toEqual({ cmd: "yes" });
    expect(key(ev("n"), p)).toEqual({ cmd: "no" });
    expect(key(ev("y"), { ...p, typing: true })).toBeNull();
    expect(key(ev("n"), { ...p, typing: true })).toBeNull();
    expect(key(ev("y"), idle)).toBeNull();
    expect(key(ev("y"), { ...idle, waiting: "question" })).toBeNull();
  });

  it("f forces an apply only on a proposal and only outside the input; it is in the key table", () => {
    const p: KeyState = { ...idle, waiting: "proposal" };
    expect(key(ev("f"), p)).toEqual({ cmd: "force" });
    expect(key(ev("f"), { ...p, typing: true })).toBeNull();
    expect(key(ev("f"), idle)).toBeNull();
    expect(key(ev("f"), { ...idle, waiting: "question" })).toBeNull();
    const b = BINDINGS.filter((x) => x.action === "aiForce");
    expect(b).toHaveLength(1);
    expect(b[0]).toMatchObject({ keys: ["f"], ctx: "ai" });
    expect(b[0]!.help).toMatch(/force/i);
  });

  it("q quotes the selection of the transcript, outside the input only; it is in the key table", () => {
    expect(key(ev("q"), idle)).toEqual({ cmd: "cite" });
    expect(key(ev("q"), typing)).toBeNull();
    const b = BINDINGS.filter((x) => x.action === "aiCite");
    expect(b).toHaveLength(1);
    expect(b[0]).toMatchObject({ keys: ["q"], ctx: "ai" });
    expect(b[0]!.help).toMatch(/selected/i);
  });

  it("plain letters never act while typing; chords do", () => {
    for (const k of ["m", "z", "x", "i", "j", "k", "g", "G", "a", "q"]) expect(key(ev(k), typing)).toBeNull();
    expect(key(ctrl("l"), typing)).toEqual({ cmd: "new" });
    expect(key(ctrl("o"), typing)).toEqual({ cmd: "model" });
    expect(key(ctrl("e"), typing)).toEqual({ cmd: "size" });
    expect(key(ev("Tab"), typing)).toEqual({ cmd: "view" }); // Tab leaves the input for the next pane
  });

  it("outside the input the letters work", () => {
    expect(key(ev("m"), idle)).toEqual({ cmd: "model" });
    expect(key(ev("z"), idle)).toEqual({ cmd: "size" });
    expect(key(ev("x"), idle)).toEqual({ cmd: "chip" });
    expect(key(ev("i"), idle)).toEqual({ cmd: "input" });
    expect(key(ev("Tab"), idle)).toEqual({ cmd: "view" });
    expect(key(ev("a"), idle)).toEqual({ cmd: "close" });
    expect(key(ev("j"), idle)).toEqual({ cmd: "scroll", by: "down" });
    expect(key(ev("G"), idle)).toEqual({ cmd: "scroll", by: "bottom" });
    expect(key(ev("PageUp"), idle)).toEqual({ cmd: "scroll", by: "pageUp" });
  });

  it("leaves keys it does not own, and browser combos, alone", () => {
    expect(key(ev("w"), idle)).toBeNull();
    expect(key(ev(":"), idle)).toBeNull();
    expect(key(ev("?"), idle)).toBeNull();
    expect(key(ev("m", { metaKey: true }), idle)).toBeNull();
    expect(key(ev("m", { altKey: true }), idle)).toBeNull();
    expect(key(ctrl("w"), idle)).toBeNull();
  });
});

describe("key table: assistant contexts", () => {
  const VIEWS: Record<string, KeyCtx[]> = {
    list: ["global", "nav", "table", "res", "nsKeys", "assist"],
    pods: ["global", "nav", "table", "res", "nsKeys", "pod", "assist"],
    containers: ["global", "nav", "table", "pod", "assist"],
    helmhist: ["global", "nav", "table", "helmhist", "assist"],
    text: ["global", "nav", "text", "assist"],
    editable: ["global", "nav", "text", "edit", "delete", "assist"],
    logs: ["global", "nav", "logs", "assist"],
    ai: ["global", "nav", "ai"],
  };

  it.each(Object.entries(VIEWS))("binds each key at most once in %s", (_n, ctxs) => {
    const all = bindingsFor(ctxs).flatMap((b) => b.keys);
    expect(new Set(all).size).toBe(all.length);
  });

  it("a opens the assistant from lists, describe/YAML and logs", () => {
    for (const n of ["list", "pods", "containers", "helmhist", "text", "editable", "logs"]) {
      expect(bindingFor(ev("a"), VIEWS[n]!)?.action, n).toBe("ai");
    }
  });

  it("a is not taken from the views that use it, nor given to views without the context", () => {
    // account administration keeps "a" (add user): the app does not add the context there
    expect(bindingFor(ev("a"), ["global", "nav", "table", "users"])?.action).toBe("userAdd");
    expect(bindingFor(ev("a"), ["global", "nav", "table"])).toBeNull();
    expect(bindingFor(ev("a"), ["global", "ended"])).toBeNull();
  });

  it("the assistant's keys have hints and help text", () => {
    const hinted = bindingsFor(VIEWS.ai!).filter((b) => b.hint).map((b) => b.action);
    for (const a of ["aiSend", "escape", "aiStop", "aiYes", "aiNo", "aiNew", "aiModel", "aiSize"]) expect(hinted).toContain(a);
    expect(bindingsFor(VIEWS.ai!).every((b) => b.help.length > 0)).toBe(true);
    expect(displayKey("C-l")).toBe("ctrl-l");
  });

  it("every assistant key is ignored by the global dispatcher while typing", () => {
    const textarea = { tagName: "TEXTAREA" } as unknown as EventTarget;
    for (const b of BINDINGS.filter((x) => x.ctx === "ai" || x.ctx === "assist")) {
      for (const k of b.keys) {
        const [name, c] = k.startsWith("C-") ? [k.slice(2), true] : [k, false];
        expect(bindingFor({ ...ev(name, { ctrlKey: c }), target: textarea }, VIEWS.ai!)).toBeNull();
      }
    }
  });
});

describe(":ai command", () => {
  const reg = new Registry([{ group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true }]);
  it("exists only when the server has the assistant on", () => {
    expect(parseCommand("ai", reg, { ai: true })).toEqual({ kind: "ai" });
    expect(parseCommand(":assistant", reg, { ai: true })).toEqual({ kind: "ai" });
    expect(parseCommand("ai", reg)).toEqual({ kind: "error", message: "unknown command: ai" });
    expect(parseCommand("ai", reg, { ai: false })).toMatchObject({ kind: "error" });
    expect(parseCommand("ai extra", reg, { ai: true })).toMatchObject({ kind: "error" });
  });
  it("is offered by completion only then", () => {
    expect(completions("a", reg, [], { ai: true })).toContain("ai");
    expect(completions("a", reg, [])).not.toContain("ai");
  });
});

describe("assistant frames", () => {
  it("parses ai frames and keeps their fields", () => {
    expect(parseFrame('{"id":"7","t":"ai","ev":"text","text":"hi"}')).toEqual({ id: "7", t: "ai", ev: "text", text: "hi" });
    const done = parseFrame('{"id":"7","t":"ai","ev":"done","end":"limit","usage":{"in":5,"out":2},"note":"n","code":"c"}');
    expect(done).toMatchObject({ t: "ai", ev: "done", end: "limit", usage: { in: 5, out: 2 } });
    expect(parseFrame('{"id":"7","t":"ai"}')).toBeNull();
    expect(parseFrame('{"id":"7","t":"ai","ev":3}')).toBeNull();
  });
});

describe("aiKey remaining actions and optionKey", () => {
  it("maps aiTools, returns null for unhandled action, and formats optionKey", async () => {
    const { optionKey } = await import("./input");
    expect(aiKey(ev("t"), idle)).toEqual({ cmd: "tools" });
    expect(aiKey(ev("n"), idle)).toBeNull();
    expect(aiKey(ev(":"), idle)).toBeNull();
    expect(aiKey(ev("f", { ctrlKey: true }), idle)).toEqual({ cmd: "scroll", by: "pageDown" });
    expect(optionKey(0)).toBe("1");
    expect(optionKey(3)).toBe("4");
  });

  it("a key bound in the assistant's contexts to an action it has no command for is not its", () => {
    // Every binding today has a command; one added later without one must fall through.
    const extra = { keys: ["F9"], action: "describe", help: "test only", ctx: "nav", group: "general" } as unknown as (typeof BINDINGS)[number];
    (BINDINGS as (typeof BINDINGS)[number][]).push(extra);
    try {
      expect(aiKey(ev("F9"), idle)).toBeNull();
    } finally {
      (BINDINGS as (typeof BINDINGS)[number][]).pop();
    }
    expect(BINDINGS.includes(extra)).toBe(false);
  });
});
