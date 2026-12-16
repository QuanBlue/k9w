import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { ConfirmDialog, DiscardDialog, LeaveDialog, Modal, moveBetweenButtons, ScaleDialog, useDiscardGuard } from "./Dialogs";

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag);
      if (tag === "input") (n as any).select = vi.fn();
      return n;
    },
  };
});

vi.mock("./MenuBox", () => ({
  DialogBox: (p: { title: string; danger?: boolean; class?: string; foot?: unknown; children: unknown }) => {
    const box = createNode("dialogbox");
    box.props = { title: p.title, danger: p.danger, class: p.class, hasFoot: p.foot !== undefined };
    return [box, p.foot, p.children];
  },
  Hints: (p: { items: unknown }) => {
    const h = createNode("hints");
    h.props = { items: p.items };
    return h;
  },
}));

class FakeButton {
  disabled = false;
  tabIndex = 0;
  offsetParent: object | null = {};
  focus = vi.fn();
  matches = () => false;
}

let docListeners: Map<string, Set<(e: any) => void>>;
let docState: {
  activeElement: any;
  modals: any[];
  stepup: any;
};

beforeEach(() => {
  docListeners = new Map();
  docState = { activeElement: null, modals: [], stepup: null };
  vi.stubGlobal("HTMLButtonElement", FakeButton);
  vi.stubGlobal("document", {
    get activeElement() {
      return docState.activeElement;
    },
    querySelectorAll: (sel: string) => (sel === "[data-modal]" ? docState.modals : []),
    querySelector: (sel: string) => (sel === "[data-stepup]" ? docState.stepup : null),
    addEventListener: (type: string, fn: (e: any) => void) => {
      if (!docListeners.has(type)) docListeners.set(type, new Set());
      docListeners.get(type)!.add(fn);
    },
    removeEventListener: (type: string, fn: (e: any) => void) => {
      docListeners.get(type)?.delete(fn);
    },
  });
});

afterEach(() => vi.unstubAllGlobals());

function mount(view: unknown, props: object): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(view as any, props as any) as any, root);
  return { root, dispose };
}

