// What a k9w:app-admin gets to see but not to use (assess-1 D4), in the real dialogs mounted without a DOM.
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
  ],
} as AdminCluster;

describe("the connection of a cluster", () => {
  const none = async () => null;
  it("is off for a k9w:app-admin, with the reason", () => {
    const root = mount(ClusterDialog, { cluster, restricted: true, onTest: none, onSave: none, onCancel() {} });
    const set = findAll(root, "fieldset")[0]!;
    expect(set.props.disabled).toBe(true);
    expect(textOf(root)).toContain("Only members of k9w:admin can add a cluster or change its kubeconfig, server or credentials.");
    // The name stays outside it.
    expect(findAll(set, "input").map((i) => i.props.id)).not.toContain("cl-name");
  });
  it("is on for a k9w:admin", () => {
    const root = mount(ClusterDialog, { cluster, onTest: none, onSave: none, onCancel() {} });
    expect(findAll(root, "fieldset")[0]!.props.disabled).toBeFalsy();
    expect(textOf(root)).not.toContain("Only members of k9w:admin");
  });
  it("of the primary cluster is read-only for a k9w:app-admin", () => {
    const setting = { value: "/k", source: "flag" } as SettingInfo;
    const root = mount(PrimaryDialog, { kubeconfig: setting, context: setting, managed: false, restricted: true, onSave() {}, onCancel() {} });
    expect(findAll(root, "input").map((i) => i.props.disabled)).toEqual([true, true]);
    expect(button(root, "Save").props.disabled).toBe(true);
    expect(textOf(root)).toContain("Only members of k9w:admin");
  });
});

describe("the access table", () => {
  it("keeps every row but a viewer's read-only for a k9w:app-admin", () => {
    const root = mount(AccessDialog, { cluster, restricted: true, onSave: async () => null, onCancel() {} });
    // k9w:admin's implicit row, amy (editor in dev), bob (viewer).
    const rows = findAll(root, "fieldset").map((f) => !!f.props.disabled);
    expect(rows).toEqual([true, true, false]);
    expect(textOf(root)).toContain("editor, admin or custom role");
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
  it("is off with the reason where only k9w:admin may", () => {
    const onNewUser = vi.fn();
    const root = mount(MembersDialog, { ...props, group: "k9w:admin", onNewUser, newUserOff: "only members of k9w:admin can change it" });
    expect(button(root, "New user").props.disabled).toBe(true);
    expect(textOf(root)).toContain("only members of k9w:admin can change it");
    key(root);
    expect(onNewUser).not.toHaveBeenCalled();
  });
});

describe("the role info dialog", () => {
  const props = { groups: ["k9w:admin", "k9w:app-admin"], clusters: [cluster], onClose() {} };
  const detail = { name: "k9w:app-admin", builtin: true, members: [], bindings: [] };

  it("lists what a k9w:app-admin is refused, its rows now and the warnings that apply", () => {
    const root = mount(RoleInfoDialog, { ...props, group: "k9w:app-admin", details: [detail] });
    const text = textOf(root);
    expect(text).toContain("Give editor, admin or custom access, to anyone, in any namespace");
    expect(text).toContain("prod: no access");
    expect(text).toContain("No binding (this group, now)");
    expect(text).toContain("no cluster (this group, now)");
  });
  it("turns to the roles and the comparison with 2 and 3", () => {
    const root = mount(RoleInfoDialog, { ...props, group: "k9w:admin", details: [] });
    const key = (k: string) => findAll(root, "div").find((d) => d.props.onKeyDown)!.props.onKeyDown({ key: k, preventDefault() {}, stopPropagation() {} });
    key("2");
    expect(textOf(root)).toContain("ClusterRoles view and k9w-edit");
    key("3");
    expect(textOf(root)).toContain("Export, check or restore a backup✓×××");
  });
});
