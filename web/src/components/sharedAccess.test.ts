// The access dialog of a cluster with a shared identity (its kubeconfig may not impersonate): roles above
// what the kubeconfig can back are greyed out with the reason, rows above it are marked, and a new row
// above it is refused before it is sent. Mounted without a DOM, as adminOnly.test.ts does.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminCluster, Ceiling } from "../api";
import { ceilingProblem } from "../access";
import { ceilingText, clusterRows, modeText, testSummary } from "../clusters";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { AccessDialog } from "./AccessDialog";

vi.mock("./Dialogs", () => ({
  Modal: (p: { children: unknown }) => p.children,
  useDiscardGuard: (_dirty: unknown, cancel: () => void) => ({ request: cancel, dialog: () => null }),
}));
vi.mock("./MenuBox", () => ({ Hints: () => null }));
type Opt = { value: string; label?: string; disabled?: boolean; note?: string };
const selects = vi.hoisted(() => [] as Array<{ "aria-label"?: string; options: Array<string | Opt>; value: string; onChange: (v: string) => void }>);
vi.mock("./Select", () => ({
  Select: (p: (typeof selects)[number]) => (selects.push(p), null),
  Combobox: () => null,
}));
vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listUsers: () => new Promise(() => {}),
  listGroups: () => new Promise(() => {}),
  getNamespaces: () => new Promise(() => {}),
}));

beforeEach(() => {
  selects.length = 0;
  vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
});
afterEach(() => vi.unstubAllGlobals());

function mount(props: object): Node {
  const root = createNode("root");
  render(() => createComponent(AccessDialog as any, props as any) as any, root);
  return root;
}

// The lab: edit in team-a, view in team-b, nothing in staging, nothing on all namespaces.
const ceiling: Ceiling = {
  known: true,
  identity: "system:serviceaccount:team-a:k9w-low",
  wide: "none",
  listed: true,
  namespaces: [
    { name: "team-a", max: "editor", reason: "get secrets" },
    { name: "team-b", max: "viewer", reason: "create pods" },
  ],
  hidden: 1,
};

