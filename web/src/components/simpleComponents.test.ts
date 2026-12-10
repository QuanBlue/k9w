import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import type { Propagation, SettingInfo } from "../api";
import { createComponent, createElement, createNode, findAll, insert, render, setProp, textOf, type Node } from "../test/renderer";
import { Logo, LOGO } from "./Logo";
import { DialogBox, Hint, Hints, MenuBox } from "./MenuBox";
import { PrimaryDialog } from "./PrimaryDialog";
import { PROPAGATION_TEXT, PropagationField } from "./Propagation";
import { SaveBar } from "./SaveBar";
import { ShortcutsModal } from "./ShortcutsModal";

vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; onCancel: () => void; children: unknown; foot?: unknown }) => {
    const el = createElement("div");
    setProp(el, "data-title", p.title);
    setProp(el, "onCancel", p.onCancel);
    insert(el, () => p.children);
    insert(el, () => p.foot);
    return el;
  },
}));

beforeEach(() => {
  vi.stubGlobal("document", { getElementById: () => null, querySelector: () => null });
  vi.stubGlobal("window", {
    innerWidth: 1000,
    innerHeight: 800,
    addEventListener: () => {},
    removeEventListener: () => {},
  });
});

afterEach(() => vi.unstubAllGlobals());

const find = (n: Node, pred: (x: Node) => boolean): Node | undefined => (pred(n) ? n : n.kids.map((k) => find(k, pred)).find(Boolean));
const all = (n: Node, pred: (x: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => all(k, pred))];

describe("Logo", () => {
  it("renders the figlet wordmark with optional extra class", () => {
    const root = createNode("root");
    const d1 = render(() => createComponent(Logo as any, {}) as any, root);
    const pre = findAll(root, "pre")[0]!;
    expect(pre.props.class).toBe("logo ");
    expect(pre.props["aria-label"]).toBe("k9w");
    expect(textOf(pre)).toBe(LOGO.join("\n"));
    d1();

    const root2 = createNode("root");
    const d2 = render(() => createComponent(Logo as any, { class: "big" }) as any, root2);
    expect(findAll(root2, "pre")[0]!.props.class).toBe("logo big");
    d2();
  });
});

describe("PropagationField", () => {
  it("renders current propagation note, warns for Orphan, and forwards Select changes", () => {
    const root = createNode("root");
    const onChange = vi.fn();
    let setVal!: (p: Propagation) => void;
    const dispose = render(() => {
      const [val, setV] = createSignal<Propagation>("Background");
      setVal = setV;
      return createComponent(PropagationField as any, {
        get value() {
          return val();
        },
        onChange: (p: Propagation) => {
          onChange(p);
          setV(p);
        },
      }) as any;
    }, root);

    expect(textOf(root)).toContain(PROPAGATION_TEXT.Background);
    // Open Select and click "Orphan"
    const btn = find(root, (n) => n.tag === "button")!;
    btn.props.onClick({ detail: 1 });
    const opts = all(root, (n) => n.props.role === "option");
    opts[2]!.props.onClick({ preventDefault() {} });
    expect(onChange).toHaveBeenCalledWith("Orphan");
    expect(textOf(root)).toContain(PROPAGATION_TEXT.Orphan);

    setVal("Foreground");
    expect(textOf(root)).toContain(PROPAGATION_TEXT.Foreground);
    dispose();
  });
});

describe("SaveBar", () => {
  it("renders status, buttons, prevents mousedown focus steal, invokes callbacks, and supports hideButtons", () => {
    const root = createNode("root");
    const onSave = vi.fn();
    const onDiscard = vi.fn();
    const onJump = vi.fn();
    let setHide!: (b: boolean) => void;
    const dispose = render(() => {
      const [hide, setH] = createSignal(false);
      setHide = setH;
      return createComponent(SaveBar as any, {
        status: "2 changes",
        statusClass: "dirty",
        state: "dirty",
        statusTitle: "unsaved",
        changedItems: [{ id: "k1", label: "Setting A", active: true, onJump }],
        meta: "settings.yaml",
        canSave: true,
        canDiscard: true,
        get hideButtons() {
          return hide();
        },
        onSave,
        onDiscard,
        saveClass: "s-cls",
        discardClass: "d-cls",
      }) as any;
    }, root);

    expect(textOf(root)).toContain("2 changes");
    expect(textOf(root)).toContain("settings.yaml");
    const pill = findAll(root, "a").find((a) => a.props.class === "ce-dirty-pill")!;
    const prevPill = vi.fn();
    pill.props.onClick({ preventDefault: prevPill });
    expect(prevPill).toHaveBeenCalledTimes(1);
    expect(onJump).toHaveBeenCalledTimes(1);
    const btns = findAll(root, "button");
    expect(btns).toHaveLength(2);
    const prev1 = vi.fn();
    const prev2 = vi.fn();
    btns[0]!.props.onMouseDown({ preventDefault: prev1 });
    btns[1]!.props.onMouseDown({ preventDefault: prev2 });
    expect(prev1).toHaveBeenCalledTimes(1);
    expect(prev2).toHaveBeenCalledTimes(1);
    btns[0]!.props.onClick();
    btns[1]!.props.onClick();
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onDiscard).toHaveBeenCalledTimes(1);

    setHide(true);
    expect(findAll(root, "button")).toHaveLength(0);
    dispose();

    // Default optional classes omitted
    const root2 = createNode("root");
    const d2 = render(
      () =>
        createComponent(SaveBar as any, {
          status: "no changes",
          canSave: false,
          canDiscard: false,
          onSave: () => {},
          onDiscard: () => {},
        }) as any,
      root2,
    );
    expect(textOf(root2)).toContain("no changes");
    d2();
  });
});

