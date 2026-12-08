// Mounts ModelCombo (src/test/renderer.ts) and tests filtering, keyboard navigation,
// mouse selection, caret toggle, and popup placement above/below the input.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import type { ListedModel } from "../adminApi";
import { createComponent, createNode, render, textOf, type Node } from "../../test/renderer";
import { ModelCombo } from "./ModelCombo";

const find = (n: Node, pred: (n: Node) => boolean): Node | undefined => (pred(n) ? n : n.kids.map((k) => find(k, pred)).find(Boolean));
const all = (n: Node, pred: (n: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => all(k, pred))];
const hasClass = (n: Node, cls: string) =>
  String(n.props.class ?? "").split(/\s+/).includes(cls) || Boolean(n.props.classList?.[cls]);

const flush = async () => {
  await Promise.resolve();
  await Promise.resolve();
};

const winListeners = new Map<string, Set<() => void>>();
let winHeight = 800;
let scrollIntoViewSpy = vi.fn();

beforeEach(() => {
  winListeners.clear();
  winHeight = 800;
  scrollIntoViewSpy = vi.fn();
  vi.stubGlobal("document", {
    getElementById: vi.fn(() => ({ scrollIntoView: scrollIntoViewSpy })),
  });
  vi.stubGlobal("window", {
    get innerHeight() {
      return winHeight;
    },
    addEventListener: (t: string, f: () => void) => {
      if (!winListeners.has(t)) winListeners.set(t, new Set());
      winListeners.get(t)!.add(f);
    },
    removeEventListener: (t: string, f: () => void) => {
      winListeners.get(t)?.delete(f);
    },
  });
});

afterEach(() => vi.unstubAllGlobals());

function press(n: Node, key: string) {
  const e = { key, preventDefault: vi.fn(), stopPropagation: vi.fn() };
  n.props["on:keydown"](e);
  return e;
}

function mountCombo(opts: { initial?: string; models?: ListedModel[]; disabled?: boolean; invalid?: boolean; inputId?: string } = {}) {
  const root = createNode("root");
  const onInput = vi.fn();
  const onPick = vi.fn();
  const onOpen = vi.fn();
  let setVal!: (v: string) => void;
  let setModels!: (m: ListedModel[]) => void;

  const dispose = render(() => {
    const [val, setV] = createSignal(opts.initial ?? "");
    const [models, setM] = createSignal<ListedModel[]>(opts.models ?? []);
    setVal = setV;
    setModels = setM;
    return createComponent(ModelCombo as any, {
      get value() {
        return val();
      },
      models,
      onInput: (v: string) => {
        onInput(v);
        setV(v);
      },
      onPick,
      onOpen,
      disabled: opts.disabled,
      invalid: opts.invalid,
      inputId: opts.inputId,
    }) as any;
  }, root);

  const input = () => find(root, (n) => n.tag === "input")! as any;
  const caret = () => find(root, (n) => hasClass(n, "aia-combo-caret"));
  const list = () => find(root, (n) => n.tag === "ul") as any;
  const optsEls = () => all(root, (n) => n.props.role === "option");

  input().getBoundingClientRect = () => ({ left: 10, top: 100, bottom: 130, width: 200 });

  const patchGeometry = (rect: { left: number; top: number; bottom: number; width: number }, ulHeight: number) => {
    input().getBoundingClientRect = () => rect;
    const ul = list();
    if (ul) {
      ul.style = ul.style ?? {};
      ul.offsetHeight = ulHeight;
    }
  };

  return { root, input, caret, list, optsEls, onInput, onPick, onOpen, setVal, setModels, patchGeometry, dispose };
}

