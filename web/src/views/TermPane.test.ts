// One terminal pane: its banners, the shell bar, fitting on resize and dropped files.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, render, textOf, type Node } from "../test/renderer";
import { setTerminalsForTest, TermSession, type TermTarget, type TerminalManager } from "../term/sessions";
import { DebugStartStatus, TermPane } from "./TermPane";

const walk = (n: Node): Node[] => [n, ...n.kids.flatMap(walk)];
const byClass = (root: Node, c: string) => walk(root).filter((n) => String(n.props.class ?? "").split(" ").includes(c));
const shell: TermTarget = { cluster: "default", mode: "shell", ns: "team", pod: "web-0", container: "app" };

const manager = { attach: vi.fn(), detach: vi.fn() };
let listeners: Record<string, () => void>;
let observe: (() => void) | undefined;
let splitting = false;
let reduced = false;
let disconnected = 0;

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  listeners = {};
  splitting = reduced = false;
  disconnected = 0;
  observe = undefined;
  setTerminalsForTest(manager as unknown as TerminalManager);
  vi.stubGlobal("window", { addEventListener: (t: string, fn: () => void) => (listeners[t] = fn), removeEventListener: (t: string) => delete listeners[t] });
  vi.stubGlobal("document", { body: { classList: { contains: () => splitting } } });
  vi.stubGlobal("matchMedia", () => ({ matches: reduced }));
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(fn: () => void) {
        observe = fn;
      }
      observe() {}
      disconnect() {
        disconnected++;
      }
    },
  );
});
afterEach(() => {
  setTerminalsForTest(undefined);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function mount(s: TermSession, o: { focused?: boolean; split?: boolean } = {}) {
  const calls = { focus: vi.fn(), drop: vi.fn() };
  const root = createNode("root");
  const dispose = render(() => createComponent(TermPane as any, { session: s, focused: o.focused ?? true, split: o.split ?? true, onFocus: calls.focus, onDropFiles: calls.drop }) as any, root);
  const pane = () => byClass(root, "term-pane")[0]!;
  const slot = () => byClass(root, "term-slot")[0]!;
  return { root, dispose, calls, pane, slot };
}
const session = (t: TermTarget, state: Parameters<TermSession["setState"]>[0] = "live") => {
  const s = new TermSession(1, t, state);
  s.fit = vi.fn();
  return s;
};

describe("terminal pane", () => {
  it("attaches the terminal, marks focus and fits after a resize settles", async () => {
    const s = session(shell);
    const t = mount(s);
    expect(manager.attach).toHaveBeenCalledWith(1, t.slot());
    expect(t.pane().props.classList["term-pane-focus"]).toBe(true);
    t.pane().props.onMouseDown();
    expect(t.calls.focus).toHaveBeenCalled();
    listeners.resize!();
    listeners.resize!();
    await vi.advanceTimersByTimeAsync(80);
    expect(s.fit).toHaveBeenCalledTimes(1);
    observe!();
    await vi.advanceTimersByTimeAsync(120);
    expect(s.fit).toHaveBeenCalledTimes(2);
    // While a splitter is dragged nothing is fitted.
    splitting = true;
    observe!();
    listeners.resize!();
    await vi.advanceTimersByTimeAsync(200);
    expect(s.fit).toHaveBeenCalledTimes(2);
    t.dispose();
    expect(disconnected).toBe(1);
    expect(listeners.resize).toBeUndefined();
    expect(manager.detach).toHaveBeenCalledWith(1, expect.anything());
  });

  it("works without window and ResizeObserver", () => {
    vi.stubGlobal("window", undefined);
    vi.stubGlobal("ResizeObserver", undefined);
    const t = mount(session(shell), { focused: false });
    expect(manager.attach).toHaveBeenCalled();
    expect(t.pane().props.classList["term-pane-focus"]).toBe(false);
    t.dispose();
  });

  it("names the pod and container over a shell, with the wait inside the bar", async () => {
    const s = session(shell, "loading");
    const t = mount(s);
    expect(textOf(t.root)).toContain("<<K9w-Shell>> Pod: team/web-0 | Container: app | ");
    expect(textOf(t.root)).toContain("Starting shell…0s");
    const spin = () => textOf(walk(t.root).find((n) => n.props["data-term-spin"] !== undefined)!);
    const first = spin();
    await vi.advanceTimersByTimeAsync(1100);
    expect(spin()).not.toBe(first);
    expect(textOf(t.root)).toContain("1s");
    s.setState("live");
    expect(textOf(t.root)).not.toContain("Starting shell…");
    expect(t.slot().props["aria-label"]).toBe("Shell in team/web-0:app");
    s.setEndText("shell ended (exit 0)");
    s.setState("ended");
    expect(t.slot().props.classList.ended).toBe(true);
    expect(textOf(t.root)).toContain("shell ended (exit 0)");
    t.dispose();
  });

  it("keeps a still mark for reduced motion, and labels a bare target", () => {
    reduced = true;
    const t = mount(session({ cluster: "default", mode: "shell" }, "starting"));
    expect(textOf(t.root)).toContain("…Starting shell…");
    expect(textOf(t.root)).toContain("Container: (default)");
    expect(t.slot().props["aria-label"]).toBe("Shell in ");
    t.dispose();
  });

  it("asks for two-factor verification instead of the bar", () => {
    const a = mount(session(shell, "stepup"));
    expect(textOf(a.root)).toContain("The shell needs a recent two-factor verification.");
    expect(textOf(a.root)).not.toContain("K9w-Shell");
    a.dispose();
    const b = mount(session({ cluster: "default", mode: "node", node: "n1" }, "stepup"));
    expect(textOf(b.root)).toContain("The debug session needs a recent two-factor verification.");
    b.dispose();
  });

  it("shows the debug progress, then what it attached to and the node tip", () => {
    const s = session({ cluster: "default", mode: "node", node: "n1" }, "loading");
    const t = mount(s);
    expect(textOf(t.root)).toContain("Starting debug session…");
    expect(textOf(t.root)).not.toContain("K9w-Debug");
    s.setState("starting");
    s.setStatusLines(["scheduling"]);
    expect(textOf(t.root)).toContain("scheduling");
    s.setState("live");
    s.setReady({ ns: "", pod: "dbg", container: "c" });
    expect(textOf(t.root)).toContain("<<K9w-Debug>> Pod: dbg | Container: c");
    expect(textOf(t.root)).toContain("Host root at /host");
    s.setReady({ ns: "k", pod: "dbg", container: "c" });
    expect(textOf(t.root)).toContain("Pod: k/dbg");
    expect(t.slot().props["aria-label"]).toBe("node/n1");
    // The bar stays over the output of an ended session.
    s.setState("ended");
    expect(textOf(t.root)).toContain("K9w-Debug");
    t.dispose();
  });

  it("accepts files dragged onto a live terminal only", () => {
    const s = session(shell);
    const t = mount(s);
    const over = (types: string[] | undefined, hasData = true) => {
      const e = { dataTransfer: hasData ? { types } : null, preventDefault: vi.fn() };
      t.pane().props.onDragOver(e);
      return e.preventDefault;
    };
    expect(over(["text/plain"])).not.toHaveBeenCalled();
    expect(over(undefined)).not.toHaveBeenCalled();
    expect(over([], false)).not.toHaveBeenCalled();
    expect(over(["Files"])).toHaveBeenCalled();
    expect(t.pane().props.classList["term-pane-drop"]).toBe(true);
    t.pane().props.onDragLeave();
    expect(t.pane().props.classList["term-pane-drop"]).toBe(false);
    const f = { name: "a" };
    const drop = { dataTransfer: { files: [f] }, preventDefault: vi.fn() };
    t.pane().props.onDrop(drop);
    expect(t.calls.drop).toHaveBeenCalledWith([{ file: f }]);
    expect(drop.preventDefault).toHaveBeenCalled();
    const empty = { dataTransfer: { files: [] }, preventDefault: vi.fn() };
    t.pane().props.onDrop(empty);
    expect(empty.preventDefault).not.toHaveBeenCalled();
    s.setState("ended");
    expect(over(["Files"])).not.toHaveBeenCalled();
    t.dispose();
  });
});

describe("debug start status", () => {
  it("ticks off finished steps and spins at the last", async () => {
    const root = createNode("root");
    const lines = ["pull", "start"];
    const dispose = render(() => createComponent(DebugStartStatus as any, { lines }) as any, root);
    const rows = byClass(root, "debug-status-line");
    expect(rows.map((r) => textOf(r))).toEqual(["✓pull", expect.stringContaining("start0s")]);
    await vi.advanceTimersByTimeAsync(2000);
    expect(textOf(root)).toContain("2s");
    dispose();
  });

  it("has one line before the server says anything, still for reduced motion", () => {
    reduced = true;
    const root = createNode("root");
    const dispose = render(() => createComponent(DebugStartStatus as any, { lines: [] }) as any, root);
    expect(textOf(byClass(root, "debug-status-line")[0]!)).toBe("…Starting debug session…0s");
    dispose();
  });
});
