import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { CodeInput, codeDigits, codeEnd, editCode, type CodeEdit } from "./CodeInput";

describe("codeDigits", () => {
  it("keeps digits only and caps at 6", () => {
    expect(codeDigits("12 3-45a6789")).toBe("123456");
    expect(codeDigits("123 456")).toBe("123456");
    expect(codeDigits("aerad")).toBe("");
    expect(codeDigits("")).toBe("");
    expect(codeDigits("42")).toBe("42");
  });
});

const run = (s: CodeEdit, ...keys: string[]) => keys.reduce(editCode, s);

describe("editCode", () => {
  it("appends at the end and stops at 6 digits", () => {
    expect(run(codeEnd(""), "1", "2", "3")).toEqual({ v: "123", i: 3 });
    expect(run(codeEnd("12345"), "6")).toEqual({ v: "123456", i: 5 });
    expect(run(codeEnd("123456"), "7")).toEqual({ v: "123457", i: 5 });
  });
  it("replaces a digit under the caret and moves right", () => {
    expect(run(codeEnd("12345"), "ArrowLeft", "ArrowLeft", "9")).toEqual({ v: "12395", i: 4 });
    expect(run(codeEnd("12345"), "ArrowLeft", "ArrowLeft", "9", "8")).toEqual({ v: "12398", i: 5 });
    expect(run({ v: "123", i: 0 }, "9")).toEqual({ v: "923", i: 1 });
  });
  it("moves with arrows, Home and End within the filled boxes plus the next empty one", () => {
    expect(run(codeEnd("123"), "ArrowRight")).toEqual({ v: "123", i: 3 });
    expect(run(codeEnd("123"), "ArrowLeft", "ArrowLeft", "ArrowLeft", "ArrowLeft")).toEqual({ v: "123", i: 0 });
    expect(run(codeEnd("123456"), "ArrowRight")).toEqual({ v: "123456", i: 5 });
    expect(run(codeEnd("123456"), "Home")).toEqual({ v: "123456", i: 0 });
    expect(run({ v: "1234", i: 1 }, "End")).toEqual({ v: "1234", i: 4 });
  });
  it("Backspace removes the digit before the caret and shifts left", () => {
    expect(run(codeEnd("123"), "Backspace")).toEqual({ v: "12", i: 2 });
    expect(run({ v: "12345", i: 2 }, "Backspace")).toEqual({ v: "1345", i: 1 });
    expect(run({ v: "12345", i: 0 }, "Backspace")).toEqual({ v: "12345", i: 0 });
    expect(run(codeEnd(""), "Backspace")).toEqual({ v: "", i: 0 });
  });
  it("Backspace on the filled last box removes that digit", () => {
    expect(run(codeEnd("123456"), "Backspace")).toEqual({ v: "12345", i: 5 });
  });
  it("Delete removes the digit under the caret", () => {
    expect(run({ v: "12345", i: 1 }, "Delete")).toEqual({ v: "1345", i: 1 });
    expect(run(codeEnd("123"), "Delete")).toEqual({ v: "123", i: 3 });
    expect(run({ v: "12", i: 1 }, "Delete")).toEqual({ v: "1", i: 1 });
  });
  it("ignores other keys", () => {
    const s = codeEnd("12");
    expect(editCode(s, "a")).toBe(s);
    expect(editCode({ v: "123456", i: 6 }, "7")).toEqual({ v: "123456", i: 6 });
  });
});

function mountCode(initial = "", extra: Record<string, unknown> = {}) {
  const root = createNode("root");
  const onValue = vi.fn();
  const onShort = vi.fn();
  let setVal!: (v: string) => void;
  let setBusy!: (b: boolean) => void;
  let setDisabled!: (d: boolean) => void;
  let setInvalid!: (i: boolean) => void;
  const dispose = render(() => {
    const [val, _setVal] = createSignal(initial);
    const [busy, _setBusy] = createSignal(false);
    const [disabled, _setDisabled] = createSignal(false);
    const [invalid, _setInvalid] = createSignal(false);
    setVal = _setVal;
    setBusy = _setBusy;
    setDisabled = _setDisabled;
    setInvalid = _setInvalid;
    return createComponent(CodeInput as any, {
      id: "otp",
      get value() {
        return val();
      },
      get busy() {
        return busy();
      },
      get disabled() {
        return disabled();
      },
      get invalid() {
        return invalid();
      },
      onValue: (v: string) => {
        onValue(v);
        _setVal(v);
      },
      onShort,
      ...extra,
    }) as any;
  }, root);
  const input = () => findAll(root, "input")[0]!;
  const boxes = () => findAll(root, "span").filter((n) => n.props.class === "code-box");
  const hint = () => findAll(root, "div").find((n) => n.props.class === "code-hint")!;
  const key = (k: string, opts: Record<string, unknown> = {}) => {
    const e = {
      key: k,
      ctrlKey: false,
      metaKey: false,
      altKey: false,
      isComposing: false,
      currentTarget: input(),
      preventDefault: vi.fn(),
      ...opts,
    };
    input().props.onKeyDown(e);
    return e;
  };
  return { root, input, boxes, hint, key, onValue, onShort, setVal, setBusy, setDisabled, setInvalid, dispose };
}

