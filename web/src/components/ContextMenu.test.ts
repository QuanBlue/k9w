// Mounts the right-click menu (ContextMenu.tsx) in the DOM-less renderer and drives it as the browser
// would: the document's capture keydown listener, mouse events on the backdrop and the items.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Node as BaseNode } from "../test/renderer";

const dom = vi.hoisted(() => ({ w: 120, h: 300, left: undefined as number | undefined, top: undefined as number | undefined, tipW: 220, tipH: 60, focused: [] as unknown[] }));

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as BaseNode & { getBoundingClientRect: () => { left?: number; top?: number; width: number; height: number } };
      n.getBoundingClientRect = () =>
        n.props.role === "tooltip"
          ? { left: 0, top: 0, width: dom.tipW, height: dom.tipH }
          : n.props.role === "menuitem"
            ? { left: dom.left, top: dom.top, width: dom.w, height: 20 }
            : { left: dom.left, top: dom.top, width: dom.w, height: dom.h };
      n.focus = () => void dom.focused.push(n);
      return n;
    },
  };
});

import { createComponent, findAll, render, textOf, type Node } from "../test/renderer";
import { closeContextMenu, ContextMenuHost, installNativeGuard, keysText, menuAt, openContextMenu, openRowMenu, setRowMenuSource, type CtxItem } from "./ContextMenu";

const docListeners = new Map<string, Set<(e: any) => void>>();
let active: unknown = null;
let selection: unknown = null;

beforeEach(() => {
  docListeners.clear();
  dom.focused = [];
  dom.w = 120;
  dom.h = 300;
  dom.left = undefined;
  dom.top = undefined;
  dom.tipW = 220;
  dom.tipH = 60;
  active = null;
  selection = null;
  vi.stubGlobal("window", { innerWidth: 1000, innerHeight: 800, getSelection: () => selection });
  vi.stubGlobal("document", {
    get activeElement() {
      return active;
    },
    addEventListener: (t: string, f: (e: any) => void, capture?: boolean) => {
      expect(capture).toBe(true);
      if (!docListeners.has(t)) docListeners.set(t, new Set());
      docListeners.get(t)!.add(f);
    },
    removeEventListener: (t: string, f: (e: any) => void) => docListeners.get(t)?.delete(f),
  });
});
afterEach(() => {
  closeContextMenu();
  setRowMenuSource(undefined);
  vi.unstubAllGlobals();
});

function mount() {
  const root: Node = { tag: "root", props: {}, kids: [], focus() {} };
  const dispose = render(() => createComponent(ContextMenuHost as any, {}) as any, root);
  const backdrop = () => findAll(root, "div").find((d) => d.props["data-ctxmenu"] === "");
  const box = () => findAll(root, "div").find((d) => d.props.role === "menu");
  const body = () => findAll(root, "div").find((d) => d.props.class === "menu-body");
  const items = () => findAll(root, "div").filter((d) => d.props.role === "menuitem");
  const tip = () => findAll(root, "div").find((d) => d.props.role === "tooltip");
  return { root, dispose, backdrop, box, body, items, tip };
}
function key(k: string, mods: Record<string, boolean> = {}) {
  const e = { key: k, ...mods, preventDefault: vi.fn(), stopPropagation: vi.fn() };
  docListeners.get("keydown")?.forEach((f) => f(e));
  return e;
}
const sel = (n: Node | undefined) => !!n?.props.classList?.sel;

function threeItems() {
  const runs = { a: vi.fn(), b: vi.fn(), c: vi.fn() };
  const items: CtxItem[] = [
    { label: "Describe", key: "d", run: runs.a },
    { label: "Edit", run: runs.b },
    { label: "Delete", key: "ctrl-d", run: runs.c, danger: true },
  ];
  return { runs, items };
}

