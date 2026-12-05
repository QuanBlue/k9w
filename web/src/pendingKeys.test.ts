import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { dropHold, holdKeys, overlayMounted } from "./pendingKeys";

type Listener = (e: any) => void;
let listeners: Map<string, Set<Listener>>;
let doc: { activeElement: unknown; body: object };
const body = {};

class FakeEvent {
  constructor(
    public type: string,
    init: object = {},
  ) {
    Object.assign(this, init);
  }
}

beforeEach(() => {
  vi.useFakeTimers();
  listeners = new Map();
  doc = { activeElement: body, body };
  vi.stubGlobal("document", doc);
  vi.stubGlobal("window", {
    addEventListener: (t: string, f: Listener) => (listeners.get(t) ?? listeners.set(t, new Set()).get(t)!).add(f),
    removeEventListener: (t: string, f: Listener) => listeners.get(t)?.delete(f),
  });
  vi.stubGlobal("KeyboardEvent", FakeEvent);
});
afterEach(() => {
  dropHold();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function press(key: string, mods: object = {}) {
  const e = { key, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, isComposing: false, preventDefault: vi.fn(), stopImmediatePropagation: vi.fn(), ...mods };
  listeners.get("keydown")?.forEach((f) => f(e));
  return e;
}

/** A text input in a form with a submit button. */
function field(value = "", opts: { disabled?: () => boolean } = {}) {
  const submit = vi.fn();
  const button = {
    get disabled() {
      return opts.disabled?.() ?? false;
    },
  };
  const el = {
    tagName: "INPUT",
    value,
    disabled: false,
    readOnly: false,
    selectionStart: value.length,
    selectionEnd: value.length,
    getAttribute: () => null,
    setSelectionRange(a: number, b: number) {
      this.selectionStart = a;
      this.selectionEnd = b;
    },
    dispatchEvent: vi.fn(() => true),
    form: { querySelector: () => button, requestSubmit: submit },
  };
  return { el, submit };
}

function mountWith(el: unknown) {
  doc.activeElement = el;
  overlayMounted();
  vi.advanceTimersByTime(0);
}

describe("keys held for a loading dialog", () => {
  it("keeps keys from the app and types them into the focused field, Enter submitting", () => {
    holdKeys(() => {});
    for (const k of ["3", "4", "Backspace", "Enter", "x"]) {
      const e = press(k);
      expect(e.preventDefault).toHaveBeenCalled();
      expect(e.stopImmediatePropagation).toHaveBeenCalled();
    }
    const f = field();
    mountWith(f.el);
    expect(f.el.value).toBe("3");
    expect(f.submit).toHaveBeenCalledTimes(1);
    expect(listeners.get("keydown")?.size).toBe(0);
  });

  it("does not submit while the dialog's button is disabled", () => {
    holdKeys(() => {});
    press("9");
    press("Enter");
    const f = field("", { disabled: () => true });
    mountWith(f.el);
    expect(f.el.value).toBe("9");
    expect(f.submit).not.toHaveBeenCalled();
  });

  it("types nothing over a value that is already there, unless it is selected", () => {
    holdKeys(() => {});
    press("2");
    press("Enter");
    const filled = field("nginx:1");
    mountWith(filled.el);
    expect(filled.el.value).toBe("nginx:1");
    expect(filled.submit).not.toHaveBeenCalled();

    holdKeys(() => {});
    press("2");
    const selected = field("80");
    selected.el.selectionStart = 0;
    mountWith(selected.el);
    expect(selected.el.value).toBe("2");
  });

  it("waits for the focus to arrive, and drops the keys when it takes no text", () => {
    holdKeys(() => {});
    press("5");
    overlayMounted();
    vi.advanceTimersByTime(300);
    expect(listeners.get("keydown")?.size).toBe(1);
    const f = field();
    doc.activeElement = f.el;
    vi.advanceTimersByTime(40);
    expect(f.el.value).toBe("5");

    holdKeys(() => {});
    press("Enter");
    const button = { tagName: "BUTTON", click: vi.fn() };
    doc.activeElement = body;
    holdKeys(() => {});
    press("Enter");
    mountWith(button);
    vi.advanceTimersByTime(500);
    expect(button.click).not.toHaveBeenCalled();
    expect(listeners.get("keydown")?.size).toBe(0);
  });

  it("gives the keys back when nothing ever takes the focus", () => {
    holdKeys(() => {});
    overlayMounted();
    vi.advanceTimersByTime(2000);
    expect(listeners.get("keydown")?.size).toBe(0);
  });

  it("Esc cancels the opening and forgets what was typed", () => {
    const cancel = vi.fn();
    holdKeys(cancel);
    press("3");
    press("Escape");
    expect(cancel).toHaveBeenCalledTimes(1);
    const f = field();
    mountWith(f.el);
    expect(f.el.value).toBe("");
  });

  it("is released by a failed chunk and by a click", () => {
    holdKeys(() => {});
    dropHold();
    expect(listeners.get("keydown")?.size).toBe(0);
    holdKeys(() => {});
    listeners.get("pointerdown")!.forEach((f) => f({}));
    expect(listeners.get("keydown")?.size).toBe(0);
  });

  it("blocks the app's chords but leaves the browser its own", () => {
    holdKeys(() => {});
    expect(press("d", { ctrlKey: true }).preventDefault).toHaveBeenCalled();
    expect(press("w", { metaKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(press("F5").preventDefault).not.toHaveBeenCalled();
    expect(press("Tab").preventDefault).toHaveBeenCalled();
    expect(press("ArrowDown").stopImmediatePropagation).toHaveBeenCalled();
  });

  it("handles composing, release idempotency, disabled/readonly/textarea/number fields, and Enter variants", () => {
    const release = holdKeys(() => {});
    // composing key is ignored
    const comp = press("a", { isComposing: true });
    expect(comp.stopImmediatePropagation).not.toHaveBeenCalled();
    release();
    // calling release again is a no-op
    release();

    // disabled / readOnly input is not treated as a textField
    holdKeys(() => {});
    press("x");
    const dis = field();
    (dis.el as { disabled?: boolean }).disabled = true;
    mountWith(dis.el);
    vi.advanceTimersByTime(300);
    expect(dis.el.value).toBe("");

    // TEXTAREA receives keys and Enter does not submit a form
    holdKeys(() => {});
    press("h");
    press("Enter");
    const ta = field();
    (ta.el as { tagName: string }).tagName = "TEXTAREA";
    mountWith(ta.el);
    expect(ta.el.value).toBe("h");

    // number input has null selectionStart/End
    holdKeys(() => {});
    press("4");
    press("2");
    const num = field();
    num.el.selectionStart = null as unknown as number;
    num.el.selectionEnd = null as unknown as number;
    mountWith(num.el);
    expect(num.el.value).toBe("42");

    // Enter prevented by keydown listener does not submit form
    holdKeys(() => {});
    press("Enter");
    const reqSubmit = vi.fn();
    const prevented = field();
    prevented.el.dispatchEvent = vi.fn(() => false);
    (prevented.el as { form: unknown }).form = { querySelector: () => null, requestSubmit: reqSubmit };
    mountWith(prevented.el);
    expect(reqSubmit).not.toHaveBeenCalled();

    // Enter with form and disabled submit button does not submit; without button submits with undefined
    holdKeys(() => {});
    press("Enter");
    const disabledBtn = field();
    disabledBtn.el.dispatchEvent = vi.fn(() => true);
    (disabledBtn.el as { form: unknown }).form = { querySelector: () => ({ disabled: true }), requestSubmit: reqSubmit };
    mountWith(disabledBtn.el);
    expect(reqSubmit).not.toHaveBeenCalled();

    holdKeys(() => {});
    press("Enter");
    const noBtn = field();
    noBtn.el.dispatchEvent = vi.fn(() => true);
    (noBtn.el as { form: unknown }).form = { querySelector: () => null, requestSubmit: reqSubmit };
    mountWith(noBtn.el);
    expect(reqSubmit).toHaveBeenCalledWith(undefined);

    // Focus moves away from textField mid-replay
    holdKeys(() => {});
    press("a");
    press("b");
    const blurOnInput = field();
    blurOnInput.el.dispatchEvent = vi.fn(() => {
      doc.activeElement = body;
      return true;
    });
    mountWith(blurOnInput.el);
    expect(blurOnInput.el.value).toBe("a");
  });
});