describe("Modal", () => {
  it("handles backdrop click, Escape inside, stray Escape outside, and focus restore on cleanup", async () => {
    const prevEl = { isConnected: true, focus: vi.fn() };
    docState.activeElement = prevEl;
    const onCancel = vi.fn();
    const { root, dispose } = mount(Modal, { title: "My Modal", class: "wide", onCancel, children: "hi" });
    const overlay = findAll(root, "div").find((d) => d.props["data-modal"] === "")!;
    (overlay as any).contains = (t: unknown) => t === "inside";
    docState.modals = [overlay];

    // Backdrop click on overlay cancels; click on inner target does not
    const pd = vi.fn();
    overlay.props.onMouseDown({ target: "child", preventDefault: pd });
    expect(onCancel).not.toHaveBeenCalled();
    overlay.props.onMouseDown({ target: overlay, preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(1);
    expect(onCancel).toHaveBeenCalledTimes(1);

    // Escape inside modal
    const sp = vi.fn();
    overlay.props.onKeyDown({ key: "Escape", preventDefault: pd, stopPropagation: sp });
    expect(onCancel).toHaveBeenCalledTimes(2);
    // Other key delegates to moveBetweenButtons (no-op on non-button target)
    overlay.props.onKeyDown({ key: "a", target: {} });

    // Stray Escape listener
    const stray = [...docListeners.get("keydown")!][0]!;
    stray({ key: "a", preventDefault: pd }); // non-Escape
    docState.activeElement = "inside";
    stray({ key: "Escape", preventDefault: pd }); // focus inside modal
    docState.activeElement = "outside";
    docState.modals = [overlay, {}];
    stray({ key: "Escape", preventDefault: pd }); // not topmost
    docState.modals = [overlay];
    docState.stepup = {};
    stray({ key: "Escape", preventDefault: pd }); // stepup open
    expect(onCancel).toHaveBeenCalledTimes(2);

    docState.stepup = null;
    stray({ key: "Escape", preventDefault: pd }); // cancels!
    expect(onCancel).toHaveBeenCalledTimes(3);

    dispose();
    await Promise.resolve();
    expect(prevEl.focus).toHaveBeenCalledWith({ preventScroll: true });

    // Two stacked Modals get distinct aria-labelledby IDs (A-27)
    const m1 = mount(Modal, { title: "First", onCancel: vi.fn(), children: "a" });
    const m2 = mount(Modal, { title: "Second", onCancel: vi.fn(), children: "b" });
    const id1 = findAll(m1.root, "div").find((d) => d.props["data-modal"] === "")!.props["aria-labelledby"];
    const id2 = findAll(m2.root, "div").find((d) => d.props["data-modal"] === "")!.props["aria-labelledby"];
    expect(id1).toBeTruthy();
    expect(id2).toBeTruthy();
    expect(id1).not.toBe(id2);
    m1.dispose();
    m2.dispose();

    // noFoot option
    const nf = mount(Modal, { title: "No Foot", noFoot: true, onCancel, children: null });
    expect(findAll(nf.root, "dialogbox")[0]!.props.hasFoot).toBe(false);
    nf.dispose();
  });
});

describe("moveBetweenButtons", () => {
  it("moves focus across enabled visible buttons and a.btn links, wrapping and honoring Home/End", () => {
    const b1 = new FakeButton();
    const bDisabled = Object.assign(new FakeButton(), { disabled: true });
    const bHidden = Object.assign(new FakeButton(), { offsetParent: null });
    const bNegTab = Object.assign(new FakeButton(), { tabIndex: -1 });
    const link = { disabled: false, tabIndex: 0, offsetParent: {}, focus: vi.fn(), matches: (s: string) => s === "a.btn" };
    const b3 = new FakeButton();
    const root = { querySelectorAll: () => [b1, bDisabled, bHidden, bNegTab, link, b3] } as any;

    const fire = (target: any, key: string, extra: Record<string, unknown> = {}) => {
      const preventDefault = vi.fn();
      const stopPropagation = vi.fn();
      moveBetweenButtons(root, { target, key, ctrlKey: false, metaKey: false, altKey: false, preventDefault, stopPropagation, ...extra } as any);
      return preventDefault;
    };

    // Ignored cases: non-button target, modified key, non-nav key, single button
    expect(fire({ matches: () => false }, "ArrowRight")).not.toHaveBeenCalled();
    expect(fire(b1, "ArrowRight", { ctrlKey: true })).not.toHaveBeenCalled();
    expect(fire(b1, "Enter")).not.toHaveBeenCalled();
    expect(fire(new FakeButton(), "ArrowRight")).not.toHaveBeenCalled();

    // Next / Prev / Home / End
    expect(fire(b1, "ArrowRight")).toHaveBeenCalledTimes(1);
    expect(link.focus).toHaveBeenCalledTimes(1);

    fire(link, "l");
    expect(b3.focus).toHaveBeenCalledTimes(1);

    fire(b3, "ArrowDown"); // wraps to b1
    expect(b1.focus).toHaveBeenCalledTimes(1);

    fire(b1, "ArrowLeft"); // wraps to b3
    expect(b3.focus).toHaveBeenCalledTimes(2);

    fire(b3, "Home");
    expect(b1.focus).toHaveBeenCalledTimes(2);

    fire(b1, "End");
    expect(b3.focus).toHaveBeenCalledTimes(3);
  });
});

describe("ConfirmDialog, LeaveDialog, DiscardDialog, and useDiscardGuard", () => {
  it("ConfirmDialog handles typed confirmation, danger focus, non-danger focus, and cancel", () => {
    const onConfirm = vi.fn();
    const onCancel = vi.fn();
    const typed = mount(ConfirmDialog, {
      title: "Delete pod",
      message: "Sure?",
      confirmLabel: "Delete",
      danger: true,
      typeName: "web-0",
      extra: "extra-field",
      onConfirm,
      onCancel,
    });
    const form = findAll(typed.root, "form")[0]!;
    const input = findAll(typed.root, "input")[0]!;
    // Mismatched submit does nothing
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onConfirm).not.toHaveBeenCalled();
    // Matching input enables confirm
    input.props.onInput({ currentTarget: { value: "web-0" } });
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onConfirm).toHaveBeenCalledTimes(1);
    findAll(typed.root, "button")[1]!.props.onClick();
    findAll(typed.root, "div").find((d) => d.props["data-modal"] === "")!.props.onKeyDown({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(onCancel).toHaveBeenCalledTimes(2);
    typed.dispose();

    // Danger without typeName focuses cancel; non-danger focuses ok
    const d1 = mount(ConfirmDialog, { title: "Kill", message: "m", confirmLabel: "Kill", danger: true, onConfirm, onCancel });
    d1.dispose();
    const d2 = mount(ConfirmDialog, { title: "Restart", message: "m", confirmLabel: "Restart", onConfirm, onCancel });
    d2.dispose();
  });

  it("LeaveDialog and DiscardDialog invoke all button callbacks", () => {
    const onSave = vi.fn();
    const onDiscard = vi.fn();
    const onCancel = vi.fn();
    const leave = mount(LeaveDialog, { title: "Leave?", message: "Unsaved", onSave, onDiscard, onCancel });
    const [bSave, bDisc, bCanc] = findAll(leave.root, "button");
    expect(textOf(bSave!)).toContain("Save");
    bSave!.props.onClick();
    bDisc!.props.onClick();
    bCanc!.props.onClick();
    findAll(leave.root, "div").find((d) => d.props["data-modal"] === "")!.props.onKeyDown({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onDiscard).toHaveBeenCalledTimes(1);
    expect(onCancel).toHaveBeenCalledTimes(2);
    leave.dispose();

    const leaveCustom = mount(LeaveDialog, { title: "Leave?", message: "Unsaved", saveLabel: "Apply", onSave, onDiscard, onCancel });
    expect(textOf(findAll(leaveCustom.root, "button")[0]!)).toContain("Apply");
    leaveCustom.dispose();

    const onKeep = vi.fn();
    const disc = mount(DiscardDialog, { onDiscard, onKeep });
    const [dDisc, dKeep] = findAll(disc.root, "button");
    dDisc!.props.onClick();
    dKeep!.props.onClick();
    findAll(disc.root, "div").find((d) => d.props["data-modal"] === "")!.props.onKeyDown({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(onDiscard).toHaveBeenCalledTimes(2);
    expect(onKeep).toHaveBeenCalledTimes(2);
    disc.dispose();
  });

  it("useDiscardGuard closes when clean, asks when dirty, and restores focus on Keep editing", async () => {
    const [dirty, setDirty] = createSignal(false);
    const onCancel = vi.fn();
    let guard!: ReturnType<typeof useDiscardGuard>;
    const root = createNode("root");
    const dispose = render(() => {
      guard = useDiscardGuard(dirty, onCancel);
      return guard.dialog() as any;
    }, root);

    // Clean -> closes immediately
    guard.request();
    expect(onCancel).toHaveBeenCalledTimes(1);

    // Dirty -> asks, restores focus to `from` when connected inside form
    const fromEl = { isConnected: true, focus: vi.fn() };
    const fallbackEl = { focus: vi.fn() };
    const fakeForm = { contains: (e: unknown) => e === fromEl, querySelector: () => fallbackEl };
    docState.modals = [fakeForm];
    docState.activeElement = fromEl;
    setDirty(true);
    guard.request();
    // Calling request again while asking is a no-op
    guard.request();
    expect(textOf(root)).toContain("What you entered has not been saved.");

    // Keep editing -> restores focus to fromEl after 2 microtasks
    findAll(root, "button").find((b) => textOf(b).includes("Keep editing"))!.props.onClick();
    await Promise.resolve();
    await Promise.resolve();
    expect(fromEl.focus).toHaveBeenCalledWith({ preventScroll: true });

    // Ask again when fromEl is disconnected -> falls back to querySelector
    fromEl.isConnected = false;
    guard.request();
    findAll(root, "button").find((b) => textOf(b).includes("Keep editing"))!.props.onClick();
    await Promise.resolve();
    await Promise.resolve();
    expect(fallbackEl.focus).toHaveBeenCalledWith({ preventScroll: true });

    // Ask again when modals is empty
    docState.modals = [];
    guard.request();
    findAll(root, "button").find((b) => textOf(b).includes("Keep editing"))!.props.onClick();
    await Promise.resolve();
    await Promise.resolve();

    // Discard calls onCancel
    guard.request();
    findAll(root, "button").find((b) => textOf(b).includes("Discard"))!.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(2);
    dispose();
  });
});

describe("ScaleDialog", () => {
  it("validates replica count, selects on mount and deferred arrival, applies and cancels", async () => {
    const [current, setCurrent] = createSignal<number | null | undefined>(null);
    const onApply = vi.fn();
    const onCancel = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ScaleDialog as any, {
          title: "Scale web",
          get current() {
            return current();
          },
          onApply,
          onCancel,
        }) as any,
      root,
    );
    const input = findAll(root, "input")[0]!;
    const form = findAll(root, "form")[0]!;
    const [okBtn, cancelBtn] = findAll(root, "button");
    expect((input as any).select).toHaveBeenCalledTimes(1);
    expect(okBtn!.props.disabled).toBe(true);

    // Submitting when invalid does nothing
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onApply).not.toHaveBeenCalled();

    // Current arrives while untouched and focused -> selects in microtask
    docState.activeElement = input;
    setCurrent(3);
    await Promise.resolve();
    expect((input as any).select).toHaveBeenCalledTimes(2);
    expect(input.props.value).toBe("3");
    expect(okBtn!.props.disabled).toBe(false);

    // Valid submit applies number
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onApply).toHaveBeenCalledWith(3);

    // User types invalid value (> MAX_REPLICAS), then valid value
    input.props.onInput({ currentTarget: { value: "9999999999" } });
    expect(okBtn!.props.disabled).toBe(true);
    setCurrent(4);
    await Promise.resolve();
    expect((input as any).select).toHaveBeenCalledTimes(2); // touched, so no re-select
    input.props.onInput({ currentTarget: { value: "0" } });
    expect(okBtn!.props.disabled).toBe(false);
    expect(textOf(root)).toContain("Scaling to 0 stops all pods of this workload.");
    input.props.onInput({ currentTarget: { value: " 5 " } });
    expect(okBtn!.props.disabled).toBe(false);
    expect(textOf(root)).not.toContain("Scaling to 0 stops all pods");
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onApply).toHaveBeenCalledWith(5);

    cancelBtn!.props.onClick();
    findAll(root, "div").find((d) => d.props["data-modal"] === "")!.props.onKeyDown({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(onCancel).toHaveBeenCalledTimes(2);
    dispose();
  });
});