describe("ContextMenu", () => {
  it("opens at the pointer of a right click, measured into the window, and focuses itself", () => {
    const t = mount();
    expect(t.backdrop()).toBeUndefined();
    const { items } = threeItems();
    const e = { clientX: 950, clientY: 700, preventDefault: vi.fn() } as unknown as MouseEvent;
    menuAt(e, "pod web-1", items);
    expect(e.preventDefault).toHaveBeenCalled();
    const box = t.box()!;
    expect(box.props["aria-label"]).toBe("pod web-1");
    // Visual title header is rendered inside the menu box
    expect(findAll(box, "div").some((d) => d.props.class === "ctx-title" && textOf(d) === "pod web-1")).toBe(true);
    // 1000 - 14 - 120 = 866; 800 - 14 - 300 = 486; the window is 800 - 28 = 772 tall
    expect(box.props.style).toEqual({ left: "866px", top: "486px", "max-height": "772px" });
    expect(dom.focused).toContain(box);
    const spans = (cls: string) => t.items().map((i) => findAll(i, "span").find((s) => s.props.class === cls)).map((s) => (s ? textOf(s) : undefined));
    expect(spans("ctx-label")).toEqual(["Describe", "Edit", "Delete"]);
    // the key hint shows only for items with a key
    expect(spans("ctx-key")).toEqual(["<d>", undefined, "<ctrl-d>"]);
    expect(t.items()[2]!.props.classList["ctx-danger"]).toBe(true);
    expect(t.items()[0]!.props.classList["ctx-danger"]).toBe(false);
    expect(sel(t.items()[0])).toBe(true);
    expect(textOf(t.root)).toContain("move");
    t.dispose();
    // gone with the host: no key listener is left
    expect(docListeners.get("keydown")?.size).toBe(0);
  });

  it("has no height limit in a window too small to keep any room", () => {
    vi.stubGlobal("window", { innerWidth: 1000, innerHeight: 20 });
    const t = mount();
    openContextMenu({ x: 5, y: 5, title: "x", items: threeItems().items });
    expect(t.box()!.props.style["max-height"]).toBeUndefined();
    t.dispose();
  });

  it("an empty menu does not open", () => {
    const t = mount();
    openContextMenu({ x: 1, y: 1, title: "none", items: [] });
    expect(t.backdrop()).toBeUndefined();
    t.dispose();
  });

  it("j/k move, Enter runs the item and closes without giving focus back", async () => {
    const back = { isConnected: true, focus: vi.fn() };
    active = back;
    const t = mount();
    const { runs, items } = threeItems();
    openContextMenu({ x: 10, y: 10, title: "m", items });
    const down = key("j");
    expect(down.preventDefault).toHaveBeenCalled();
    expect(down.stopPropagation).toHaveBeenCalled();
    expect(sel(t.items()[1])).toBe(true);
    key("k");
    key("k");
    expect(sel(t.items()[2])).toBe(true); // wraps
    key("Enter");
    expect(runs.c).toHaveBeenCalledOnce();
    expect(t.backdrop()).toBeUndefined();
    await Promise.resolve();
    expect(back.focus).not.toHaveBeenCalled();
    t.dispose();
  });

  it("Esc closes and gives the focus back to what had it; keys of the browser and other keys", async () => {
    const back = { isConnected: true, focus: vi.fn() };
    active = back;
    const t = mount();
    openContextMenu({ x: 10, y: 10, title: "m", items: threeItems().items });
    const ctrl = key("j", { ctrlKey: true });
    expect(ctrl.preventDefault).not.toHaveBeenCalled();
    expect(sel(t.items()[0])).toBe(true);
    const other = key("x");
    expect(other.preventDefault).toHaveBeenCalled(); // the menu's: nothing reaches the app under it
    expect(t.backdrop()).toBeDefined();
    key("Escape");
    expect(t.backdrop()).toBeUndefined();
    await Promise.resolve();
    expect(back.focus).toHaveBeenCalledWith({ preventScroll: true });
    t.dispose();
  });

  it("does not give the focus back to an element that left the page, or when nothing had it", async () => {
    const gone = { isConnected: false, focus: vi.fn() };
    active = gone;
    const t = mount();
    openContextMenu({ x: 10, y: 10, title: "m", items: threeItems().items });
    key("Escape");
    await Promise.resolve();
    expect(gone.focus).not.toHaveBeenCalled();
    active = null;
    openContextMenu({ x: 10, y: 10, title: "m", items: threeItems().items });
    key("Tab");
    expect(t.backdrop()).toBeUndefined();
    await Promise.resolve();
    t.dispose();
  });

  it("the pointer marks an item and a click runs it", () => {
    const t = mount();
    const { runs, items } = threeItems();
    openContextMenu({ x: 10, y: 10, title: "m", items });
    t.items()[1]!.props.onMouseMove();
    expect(sel(t.items()[1])).toBe(true);
    t.items()[1]!.props.onMouseMove(); // already there
    expect(sel(t.items()[1])).toBe(true);
    t.items()[1]!.props.onClick();
    expect(runs.b).toHaveBeenCalledOnce();
    expect(t.backdrop()).toBeUndefined();
    t.dispose();
  });

  it("a primary press on the backdrop closes; inside the box or with another button it does not", () => {
    const t = mount();
    openContextMenu({ x: 10, y: 10, title: "m", items: threeItems().items });
    const bd = t.backdrop()!;
    const inside = { target: t.box(), currentTarget: bd, button: 0, preventDefault: vi.fn() };
    bd.props.onMouseDown(inside);
    expect(inside.preventDefault).not.toHaveBeenCalled();
    expect(t.backdrop()).toBeDefined();
    const right = { target: bd, currentTarget: bd, button: 2, preventDefault: vi.fn() };
    bd.props.onMouseDown(right);
    expect(right.preventDefault).toHaveBeenCalled();
    expect(t.backdrop()).toBeDefined();
    bd.props.onMouseDown({ target: bd, currentTarget: bd, button: 0, preventDefault: vi.fn() });
    expect(t.backdrop()).toBeUndefined();
    t.dispose();
  });

  it("a right click on the backdrop closes the menu; on the box it only keeps the browser's away", () => {
    const t = mount();
    openContextMenu({ x: 10, y: 10, title: "m", items: threeItems().items });
    const bd = t.backdrop()!;
    const onBox = { target: t.box(), currentTarget: bd, preventDefault: vi.fn() };
    bd.props.onContextMenu(onBox);
    expect(onBox.preventDefault).toHaveBeenCalled();
    expect(t.backdrop()).toBeDefined();
    bd.props.onContextMenu({ target: bd, currentTarget: bd, preventDefault: vi.fn() });
    expect(t.backdrop()).toBeUndefined();
    t.dispose();
  });

  it("a row menu goes to the source the shell set, and to nothing without one", () => {
    openRowMenu({ x: 1, y: 2 }); // no source yet
    const src = vi.fn();
    setRowMenuSource(src);
    openRowMenu({ x: 3, y: 4 });
    expect(src).toHaveBeenCalledWith({ x: 3, y: 4 });
  });

  it("shows the info tooltip on hover and keyboard selection, links aria-describedby, and hides on mouse leave or items without info", async () => {
    const t = mount();
    const runs = { a: vi.fn(), b: vi.fn(), c: vi.fn() };
    const items: CtxItem[] = [
      { label: "Access", key: "x", info: "Who may use the cluster.", run: runs.a },
      { label: "Plain", run: runs.b },
      { label: "Right-sizing", key: "shift-r", info: "Turns right-sizing on or off for every replica.", run: runs.c },
    ];
    openContextMenu({ x: 100, y: 100, title: "default", items });

    // No marker on the rows: the info shows by itself on hover or selection.
    expect(t.box()!.props.classList["ctx-has-info"]).toBe(true);
    for (const i of t.items()) {
      expect(findAll(i, "span").filter((s) => s.props.class === "ctx-info")).toEqual([]);
      expect(textOf(i)).not.toContain("ⓘ");
    }

    // Hidden before hover or keyboard movement
    expect(t.tip()).toBeUndefined();
    expect(t.items().map((i) => i.props["aria-describedby"])).toEqual([undefined, undefined, undefined]);

    // Mouse hover shows tooltip and sets aria-describedby on the hovered row
    t.items()[0]!.props.onMouseEnter();
    await Promise.resolve();
    expect(t.tip()).toBeDefined();
    expect(t.tip()!.props.id).toBe("ctx-item-tip");
    expect(t.tip()!.props["data-side"]).toBe("right");
    expect(textOf(t.tip()!)).toContain("Access");
    expect(textOf(t.tip()!)).toContain("Who may use the cluster.");
    expect(t.items()[0]!.props["aria-describedby"]).toBe("ctx-item-tip");
    expect(t.items()[1]!.props["aria-describedby"]).toBeUndefined();
    expect(t.items()[2]!.props["aria-describedby"]).toBeUndefined();

    // Mouse leave hides tooltip and clears aria-describedby
    t.body()!.props.onMouseLeave();
    expect(t.tip()).toBeUndefined();
    expect(t.items()[0]!.props["aria-describedby"]).toBeUndefined();

    // Hovering then immediately leaving before microtask runs: placeTip exits cleanly
    t.items()[0]!.props.onMouseMove();
    t.body()!.props.onMouseLeave();
    await Promise.resolve();
    expect(t.tip()).toBeUndefined();

    // Keyboard selection: j moves to row 1 (no info -> hidden), j moves to row 2 (has info -> shown)
    key("j");
    expect(sel(t.items()[1])).toBe(true);
    expect(t.tip()).toBeUndefined();
    expect(t.items()[1]!.props["aria-describedby"]).toBeUndefined();

    dom.left = 850;
    dom.top = 200;
    key("ArrowDown");
    await Promise.resolve();
    expect(sel(t.items()[2])).toBe(true);
    expect(t.tip()).toBeDefined();
    expect(t.tip()!.props["data-side"]).toBe("left"); // flipped left near right edge
    expect(textOf(t.tip()!)).toContain("Turns right-sizing on or off for every replica.");
    expect(t.items()[2]!.props["aria-describedby"]).toBe("ctx-item-tip");

    // Esc closes the whole menu and its tooltip
    key("Escape");
    expect(t.backdrop()).toBeUndefined();
    expect(t.tip()).toBeUndefined();
    t.dispose();
  });

  it("sets ctx-has-info false when no item has info", () => {
    const t = mount();
    openContextMenu({ x: 10, y: 10, title: "plain", items: threeItems().items });
    expect(t.box()!.props.classList["ctx-has-info"]).toBe(false);
    t.items()[0]!.props.onMouseEnter();
    expect(t.tip()).toBeUndefined();
    t.dispose();
  });
});