describe("ShortcutsModal", () => {
  it("renders shortcut list, handles ? toggle key, prevents close-button mousedown focus steal, and closes", () => {
    const root = createNode("root");
    const onClose = vi.fn();
    const dispose = render(
      () =>
        createComponent(ShortcutsModal as any, {
          title: "Test shortcuts",
          items: [
            ["?", "Toggle shortcuts"],
            ["Esc", "Close"],
          ],
          onClose,
        }) as any,
      root,
    );

    expect(textOf(root)).toContain("Toggle shortcuts");
    const panel = find(root, (n) => n.props.class === "al-keys-modal")!;
    const pdIgnored = vi.fn();
    panel.props.onKeyDown({ key: "?", ctrlKey: true, metaKey: false, altKey: false, preventDefault: pdIgnored, stopPropagation: vi.fn() });
    panel.props.onKeyDown({ key: "x", ctrlKey: false, metaKey: false, altKey: false, preventDefault: pdIgnored, stopPropagation: vi.fn() });
    expect(pdIgnored).not.toHaveBeenCalled();

    const pd = vi.fn();
    const sp = vi.fn();
    panel.props.onKeyDown({ key: "?", ctrlKey: false, metaKey: false, altKey: false, preventDefault: pd, stopPropagation: sp });
    expect(pd).toHaveBeenCalledTimes(1);
    expect(sp).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);

    const closeBtn = find(root, (n) => n.tag === "button" && n.props["aria-label"] === "Close keyboard shortcuts")!;
    const mdPrev = vi.fn();
    closeBtn.props.onMouseDown({ preventDefault: mdPrev });
    expect(mdPrev).toHaveBeenCalledTimes(1);
    closeBtn.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(2);
    dispose();
  });
});

