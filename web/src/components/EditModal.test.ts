import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import type { BarItem } from "./AdminBar";
import { EditModal } from "./EditModal";

const modal = vi.hoisted(() => ({ props: null as any }));

vi.mock("./Dialogs", () => ({
  Modal: (p: any) => {
    modal.props = p;
    void p.title;
    void p.class;
    return [p.children, p.foot];
  },
}));
vi.mock("./MenuBox", () => ({ Hints: (p: any) => p.items.map((i: string[]) => i.join(" ")).join(" | ") }));

beforeEach(() => {
  vi.useFakeTimers();
  modal.props = null;
});
afterEach(() => vi.useRealTimers());

function mount(props: { items: BarItem[]; note?: string; head?: [string, any][] }) {
  const onClose = vi.fn();
  const root = createNode("root");
  const focus = vi.fn();
  const dispose = render(
    () =>
      createComponent(EditModal as any, {
        title: "Edit user alice",
        head: props.head ?? [
          ["Groups", "team:dev"],
          ["2FA", "enrolled"],
        ],
        items: props.items,
        note: props.note,
        onClose,
      }) as any,
    root,
  );
  const menu = findAll(root, "div").find((n) => n.props.role === "menu")!;
  menu.focus = focus;
  return { root, menu, onClose, dispose };
}

const rowsOf = (root: Node) => findAll(root, "div").filter((n) => n.props.role === "menuitem");
const key = (menu: Node, k: string, mods: Partial<KeyboardEvent> = {}) => {
  const e = { key: k, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...mods };
  menu.props.onKeyDown(e);
  return e;
};

function items(): { list: BarItem[]; clicks: Record<string, ReturnType<typeof vi.fn>> } {
  const clicks: Record<string, ReturnType<typeof vi.fn>> = {};
  const it = (label: string, extra: Partial<BarItem> = {}): BarItem => {
    clicks[label] = vi.fn();
    return { label, onClick: clicks[label]! as unknown as () => void, ...extra };
  };
  return {
    list: [
      it("delete", { key: "^d", danger: true, title: "Delete the account (ctrl-d)" }),
      it("edit groups", { key: "e", disabled: true, title: "Groups are for super-admins" }),
      it("reset password", { key: "p" }),
      it("hidden one", { key: "h", hidden: true }),
      it("no key"),
    ],
    clicks,
  };
}