describe("ModelCombo", () => {
  it("renders empty placeholder with no caret, and ignores navigation keys when empty", () => {
    const c = mountCombo({ inputId: "m-in", invalid: true });
    expect(c.input().props.id).toBe("m-in");
    expect(c.input().props.placeholder).toBe("model id");
    expect(c.input().props["aria-invalid"]).toBe(true);
    expect(c.caret()).toBeUndefined();

    expect(press(c.input(), "ArrowDown").preventDefault).not.toHaveBeenCalled();
    expect(press(c.input(), "Enter").preventDefault).not.toHaveBeenCalled();
    expect(press(c.input(), "Escape").preventDefault).not.toHaveBeenCalled();
    expect(press(c.input(), "a").preventDefault).not.toHaveBeenCalled();
    c.dispose();
  });

  it("opens on focus/click/input, filters models, navigates with arrows, picks on Enter, and closes on Esc/blur", async () => {
    const models: ListedModel[] = [
      { id: "gpt-4o", label: "GPT 4o" },
      { id: "claude-3", label: "" },
    ];
    const c = mountCombo({ models });
    c.input().focus = vi.fn();
    c.input().getBoundingClientRect = () => ({ left: 10, top: 100, bottom: 130, width: 200 });

    expect(c.input().props.placeholder).toBe("type to filter, or pick");
    expect(c.caret()).toBeDefined();
    expect(textOf(c.caret()!)).toBe("▾");

    // Focus opens list and calls onOpen.
    c.input().props.onFocus();
    expect(c.onOpen).toHaveBeenCalledTimes(1);
    expect(c.list()).toBeDefined();
    c.patchGeometry({ left: 10, top: 100, bottom: 130, width: 200 }, 80);
    await flush();
    expect(c.list().style.top).toBe("132px");
    expect(c.list().style.left).toBe("10px");
    expect(c.list().style.minWidth).toBe("200px");

    // ArrowDown moves highlight to 0 then 1; ArrowUp moves back to 0.
    expect(press(c.input(), "ArrowDown").preventDefault).toHaveBeenCalled();
    expect(c.input().props["aria-activedescendant"]).toBe(c.optsEls()[0]!.props.id);
    expect(scrollIntoViewSpy).toHaveBeenCalled();
    press(c.input(), "ArrowDown");
    expect(c.input().props["aria-activedescendant"]).toBe(c.optsEls()[1]!.props.id);
    press(c.input(), "ArrowUp");
    expect(c.input().props["aria-activedescendant"]).toBe(c.optsEls()[0]!.props.id);

    // Enter picks highlighted option and closes list.
    expect(press(c.input(), "Enter").preventDefault).toHaveBeenCalled();
    expect(c.onPick).toHaveBeenCalledWith(models[0]);
    expect(c.list()).toBeUndefined();

    // ArrowUp when closed opens list without highlighting; then ArrowUp highlights last option.
    press(c.input(), "ArrowUp");
    expect(c.list()).toBeDefined();
    c.patchGeometry({ left: 10, top: 100, bottom: 130, width: 200 }, 80);
    expect(c.input().props["aria-activedescendant"]).toBeUndefined();
    // Enter with nothing highlighted does nothing.
    expect(press(c.input(), "Enter").preventDefault).not.toHaveBeenCalled();
    press(c.input(), "ArrowUp");
    expect(c.input().props["aria-activedescendant"]).toBe(c.optsEls()[1]!.props.id);

    // Escape closes list.
    expect(press(c.input(), "Escape").preventDefault).toHaveBeenCalled();
    expect(c.list()).toBeUndefined();

    // Click opens, onInput filters, onBlur closes.
    c.input().props.onClick();
    expect(c.list()).toBeDefined();
    c.patchGeometry({ left: 10, top: 100, bottom: 130, width: 200 }, 80);
    c.input().props.onInput({ currentTarget: { value: "gpt" } });
    expect(c.onInput).toHaveBeenCalledWith("gpt");
    expect(c.optsEls()).toHaveLength(1);
    c.input().props.onBlur();
    expect(c.list()).toBeUndefined();
    await flush();

    c.dispose();
  });

  it("toggles via caret mousedown, supports option mousemove/mousedown, and shows overflow message", async () => {
    const models: ListedModel[] = Array.from({ length: 105 }, (_, i) => ({
      id: `model-${i}`,
      label: i === 0 ? "First" : undefined,
    }));
    const c = mountCombo({ models });
    c.input().focus = vi.fn();

    // Caret mousedown opens and focuses input.
    const md1 = { preventDefault: vi.fn() };
    c.caret()!.props.onMouseDown(md1);
    expect(md1.preventDefault).toHaveBeenCalled();
    expect(c.input().focus).toHaveBeenCalled();
    expect(c.onOpen).toHaveBeenCalledTimes(1);
    expect(textOf(c.caret()!)).toBe("▴");
    c.patchGeometry({ left: 10, top: 100, bottom: 130, width: 200 }, 80);

    // Overflow notice shows "5 more".
    const more = find(c.root, (n) => hasClass(n, "aia-combo-more"));
    expect(more).toBeDefined();
    expect(textOf(more!)).toContain("5 more");

    // Hover and mousedown on an option picks it.
    const opt0 = c.optsEls()[0]!;
    opt0.props.onMouseMove();
    expect(opt0.props["aria-selected"]).toBe(true);
    const mdOpt = { preventDefault: vi.fn() };
    opt0.props.onMouseDown(mdOpt);
    expect(mdOpt.preventDefault).toHaveBeenCalled();
    expect(c.onPick).toHaveBeenCalledWith(models[0]);
    expect(c.list()).toBeUndefined();

    // Open again via caret, then close via caret.
    c.caret()!.props.onMouseDown({ preventDefault: vi.fn() });
    expect(c.list()).toBeDefined();
    c.patchGeometry({ left: 10, top: 100, bottom: 130, width: 200 }, 80);
    c.caret()!.props.onMouseDown({ preventDefault: vi.fn() });
    expect(c.list()).toBeUndefined();
    await flush();

    c.dispose();
  });

  it("places popup below with maxHeight or above with/without maxHeight on scroll/resize", async () => {
    const c = mountCombo({ models: [{ id: "m1" }] });
    c.input().props.onFocus();
    const ul = c.list();
    ul.style = {};

    // Case 1: h > below and below >= above -> stays below with maxHeight.
    winHeight = 300;
    c.patchGeometry({ left: 0, top: 80, bottom: 110, width: 150 }, 250);
    winListeners.get("resize")?.forEach((f) => f());
    expect(ul.style.top).toBe("112px");
    expect(ul.style.maxHeight).toBe("180px");

    // Case 2: h > below and above > below, h <= above -> opens above, no maxHeight.
    winHeight = 300;
    c.patchGeometry({ left: 0, top: 220, bottom: 250, width: 150 }, 150);
    winListeners.get("scroll")?.forEach((f) => f());
    expect(ul.style.top).toBe("");
    expect(ul.style.bottom).toBe("82px");
    expect(ul.style.maxHeight).toBe("");

    // Case 3: h > below and above > below, h > above -> opens above with maxHeight.
    c.patchGeometry({ left: 0, top: 220, bottom: 250, width: 150 }, 300);
    winListeners.get("scroll")?.forEach((f) => f());
    expect(ul.style.bottom).toBe("82px");
    expect(ul.style.maxHeight).toBe("210px");

    // Closing synchronously before queued place() microtask runs exits cleanly when ul is unmounted.
    c.input().props.onBlur();
    c.input().props.onFocus();
    c.input().props.onBlur();
    await flush();
    c.dispose();
  });
});
