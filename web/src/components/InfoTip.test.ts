import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { InfoTip, placeTip, suppressFocusTip } from "./InfoTip";

type Listener = (e: any) => void;

function makeDoc() {
  const listeners = new Map<string, Set<Listener>>();
  const doc = {
    addEventListener(type: string, fn: Listener) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: Listener) {
      listeners.get(type)?.delete(fn);
    },
    emit(type: string, event: any) {
      for (const fn of [...(listeners.get(type) ?? [])]) fn(event);
    },
    listeners,
  };
  return doc;
}

const find = (n: Node, pred: (x: Node) => boolean): Node | undefined => (pred(n) ? n : n.kids.map((k) => find(k, pred)).find(Boolean));
const contains = (a: Node, b: Node): boolean => a === b || a.kids.some((k) => contains(k, b));
const hasClass = (n: Node, cls: string) => String(n.props.class ?? "").split(/\s+/).includes(cls);

let doc: ReturnType<typeof makeDoc>;

beforeEach(() => {
  doc = makeDoc();
  vi.stubGlobal("document", doc);
  vi.stubGlobal("window", {
    innerWidth: 1000,
    innerHeight: 800,
    addEventListener() {},
    removeEventListener() {},
  });
});

afterEach(() => vi.unstubAllGlobals());

function mountTip(props: Record<string, unknown> = {}) {
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(InfoTip as any, {
        text: "Explains what this option does.",
        ...props,
      }) as any,
    root,
  );
  // Patch contains() on all nodes so outside-click checks work in the DOM-less renderer.
  findAll(root, "span").concat(findAll(root, "button"), findAll(root, "div")).forEach((n) => {
    (n as any).contains = (o: Node) => contains(n, o);
  });
  const btn = () => find(root, (n) => n.tag === "button")!;
  const tip = () => find(root, (n) => n.props.role === "tooltip")!;
  const isOpen = () => hasClass(tip(), "info-tip-open");
  return { root, btn, tip, isOpen, dispose };
}

describe("placeTip", () => {
  it("places below when there is room and clamps horizontally inside viewport", () => {
    expect(placeTip({ left: 100, top: 40, bottom: 56 }, { w: 200, h: 40 }, { w: 800, h: 600 })).toEqual({
      left: 100,
      top: 62,
      side: "below",
    });
    expect(placeTip({ left: 750, top: 40, bottom: 56 }, { w: 200, h: 40 }, { w: 800, h: 600 })).toEqual({
      left: 592,
      top: 62,
      side: "below",
    });
    expect(placeTip({ left: -10, top: 40, bottom: 56 }, { w: 200, h: 40 }, { w: 800, h: 600 })).toEqual({
      left: 8,
      top: 62,
      side: "below",
    });
  });

  it("flips above when there is not enough room below", () => {
    expect(placeTip({ left: 100, top: 520, bottom: 540 }, { w: 200, h: 80 }, { w: 800, h: 600 })).toEqual({
      left: 100,
      top: 434,
      side: "above",
    });
  });
});

