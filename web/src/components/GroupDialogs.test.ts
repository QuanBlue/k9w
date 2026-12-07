import { describe, expect, it, vi } from "vitest";
import type { AdminUser } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { GroupDialog, MembersDialog } from "./GroupDialogs";

const guardState = vi.hoisted(() => ({ dirtyFn: null as (() => boolean) | null }));
vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; danger?: boolean; onCancel: () => void; foot?: unknown; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, danger: p.danger, onCancel: p.onCancel };
    return [m, p.foot, p.children];
  },
  useDiscardGuard: (dirty: () => boolean, cancel: () => void) => {
    guardState.dirtyFn = dirty;
    return { request: cancel, dialog: () => null };
  },
}));

vi.mock("./MenuBox", () => ({
  Hints: (p: { items: unknown }) => {
    const h = createNode("hints");
    h.props = { items: p.items };
    return h;
  },
}));

function mount(view: unknown, props: object): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(view as any, props as any) as any, root);
  return { root, dispose };
}

describe("GroupDialog", () => {
  it("validates name and namespaces, switches role/scope, shows preview, submits with busy/error/success, and cancels", async () => {
    let resolveSave!: (v: string | null) => void;
    const onSave = vi.fn(
      () =>
        new Promise<string | null>((r) => {
          resolveSave = r;
        }),
    );
    const onCancel = vi.fn();
    const { root, dispose } = mount(GroupDialog, { existing: ["team-a:dev"], onSave, onCancel });

    const form = findAll(root, "form")[0]!;
    const nameInput = findAll(root, "input").find((i) => i.props.id === "grp-name")!;
    const roleRadios = findAll(root, "input").filter((i) => i.props.name === "grp-role");
    const scopeRadios = findAll(root, "input").filter((i) => i.props.name === "grp-scope");

    // Existing name error & invalid submit ignored
    expect(guardState.dirtyFn!()).toBe(false);
    nameInput.props.onInput({ currentTarget: { value: "TEAM-A:DEV" } });
    expect(guardState.dirtyFn!()).toBe(true);
    expect(textOf(root)).toContain("this group exists");
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();

    // Valid name + cluster-admin role (danger warning)
    nameInput.props.onInput({ currentTarget: { value: "team-b:ops" } });
    const adminRadio = roleRadios[roleRadios.length - 1]!;
    adminRadio.props.onChange();
    expect(textOf(root)).toContain("full control of the cluster");
    expect(textOf(root)).toContain("Creates");

    // Switch to namespaces scope, enter bad then good namespaces, then back to cluster
    scopeRadios[1]!.props.onChange();
    await Promise.resolve();
    const nsInput = findAll(root, "input").find((i) => i.props.id === "grp-ns")!;
    nsInput.props.onInput({ currentTarget: { value: "BAD_NS!" } });
    expect(textOf(root)).toContain("bad_ns!");
    nsInput.props.onInput({ currentTarget: { value: "dev, staging" } });
    expect(textOf(root)).toContain("dev");
    expect(textOf(root)).toContain("staging");

    // Submit with namespaces: busy guard + error
    const p1 = form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("Creating…");
    await form.props.onSubmit({ preventDefault: vi.fn() }); // busy guard
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave).toHaveBeenCalledWith("team-b:ops", "cluster-admin", ["dev", "staging"]);
    resolveSave("namespace not found");
    await p1;
    expect(textOf(root)).toContain("namespace not found");

    // Switch back to cluster scope and save returning null
    scopeRadios[0]!.props.onChange();
    const p2 = form.props.onSubmit({ preventDefault: vi.fn() });
    resolveSave(null);
    await p2;
    expect(onSave).toHaveBeenLastCalledWith("team-b:ops", "cluster-admin", []);

    // Cancel
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();
  });
});

describe("MembersDialog", () => {
  const makeUsers = (n: number): AdminUser[] =>
    Array.from({ length: n }, (_, i) => ({ username: `user-${i}`, groups: ["k9w:viewer"] }) as AdminUser);

  it("filters when >= 8 candidates, toggles selection, saves, calls onInfo/onNewUser via button and keys, and cancels", () => {
    const onSave = vi.fn();
    const onCancel = vi.fn();
    const onInfo = vi.fn();
    const onNewUser = vi.fn();
    const { root, dispose } = mount(MembersDialog, {
      group: "team-a:dev",
      candidates: makeUsers(9),
      added: ["user-0"],
      onInfo,
      onNewUser,
      onSave,
      onCancel,
    });

    // 8 remaining candidates -> filter input shown
    const filter = findAll(root, "input").find((i) => i.props.id === "mem-filter")!;
    expect(filter).toBeDefined();
    filter.props.onInput({ currentTarget: { value: "user-1" } });

    const form = findAll(root, "form")[0]!;
    // Submit with none selected does nothing
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();

    // Toggle checkbox on, off, on
    const check = findAll(root, "input").filter((i) => i.props.type === "checkbox" && !i.props.disabled)[0]!;
    expect(guardState.dirtyFn!()).toBe(false);
    check.props.onChange({ currentTarget: { checked: true } });
    expect(guardState.dirtyFn!()).toBe(true);
    check.props.onChange({ currentTarget: { checked: false } });
    check.props.onChange({ currentTarget: { checked: true } });

    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenCalledWith(["user-1"]);

    // Info button & "i" key
    findAll(root, "button").find((b) => textOf(b).includes("What team-a:dev can do"))!.props.onClick();
    expect(onInfo).toHaveBeenCalledTimes(1);
    form.props.onKeyDown({ key: "i", target: { matches: () => false }, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(onInfo).toHaveBeenCalledTimes(2);
    // Ignored key
    form.props.onKeyDown({ key: "x", target: { matches: () => false }, preventDefault: vi.fn(), stopPropagation: vi.fn() });

    // New user button & Cancel/Close button
    findAll(root, "button").find((b) => textOf(b).includes("New user"))!.props.onClick();
    expect(onNewUser).toHaveBeenCalledTimes(1);
    findAll(root, "button").find((b) => textOf(b).includes("Close"))!.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();
  });
});
