// What a k9w:app-admin gets to see but not to use (assess-1 D4), in the real dialogs mounted without a DOM.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminCluster, SettingInfo } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { AccessDialog } from "./AccessDialog";
import { ClusterDialog } from "./ClusterDialog";
import { PrimaryDialog } from "./PrimaryDialog";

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