describe("EditModal", () => {
  it("draws the head, the menu in order with the danger rule, the hints and the note", () => {
    const { list } = items();
    const { root, dispose } = mount({ items: list, note: "alice: read-only" });
    expect(modal.props.title).toBe("Edit user alice");
    expect(modal.props.class).toBe("dialog-edit");
    const dts = findAll(root, "dt").map(textOf);
    expect(dts).toEqual(["Groups:", "2FA:"]);
    expect(findAll(root, "dd").map(textOf)).toEqual(["team:dev", "enrolled"]);
    // Hidden rows are gone, the dangerous ones last under a rule.
    expect(rowsOf(root).map((r) => textOf(r))).toEqual(["<e>Edit groups", "<p>Reset password", "No key", "<ctrl-d>Delete"]);
    const kids = findAll(root, "div").filter((n) => n.props.role === "separator");
    expect(kids).toHaveLength(1);
    expect(rowsOf(root)[3]!.props["data-action"]).toBe("^d");
    expect(rowsOf(root)[2]!.props["data-action"]).toBe("no key");
    expect(rowsOf(root)[2]!.props.title).toBe("no key");
    expect(rowsOf(root)[0]!.props["aria-disabled"]).toBe(true);
    expect(rowsOf(root)[1]!.props["aria-disabled"]).toBeUndefined();
    expect(textOf(root)).toContain("j/k move | enter run | key run | esc close");
    expect(findAll(root, "p").find((p) => p.props.role === "note")).toBeDefined();
    expect(textOf(root)).toContain("alice: read-only");
    modal.props.onCancel();
    dispose();
  });

  it("starts on the first enabled row, moves with keys and the mouse, and shows why a row is off", () => {
    const { list } = items();
    const { root, menu, dispose } = mount({ items: list });
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-1");
    expect(findAll(root, "p").find((p) => p.props.role === "note")).toBeUndefined();
    expect(findAll(root, "p").find((p) => p.props.role === "status")).toBeUndefined();

    key(menu, "j");
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-2");
    key(menu, "ArrowDown");
    key(menu, "ArrowDown"); // wraps
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-0");
    // The disabled row under the cursor says why.
    expect(textOf(findAll(root, "p").find((p) => p.props.role === "status")!)).toBe("Groups are for super-admins");
    key(menu, "k");
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-3");
    key(menu, "ArrowUp");
    key(menu, "Tab");
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-3");
    key(menu, "Tab", { shiftKey: true });
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-2");
    key(menu, "Home");
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-0");
    key(menu, "End");
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-3");
    // A modifier stops the move; an unknown key is left alone.
    const ctrl = key(menu, "j", { ctrlKey: true });
    expect(ctrl.preventDefault).not.toHaveBeenCalled();
    key(menu, "j", { metaKey: true });
    key(menu, "j", { altKey: true });
    const other = key(menu, "q");
    expect(other.preventDefault).not.toHaveBeenCalled();
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-3");

    rowsOf(root)[1]!.props.onMouseEnter();
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-1");
    const md = { preventDefault: vi.fn() };
    rowsOf(root)[1]!.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    dispose();
  });

  it("runs a row by Enter, space, its key or a click: closes first, then runs; disabled rows do nothing", () => {
    const { list, clicks } = items();
    const { root, menu, onClose, dispose } = mount({ items: list });
    const enter = key(menu, "Enter");
    expect(enter.preventDefault).toHaveBeenCalled();
    expect(enter.stopPropagation).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(clicks["reset password"]).not.toHaveBeenCalled();
    vi.runAllTimers();
    expect(clicks["reset password"]).toHaveBeenCalledTimes(1);

    key(menu, " ");
    vi.runAllTimers();
    expect(clicks["reset password"]).toHaveBeenCalledTimes(2);

    // The key of an item runs it directly, ctrl-d included; the disabled one does not run.
    key(menu, "d", { ctrlKey: true });
    vi.runAllTimers();
    expect(clicks["delete"]).toHaveBeenCalledTimes(1);
    const off = key(menu, "e");
    expect(off.preventDefault).toHaveBeenCalled();
    vi.runAllTimers();
    expect(clicks["edit groups"]).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledTimes(3);

    rowsOf(root)[2]!.props.onClick();
    expect(menu.props["aria-activedescendant"]).toBe("edit-act-2");
    vi.runAllTimers();
    expect(clicks["no key"]).toHaveBeenCalledTimes(1);
    rowsOf(root)[0]!.props.onClick();
    vi.runAllTimers();
    expect(clicks["edit groups"]).not.toHaveBeenCalled();
    dispose();
  });

  it("has no cursor and runs nothing with no actions; all-disabled starts on the first row", () => {
    const empty = mount({ items: [] });
    expect(empty.menu.props["aria-activedescendant"]).toBeUndefined();
    expect(rowsOf(empty.root)).toHaveLength(0);
    key(empty.menu, "Enter");
    key(empty.menu, "j");
    vi.runAllTimers();
    expect(empty.onClose).not.toHaveBeenCalled();
    empty.dispose();

    const off = mount({ items: [{ label: "x", disabled: true, onClick: vi.fn() }] });
    expect(off.menu.props["aria-activedescendant"]).toBe("edit-act-0");
    // A disabled row with no title shows no reason line.
    expect(findAll(off.root, "p").find((p) => p.props.role === "status")).toBeUndefined();
    off.dispose();
  });
});
