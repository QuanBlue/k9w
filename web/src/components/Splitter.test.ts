import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Node as BaseNode } from "../test/renderer";

interface SplitNode extends BaseNode {
  parentElement: FakeBox;
  nextElementSibling: FakeBox | null;
  previousElementSibling: FakeBox | null;
  attrs: Record<string, string>;
  classes: Set<string>;
  captured: Set<number>;
  setAttribute: (k: string, v: string) => void;
  setPointerCapture: (id: number) => void;
  hasPointerCapture: (id: number) => boolean;
  releasePointerCapture: (id: number) => void;
  classList: { add: (c: string) => void; remove: (c: string) => void };
}

interface FakeBox {
  width: number;
  styleProps: Record<string, string>;
  style: { setProperty: (k: string, v: string) => void; removeProperty: (k: string) => void };
  getBoundingClientRect: () => { width: number };
  appendChild: ReturnType<typeof vi.fn>;
}

const state = vi.hoisted(() => ({
  parentWidth: 1000,
  sizedWidth: 300,
  otherWidth: 690,
  probeWidth: 800, // 8px/ch
  roCallbacks: [] as (() => void)[],
  moCallbacks: [] as (() => void)[],
  roUnobserve: vi.fn(),
  roObserve: vi.fn(),
  roDisconnect: vi.fn(),
  moDisconnect: vi.fn(),
  saved: new Map<string, number | null>(),
  bodyClasses: new Set<string>(),
  winEvents: [] as string[],
  parentBox: null as FakeBox | null,
  nextBox: null as FakeBox | null,
  prevBox: null as FakeBox | null,
}));

vi.mock("../splitter", async (orig) => ({
  ...(await orig<typeof import("../splitter")>()),
  loadFrac: (k: string) => state.saved.get(k) ?? null,
  saveFrac: (k: string, f: number | null) => {
    if (f === null) state.saved.delete(k);
    else state.saved.set(k, f);
  },
}));

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as SplitNode;
      n.attrs = {};
      n.classes = new Set();
      n.captured = new Set();
      Object.defineProperties(n, {
        parentElement: { get: () => state.parentBox!, configurable: true },
        nextElementSibling: { get: () => state.nextBox, configurable: true },
        previousElementSibling: { get: () => state.prevBox, configurable: true },
      });
      n.setAttribute = (k, v) => {
        n.attrs[k] = v;
      };
      n.setPointerCapture = (id) => n.captured.add(id);
      n.hasPointerCapture = (id) => n.captured.has(id);
      n.releasePointerCapture = (id) => n.captured.delete(id);
      n.classList = {
        add: (c) => n.classes.add(c),
        remove: (c) => n.classes.delete(c),
      };
      return n;
    },
  };
});

import { createComponent, createNode, render } from "../test/renderer";
import { notifyPrefsApplied } from "../prefsBus";
import { Splitter } from "./Splitter";

function makeBox(getW: () => number): FakeBox {
  const styleProps: Record<string, string> = {};
  return {
    get width() {
      return getW();
    },
    styleProps,
    style: {
      setProperty: (k, v) => {
        styleProps[k] = v;
      },
      removeProperty: (k) => {
        delete styleProps[k];
      },
    },
    getBoundingClientRect: () => ({ width: getW() }),
    appendChild: vi.fn(),
  };
}

