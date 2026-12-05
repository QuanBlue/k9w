// What a k9w cluster admin gets to see but not to use, in the real dialogs mounted without a DOM.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminCluster, SettingInfo } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { AccessDialog } from "./AccessDialog";
import { ClusterDialog } from "./ClusterDialog";
import { MembersDialog } from "./GroupDialogs";
import { PrimaryDialog } from "./PrimaryDialog";
import { RoleInfoDialog } from "./RoleInfoDialog";

vi.mock("./Dialogs", () => ({
  Modal: (p: { children: unknown }) => p.children,
  useDiscardGuard: (_dirty: unknown, cancel: () => void) => ({ request: cancel, dialog: () => null }),
}));
vi.mock("./MenuBox", () => ({ Hints: () => null }));
// The themed dropdowns are tested on their own (Select.test.ts): here their props are what counts.
const selects = vi.hoisted(() => [] as Array<{ "aria-label"?: string; options: Array<string | { value: string }> }>);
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

beforeEach(() => vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} }));
afterEach(() => vi.unstubAllGlobals());

function mount(view: unknown, props: object): Node {
  const root = createNode("root");
  render(() => createComponent(view as any, props as any) as any, root);
  return root;
}
const button = (root: Node, label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;

const cluster: AdminCluster = {
  id: "prod",
  displayName: "Production",
  server: "https://k8s.example.com:6443",
  authKind: "token",
  access: [
    { subject: "user", name: "amy", role: "editor", namespaces: ["dev"] },
    { subject: "user", name: "bob", role: "viewer", namespaces: [] },
    { subject: "user", name: "cy", role: "viewer", namespaces: ["dev"] },
    { subject: "user", name: "pat", role: "cluster-admin", namespaces: [] },
  ],
} as AdminCluster;

describe("the connection of a cluster", () => {
  const none = async () => null;
  it("is off for a k9w cluster admin, with the reason", () => {
    const root = mount(ClusterDialog, { cluster, restricted: true, onTest: none, onSave: none, onCancel() {} });
    const set = findAll(root, "fieldset")[0]!;
    expect(set.props.disabled).toBe(true);
    expect(textOf(root)).toContain("Only members of k9w:super-admin can add or delete a cluster or change its kubeconfig, server or credentials.");
    // The name stays outside it.
    expect(findAll(set, "input").map((i) => i.props.id)).not.toContain("cl-name");
  });
  it("is on for a k9w:super-admin", () => {
    const root = mount(ClusterDialog, { cluster, onTest: none, onSave: none, onCancel() {} });
    expect(findAll(root, "fieldset")[0]!.props.disabled).toBeFalsy();
    expect(textOf(root)).not.toContain("Only members of k9w:super-admin");
  });
  it("of the primary cluster is read-only for a k9w cluster admin", () => {
    const setting = { value: "/k", source: "flag" } as SettingInfo;
    const root = mount(PrimaryDialog, { kubeconfig: setting, context: setting, managed: false, restricted: true, onSave() {}, onCancel() {} });
    expect(findAll(root, "input").map((i) => i.props.disabled)).toEqual([true, true]);
    expect(button(root, "Save").props.disabled).toBe(true);
    expect(textOf(root)).toContain("Only members of k9w:super-admin");
  });
});

describe("the access table", () => {
  it("keeps every row read-only for a k9w cluster admin but a user's viewer or editor in listed namespaces", () => {
    const root = mount(AccessDialog, { cluster, restricted: true, onSave: async () => null, onCancel() {} });
    // k9w:super-admin's implicit row, amy (editor in dev), bob (viewer on all namespaces), cy (viewer in dev), pat (cluster admin).
    const rows = findAll(root, "fieldset").map((f) => !!f.props.disabled);
    expect(rows).toEqual([true, false, true, false, true]);
    expect(textOf(root)).toContain("only user rows with viewer or editor in listed namespaces");
    // The role is named as k9w's, never as the Kubernetes ClusterRole.
    expect(textOf(root)).toContain("k9w cluster admin");
    expect(textOf(root)).toContain("not the Kubernetes ClusterRole cluster-admin");
  });
  it("offers a super-admin the k9w cluster admin role, and a cluster admin viewer and editor only", () => {
    const roleOpts = (_root: Node, row: number) => {
      const p = selects.filter((x) => x["aria-label"] === `row ${row + 1} role`).at(-1)!;
      return p.options.map((o) => (typeof o === "string" ? o : o.value));
    };
    expect(roleOpts(mount(AccessDialog, { cluster, onSave: async () => null, onCancel() {} }), 1)).toEqual(["viewer", "editor", "admin", "cluster-admin"]);
    expect(roleOpts(mount(AccessDialog, { cluster, restricted: true, onSave: async () => null, onCancel() {} }), 1)).toEqual(["viewer", "editor"]);
  });
});

describe("a new user from the members dialog", () => {
  const props = { group: "k9w:viewer", candidates: [], onSave() {}, onCancel() {} };
  const key = (root: Node, target = { matches: () => false }) =>
    findAll(root, "form")[0]!.props.onKeyDown({ key: "a", target, preventDefault() {}, stopPropagation() {} });

  it("is offered by button and key, also when there is nobody else to add", () => {
    const onNewUser = vi.fn();
    const root = mount(MembersDialog, { ...props, onNewUser, newUserOff: "" });
    expect(textOf(root)).toContain("Every other user is a member already.");
    expect(button(root, "New user").props.disabled).toBe(false);
    key(root);
    expect(onNewUser).toHaveBeenCalledTimes(1);
    key(root, { matches: () => true }); // typed into the filter
    expect(onNewUser).toHaveBeenCalledTimes(1);
  });
  it("lists the accounts made here as members already", () => {
    const root = mount(MembersDialog, { ...props, onNewUser() {}, added: ["zed"] });
    const box = findAll(root, "input")[0]!;
    expect([box.props.checked, box.props.disabled]).toEqual([true, true]);
    expect(textOf(root)).toContain("zednew, added to k9w:viewer");
    expect(button(root, "Close")).toBeDefined();
  });
  it("is off with the reason where only k9w:super-admin may", () => {
    const onNewUser = vi.fn();
    const root = mount(MembersDialog, { ...props, group: "k9w:super-admin", onNewUser, newUserOff: "only members of k9w:super-admin can change it" });
    expect(button(root, "New user").props.disabled).toBe(true);
    expect(textOf(root)).toContain("only members of k9w:super-admin can change it");
    key(root);
    expect(onNewUser).not.toHaveBeenCalled();
  });
});

describe("the role info dialog", () => {
  const props = { groups: ["k9w:super-admin", "k9w:viewer"], clusters: [cluster], onClose() {} };
  const detail = { name: "k9w:viewer", builtin: true, members: [], bindings: [] };

  it("lists what a group is refused, its rows now and the warnings that apply", () => {
    const root = mount(RoleInfoDialog, { ...props, group: "k9w:viewer", details: [detail] });
    const text = textOf(root);
    expect(text).toContain("Change anything in a cluster where the table gives viewer");
    expect(text).toContain("prod: no access");
    expect(text).toContain("No binding (this group, now)");
    expect(text).toContain("no cluster (this group, now)");
  });
  it("turns to the roles, the k9w cluster admin and the comparison with 2 and 3", () => {
    const root = mount(RoleInfoDialog, { ...props, group: "k9w:super-admin", details: [] });
    const key = (k: string) => findAll(root, "div").find((d) => d.props.onKeyDown)!.props.onKeyDown({ key: k, preventDefault() {}, stopPropagation() {} });
    key("2");
    expect(textOf(root)).toContain("ClusterRoles view and k9w-edit");
    expect(textOf(root)).toContain("cluster-admin (k9w cluster admin)");
    expect(textOf(root)).toContain("Not the Kubernetes ClusterRole cluster-admin");
    key("3");
    // Short heads, the full group name in the tooltip.
    expect(textOf(root)).toContain("super-admincluster admineditorviewer");
    expect(findAll(root, "th").map((t) => t.props.title)).toContain("k9w cluster admin");
    expect(textOf(root)).toContain("Backup: status, run, export, check or restore✓×××");
  });
});
