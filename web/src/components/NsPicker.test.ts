import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Node as BaseNode } from "../test/renderer";

interface ExtraNode extends BaseNode {
  blur: ReturnType<typeof vi.fn>;
  scrollIntoView: ReturnType<typeof vi.fn>;
}

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as ExtraNode;
      n.blur = vi.fn();
      n.scrollIntoView = vi.fn();
      return n;
    },
  };
});

import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { NsPicker } from "./NsPicker";

const all = (n: BaseNode, pred: (x: BaseNode) => boolean): BaseNode[] => [
  ...(pred(n) ? [n] : []),
  ...n.kids.flatMap((k) => all(k, pred)),
];
const find = (n: BaseNode, pred: (x: BaseNode) => boolean): BaseNode | undefined => all(n, pred)[0];

const docKeys = new Set<(e: unknown) => void>();
const scrollSpy = vi.fn();

beforeEach(() => {
  docKeys.clear();
  scrollSpy.mockReset();
  vi.stubGlobal("document", {
    getElementById: () => ({ scrollIntoView: scrollSpy }),
    addEventListener: (t: string, f: (e: unknown) => void) => t === "keydown" && docKeys.add(f),
    removeEventListener: (t: string, f: (e: unknown) => void) => t === "keydown" && docKeys.delete(f),
  });
});

afterEach(() => vi.unstubAllGlobals());

function fireKey(key: string, extra: Record<string, unknown> = {}) {
  const e = {
    key,
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    target: null,
    preventDefault: vi.fn(),
    stopPropagation: vi.fn(),
    ...extra,
  };
  docKeys.forEach((fn) => fn(e));
  return e;
}

describe("NsPicker", () => {
  it("navigates with j/k/arrows/g/G/Home/End, filters with /, escapes filter then closes, and picks on Enter/click", async () => {
    const root = createNode("root");
    const onPick = vi.fn();
    const onClose = vi.fn();
    const dispose = render(
      () =>
        createComponent(NsPicker as any, {
          names: ["default", "kube-system", "prod"],
          favs: ["prod"],
          current: "default",
          onPick,
          onClose,
        }) as any,
      root,
    );

    await Promise.resolve();
    const input = findAll(root, "input")[0] as ExtraNode;
    const list = find(root, (n) => n.props.role === "listbox")!;
    expect(list.props["aria-activedescendant"]).toBe("nspick-opt-default");

    // Modified key or unhandled key is ignored
    expect(fireKey("j", { ctrlKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(fireKey("x").preventDefault).not.toHaveBeenCalled();

    // Movement
    fireKey("j");
    fireKey("ArrowDown");
    fireKey("k");
    fireKey("ArrowUp");
    fireKey("Home");
    expect(list.props["aria-activedescendant"]).toBe("nspick-opt-_all");
    fireKey("End");
    fireKey("g");
    fireKey("G");

    // Enter picks current
    fireKey("Enter");
    expect(onPick).toHaveBeenCalledTimes(1);

    // "/" focuses filter; typing in filter stops propagation
    const focusInput = vi.spyOn(input, "focus");
    fireKey("/");
    expect(focusInput).toHaveBeenCalledTimes(1);
    const typed = fireKey("p", { target: input });
    expect(typed.stopPropagation).toHaveBeenCalledTimes(1);
    expect(typed.preventDefault).not.toHaveBeenCalled();

    // Filter input narrows rows; ArrowDown + Enter while typing picks the arrow-highlighted match (not row 0)
    input.props.onInput({ currentTarget: { value: "e" } }); // matches default, kube-system
    fireKey("ArrowDown", { target: input });
    fireKey("Enter", { target: input });
    expect(onPick).toHaveBeenLastCalledWith("kube-system");

    // Filter input narrows rows; Enter while typing without arrow picks first match
    input.props.onInput({ currentTarget: { value: "prod" } });
    fireKey("Enter", { target: input });
    expect(onPick).toHaveBeenLastCalledWith("prod");

    // No match message when filter matches nothing
    input.props.onInput({ currentTarget: { value: "zzzzzz" } });
    expect(textOf(root)).toContain('no namespace matches "zzzzzz"');
    // Enter and movement with empty list do nothing
    const prevCount = onPick.mock.calls.length;
    fireKey("j");
    fireKey("Enter", { target: input });
    fireKey("Enter");
    expect(onPick).toHaveBeenCalledTimes(prevCount);

    // Escape clears filter first, then second Escape (or q) closes
    fireKey("Escape", { target: input });
    expect(input.blur).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();
    fireKey("q");
    expect(onClose).toHaveBeenCalledTimes(1);

    // Clicking an option picks it
    const opts = all(root, (n) => n.props.role === "option");
    opts[1]!.props.onClick();
    expect(onPick.mock.calls.length).toBeGreaterThan(prevCount);

    // Clicking backdrop closes
    const backdrop = find(root, (n) => n.props["data-menu"] !== undefined)!;
    backdrop.props.onMouseDown({ target: backdrop, currentTarget: backdrop, preventDefault: vi.fn() });
    expect(onClose).toHaveBeenCalledTimes(2);

    dispose();
    expect(docKeys.size).toBe(0);
  });

  it("shows loading note when names is undefined and fallback note when names is null", () => {
    const r1 = createNode("root");
    const d1 = render(
      () => createComponent(NsPicker as any, { names: undefined, favs: [], all: false, current: "", onPick: () => {}, onClose: () => {} }) as any,
      r1,
    );
    expect(textOf(r1)).toContain("reading the namespaces…");
    d1();

    const r2 = createNode("root");
    const d2 = render(
      () => createComponent(NsPicker as any, { names: null, favs: ["dev"], all: false, current: "dev", onPick: () => {}, onClose: () => {} }) as any,
      r2,
    );
    expect(textOf(r2)).toContain("cannot list namespaces");
    d2();
  });
});
