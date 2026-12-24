import { createEffect } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import { PRESETS } from "../logs/actions";
import type { FeedSink, LogFeed } from "../logs/feed";
import { ALL_CONTAINERS, type Route } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { formatLogTimestamp, noteServerTimezone, setUtcOverrideMode } from "../timezone";
import { notifyPrefsApplied } from "../prefsBus";
import { WRAP_KEY } from "../text/wrap";
import { LOG_CAP, LogsView } from "./LogsView";

const h = vi.hoisted(() => ({
  getObjectJson: vi.fn(),
  pickerProps: null as any,
  roCb: null as (() => void) | null,
  roDisconnect: vi.fn(),
  rafQueue: [] as FrameRequestCallback[],
  nextRafId: 1,
  winEl: null as any,
  logEl: null as any,
  probeWidth: 390,
  exportProps: null as any,
}));

// The export popover has its own tests (logRange.test.ts); here: what the view gives it and does with its answer.
vi.mock("./LogRange", () => ({
  LogExportForm: (p: any) => {
    h.exportProps = p;
    return null;
  },
}));

vi.mock("../test/renderer", async (orig) => {
  const m = await orig<typeof import("../test/renderer")>();
  return {
    ...m,
    createElement: (tag: string) => {
      const n = m.createElement(tag) as any;
      n.focus = vi.fn();
      n.scrollTop = 0;
      n.scrollLeft = 0;
      n.clientHeight = 200;
      n.clientWidth = 400;
      n.scrollHeight = 1000;
      n.scrollWidth = 600;
      n.getBoundingClientRect = () => ({ width: h.probeWidth });
      return n;
    },
  };
});

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...a: unknown[]) => h.getObjectJson(...a),
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: { title?: any; children: unknown }) => {
    createEffect(() => {
      void p.title?.name;
      void p.title?.scope;
      void p.title?.strong;
      void p.title?.count;
      void p.title?.extra;
      void p.title?.filter;
    });
    return p.children;
  },
  Banner: (p: { children: unknown }) => p.children,
}));

vi.mock("../components/EdgeCues", () => ({
  EdgeCues: (p: any) => {
    createEffect(() => {
      void p.cues;
      void p.width;
    });
    return null;
  },
}));

vi.mock("../components/Picker", () => ({
  Picker: (p: any) => {
    h.pickerProps = p;
    void p.title;
    void p.items;
    return null;
  },
}));

function flushRaf() {
  const q = h.rafQueue.splice(0);
  for (const cb of q) cb(performance.now());
}

