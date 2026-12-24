import { afterEach, describe, expect, it, vi } from "vitest";
import { focusables, trapTab } from "./focusTrap";

function mkEl(opts: { hidden?: boolean; offsetParent?: unknown; fixed?: boolean; tabIndex?: number } = {}) {
  const el: any = {
    focus: vi.fn(),
    hasAttribute: (k: string) => k === "hidden" && !!opts.hidden,
    getAttribute: (k: string) => (k === "tabindex" && opts.tabIndex !== undefined ? String(opts.tabIndex) : null),
    tabIndex: opts.tabIndex ?? 0,
    offsetParent: opts.offsetParent === undefined ? {} : opts.offsetParent,
    _fixed: !!opts.fixed,
  };
  return el;
}

afterEach(() => vi.unstubAllGlobals());

describe("focusTrap", () => {
  it("cycles Tab and Shift+Tab inside root and ignores modified or non-Tab keys", () => {
    const a = mkEl();
    const eye = mkEl({ tabIndex: -1 });
    const b = mkEl();
    const hidden = mkEl({ hidden: true });
    const displayNone = mkEl({ offsetParent: null });
    const fixed = mkEl({ offsetParent: null, fixed: true });
    vi.stubGlobal("getComputedStyle", (el: any) => ({ position: el._fixed ? "fixed" : "static" }));
    const root: any = {
      focus: vi.fn(),
      querySelectorAll: () => [a, eye, hidden, displayNone, b, fixed],
    };

    expect(focusables(root)).toEqual([a, b, fixed]);

    let active: any = a;
    vi.stubGlobal("document", {
      get activeElement() {
        return active;
      },
    });

    // Non-Tab and modified Tab ignored
    expect(trapTab(root, { key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() } as any)).toBe(false);
    expect(trapTab(root, { key: "Tab", ctrlKey: true, preventDefault: vi.fn(), stopPropagation: vi.fn() } as any)).toBe(false);

    // Tab forward: a -> b -> fixed -> a
    const e1 = { key: "Tab", shiftKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() } as any;
    expect(trapTab(root, e1)).toBe(true);
    expect(e1.preventDefault).toHaveBeenCalledTimes(1);
    expect(b.focus).toHaveBeenCalledTimes(1);

    active = fixed;
    const e2 = { key: "Tab", shiftKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() } as any;
    expect(trapTab(root, e2)).toBe(true);
    expect(a.focus).toHaveBeenCalledTimes(1);

    // Shift+Tab wraps backwards: a -> fixed -> b
    active = a;
    const e3 = { key: "Tab", shiftKey: true, preventDefault: vi.fn(), stopPropagation: vi.fn() } as any;
    expect(trapTab(root, e3)).toBe(true);
    expect(fixed.focus).toHaveBeenCalledTimes(1);

    active = fixed;
    const e4 = { key: "Tab", shiftKey: true, preventDefault: vi.fn(), stopPropagation: vi.fn() } as any;
    expect(trapTab(root, e4)).toBe(true);
    expect(b.focus).toHaveBeenCalledTimes(2);
  });

  it("focuses root when no focusable descendants exist", () => {
    const root: any = { focus: vi.fn(), querySelectorAll: () => [] };
    vi.stubGlobal("document", { activeElement: null });
    const e = { key: "Tab", preventDefault: vi.fn(), stopPropagation: vi.fn() } as any;
    expect(trapTab(root, e)).toBe(true);
    expect(root.focus).toHaveBeenCalledTimes(1);
  });
});

describe("focusTrap with nothing focused", () => {
  it("starts at the first control", () => {
    const a = mkEl();
    const b = mkEl();
    vi.stubGlobal("getComputedStyle", () => ({ position: "static" }));
    vi.stubGlobal("document", { activeElement: null });
    expect(trapTab({ querySelectorAll: () => [a, b] } as any, { key: "Tab", preventDefault: vi.fn(), stopPropagation: vi.fn() } as any)).toBe(true);
    expect(a.focus).toHaveBeenCalledTimes(1);
    expect(b.focus).not.toHaveBeenCalled();
  });
});