describe("MenuBox, DialogBox, and Hints", () => {
  it("renders MenuBox with modal/overlay/count/foot and closes only on backdrop mousedown", () => {
    const root = createNode("root");
    const onClose = vi.fn();
    const dispose = render(
      () =>
        createComponent(MenuBox as any, {
          title: "Models",
          count: 3,
          titleId: "m-title",
          modal: true,
          overlay: true,
          class: "wide",
          onClose,
          get foot() {
            return createComponent(Hints as any, { items: [["j/k", "move"], ["esc", "close"]] });
          },
          children: "body text",
        }) as any,
      root,
    );

    const backdrop = find(root, (n) => n.props["data-menu"] !== undefined)!;
    expect(backdrop.props.role).toBe("dialog");
    expect(backdrop.props["aria-modal"]).toBe("true");
    expect(backdrop.props["aria-labelledby"]).toBe("m-title");
    expect(textOf(root)).toContain("Models(3)");
    expect(textOf(root)).toContain("j/k");
    expect(textOf(root)).toContain("move");

    // Click inside does not close
    const prevIn = vi.fn();
    backdrop.props.onMouseDown({ target: {}, currentTarget: backdrop, preventDefault: prevIn });
    expect(onClose).not.toHaveBeenCalled();

    // Click on backdrop itself closes
    const prevOut = vi.fn();
    backdrop.props.onMouseDown({ target: backdrop, currentTarget: backdrop, preventDefault: prevOut });
    expect(prevOut).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("renders non-modal MenuBox and DialogBox with and without foot/danger", () => {
    const root = createNode("root");
    const d1 = render(
      () => createComponent(MenuBox as any, { title: "Plain", onClose: () => {}, children: "x" }) as any,
      root,
    );
    const bd = find(root, (n) => n.props["data-menu"] !== undefined)!;
    expect(bd.props.role).toBeUndefined();
    d1();

    const root2 = createNode("root");
    const d2 = render(
      () =>
        createComponent(DialogBox as any, {
          title: "Confirm",
          titleId: "c-id",
          danger: true,
          class: "extra",
          get foot() {
            return createComponent(Hint as any, { k: "esc", children: "cancel" });
          },
          children: "sure?",
        }) as any,
      root2,
    );
    expect(textOf(root2)).toContain("Confirm");
    expect(textOf(root2)).toContain("esc");
    expect(textOf(root2)).toContain("cancel");
    d2();

    const root3 = createNode("root");
    const d3 = render(
      () => createComponent(DialogBox as any, { title: "Plain", titleId: "p-id", children: "hi" }) as any,
      root3,
    );
    expect(textOf(root3)).toContain("Plain");
    d3();
  });
});

describe("PrimaryDialog", () => {
  const mk = (value: string, source: SettingInfo["source"]): SettingInfo =>
    ({ key: "k", value, source, default: "" }) as SettingInfo;

  it("edits kubeconfig and context, validates required kubeconfig, and saves trimmed values", () => {
    const root = createNode("root");
    const onSave = vi.fn();
    const onCancel = vi.fn();
    const dispose = render(
      () =>
        createComponent(PrimaryDialog as any, {
          kubeconfig: mk("/etc/kube", "env"),
          context: mk("prod", "flag"),
          managed: false,
          onSave,
          onCancel,
        }) as any,
      root,
    );

    expect(textOf(root)).toContain("from the environment");
    expect(textOf(root)).toContain("from a flag");

    const [kcInput, ctxInput] = findAll(root, "input");
    const form = findAll(root, "form")[0]!;

    // Empty kubeconfig triggers validation error
    kcInput!.props.onInput({ currentTarget: { value: "   " } });
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();
    expect(textOf(root)).toContain("the kubeconfig path is required");

    // Valid values submit trimmed
    kcInput!.props.onInput({ currentTarget: { value: " /new/kube " } });
    ctxInput!.props.onInput({ currentTarget: { value: " staging " } });
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenCalledWith({ kubeconfig: "/new/kube", context: "staging" });

    // Cancel button
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("handles restricted mode (super-admin only) and default/file sources", () => {
    const root = createNode("root");
    const onSave = vi.fn();
    const dispose = render(
      () =>
        createComponent(PrimaryDialog as any, {
          kubeconfig: mk("/k", "default"),
          context: mk("", "file" as SettingInfo["source"]),
          managed: false,
          restricted: true,
          onSave,
          onCancel: () => {},
        }) as any,
      root,
    );
    expect(textOf(root)).toContain("from the default");
    expect(textOf(root)).toContain("from this page");
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();
    dispose();
  });

  it("renders managed mode with and without kubeconfig/context", () => {
    const onCancel = vi.fn();
    const r1 = createNode("root");
    const d1 = render(
      () =>
        createComponent(PrimaryDialog as any, {
          kubeconfig: undefined,
          context: undefined,
          managed: true,
          onSave: () => {},
          onCancel,
        }) as any,
      r1,
    );
    expect(textOf(r1)).toContain("in-cluster service account");
    findAll(r1, "button")[0]!.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    d1();

    const r2 = createNode("root");
    const d2 = render(
      () =>
        createComponent(PrimaryDialog as any, {
          kubeconfig: mk("/etc/k", "default"),
          context: mk("ctx1", "default"),
          managed: true,
          onSave: () => {},
          onCancel,
        }) as any,
      r2,
    );
    expect(textOf(r2)).toContain("kubeconfig /etc/k, context ctx1.");
    d2();

    const r4 = createNode("root");
    const d4 = render(
      () =>
        createComponent(PrimaryDialog as any, {
          kubeconfig: undefined,
          context: undefined,
          managed: false,
          restricted: true,
          onSave: () => {},
          onCancel,
        }) as any,
      r4,
    );
    expect(textOf(r4)).toContain("path on the machine k9w runs on ()");
    d4();

    const r3 = createNode("root");
    const d3 = render(
      () =>
        createComponent(PrimaryDialog as any, {
          kubeconfig: mk("/etc/k", "default"),
          context: mk("", "default"),
          managed: true,
          onSave: () => {},
          onCancel,
        }) as any,
      r3,
    );
    expect(textOf(r3)).toContain("kubeconfig /etc/k.");
    d3();

    // Managed + restricted falls back to focusing the close button (cancel is not rendered)
    const r5 = createNode("root");
    const d5 = render(
      () =>
        createComponent(PrimaryDialog as any, {
          kubeconfig: mk("/etc/k", "default"),
          context: mk("", "default"),
          managed: true,
          restricted: true,
          onSave: () => {},
          onCancel,
        }) as any,
      r5,
    );
    expect(textOf(r5)).toContain("kubeconfig /etc/k.");
    d5();
  });
});