beforeEach(() => {
  state.parentWidth = 1000;
  state.sizedWidth = 300;
  state.otherWidth = 690;
  state.probeWidth = 800;
  state.roCallbacks = [];
  state.moCallbacks = [];
  state.roUnobserve = vi.fn();
  state.roObserve = vi.fn();
  state.roDisconnect = vi.fn();
  state.moDisconnect = vi.fn();
  state.saved.clear();
  state.bodyClasses.clear();
  state.winEvents = [];
  state.parentBox = makeBox(() => state.parentWidth);
  state.nextBox = makeBox(() => state.sizedWidth);
  state.prevBox = makeBox(() => state.otherWidth);

  vi.stubGlobal("document", {
    body: {
      classList: {
        add: (c: string) => state.bodyClasses.add(c),
        remove: (c: string) => state.bodyClasses.delete(c),
      },
    },
    createElement: () => ({
      style: { cssText: "" },
      getBoundingClientRect: () => ({ width: state.probeWidth }),
      remove: vi.fn(),
    }),
  });
  vi.stubGlobal("window", {
    dispatchEvent: (e: Event) => state.winEvents.push(e.type),
  });
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(cb: () => void) {
        state.roCallbacks.push(cb);
      }
      observe(el: unknown) {
        state.roObserve(el);
      }
      unobserve(el: unknown) {
        state.roUnobserve(el);
      }
      disconnect() {
        state.roDisconnect();
      }
    },
  );
  vi.stubGlobal(
    "MutationObserver",
    class {
      constructor(cb: () => void) {
        state.moCallbacks.push(cb);
      }
      observe() {}
      disconnect() {
        state.moDisconnect();
      }
    },
  );
});

afterEach(() => vi.unstubAllGlobals());

