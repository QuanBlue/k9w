import { beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminCluster, ClusterTest } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { ClusterDialog, type SaveFailure } from "./ClusterDialog";

const guardState = vi.hoisted(() => ({ dirtyFn: null as (() => boolean) | null }));
vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; danger?: boolean; onCancel: () => void; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, danger: p.danger, onCancel: p.onCancel };
    return [m, p.children];
  },
  useDiscardGuard: (dirty: () => boolean, cancel: () => void) => {
    guardState.dirtyFn = dirty;
    return { request: cancel, dialog: () => null };
  },
}));

const selects = vi.hoisted(() => [] as Array<{ id?: string; value: string; options: any[]; onChange: (v: string) => void }>);
vi.mock("./Select", () => ({
  Select: (p: any) => {
    // Access reactive getters so Solid tracks/covers them
    void p["aria-invalid"];
    void p.value;
    void p.options;
    selects.push(p);
    return createNode("select");
  },
}));

beforeEach(() => {
  selects.length = 0;
  guardState.dirtyFn = null;
});

function mount(props: Parameters<typeof ClusterDialog>[0]): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(ClusterDialog as any, props as any) as any, root);
  return { root, dispose };
}

const VALID_KC = `apiVersion: v1
kind: Config
current-context: ctx-b
clusters:
- name: c1
  cluster: { server: https://k8s.example.com:6443 }
contexts:
- name: ctx-a
  context: { cluster: c1, user: u1 }
- name: ctx-b
  context: { cluster: c1, user: u1 }
users:
- name: u1
  user: { token: t }
`;

const ONE_CTX_KC = `apiVersion: v1
kind: Config
clusters:
- name: c1
  cluster: { server: https://k8s.example.com:6443 }
contexts:
- name: only
  context: { cluster: c1, user: u1 }
users:
- name: u1
  user: { token: t }
`;

