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

describe("AccessDialog: the Helm namespace limit", () => {
  const flush = () => new Promise<void>((r) => setImmediate(r));
  const limited = (accessNamespaces: string[], access: AdminCluster["access"] = [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }]): AdminCluster => ({
    ...baseCluster,
    primary: true,
    accessNamespaces,
    access,
  });
  const button = (root: Node, pred: (b: Node) => boolean) => findAll(root, "button").find(pred)!;
  const byText = (root: Node, text: string) => button(root, (b) => textOf(b).includes(text));
  const nsInput = (row: number) => combos.filter((c) => c["aria-label"] === `row ${row} add namespace`).at(-1)!;

  async function withNewRow(cluster: AdminCluster) {
    const m = mount({ cluster, onSave: vi.fn(async () => null), onCancel: vi.fn() });
    await flush();
    byText(m.root, "Add entry").props.onClick();
    return m;
  }

  it("refuses a namespace Helm does not list, and offers the values to copy", async () => {
    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("denied"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const m = await withNewRow(limited(["dev"]));
    expect(textOf(m.root)).not.toContain("cannot be added here");
    nsInput(2).onInput("prod,");
    expect(textOf(m.root)).toContain("Namespace prod is not in Helm rbac.accessNamespaces and cannot be added here.");
    const copy = () => button(m.root, (b) => b.props["data-ac-picker-copy"] === "");
    copy().props.onClick();
    await flush();
    expect(writeText).toHaveBeenLastCalledWith(expect.stringContaining("prod"));
    expect(textOf(copy())).toContain("Copied");
    // A new wanted name: the button says Copy again, and a refused clipboard leaves it so.
    nsInput(2).onInput("qa");
    expect(textOf(copy())).not.toContain("Copied");
    copy().props.onClick();
    await flush();
    expect(textOf(copy())).not.toContain("Copied");
    nsInput(2).onInput("");
    expect(textOf(m.root)).not.toContain("cannot be added here");
    m.dispose();
  });

  it("says when a listed namespace does not exist in the cluster, typed or entered", async () => {
    const m = await withNewRow(limited(["dev", "ghost"]));
    nsInput(2).onInput("ghost");
    expect(textOf(m.root)).toContain("Namespace ghost is in rbac.accessNamespaces, but does not exist in this cluster.");
    nsInput(2).onChange();
    nsInput(2).onInput("");
    expect(textOf(m.root)).not.toContain("does not exist in this cluster");
    m.dispose();
  });

  it("names a half-typed namespace Helm does not list once it is entered", async () => {
    const m = await withNewRow(limited(["dev"]));
    // "de" could still become "dev": nothing is said until the box is left.
    nsInput(2).onInput("de");
    expect(textOf(m.root)).not.toContain("cannot be added here");
    nsInput(2).onChange();
    expect(textOf(m.root)).toContain("Namespace de is not in Helm rbac.accessNamespaces and cannot be added here.");
    m.dispose();
  });

  it("saves a namespace that was typed but not entered", async () => {
    const onSave = vi.fn(async (_e: unknown) => null);
    const m = mount({ cluster: limited(["dev"]), onSave, onCancel: vi.fn() });
    await flush();
    byText(m.root, "Add entry").props.onClick();
    combos.filter((c) => c["aria-label"] === "row 2 name").at(-1)!.onInput("amy");
    nsInput(2).onInput("dev");
    await findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenCalledWith(expect.arrayContaining([expect.objectContaining({ name: "amy", namespaces: ["dev"] })]));
    m.dispose();
  });

  it("ignores a late change from the namespace box of a removed row", async () => {
    const m = await withNewRow(limited(["dev"]));
    const late = nsInput(2).onChange;
    button(m.root, (b) => b.props["aria-label"] === "remove row 2").props.onClick();
    late();
    expect(findAll(m.root, "fieldset")).toHaveLength(1);
    expect(textOf(m.root)).not.toContain("cannot be added here");
    m.dispose();
  });

  it("lists stored namespaces missing from Helm, with the values to add", async () => {
    const writeText = vi.fn().mockRejectedValueOnce(new Error("denied")).mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const onSave = vi.fn(async () => null);
    const m = mount({
      cluster: limited(["dev"], [{ subject: "user", name: "amy", role: "editor", namespaces: ["dev", "old"] }]),
      onSave,
      onCancel: vi.fn(),
    });
    await flush();
    expect(textOf(m.root)).toContain("Namespace(s) not in Helm rbac.accessNamespaces: old.");
    const copy = () => button(m.root, (b) => b.props["data-ac-ns-copy"] === "");
    copy().props.onClick();
    await flush();
    expect(textOf(copy())).not.toContain("Copied");
    copy().props.onClick();
    await flush();
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining("old"));
    expect(textOf(copy())).toContain("Copied");
    // Changing that row would grant the unlisted namespace again: refused before the server is asked.
    selects.filter((x) => x["aria-label"] === "row 2 role").at(-1)!.onChange("viewer");
    await findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();
    expect(findAll(m.root, "div").filter((d) => d.props.class === "cl-err").map(textOf).join()).toContain("old");
    // The row goes away: nothing is missing any more, and a late click on the old button copies nothing.
    const late = copy().props.onClick;
    button(m.root, (b) => b.props["aria-label"] === "remove namespace old").props.onClick();
    expect(findAll(m.root, "button").some((b) => b.props["data-ac-ns-copy"] === "")).toBe(false);
    writeText.mockClear();
    late();
    expect(writeText).not.toHaveBeenCalled();
    m.dispose();
  });

  it("offers no namespaces when Helm lists none, and a restricted admin cannot add rows then", async () => {
    vi.stubGlobal("navigator", {});
    const m = await withNewRow(limited([]));
    expect(nsInput(2).disabled).toBe(true);
    expect(nsInput(2).placeholder).toBe("none in Helm");
    button(m.root, (b) => b.props["data-ac-picker-copy"] === "").props.onClick();
    m.dispose();

    const r = mount({ cluster: limited([]), restricted: true, onSave: vi.fn(async () => null), onCancel: vi.fn() });
    const add = byText(r.root, "Add entry");
    expect(add.props.disabled).toBe(true);
    const before = findAll(r.root, "fieldset").length;
    add.props.onClick();
    expect(findAll(r.root, "fieldset")).toHaveLength(before);
    r.dispose();
  });
});
