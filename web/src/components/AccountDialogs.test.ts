import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import {
  EnrollLinkDialog,
  PromotedLinksDialog,
  ScopedUserDialog,
  scopedNamespacesProblem,
  splitNamespaces,
  UserDialog,
  usernameProblem,
} from "./AccountDialogs";

const guardState = vi.hoisted(() => ({ dirtyFn: null as (() => boolean) | null, cancelFn: null as (() => void) | null }));
vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; onCancel: () => void; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, onCancel: p.onCancel };
    return [m, p.children];
  },
  useDiscardGuard: (dirty: () => boolean, cancel: () => void) => {
    guardState.dirtyFn = dirty;
    guardState.cancelFn = cancel;
    return { request: cancel, dialog: () => null };
  },
}));

const selects = vi.hoisted(() => [] as Array<{ id?: string; value: string; options: any[]; onChange: (v: string) => void }>);
vi.mock("./Select", () => ({
  Select: (p: (typeof selects)[number]) => {
    void p.value;
    void p.options;
    selects.push(p);
    return createNode("select");
  },
}));

beforeEach(() => {
  selects.length = 0;
  guardState.dirtyFn = null;
  guardState.cancelFn = null;
});

afterEach(() => vi.unstubAllGlobals());

function mount(view: unknown, props: object): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(view as any, props as any) as any, root);
  return { root, dispose };
}

describe("AccountDialogs pure helpers", () => {
  it("validates usernames", () => {
    expect(usernameProblem("")).toBe("");
    expect(usernameProblem("alice")).toBe("");
    expect(usernameProblem("a".repeat(65))).toContain("64");
    expect(usernameProblem("Alice!")).toContain("only a-z");
    expect(usernameProblem("-alice")).toContain("start and end");
  });

  it("splits and validates scoped namespaces", () => {
    expect(splitNamespaces(" team-a, team-b  team-a ")).toEqual(["team-a", "team-b"]);
    expect(scopedNamespacesProblem([])).toContain("list one or more");
    expect(scopedNamespacesProblem(["kube-system"])).toContain("k9w:super-admin");
    expect(scopedNamespacesProblem(["BAD_NS"])).toContain('namespace "BAD_NS"');
    expect(scopedNamespacesProblem(["team-a", "team-b"])).toBe("");
  });
});

