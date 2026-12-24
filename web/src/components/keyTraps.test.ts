// Tab stays inside the dialogs and menus, and the small guards of a few leaf components.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { buildSecurityChecklist } from "../profileChecklist";
import { sectionFor } from "../guide/from";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { Modal } from "./Dialogs";
import { Help } from "./Help";
import { PendingView } from "./LoadSpinner";
import { MenuBox } from "./MenuBox";
import { SectionNav } from "./SectionNav";

vi.mock("./focusTrap", () => ({ trapTab: (el: unknown, e: { key: string }) => h.trapTab(el, e) }));
const h = vi.hoisted(() => ({ trapTab: vi.fn((_el: unknown, e: { key: string }) => e.key === "Tab") }));

const docKeys: ((e: unknown) => void)[] = [];
let modals: unknown[] = [];

beforeEach(() => {
  docKeys.length = 0;
  h.trapTab.mockClear();
  vi.stubGlobal("document", {
    activeElement: null,
    addEventListener: (t: string, f: (e: unknown) => void) => t === "keydown" && docKeys.push(f),
    removeEventListener: () => {},
    querySelectorAll: () => modals,
    querySelector: () => null,
  });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

function mount(comp: unknown, props: Record<string, unknown>) {
  const root = createNode("root");
  const dispose = render(() => createComponent(comp as any, props) as any, root);
  return { root, dispose };
}
const byRole = (root: Node, role: string) => findAll(root, "div").find((d) => d.props.role === role)!;
const keydown = (n: Node, key: string) => {
  const e = { key, preventDefault: vi.fn(), stopPropagation: vi.fn(), target: { matches: () => false } };
  (n.props.onKeyDown as (e: unknown) => void)(e);
  return e;
};

describe("Tab inside dialogs", () => {
  it("stays in a modal, also when the focus had fallen out of it", () => {
    vi.stubGlobal("HTMLButtonElement", class {});
    const onCancel = vi.fn();
    const t = mount(Modal, { title: "T", onCancel, children: null });
    const dialog = byRole(t.root, "dialog") as Node & { contains?: unknown };
    keydown(dialog, "Tab");
    expect(h.trapTab).toHaveBeenCalledTimes(1);
    dialog.contains = () => false;
    modals = [dialog];
    for (const f of docKeys) f({ key: "Tab", preventDefault() {} });
    expect(h.trapTab).toHaveBeenCalledTimes(2);
    expect(onCancel).not.toHaveBeenCalled();
    t.dispose();
  });

  it("stays in the help and in a modal menu", () => {
    const help = mount(Help, { title: "Pods", bindings: [], onClose: vi.fn() });
    keydown(byRole(help.root, "dialog"), "Tab");
    expect(h.trapTab).toHaveBeenCalledTimes(1);
    help.dispose();
    const menu = mount(MenuBox, { title: "M", modal: true, onClose: vi.fn(), children: null });
    keydown(byRole(menu.root, "dialog"), "Tab");
    expect(h.trapTab).toHaveBeenCalledTimes(2);
    menu.dispose();
  });
});

describe("leaf guards", () => {
  it("leaves an empty section sidebar alone", () => {
    const onSelect = vi.fn();
    const t = mount(SectionNav, { label: "Sections", items: [], active: "", onSelect, onEnter: vi.fn() });
    const list = findAll(t.root, "ul")[0]!;
    keydown(list, "j");
    expect(onSelect).not.toHaveBeenCalled();
    t.dispose();
  });

  it("counts the seconds of a view that is still loading", async () => {
    vi.useFakeTimers();
    const t = mount(PendingView, { label: "Reading…" });
    expect(textOf(t.root)).toContain("Reading…");
    await vi.advanceTimersByTimeAsync(10_000);
    expect(textOf(t.root)).toMatch(/Waiting for the API server… \(\d+s\)/);
    t.dispose();
  });

  it("opens the guide at the profile section from the profile", () => {
    expect(sectionFor({ title: "Anything", ctxs: ["profile"] })).toBe("profile");
  });

  it("warns when no second factor works at this address", () => {
    const items = buildSecurityChecklist({ factors: { totp: false, credentials: [], recoveryCodes: 8 } } as never);
    expect(items.find((i) => i.id === "factors")!.title).toBe("No usable second factor at this address");
  });
});