const cluster: AdminCluster = {
  id: "low",
  displayName: "Low",
  server: "https://low:6443",
  primary: false,
  status: "ok",
  mode: "shared",
  ceiling,
  access: [
    { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
    { subject: "user", name: "amy", role: "editor", namespaces: ["team-a"] },
    { subject: "user", name: "bob", role: "editor", namespaces: ["team-b"] },
  ],
  accessExceeds: ["the kubeconfig has no right on all namespaces", "", "the kubeconfig can only read in team-b"],
};

const roleSelect = (row: number) => selects.filter((s) => s["aria-label"] === `row ${row} role`).at(-1)!;
const opts = (row: number) => roleSelect(row).options as Opt[];

describe("the ceiling", () => {
  it("tells why a role is above it, per namespace and on all namespaces", () => {
    expect(ceilingProblem(ceiling, "editor", ["team-a"])).toBe("");
    expect(ceilingProblem(ceiling, "admin", ["team-a"])).toBe("the kubeconfig can read and edit, not administer in team-a");
    expect(ceilingProblem(ceiling, "editor", ["team-b"])).toBe("the kubeconfig can only read in team-b");
    expect(ceilingProblem(ceiling, "viewer", ["team-a", "team-b"])).toBe("");
    expect(ceilingProblem(ceiling, "viewer", [])).toBe("the kubeconfig has no right on all namespaces");
    expect(ceilingProblem(ceiling, "cluster-admin", [])).toBe("the kubeconfig has no right on all namespaces");
    expect(ceilingProblem(ceiling, "custom", [])).toContain("needs impersonation");
    // A row without a namespace yet gives nothing.
    expect(ceilingProblem(ceiling, "admin", [], true)).toBe("");
    // An unknown ceiling refuses everything; impersonation (no ceiling) nothing.
    expect(ceilingProblem({ ...ceiling, known: false }, "viewer", ["team-a"])).toContain("not known");
    expect(ceilingProblem(undefined, "admin", [])).toBe("");
    // A view on all namespaces covers every namespace not read on its own.
    expect(ceilingProblem({ ...ceiling, wide: "viewer" }, "viewer", ["other"])).toBe("");
    expect(ceilingProblem({ ...ceiling, wide: "viewer" }, "editor", ["other"])).toBe("the kubeconfig can only read in other");
  });

  it("says shared identity in the table and the test", () => {
    const cells = clusterRows([cluster])[0]!.cells;
    expect(cells[4]).toBe("shared identity");
    expect(cells).toContain("n/a"); // no RBAC manifest to apply
    expect(cells.some((c) => String(c).includes("2 above the kubeconfig"))).toBe(true);
    expect(modeText({ primary: true })).toBe("impersonation");
    expect(modeText({ primary: false })).toBe("-");
    expect(ceilingText(ceiling)).toBe("up to editor in team-a, viewer in team-b; 1 namespace hidden");
    expect(ceilingText({ ...ceiling, wide: "viewer" })).toBe("up to viewer on all namespaces, editor in team-a; 1 namespace hidden");
    expect(testSummary({ ok: true, version: "v1.33.0", canImpersonate: false, mode: "shared", ceiling })).toBe("ok v1.33.0, shared identity: up to editor in team-a, viewer in team-b; 1 namespace hidden");
    expect(testSummary({ ok: true, canImpersonate: false, mode: "shared", ceiling: { ...ceiling, known: false, error: "boom" } })).toContain("nobody has access");
  });
});

describe("the access dialog of a shared-identity cluster", () => {
  it("greys out the roles above the ceiling, with the reason", () => {
    mount({ cluster, onSave: async () => null, onCancel() {} });
    // amy, editor in team-a: admin and the roles on the whole cluster are above it.
    const amy = opts(2);
    expect(amy.find((o) => o.value === "viewer")).toMatchObject({ disabled: false });
    expect(amy.find((o) => o.value === "editor")).toMatchObject({ disabled: false });
    expect(amy.find((o) => o.value === "admin")).toMatchObject({ disabled: true, note: "the kubeconfig can read and edit, not administer in team-a" });
    expect(amy.find((o) => o.value === "cluster-admin")).toMatchObject({ disabled: true, note: "the kubeconfig has no right on all namespaces" });
    // bob, in team-b: only viewer.
    const bob = opts(3);
    expect(bob.filter((o) => !o.disabled).map((o) => o.value)).toEqual(["viewer"]);
    expect(bob.find((o) => o.value === "editor")!.note).toBe("the kubeconfig can only read in team-b");
  });

  it("marks the rows above the kubeconfig's rights and says what shared identity means", () => {
    const root = mount({ cluster, onSave: async () => null, onCancel() {} });
    const rows = findAll(root, "fieldset");
    expect(rows.map((r) => !!(r.props.classList as Record<string, boolean>)?.["ac-over"])).toEqual([true, false, true]);
    const text = textOf(root);
    expect(text).toContain("Exceeds the kubeconfig's rights");
    expect(text).toContain("row 3 (bob, editor): the kubeconfig can only read in team-b");
    expect(text).toContain("Kubernetes audit log shows only the kubeconfig's name");
    expect(text).toContain("system:serviceaccount:team-a:k9w-low");
    expect(text).toContain("1 namespace(s) it cannot read are hidden");
  });

  it("keeps the rows that were there but refuses a new row above the ceiling", async () => {
    const onSave = vi.fn(async () => null);
    const root = mount({ cluster, onSave, onCancel() {} });
    const save = findAll(root, "form")[0]!;
    // As it is (bob's row exceeds, but it was there): sent.
    await save.props.onSubmit({ preventDefault() {} });
    expect(onSave).toHaveBeenCalledTimes(1);
    // amy raised to admin in team-a: refused before it is sent.
    roleSelect(2).onChange("admin");
    await save.props.onSubmit({ preventDefault() {} });
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(textOf(root)).toContain("row 2 (amy): admin is above what the kubeconfig can back: the kubeconfig can read and edit, not administer in team-a");
  });

  it("greys nothing on a cluster served by impersonation", () => {
    mount({ cluster: { ...cluster, mode: "impersonation", ceiling: undefined, accessExceeds: undefined }, onSave: async () => null, onCancel() {} });
    expect(opts(2).some((o) => o.disabled)).toBe(false);
  });
});