describe("CodeInput component", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("renders six boxes, tracks focus/caret, and handles digit and navigation keys", () => {
    const refFn = vi.fn();
    const t = mountCode("", { name: "totp", ref: refFn });
    expect(t.boxes()).toHaveLength(6);
    expect(t.input().props.name).toBe("totp");
    expect(refFn.mock.calls[0]?.[0]).toBe(t.input());

    t.input().props.onFocus();
    expect(t.boxes()[0]!.props.classList.cur).toBe(true);
    expect(findAll(t.boxes()[0]!, "i")).toHaveLength(1);

    const k1 = t.key("1");
    expect(k1.preventDefault).toHaveBeenCalled();
    expect(t.onValue).toHaveBeenCalledWith("1");
    expect(textOf(t.boxes()[0]!)).toBe("1");

    t.key("2");
    t.key("ArrowLeft");
    expect(t.boxes()[1]!.props.classList.cur).toBe(true);
    t.key("9");
    expect(t.onValue).toHaveBeenLastCalledWith("19");

    // Non-digit key flashes "digits only" for 2s
    const ka = t.key("x");
    expect(ka.preventDefault).toHaveBeenCalled();
    expect(textOf(t.hint())).toBe("digits only");
    vi.advanceTimersByTime(2000);
    expect(textOf(t.hint())).toBe("");

    // Space/dash does not flash hint; modifier keys bypass interception
    const ks = t.key(" ");
    expect(ks.preventDefault).not.toHaveBeenCalled();
    expect(textOf(t.hint())).toBe("");
    const kc = t.key("v", { ctrlKey: true });
    expect(kc.preventDefault).not.toHaveBeenCalled();

    // Enter when short triggers onShort; Enter when 6 digits does not
    const ke = t.key("Enter");
    expect(ke.preventDefault).toHaveBeenCalled();
    expect(t.onShort).toHaveBeenCalledTimes(1);

    t.setVal("123456");
    const keFull = t.key("Enter");
    expect(keFull.preventDefault).not.toHaveBeenCalled();
    expect(t.onShort).toHaveBeenCalledTimes(1);

    t.input().props.onBlur();
    expect(t.boxes().every((b) => !b.props.classList.cur)).toBe(true);
    t.dispose();
  });

  it("handles input, paste, click positioning, invalid/disabled/busy states, and external updates", () => {
    const t = mountCode("12");
    t.setInvalid(true);
    expect(t.input().props["aria-invalid"]).toBe("true");

    // onInput strips non-digits and flashes hint
    (t.input() as any).value = "12a3";
    t.input().props.onInput({ currentTarget: t.input() });
    expect(t.onValue).toHaveBeenCalledWith("123");
    expect(textOf(t.hint())).toBe("digits only");

    // onInput with same digits does not emit again
    t.onValue.mockClear();
    (t.input() as any).value = "123";
    t.input().props.onInput({ currentTarget: t.input() });
    expect(t.onValue).not.toHaveBeenCalled();

    // onPaste filters spaces/dashes and handles missing clipboardData
    const pasteEv = {
      preventDefault: vi.fn(),
      currentTarget: t.input(),
      clipboardData: { getData: () => "123 456" },
    };
    t.input().props.onPaste(pasteEv);
    expect(pasteEv.preventDefault).toHaveBeenCalled();
    expect(t.onValue).toHaveBeenCalledWith("123456");

    t.input().props.onPaste({ preventDefault: vi.fn(), currentTarget: t.input(), clipboardData: undefined });
    expect(t.onValue).toHaveBeenLastCalledWith("");

    // External value update moves caret to end
    t.setVal("45");
    t.input().props.onFocus();
    expect(t.boxes()[2]!.props.classList.cur).toBe(true);

    // Click positions caret within filled+1 boxes; zero-width rect is ignored
    (t.input() as any).getBoundingClientRect = () => ({ left: 10, width: 0 });
    t.input().props.onClick({ currentTarget: t.input(), clientX: 15 });
    expect(t.boxes()[2]!.props.classList.cur).toBe(true);

    (t.input() as any).getBoundingClientRect = () => ({ left: 0, width: 120 });
    t.input().props.onClick({ currentTarget: t.input(), clientX: 5 });
    expect(t.boxes()[0]!.props.classList.cur).toBe(true);

    // Busy ignores input, keys, and clicks
    t.setBusy(true);
    t.onValue.mockClear();
    (t.input() as any).value = "999";
    t.input().props.onInput({ currentTarget: t.input() });
    expect((t.input() as any).value).toBe("45");
    expect(t.onValue).not.toHaveBeenCalled();
    expect(t.key("1").preventDefault).not.toHaveBeenCalled();
    expect(t.key("z").preventDefault).toHaveBeenCalled(); // prevents typing, no hint when busy
    t.input().props.onClick({ currentTarget: t.input(), clientX: 50 });
    expect(t.boxes()[0]!.props.classList.cur).toBe(true);

    // Disabled ignores clicks
    t.setBusy(false);
    t.setDisabled(true);
    t.input().props.onClick({ currentTarget: t.input(), clientX: 50 });
    expect(t.boxes()[0]!.props.classList.cur).toBe(false);

    t.dispose();
  });
});
