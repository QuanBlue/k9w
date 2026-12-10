// Mounts the dropdowns (Select.tsx) in the DOM-less renderer (src/test/renderer.ts) and drives
// them as the browser would: native key listeners on the control, a mousedown on the window.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createNode, render, textOf, type Node } from "../test/renderer";
import { Combobox, Select } from "./Select";

const find = (n: Node, pred: (n: Node) => boolean): Node | undefined => (pred(n) ? n : n.kids.map((k) => find(k, pred)).find(Boolean));
const all = (n: Node, pred: (n: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => all(k, pred))];
const contains = (a: Node, b: Node): boolean => a === b || a.kids.some((k) => contains(k, b));

/** The window's capture listeners: a press outside. */
const downs = new Set<(e: unknown) => void>();

beforeEach(() => {
  downs.clear();
  vi.stubGlobal("document", { getElementById: () => null, querySelector: () => null });
  vi.stubGlobal("window", {
    innerWidth: 1000,
    innerHeight: 800,
    addEventListener: (t: string, f: (e: unknown) => void) => t === "mousedown" && downs.add(f),
    removeEventListener: (t: string, f: (e: unknown) => void) => t === "mousedown" && downs.delete(f),
  });
});
afterEach(() => vi.unstubAllGlobals());

function press(n: Node, key: string) {
  const e = { key, defaultPrevented: false, preventDefault: vi.fn(() => (e.defaultPrevented = true)), stopPropagation: vi.fn() };
  n.props["on:keydown"](e);
  return e;
}
/** A mousedown on the window (capture), at `target`. */
function mouseDown(target: unknown) {
  const e = { target, stopPropagation: vi.fn(), preventDefault: vi.fn() };
  downs.forEach((f) => f(e));
  return e;
}

function mountSelect(options: unknown[], first = "a", extra: Record<string, unknown> = {}) {
  const root = createNode("root");
  const onChange = vi.fn();
  let set!: (v: string) => void;
  const dispose = render(() => {
    const [v, setV] = createSignal(first);
    set = setV;
    return createComponent(Select as any, {
      "aria-label": "row 1 role",
      get value() {
        return v();
      },
      options,
      onChange: (x: string) => (onChange(x), setV(x)),
      ...extra,
    }) as any;
  }, root);
  const btn = () => find(root, (n) => n.tag === "button")!;
  const list = () => find(root, (n) => n.props.role === "listbox");
  const opts = () => all(root, (n) => n.props.role === "option");
  // Nodes of this renderer have no contains(): give them one for the outside-press check.
  const patch = () => all(root, () => true).forEach((n) => ((n as any).contains = (o: Node) => contains(n, o)));
  return { root, btn, list, opts, onChange, set: (v: string) => set(v), patch, dispose };
}