describe("UserDialog", () => {
  it("adds a user with validation, group toggling, info button/key, and cancel", () => {
    const onSave = vi.fn();
    const onCancel = vi.fn();
    const onInfo = vi.fn();
    const { root, dispose } = mount(UserDialog, {
      groups: ["k9w:super-admin", "k9w:viewer", "k9w:editor", "custom-group", "locked-custom"],
      locked: ["k9w:super-admin", "locked-custom"],
      initial: [],
      existing: ["alice"],
      onInfo,
      onSave,
      onCancel,
    });

    const form = findAll(root, "form")[0]!;
    const nameInput = findAll(root, "input").find((i) => i.props.id === "acct-name")!;
    // One built-in role as radios (a role replaces the other), the other groups as checkboxes.
    const radio = (g: string) => findAll(root, "input").find((i) => i.props.type === "radio" && i.props["data-group"] === g)!;
    const box = (g: string) => findAll(root, "input").find((i) => i.props.type === "checkbox" && i.props["data-group"] === g)!;

    // Existing username error
    nameInput.props.onInput({ currentTarget: { value: "ALICE" } });
    expect(textOf(root)).toContain("a user with this name exists");
    expect(guardState.dirtyFn!()).toBe(true);

    // Invalid submit does nothing
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();

    // Valid username + toggle group on and off and on
    nameInput.props.onInput({ currentTarget: { value: "bob" } });
    expect(radio("k9w:super-admin").props.disabled).toBe(true);
    radio("k9w:viewer").props.onChange({ currentTarget: { checked: true } });
    radio("k9w:editor").props.onChange({ currentTarget: { checked: true } }); // replaces the viewer role
    radio("k9w:viewer").props.onChange({ currentTarget: { checked: false } }); // an unchecked radio changes nothing
    box("custom-group").props.onChange({ currentTarget: { checked: true } });
    box("custom-group").props.onChange({ currentTarget: { checked: false } });
    box("custom-group").props.onChange({ currentTarget: { checked: true } });
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenLastCalledWith("bob", ["k9w:editor", "custom-group"]);
    // "none" drops the role and keeps the custom groups.
    radio("").props.onChange({ currentTarget: { checked: true } });
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenLastCalledWith("bob", ["custom-group"]);

    // Info button & "i" key shortcut (including on custom checkbox group)
    findAll(root, "button").find((b) => b.props["aria-label"] === "About k9w:viewer")!.props.onClick();
    expect(onInfo).toHaveBeenCalledWith("k9w:viewer");
    findAll(root, "button").find((b) => b.props["aria-label"] === "About custom-group")!.props.onClick();
    expect(onInfo).toHaveBeenCalledWith("custom-group");
    expect(textOf(root)).toContain("only members of k9w:super-admin can give it");

    const pd = vi.fn();
    const sp = vi.fn();
    form.props.onKeyDown({ key: "x", target: { dataset: { group: "k9w:viewer" } }, preventDefault: pd, stopPropagation: sp });
    form.props.onKeyDown({ key: "i", ctrlKey: true, target: { dataset: { group: "k9w:viewer" } }, preventDefault: pd, stopPropagation: sp });
    form.props.onKeyDown({ key: "i", target: { dataset: {} }, preventDefault: pd, stopPropagation: sp });
    expect(onInfo).toHaveBeenCalledTimes(2);

    form.props.onKeyDown({ key: "i", target: { dataset: { group: "k9w:editor" } }, preventDefault: pd, stopPropagation: sp });
    expect(onInfo).toHaveBeenCalledWith("k9w:editor");
    expect(pd).toHaveBeenCalledTimes(1);
    expect(sp).toHaveBeenCalledTimes(1);

    // Cancel button
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("edits an existing user's groups and requires a change before saving", () => {
    const onSave = vi.fn();
    const { root, dispose } = mount(UserDialog, {
      name: "alice",
      groups: ["k9w:viewer", "k9w:editor"],
      initial: ["k9w:viewer"],
      existing: ["alice"],
      onSave,
      onCancel: vi.fn(),
    });
    expect(textOf(root)).toContain("Saving ends the user's sessions");
    const submitBtn = findAll(root, "button").find((b) => b.props.type === "submit")!;
    expect(submitBtn.props.disabled).toBe(true);

    const editor = findAll(root, "input").find((i) => i.props.type === "radio" && i.props["data-group"] === "k9w:editor")!;
    editor.props.onChange({ currentTarget: { checked: true } });
    expect(submitBtn.props.disabled).toBe(false);
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    // One role only: the editor role replaces the viewer role.
    expect(onSave).toHaveBeenCalledWith("alice", ["k9w:editor"]);
    dispose();
  });
});

describe("EnrollLinkDialog and PromotedLinksDialog", () => {
  it("EnrollLinkDialog copies to clipboard and falls back to selection range on error", async () => {
    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("denied"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const selectNodeContents = vi.fn();
    const removeAllRanges = vi.fn();
    const addRange = vi.fn();
    vi.stubGlobal("document", { createRange: () => ({ selectNodeContents }) });
    vi.stubGlobal("getSelection", () => ({ removeAllRanges, addRange }));

    const onClose = vi.fn();
    const { root, dispose } = mount(EnrollLinkDialog, {
      user: "alice",
      url: "https://k9w/enroll/abc",
      expiresAt: "2026-01-01T12:00:00Z",
      created: true,
      promoted: true,
      onClose,
    });
    expect(textOf(root)).toContain("gained rights");
    const [copyBtn, doneBtn] = findAll(root, "button");

    await copyBtn!.props.onClick();
    await Promise.resolve();
    expect(textOf(root)).toContain("Copied to the clipboard.");

    await copyBtn!.props.onClick();
    await Promise.resolve();
    expect(selectNodeContents).toHaveBeenCalledTimes(1);
    expect(addRange).toHaveBeenCalledTimes(1);
    expect(textOf(root)).toContain("Selected: press Ctrl-c to copy.");

    doneBtn!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("PromotedLinksDialog steps through url, hidden, and failed links then closes", async () => {
    const onClose = vi.fn();
    const { root, dispose } = mount(PromotedLinksDialog, {
      links: [
        { username: "alice", url: "https://k9w/enroll/1", expiresAt: "2026-01-01T12:00:00Z" },
        { username: "bob", hidden: true },
        { username: "carol" },
      ],
      onClose,
    });
    // First: EnrollLinkDialog for alice
    expect(textOf(root)).toContain("https://k9w/enroll/1");
    findAll(root, "button").find((b) => textOf(b).includes("Done"))!.props.onClick();
    await Promise.resolve();

    // Second: hidden link for bob
    expect(textOf(root)).toContain("outside the clusters you administer");
    findAll(root, "button").find((b) => textOf(b).includes("Done"))!.props.onClick();
    await Promise.resolve();

    // Third: failed link for carol
    expect(textOf(root)).toContain("could not be signed out and given a new link");
    findAll(root, "button").find((b) => textOf(b).includes("Done"))!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();
  });
});

describe("ScopedUserDialog", () => {
  it("validates inputs, selects cluster/role, saves sorted namespaces, and cancels", () => {
    const onSave = vi.fn();
    const onCancel = vi.fn();
    const { root, dispose } = mount(ScopedUserDialog, {
      clusters: ["prod", "dev"],
      cluster: "dev",
      existing: ["alice"],
      onSave,
      onCancel,
    });

    const form = findAll(root, "form")[0]!;
    const nameInput = findAll(root, "input").find((i) => i.props.id === "acct-name")!;
    const nsInput = findAll(root, "input").find((i) => i.props.id === "acct-ns")!;

    // Dirty check
    expect(guardState.dirtyFn!()).toBe(false);
    nameInput.props.onInput({ currentTarget: { value: "alice" } });
    expect(guardState.dirtyFn!()).toBe(true);
    expect(textOf(root)).toContain("a user with this name exists");

    // Invalid namespace error
    nsInput.props.onInput({ currentTarget: { value: "kube-system" } });
    expect(textOf(root)).toContain("k9w:super-admin");

    // Submit while invalid does nothing
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();

    // Valid values + change cluster & role via Select
    nameInput.props.onInput({ currentTarget: { value: "bob" } });
    nsInput.props.onInput({ currentTarget: { value: "team-b, team-a" } });
    selects.find((s) => s.id === "acct-cluster")!.onChange("prod");
    selects.find((s) => s.id === "acct-role")!.onChange("editor");

    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenCalledWith("bob", { cluster: "prod", role: "editor", namespaces: ["team-a", "team-b"] });

    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();

    // Fallback when cluster prop is absent/unmatched
    const fallback = mount(ScopedUserDialog, { clusters: [], existing: [], onSave, onCancel });
    fallback.dispose();
  });
});