describe("installNativeGuard", () => {
  class FakeNode {
    constructor(private field = false) {}
    closest(s: string) {
      return this.field && s.includes("input") ? this : null;
    }
  }
  const fire = (target: unknown) => {
    const e = { target, preventDefault: vi.fn(), stopPropagation: vi.fn() };
    docListeners.get("contextmenu")!.forEach((f) => f(e));
    return e;
  };

  it("keeps the browser's menu on fields and selected text, and the app's everywhere else", () => {
    vi.stubGlobal("Node", FakeNode);
    const off = installNativeGuard();
    // no selection, not a field: the app's menu
    let e = fire(new FakeNode());
    expect(e.preventDefault).toHaveBeenCalled();
    expect(e.stopPropagation).not.toHaveBeenCalled();
    // a field: the browser's, and the row handlers do not see it
    e = fire(new FakeNode(true));
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(e.preventDefault).not.toHaveBeenCalled();
    // selected text under the pointer: the browser's (copy)
    const target = new FakeNode();
    selection = { isCollapsed: false, toString: () => "web-1", containsNode: (n: unknown, deep: boolean) => n === target && deep };
    e = fire(target);
    expect(e.stopPropagation).toHaveBeenCalled();
    // the selection is elsewhere
    e = fire(new FakeNode());
    expect(e.preventDefault).toHaveBeenCalled();
    // a target that is not a node
    e = fire({});
    expect(e.preventDefault).toHaveBeenCalled();
    // a selection of blanks, or a collapsed one, is no text
    selection = { isCollapsed: false, toString: () => "  ", containsNode: () => true };
    expect(fire(target).preventDefault).toHaveBeenCalled();
    selection = { isCollapsed: true, toString: () => "x", containsNode: () => true };
    expect(fire(target).preventDefault).toHaveBeenCalled();
    off();
    expect(docListeners.get("contextmenu")!.size).toBe(0);
  });
});

describe("keysText", () => {
  it("writes the keys of an item as the hints do, the shared ones after the first", () => {
    expect(keysText({ key: "enter", alsoKeys: ["l"] })).toBe("<enter> <l>");
    expect(keysText({ key: "d" })).toBe("<d>");
    expect(keysText({})).toBe("");
  });
});

describe("ContextMenu: an item that cannot run", () => {
  it("tells assistive technology it is disabled, and only that one", () => {
    const t = mount();
    openContextMenu({ x: 10, y: 10, title: "m", items: [{ label: "Edit", run: vi.fn() }, { label: "Delete", disabled: true, run: vi.fn() }] });
    expect(t.items().map((i) => i.props["aria-disabled"])).toEqual([undefined, "true"]);
    t.dispose();
  });
});
