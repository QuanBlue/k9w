import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminCluster } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { AccessDialog } from "./AccessDialog";

const apiMocks = vi.hoisted(() => ({
  listUsers: vi.fn(async () => ({ users: [{ username: "alice" }, { username: "bob" }] })),
  listGroups: vi.fn(async () => ({ groups: [{ name: "k9w:super-admin" }, { name: "team-a" }] })),
  getNamespaces: vi.fn(async () => ["default", "dev", "prod"]),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listUsers: () => apiMocks.listUsers(),
  listGroups: () => apiMocks.listGroups(),
  getNamespaces: () => apiMocks.getNamespaces(),
}));

const guardState = vi.hoisted(() => ({ dirtyFn: null as (() => boolean) | null }));
vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; onCancel: () => void; foot?: unknown; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, onCancel: p.onCancel };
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

const selects = vi.hoisted(() => [] as Array<any>);
const combos = vi.hoisted(() => [] as Array<any>);
vi.mock("./Select", () => ({
  Select: (p: any) => {
    void p.value;
    void p.options;
    void p.disabled;
    void p.title;
    void p["aria-invalid"];
    selects.push(p);
    return createNode("select");
  },
  Combobox: (p: any) => {
    void p.value;
    void p.options;
    void p.placeholder;
    void p["aria-invalid"];
    combos.push(p);
    return createNode("combobox");
  },
}));

let focusedNames: ReturnType<typeof vi.fn>[];

beforeEach(() => {
  vi.clearAllMocks();
  selects.length = 0;
  combos.length = 0;
  guardState.dirtyFn = null;
  focusedNames = [vi.fn(), vi.fn()];
  vi.stubGlobal("document", {
    querySelectorAll: (sel: string) => (sel === ".ac-name" ? focusedNames.map((focus) => ({ focus })) : []),
  });
});

afterEach(() => vi.unstubAllGlobals());

function mount(props: Parameters<typeof AccessDialog>[0]): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(AccessDialog as any, props as any) as any, root);
  return { root, dispose };
}