describe("Splitter", () => {
  it("resets an unsaved terminal split to the CSS default when reopened", () => {
    state.prevBox = makeBox(() => state.sizedWidth);
    state.nextBox = makeBox(() => state.otherWidth);
    const mount = () => {
      const root = createNode("root");
      const dispose = render(() => createComponent(Splitter as any, {
        edge: "start", cssVar: "--term-left-w", minSized: 24, minOther: 24, label: "Terminal split width",
      }) as any, root);
      return { handle: root.kids[0] as SplitNode, dispose };
    };
    const first = mount();
    first.handle.props.onPointerDown({ button: 0, pointerId: 1, clientX: 300, preventDefault: vi.fn() });
    first.handle.props.onPointerMove({ clientX: 400 });
    state.sizedWidth = 400;
    first.handle.props.onPointerUp({ pointerId: 1 });
    notifyPrefsApplied();
    expect(state.parentBox!.styleProps["--term-left-w"]).toBe("400px");
    expect(state.saved.size).toBe(0);
    first.dispose();
    const second = mount();
    expect(state.parentBox!.styleProps["--term-left-w"]).toBeUndefined();
    second.dispose();
  });

  it("restores saved width, drags edge='end', resets on dblclick, handles resize/mutation observers and cleanup", () => {
    state.saved.set("k9w.split", 0.35);
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(Splitter as any, {
          storeKey: "k9w.split",
          edge: "end",
          cssVar: "--pane-w",
          minSized: 20,
          minOther: 30,
          label: "Resize pane",
        }) as any,
      root,
    );

    const handle = root.kids[0] as SplitNode;
    expect(handle.props.role).toBe("separator");
    expect(state.parentBox!.styleProps["--pane-w"]).toBe("350px");
    expect(handle.attrs["aria-valuenow"]).toBe("300");

    // MouseDown prevents default to avoid taking focus
    const mdPrev = vi.fn();
    handle.props.onMouseDown({ preventDefault: mdPrev });
    expect(mdPrev).toHaveBeenCalledTimes(1);

    // Non-left click ignored; pointerMove/pointerUp before drag ignored
    handle.props.onPointerDown({ button: 2, pointerId: 1, clientX: 500, preventDefault: vi.fn() });
    handle.props.onPointerMove({ clientX: 450 });
    handle.props.onPointerUp({ pointerId: 1 });
    expect(state.bodyClasses.has("splitting")).toBe(false);

    // Left pointerDown -> pointerMove -> pointerUp saves fraction and refits
    handle.props.onPointerDown({ button: 0, pointerId: 7, clientX: 500, preventDefault: vi.fn() });
    expect(state.bodyClasses.has("splitting")).toBe(true);
    expect(handle.classes.has("dragging")).toBe(true);

    // ResizeObserver during drag updates aria without restoring old fraction
    state.roCallbacks.forEach((cb) => cb());

    handle.props.onPointerMove({ clientX: 400 }); // dx = -100, end edge => 300 - (-100) = 400
    expect(state.parentBox!.styleProps["--pane-w"]).toBe("400px");

    state.sizedWidth = 400;
    handle.props.onPointerUp({ pointerId: 7 });
    expect(state.bodyClasses.has("splitting")).toBe(false);
    expect(handle.captured.size).toBe(0);
    expect(state.saved.get("k9w.split")).toBeCloseTo(0.4);
    expect(state.winEvents).toContain("resize");

    // ResizeObserver outside drag restores fraction
    state.roCallbacks.forEach((cb) => cb());

    // MutationObserver switches observed pane when sibling changes
    const oldPane = state.nextBox;
    state.nextBox = makeBox(() => 420);
    state.moCallbacks.forEach((cb) => cb());
    expect(state.roUnobserve).toHaveBeenCalledWith(oldPane);
    expect(state.roObserve).toHaveBeenCalledWith(state.nextBox);
    // Calling again with same pane is a no-op
    state.moCallbacks.forEach((cb) => cb());

    // Double click resets saved fraction and removes CSS var
    handle.props.onDblClick();
    expect(state.saved.has("k9w.split")).toBe(false);
    expect(state.parentBox!.styleProps["--pane-w"]).toBeUndefined();

    dispose();
    expect(state.roDisconnect).toHaveBeenCalledTimes(1);
    expect(state.moDisconnect).toHaveBeenCalledTimes(1);
  });

  it("supports edge='start', zero-width probe fallback, and missing siblings", () => {
    state.probeWidth = 0;
    state.nextBox = null;
    state.prevBox = null;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(Splitter as any, {
          storeKey: "k9w.start",
          edge: "start",
          cssVar: "--left-w",
          minSized: 10,
          minOther: 10,
          label: "Left pane",
        }) as any,
      root,
    );
    const handle = root.kids[0] as SplitNode;
    handle.props.onPointerDown({ button: 0, pointerId: 1, clientX: 100, preventDefault: vi.fn() });
    handle.props.onPointerMove({ clientX: 250 });
    expect(state.parentBox!.styleProps["--left-w"]).toBe("80px");
    handle.props.onPointerCancel({ pointerId: 1 });
    expect(state.bodyClasses.has("splitting")).toBe(false);
    dispose();
  });

  it("handles onPrefsApplied (reset and restore), uncaptured pointerUp, zero-width parent, and null sibling mutation", () => {
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(Splitter as any, {
          storeKey: "k9w.prefs",
          edge: "end",
          cssVar: "--prefs-w",
          minSized: 10,
          minOther: 10,
          label: "Prefs pane",
        }) as any,
      root,
    );
    const handle = root.kids[0] as SplitNode;

    // onPrefsApplied with saved value restores width
    state.saved.set("k9w.prefs", 0.3);
    notifyPrefsApplied();
    expect(state.parentBox!.styleProps["--prefs-w"]).toBe("300px");

    // onPrefsApplied with cleared value removes CSS var
    state.saved.delete("k9w.prefs");
    notifyPrefsApplied();
    expect(state.parentBox!.styleProps["--prefs-w"]).toBeUndefined();

    // PointerUp when capture was already lost and parent total width is 0
    handle.props.onPointerDown({ button: 0, pointerId: 9, clientX: 200, preventDefault: vi.fn() });
    handle.captured.clear();
    state.parentWidth = 0;
    handle.props.onPointerUp({ pointerId: 9 });
    expect(state.saved.has("k9w.prefs")).toBe(false);

    // MutationObserver when sibling disappears (s is null)
    state.nextBox = null;
    state.moCallbacks.forEach((cb) => cb());
    expect(state.roUnobserve).toHaveBeenCalled();

    dispose();
  });
});