describe("InfoTip", () => {
  it("renders the ⓘ glyph, role=tooltip, and wires id/data attributes", () => {
    const t = mountTip({
      id: "tip-mode",
      label: "Info for mode",
      data: { "data-dbg-help": "mode" },
    });
    expect(textOf(t.btn())).toBe("ⓘ");
    expect(t.btn().props["aria-label"]).toBe("Info for mode");
    expect(t.btn().props["aria-expanded"]).toBe(false);
    expect(t.btn().props.tabindex).toBe(0);
    expect(t.tip().props.id).toBe("tip-mode");
    expect(t.tip().props.role).toBe("tooltip");
    expect(t.tip().props["data-dbg-help"]).toBe("mode");
    expect(textOf(t.tip())).toBe("Explains what this option does.");
    expect(t.isOpen()).toBe(false);
    t.dispose();
  });

  it("shows on hover and hides on mouse leave", () => {
    const t = mountTip();
    t.btn().props.onMouseEnter?.();
    expect(t.isOpen()).toBe(true);
    expect(t.btn().props["aria-expanded"]).toBe(true);
    t.btn().props.onMouseLeave?.();
    expect(t.isOpen()).toBe(false);
    expect(t.btn().props["aria-expanded"]).toBe(false);
    t.dispose();
  });

  it("shows on standalone focus and hides on blur", () => {
    const t = mountTip();
    t.btn().props.onFocus?.();
    expect(t.isOpen()).toBe(true);
    t.btn().props.onBlur?.();
    expect(t.isOpen()).toBe(false);
    t.dispose();
  });

  it("wires aria-describedby control focus without adding a Tab stop when `for` is set", () => {
    const t = mountTip({ id: "help-cmd", for: "dbg-command" });
    expect(t.btn().props.tabindex).toBe(-1);

    const ctl = {
      id: "dbg-command",
      getAttribute: (k: string) => (k === "aria-describedby" ? "help-cmd" : null),
    };
    const other = { id: "other", getAttribute: () => null };

    // Initial programmatic focus wrapped in suppressFocusTip does not pop the tooltip.
    suppressFocusTip(() => doc.emit("focusin", { target: ctl }));
    expect(t.isOpen()).toBe(false);

    // Real keyboard focus opens it; moving focus elsewhere closes it.
    doc.emit("focusin", { target: ctl });
    expect(t.isOpen()).toBe(true);
    doc.emit("focusout", { target: ctl, relatedTarget: other });
    expect(t.isOpen()).toBe(false);

    // Matching by aria-describedby also supports multi-input controls (like DurationField).
    const subInput = {
      id: "dbg-command-h",
      getAttribute: (k: string) => (k === "aria-describedby" ? "help-cmd" : null),
    };
    doc.emit("focusin", { target: subInput });
    expect(t.isOpen()).toBe(true);
    // Moving between inputs sharing the same aria-describedby keeps the tooltip open.
    doc.emit("focusout", { target: subInput, relatedTarget: ctl });
    expect(t.isOpen()).toBe(true);
    doc.emit("focusout", { target: ctl, relatedTarget: other });
    expect(t.isOpen()).toBe(false);

    // Expanded dropdown controls suppress the tooltip.
    const expanded = {
      id: "dbg-command",
      getAttribute: (k: string) => (k === "aria-expanded" ? "true" : null),
    };
    doc.emit("focusin", { target: expanded });
    expect(t.isOpen()).toBe(false);

    t.dispose();
  });

  it("stays closed when the browser window gets the focus back", () => {
    const { isOpen } = mountTip({ for: "dir" });
    const ctl = createNode("input");
    (ctl as any).id = "dir";
    let windowFocused = true;
    (doc as any).hasFocus = () => windowFocused;
    doc.emit("focusin", { target: ctl });
    expect(isOpen()).toBe(true);
    windowFocused = false;
    doc.emit("focusout", { target: ctl, relatedTarget: null });
    windowFocused = true;
    doc.emit("focusin", { target: ctl });
    expect(isOpen()).toBe(false);
    // Going to the field again opens it.
    doc.emit("focusout", { target: ctl, relatedTarget: null });
    doc.emit("focusin", { target: ctl });
    expect(isOpen()).toBe(true);
  });

  it("hides on Escape and stops propagation only while open", () => {
    const t = mountTip();
    t.btn().props.onMouseEnter?.();
    expect(t.isOpen()).toBe(true);

    const esc = { key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() };
    doc.emit("keydown", esc);
    expect(esc.preventDefault).toHaveBeenCalled();
    expect(esc.stopPropagation).toHaveBeenCalled();
    expect(t.isOpen()).toBe(false);

    // Closed: Escape listener is detached so parent dialogs receive it.
    const esc2 = { key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() };
    doc.emit("keydown", esc2);
    expect(esc2.preventDefault).not.toHaveBeenCalled();
    expect(esc2.stopPropagation).not.toHaveBeenCalled();
    t.dispose();
  });

  it("a tip opened only by keyboard focus closes on Escape and lets the key through", () => {
    const t = mountTip();
    t.btn().props.onFocus?.();
    expect(t.isOpen()).toBe(true);

    const esc = { key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() };
    doc.emit("keydown", esc);
    expect(t.isOpen()).toBe(false);
    expect(esc.preventDefault).not.toHaveBeenCalled();
    expect(esc.stopPropagation).not.toHaveBeenCalled();
    t.dispose();
  });

  it("toggles on touch tap and closes on outside tap", () => {
    const t = mountTip();
    const clickEvt = { preventDefault: vi.fn(), stopPropagation: vi.fn() };

    // Touch tap 1: pointerdown(touch) + synthetic mouseenter + click -> open.
    t.btn().props.onPointerDown?.({ pointerType: "touch" });
    t.btn().props.onMouseEnter?.();
    t.btn().props.onClick?.(clickEvt);
    expect(t.isOpen()).toBe(true);

    // Touch tap 2: pointerdown(touch) + click -> closed.
    t.btn().props.onPointerDown?.({ pointerType: "touch" });
    t.btn().props.onClick?.(clickEvt);
    expect(t.isOpen()).toBe(false);

    // Open again, then tap outside -> closed.
    t.btn().props.onPointerDown?.({ pointerType: "touch" });
    t.btn().props.onClick?.(clickEvt);
    expect(t.isOpen()).toBe(true);
    doc.emit("pointerdown", { target: createNode("div") });
    expect(t.isOpen()).toBe(false);

    t.dispose();
  });
});