const baseCluster: AdminCluster = {
  id: "prod",
  displayName: "Production",
  server: "https://prod:6443",
  primary: false,
  status: "ok",
  mode: "impersonation",
  access: [
    { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
    { subject: "group", name: "legacy", role: "custom", namespaces: [] },
    { subject: "user", name: "amy", role: "editor", namespaces: ["dev", "prod"] },
  ],
};

describe("AccessDialog", () => {
  it("loads hints, adds/edits/removes rows, manages namespace chips and scope, validates and saves", async () => {
    let resolveSave!: (v: string | null) => void;
    const onSave = vi.fn(
      () =>
        new Promise<string | null>((r) => {
          resolveSave = r;
        }),
    );
    const onCancel = vi.fn();
    const { root, dispose } = mount({ cluster: baseCluster, onSave, onCancel });
    await Promise.resolve();
    await Promise.resolve();

    expect(textOf(root)).toContain("custom: a group kept from the old allowlist");
    expect(guardState.dirtyFn!()).toBe(false);

    // Add entry -> focuses last .ac-name in microtask
    findAll(root, "button").find((b) => textOf(b).includes("Add entry"))!.props.onClick();
    await Promise.resolve();
    expect(focusedNames[1]).toHaveBeenCalledTimes(1);
    expect(guardState.dirtyFn!()).toBe(true);

    // New row is row 4 (index 3)
    const subj4 = selects.filter((s) => s["aria-label"] === "row 4 subject").at(-1)!;
    const name4 = combos.filter((c) => c["aria-label"] === "row 4 name").at(-1)!;
    const role4 = selects.filter((s) => s["aria-label"] === "row 4 role").at(-1)!;
    const ns4 = combos.filter((c) => c["aria-label"] === "row 4 add namespace").at(-1)!;

    // Switch subject, pick/input name
    subj4.onChange("group");
    subj4.onChange("user");
    name4.onInput("bob");
    name4.onPick("bob");

    // Scope button: toggle none -> all -> none
    const scopeBtn = findAll(root, "button").find((b) => String(b.props["aria-label"] ?? "").startsWith("row 4 scope"))!;
    scopeBtn.props.onClick(); // none -> all
    expect(textOf(root)).toContain("On all namespaces, kube-system and the other system namespaces included");
    scopeBtn.props.onClick(); // all -> none

    // Namespace combobox: comma commit, invalid namespace error, Enter commit, duplicate commit, onPick, onChange, Backspace removal, chip x removal
    ns4.onInput("BAD_NS,");
    expect(textOf(root)).toContain('namespace "BAD_NS"');
    ns4.onInput("dev,"); // valid comma commit
    ns4.onInput("dev,"); // duplicate ignored
    ns4.onInput("staging");
    const pd = vi.fn();
    const sp = vi.fn();
    ns4.onKeyDown({ key: "Enter", preventDefault: pd, stopPropagation: sp });
    expect(pd).toHaveBeenCalledTimes(1);
    ns4.onPick("qa");
    ns4.onChange(); // empty draft -> no-op
    ns4.onKeyDown({ key: "Backspace" }); // removes "qa"
    findAll(root, "button").find((b) => b.props["aria-label"] === "remove namespace staging")!.props.onClick();

    // Switch role to cluster-admin, then back to viewer
    role4.onChange("cluster-admin");
    expect(textOf(root)).toContain("k9w cluster admin:");
    role4.onChange("viewer");

    // Remove row 2 (custom legacy row)
    findAll(root, "button").find((b) => b.props["aria-label"] === "remove row 2")!.props.onClick();

    // Save: busy guard, server error, then success
    const form = findAll(root, "form")[0]!;
    const p1 = form.props.onSubmit({ preventDefault: vi.fn() });
    await form.props.onSubmit({ preventDefault: vi.fn() }); // busy guard
    expect(onSave).toHaveBeenCalledTimes(1);
    resolveSave("server rejected");
    await p1;
    expect(textOf(root)).toContain("server rejected");

    const p2 = form.props.onSubmit({ preventDefault: vi.fn() });
    resolveSave(null);
    await p2;

    // Cancel button
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("handles API fetch failures, tableProblem error, unknown shared ceiling, and restricted refusal", async () => {
    apiMocks.listUsers.mockRejectedValueOnce(new Error("fail"));
    apiMocks.listGroups.mockRejectedValueOnce(new Error("fail"));
    apiMocks.getNamespaces.mockRejectedValueOnce(new Error("fail"));

    // Unknown shared ceiling with error
    const unknownShared: AdminCluster = {
      ...baseCluster,
      mode: "shared",
      ceiling: { known: false, wide: "none", listed: false, namespaces: [], hidden: 0, error: "probe failed" },
      access: [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }],
    };
    const m1 = mount({ cluster: unknownShared, onSave: vi.fn(async () => null), onCancel: vi.fn() });
    await Promise.resolve();
    await Promise.resolve();
    expect(textOf(m1.root)).toContain("probe failed");
    // Add empty-name row -> tableProblem refuses save
    findAll(m1.root, "button").find((b) => textOf(b).includes("Add entry"))!.props.onClick();
    await findAll(m1.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(findAll(m1.root, "div").some((d) => d.props.class === "cl-err")).toBe(true);
    m1.dispose();

    // Restricted caller adding a row with all namespaces / cluster-admin triggers refused()
    const m2 = mount({ cluster: baseCluster, restricted: true, onSave: vi.fn(async () => null), onCancel: vi.fn() });
    findAll(m2.root, "button").find((b) => textOf(b).includes("Add entry"))!.props.onClick();
    const newName = combos.filter((c) => c["aria-label"] === "row 4 name").at(-1)!;
    const newRole = selects.filter((s) => s["aria-label"] === "row 4 role").at(-1)!;
    newName.onInput("carol");
    newRole.onChange("cluster-admin");
    await findAll(m2.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(m2.root)).toContain("only user rows with viewer or editor in listed namespaces");
    m2.dispose();
  });
});

describe("AccessDialog: a known ceiling without details", () => {
  const shared = (ceiling: AdminCluster["ceiling"], access: AdminCluster["access"]): AdminCluster => ({ ...baseCluster, mode: "shared", ceiling, access });

  it("names the wide role alone, lists an unnamed row above it as ?, checks a typed namespace, and saves a row within it", async () => {
    const onSave = vi.fn(async () => null);
    const m = mount({
      cluster: shared({ known: true, wide: "viewer", listed: true, namespaces: [], hidden: 0 }, [
        { subject: "group", name: "k9w:super-admin", role: "viewer", namespaces: [] },
        { subject: "user", name: "", role: "admin", namespaces: [] },
      ]),
      onSave,
      onCancel: vi.fn(),
    });
    await Promise.resolve();
    expect(textOf(m.root)).toContain("The kubeconfig can back viewer on all namespaces.");
    expect(textOf(m.root)).toContain("row 2 (?, ");

    findAll(m.root, "button").find((b) => b.props["aria-label"] === "remove row 2")!.props.onClick();
    findAll(m.root, "button").find((b) => textOf(b).includes("Add entry"))!.props.onClick();
    combos.filter((c) => c["aria-label"] === "row 2 name").at(-1)!.onInput("dana");
    const ns = combos.filter((c) => c["aria-label"] === "row 2 add namespace").at(-1)!;
    ns.onInput("dev");
    const opts = selects.filter((s) => s["aria-label"] === "row 2 role").at(-1)!.options as { value: string; disabled: boolean }[];
    expect(opts.find((o) => o.value === "viewer")!.disabled).toBe(false);
    ns.onKeyDown({ key: "a" });
    ns.onKeyDown({ key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenCalledTimes(1);
    m.dispose();
  });

  it("rights not known and no reason given", () => {
    const m = mount({ cluster: shared({ known: false, wide: "none", listed: false, namespaces: [], hidden: 0 }, [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }]), onSave: vi.fn(), onCancel: vi.fn() });
    expect(textOf(m.root)).toContain("The kubeconfig's rights are not known: nobody has access until they are.");
    m.dispose();
  });

  it("refuses saving an invalid namespace draft instead of silently dropping it", async () => {
    const onSave = vi.fn(async () => null);
    const m = mount({
      cluster: {
        id: "default",
        primary: true,
        server: "https://k8s",
        mode: "impersonation",
        access: [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }],
      } as any,
      onSave,
      onCancel: vi.fn(),
    });
    findAll(m.root, "button").find((b) => textOf(b).includes("Add entry"))!.props.onClick();
    combos.filter((c) => c["aria-label"] === "row 2 name").at(-1)!.onInput("alice");
    combos.filter((c) => c["aria-label"] === "row 2 add namespace").at(-1)!.onInput("Bad_NS");
    await findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();
    expect(textOf(m.root)).toContain('namespace "Bad_NS"');
    m.dispose();
  });
});