describe("ClusterDialog", () => {
  it("handles kubeconfig paste, context selection, validation, test outcomes, save failures, save anyway, RBAC, and cancel", async () => {
    const onTest = vi.fn<(...args: any[]) => Promise<ClusterTest>>();
    const onSave = vi.fn<(...args: any[]) => Promise<SaveFailure | null>>();
    const onCancel = vi.fn();
    const onRbac = vi.fn();

    const { root, dispose } = mount({ onTest, onSave, onCancel, onRbac });
    const form = findAll(root, "form")[0]!;
    const byId = (id: string) => [...findAll(root, "input"), ...findAll(root, "textarea")].find((n) => n.props.id === id)!;
    const btn = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;

    // Submit empty -> local validation problems
    expect(guardState.dirtyFn!()).toBe(false);
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();

    // Test empty -> local connection problems
    await btn("Test").props.onClick();
    expect(onTest).not.toHaveBeenCalled();

    // Typing in ID clears its error; set name, label, color
    byId("cl-id").props.onInput({ currentTarget: { value: "prod" } });
    byId("cl-name").props.onInput({ currentTarget: { value: "Production" } });
    byId("cl-look-label").props.onInput({ currentTarget: { value: "PROD" } });
    selects.find((s) => s.id === "cl-look-color")!.onChange("red");
    expect(guardState.dirtyFn!()).toBe(true);

    // Unparseable kubeconfig -> fallback text input for context
    byId("cl-kc").props.onInput({ currentTarget: { value: "not: [valid" } });
    expect(textOf(root)).toContain("could not be read here");
    byId("cl-ctx").props.onInput({ currentTarget: { value: "manual-ctx" } });

    // Valid kubeconfig with 2 contexts -> auto-selects current-context (ctx-b) & shows Select
    byId("cl-kc").props.onInput({ currentTarget: { value: VALID_KC } });
    expect(textOf(root)).toContain("2 contexts in the paste");
    const ctxSel = selects.filter((s) => s.id === "cl-ctx").at(-1)!;
    ctxSel.onChange("ctx-a");

    // Valid kubeconfig with 1 context (no current-context) -> selects first
    byId("cl-kc").props.onInput({ currentTarget: { value: ONE_CTX_KC } });
    expect(textOf(root)).toContain("1 context in the paste");

    // Test: throws field error, then general error
    onTest.mockRejectedValueOnce(new Error("400 server: bad url"));
    await btn("Test").props.onClick();
    onTest.mockRejectedValueOnce(new Error("500 internal boom"));
    await btn("Test").props.onClick();
    expect(textOf(root)).toContain("internal boom");

    // Test: succeeds with shared identity + ceiling + warnings
    const sharedOk: ClusterTest = {
      ok: true,
      version: "v1.31.0",
      canImpersonate: false,
      mode: "shared",
      ceiling: { known: true, identity: "sa:k9w", wide: "viewer", listed: true, namespaces: [], hidden: 0 },
      warnings: ["limited scope"],
    };
    let resolveTest!: (v: ClusterTest) => void;
    onTest.mockImplementationOnce(() => new Promise<ClusterTest>((r) => (resolveTest = r)));
    const tp = btn("Test").props.onClick();
    // Busy guard ignores concurrent test & save
    await btn("Test").props.onClick();
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onTest).toHaveBeenCalledTimes(3);
    resolveTest(sharedOk);
    await tp;
    expect(textOf(root)).toContain("sa:k9w");
    expect(textOf(root)).toContain("limited scope");

    // Test: succeeds with impersonation (canImpersonate: true, no version)
    onTest.mockResolvedValueOnce({ ok: true, canImpersonate: true, mode: "impersonation", warnings: [] });
    await btn("Test").props.onClick();
    expect(textOf(root)).toContain("impersonation");

    // Test: succeeds with canImpersonate: false, non-shared
    onTest.mockResolvedValueOnce({ ok: true, canImpersonate: false, warnings: [] });
    await btn("Test").props.onClick();
    expect(textOf(root)).toContain("NO");

    // Save returns unreachable failure with test -> shows dial timeout without Save anyway
    const unreachFail: SaveFailure = {
      text: "cluster unreachable",
      test: { ok: false, canImpersonate: false, warnings: [], error: "dial timeout" },
    };
    onSave.mockResolvedValueOnce(unreachFail);
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("dial timeout");
    expect(textOf(root)).not.toContain("Save anyway");

    // Retrying Save after fixing credentials passes force=false and surfaces field error if any
    onSave.mockResolvedValueOnce({ field: "id", text: "duplicate id" });
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenLastCalledWith(expect.anything(), false);
    expect(textOf(root)).toContain("duplicate id");

    // Save returns null (success)
    onSave.mockResolvedValueOnce(null);
    await form.props.onSubmit({ preventDefault: vi.fn() });

    // RBAC & Cancel buttons
    btn("RBAC YAML").props.onClick();
    expect(onRbac).toHaveBeenCalledTimes(1);
    btn("Cancel").props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("switches between token and clientCert modes, toggles insecure warning, and supports edit mode", async () => {
    const cluster: AdminCluster = {
      id: "prod",
      displayName: "Prod",
      server: "https://k8s.example.com:6443",
      authKind: "token",
      primary: false,
      status: "ok",
    } as AdminCluster;

    const { root, dispose } = mount({
      cluster,
      onTest: vi.fn(async (): Promise<ClusterTest> => ({ ok: false, canImpersonate: false }) as unknown as ClusterTest),
      onSave: vi.fn(async () => null),
      onCancel: vi.fn(),
    });
    const byId = (id: string) => [...findAll(root, "input"), ...findAll(root, "textarea")].find((n) => n.props.id === id)!;
    const modeRadios = findAll(root, "input").filter((i) => i.props.name === "cl-mode");

    // Token mode inputs (stored token starts masked in edit mode; click Edit -> Cancel -> Edit)
    byId("cl-server").props.onInput({ currentTarget: { value: "https://new:6443" } });
    byId("cl-ca").props.onInput({ currentTarget: { value: "-----BEGIN CERTIFICATE-----" } });
    expect(textOf(root)).toContain("••••••••••••");
    findAll(root, "button").find((b) => b.props["aria-label"] === "edit token")!.props.onClick();
    findAll(root, "button").find((b) => b.props["aria-label"] === "cancel editing token")!.props.onClick();
    findAll(root, "button").find((b) => b.props["aria-label"] === "edit token")!.props.onClick();
    byId("cl-token").props.onInput({ currentTarget: { value: "secret-tok" } });

    // Switch to clientCert mode
    modeRadios[2]!.props.onChange();
    byId("cl-cert").props.onInput({ currentTarget: { value: "CERT" } });
    byId("cl-key").props.onInput({ currentTarget: { value: "KEY" } });

    // Toggle insecure checkbox
    const insecureBox = findAll(root, "input").find((i) => i.props.type === "checkbox")!;
    insecureBox.props.onChange({ currentTarget: { checked: true } });
    expect(textOf(root)).toContain("Warning: traffic and the credentials above");

    // Failed test with no error text falls back to "no answer"
    await findAll(root, "button").find((b) => textOf(b).includes("Test"))!.props.onClick();
    expect(textOf(root)).toContain("no answer");

    dispose();
  });
});

describe("ClusterDialog: placeholders and a test without warnings", () => {
  const fields = (root: Node) => [...findAll(root, "input"), ...findAll(root, "textarea")];
  const ph = (root: Node, id: string) => fields(root).find((n) => n.props.id === id)?.props.placeholder;

  it("a new cluster shows examples in every credential field; an edit of a kubeconfig cluster keeps the stored one", async () => {
    const t = mount({ onTest: vi.fn(async (): Promise<ClusterTest> => ({ ok: false, canImpersonate: false, warnings: [] })), onSave: vi.fn(async () => null), onCancel: vi.fn() });
    const radios = () => findAll(t.root, "input").filter((i) => i.props.name === "cl-mode");
    expect(ph(t.root, "cl-kc")).toContain("apiVersion: v1");
    radios()[1]!.props.onChange();
    expect(ph(t.root, "cl-ca")).toContain("(PEM; empty: the system roots)");
    expect(ph(t.root, "cl-token")).toBe("a bearer token that may impersonate users and groups");
    radios()[2]!.props.onChange();
    expect(ph(t.root, "cl-cert")).toBe("-----BEGIN CERTIFICATE-----");
    expect(ph(t.root, "cl-key")).toBe("-----BEGIN PRIVATE KEY-----");
    t.dispose();

    const e = mount({
      cluster: { id: "lab", displayName: "Lab", server: "https://lab:6443", authKind: "token", fromKubeconfig: true, primary: false, status: "ok" } as AdminCluster,
      onTest: vi.fn(async (): Promise<ClusterTest> => ({ ok: false, canImpersonate: false }) as unknown as ClusterTest),
      onSave: vi.fn(async () => null),
      onCancel: vi.fn(),
    });
    expect(textOf(e.root)).toContain("••••••••••••");
    findAll(e.root, "button").find((b) => b.props["aria-label"] === "edit kubeconfig")!.props.onClick();
    expect(ph(e.root, "cl-kc")).not.toContain("apiVersion");
    findAll(e.root, "textarea").find((n) => n.props.id === "cl-kc")!.props.onInput({ currentTarget: { value: "edited" } });
    findAll(e.root, "button").find((b) => b.props["aria-label"] === "cancel editing kubeconfig")!.props.onClick();
    expect(findAll(e.root, "textarea").find((n) => n.props.id === "cl-kc")).toBeUndefined();
    expect(textOf(e.root)).toContain("••••••••••••");
    await findAll(e.root, "button").find((b) => textOf(b).includes("Test"))!.props.onClick();
    expect(textOf(e.root)).toContain("no answer");
    expect(findAll(e.root, "div").filter((d) => d.props.class === "cl-test-warn")).toHaveLength(0);
    e.dispose();

    const ec = mount({
      cluster: { id: "lab-cert", displayName: "Lab Cert", server: "https://lab:6443", authKind: "clientCert", fromKubeconfig: false, primary: false, status: "ok" } as AdminCluster,
      onTest: vi.fn(async (): Promise<ClusterTest> => ({ ok: false, canImpersonate: false }) as unknown as ClusterTest),
      onSave: vi.fn(async () => null),
      onCancel: vi.fn(),
    });
    expect(findAll(ec.root, "span").some((s) => s.props["aria-label"] === "certificate is stored")).toBe(true);
    expect(findAll(ec.root, "span").some((s) => s.props["aria-label"] === "key is stored")).toBe(true);

    findAll(ec.root, "button").find((b) => b.props["aria-label"] === "edit certificate")!.props.onClick();
    findAll(ec.root, "textarea").find((n) => n.props.id === "cl-cert")!.props.onInput({ currentTarget: { value: "NEW-CERT" } });
    findAll(ec.root, "button").find((b) => b.props["aria-label"] === "cancel editing certificate")!.props.onClick();
    expect(findAll(ec.root, "span").some((s) => s.props["aria-label"] === "certificate is stored")).toBe(true);

    findAll(ec.root, "button").find((b) => b.props["aria-label"] === "edit key")!.props.onClick();
    findAll(ec.root, "textarea").find((n) => n.props.id === "cl-key")!.props.onInput({ currentTarget: { value: "NEW-KEY" } });
    findAll(ec.root, "button").find((b) => b.props["aria-label"] === "cancel editing key")!.props.onClick();
    expect(findAll(ec.root, "span").some((s) => s.props["aria-label"] === "key is stored")).toBe(true);
    ec.dispose();
  });
});
