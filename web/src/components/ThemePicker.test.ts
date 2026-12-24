import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Node as BaseNode } from "../test/renderer";
import type { AutoPair } from "../theme";

interface ExtraNode extends BaseNode {
  blur: ReturnType<typeof vi.fn>;
  scrollTop: number;
}

const themeMock = vi.hoisted(() => ({
  pref: "auto",
  pair: { dark: "dark", light: "light" } as AutoPair,
  previewTheme: vi.fn(),
  setTheme: vi.fn(),
}));

vi.mock("../theme", () => ({
  themePref: () => themeMock.pref,
  autoPair: () => themeMock.pair,
  previewTheme: (...args: unknown[]) => themeMock.previewTheme(...args),
  setTheme: (...args: unknown[]) => themeMock.setTheme(...args),
}));

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as ExtraNode;
      n.blur = vi.fn();
      n.scrollTop = 99;
      return n;
    },
  };
});

import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { THEMES } from "../themes";
import { ThemePicker } from "./ThemePicker";

const all = (n: BaseNode, pred: (x: BaseNode) => boolean): BaseNode[] => [
  ...(pred(n) ? [n] : []),
  ...n.kids.flatMap((k) => all(k, pred)),
];
const find = (n: BaseNode, pred: (x: BaseNode) => boolean): BaseNode | undefined => all(n, pred)[0];

const docKeys = new Set<(e: unknown) => void>();
let docContains = true;
const scrollIntoView = vi.fn();

beforeEach(() => {
  docKeys.clear();
  docContains = true;
  scrollIntoView.mockReset();
  themeMock.pref = THEMES[0]!.id;
  themeMock.pair = { dark: THEMES.find((t) => t.scheme === "dark")!.id, light: THEMES.find((t) => t.scheme === "light")!.id };
  themeMock.previewTheme.mockReset();
  themeMock.setTheme.mockReset();
  vi.stubGlobal("document", {
    contains: () => docContains,
    getElementById: () => ({ scrollIntoView }),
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

describe("ThemePicker", () => {
  it("previews themes on navigation, stages Auto pair with 'a', filters with '/', keeps on Enter/click, and cancels on Esc/q", async () => {
    const root = createNode("root");
    const onClose = vi.fn();
    const dispose = render(() => createComponent(ThemePicker as any, { onClose }) as any, root);

    await Promise.resolve();
    const input = findAll(root, "input")[0] as ExtraNode;
    const list = find(root, (n) => n.props.role === "listbox") as ExtraNode;

    // Initial preview called and first row sets scrollTop = 0
    expect(themeMock.previewTheme).toHaveBeenCalled();
    expect(list.scrollTop).toBe(0);

    // Modified and unhandled keys ignored
    expect(fireKey("j", { ctrlKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(fireKey("x").preventDefault).not.toHaveBeenCalled();

    // Move down -> scrollIntoView called on microtask
    fireKey("j");
    await Promise.resolve();
    expect(scrollIntoView).toHaveBeenCalled();

    // 'a' stages current theme for Auto pair, tags it, and shows a confirmation note
    fireKey("a");
    expect(textOf(root)).toContain("Auto ");
    expect(textOf(root)).toContain("[auto-");
    // Clicking the 'auto' button on another row stages it without closing the picker
    const autoBtns = findAll(root, "button").filter((b) => textOf(b) === "auto");
    expect(autoBtns.length).toBeGreaterThan(0);
    const stopProp = vi.fn();
    autoBtns[0]!.props.onClick({ stopPropagation: stopProp });
    expect(stopProp).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();

    fireKey("ArrowDown");
    fireKey("k");
    fireKey("ArrowUp");
    fireKey("g");
    fireKey("G"); // jumps to "auto" (last item)
    expect(list.props["aria-activedescendant"]).toBe("theme-auto");
    fireKey("Home");
    fireKey("End");

    // "/" focuses filter, typing stops propagation, Enter while typing immediately keeps the selected theme
    const focusInput = vi.spyOn(input, "focus");
    fireKey("/");
    expect(focusInput).toHaveBeenCalledTimes(1);
    const typed = fireKey("d", { target: input });
    expect(typed.stopPropagation).toHaveBeenCalledTimes(1);
    expect(typed.preventDefault).not.toHaveBeenCalled();

    // Filter with no match shows message and movement/Enter do not keep
    input.props.onInput({ currentTarget: { value: "zzzzzz-no-theme" } });
    expect(textOf(root)).toContain('no theme matches "zzzzzz-no-theme"');
    fireKey("j");
    fireKey("Enter", { target: input });
    fireKey("Enter");
    expect(themeMock.setTheme).not.toHaveBeenCalled();

    // Filter with match + Enter while typing immediately keeps the selected theme
    input.props.onInput({ currentTarget: { value: THEMES[0]!.name } });
    fireKey("Enter", { target: input });
    expect(themeMock.setTheme).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenLastCalledWith(true);

    // Escape clears filter first; second Escape (or q) cancels and resets preview
    fireKey("Escape", { target: input });
    expect(input.blur).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
    fireKey("q");
    expect(themeMock.previewTheme).toHaveBeenLastCalledWith(null);
    expect(onClose).toHaveBeenCalledWith(false);

    // Enter keeps selected theme
    fireKey("Enter");
    expect(themeMock.setTheme).toHaveBeenCalledTimes(2);
    expect(onClose).toHaveBeenLastCalledWith(true);

    // Click on an option selects and keeps
    const opts = all(root, (n) => n.props.role === "option");
    opts[1]!.props.onClick();
    expect(themeMock.setTheme).toHaveBeenCalledTimes(3);

    // Detached list check on microtask
    docContains = false;
    fireKey("j");
    await Promise.resolve();

    dispose();
    expect(docKeys.size).toBe(0);
  });
});

describe("ThemePicker: keys with nothing left to choose", () => {
  it("stages no Auto theme when the filter matches none", async () => {
    const root = createNode("root");
    const dispose = render(() => createComponent(ThemePicker as any, { onClose: vi.fn() }) as any, root);
    await Promise.resolve();
    const input = findAll(root, "input")[0] as ExtraNode;
    (input.props.onInput as (e: unknown) => void)({ currentTarget: { value: "no-such-theme" }, target: { value: "no-such-theme" } });
    const before = textOf(root);
    fireKey("a");
    expect(textOf(root)).toBe(before);
    expect(before).not.toContain("Auto dark set to");
    dispose();
  });
});

describe("ThemePicker: a row button that outlived the filter", () => {
  it("sets no Auto theme", async () => {
    const root = createNode("root");
    const dispose = render(() => createComponent(ThemePicker as any, { onClose: vi.fn() }) as any, root);
    await Promise.resolve();
    const auto = findAll(root, "button").find((b) => textOf(b) === "auto")!.props.onClick;
    const input = findAll(root, "input")[0]!;
    input.props.onInput({ currentTarget: { value: "no-such-theme" }, target: { value: "no-such-theme" } });
    auto({ stopPropagation: vi.fn() });
    expect(textOf(root)).not.toMatch(/Auto (dark|light) set to/);
    dispose();
  });
});