function setup(route: Route, source?: LogFeed) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const back = vi.fn();
  const navigate = vi.fn();
  const setFullScreen = vi.fn();
  let streamCbs: { onFrame: (f: any) => void; onReconnect?: () => any } | null = null;
  const streamClose = vi.fn();
  const openStream = vi.fn((_msg: any, cbs: any) => {
    streamCbs = cbs;
    return { close: streamClose, sendData: vi.fn(), resize: vi.fn() };
  });
  const env = {
    ws: { openStream },
    router: { navigate },
    flash,
    back,
    setFullScreen,
    setView: (v: ViewHandle | null) => {
      view = v;
    },
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(LogsView as any, { route, source });
        },
      }) as any,
    root,
  );
  const el = findAll(root, "div").find((d) => d.props.class === "log-view")! as any;
  return {
    root,
    el,
    env,
    flash,
    back,
    navigate,
    setFullScreen,
    openStream,
    streamClose,
    cbs: () => streamCbs!,
    view: () => view!,
    dispose,
  };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getObjectJson.mockReset();
  h.pickerProps = null;
  h.roCb = null;
  h.roDisconnect.mockReset();
  h.rafQueue = [];
  h.nextRafId = 1;
  h.probeWidth = 390;

  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(cb: () => void) {
        h.roCb = cb;
      }
      observe() {}
      disconnect() {
        h.roDisconnect();
      }
    },
  );
  vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
    h.rafQueue.push(cb);
    return h.nextRafId++;
  });
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
  vi.stubGlobal("KeyboardEvent", class {
    constructor(public type: string) {}
  });
  vi.stubGlobal("navigator", {
    clipboard: { writeText: vi.fn().mockResolvedValue(undefined) },
  });
  vi.stubGlobal("URL", {
    createObjectURL: vi.fn(() => "blob:logs"),
    revokeObjectURL: vi.fn(),
  });
  vi.stubGlobal("document", {
    createElement: vi.fn(() => ({ href: "", download: "", click: vi.fn() })),
  });
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("LogsView", () => {
  it("streams container logs, handles all actions, wrap/non-wrap layout, scroll/wheel, copy/save, reconnect, and end/err frames", async () => {
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "logs", container: "app" });
    flushRaf();
    expect(t.openStream).toHaveBeenCalledTimes(1);

    // Push lines via stream
    t.cbs().onFrame({
      t: "log",
      lines: [
        "2026-12-05T10:00:00Z first line",
        "2026-12-05T10:00:01Z " + "x".repeat(250),
        "2026-12-05T10:00:02Z third line",
      ],
    });
    flushRaf();
    expect(textOf(t.root)).toContain("first line");

    const act = (action: string, key = "") => t.view().act({ action } as Binding, { key } as KeyboardEvent);

    // Copy (multi-line) success + error + single-line
    act("copy");
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("copied 3 lines to the clipboard");

    (navigator.clipboard.writeText as any).mockRejectedValueOnce(new Error("denied"));
    act("copy");
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("copy failed: denied", "err");

    // Save downloads blob and revokes after 10s
    act("save");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("saved 3 lines as "));
    await vi.advanceTimersByTimeAsync(10_000);
    expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:logs");

    // Timestamps, wrap (binary search in win + anchor scroll when autoscroll off), columnLock, left/right, mark, scroll
    act("timestamps");
    flushRaf();
    expect(textOf(t.root)).toContain(formatLogTimestamp("2026-12-05T10:00:00Z"));
    const tzBtn = findAll(t.root, "button").find((b) => textOf(b).startsWith("TZ:"));
    expect(tzBtn).toBeDefined();
    const tzPd = vi.fn();
    tzBtn!.props.onMouseDown({ preventDefault: tzPd });
    expect(tzPd).toHaveBeenCalledTimes(1);
    tzBtn!.props.onClick();
    flushRaf();
    expect(textOf(t.root)).toContain("2026-12-05 10:00:00");
    setUtcOverrideMode(false);
    noteServerTimezone("");

    // Wheel while wrap off: vertical ignored, horizontal & shift+deltaY scroll left
    const pd = vi.fn();
    t.el.props.onWheel({ shiftKey: false, deltaX: 0, deltaY: 20, preventDefault: pd });
    expect(pd).not.toHaveBeenCalled();
    t.el.props.onWheel({ shiftKey: false, deltaX: 30, deltaY: 0, preventDefault: pd });
    t.el.props.onWheel({ shiftKey: true, deltaX: 0, deltaY: 20, preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(2);
    expect(t.el.scrollLeft).toBe(50);

    // Autoscroll resets scrollLeft when !colLock; keeps scrollLeft when colLock
    flushRaf();
    expect(t.el.scrollLeft).toBe(50); // no raf scheduled until frame runs
    act("mark");
    flushRaf();
    expect(t.el.scrollLeft).toBe(0);

    act("columnLock");
    act("right");
    act("left");
    expect(t.el.scrollLeft).toBe(0);

    // Scroll & navigation: up turns off autoscroll, down, pageDown, pageUp, top, bottom
    act("up");
    act("down");
    act("pageDown");
    act("pageUp");
    act("top");
    // Programmatic scroll (progTop matches) returns early; user scroll away from bottom while autoscroll is on turns off autoscroll
    t.el.props.onScroll();
    act("bottom");
    t.el.scrollTop = 10;
    t.el.props.onScroll();

    // Frame with autoscroll off anchors to visible line (non-wrap)
    t.cbs().onFrame({ t: "log", lines: ["2026-12-05T10:00:03Z fourth"] });
    flushRaf();

    // Toggle wrap on -> binary search + anchor in wrap mode; wheel ignored in wrap mode
    act("wrap");
    flushRaf();
    t.el.props.onWheel({ shiftKey: false, deltaX: 30, deltaY: 0, preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(2);
    t.cbs().onFrame({ t: "log", lines: ["2026-12-05T10:00:04Z fifth"] });
    flushRaf();
    act("wrap");
    flushRaf();

    // Bottom & autoscroll toggle
    act("bottom");
    flushRaf();
    act("autoscroll");
    expect(t.flash).toHaveBeenLastCalledWith("Autoscroll off");
    act("autoscroll");
    expect(t.flash).toHaveBeenLastCalledWith("Autoscroll on");

    // Toggle buttons in indicator bar
    const btns = findAll(t.root, "button").filter((b) => b.props.class === "log-toggle");
    btns[0]!.props.onMouseDown({ preventDefault: vi.fn() });
    btns[0]!.props.onClick();

    // Filter (valid + invalid regex banner) and Escape progression: fullScreen -> filter -> back
    act("fullScreen");
    expect(t.setFullScreen).toHaveBeenCalledWith(true);
    t.view().filter!.set("[invalid");
    expect(textOf(t.root)).toContain("Invalid regular expression");
    act("escape"); // exits fullScreen
    expect(t.setFullScreen).toHaveBeenLastCalledWith(false);
    act("escape"); // clears filter
    expect(t.view().filter!.value()).toBe("");
    act("escape"); // calls back
    expect(t.back).toHaveBeenCalled();

    // Clear + single line copy
    act("clear");
    t.cbs().onFrame({ t: "log", lines: ["only one"] });
    flushRaf();
    act("copy");
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("copied 1 line to the clipboard");

    // onReconnect returns message with sinceSeconds
    const rec = t.cbs().onReconnect!();
    expect(rec).toEqual(expect.objectContaining({ op: "logs", sinceSeconds: expect.any(Number) }));
    expect(rec.tailLines).toBeUndefined();

    // Stream end & err frames (disconnected + generic)
    t.cbs().onFrame({ t: "end" });
    flushRaf();
    expect(textOf(t.root)).toContain("stream ended");

    t.cbs().onFrame({ t: "err", code: 0, reason: "disconnected", message: "" });
    flushRaf();
    expect(t.flash).toHaveBeenLastCalledWith("logs: connection lost", "err");

    t.cbs().onFrame({ t: "err", code: 500, message: "kubelet down" });
    flushRaf();
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("kubelet down"), "err");

    // Tail preset: same preset while streaming is no-op; head preset cuts at LOG_CAP - 1 and onReconnect returns null
    const headIdx = PRESETS.findIndex((p) => p.head);
    expect(headIdx).toBeGreaterThanOrEqual(0);
    act("tail", String(headIdx));
    expect(t.openStream).toHaveBeenCalledTimes(2);
    expect(t.cbs().onReconnect!()).toBeNull();
    // Same preset while streaming is a no-op
    act("tail", String(headIdx));
    expect(t.openStream).toHaveBeenCalledTimes(2);
    // Push LOG_CAP lines to trigger head cut
    t.cbs().onFrame({ t: "log", lines: Array.from({ length: LOG_CAP }, (_, i) => `line-${i}`) });
    act("bottom");
    flushRaf();
    expect(textOf(t.root)).toContain("the rest is cut");

    // ResizeObserver callback with probeWidth=0 fallback
    h.probeWidth = 0;
    h.roCb?.();
    flushRaf();

    t.dispose();
    expect(h.roDisconnect).toHaveBeenCalled();
    expect(t.streamClose).toHaveBeenCalled();
  });

  it("resolves pod containers (single, multi with picker, previous, error, stale unmount)", async () => {
    // 1. Single container starts streaming directly
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "only" }] } } });
    const t1 = setup({ ns: "default", resource: "pods", name: "p1", view: "logs" });
    // While resolving, view act is no-op
    t1.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t1.openStream).toHaveBeenCalledWith(expect.objectContaining({ container: "only" }), expect.any(Object));
    t1.dispose();

    // 2. Multiple containers (with init container) opens Picker with ALL_CONTAINERS; onPick navigates, onCancel goes back
    h.getObjectJson.mockResolvedValueOnce({
      object: { spec: { initContainers: [{ name: "init" }], containers: [{ name: "a" }, { name: "b" }] } },
    });
    const t2 = setup({ ns: "default", resource: "pods", name: "p2", view: "logs" });
    await vi.advanceTimersByTimeAsync(10);
    // While the picker is up the view answers no key of its own.
    expect(t2.view().ctxs).toEqual(["global"]);
    t2.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t2.back).not.toHaveBeenCalled();
    expect(h.pickerProps.items).toEqual([
      { value: "init", label: "init", note: "(init)" },
      { value: "a", label: "a", note: undefined },
      { value: "b", label: "b", note: undefined },
      { value: ALL_CONTAINERS, label: "all containers", note: "(L)" },
    ]);
    h.pickerProps.onPick("a");
    expect(t2.navigate).toHaveBeenCalledWith(expect.objectContaining({ container: "a" }), { replace: true });
    h.pickerProps.onCancel();
    expect(t2.back).toHaveBeenCalled();
    t2.dispose();

    // 3. Previous logs: no ALL_CONTAINERS in picker; previous end frame & onReconnect returns null & tail preset ignored
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "a" }, { name: "b" }] } } });
    const tPrev = setup({ ns: "default", resource: "pods", name: "p2", view: "logs", previous: true });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.pickerProps.items.some((i: any) => i.value === ALL_CONTAINERS)).toBe(false);
    tPrev.dispose();

    const tPrevStream = setup({ ns: "_", resource: "pods", name: "p2", view: "logs", container: "a", previous: true });
    expect(tPrevStream.cbs().onReconnect!()).toBeNull();
    tPrevStream.view().act({ action: "tail" } as Binding, { key: "1" } as KeyboardEvent);
    expect(tPrevStream.openStream).toHaveBeenCalledTimes(1);
    tPrevStream.cbs().onFrame({ t: "end" });
    flushRaf();
    expect(textOf(tPrevStream.root)).toContain("end of previous logs");
    tPrevStream.dispose();

    // 4. getObjectJson error
    h.getObjectJson.mockRejectedValueOnce(new Error("pod gone"));
    const tErr = setup({ ns: "default", resource: "pods", name: "p3", view: "logs" });
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(tErr.root)).toContain("pod gone");
    tErr.dispose();

    // 5. Stale resolve & reject after cleanup
    let resLate!: (v: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (resLate = r)));
    const ts1 = setup({ ns: "default", resource: "pods", name: "p4", view: "logs" });
    ts1.dispose();
    resLate({ object: { spec: { containers: [] } } });
    await vi.advanceTimersByTimeAsync(10);

    let rejLate!: (e: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((_, rej) => (rejLate = rej)));
    const ts2 = setup({ ns: "default", resource: "pods", name: "p5", view: "logs" });
    ts2.dispose();
    rejLate(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
  });

  it("supports aggregated LogFeed source (prefix toggle, tags, sink.draw/cut/error, feed banners)", () => {
    let sink!: FeedSink;
    const feedInfo = { extra: "<2 pods>", problem: "partial error", notice: "streaming 2 pods" };
    const source: LogFeed = {
      kind: "deployment",
      scope: "default/web",
      fileName: "deployment-web",
      start: vi.fn((_preset, s) => {
        sink = s;
      }),
      info: () => feedInfo,
      dispose: vi.fn(),
    };

    const t = setup({ ns: "default", resource: "deployments", name: "web", view: "logs" }, source);
    expect(source.start).toHaveBeenCalledTimes(1);
    expect(t.view().ctxs).toContain("mlogs");

    sink.buf.push(["2026-12-05T10:00:00Z hello"], { text: "web-0/app", colour: 1 });
    sink.draw();
    flushRaf();
    expect(textOf(t.root)).toContain("web-0/app");
    expect(textOf(t.root)).toContain("partial error");
    expect(textOf(t.root)).toContain("streaming 2 pods");

    // Prefix toggle off & on
    t.view().act({ action: "prefix" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("Prefix off");
    flushRaf();
    expect(textOf(t.root)).not.toContain("web-0/app");

    t.view().act({ action: "prefix" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("Prefix on");
    flushRaf();

    // sink.error and sink.cut
    sink.error("pod lost");
    expect(t.flash).toHaveBeenLastCalledWith("logs: pod lost", "err");
    sink.cut();
    flushRaf();

    t.dispose();
  });
});

describe("LogsView: the last paths", () => {
  it("a head that fits, frames it does not know, a scroll at the bottom, left with no probe width, a scroll right after a restart", () => {
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "logs", container: "app" });
    const act = (action: string, key = "") => t.view().act({ action } as Binding, { key } as KeyboardEvent);
    t.cbs().onFrame({ t: "log", lines: ["2026-12-05T10:00:00Z a", "2026-12-05T10:00:01Z b"] });
    flushRaf();
    // Frames other than log, end and err change nothing.
    t.cbs().onFrame({ t: "hello" });
    expect(textOf(t.root)).not.toContain("stream ended");

    // At the bottom, a user scroll keeps the autoscroll on: the next line still scrolls into view.
    t.el.scrollTop = 900;
    t.el.props.onScroll();

    // No probe width: left still moves by a default character width.
    h.probeWidth = 0;
    act("columnLock");
    act("right");
    expect(t.el.scrollLeft).toBeGreaterThan(0);

    // A restart empties the buffer; a scroll before the next frame reads the old layout and stops at the first missing line.
    const headIdx = PRESETS.findIndex((p) => p.head);
    act("tail", String(headIdx));
    t.el.scrollTop = 3;
    t.el.props.onScroll();
    expect(textOf(t.root)).not.toContain("10:00:01Z b");
    // A head page that fits is kept whole and the stream goes on.
    t.cbs().onFrame({ t: "log", lines: ["2026-12-05T10:00:02Z c"] });
    flushRaf();
    expect(textOf(t.root)).not.toContain("the rest is cut");
    t.dispose();
  });

  it("a pod without containers streams with no container named", async () => {
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: {} } });
    const t = setup({ ns: "default", resource: "pods", name: "p0", view: "logs" });
    await vi.advanceTimersByTimeAsync(10);
    expect(t.openStream).toHaveBeenCalledWith(expect.objectContaining({ container: "" }), expect.any(Object));
    t.dispose();
  });

  it("highlights filter matches inside log lines and renders empty lines without error", () => {
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "logs", container: "app" });
    t.cbs().onFrame({ t: "log", lines: ["2026-12-05T10:00:00Z ", "2026-12-05T10:00:01Z hello world again"] });
    flushRaf();
    // Positive filter highlights matched span and leaves surrounding text unhighlighted.
    t.view().filter!.set("world");
    flushRaf();
    const marks = findAll(t.root, "mark").filter((m) => m.props.class === "fh");
    expect(marks).toHaveLength(1);
    expect(textOf(marks[0]!)).toBe("world");
    expect(textOf(t.root)).toContain("hello world again");
    // Empty-text line under an inverted filter hits the !text early return.
    t.view().filter!.set("!world");
    flushRaf();
    expect(findAll(t.root, "div").some((d) => d.props.class === "ll")).toBe(true);
    t.dispose();
  });

  it("freezes viewport at full buffer capacity when Autoscroll is off and resumes cleanly with pending lines", () => {
    const t = setup({ ns: "default", resource: "pods", name: "chatty", view: "logs", container: "main" });
    const act = (action: string, key = "") => t.view().act({ action } as Binding, { key } as KeyboardEvent);

    // Fill to LOG_CAP while following
    t.cbs().onFrame({ t: "log", lines: Array.from({ length: LOG_CAP }, (_, i) => `line-${i}`) });
    flushRaf();
    expect(textOf(t.root)).toContain(`line-${LOG_CAP - 1}`);

    // Pre-hold eviction anchor test: 5 lines push before rAF and user pauses before rAF -> viewport stays pinned to old line
    const topBeforePause = t.el.scrollTop;
    t.cbs().onFrame({ t: "log", lines: Array.from({ length: 5 }, (_, i) => `evict-${i}`) });
    act("autoscroll");
    flushRaf();
    expect(t.el.scrollTop).toBe(topBeforePause - 5 * 18);

    // Scroll up a page while paused (at topBeforePause - 5*18 - 182)
    act("pageUp");
    flushRaf();
    const pausedTop = t.el.scrollTop;
    const winSnap = textOf(findAll(t.root, "div").find((d) => d.props.class === "log-win")!);

    // Incoming chatty stream while Autoscroll:Off must NOT scroll or overwrite visible lines
    t.cbs().onFrame({ t: "log", lines: Array.from({ length: 20 }, (_, i) => `new-${i}`) });
    flushRaf();
    expect(t.el.scrollTop).toBe(pausedTop);
    expect(textOf(findAll(t.root, "div").find((d) => d.props.class === "log-win")!)).toBe(winSnap);
    expect(textOf(t.root)).not.toContain("new-19");
    const pausedBtn = findAll(t.root, "button").find((b) => textOf(b).startsWith("Paused:"))!;
    expect(pausedBtn).toBeDefined();
    expect(textOf(pausedBtn)).toBe("Paused:+20 new");

    // Clicking Paused:+20 new (or pressing G) resumes autoscroll, flushes pending lines, and jumps to bottom
    const pausedPd = vi.fn();
    pausedBtn.props.onMouseDown({ preventDefault: pausedPd });
    expect(pausedPd).toHaveBeenCalledTimes(1);
    pausedBtn.props.onClick();
    flushRaf();
    expect(textOf(t.root)).toContain("new-19");
    expect(findAll(t.root, "button").find((b) => textOf(b).startsWith("Paused:"))).toBeUndefined();
    t.dispose();
  });

  it("omits range hints and Autoscroll on previous logs, allows Esc while resolving, and honours saved Wrap pref", async () => {
    // Saved wrap preference is honoured on open and persisted on toggle
    const store = new Map<string, string>([[WRAP_KEY, "1"]]);
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => void store.set(k, v),
      removeItem: (k: string) => void store.delete(k),
    });

    const tPrev = setup({ ns: "default", resource: "pods", name: "app-0", view: "logs", container: "main", previous: true });
    expect(tPrev.view().numHints).toEqual([]);
    expect(tPrev.view().hidden).toContain("autoscroll");
    expect(findAll(tPrev.root, "button").some((b) => textOf(b).startsWith("Autoscroll:"))).toBe(false);
    expect(tPrev.el.props.classList.wrap).toBe(true);
    // Toggling wrap persists to localStorage and notifies
    tPrev.view().act({ action: "wrap" } as Binding, {} as KeyboardEvent);
    expect(tPrev.el.props.classList.wrap).toBe(false);
    expect(store.has(WRAP_KEY)).toBe(false);
    // Synced account preference updates wrap live
    store.set(WRAP_KEY, "1");
    notifyPrefsApplied();
    expect(tPrev.el.props.classList.wrap).toBe(true);
    // Autoscroll action is a no-op on previous logs
    tPrev.flash.mockClear();
    tPrev.view().act({ action: "autoscroll" } as Binding, {} as KeyboardEvent);
    expect(tPrev.flash).not.toHaveBeenCalled();
    tPrev.dispose();

    // Resolving phase allows Esc to go back immediately
    h.getObjectJson.mockImplementationOnce(() => new Promise(() => {}));
    const tRes = setup({ ns: "default", resource: "pods", name: "slow-pod", view: "logs" });
    expect(tRes.view().ctxs).toContain("ended");
    tRes.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(tRes.back).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(5000);
    expect(textOf(tRes.root)).toContain("Waiting for the API server");
    tRes.dispose();
  });
});

