import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { CiteButton, CiteChips, CitedText } from "./CiteChip";

describe("CiteChip components", () => {
  const docListeners = new Map<string, Set<() => void>>();
  const winListeners = new Map<string, Set<() => void>>();
  let selection: any = null;
  let removeAllRanges = vi.fn();

  beforeEach(() => {
    docListeners.clear();
    winListeners.clear();
    selection = null;
    removeAllRanges = vi.fn();
    vi.stubGlobal("document", {
      addEventListener: (t: string, fn: () => void) => {
        if (!docListeners.has(t)) docListeners.set(t, new Set());
        docListeners.get(t)!.add(fn);
      },
      removeEventListener: (t: string, fn: () => void) => docListeners.get(t)?.delete(fn),
    });
    vi.stubGlobal("window", {
      innerWidth: 500,
      innerHeight: 400,
      addEventListener: (t: string, fn: () => void) => {
        if (!winListeners.has(t)) winListeners.set(t, new Set());
        winListeners.get(t)!.add(fn);
      },
      removeEventListener: (t: string, fn: () => void) => winListeners.get(t)?.delete(fn),
    });
    vi.stubGlobal("getSelection", () => selection);
  });

  afterEach(() => vi.unstubAllGlobals());

  it("CiteButton shows on selectionchange, clamps position, prevents mousedown default, and cites on click", () => {
    const anchor = {};
    const container = { contains: (n: unknown) => n === anchor } as unknown as HTMLElement;
    const onCite = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(CiteButton as any, { root: () => container, onCite }) as any, root);

    expect(findAll(root, "button")).toHaveLength(0);

    selection = {
      rangeCount: 1,
      isCollapsed: false,
      anchorNode: anchor,
      focusNode: anchor,
      toString: () => "selected error line",
      removeAllRanges,
      getRangeAt: () => ({
        getClientRects: () => [{ right: 480, bottom: 395 }],
        getBoundingClientRect: () => ({ right: 480, bottom: 395 }),
      }),
    };
    docListeners.get("selectionchange")?.forEach((fn) => fn());

    const btn = findAll(root, "button")[0]!;
    expect(btn).toBeDefined();
    expect(btn.props.style).toEqual({ left: "310px", top: "370px" });
    expect(textOf(btn)).toContain("Ask about this");

    const preventDefault = vi.fn();
    btn.props.onMouseDown({ preventDefault });
    expect(preventDefault).toHaveBeenCalled();

    btn.props.onClick();
    expect(onCite).toHaveBeenCalledWith("selected error line");
    expect(removeAllRanges).toHaveBeenCalled();
    expect(findAll(root, "button")).toHaveLength(0);

    dispose();
    expect(docListeners.get("selectionchange")?.size).toBe(0);
    expect(winListeners.get("resize")?.size).toBe(0);
  });

  it("CiteChips renders quote chips and drops on click", () => {
    const [quotes, setQuotes] = createSignal<string[]>(["first quote", "second quote"]);
    const onDrop = vi.fn((i: number) => setQuotes((q) => q.filter((_, idx) => idx !== i)));
    const root = createNode("root");
    const dispose = render(() => createComponent(CiteChips as any, { quotes, onDrop }) as any, root);

    const btns = findAll(root, "button");
    expect(btns).toHaveLength(2);
    expect(textOf(btns[0]!)).toContain("first quote");

    const preventDefault = vi.fn();
    btns[0]!.props.onMouseDown({ preventDefault });
    expect(preventDefault).toHaveBeenCalled();

    btns[0]!.props.onClick();
    expect(onDrop).toHaveBeenCalledWith(0);
    expect(findAll(root, "button")).toHaveLength(1);
    dispose();
  });

  it("CitedText renders dimmed quote above message and highlights mentions", () => {
    const reg = {
      resolve: (k: string) =>
        k === "pod" ? { ok: { group: "", version: "v1", resource: "pods", kind: "Pod", urlName: "pods", gvr: "v1/pods", namespaced: true } } : undefined,
    } as any;
    const root = createNode("root");
    const dispose = render(
      () => createComponent(CitedText as any, { text: "> crash line\n\ncheck @pod/web-1 please", reg }) as any,
      root,
    );
    expect(textOf(root)).toContain("crash line");
    expect(textOf(root)).toContain("check @pod/web-1 please");
    const chips = findAll(root, "span").filter((n) => n.props.class === "ai-mention ai-mention-sent");
    expect(chips).toHaveLength(1);
    expect(textOf(chips[0]!)).toBe("@pod/web-1");
    dispose();
  });
});