describe("Select", () => {
  it("is a combobox with its value, and opens a listbox on Enter, Space or the arrows", () => {
    const t = mountSelect(["a", "b", "c"]);
    expect(t.btn().props.role).toBe("combobox");
    expect(t.btn().props["aria-label"]).toBe("row 1 role");
    expect(t.btn().props["aria-haspopup"]).toBe("listbox");
    expect(t.btn().props["aria-expanded"]).toBe(false);
    expect(t.btn().props["data-value"]).toBe("a");
    expect(t.list()).toBeUndefined();
    for (const key of ["Enter", " ", "ArrowDown"]) {
      const e = press(t.btn(), key);
      expect(e.preventDefault).toHaveBeenCalled();
      expect(t.btn().props["aria-expanded"]).toBe(true);
      expect(t.list()?.props["aria-label"]).toBe("Choices"); // not the control's label: getByLabel finds the control alone
      expect(t.btn().props["aria-controls"]).toBe(t.list()!.props.id);
      press(t.btn(), "Escape");
    }
    t.dispose();
  });

  it("moves with j/k and the arrows, marks the active option, and Enter chooses", () => {
    const t = mountSelect(["a", "b", "c"]);
    press(t.btn(), "Enter");
    expect(t.btn().props["aria-activedescendant"]).toBe(t.opts()[0]!.props.id);
    press(t.btn(), "j");
    press(t.btn(), "ArrowDown");
    expect(t.btn().props["aria-activedescendant"]).toBe(t.opts()[2]!.props.id);
    expect(t.opts()[2]!.props["aria-selected"]).toBe(true);
    press(t.btn(), "k");
    press(t.btn(), "End");
    press(t.btn(), "Home");
    press(t.btn(), "j");
    press(t.btn(), "Enter");
    expect(t.onChange).toHaveBeenCalledWith("b");
    expect(t.btn().props["data-value"]).toBe("b");
    expect(t.list()).toBeUndefined();
    t.dispose();
  });

  it("Esc closes the list and goes no further (the dialog stays); closed, Esc is the dialog's", () => {
    const t = mountSelect(["a", "b"]);
    press(t.btn(), "Enter");
    const e = press(t.btn(), "Escape");
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(e.preventDefault).toHaveBeenCalled();
    expect(t.list()).toBeUndefined();
    const again = press(t.btn(), "Escape");
    expect(again.stopPropagation).not.toHaveBeenCalled();
    expect(again.preventDefault).not.toHaveBeenCalled();
    t.dispose();
  });

  it("closed, hands the keys it does not use to the caller's onKeyDown", () => {
    const onKeyDown = vi.fn();
    const t = mountSelect(["a", "b"], "a", { onKeyDown });
    press(t.btn(), "Escape");
    expect(onKeyDown).toHaveBeenCalledTimes(1);
    press(t.btn(), "Enter"); // opens: the list's
    press(t.btn(), "Escape");
    expect(onKeyDown).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("closes on a press outside; one on a dialog's backdrop closes the list only", () => {
    const t = mountSelect(["a", "b"]);
    press(t.btn(), "Enter");
    t.patch();
    mouseDown(t.opts()[1]); // inside the list: the click decides
    expect(t.list()).toBeDefined();
    mouseDown(t.btn());
    expect(t.list()).toBeDefined();
    const out = mouseDown({ classList: { contains: () => false } });
    expect(out.stopPropagation).not.toHaveBeenCalled();
    expect(t.list()).toBeUndefined();
    press(t.btn(), "Enter");
    t.patch();
    const backdrop = mouseDown({ classList: { contains: (c: string) => c === "menu-backdrop" } });
    expect(t.list()).toBeUndefined();
    expect(backdrop.stopPropagation).toHaveBeenCalled(); // the dialog does not see it
    expect(downs.size).toBe(0);
    t.dispose();
  });

  it("skips disabled options, shows their reason, and a click on one does nothing", () => {
    const t = mountSelect(["a", { value: "b", disabled: true, note: "admins only" }, "c"]);
    press(t.btn(), "Enter");
    expect(t.opts()[1]!.props["aria-disabled"]).toBe("true");
    expect(t.opts()[1]!.props.title).toBe("admins only");
    expect(textOf(t.opts()[1]!)).toContain("admins only");
    press(t.btn(), "j");
    expect(t.btn().props["aria-activedescendant"]).toBe(t.opts()[2]!.props.id);
    t.opts()[1]!.props.onClick({ preventDefault() {} });
    expect(t.onChange).not.toHaveBeenCalled();
    t.opts()[2]!.props.onClick({ preventDefault() {} });
    expect(t.onChange).toHaveBeenCalledWith("c");
    t.dispose();
  });

  it("filters with /: letters (j and k too) are the filter's, the arrows and Enter still work", () => {
    const t = mountSelect(["alpha", "beta", "gamma", "kappa", "jay"]);
    press(t.btn(), "Enter");
    const e = press(t.btn(), "/");
    expect(e.stopPropagation).toHaveBeenCalled();
    const input = find(t.root, (n) => n.tag === "input")!;
    expect(input.props["aria-label"]).toBe("Filter the choices");
    expect(press(input, "k").preventDefault).not.toHaveBeenCalled(); // typed, not a move
    input.props.onInput({ currentTarget: { value: "ka" } });
    expect(t.opts().map((o) => o.props["data-value"])).toEqual(["kappa"]);
    input.props.onInput({ currentTarget: { value: "a" } });
    expect(t.opts()).toHaveLength(5);
    input.props.onInput({ currentTarget: { value: "zzz" } });
    expect(t.opts()).toHaveLength(0);
    expect(textOf(t.list()!)).toContain("no match");
    input.props.onInput({ currentTarget: { value: "mm" } });
    press(input, "Enter");
    expect(t.onChange).toHaveBeenCalledWith("gamma");
    t.dispose();
  });

  it("type-ahead: a letter jumps to the next option starting with it", () => {
    const t = mountSelect(["Background", "Foreground", "Orphan"], "Background");
    press(t.btn(), " ");
    press(t.btn(), "o");
    expect(t.btn().props["aria-activedescendant"]).toBe(t.opts()[2]!.props.id);
    t.dispose();
  });

  it("a click from its <label> (detail 0) focuses it without opening; a real click opens", () => {
    const t = mountSelect(["a", "b"]);
    const focus = vi.spyOn(t.btn(), "focus");
    t.btn().props.onClick({ detail: 0 });
    expect(focus).toHaveBeenCalled();
    expect(t.list()).toBeUndefined();
    t.btn().props.onClick({ detail: 1 });
    expect(t.list()).toBeDefined();
    t.btn().props.onClick({ detail: 1 });
    expect(t.list()).toBeUndefined();
    t.dispose();
  });

  it("does not open when disabled", () => {
    const t = mountSelect(["a", "b"], "a", { disabled: true });
    press(t.btn(), "Enter");
    expect(t.list()).toBeUndefined();
    t.dispose();
  });

  it("places the popup, handles mouse hover/mousedown, focusout, and closing when disabled", async () => {
    const resizes = new Set<() => void>();
    const scrolls = new Set<(e: unknown) => void>();
    vi.stubGlobal("window", {
      innerWidth: 1000,
      innerHeight: 800,
      addEventListener: (t: string, f: (e: unknown) => void) => {
        if (t === "mousedown") downs.add(f);
        if (t === "resize") resizes.add(f as () => void);
        if (t === "scroll") scrolls.add(f);
      },
      removeEventListener: (t: string, f: (e: unknown) => void) => {
        if (t === "mousedown") downs.delete(f);
        if (t === "resize") resizes.delete(f as () => void);
        if (t === "scroll") scrolls.delete(f);
      },
    });
    const root = createNode("root");
    let setDisabled!: (d: boolean) => void;
    const dispose = render(() => {
      const [dis, setD] = createSignal(false);
      setDisabled = setD;
      return createComponent(Select as any, {
        "aria-label": "test",
        value: "a",
        options: ["a", "b", "c"],
        get disabled() {
          return dis();
        },
        onChange: () => {},
      }) as any;
    }, root);
    const btn = find(root, (n) => n.tag === "button") as any;
    btn.getBoundingClientRect = () => ({ left: 10, top: 20, right: 110, bottom: 40, width: 100, height: 20 });
    press(btn, "Enter");
    const pop = find(root, (n) => n.props["data-popup"] !== undefined) as any;
    pop.isConnected = true;
    pop.style = {};
    pop.getBoundingClientRect = () => ({ left: 0, top: 0, width: 100, height: 80 });
    all(root, () => true).forEach((n) => ((n as any).contains = (o: Node) => contains(n, o)));

    await Promise.resolve();
    expect(pop.style.minWidth).toBe("100px");
    resizes.forEach((f) => f());
    scrolls.forEach((f) => f({ target: {} }));

    // Option hover and mousedown
    const opts = all(root, (n) => n.props.role === "option");
    const mdPrev = vi.fn();
    opts[1]!.props.onMouseDown({ preventDefault: mdPrev });
    expect(mdPrev).toHaveBeenCalledTimes(1);
    opts[1]!.props.onMouseMove();
    expect(btn.props["aria-activedescendant"]).toBe(opts[1]!.props.id);

    // FocusOut inside popup keeps open; outside closes
    btn.props.onFocusOut({ relatedTarget: opts[1] });
    expect(find(root, (n) => n.props.role === "listbox")).toBeDefined();
    btn.props.onFocusOut({ relatedTarget: {} });
    expect(find(root, (n) => n.props.role === "listbox")).toBeUndefined();

    // Opening then disabling closes popup
    press(btn, "Enter");
    expect(find(root, (n) => n.props.role === "listbox")).toBeDefined();
    setDisabled(true);
    expect(find(root, (n) => n.props.role === "listbox")).toBeUndefined();
    dispose();
  });
});

function mountCombo(options: string[]) {
  const root = createNode("root");
  const onPick = vi.fn();
  const onInput = vi.fn();
  const dispose = render(() => {
    const [v, setV] = createSignal("");
    return createComponent(Combobox as any, {
      "aria-label": "row 1 add namespace",
      get value() {
        return v();
      },
      options,
      onInput: (x: string) => (onInput(x), setV(x)),
      onPick,
    }) as any;
  }, root);
  const input = () => find(root, (n) => n.tag === "input")!;
  const opts = () => all(root, (n) => n.props.role === "option");
  const type = (v: string) => input().props.onInput({ currentTarget: { value: v } });
  return { root, input, opts, onPick, onInput, type, dispose };
}

describe("Combobox", () => {
  it("is a text field with role combobox; typing opens the matching suggestions", () => {
    const t = mountCombo(["default", "kube-system", "k9w-e2e"]);
    expect(t.input().props.role).toBe("combobox");
    expect(t.input().props["aria-autocomplete"]).toBe("list");
    expect(t.input().props["aria-expanded"]).toBe(false);
    t.type("k");
    expect(t.onInput).toHaveBeenCalledWith("k");
    expect(t.input().props["aria-expanded"]).toBe(true);
    expect(t.opts().map((o) => o.props["data-value"])).toEqual(["kube-system", "k9w-e2e"]);
    t.type("zzz");
    expect(t.input().props["aria-expanded"]).toBe(false); // nothing to show
    t.dispose();
  });

  it("an emptied field shows no list over the form; ↓ shows them all", () => {
    const t = mountCombo(["default", "kube-system"]);
    t.type("d");
    expect(t.input().props["aria-expanded"]).toBe(true);
    t.type("");
    expect(t.input().props["aria-expanded"]).toBe(false);
    press(t.input(), "ArrowDown");
    expect(t.opts()).toHaveLength(2);
    t.dispose();
  });

  it("Enter with nothing highlighted goes on (to the field's own Enter); ↓ then Enter picks", () => {
    const t = mountCombo(["default", "kube-system"]);
    t.type("e");
    const plain = press(t.input(), "Enter");
    expect(plain.preventDefault).not.toHaveBeenCalled();
    expect(t.onPick).not.toHaveBeenCalled();
    expect(t.input().props["aria-expanded"]).toBe(false); // done: the list closes
    press(t.input(), "ArrowDown");
    press(t.input(), "ArrowDown");
    expect(t.input().props["aria-activedescendant"]).toBe(t.opts()[1]!.props.id);
    const e = press(t.input(), "Enter");
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(t.onPick).toHaveBeenCalledWith("kube-system");
    expect(t.input().props["aria-expanded"]).toBe(false);
    t.dispose();
  });

  it("Esc closes the suggestions without reaching the dialog; j/k are text", () => {
    const t = mountCombo(["default"]);
    t.type("d");
    expect(press(t.input(), "j").preventDefault).not.toHaveBeenCalled();
    const e = press(t.input(), "Escape");
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(t.input().props["aria-expanded"]).toBe(false);
    expect(press(t.input(), "Escape").stopPropagation).not.toHaveBeenCalled();
    t.dispose();
  });

  it("closes on a press outside", () => {
    const t = mountCombo(["default"]);
    t.type("d");
    all(t.root, () => true).forEach((n) => ((n as any).contains = (o: Node) => contains(n, o)));
    mouseDown({ classList: { contains: () => false } });
    expect(t.input().props["aria-expanded"]).toBe(false);
    t.dispose();
  });

  it("toggles on click, handles blur, option hover/pick, and overflow notice", () => {
    const onBlur = vi.fn();
    const onPick = vi.fn();
    const root = createNode("root");
    const many = Array.from({ length: 205 }, (_, i) => `ns-${i}`);
    const dispose = render(
      () =>
        createComponent(Combobox as any, {
          "aria-label": "ns",
          value: "",
          options: many,
          onInput: () => {},
          onPick,
          onBlur,
        }) as any,
      root,
    );
    const input = find(root, (n) => n.tag === "input")!;
    input.props.onClick();
    expect(input.props["aria-expanded"]).toBe(true);
    expect(textOf(root)).toContain("5 more: keep typing");
    const opts = all(root, (n) => n.props.role === "option");
    opts[1]!.props.onMouseMove();
    opts[1]!.props.onClick({ preventDefault() {} });
    expect(onPick).toHaveBeenCalledWith("ns-1");

    input.props.onClick();
    expect(input.props["aria-expanded"]).toBe(true);
    input.props.onClick();
    expect(input.props["aria-expanded"]).toBe(false);

    input.props.onBlur({});
    expect(onBlur).toHaveBeenCalledTimes(1);
    dispose();
  });
});

describe("Select and Combobox: the last keys", () => {
  it("Enter on a hovered disabled option and on the current one changes nothing; a letter with no match stays; type-ahead forgets after a pause", () => {
    vi.useFakeTimers();
    const t = mountSelect(["a", { value: "b", label: "b", disabled: "no" }, "c"], "a");
    press(t.btn(), "Enter");
    t.opts()[1]!.props.onMouseMove();
    press(t.btn(), "Enter");
    expect(t.onChange).not.toHaveBeenCalled();
    expect(t.list()).toBeDefined();
    t.opts()[0]!.props.onMouseMove();
    press(t.btn(), "Enter");
    expect(t.onChange).not.toHaveBeenCalled();
    expect(t.list()).toBeUndefined();

    press(t.btn(), " ");
    const before = t.btn().props["aria-activedescendant"];
    press(t.btn(), "z");
    expect(t.btn().props["aria-activedescendant"]).toBe(before);
    vi.advanceTimersByTime(700);
    press(t.btn(), "c");
    expect(t.btn().props["aria-activedescendant"]).toBe(t.opts()[2]!.props.id);
    t.dispose();
    vi.useRealTimers();
  });

  it("a long list shows an empty filter at once; Tab in the filter closes without taking the focus back", () => {
    const t = mountSelect(Array.from({ length: 13 }, (_, i) => `o${i}`), "o0");
    press(t.btn(), "Enter");
    const filter = find(t.root, (n) => n.tag === "input")!;
    expect(filter.props.value).toBe("");
    press(filter, "Tab");
    expect(t.list()).toBeUndefined();
    t.dispose();
  });

  it("combobox: ↑ opens on the last suggestion; Enter on an option that went away picks nothing; a blur without onBlur closes", () => {
    const root = createNode("root");
    const onPick = vi.fn();
    let setOpts!: (o: string[]) => void;
    const dispose = render(() => {
      const [o, so] = createSignal(["alpha", "beta", "gamma"]);
      setOpts = so;
      return createComponent(Combobox as any, { value: "", get options() { return o(); }, onInput() {}, onPick }) as any;
    }, root);
    const input = () => find(root, (n) => n.tag === "input")!;
    const opts = () => all(root, (n) => n.props.role === "option");
    press(input(), "ArrowUp");
    expect(input().props["aria-activedescendant"]).toBe(opts()[2]!.props.id);
    setOpts(["alpha"]);
    press(input(), "Enter");
    expect(onPick).not.toHaveBeenCalled();
    input().props.onBlur({});
    expect(input().props["aria-expanded"]).toBe(false);
    dispose();
  });

  it("combobox with caret toggles popup on mousedown and ignores clicks when disabled", () => {
    const root = createNode("root");
    let setDis!: (d: boolean) => void;
    const dispose = render(() => {
      const [dis, sd] = createSignal(false);
      setDis = sd;
      return createComponent(Combobox as any, {
        value: "",
        options: ["alpha", "beta"],
        caret: true,
        get disabled() {
          return dis();
        },
        onInput() {},
        onPick() {},
      }) as any;
    }, root);
    const input = find(root, (n) => n.tag === "input")! as any;
    input.focus = vi.fn();
    const caret = find(root, (n) => String(n.props.class ?? "").includes("k-cmb-caret"))!;
    expect(textOf(caret)).toBe("▾");

    // Clicking caret opens popup and focuses input
    const pd1 = vi.fn();
    caret.props.onMouseDown({ preventDefault: pd1 });
    expect(pd1).toHaveBeenCalledTimes(1);
    expect(input.focus).toHaveBeenCalledTimes(1);
    expect(textOf(caret)).toBe("▴");
    expect(find(root, (n) => n.props.role === "listbox")).toBeDefined();

    // Clicking caret again closes popup
    caret.props.onMouseDown({ preventDefault: vi.fn() });
    expect(textOf(caret)).toBe("▾");
    expect(find(root, (n) => n.props.role === "listbox")).toBeUndefined();

    // Disabled caret ignores mousedown
    setDis(true);
    const pd2 = vi.fn();
    caret.props.onMouseDown({ preventDefault: pd2 });
    expect(pd2).toHaveBeenCalledTimes(1);
    expect(find(root, (n) => n.props.role === "listbox")).toBeUndefined();
    dispose();
  });

  it("combobox: marks current option, forwards onKeyDown, and stays open when blur lands inside popup", () => {
    const root = createNode("root");
    const onKeyDown = vi.fn();
    const onBlur = vi.fn();
    const dispose = render(
      () =>
        createComponent(Combobox as any, {
          value: "beta",
          options: ["alpha", "beta", "gamma"],
          caret: true,
          onInput() {},
          onPick() {},
          onKeyDown,
          onBlur,
        }) as any,
      root,
    );
    const input = find(root, (n) => n.tag === "input")!;
    press(input, "ArrowDown");
    expect(onKeyDown).not.toHaveBeenCalled();

    const marks = all(root, (n) => String(n.props.class ?? "").includes("k-opt-mark"));
    expect(marks.map(textOf)).toEqual([" ", "*", " "]);

    const pop = find(root, (n) => n.props.class === "k-pop")! as any;
    pop.contains = (n: unknown) => n === "inside-pop";
    input.props.onBlur({ relatedTarget: "inside-pop" });
    expect(input.props["aria-expanded"]).toBe(true);
    expect(onBlur).not.toHaveBeenCalled();

    press(input, "Tab");
    expect(onKeyDown).toHaveBeenCalledTimes(1);

    input.props.onBlur({ relatedTarget: "outside" });
    expect(input.props["aria-expanded"]).toBe(false);
    expect(onBlur).toHaveBeenCalledTimes(1);
    dispose();
  });
});