describe("LogsView export of the log", () => {
  const route: Route = { ns: "default", resource: "pods", name: "web-0", view: "logs", container: "app" };
  const open = () => {
    const t = setup(route);
    const main = t.cbs();
    const frames: ((f: any) => void)[] = [];
    const exportClose = vi.fn();
    const msgs: any[] = [];
    t.openStream.mockImplementation((m: any, cbs: any) => {
      msgs.push(m);
      frames.push(cbs.onFrame);
      return { close: exportClose, sendData: vi.fn(), resize: vi.fn() };
    });
    const button = () => findAll(t.root, "button").find((b) => b.props["aria-label"] === "Download log")!;
    const act = (action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
    return { t, main, frames, msgs, exportClose, button, act };
  };

  it("opens the popover with the times on the screen and saves what it asks for", async () => {
    h.exportProps = null;
    const x = open();
    const md = { preventDefault: vi.fn() };
    x.button().props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    x.button().props.onClick();
    await vi.waitFor(() => expect(h.exportProps).not.toBeNull());
    expect(h.exportProps.shown()).toBeNull();
    x.main.onFrame({ t: "log", lines: ["no time here", "2026-12-05T10:00:00Z a", "2026-12-05T10:00:05Z b", "tail without time"] });
    flushRaf();
    expect(h.exportProps.shown()).toEqual({ from: Date.parse("2026-12-05T10:00:00Z"), to: Date.parse("2026-12-05T10:00:05Z") });
    expect(h.exportProps.msg).toMatchObject({ follow: false, container: "app" });
    expect(h.exportProps.ws).toBe(x.t.env.ws);
    expect(h.exportProps.msg.tailLines).toBeUndefined();

    h.exportProps.onExport("shown");
    expect(x.t.flash).toHaveBeenLastCalledWith(expect.stringMatching(/^saved 4 lines as .*\.log$/));
    expect(x.t.el.focus).toHaveBeenCalledWith({ preventScroll: true });

    x.button().props.onClick();
    x.button().props.onClick();
    x.button().props.onClick();
    h.exportProps.onClose();

    vi.setSystemTime(new Date("2026-12-05T10:10:00Z"));
    h.exportProps.onExport("all", { from: Date.parse("2026-12-05T10:00:00Z"), to: Date.parse("2026-12-05T10:05:00Z") });
    expect(x.t.flash).toHaveBeenLastCalledWith("reading the log of that time…");
    expect(x.msgs.at(-1)).toMatchObject({ timestamps: true, sinceSeconds: 601 });
    x.frames.at(-1)!({ t: "end" });
    expect(x.t.flash).toHaveBeenLastCalledWith("no lines logged in that time, nothing saved", "err");
    x.t.dispose();
  });

  it("reads the whole log with S, shows the progress, cancels on a second press and reports how it ended", () => {
    const x = open();
    x.act("saveAll");
    expect(x.t.flash).toHaveBeenLastCalledWith("reading the whole log…");
    x.frames.at(-1)!({ t: "log", lines: ["one", "two"] });
    expect(x.button().props.title).toBe("Cancel the download (S)");
    expect(textOf(x.button())).toContain("MB, cancel");
    x.button().props.onClick();
    expect(x.t.flash).toHaveBeenLastCalledWith("log export cancelled");
    expect(x.exportClose).toHaveBeenCalled();
    expect(x.button().props.title).toBe("Download the log as a .log file");

    x.act("saveAll");
    x.frames.at(-1)!({ t: "log", lines: ["one", "two"] });
    x.frames.at(-1)!({ t: "end" });
    expect(x.t.flash).toHaveBeenLastCalledWith(expect.stringMatching(/^saved 2 lines as /));
    expect(URL.createObjectURL).toHaveBeenCalled();

    x.act("saveAll");
    x.frames.at(-1)!({ t: "err", code: 500, message: "kubelet down" });
    expect(x.t.flash).toHaveBeenLastCalledWith(expect.stringContaining("log export failed: "), "err");

    x.act("saveAll");
    x.frames.at(-1)!({ t: "log", lines: ["x".repeat(101 * 1024 * 1024)] });
    expect(x.t.flash).toHaveBeenLastCalledWith(expect.stringContaining("log over 100 MB: saved the first 0 lines"), "err");
    x.t.dispose();
  });

  it("starts the stream again with r, resolving the containers again when none is known", async () => {
    const x = open();
    x.act("retry");
    expect(x.t.openStream).toHaveBeenCalledTimes(2);
    x.t.dispose();

    h.getObjectJson.mockRejectedValueOnce(new Error("pod gone")).mockResolvedValueOnce({ object: { spec: { containers: [{ name: "only" }] } } });
    const t = setup({ ns: "default", resource: "pods", name: "p", view: "logs" });
    await vi.advanceTimersByTimeAsync(10);
    expect(t.openStream).not.toHaveBeenCalled();
    t.view().act({ action: "retry" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.openStream).toHaveBeenCalledWith(expect.objectContaining({ container: "only" }), expect.any(Object));
    t.dispose();
  });

  it("saves the shown lines straight away for the logs of several pods, which have no export of the whole log", () => {
    let sink!: FeedSink;
    const source: LogFeed = { kind: "deployment", scope: "d/w", fileName: "deployment-web", start: (_p: unknown, s: FeedSink) => void (sink = s), info: () => ({ extra: "" }), dispose() {} } as unknown as LogFeed;
    const t = setup({ ns: "default", resource: "deployments", name: "web", view: "logs" }, source);
    sink.buf.push(["line"]);
    sink.draw();
    flushRaf();
    findAll(t.root, "button").find((b) => b.props["aria-label"] === "Download log")!.props.onClick();
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringMatching(/^saved 1 line as deployment-web/));
    t.view().act({ action: "saveAll" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "retry" } as Binding, {} as KeyboardEvent);
    expect(t.openStream).not.toHaveBeenCalled();
    t.dispose();
  });
});

describe("LogsView: ephemeral containers and the server's words", () => {
  it("marks a debug container in the picker", async () => {
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "a" }], ephemeralContainers: [{ name: "dbg" }] } } });
    const t = setup({ ns: "default", resource: "pods", name: "p", view: "logs" });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.pickerProps.items).toContainEqual({ value: "dbg", label: "dbg", note: "(ephemeral)" });
    t.dispose();
  });

  it("repeats what the API server said over the lines that are already there", () => {
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "logs", container: "app" });
    t.cbs().onFrame({ t: "log", lines: ["2026-12-05T10:00:00Z one"] });
    t.cbs().onFrame({ t: "err", code: 504, reason: "apiserver_timeout", message: "etcd is slow" });
    flushRaf();
    expect(textOf(t.root)).toContain("(etcd is slow)");
    t.dispose();
  });
});