describe("InfoTip: placement, pointer focus and pinning", () => {
  const click = () => ({ preventDefault: vi.fn(), stopPropagation: vi.fn() });

  it("moves the tip next to its button, and leaves it alone without layout", async () => {
    const t = mountTip();
    const style: Record<string, string> = {};
    const tip = t.tip() as any;
    tip.style = style;
    t.btn().props.onMouseEnter();
    await Promise.resolve();
    expect(style).toEqual({});
    t.btn().props.onMouseLeave();

    Object.assign(t.btn(), { getBoundingClientRect: () => ({ left: 100, top: 700, bottom: 720 }) });
    // The tip's containing block starts at (10, 20), as inside a dialog with a backdrop filter.
    tip.getBoundingClientRect = () => ({ left: 10, top: 20, width: 200, height: 100 });
    t.btn().props.onMouseEnter();
    await Promise.resolve();
    expect(style).toEqual({ left: "90px", top: "574px" });
    expect(t.tip().props["data-side"]).toBe("above");
    t.dispose();
  });

  it("does not open for a focus that comes from a click, and keeps the focus on the field", () => {
    vi.useFakeTimers();
    try {
      const t = mountTip({ for: "f" });
      const ctl = { id: "f", getAttribute: () => null };
      const preventDefault = vi.fn();
      t.btn().props.onMouseDown({ preventDefault });
      expect(preventDefault).toHaveBeenCalled();
      for (const type of ["pointerdown", "mousedown"]) {
        doc.emit(type, {});
        doc.emit("focusin", { target: ctl });
        t.btn().props.onFocus();
        expect(t.isOpen()).toBe(false);
        vi.advanceTimersByTime(60);
      }
      doc.emit("focusin", { target: ctl });
      expect(t.isOpen()).toBe(true);
      // Something that is not the control: nothing changes.
      doc.emit("focusin", { target: null });
      doc.emit("focusout", { target: null, relatedTarget: null });
      expect(t.isOpen()).toBe(true);
      t.dispose();
    } finally {
      vi.useRealTimers();
    }
  });

  it("closes once the field opens its own list", async () => {
    const t = mountTip({ for: "f" });
    let expanded = "false";
    const ctl = { id: "f", getAttribute: (k: string) => (k === "aria-expanded" ? expanded : null) };
    doc.emit("focusin", { target: ctl });
    doc.emit("click", { target: ctl });
    await Promise.resolve();
    expect(t.isOpen()).toBe(true);
    expanded = "true";
    doc.emit("keydown", { target: { id: "other", getAttribute: () => "true" }, key: "a" });
    await Promise.resolve();
    expect(t.isOpen()).toBe(true);
    doc.emit("click", { target: null });
    doc.emit("click", { target: ctl });
    await Promise.resolve();
    expect(t.isOpen()).toBe(false);
    t.dispose();
  });

  it("a mouse click pins the hovered tip, and a second click hides it until the pointer returns", () => {
    const t = mountTip();
    t.btn().props.onPointerEnter({ pointerType: "mouse" });
    t.btn().props.onPointerEnter({ pointerType: "" });
    t.btn().props.onPointerDown({});
    t.btn().props.onMouseEnter();
    t.btn().props.onClick(click());
    t.btn().props.onMouseLeave();
    t.btn().props.onMouseEnter();
    expect(t.isOpen()).toBe(true);
    // Escape and other keys: only Escape closes.
    doc.emit("keydown", { key: "a", target: null });
    expect(t.isOpen()).toBe(true);
    t.btn().props.onClick(click());
    expect(t.isOpen()).toBe(false);
    t.btn().props.onMouseLeave();
    t.btn().props.onMouseEnter();
    expect(t.isOpen()).toBe(true);
    t.dispose();
  });

  it("keeps a tip that is only hovered when something else is pressed", () => {
    const t = mountTip();
    t.btn().props.onMouseEnter();
    expect(t.isOpen()).toBe(true);
    doc.emit("pointerdown", { target: createNode("div") });
    expect(t.isOpen()).toBe(true);
    t.dispose();
  });

  it("stays pinned for a tap inside itself, and a touch leaving does not count as a hover", () => {
    const t = mountTip();
    t.btn().props.onPointerEnter({ pointerType: "touch" });
    t.btn().props.onMouseEnter();
    expect(t.isOpen()).toBe(false);
    t.btn().props.onClick(click());
    doc.emit("mousedown", { target: t.btn() });
    doc.emit("pointerdown", { target: null });
    expect(t.isOpen()).toBe(false);
    t.btn().props.onClick(click());
    const inside = t.btn().kids[0];
    (t.btn() as any).contains = (n: unknown) => n === inside;
    doc.emit("pointerdown", { target: inside });
    t.btn().props.onMouseLeave();
    expect(t.isOpen()).toBe(true);
    t.btn().props.onMouseLeave();
    t.btn().props.onMouseEnter();
    expect(t.isOpen()).toBe(true);
    t.dispose();
  });

  it("works without a window or a full document", () => {
    vi.stubGlobal("window", undefined);
    vi.stubGlobal("document", {});
    const t = mountTip();
    t.btn().props.onFocus();
    expect(t.isOpen()).toBe(true);
    t.btn().props.onBlur();
    t.dispose();
    vi.stubGlobal("document", undefined);
    const bare = mountTip({ tabIndex: 3 });
    bare.btn().props.onMouseEnter();
    bare.btn().props.onFocus();
    expect(bare.isOpen()).toBe(true);
    expect(bare.btn().props.tabindex).toBe(3);
    bare.dispose();
  });
});

describe("InfoTip: several tips on one page", () => {
  it("opens only the tip that describes the focused control, and keeps an extra class", () => {
    const mine = mountTip({ for: "dir", class: "wide-tip" });
    const other = mountTip({ for: "name" });
    const ctl = createNode("input");
    (ctl as any).id = "dir";
    doc.emit("focusin", { target: ctl });
    expect(mine.isOpen()).toBe(true);
    expect(other.isOpen()).toBe(false);
    expect(find(mine.root, (n) => n.props.class === "info-tip wide-tip")).toBeDefined();
    mine.dispose();
    other.dispose();
  });
});
