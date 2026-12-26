import { createSignal, type JSX } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  AdminCluster,
  ClusterAIView,
  ClusterDebugTestResult,
  ClusterDebugView,
  ClusterTest,
  MetricsTest,
  MetricsView,
  SettingInfo,
  SizingSwitch,
} from "../api";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { ClusterEditModal, type ClusterEditModalProps } from "./ClusterEditModal";
import type { ClusterEditExtraTab } from "./clusterEdit";
import { ClusterAlertsPanel, type ClusterAlertsPanelHandle } from "../views/alerts/ClusterAlertsPanel";
import { defaultRule, KINDS, type AlertsView } from "../views/alerts/api";

const apiMocks = vi.hoisted(() => ({
  listUsers: vi.fn(async () => ({ users: [{ username: "alice" }, { username: "bob" }] })),
  listGroups: vi.fn(async () => ({ groups: [{ name: "k9w:super-admin" }, { name: "team-a" }] })),
  getNamespaces: vi.fn(async () => ["default", "dev", "prod"]),
  getClusterRbacYaml: vi.fn(async (_c?: string) => "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\n"),
  alertsView: null as AlertsView | null,
  setAlertsEnabled: vi.fn(async (_c: string, _on: boolean) => ({}) as AlertsView),
  putAlertSettings: vi.fn(async (_c: string, _p: unknown) => ({}) as AlertsView["settings"]),
}));

vi.mock("../views/alerts/api", async (orig) => {
  const real = await orig<typeof import("../views/alerts/api")>();
  return {
    ...real,
    getClusterAlerts: async () => structuredClone(apiMocks.alertsView),
    setClusterAlertsEnabled: async (c: string, on: boolean) => apiMocks.setAlertsEnabled(c, on),
    putClusterAlertSettings: async (c: string, p: unknown) => apiMocks.putAlertSettings(c, p),
  };
});

vi.mock("../auth/stepup", () => ({
  withStepUp: async <T>(fn: () => Promise<T>): Promise<T> => fn(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listUsers: () => apiMocks.listUsers(),
  listGroups: () => apiMocks.listGroups(),
  getNamespaces: () => apiMocks.getNamespaces(),
  getClusterRbacYaml: (c?: string) => apiMocks.getClusterRbacYaml(c),
}));

const guardState = vi.hoisted(() => ({ dirtyFn: null as (() => boolean) | null, cancel: null as (() => void) | null }));
vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; danger?: boolean; class?: string; onCancel: () => void; foot?: unknown; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, danger: p.danger, class: p.class, onCancel: p.onCancel };
    return [m, p.foot, p.children];
  },
  useDiscardGuard: (dirty: () => boolean, cancel: () => void) => {
    guardState.dirtyFn = dirty;
    guardState.cancel = cancel;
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
  usePopup: () => () => {},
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

const rbacState = vi.hoisted(() => ({
  props: null as any,
  box: null as any,
  acts: { copy: vi.fn(), download: vi.fn(), applied: vi.fn(async () => {}), ready: () => true, busy: () => false },
}));
vi.mock("./RbacDialog", async (orig) => ({
  ...(await orig<typeof import("./RbacDialog")>()),
  RbacBody: (p: any) => {
    rbacState.props = p;
    void p.cluster;
    void p.stale;
    void p.shared;
    void p.reloadKey;
    void p.focusBox;
    const box = { scrollTop: 0, scrollHeight: 1000, clientHeight: 200, focus: vi.fn() };
    rbacState.box = box;
    p.yamlBoxRef?.(box);
    p.barActs?.(rbacState.acts);
    return createNode("rbac-body");
  },
}));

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

const remoteCluster: AdminCluster = {
  id: "prod",
  displayName: "Production",
  server: "https://prod:6443",
  authKind: "token",
  fromKubeconfig: true,
  primary: false,
  status: "ok",
  mode: "impersonation",
  label: "PROD",
  color: "red",
  rbacStale: false,
  access: [
    { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
    { subject: "group", name: "legacy", role: "custom", namespaces: [] },
    { subject: "user", name: "amy", role: "editor", namespaces: ["dev"] },
  ],
};

const primaryCluster: AdminCluster = {
  id: "default",
  displayName: "Primary",
  server: "https://default:6443",
  primary: true,
  status: "ok",
  mode: "impersonation",
  access: [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }],
};

let focusedNames: ReturnType<typeof vi.fn>[];

beforeEach(() => {
  vi.clearAllMocks();
  selects.length = 0;
  combos.length = 0;
  guardState.dirtyFn = null;
  guardState.cancel = null;
  rbacState.props = null;
  rbacState.box = null;
  focusedNames = [vi.fn(), vi.fn()];
  vi.stubGlobal("document", {
    querySelectorAll: (sel: string) => (sel === ".ac-name" ? focusedNames.map((focus) => ({ focus })) : []),
  });
});

afterEach(() => vi.unstubAllGlobals());

const flush = () => new Promise<void>((r) => setTimeout(r, 0));

function makeProps(overrides: Partial<ClusterEditModalProps> = {}): ClusterEditModalProps {
  return {
    cluster: remoteCluster,
    writable: true,
    onTestCluster: vi.fn(async (): Promise<ClusterTest> => ({ ok: true, version: "v1.31.0", canImpersonate: true, mode: "impersonation", warnings: [] })),
    onSaveGeneral: vi.fn(async () => null),
    onSavePrimary: vi.fn(),
    onSaveAccess: vi.fn(async () => ({ rbacStale: false })),
    onSaveLook: vi.fn(async () => null),
    onLoadMetrics: vi.fn(async (): Promise<MetricsView> => ({
      cluster: "prod",
      source: "default",
      default: { url: "http://prom:9090", authType: "none" },
      writable: true,
    })),
    onSaveMetrics: vi.fn(async () => null),
    onTestMetrics: vi.fn(async () => ({ ok: true, tookMs: 10, version: "2.0", targets: 3, has: { volumes: true, nodeExporter: true, containers: true }, source: "override" })),
    onClearMetrics: vi.fn(async () => null),
    onLoadSizing: vi.fn(async (): Promise<SizingSwitch> => ({ enabled: false, enabledSource: "deployment", deploymentEnabled: false, writable: true })),
    onSaveSizing: vi.fn(async (enabled) => ({ enabled })),
    onLoadAI: vi.fn(async (): Promise<ClusterAIView> => ({
      cluster: "prod",
      mode: "all",
      models: [],
      availableModels: [
        { ref: "claude/claude-sonnet", label: "Sonnet", provider: "claude" },
        { ref: "oai/gpt-4o", label: "GPT-4o", provider: "oai" },
      ],
      aiEnabled: true,
      writable: true,
    })),
    onSaveAI: vi.fn(async (body) => ({
      view: {
        cluster: "prod",
        mode: body.mode,
        models: body.models ?? [],
        availableModels: [
          { ref: "claude/claude-sonnet", label: "Sonnet", provider: "claude" },
          { ref: "oai/gpt-4o", label: "GPT-4o", provider: "oai" },
        ],
        aiEnabled: true,
        writable: true,
      },
    })),
    onLoadDebug: vi.fn(async (): Promise<ClusterDebugView> => ({
      enabled: false,
      nodeEnabled: false,
      nodeNamespace: "default",
      source: "default",
      execEnabled: true,
      globalEnabled: true,
      writable: true,
      canEdit: true,
    })),
    onSaveDebug: vi.fn(async (body) => ({
      view: {
        enabled: body.enabled,
        nodeEnabled: body.nodeEnabled,
        nodeNamespace: body.nodeNamespace || "default",
        source: "web" as const,
        execEnabled: true,
        globalEnabled: true,
        writable: true,
        canEdit: true,
      },
    })),
    onTestDebug: vi.fn(async (ns?: string): Promise<ClusterDebugTestResult> => ({
      cluster: "prod",
      nodeNamespace: ns || "default",
      ok: true,
      checks: [
        { id: "namespace_exists", label: "Namespace exists", status: "ok", message: `namespace "${ns || "default"}" exists` },
        { id: "namespace_protected", label: "Not protected in k9w", status: "ok", message: `namespace "${ns || "default"}" is not protected in k9w` },
        { id: "pod_security", label: "Pod Security Admission", status: "ok", message: "no pod-security.kubernetes.io/enforce label (allows privileged/hostPID node debug pods)" },
        { id: "editor_rbac", label: "Editor RBAC (pods/ephemeralcontainers)", status: "ok", message: "cluster editor identity can create pods/ephemeralcontainers" },
      ],
    })),
    onOpenSetting: vi.fn(),
    onMarkRbacApplied: vi.fn(async () => true),
    onSaved: vi.fn(),
    onFlash: vi.fn(),
    onClose: vi.fn(),
    ...overrides,
  };
}

function mount(overrides: Partial<ClusterEditModalProps> = {}) {
  const props = makeProps(overrides);
  const root = createNode("root");
  const dispose = render(() => createComponent(ClusterEditModal as any, props as any) as any, root);
  const tabs = () => findAll(root, "button").filter((b) => b.props.role === "tab");
  const find = (id: string) => [...findAll(root, "input"), ...findAll(root, "textarea")].find((n) => n.props.id === id);
  /** Entries of a tab's sub-sidebar (General, Alerts). */
  const subnav = () => findAll(root, "li").filter((li) => li.props["data-section"] !== undefined);
  /** Shows a section of the active tab's sub-sidebar. */
  const section = (id: string) => subnav().find((li) => li.props["data-section"] === id)!.props.onClick();
  // A field in a section that is not shown: pick the section that has it, as a user would.
  const byId = (id: string) => {
    const hit = find(id);
    if (hit) return hit;
    const was = subnav().find((li) => li.props["aria-selected"]);
    for (const li of subnav()) {
      li.props.onClick();
      const n = find(id);
      if (n) return n;
    }
    was?.props.onClick();
    return undefined;
  };
  const btn = (label: string) => findAll(root, "button").find((b) => b.props.role !== "tab" && textOf(b).includes(label));
  const wrap = () => findAll(root, "div").find((d) => d.props.class === "ce-wrap")!;
  const fireKey = (key: string, extra: Record<string, unknown> = {}) => {
    const e = {
      key,
      ctrlKey: false,
      metaKey: false,
      altKey: false,
      target: { tagName: "DIV", getAttribute: () => null },
      preventDefault: vi.fn(),
      stopPropagation: vi.fn(),
      ...extra,
    };
    wrap().props.onKeyDown(e);
    return e;
  };
  return { root, props, tabs, byId, btn, wrap, fireKey, section, subnav, dispose };
}

describe("ClusterEditModal: roles, tab switching, dirty marks, and discard", () => {
  it("renders 4 built-in tabs for both super-admin and cluster-admin (Right-sizing & AI folded into General)", async () => {
    const sup = mount({ cluster: remoteCluster });
    expect(sup.tabs().map((t) => textOf(t).replace(/\s+/g, " ").trim())).toEqual([
      "1 General",
      "2 Access",
      "3 Metrics source",
      "4 Debug",
    ]);
    // Footer has ONLY Save and Discard
    expect(sup.btn("Save")).toBeDefined();
    expect(sup.btn("Discard")).toBeDefined();
    expect(sup.btn("Cancel")).toBeUndefined();
    expect(sup.btn("Close")).toBeUndefined();
    expect(sup.btn("Save")!.props.disabled).toBe(true);
    expect(sup.btn("Discard")!.props.disabled).toBe(true);
    sup.dispose();

    const lk = mount({ cluster: remoteCluster, initialTab: "look" });
    expect(lk.tabs()[0]!.props["aria-selected"]).toBe(true);
    expect(lk.byId("lk-label")).toBeDefined();
    lk.dispose();

    const ca = mount({ cluster: remoteCluster, restricted: true, initialTab: "rbac" });
    // Restricted admin cannot see Right-sizing, AI Assistant, or RBAC YAML; falls back to General
    expect(ca.tabs().map((t) => textOf(t).replace(/\s+/g, " ").trim())).toEqual([
      "1 General",
      "2 Access",
      "3 Metrics source",
      "4 Debug",
    ]);
    expect(ca.tabs()[0]!.props["aria-selected"]).toBe(true);
    // Connection fieldset disabled, name enabled, Right-sizing/AI hidden
    expect(findAll(ca.root, "fieldset")[0]!.props.disabled).toBe(true);
    expect(ca.byId("cl-name")!.props.disabled).toBe(false);
    expect(ca.byId("rs-enabled")).toBeUndefined();
    expect(ca.byId("ce-ai-all")).toBeUndefined();
    // Metrics tab is read-only for cluster-admin
    ca.tabs()[2]!.props.onClick();
    await flush();
    expect(textOf(ca.root)).toContain("Only members of k9w:super-admin set or test the metrics source");
    expect(guardState.dirtyFn!()).toBe(false);
    ca.dispose();
  });

  it("switches tabs with number keys 1..n, [/], ArrowLeft/ArrowRight/Home/End on tabs, and respects typing/modifier guards", async () => {
    const m = mount();
    // Number keys 1..3
    m.fireKey("2");
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);
    // Out-of-range digit ignored
    expect(m.fireKey("9").preventDefault).not.toHaveBeenCalled();
    // [ and ] wrap
    m.fireKey("]");
    expect(m.tabs()[2]!.props["aria-selected"]).toBe(true);
    m.fireKey("[");
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);

    // ArrowLeft/ArrowRight/Home/End when focused on a tab
    const tabTarget = { tagName: "BUTTON", getAttribute: (k: string) => (k === "role" ? "tab" : null) };
    m.fireKey("ArrowRight", { target: tabTarget });
    expect(m.tabs()[2]!.props["aria-selected"]).toBe(true);
    m.fireKey("ArrowLeft", { target: tabTarget });
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);
    m.fireKey("End", { target: tabTarget });
    expect(m.tabs()[3]!.props["aria-selected"]).toBe(true);
    m.fireKey("Home", { target: tabTarget });
    expect(m.tabs()[0]!.props["aria-selected"]).toBe(true);

    // Keys ignored when typing in an input, or when Ctrl/Meta/Alt held
    expect(m.fireKey("2", { target: { tagName: "INPUT", type: "text" } }).preventDefault).not.toHaveBeenCalled();
    expect(m.fireKey("2", { ctrlKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(m.fireKey("2", { metaKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(m.fireKey("2", { altKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(m.tabs()[0]!.props["aria-selected"]).toBe(true);

    // Access tab keeps RBAC YAML collapsed by default unless opened or stale; strict scroll guard only fires inside rbacBox
    m.fireKey("2");
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);
    expect(m.btn("RBAC YAML")!.props["aria-expanded"]).toBe(false);
    expect(findAll(m.root, "rbac-body")).toHaveLength(0);
    m.btn("RBAC YAML")!.props.onClick();
    expect(m.btn("RBAC YAML")!.props["aria-expanded"]).toBe(true);
    expect(findAll(m.root, "rbac-body")).toHaveLength(1);
    const eOuter = m.fireKey("G");
    expect(eOuter.preventDefault).not.toHaveBeenCalled();
    expect(rbacState.box.scrollTop).toBe(0);
    const eScroll = m.fireKey("G", { target: rbacState.box });
    expect(eScroll.preventDefault).toHaveBeenCalled();
    expect(rbacState.box.scrollTop).toBe(1000);
    // Copy and Download sit inline in the RBAC header when expanded; Applied only when the manifest is stale
    m.btn("Copy")!.props.onClick();
    m.btn("Download")!.props.onClick();
    expect(rbacState.acts.copy).toHaveBeenCalledTimes(1);
    expect(rbacState.acts.download).toHaveBeenCalledTimes(1);
    expect(m.btn("Applied")).toBeUndefined();

    // Applied on Access/RBAC closes when clean
    rbacState.props.onAppliedDone();
    expect(m.props.onClose).toHaveBeenCalledTimes(1);

    // `?` opens keyboard shortcuts modal on any tab and closes via button or `?`
    expect(findAll(m.root, "div").some((d) => "data-keys-panel" in d.props)).toBe(false);
    m.fireKey("?");
    expect(findAll(m.root, "div").some((d) => "data-keys-panel" in d.props)).toBe(true);
    expect(findAll(m.root, "modal").some((n) => n.props.title === "Cluster edit shortcuts")).toBe(true);
    expect(textOf(m.root)).toContain("KEYBOARD SHORTCUTS");
    m.btn("×")!.props.onClick();
    expect(findAll(m.root, "div").some((d) => "data-keys-panel" in d.props)).toBe(false);
    m.dispose();
  });

  it("tracks dirty * marks and clickable changed-tab pills across General (including Right-sizing & AI), Access, Metrics, and resets all on Discard (d)", async () => {
    const m = mount();
    await flush();
    expect(textOf(m.root)).toContain("no changes");

    // Dirty General + Label & colour + Right-sizing + AI models inside General
    m.byId("cl-name")!.props.onInput({ currentTarget: { value: "Prod EU" } });
    m.byId("lk-label")!.props.onInput({ currentTarget: { value: "EU" } });
    selects.find((s) => s.id === "lk-color")!.onChange("blue");
    m.section("rightsizing");
    expect(textOf(m.root)).toContain("Right-sizing for prod is currently");
    m.byId("rs-enabled")!.props.onChange({ currentTarget: { checked: true } });
    m.byId("ce-ai-selected")!.props.onChange();
    findAll(m.root, "input").find((i) => String(i.props.class ?? "").includes("ce-ai-model-cb"))!.props.onChange({ currentTarget: { checked: true } });
    expect(textOf(m.tabs()[0]!)).toContain("*");
    expect(textOf(m.root)).toContain("1 tab changed");
    expect(guardState.dirtyFn!()).toBe(true);

    // Dirty Access
    m.fireKey("2");
    await flush();
    m.btn("Add entry")!.props.onClick();
    expect(textOf(m.tabs()[1]!)).toContain("*");
    expect(textOf(m.root)).toContain("2 tabs changed");

    // Dirty Metrics
    m.fireKey("3");
    await flush();
    m.byId("ms-url")!.props.onInput({ currentTarget: { value: "http://vm:8428" } });
    expect(textOf(m.tabs()[2]!)).toContain("*");
    expect(textOf(m.root)).toContain("3 tabs changed");

    // Clickable changed-tab pills list every dirty tab and jump to it on click
    const pills = findAll(m.root, "a").filter((a) => String(a.props.class ?? "").includes("ce-dirty-pill"));
    expect(pills.map((p) => textOf(p).trim())).toEqual(["General", "Access", "Metrics source"]);
    pills[1]!.props.onClick({ preventDefault: vi.fn() });
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);

    // RBAC Applied while other tabs are dirty does NOT close modal; callbacks forward cleanly
    m.btn("RBAC YAML")!.props.onClick();
    await rbacState.props.onApplied();
    expect(m.props.onMarkRbacApplied).toHaveBeenCalledTimes(1);
    rbacState.props.onFlash("copied the RBAC manifest");
    expect(m.props.onFlash).toHaveBeenCalledWith("copied the RBAC manifest");
    rbacState.props.onAppliedDone();
    expect(m.props.onClose).not.toHaveBeenCalled();

    // Press `d` -> discards ALL dirty tabs
    m.fireKey("d");
    expect(guardState.dirtyFn!()).toBe(false);
    expect(textOf(m.root)).toContain("no changes");
    for (const tab of m.tabs()) expect(textOf(tab)).not.toContain("*");

    // RBAC Applied when clean closes the modal
    rbacState.props.onAppliedDone();
    expect(m.props.onClose).toHaveBeenCalledTimes(1);

    // `d` and `s` when clean are no-ops
    expect(m.fireKey("d").preventDefault).not.toHaveBeenCalled();
    expect(m.fireKey("s").preventDefault).not.toHaveBeenCalled();
    m.dispose();
  });
});

describe("ClusterEditModal: unified Save, safe order, validation, and partial failure", () => {
  it("validates all dirty tabs before sending any API call and switches to the first invalid tab", async () => {
    const m = mount();
    // Invalid label on General tab
    m.byId("lk-label")!.props.onInput({ currentTarget: { value: "bad!@#" } });
    // Invalid metrics URL on Metrics source (tab 3)
    m.fireKey("3");
    await flush();
    m.byId("ms-url")!.props.onInput({ currentTarget: { value: "ftp://bad" } });
    // Switch to Access tab, then click Save -> should jump back to General (first invalid)
    m.fireKey("2");
    await m.btn("Save")!.props.onClick();

    expect(m.props.onSaveLook).not.toHaveBeenCalled();
    expect(m.props.onSaveMetrics).not.toHaveBeenCalled();
    expect(m.tabs()[0]!.props["aria-selected"]).toBe(true);
    expect(textOf(m.root)).toContain("at most 16");
    m.dispose();
  });

  it("saves ONLY changed tabs in safe order, handles partial failure cleanly, and keeps failed tab edits", async () => {
    const order: string[] = [];
    const m = mount({
      onSaveGeneral: vi.fn(async () => (order.push("general"), null)),
      onSaveLook: vi.fn(async () => (order.push("look"), null)),
      onSaveAccess: vi.fn(async () => (order.push("access"), { error: "server rejected access" })),
      onSaveMetrics: vi.fn(async () => (order.push("metrics"), null)),
      onSaveSizing: vi.fn(async (en) => (order.push("rightsizing"), { enabled: en })),
      onSaveAI: vi.fn(async (body) => (order.push("ai"), { view: { cluster: "prod", mode: body.mode, models: [], availableModels: [], aiEnabled: true, writable: true } })),
    });
    await flush();

    // Change General + Label & colour + Right-sizing + AI (tab 1) and Access (tab 2); leave Metrics clean!
    m.byId("cl-name")!.props.onInput({ currentTarget: { value: "Prod Updated" } });
    m.byId("lk-label")!.props.onInput({ currentTarget: { value: "NEW" } });
    m.byId("rs-enabled")!.props.onChange({ currentTarget: { checked: true } });
    m.byId("ce-ai-off")!.props.onChange();

    m.fireKey("2");
    await flush();
    m.btn("Add entry")!.props.onClick();
    combos.filter((c) => c["aria-label"] === "row 4 name").at(-1)!.onInput("bob");
    combos.filter((c) => c["aria-label"] === "row 4 add namespace").at(-1)!.onInput("dev,");

    // Trigger Save via `s` key
    m.fireKey("s");
    await flush();

    // Only changed tabs/sections called, in safe order (Metrics NOT called)
    expect(order).toEqual(["general", "look", "rightsizing", "ai", "access"]);
    expect(m.props.onSaveMetrics).not.toHaveBeenCalled();

    // Modal stays open on the failed tab (Access), showing its error and partial-save report
    expect(m.props.onClose).not.toHaveBeenCalled();
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);
    expect(textOf(m.root)).toContain("server rejected access");
    expect(textOf(m.root)).toContain("Saved: General, Label & colour, Right-sizing, AI Assistant. Failed: Access");

    // Already-saved tabs are now clean; only Access remains dirty!
    expect(textOf(m.tabs()[0]!)).not.toContain("*");
    expect(textOf(m.tabs()[1]!)).toContain("*");
    expect(m.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ allDone: false, saved: ["general", "look", "rightsizing", "ai"] }));

    // Retry Save with Access now succeeding and becoming rbacStale -> stays on Access with RBAC stale <Applied> button
    (m.props.onSaveAccess as ReturnType<typeof vi.fn>).mockResolvedValueOnce({ rbacStale: true });
    await m.btn("Save")!.props.onClick();
    expect(m.props.onSaveGeneral).toHaveBeenCalledTimes(1); // not re-sent!
    expect(m.props.onSaveAccess).toHaveBeenCalledTimes(2);
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);
    expect(rbacState.props.stale).toBe(true);
    m.btn("Applied")!.props.onClick();
    expect(rbacState.acts.applied).toHaveBeenCalledTimes(1);
    m.dispose();
  });

  it("handles stepup_required abort, unreachable General error without Save anyway, and promoted links handoff", async () => {
    // 1. Step-up cancellation aborts remaining tabs immediately
    const m1 = mount({
      onSaveGeneral: vi.fn(async () => ({ text: "cancelled: saving needs a two-factor verification" })),
    });
    m1.byId("cl-name")!.props.onInput({ currentTarget: { value: "Changed" } });
    m1.byId("lk-label")!.props.onInput({ currentTarget: { value: "LBL" } });
    await m1.btn("Save")!.props.onClick();
    expect(m1.props.onSaveLook).not.toHaveBeenCalled();
    m1.dispose();

    // 2. Unreachable remote General shows test failure and does NOT offer <Save anyway>; retrying Save passes force=false
    const m2 = mount({
      onSaveGeneral: vi
        .fn()
        .mockResolvedValueOnce({ text: "unreachable", test: { ok: false, canImpersonate: false, warnings: [], error: "dial timeout" } })
        .mockResolvedValueOnce({ field: "kubeconfig", text: "bad host" })
        .mockResolvedValueOnce(null),
    });
    m2.byId("cl-name")!.props.onInput({ currentTarget: { value: "Prod2" } });
    await m2.btn("Save")!.props.onClick();
    expect(textOf(m2.root)).toContain("dial timeout");
    expect(m2.btn("Save anyway")).toBeUndefined();

    await m2.btn("Save")!.props.onClick();
    expect(m2.props.onSaveGeneral).toHaveBeenLastCalledWith(expect.anything(), false);
    expect(textOf(m2.root)).toContain("bad host");

    // Submitting the form directly (e.g. Enter in an input) must NOT commit all dirty tabs; clicking Save commits and closes
    await findAll(m2.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(m2.props.onClose).toHaveBeenCalledTimes(0);
    await m2.btn("Save")!.props.onClick();
    expect(m2.props.onClose).toHaveBeenCalledTimes(1);
    m2.dispose();

    // 3. Access save with promoted links closes modal and forwards promoted links
    const links = [{ username: "bob", link: "https://k9w/setup/1", expiresAt: "2026-12-06T00:00:00Z" }];
    const m3 = mount({
      initialTab: "access",
      onSaveAccess: vi.fn(async () => ({ rbacStale: true, promoted: links })),
    });
    await flush();
    findAll(m3.root, "button").find((b) => b.props["aria-label"] === "remove row 2")!.props.onClick();
    await m3.btn("Save")!.props.onClick();
    expect(m3.props.onClose).toHaveBeenCalledTimes(1);
    expect(m3.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ allDone: true, promoted: links, rbacStale: true }));
    m3.dispose();
  });

  it("handles primary cluster General modes (editable, settingsLoading, managed, restricted) and saves primary LAST", async () => {
    const kc: SettingInfo = { key: "kubeconfig", group: "network", kind: "string", value: "/etc/kc", default: "", source: "env", confirm: false, help: "" };
    const ctx: SettingInfo = { key: "context", group: "network", kind: "string", value: "ctx1", default: "", source: "flag", confirm: false, help: "" };

    // 1. Primary editable + Label & colour: if Label fails, Primary does NOT restart; when Label succeeds, Primary runs last
    const order: string[] = [];
    const m = mount({
      cluster: primaryCluster,
      kubeconfig: kc,
      context: ctx,
      onSaveLook: vi.fn().mockImplementationOnce(async () => "look failed").mockImplementationOnce(async () => (order.push("look"), null)),
      onSavePrimary: vi.fn(() => order.push("primary")),
    });
    expect(textOf(m.root)).toContain("from the environment");
    expect(textOf(m.root)).toContain("from a flag");

    // Test connection on primary passes null when clean, and disables while dirty
    expect(m.btn("Test connection")!.props.disabled).toBeFalsy();
    await m.btn("Test connection")!.props.onClick();
    expect(m.props.onTestCluster).toHaveBeenCalledWith(null);

    // Empty kubeconfig disables Test connection and fails validation on Save
    m.byId("pc-kubeconfig")!.props.onInput({ currentTarget: { value: "   " } });
    expect(m.btn("Test connection")!.props.disabled).toBe(true);
    await m.btn("Save")!.props.onClick();
    expect(textOf(m.root)).toContain("the kubeconfig path is required");
    expect(m.props.onSavePrimary).not.toHaveBeenCalled();

    // Valid primary + dirty Label (fails first -> primary skipped!)
    m.byId("pc-kubeconfig")!.props.onInput({ currentTarget: { value: "/new/kc" } });
    m.byId("pc-context")!.props.onInput({ currentTarget: { value: "ctx2" } });
    m.byId("lk-label")!.props.onInput({ currentTarget: { value: "MAIN" } });
    m.section("connection");
    expect(m.btn("Test connection")!.props.disabled).toBe(true);
    await m.btn("Save")!.props.onClick();
    expect(m.props.onSavePrimary).not.toHaveBeenCalled();

    // Retry: Label succeeds FIRST, then Primary runs LAST
    await m.btn("Save")!.props.onClick();
    expect(order).toEqual(["look", "primary"]);
    expect(m.props.onSavePrimary).toHaveBeenCalledWith({ kubeconfig: "/new/kc", context: "ctx2" });
    m.dispose();

    // 2. Managed primary (with and without kubeconfig/context)
    const mMan1 = mount({ cluster: primaryCluster, managed: true });
    expect(textOf(mMan1.root)).toContain("in-cluster service account");
    mMan1.dispose();

    const mMan2 = mount({ cluster: primaryCluster, managed: true, kubeconfig: { ...kc, source: "default" }, context: { ...ctx, source: "web" } });
    expect(textOf(mMan2.root)).toContain("kubeconfig /etc/kc, context ctx1.");
    mMan2.dispose();

    // 3. settingsLoading -> shows loading message
    const mLoad = mount({ cluster: primaryCluster, settingsLoading: true });
    expect(textOf(mLoad.root)).toContain("Loading the settings");
    mLoad.dispose();

    // 4. Restricted cluster-admin on primary -> read-only primary info + Test connection still works
    const mCa = mount({ cluster: primaryCluster, restricted: true });
    expect(textOf(mCa.root)).toContain("Only members of k9w:super-admin");
    await mCa.btn("Test connection")!.props.onClick();
    expect(mCa.props.onTestCluster).toHaveBeenCalledWith(null);
    mCa.dispose();
  });
});

describe("ClusterEditModal: per-tab controls (General credentials, Access shared ceiling, Metrics, Right-sizing, Extra tab)", () => {
  it("exercises remote General auth modes, kubeconfig context parsing, insecure warning, and Test connection errors/results", async () => {
    const m = mount();
    const radios = () => findAll(m.root, "input").filter((i) => i.props.name === "cl-mode");

    // Kubeconfig starts masked when already stored; click Edit (and test Cancel) before editing
    expect(textOf(m.root)).toContain("••••••••••••");
    expect(m.byId("cl-kc")).toBeUndefined();
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "edit kubeconfig")!.props.onClick();
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "cancel editing kubeconfig")!.props.onClick();
    expect(m.byId("cl-kc")).toBeUndefined();
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "edit kubeconfig")!.props.onClick();

    // Kubeconfig paste: unparseable -> manual input, 2 contexts -> Select, 1 context -> auto-pick
    m.byId("cl-kc")!.props.onInput({ currentTarget: { value: "not: [valid" } });
    expect(textOf(m.root)).toContain("could not be read here");
    m.byId("cl-ctx")!.props.onInput({ currentTarget: { value: "manual" } });

    m.byId("cl-kc")!.props.onInput({ currentTarget: { value: VALID_KC } });
    expect(textOf(m.root)).toContain("2 contexts in the paste");
    selects.filter((s) => s.id === "cl-ctx").at(-1)!.onChange("ctx-a");

    m.byId("cl-kc")!.props.onInput({ currentTarget: { value: ONE_CTX_KC } });
    expect(textOf(m.root)).toContain("1 context in the paste");

    // Token mode + endpoint changed validation
    radios()[1]!.props.onChange();
    m.byId("cl-server")!.props.onInput({ currentTarget: { value: "https://other:6443" } });
    // Test connection fails local validation because token empty
    await m.btn("Test connection")!.props.onClick();
    expect(m.props.onTestCluster).not.toHaveBeenCalled();
    expect(textOf(m.root)).toContain("enter the token again");

    // Save also catches General validation error
    await m.btn("Save")!.props.onClick();
    expect(m.props.onSaveGeneral).not.toHaveBeenCalled();

    m.byId("cl-ca")!.props.onInput({ currentTarget: { value: "CA" } });
    m.byId("cl-token")!.props.onInput({ currentTarget: { value: "tok" } });

    // Test connection: field error, general error, shared ceiling ok, non-shared canImpersonate=false, failed no-error
    (m.props.onTestCluster as ReturnType<typeof vi.fn>)
      .mockRejectedValueOnce(new Error("400 server: bad url"))
      .mockRejectedValueOnce(new Error("500 boom"))
      .mockResolvedValueOnce({
        ok: true,
        canImpersonate: false,
        mode: "shared",
        ceiling: { known: true, identity: "sa:k9w", wide: "viewer", listed: true, namespaces: [], hidden: 0 },
        warnings: ["warn1"],
      })
      .mockResolvedValueOnce({ ok: true, canImpersonate: false, warnings: [] })
      .mockResolvedValueOnce({ ok: false, canImpersonate: false });

    await m.btn("Test connection")!.props.onClick();
    expect(textOf(m.root)).toContain("bad url");
    await m.btn("Test connection")!.props.onClick();
    expect(textOf(m.root)).toContain("boom");
    await m.btn("Test connection")!.props.onClick();
    expect(textOf(m.root)).toContain("sa:k9w");
    expect(textOf(m.root)).toContain("warn1");
    await m.btn("Test connection")!.props.onClick();
    expect(textOf(m.root)).toContain("NO");
    await m.btn("Test connection")!.props.onClick();
    expect(textOf(m.root)).toContain("no answer");

    // Client cert mode + insecure checkbox warning
    radios()[2]!.props.onChange();
    m.byId("cl-cert")!.props.onInput({ currentTarget: { value: "CERT" } });
    m.byId("cl-key")!.props.onInput({ currentTarget: { value: "KEY" } });
    const insecureBox = findAll(m.root, "input").find((i) => i.props.type === "checkbox")!;
    insecureBox.props.onChange({ currentTarget: { checked: true } });
    expect(textOf(m.root)).toContain("Warning: traffic and the credentials above");

    m.dispose();
  });

  it("exercises Access tab: shared identity ceiling, chips, comma/Enter/Backspace, scope toggle, restricted refusal, and API hint errors", async () => {
    apiMocks.listUsers.mockRejectedValueOnce(new Error("fail"));
    apiMocks.listGroups.mockRejectedValueOnce(new Error("fail"));
    apiMocks.getNamespaces.mockRejectedValueOnce(new Error("fail"));

    // 1. Shared identity with known ceiling + exceeding row
    const sharedCluster: AdminCluster = {
      ...remoteCluster,
      mode: "shared",
      ceiling: { known: true, identity: "sa:ro", wide: "none", listed: true, namespaces: [{ name: "dev", max: "viewer" }], hidden: 1 },
      access: [
        { subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] },
        { subject: "user", name: "", role: "editor", namespaces: ["dev"] },
      ],
    };
    const m = mount({ cluster: sharedCluster, initialTab: "access" });
    await flush();
    expect(textOf(m.root)).toContain("sa:ro");
    expect(textOf(m.root)).toContain("Exceeds the kubeconfig's rights");
    expect(textOf(m.root)).toContain("row 2 (?, editor)");

    // Existing rows start in view mode until <Edit> is clicked
    expect(combos).toHaveLength(0);
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "edit row 2")!.props.onClick();
    expect(combos.some((c) => c["aria-label"] === "row 2 name")).toBe(true);
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "done editing row 2")!.props.onClick();
    expect(findAll(m.root, "button").some((b) => b.props["aria-label"] === "done editing row 2")).toBe(false);

    // Remove row 2, add row 2 with editor in dev (above ceiling -> refused before save)
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "remove row 2")!.props.onClick();
    m.btn("Add entry")!.props.onClick();
    await flush();
    expect(focusedNames[1]).toHaveBeenCalled();

    const subj2 = selects.filter((s) => s["aria-label"] === "row 2 subject").at(-1)!;
    const name2 = combos.filter((c) => c["aria-label"] === "row 2 name").at(-1)!;
    const role2 = selects.filter((s) => s["aria-label"] === "row 2 role").at(-1)!;
    const ns2 = combos.filter((c) => c["aria-label"] === "row 2 add namespace").at(-1)!;

    subj2.onChange("group");
    subj2.onChange("user");
    name2.onInput("dana");
    name2.onPick("dana");

    // Scope toggle none -> all -> none
    const scopeBtn = findAll(m.root, "button").find((b) => String(b.props["aria-label"] ?? "").startsWith("row 2 scope"))!;
    scopeBtn.props.onClick();
    expect(textOf(m.root)).toContain("All namespaces (except system namespaces while protect.systemNamespaces is on)");
    scopeBtn.props.onClick();

    // Namespace chips: invalid comma, valid comma, duplicate, Enter, onPick, onChange, Backspace, chip x
    ns2.onInput("BAD_NS,");
    expect(textOf(m.root)).toContain('namespace "BAD_NS"');
    ns2.onInput("dev,");
    ns2.onInput("dev,");
    ns2.onInput("qa");
    ns2.onKeyDown({ key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    ns2.onPick("stage");
    ns2.onChange();
    ns2.onKeyDown({ key: "Backspace" });
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "remove namespace qa")!.props.onClick();

    // Switch role to cluster-admin then editor (above viewer ceiling in dev!)
    role2.onChange("cluster-admin");
    expect(textOf(m.root)).toContain("k9w cluster admin:");
    role2.onChange("editor");
    ns2.onInput("dev,");
    await m.btn("Save")!.props.onClick();
    expect(m.props.onSaveAccess).not.toHaveBeenCalled();
    expect(textOf(m.root)).toContain("above what the kubeconfig can back");
    m.dispose();

    // 2. Shared identity with unknown ceiling (with and without error) + empty row tableProblem
    const unk = mount({
      cluster: { ...remoteCluster, mode: "shared", ceiling: { known: false, wide: "none", listed: false, namespaces: [], hidden: 0, error: "probe err" } },
      initialTab: "access",
    });
    expect(textOf(unk.root)).toContain("probe err");
    unk.btn("Add entry")!.props.onClick();
    await unk.btn("Save")!.props.onClick();
    expect(textOf(unk.root)).toContain("a name is required");
    unk.dispose();

    // 3. Restricted admin attempting cluster-admin row triggers refused()
    const rest = mount({ cluster: remoteCluster, restricted: true, initialTab: "access" });
    rest.btn("Add entry")!.props.onClick();
    combos.filter((c) => c["aria-label"] === "row 4 name").at(-1)!.onInput("carol");
    selects.filter((s) => s["aria-label"] === "row 4 role").at(-1)!.onChange("cluster-admin");
    await rest.btn("Save")!.props.onClick();
    expect(rest.props.onSaveAccess).not.toHaveBeenCalled();
    expect(textOf(rest.root)).toContain("only user rows with viewer or editor in listed namespaces");
    rest.dispose();
  });

  it("exercises Metrics tab (fields, Test, Remove/Undo, save, clear, errors) and Right-sizing tab (load/save errors, read-only)", async () => {
    // 1. Metrics override: edit every field, Test (ok, Error, non-Error), Save (error + ok), Remove + Undo + Clear (error + ok)
    const m = mount({
      initialTab: "metrics",
      onLoadMetrics: vi.fn(async (): Promise<MetricsView> => ({
        cluster: "prod",
        source: "override",
        override: { kind: "prometheus", url: "http://prom:9090", authType: "bearer", secret: "set", insecureSkipTLSVerify: false, timeout: "10s" },
        writable: true,
      })),
    });
    await flush();
    expect(textOf(m.root)).toContain("••••••••••••");
    expect(m.byId("ms-secret")).toBeUndefined();
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "edit metrics secret")!.props.onClick();
    expect(m.byId("ms-secret")!.props.placeholder).toBe("set: leave empty to keep it");
    m.byId("ms-secret")!.props.onInput({ currentTarget: { value: "tmp" } });
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "cancel editing metrics secret")!.props.onClick();
    expect(m.byId("ms-secret")).toBeUndefined();
    findAll(m.root, "button").find((b) => b.props["aria-label"] === "edit metrics secret")!.props.onClick();

    expect(selects.find((s) => s.id === "ms-kind")).toBeUndefined();
    expect(m.byId("ms-tenant")).toBeUndefined();
    m.byId("ms-url")!.props.onInput({ currentTarget: { value: "https://vm:8481/select/42:1/prometheus" } });
    m.byId("ms-filter")!.props.onInput({ currentTarget: { value: 'cluster="prod"' } });
    selects.find((s) => s.id === "ms-auth")!.onChange("basic");
    m.byId("ms-user")!.props.onInput({ currentTarget: { value: "u" } });
    m.byId("ms-secret")!.props.onInput({ currentTarget: { value: "p" } });
    m.byId("ms-ca")!.props.onInput({ currentTarget: { value: "PEM" } });
    m.byId("ms-timeout")!.props.onInput({ currentTarget: { value: "15s" } });
    m.byId("ms-insecure")!.props.onChange({ currentTarget: { checked: true } });
    expect(textOf(m.root)).toContain("Warning: the answers and the credential");

    // Test ok, Error, non-Error
    // The results are one-shot messages: they go to the toast, not into the form.
    await m.btn("Test")!.props.onClick();
    expect(m.props.onFlash).toHaveBeenLastCalledWith(expect.stringMatching(/^metrics source ok \(version 2\.0, .*10 ms\): everything k9w reads is there$/), "ok");
    expect(textOf(m.root)).not.toContain("everything k9w reads");
    (m.props.onTestMetrics as ReturnType<typeof vi.fn>).mockRejectedValueOnce(new Error("429 slow down")).mockRejectedValueOnce("raw");
    await m.btn("Test")!.props.onClick();
    expect(m.props.onFlash).toHaveBeenLastCalledWith("metrics source test failed: slow down", "err");
    expect(textOf(m.root)).not.toContain("slow down");
    await m.btn("Test")!.props.onClick();
    expect(m.props.onFlash).toHaveBeenLastCalledWith("metrics source test failed: no answer", "err");

    // Save error then success; editing URL resets verified test and blocks Save if unreachable
    (m.props.onSaveMetrics as ReturnType<typeof vi.fn>).mockResolvedValueOnce("bad upstream").mockResolvedValueOnce(null);
    await m.btn("Save")!.props.onClick();
    expect(textOf(m.root)).toContain("bad upstream");
    await m.btn("Save")!.props.onClick();
    expect(m.props.onSaveMetrics).toHaveBeenCalledTimes(2);

    m.byId("ms-url")!.props.onInput({ currentTarget: { value: "https://vm-bad:8481" } });
    m.byId("ms-secret")!.props.onInput({ currentTarget: { value: "p2" } });
    (m.props.onTestMetrics as ReturnType<typeof vi.fn>).mockResolvedValueOnce({
      ok: false,
      error: "dial tcp: refused",
      tookMs: 3,
      targets: 0,
      has: { volumes: false, nodeExporter: false, containers: false },
      source: "override",
    });
    await m.btn("Save")!.props.onClick();
    expect(m.props.onFlash).toHaveBeenLastCalledWith("metrics source failed: dial tcp: refused", "err");
    expect(textOf(m.root)).toContain("Metrics source connection test failed");
    expect(m.props.onSaveMetrics).toHaveBeenCalledTimes(2);

    // Staged Remove -> Undo -> Remove -> Save (clear error then clear ok)
    m.btn("Remove")!.props.onClick();
    expect(textOf(m.root)).toContain("will be removed when you Save");
    m.btn("Undo remove")!.props.onClick();
    expect(textOf(m.root)).not.toContain("will be removed when you Save");

    // Save the edited override cleanly first (stays closed after)
    await m.btn("Save")!.props.onClick();
    expect(m.props.onSaveMetrics).toHaveBeenCalledTimes(3);
    m.dispose();

    // Clear flow
    const mClr = mount({
      initialTab: "metrics",
      onLoadMetrics: vi.fn(async (): Promise<MetricsView> => ({
        cluster: "prod",
        source: "override",
        override: { kind: "prometheus", url: "http://prom:9090", authType: "none", insecureSkipTLSVerify: false },
        writable: true,
      })),
      onClearMetrics: vi.fn().mockResolvedValueOnce("clear failed").mockResolvedValueOnce(null),
    });
    await flush();
    mClr.btn("Remove")!.props.onClick();
    await mClr.btn("Save")!.props.onClick();
    expect(textOf(mClr.root)).toContain("clear failed");
    await mClr.btn("Save")!.props.onClick();
    expect(mClr.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ metricsCleared: true }));
    mClr.dispose();

    // Metrics load error (Error & non-Error) + Test local validation error
    const mErr = mount({ initialTab: "metrics", onLoadMetrics: vi.fn().mockRejectedValue(new Error("503 down")) });
    await flush();
    expect(textOf(mErr.root)).toContain("down");
    mErr.dispose();

    const mErr2 = mount({ initialTab: "metrics", onLoadMetrics: vi.fn().mockRejectedValue("oops") });
    await flush();
    expect(textOf(mErr2.root)).toContain("cannot read the source");
    mErr2.dispose();

    // Right-sizing: load error (Error & non-Error), read-only store, and save error
    const rErr = mount({ initialTab: "rightsizing", onLoadSizing: vi.fn().mockRejectedValue(new Error("500 nope")) });
    await flush();
    expect(textOf(rErr.root)).toContain("nope");
    rErr.dispose();

    const rErr2 = mount({ initialTab: "rightsizing", onLoadSizing: vi.fn().mockRejectedValue("raw") });
    await flush();
    expect(textOf(rErr2.root)).toContain("cannot read right-sizing settings");
    rErr2.dispose();

    const rRo = mount({
      initialTab: "rightsizing",
      writable: false,
      storeProblem: "disk full",
      onLoadSizing: vi.fn(async () => ({ enabled: true, enabledSource: "web" as const, deploymentEnabled: false, writable: false })),
    });
    await flush();
    expect(textOf(rRo.root)).toContain("Read-only: disk full");
    expect(textOf(rRo.root)).toContain("right-sizing cannot be switched here");
    expect(rRo.byId("rs-enabled")!.props.disabled).toBe(true);
    rRo.dispose();

    const rSaveErr = mount({
      initialTab: "rightsizing",
      onSaveSizing: vi.fn(async () => ({ error: "cannot write sizing" })),
    });
    await flush();
    rSaveErr.byId("rs-enabled")!.props.onChange({ currentTarget: { checked: true } });
    await rSaveErr.btn("Save")!.props.onClick();
    expect(textOf(rSaveErr.root)).toContain("cannot write sizing");
    rSaveErr.dispose();

    // AI Assistant models folded into General: empty-selected validation, All/None, load/save errors & success
    const aiErrLoad = mount({ initialTab: "ai", onLoadAI: vi.fn().mockRejectedValue(new Error("500 ai fail")) });
    await flush();
    expect(aiErrLoad.tabs()[0]!.props["aria-selected"]).toBe(true);
    expect(textOf(aiErrLoad.root)).toContain("ai fail");
    aiErrLoad.dispose();

    const aiM = mount({
      initialTab: "general",
      onSaveAI: vi.fn().mockResolvedValueOnce({ error: "ai save rejected" }).mockResolvedValueOnce({ view: { cluster: "prod", mode: "selected", models: ["claude/claude-sonnet", "oai/gpt-4o"], availableModels: [], aiEnabled: true, writable: true } }),
    });
    await flush();
    aiM.byId("ce-ai-selected")!.props.onChange();
    await aiM.btn("Save")!.props.onClick();
    expect(textOf(aiM.root)).toContain("select at least one model");
    aiM.btn("All")!.props.onClick();
    await aiM.btn("Save")!.props.onClick();
    expect(textOf(aiM.root)).toContain("ai save rejected");
    await aiM.btn("Save")!.props.onClick();
    expect(aiM.props.onSaveAI).toHaveBeenLastCalledWith({ mode: "selected", models: ["claude/claude-sonnet", "oai/gpt-4o"] });
    expect(aiM.props.onClose).toHaveBeenCalledTimes(1);
    aiM.dispose();
  });

  it("supports pluggable extra tabs (Alerts slot): render, dirty mark, validate, save error, save success, and discard", async () => {
    const [val, setVal] = createSignal("init");
    const saveFn = vi.fn().mockResolvedValueOnce("alerts save failed").mockResolvedValueOnce(null);
    const validateFn = vi.fn().mockReturnValueOnce("alerts invalid").mockReturnValue(null);
    const alertsTab: ClusterEditExtraTab = {
      id: "alerts",
      label: "Alerts",
      dirty: () => val() !== "init",
      validate: validateFn,
      save: saveFn,
      discard: () => setVal("init"),
      render: () => createNode("alerts-panel") as unknown as JSX.Element,
    };

    const m = mount({ extraTabs: [alertsTab], initialTab: "alerts" });
    expect(m.tabs().map((t) => textOf(t).trim())).toContain("5 Alerts");

    setVal("changed");
    expect(textOf(m.tabs()[4]!)).toContain("*");

    // Validate blocks save
    await m.btn("Save")!.props.onClick();
    expect(textOf(m.root)).toContain("alerts invalid");
    expect(saveFn).not.toHaveBeenCalled();

    // Save error keeps modal open
    await m.btn("Save")!.props.onClick();
    expect(textOf(m.root)).toContain("alerts save failed");

    // Save success closes modal
    await m.btn("Save")!.props.onClick();
    expect(m.props.onClose).toHaveBeenCalledTimes(1);

    // Discard calls extra tab discard
    setVal("again");
    m.btn("Discard")!.props.onClick();
    expect(val()).toBe("init");
    m.dispose();
  });

  it("covers lazy extra-tab mount, discard guard close, clean s/d keys, concurrent tests, and invalid metrics test", async () => {
    const alertsTab: ClusterEditExtraTab = {
      id: "alerts",
      label: "Alerts",
      dirty: () => false,
      render: () => createNode("alerts-panel") as unknown as JSX.Element,
    };
    let resolveClusterTest!: (v: ClusterTest) => void;
    let resolveMetricsTest!: (v: MetricsTest) => void;
    const m = mount({
      extraTabs: [alertsTab],
      initialTab: "general",
      onTestCluster: vi.fn(() => new Promise<ClusterTest>((r) => (resolveClusterTest = r))),
      onLoadMetrics: vi.fn(async (): Promise<MetricsView> => ({
        cluster: "prod",
        source: "none",
        writable: true,
      })),
      onTestMetrics: vi.fn(() => new Promise<MetricsTest>((r) => (resolveMetricsTest = r))),
    });

    // Clean s / d keys are safe no-ops
    const rootDiv = findAll(m.root, "div").find((d) => typeof d.props.onKeyDown === "function")!;
    rootDiv.props.onKeyDown({ key: "s", target: rootDiv, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    rootDiv.props.onKeyDown({ key: "d", target: rootDiv, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(m.props.onSaveGeneral).not.toHaveBeenCalled();

    // Concurrent Test connection clicks ignore the second call while testing is in flight
    const testBtn = m.btn("Test connection")!;
    const p1 = testBtn.props.onClick();
    const p2 = testBtn.props.onClick();
    expect(m.props.onTestCluster).toHaveBeenCalledTimes(1);
    resolveClusterTest({ ok: true, version: "v1.31.0", mode: "impersonation", canImpersonate: true, warnings: [] });
    await Promise.all([p1, p2]);

    // Switching to an initially unvisited extra tab marks it visited and renders it
    m.tabs()[4]!.props.onClick();
    expect(findAll(m.root, "alerts-panel")).toHaveLength(1);

    // Metrics tab: Test with empty URL shows validation problem; concurrent Test ignores second click
    m.tabs()[2]!.props.onClick();
    await flush();
    await m.btn("Test")!.props.onClick();
    expect(m.props.onTestMetrics).not.toHaveBeenCalled();
    m.byId("ms-url")!.props.onInput({ currentTarget: { value: "https://prom:9090" } });
    const metricsTestBtn = m.btn("Test")!;
    const mp1 = metricsTestBtn.props.onClick();
    const mp2 = metricsTestBtn.props.onClick();
    expect(m.props.onTestMetrics).toHaveBeenCalledTimes(1);
    resolveMetricsTest({ ok: true, version: "2.0", tookMs: 5, targets: 1, has: { volumes: true, nodeExporter: true, containers: true }, source: "prometheus" });
    await Promise.all([mp1, mp2]);

    // Discard guard invokes props.onClose
    guardState.cancel!();
    expect(m.props.onClose).toHaveBeenCalledTimes(1);
    m.dispose();
  });

  it("makes General, Label & colour, and Access read-only for config-managed clusters while keeping Test, RBAC YAML, and Metrics active", async () => {
    const m = mount({
      cluster: { ...remoteCluster, managed: true },
      onLoadMetrics: vi.fn(async (): Promise<MetricsView> => ({
        cluster: "prod",
        source: "none",
        writable: true,
      })),
      onTestMetrics: vi.fn(async (): Promise<MetricsTest> => ({
        ok: true,
        source: "prometheus",
        version: "2.50.0",
        tookMs: 5,
        targets: 1,
        has: { volumes: true, nodeExporter: true, containers: true },
      })),
    });

    // Title and callout note explain config-managed read-only scope
    expect(findAll(m.root, "modal")[0]!.props.title).toBe("Edit cluster prod (config)");
    expect(textOf(m.root)).toContain("Managed by --clusters-config (Helm clusters.remote)");
    expect(m.byId("cl-name")!.props.disabled).toBe(true);
    expect(m.byId("lk-label")!.props.disabled).toBe(true);
    m.section("connection");
    expect(findAll(m.root, "fieldset").some((f) => f.props.disabled === true)).toBe(true);

    // Editing disabled inputs cannot mark general dirty
    m.byId("lk-label")!.props.onInput({ currentTarget: { value: "NEW" } });
    expect(textOf(m.tabs()[0]!)).not.toContain("*");

    // Connection test works with null (stored credentials)
    m.section("connection");
    await m.btn("Test connection")!.props.onClick();
    expect(m.props.onTestCluster).toHaveBeenCalledWith(null);

    // Access tab has Add entry disabled, no per-row <Edit> buttons, and RBAC YAML collapsed until opened
    m.tabs()[1]!.props.onClick();
    expect(m.btn("Add entry")!.props.disabled).toBe(true);
    expect(m.btn("Edit")).toBeUndefined();
    expect(m.btn("RBAC YAML")!.props["aria-expanded"]).toBe(false);
    expect(findAll(m.root, "rbac-body")).toHaveLength(0);
    m.btn("RBAC YAML")!.props.onClick();
    expect(m.btn("RBAC YAML")!.props["aria-expanded"]).toBe(true);
    expect(findAll(m.root, "rbac-body")).toHaveLength(1);
    expect(m.btn("Copy")).toBeDefined();
    expect(m.btn("Download")).toBeDefined();
    expect(m.btn("Applied")).toBeUndefined();

    // Metrics source tab remains editable and saves cleanly
    m.tabs()[2]!.props.onClick();
    await flush();
    m.byId("ms-url")!.props.onInput({ currentTarget: { value: "https://prom.example.com:9090" } });
    await m.btn("Save")!.props.onClick();
    expect(m.props.onTestMetrics).toHaveBeenCalledTimes(1);
    expect(m.props.onSaveMetrics).toHaveBeenCalledTimes(1);
    m.dispose();

    // When stale, RBAC YAML auto-opens on Access, while <Applied> stays hidden for config-managed clusters
    const mStale = mount({
      cluster: { ...remoteCluster, managed: true, rbacStale: true },
      initialTab: "access",
    });
    expect(mStale.btn("RBAC YAML")!.props["aria-expanded"]).toBe(true);
    expect(findAll(mStale.root, "rbac-body")).toHaveLength(1);
    expect(mStale.btn("Applied")).toBeUndefined();
    mStale.dispose();
  });

  it("covers initialTab rbac mount/collapse, access row remove shifting editing indices, masked General credentials cancel, and multi-tab step-up abort", async () => {
    // 1. initialTab="rbac" opens RBAC YAML on mount, collapsing clears box; acRemove shifts editing indices above and keeps below.
    const mRbac = mount({ initialTab: "rbac" });
    await flush();
    expect(mRbac.btn("RBAC YAML")!.props["aria-expanded"]).toBe(true);
    expect(findAll(mRbac.root, "rbac-body")).toHaveLength(1);
    mRbac.btn("RBAC YAML")!.props.onClick();
    expect(mRbac.btn("RBAC YAML")!.props["aria-expanded"]).toBe(false);
    expect(findAll(mRbac.root, "rbac-body")).toHaveLength(0);

    // Access rows: [0]=k9w:super-admin, [1]=legacy, [2]=amy. Edit [1], Add [3], then Remove [2] -> [1] kept (< 2), [3] shifted to [2] (> 2).
    findAll(mRbac.root, "button").find((b) => b.props["aria-label"] === "edit row 2")!.props.onClick();
    mRbac.btn("Add entry")!.props.onClick();
    findAll(mRbac.root, "button").find((b) => b.props["aria-label"] === "remove row 3")!.props.onClick();
    expect(findAll(mRbac.root, "button").filter((b) => b.props.class === "btn ac-done")).toHaveLength(2);
    mRbac.dispose();

    // 2. Masked token in General tab (fromKubeconfig=false): Edit -> Cancel restores mask.
    const tokCluster: AdminCluster = { ...remoteCluster, fromKubeconfig: false, authKind: "token" };
    const mTok = mount({ cluster: tokCluster });
    expect(findAll(mTok.root, "span").some((s) => s.props["aria-label"] === "token is stored")).toBe(true);
    findAll(mTok.root, "button").find((b) => b.props["aria-label"] === "edit token")!.props.onClick();
    mTok.byId("cl-token")!.props.onInput({ currentTarget: { value: "new-tok" } });
    findAll(mTok.root, "button").find((b) => b.props["aria-label"] === "cancel editing token")!.props.onClick();
    expect(mTok.byId("cl-token")).toBeUndefined();
    expect(findAll(mTok.root, "span").some((s) => s.props["aria-label"] === "token is stored")).toBe(true);
    mTok.dispose();

    // 3. Masked clientCert & clientKey in General tab: Edit -> Cancel restores masks; multi-tab step-up abort stops subsequent tabs.
    const certCluster: AdminCluster = { ...remoteCluster, fromKubeconfig: false, authKind: "clientCert" };
    const onSaveGeneral = vi.fn(async () => ({ text: "cancelled: saving needs a two-factor verification" }));
    const onSaveSizing = vi.fn(async () => ({ enabled: true }));
    const mCert = mount({ cluster: certCluster, onSaveGeneral, onSaveSizing });
    expect(findAll(mCert.root, "span").some((s) => s.props["aria-label"] === "certificate is stored")).toBe(true);
    expect(findAll(mCert.root, "span").some((s) => s.props["aria-label"] === "key is stored")).toBe(true);

    findAll(mCert.root, "button").find((b) => b.props["aria-label"] === "edit certificate")!.props.onClick();
    mCert.byId("cl-cert")!.props.onInput({ currentTarget: { value: "NEW-CERT" } });
    findAll(mCert.root, "button").find((b) => b.props["aria-label"] === "cancel editing certificate")!.props.onClick();
    expect(mCert.byId("cl-cert")).toBeUndefined();

    findAll(mCert.root, "button").find((b) => b.props["aria-label"] === "edit key")!.props.onClick();
    mCert.byId("cl-key")!.props.onInput({ currentTarget: { value: "NEW-KEY" } });
    findAll(mCert.root, "button").find((b) => b.props["aria-label"] === "cancel editing key")!.props.onClick();
    expect(mCert.byId("cl-key")).toBeUndefined();

    // Dirty General + Right-sizing, then Save where General returns step-up cancellation -> aborts loop before Right-sizing.
    mCert.byId("cl-name")!.props.onInput({ currentTarget: { value: "Prod Renamed" } });
    await flush();
    mCert.byId("rs-enabled")!.props.onChange({ currentTarget: { checked: true } });
    await mCert.btn("Save")!.props.onClick();
    expect(onSaveGeneral).toHaveBeenCalledTimes(1);
    expect(onSaveSizing).not.toHaveBeenCalled();
    mCert.dispose();
  });

  it("covers remote .svc metrics routing, AI disabled/read-only/all/none/no-save, and primary sizing+AI save & abort", async () => {
    // 1. Remote cluster MetricsTab: entering .svc locks auth to none and shows proxy hint; toggling ms-direct unlocks it.
    const mSvc = mount({ initialTab: "metrics" });
    await flush();
    selects.findLast((s) => s.id === "ms-auth")!.onChange("bearer");
    mSvc.byId("ms-url")!.props.onInput({ currentTarget: { value: "http://prom.monitoring.svc:9090" } });
    expect(textOf(mSvc.root)).toContain("proxy through the Kubernetes API server");
    expect(selects.findLast((s) => s.id === "ms-auth")!.value).toBe("none");
    mSvc.byId("ms-direct")!.props.onChange({ currentTarget: { checked: true } });
    expect(textOf(mSvc.root)).not.toContain("proxy through the Kubernetes API server");
    mSvc.dispose();

    // 1b. A source of the Helm values: the form shows it, is not dirty, and Test asks for the source in use.
    const onTestDep = vi.fn<ClusterEditModalProps["onTestMetrics"]>(async () => ({ ok: true, tookMs: 1, version: "3.0", targets: 1, has: { volumes: true, nodeExporter: true, containers: true }, source: "default" }));
    const mDep = mount({
      initialTab: "metrics",
      cluster: primaryCluster,
      onTestMetrics: onTestDep,
      onLoadMetrics: vi.fn(async () => ({
        cluster: "default",
        source: "default" as const,
        default: { url: "http://prometheus-prometheus.monitoring.svc:9090", authType: "bearer", timeout: "10s", customCA: true },
        writable: true,
      })),
    });
    await flush();
    expect(mDep.byId("ms-url")!.props.value).toBe("http://prometheus-prometheus.monitoring.svc:9090");
    expect(mDep.byId("ms-timeout")!.props.value).toBe("10s");
    expect(mDep.byId("ms-secret")!.props.placeholder).toContain("set by the deployment");
    expect(guardState.dirtyFn!()).toBe(false);
    await mDep.btn("Test")!.props.onClick();
    expect(onTestDep).toHaveBeenLastCalledWith(null);
    // Changed: it is a source of this page now, and needs the token again.
    mDep.byId("ms-timeout")!.props.onInput({ currentTarget: { value: "20s" } });
    await mDep.btn("Test")!.props.onClick();
    expect(onTestDep).toHaveBeenCalledTimes(1);
    expect(textOf(mDep.root)).toContain("type the token");
    mDep.dispose();

    // 2. AI disabled globally + read-only store banner.
    const mRoAI = mount({
      onLoadAI: vi.fn(async (): Promise<ClusterAIView> => ({
        cluster: "prod",
        mode: "selected",
        models: ["claude/claude-sonnet"],
        availableModels: [{ ref: "claude/claude-sonnet", label: "Sonnet", provider: "claude" }],
        aiEnabled: false,
        writable: false,
      })),
    });
    await flush();
    mRoAI.section("ai");
    expect(textOf(mRoAI.root)).toContain("AI Assistant is disabled globally");
    expect(textOf(mRoAI.root)).toContain("AI model policy cannot be changed here");
    mRoAI.dispose();

    // 3. AI mode switching (selected -> None -> toggle duplicate & uncheck -> all), plus missing onSaveAI guard.
    const mAI = mount({
      onSaveAI: undefined,
      onLoadAI: vi.fn(async (): Promise<ClusterAIView> => ({
        cluster: "prod",
        mode: "selected",
        models: ["claude/claude-sonnet"],
        availableModels: [
          { ref: "claude/claude-sonnet", label: "Sonnet", provider: "claude" },
          { ref: "oai/gpt-4o", label: "GPT-4o", provider: "oai" },
        ],
        aiEnabled: true,
        writable: true,
      })),
    });
    await flush();
    mAI.section("ai");
    const modelCbs = () => findAll(mAI.root, "input").filter((n) => String(n.props.class ?? "").includes("ce-ai-model-cb"));
    // Toggle already-checked model on (duplicate branch) then off, then click <None> and select "all".
    modelCbs()[0]!.props.onChange({ currentTarget: { checked: true } });
    modelCbs()[0]!.props.onChange({ currentTarget: { checked: false } });
    expect(textOf(mAI.root)).toContain("Allowed models: 0 of 2");
    mAI.btn("All")!.props.onClick();
    expect(textOf(mAI.root)).toContain("Allowed models: 2 of 2");
    expect(textOf(mAI.root)).toContain("claude-sonnet");
    mAI.btn("None")!.props.onClick();
    // Choosing "selected" brings the list of models into view.
    mAI.byId("ce-ai-off")!.props.onChange({ currentTarget: { checked: true } });
    mAI.byId("ce-ai-selected")!.props.onChange({ currentTarget: { checked: true } });
    const scrolled = vi.fn();
    (findAll(mAI.root, "div").find((n) => n.props.class === "ce-ai-pick") as any).scrollIntoView = scrolled;
    await flush();
    expect(scrolled).toHaveBeenCalledWith({ block: "nearest", behavior: "smooth" });
    mAI.byId("ce-ai-all")!.props.onChange({ currentTarget: { checked: true } });
    await mAI.btn("Save")!.props.onClick();
    mAI.dispose();

    // 4. Primary cluster saves folded Right-sizing + AI policy together, and aborts subsequent tabs on step-up cancel.
    const onSaveSizingP = vi.fn(async (enabled: boolean) => ({ enabled }));
    const onSaveAIP = vi.fn(async (body: { mode: "all" | "selected" | "off" }) => ({
      view: { cluster: "default", mode: body.mode, models: [], availableModels: [], aiEnabled: true, writable: true },
    }));
    const mPrim = mount({
      cluster: primaryCluster,
      onSaveSizing: onSaveSizingP,
      onSaveAI: onSaveAIP,
    });
    await flush();
    mPrim.byId("rs-enabled")!.props.onChange({ currentTarget: { checked: true } });
    mPrim.byId("ce-ai-off")!.props.onChange({ currentTarget: { checked: true } });
    await mPrim.btn("Save")!.props.onClick();
    expect(onSaveSizingP).toHaveBeenCalledWith(true);
    expect(onSaveAIP).toHaveBeenCalledWith({ mode: "off" });
    mPrim.dispose();

    // Primary cluster abort on look step-up cancels remaining order loop (metrics tab skipped).
    const onSaveMetricsSkipped = vi.fn(async () => null);
    const mAbort = mount({
      cluster: primaryCluster,
      onSaveLook: vi.fn(async () => "cancelled: saving needs a two-factor verification"),
      onSaveMetrics: onSaveMetricsSkipped,
    });
    await flush();
    mAbort.byId("lk-label")!.props.onInput({ currentTarget: { value: "MAIN" } });
    mAbort.tabs()[2]!.props.onClick();
    await flush();
    mAbort.byId("ms-url")!.props.onInput({ currentTarget: { value: "http://prom:9090" } });
    await mAbort.btn("Save")!.props.onClick();
    expect(onSaveMetricsSkipped).not.toHaveBeenCalled();
    mAbort.dispose();
  });

  it("renders Debug tab: global warnings, switches, namespace validation, save/discard, Test check lines (PSA + RBAC snippet), and cluster-admin read-only Test", async () => {
    const onOpenSetting = vi.fn();
    const onSaveDebug = vi.fn(async (body: { enabled: boolean; nodeEnabled: boolean; nodeNamespace: string }) => ({
      view: {
        enabled: body.enabled,
        nodeEnabled: body.nodeEnabled,
        nodeNamespace: body.nodeNamespace,
        source: "web" as const,
        execEnabled: true,
        globalEnabled: true,
        writable: true,
        canEdit: true,
      },
    }));
    const onTestDebug = vi.fn(async (ns?: string): Promise<ClusterDebugTestResult> => ({
      cluster: "prod",
      nodeNamespace: ns || "default",
      ok: false,
      checks: [
        { id: "namespace_exists", label: "Namespace exists", status: "ok", message: `namespace "${ns}" exists` },
        { id: "namespace_protected", label: "Not protected in k9w", status: "ok", message: `namespace "${ns}" is not protected in k9w` },
        {
          id: "pod_security",
          label: "Pod Security Admission",
          status: "fail",
          message: `pod-security.kubernetes.io/enforce=restricted refuses privileged/hostPID node debug pods`,
          fix: `Label the namespace privileged or pick another namespace: kubectl label ns ${ns} pod-security.kubernetes.io/enforce=privileged`,
        },
        {
          id: "editor_rbac",
          label: "Editor RBAC (pods/ephemeralcontainers)",
          status: "fail",
          message: "editor role cannot create pods/ephemeralcontainers",
          fix: "Apply the generated manifest from Admin > Clusters > Edit > Access > RBAC YAML.",
          snippet: 'rules:\n  - apiGroups: [""]\n    resources: ["pods/ephemeralcontainers"]\n    verbs: ["create", "update", "patch"]',
        },
      ],
    }));

    // 1. Exec off warning links to feature-exec
    const mExecOff = mount({
      initialTab: "debug",
      onOpenSetting,
      onLoadDebug: vi.fn(async (): Promise<ClusterDebugView> => ({
        enabled: false,
        nodeEnabled: false,
        nodeNamespace: "default",
        source: "default",
        execEnabled: false,
        globalEnabled: false,
        writable: true,
        canEdit: true,
      })),
    });
    await flush();
    expect(textOf(mExecOff.root)).toContain("feature-exec");
    mExecOff.btn("Open Admin")!.props.onClick();
    expect(onOpenSetting).toHaveBeenCalledWith("feature-exec");
    mExecOff.dispose();

    // 2. Exec on + global feature-debug off warning links to feature-debug, plus edit/validate/test/save/discard
    const m = mount({
      initialTab: "debug",
      onOpenSetting,
      onSaveDebug,
      onTestDebug,
      onLoadDebug: vi.fn(async (): Promise<ClusterDebugView> => ({
        enabled: false,
        nodeEnabled: false,
        nodeNamespace: "default",
        source: "default",
        execEnabled: true,
        globalEnabled: false,
        writable: true,
        canEdit: true,
      })),
    });
    await flush();

    const dbgBtn = (root: any, id: string) => findAll(root, "button").find((b) => b.props.id === id);

    expect(textOf(m.root)).toContain("feature-debug");
    m.btn("Open Admin")!.props.onClick();
    expect(onOpenSetting).toHaveBeenCalledWith("feature-debug");

    // Off state: only Debug containers switch is shown; node debug, namespace picker, and Test are hidden.
    expect(dbgBtn(m.root, "cdbg-enabled")!.props["aria-checked"]).toBe(false);
    expect(dbgBtn(m.root, "cdbg-node-enabled")).toBeUndefined();
    expect(findAll(m.root, "combobox")).toHaveLength(0);
    expect(dbgBtn(m.root, "cdbg-test")).toBeUndefined();

    // Turn Debug containers on -> Node debug switch and Test appear, while namespace picker stays hidden.
    dbgBtn(m.root, "cdbg-enabled")!.props.onClick();
    expect(dbgBtn(m.root, "cdbg-enabled")!.props["aria-checked"]).toBe(true);
    expect(dbgBtn(m.root, "cdbg-node-enabled")!.props["aria-checked"]).toBe(false);
    expect(dbgBtn(m.root, "cdbg-test")).toBeDefined();
    expect(findAll(m.root, "combobox")).toHaveLength(0);

    // Clicking Test while Node debug is off checks readiness using the stored namespace ("default").
    await dbgBtn(m.root, "cdbg-test")!.props.onClick();
    expect(onTestDebug).toHaveBeenCalledWith("default");
    onTestDebug.mockClear();

    // Turn Node debug on -> namespace picker appears over the cluster's namespaces.
    dbgBtn(m.root, "cdbg-node-enabled")!.props.onClick();
    expect(dbgBtn(m.root, "cdbg-node-enabled")!.props["aria-checked"]).toBe(true);
    expect(findAll(m.root, "combobox")).toHaveLength(1);
    expect(combos.findLast((c) => c.id === "cdbg-node-ns")!.options).toEqual(["default", "dev", "prod"]);

    // Test invalid namespace blocking Save and Test
    combos.findLast((c) => c.id === "cdbg-node-ns")!.onInput("Bad_NS");
    expect(textOf(m.tabs()[3]!)).toContain("*");

    // Test with invalid namespace shows validation error and does not call API
    const testBtn = dbgBtn(m.root, "cdbg-test")!;
    await testBtn.props.onClick();
    expect(onTestDebug).not.toHaveBeenCalled();
    expect(textOf(m.root)).toContain("lowercase");

    // Save with invalid namespace is blocked
    await m.btn("Save")!.props.onClick();
    expect(onSaveDebug).not.toHaveBeenCalled();

    // Fix namespace and run Test
    combos.findLast((c) => c.id === "cdbg-node-ns")!.onInput("ops-debug");
    await testBtn.props.onClick();
    expect(onTestDebug).toHaveBeenCalledWith("ops-debug");

    const checkRows = findAll(m.root, "li").filter((li) => typeof li.props["data-debug-check"] === "string");
    expect(checkRows.map((li) => [li.props["data-debug-check"], li.props["data-status"]])).toEqual([
      ["namespace_exists", "ok"],
      ["namespace_protected", "ok"],
      ["pod_security", "fail"],
      ["editor_rbac", "fail"],
    ]);
    expect(textOf(m.root)).toContain("pod-security.kubernetes.io/enforce=restricted");
    expect(textOf(m.root)).toContain("kubectl label ns ops-debug pod-security.kubernetes.io/enforce=privileged");
    expect(textOf(m.root)).toContain('resources: ["pods/ephemeralcontainers"]');
    expect(textOf(m.root)).toContain("Apply the generated manifest from Access > RBAC YAML.");
    expect(textOf(m.root)).not.toContain("Admin > Clusters");

    // Clicking "Open Access > RBAC YAML" switches to Access tab and expands RBAC YAML
    m.btn("Open Access")!.props.onClick();
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);
    expect(m.btn("RBAC YAML")!.props["aria-expanded"]).toBe(true);

    // Switch back to Debug, Discard resets edits, then edit and Save succeeds
    m.tabs()[3]!.props.onClick();
    m.btn("Discard")!.props.onClick();
    expect(dbgBtn(m.root, "cdbg-enabled")!.props["aria-checked"]).toBe(false);
    expect(dbgBtn(m.root, "cdbg-node-enabled")).toBeUndefined();
    expect(dbgBtn(m.root, "cdbg-test")).toBeUndefined();

    dbgBtn(m.root, "cdbg-enabled")!.props.onClick();
    dbgBtn(m.root, "cdbg-node-enabled")!.props.onClick();
    combos.findLast((c) => c.id === "cdbg-node-ns")!.onInput("ops-debug");
    await m.btn("Save")!.props.onClick();
    expect(onSaveDebug).toHaveBeenCalledWith({ enabled: true, nodeEnabled: true, nodeNamespace: "ops-debug" });
    expect(m.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ saved: ["debug"], allDone: true }));
    expect(m.props.onClose).toHaveBeenCalledTimes(1);
    m.dispose();

    // Cluster-admin (restricted / canEdit=false): switches/fieldset disabled, but Test still works
    const caTest = vi.fn(async (ns?: string): Promise<ClusterDebugTestResult> => ({
      cluster: "prod",
      nodeNamespace: ns || "default",
      ok: true,
      checks: [
        { id: "namespace_exists", label: "Namespace exists", status: "ok", message: "exists" },
      ],
    }));
    const ca = mount({
      initialTab: "debug",
      restricted: true,
      onLoadDebug: vi.fn(async (): Promise<ClusterDebugView> => ({
        enabled: true,
        nodeEnabled: false,
        nodeNamespace: "default",
        source: "web",
        execEnabled: true,
        globalEnabled: true,
        writable: true,
        canEdit: false,
      })),
      onTestDebug: caTest,
    });
    await flush();
    expect(textOf(ca.root)).toContain("Only members of k9w:super-admin can change per-cluster debug switches");
    expect(dbgBtn(ca.root, "cdbg-enabled")!.props.disabled).toBe(true);
    expect(dbgBtn(ca.root, "cdbg-node-enabled")!.props.disabled).toBe(true);
    expect(findAll(ca.root, "combobox")).toHaveLength(0);
    expect(findAll(ca.root, "fieldset").some((f) => f.props.disabled === true)).toBe(true);
    const caTestBtn = dbgBtn(ca.root, "cdbg-test")!;
    expect(caTestBtn.props.disabled).toBe(false);
    await caTestBtn.props.onClick();
    expect(caTest).toHaveBeenCalledWith("default");
    ca.dispose();
  });

  it("mounts ClusterAlertsPanel in tab 5 (Alerts): off hides fields, type switch filters channels, deployment read-only, Save/Discard via modal", async () => {
    const baseRules = Object.fromEntries(KINDS.map((k) => [k, defaultRule(k)])) as AlertsView["settings"]["rules"];
    apiMocks.alertsView = {
      cluster: "prod",
      displayName: "Production",
      primary: false,
      enabled: false,
      enabledSource: "default",
      deploymentEnabled: false,
      tokenSet: false,
      tokenProblem: "no bot token: set it in Admin > Clusters (Alerts), or in alerts.telegram.*",
      tokenStorable: true,
      canManageBot: true,
      linked: false,
      status: {},
      deliveries: [],
      open: 0,
      ai: true,
      models: ["claude/claude-sonnet"],
      publicURL: "",
      limits: { questionsPerHour: 20, questionsPerUserPerMinute: 5 },
      settings: { rules: baseRules, repeatHours: 4, maxPerHour: 20, chat: true, identity: { role: "viewer", namespaces: [] }, model: "" },
    };
    apiMocks.setAlertsEnabled.mockImplementation(async (_c, on) => {
      apiMocks.alertsView = { ...apiMocks.alertsView!, enabled: on, enabledSource: "web" };
      return structuredClone(apiMocks.alertsView);
    });

    const [alertsDirty, setAlertsDirty] = createSignal(false);
    let handle: ClusterAlertsPanelHandle | undefined;
    const alertsTab: ClusterEditExtraTab = {
      id: "alerts",
      label: "Alerts",
      shortcut: "n",
      dirty: alertsDirty,
      save: () => handle?.save() ?? Promise.resolve(null),
      discard: () => {
        handle?.discard();
        setAlertsDirty(false);
      },
      render: () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod", displayName: "Production", primary: false },
          embedded: true,
          onDirtyChange: setAlertsDirty,
          ref: (a: ClusterAlertsPanelHandle) => (handle = a),
        }) as unknown as JSX.Element,
    };

    const m = mount({ extraTabs: [alertsTab], initialTab: "alerts" });
    await flush();
    expect(m.tabs().map((t) => textOf(t).replace(/\s+/g, " ").trim())).toEqual([
      "1 General",
      "2 Access",
      "3 Metrics source",
      "4 Debug",
      "5 Alerts",
    ]);
    // Off state: only switch + InfoTip explanation, no channel fields, no ? keys, no Admin > Clusters hint.
    expect(findAll(m.root, "div").some((d) => d.props.id === "al-row-enabled")).toBe(true);
    expect(findAll(m.root, "div").some((d) => d.props.id === "al-row-delivery")).toBe(false);
    expect(findAll(m.root, "div").some((d) => d.props.id === "al-row-token")).toBe(false);
    expect(findAll(m.root, "div").some((d) => d.props.id === "al-row-mmApiUrl")).toBe(false);
    expect(textOf(m.root)).not.toContain("? keys");
    const alertsTip = findAll(m.root, "div").find((d) => "data-alerts-summary" in d.props);
    expect(alertsTip?.props.role).toBe("tooltip");
    expect(textOf(m.root)).not.toContain("Admin > Clusters");

    // Turn Alerts on -> Channels list + <Add channel> shown; add channel row -> Telegram shown by default, switch type -> Mattermost-compatible shown.
    (findAll(m.root, "button").find((b) => b.props.id === "al-in-enabled")!).props.onClick();
    expect(textOf(m.tabs()[4]!)).toContain("*");
    m.section("channels");
    const addBtn = findAll(m.root, "button").find((b) => b.props["data-act"] === "add-channel");
    expect(addBtn).toBeDefined();
    addBtn!.props.onClick();
    const cards = findAll(m.root, "div").filter((d) => "data-channel-type" in d.props);
    expect(cards).toHaveLength(1);
    expect(cards[0]!.props["data-channel-type"]).toBe("telegram");
    expect(findAll(m.root, "input").some((i) => i.props["aria-label"] === "Telegram bot token")).toBe(true);

    selects.findLast((s) => s.id?.startsWith("al-ch-type-"))!.onChange("mattermost");
    expect(findAll(m.root, "input").some((i) => i.props["aria-label"] === "Telegram bot token")).toBe(false);
    expect(findAll(m.root, "input").some((i) => i.props["aria-label"] === "Mattermost-compatible API URL")).toBe(true);

    // Discard resets back to off, then enable and Save via modal's Save button.
    m.btn("Discard")!.props.onClick();
    expect(findAll(m.root, "button").some((b) => b.props["data-act"] === "add-channel")).toBe(false);
    expect(textOf(m.tabs()[4]!)).not.toContain("*");

    findAll(m.root, "button").find((b) => b.props.id === "al-in-enabled")!.props.onClick();
    await m.btn("Save")!.props.onClick();
    expect(apiMocks.setAlertsEnabled).toHaveBeenCalledWith("prod", true);
    expect(m.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ saved: ["alerts"], allDone: true }));
    m.dispose();
  });

  it("B-7/B-9/B-21/B-22/B-31: admin-only RoleBinding note, neutral Metrics Reset + Raw PromQL note, and Debug staged Reset + pod-only test header + j/k nav", async () => {
    // 1. Access tab: admin-only missing RoleBinding omits rbac.accessBindings recommendation and <Open RBAC YAML> opens RBAC section.
    const mAcc = mount({
      initialTab: "access",
      inCluster: true,
      cluster: {
        id: "default",
        primary: true,
        server: "in-cluster",
        mode: "impersonation",
        access: [{ subject: "group", name: "ops", role: "admin", namespaces: ["team-a"] }],
        accessNamespaces: ["team-a"],
      } as any,
      onCheckAccess: vi.fn(async () => ({
        cluster: "default",
        mode: "impersonation" as const,
        items: [{ namespace: "team-a", role: "admin" as const, group: "k9w:ns:team-a:admin", status: "no_binding" as const }],
      })),
    });
    await flush();
    const noBind = findAll(mAcc.root, "div").find((d) => "data-ac-no-binding" in d.props)!;
    expect(textOf(noBind)).toContain("Admin RoleBindings must be applied manually");
    expect(textOf(noBind)).not.toContain("Set rbac.accessBindings: true");
    const openRbac = findAll(noBind, "button").find((b) => textOf(b).includes("Open RBAC YAML"))!;
    openRbac.props.onClick();
    expect(findAll(mAcc.root, "button").find((b) => String(b.props.class ?? "").includes("ce-rbac-toggle"))!.props["aria-expanded"]).toBe(true);
    mAcc.dispose();

    // 2. Metrics tab: neutral .btn <Reset to Helm> in-cluster + persistent Raw PromQL off notice when override active.
    const mMet = mount({
      initialTab: "metrics",
      inCluster: true,
      onLoadMetrics: vi.fn(async () => ({
        cluster: "prod",
        source: "override" as const,
        writable: true,
        override: { url: "http://prom-override:9090", authType: "none" as const, insecureSkipTLSVerify: false },
        default: { url: "http://prom-helm:9090", authType: "none" as const, allowRawPromQL: true },
      })),
    });
    await flush();
    const resetMetBtn = findAll(mMet.root, "button").find((b) => textOf(b).includes("Reset to Helm"))!;
    expect(resetMetBtn).toBeDefined();
    expect(String(resetMetBtn.props.class ?? "")).not.toContain("btn-danger");
    expect(textOf(mMet.root)).toContain("stays enabled when a console override is active");
    mMet.dispose();

    // 3. Debug tab: staged Reset to Helm calls onResetDebug, j/k moves cursor, pod-only Test header notes node debug is off.
    const onResetDebug = vi.fn(async () => ({
      view: { enabled: false, nodeEnabled: false, nodeNamespace: "default", source: "default" as const, globalEnabled: true, execEnabled: true, writable: true, canEdit: true },
    }));
    const mDbg = mount({
      initialTab: "debug",
      inCluster: true,
      onLoadDebug: vi.fn(async () => ({
        enabled: true,
        nodeEnabled: false,
        nodeNamespace: "default",
        source: "web" as const,
        globalEnabled: true,
        execEnabled: true,
        writable: true,
        canEdit: true,
      })),
      onResetDebug,
      onTestDebug: vi.fn(async () => ({ cluster: "prod", ok: true, nodeNamespace: "default", checks: [] })),
    });
    await flush();

    // Run pod-only Test -> clarifies node debug was not checked.
    findAll(mDbg.root, "button").find((b) => b.props.id === "cdbg-test")!.props.onClick();
    await flush();
    expect(textOf(mDbg.root)).toContain('Pod debug checks passed for namespace "default" (node debug is off — not checked).');

    // j moves cursor from enabled -> node.
    const dbgList = findAll(mDbg.root, "div").find((d) => String(d.props.class ?? "").includes("cdbg-list"))!;
    dbgList.props.onKeyDown({ key: "j", ctrlKey: false, metaKey: false, altKey: false, target: dbgList, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(dbgList.props["aria-activedescendant"]).toBe("cdbg-row-node");

    // Stage Reset to Helm -> Save calls onResetDebug.
    const resetDbgBtn = findAll(mDbg.root, "button").find((b) => "data-debug-reset" in b.props)!;
    expect(textOf(resetDbgBtn)).toContain("Reset to Helm");
    resetDbgBtn.props.onClick();
    expect(textOf(mDbg.root)).toContain("will revert to Helm on Save");
    await mDbg.btn("Save")!.props.onClick();
    expect(onResetDebug).toHaveBeenCalledTimes(1);
    mDbg.dispose();
  });

  it("refuses saving an invalid namespace draft in Access tab", async () => {
    const onSaveAccess = vi.fn(async () => ({}));
    const m = mount({
      initialTab: "access",
      cluster: {
        id: "default",
        primary: true,
        server: "https://k8s",
        mode: "impersonation",
        access: [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }],
      } as any,
      onSaveAccess,
    });
    await flush();
    findAll(m.root, "button").find((b) => textOf(b).includes("Add entry"))!.props.onClick();
    combos.filter((c) => c["aria-label"] === "row 2 name").at(-1)!.onInput("alice");
    combos.filter((c) => c["aria-label"] === "row 2 add namespace").at(-1)!.onInput("Bad_NS");
    await m.btn("Save")!.props.onClick();
    expect(onSaveAccess).not.toHaveBeenCalled();
    expect(textOf(m.root)).toContain('namespace "Bad_NS"');
    m.dispose();
  });
});

describe("ClusterEditModal: values set by Helm are disabled, the rest edit directly", () => {
  const btnById = (root: any, id: string) => findAll(root, "button").find((b) => b.props.id === id);
  const inputById = (root: any, id: string) => findAll(root, "input").find((i) => i.props.id === id);
  const divWith = (root: any, attr: string) => findAll(root, "div").find((d) => attr in d.props);
  const fieldset = (root: any) => findAll(root, "fieldset").find((f) => f.props.class === "cl-conn")!;
  const helmMetrics = (): MetricsView => ({
    cluster: "prod",
    source: "default",
    default: { url: "http://prom:9090", authType: "none" },
    writable: true,
    helmFields: ["kind", "url", "tenant", "direct", "filter", "authType", "username", "secret", "caPEM", "insecureSkipTLSVerify", "timeout"],
  });

  it("Metrics source set by Helm: the fields are disabled, no override step; o does nothing", async () => {
    const m = mount({ initialTab: "metrics", inCluster: true, onLoadMetrics: vi.fn(async () => helmMetrics()) });
    await flush();
    expect(m.byId("ms-url")!.props.value).toBe("http://prom:9090");
    expect(fieldset(m.root).props.disabled).toBe(true);
    expect(btnById(m.root, "ms-override")).toBeUndefined();
    expect(textOf(m.root)).not.toContain("Override in console");
    expect(findAll(m.root, "span").find((s) => s.props["data-source-state"] !== undefined)!.props["data-source-state"]).toBe("helm");
    // Test still works on the deployment's source.
    expect(m.btn("Test")!.props.disabled).toBe(false);
    expect(m.fireKey("o").preventDefault).not.toHaveBeenCalled();
    expect(fieldset(m.root).props.disabled).toBe(true);
    m.dispose();
  });

  it("Metrics source: an older console override on a Helm source stays disabled with its Reset; no Helm source edits directly", async () => {
    const ov = mount({
      initialTab: "metrics",
      inCluster: true,
      onLoadMetrics: vi.fn(async (): Promise<MetricsView> => ({
        ...helmMetrics(),
        source: "override",
        override: { url: "http://vm:8481", authType: "none", secret: "not set", insecureSkipTLSVerify: false },
      })),
    });
    await flush();
    expect(fieldset(ov.root).props.disabled).toBe(true);
    expect(textOf(ov.root)).toContain("<Reset to Helm>");
    ov.dispose();

    // The assistant's Prometheus of the primary cluster (no metrics.clusters.<id>) is no Helm value here.
    const dflt = mount({ initialTab: "metrics" });
    await flush();
    expect(fieldset(dflt.root).props.disabled).toBe(false);
    dflt.byId("ms-url")!.props.onInput({ currentTarget: { value: "http://vm:8481/select/0/prometheus" } });
    expect(divWith(dflt.root, "data-metrics-shadow-warn")).toBeDefined();
    dflt.dispose();

    const none = mount({ initialTab: "metrics", onLoadMetrics: vi.fn(async (): Promise<MetricsView> => ({ cluster: "prod", source: "none", writable: true })) });
    await flush();
    expect(fieldset(none.root).props.disabled).toBe(false);
    none.dispose();
  });

  it("Debug: only the fields Helm sets are disabled, each with its own badge; Enter on one says where it is set", async () => {
    const view: ClusterDebugView = { enabled: true, nodeEnabled: false, nodeNamespace: "default", source: "deployment", execEnabled: true, globalEnabled: true, writable: true, canEdit: true, helmFields: ["enabled"] };
    const m = mount({ initialTab: "debug", inCluster: true, onLoadDebug: vi.fn(async () => view) });
    await flush();
    expect(btnById(m.root, "cdbg-enabled")!.props.disabled).toBe(true);
    expect(btnById(m.root, "cdbg-node-enabled")!.props.disabled).toBe(false);
    expect(btnById(m.root, "cdbg-override")).toBeUndefined();
    const state = (attr: string) => findAll(m.root, "span").find((s) => attr in s.props)!.props["data-source-state"];
    expect(state("data-debug-source")).toBe("helm");
    expect(state("data-debug-node-source")).toBe("default");
    const list = findAll(m.root, "div").find((d) => d.props.class === "set-list cdbg-list")!;
    const enter = { key: "Enter", ctrlKey: false, metaKey: false, altKey: false, target: { tagName: "DIV", closest: () => null }, preventDefault: vi.fn(), stopPropagation: vi.fn() };
    list.props.onKeyDown(enter);
    expect(m.props.onFlash).toHaveBeenLastCalledWith("set by Helm: change it with helm upgrade --set debug.clusters.prod.enabled", "warn");
    expect(textOf(m.tabs()[3]!)).not.toContain("*");
    // Node debug is not set by Helm: it switches directly.
    btnById(m.root, "cdbg-node-enabled")!.props.onClick();
    expect(textOf(m.tabs()[3]!)).toContain("*");
    expect(m.fireKey("o").preventDefault).not.toHaveBeenCalled();

    // A console record: its fields show "console" (or "override" over a Helm field).
    const d = mount({ initialTab: "debug", onLoadDebug: vi.fn(async () => ({ ...view, source: "web" as const, nodeEnabled: true, consoleFields: ["nodeEnabled"] })) });
    await flush();
    const st = (attr: string) => findAll(d.root, "span").find((s) => attr in s.props)!.props["data-source-state"];
    expect(st("data-debug-source")).toBe("helm");
    expect(st("data-debug-node-source")).toBe("console");
    expect(btnById(d.root, "cdbg-enabled")!.props.disabled).toBe(true);
    d.dispose();
    m.dispose();
  });

  it("Right-sizing on from Helm: the switch is disabled, no override step; off from Helm is a plain default", async () => {
    const m = mount({ inCluster: true, onLoadSizing: vi.fn(async (): Promise<SizingSwitch> => ({ enabled: true, enabledSource: "deployment", deploymentEnabled: true, writable: true })) });
    await flush();
    m.section("rightsizing");
    expect(inputById(m.root, "rs-enabled")!.props.disabled).toBe(true);
    expect(btnById(m.root, "rs-override")).toBeUndefined();
    expect(m.fireKey("o").preventDefault).not.toHaveBeenCalled();
    m.dispose();

    // An older console override (off) over Helm on: disabled, Reset to Helm still offered.
    const ov = mount({ inCluster: true, onLoadSizing: vi.fn(async (): Promise<SizingSwitch> => ({ enabled: false, enabledSource: "web", deploymentEnabled: true, writable: true })) });
    await flush();
    ov.section("rightsizing");
    expect(inputById(ov.root, "rs-enabled")!.props.disabled).toBe(true);
    expect(textOf(ov.root)).toContain("<Reset to Helm>");
    ov.dispose();

    const off = mount();
    await flush();
    off.section("rightsizing");
    expect(inputById(off.root, "rs-enabled")!.props.disabled).toBe(false);
    off.dispose();
  });

  it("Alerts on from Helm (primary): the switch is disabled, Enter says where it is set; off from the deployment is a default", async () => {
    const baseRules = Object.fromEntries(KINDS.map((k) => [k, defaultRule(k)])) as AlertsView["settings"]["rules"];
    const base: AlertsView = {
      cluster: "default",
      displayName: "Primary",
      primary: true,
      enabled: true,
      enabledSource: "deployment",
      deploymentEnabled: true,
      tokenSet: false,
      tokenStorable: true,
      canManageBot: true,
      linked: false,
      status: {},
      deliveries: [],
      open: 0,
      ai: false,
      models: [],
      publicURL: "",
      limits: { questionsPerHour: 20, questionsPerUserPerMinute: 5 },
      settings: { rules: baseRules, repeatHours: 4, maxPerHour: 20, chat: true, identity: { role: "viewer", namespaces: [] }, model: "" },
    };
    const run = async (v: AlertsView) => {
      apiMocks.alertsView = v;
      const onFlash = vi.fn();
      const root = createNode("root");
      const dispose = render(
        () => createComponent(ClusterAlertsPanel as any, { cluster: { id: "default", displayName: "Primary", primary: true }, embedded: true, onFlash }) as any,
        root,
      );
      await flush();
      const wrap = findAll(root, "div").find((d) => typeof d.props.class === "string" && d.props.class.includes("al-dlg-wrap"))!;
      const key = (k: string) => {
        const e = { key: k, ctrlKey: false, metaKey: false, altKey: false, target: { tagName: "DIV", closest: () => null }, preventDefault: vi.fn(), stopPropagation: vi.fn() };
        wrap.props.onKeyDown(e);
        return e;
      };
      return { root, onFlash, key, dispose };
    };

    const a = await run(base);
    const sw = () => btnById(a.root, "al-in-enabled")!;
    expect(sw().props.disabled).toBe(true);
    expect(findAll(a.root, "span").find((s) => s.props["data-source-state"] !== undefined)!.props["data-source-state"]).toBe("helm");
    expect(btnById(a.root, "al-override")).toBeUndefined();
    a.key("Enter");
    expect(a.onFlash).toHaveBeenLastCalledWith("the Alerts switch is set by the deployment (Helm alerts.enabled, or --alerts): change it there", "warn");
    expect(sw().props["aria-checked"]).toBe(true);
    expect(a.key("o").preventDefault).not.toHaveBeenCalled();
    expect(sw().props.disabled).toBe(true);
    a.dispose();

    const b = await run({ ...base, enabled: false, deploymentEnabled: false });
    expect(btnById(b.root, "al-in-enabled")!.props.disabled).toBe(false);
    expect(btnById(b.root, "al-override")).toBeUndefined();
    expect(findAll(b.root, "span").find((s) => s.props["data-source-state"] !== undefined)!.props["data-source-state"]).toBe("default");
    expect(b.key("o").preventDefault).not.toHaveBeenCalled();
    b.dispose();
  });
});

describe("ClusterEditModal: General's section sidebar", () => {
  const key = (k: string, extra: Record<string, unknown> = {}) => ({ key: k, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...extra });
  const list = (m: ReturnType<typeof mount>) => findAll(m.root, "ul").find((u) => String(u.props.class ?? "").includes("ce-subnav"))!;
  const active = (m: ReturnType<typeof mount>) => m.subnav().find((li) => li.props["aria-selected"])?.props["data-section"];
  const entry = (m: ReturnType<typeof mount>, id: string) => m.subnav().find((li) => li.props["data-section"] === id)!;

  it("lists the sections, shows one at a time, and opens on Label & colour for the m shortcut (initialTab look)", async () => {
    const m = mount({ cluster: remoteCluster });
    await flush();
    expect(m.subnav().map((li) => li.props["data-section"])).toEqual(["connection", "look", "rightsizing", "ai"]);
    expect(m.subnav().map((li) => textOf(li).replace("▶", "").trim())).toEqual(["Connection", "Label & colour", "Right-sizing", "AI Assistant models"]);
    expect(active(m)).toBe("connection");
    expect(findAll(m.root, "input").some((n) => n.props.id === "lk-label")).toBe(false);
    m.section("look");
    expect(findAll(m.root, "input").some((n) => n.props.id === "lk-label")).toBe(true);
    expect(m.btn("Test connection")).toBeUndefined();
    m.dispose();

    const lk = mount({ cluster: remoteCluster, initialTab: "look" });
    await flush();
    expect(active(lk)).toBe("look");
    lk.dispose();

    // A restricted admin has no Right-sizing or AI section; the primary cluster's first entry is Kubeconfig.
    const ca = mount({ cluster: remoteCluster, restricted: true, initialTab: "rightsizing" });
    await flush();
    expect(ca.subnav().map((li) => li.props["data-section"])).toEqual(["connection", "look"]);
    expect(active(ca)).toBe("connection");
    ca.dispose();
    const prim = mount({ cluster: primaryCluster });
    await flush();
    expect(textOf(entry(prim, "connection"))).toContain("Kubeconfig");
    prim.dispose();
  });

  it("moves with j / k / arrows / g / G, goes into the section with Enter / → / Tab, and remembers the section per tab", async () => {
    const m = mount({ cluster: remoteCluster });
    await flush();
    const ul = () => list(m);
    const j = key("j");
    ul().props.onKeyDown(j);
    expect(j.preventDefault).toHaveBeenCalled();
    expect(j.stopPropagation).toHaveBeenCalled();
    expect(active(m)).toBe("look");
    ul().props.onKeyDown(key("ArrowDown"));
    expect(active(m)).toBe("rightsizing");
    ul().props.onKeyDown(key("k"));
    expect(active(m)).toBe("look");
    ul().props.onKeyDown(key("G"));
    expect(active(m)).toBe("ai");
    ul().props.onKeyDown(key("j"));
    expect(active(m)).toBe("ai");
    ul().props.onKeyDown(key("Home"));
    expect(active(m)).toBe("connection");
    ul().props.onKeyDown(key("ArrowUp"));
    expect(active(m)).toBe("connection");
    ul().props.onKeyDown(key("End"));
    ul().props.onKeyDown(key("g"));
    expect(active(m)).toBe("connection");

    // Enter / → / Tab are taken (focus moves into the section); Shift-Tab and modifier keys are not.
    for (const k of [key("Enter"), key("ArrowRight"), key("Tab")]) {
      ul().props.onKeyDown(k);
      expect(k.preventDefault).toHaveBeenCalled();
    }
    const back = key("Tab", { shiftKey: true });
    ul().props.onKeyDown(back);
    expect(back.preventDefault).not.toHaveBeenCalled();
    const ctrl = key("j", { ctrlKey: true });
    ul().props.onKeyDown(ctrl);
    expect(ctrl.preventDefault).not.toHaveBeenCalled();
    expect(active(m)).toBe("connection");

    // The section is kept across tab switches while the modal is open.
    m.section("rightsizing");
    m.fireKey("2");
    expect(m.subnav()).toHaveLength(0);
    m.fireKey("1");
    expect(active(m)).toBe("rightsizing");

    // `?` lists the sidebar keys once on General.
    m.fireKey("?");
    const txt = textOf(m.root);
    expect(txt.split("Sidebar: previous / next section").length - 1).toBe(1);
    expect(txt).toContain("Sidebar: go into the section");
    m.dispose();
  });

  it("marks a section with unsaved changes (*) and jumps to the first section with an error on a failed Save", async () => {
    const m = mount({ cluster: remoteCluster, onSaveLook: vi.fn(async () => "label taken") });
    await flush();
    m.section("look");
    m.byId("lk-label")!.props.onInput({ currentTarget: { value: "OTHER" } });
    const look = () => entry(m, "look");
    expect(String(look().props.classList?.["ce-subnav-dirty"] ?? "")).toBe("true");
    expect(textOf(look())).toContain("*");
    expect(textOf(entry(m, "connection"))).not.toContain("*");

    m.section("connection");
    await m.btn("Save")!.props.onClick();
    await flush();
    expect(active(m)).toBe("look");
    expect(look().props.classList?.["ce-subnav-err"]).toBe(true);
    expect(textOf(look())).toContain("!");
    expect(textOf(look())).not.toContain("*");
    m.dispose();
  });

  it("Traffic map section: loads detection, edits switch and source, respects Helm locks, saves and discards", async () => {
    const onLoadTraffic = vi.fn(async () => ({
      cluster: "prod",
      enabled: false,
      enabledSource: "deployment" as const,
      deploymentEnabled: false,
      writable: true,
      source: "auto" as const,
      sourceSource: "deployment" as const,
      deploymentSource: "auto" as const,
      helmSource: false,
      detected: { otel: true, obi: false, labels: true },
    }));
    const onSaveTraffic = vi.fn(async (body: { enabled?: boolean; source?: "auto" | "otel" | "obi" }) => ({
      view: {
        cluster: "prod",
        enabled: body.enabled ?? false,
        enabledSource: "web" as const,
        deploymentEnabled: false,
        writable: true,
        source: body.source ?? "auto",
        sourceSource: "web" as const,
        deploymentSource: "auto" as const,
        helmSource: false,
        detected: { otel: true, obi: false, labels: true },
      },
    }));
    const onSaved = vi.fn();

    const m = mount({ cluster: remoteCluster, initialTab: "traffic", onLoadTraffic, onSaveTraffic, onSaved });
    await flush();
    expect(active(m)).toBe("traffic");
    const txt = textOf(m.root);
    expect(txt).toContain("Traffic map");
    expect(txt).toContain("OTel service_graph");
    expect(txt).toContain("OBI network flows");
    expect(txt).toContain("k8s labels");

    // Toggle switch & change source, then Discard
    const cb = m.byId("tm-enabled")!;
    cb.props.onChange({ currentTarget: { checked: true } });
    const srcSel = selects.find((s) => s.id === "tm-source");
    expect(srcSel).toBeTruthy();
    srcSel.onChange("otel");
    await flush();
    expect(m.btn("Save")?.props.disabled).toBe(false);

    m.btn("Discard")!.props.onClick();
    await flush();
    expect(m.btn("Save")?.props.disabled).toBe(true);

    // Toggle again & Save
    m.byId("tm-enabled")!.props.onChange({ currentTarget: { checked: true } });
    selects.findLast((s) => s.id === "tm-source")!.onChange("obi");
    await flush();
    await m.btn("Save")!.props.onClick();
    await flush();
    expect(onSaveTraffic).toHaveBeenCalledWith({ enabled: true, source: "obi" });
    expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({ saved: ["traffic"], trafficEnabled: true }));
    m.dispose();

    // Security check section: toggle, Discard, Save, and Helm lock
    const onLoadSecurity = vi.fn(async () => ({
      cluster: "prod",
      enabled: false,
      enabledSource: "deployment" as const,
      deploymentEnabled: false,
      writable: true,
    }));
    const onSaveSecurity = vi.fn(async (body: { enabled: boolean }) => ({
      view: {
        cluster: "prod",
        enabled: body.enabled,
        enabledSource: "web" as const,
        deploymentEnabled: false,
        writable: true,
      },
    }));
    const onSecSaved = vi.fn();
    const sm = mount({ cluster: remoteCluster, initialTab: "security", onLoadSecurity, onSaveSecurity, onSaved: onSecSaved });
    await flush();
    expect(active(sm)).toBe("security");
    expect(textOf(sm.root)).toContain("Security check");
    sm.byId("sc-enabled")!.props.onChange({ currentTarget: { checked: true } });
    await flush();
    expect(sm.btn("Save")?.props.disabled).toBe(false);
    sm.btn("Discard")!.props.onClick();
    await flush();
    expect(sm.btn("Save")?.props.disabled).toBe(true);
    sm.byId("sc-enabled")!.props.onChange({ currentTarget: { checked: true } });
    await flush();
    await sm.btn("Save")!.props.onClick();
    await flush();
    expect(onSaveSecurity).toHaveBeenCalledWith({ enabled: true });
    expect(onSecSaved).toHaveBeenCalledWith(expect.objectContaining({ saved: ["security"], securityEnabled: true }));
    sm.dispose();

    const secLocked = mount({
      cluster: remoteCluster,
      initialTab: "security",
      inCluster: true,
      onLoadSecurity: vi.fn(async () => ({
        cluster: "prod",
        enabled: true,
        enabledSource: "deployment" as const,
        deploymentEnabled: true,
        writable: true,
      })),
    });
    await flush();
    expect(secLocked.byId("sc-enabled")?.props.disabled).toBe(true);
    secLocked.dispose();

    // Helm-locked enabled & source disable both controls
    selects.length = 0;
    const locked = mount({
      cluster: remoteCluster,
      initialTab: "traffic",
      inCluster: true,
      onLoadTraffic: vi.fn(async () => ({
        cluster: "prod",
        enabled: true,
        enabledSource: "deployment" as const,
        deploymentEnabled: true,
        writable: true,
        source: "otel" as const,
        sourceSource: "deployment" as const,
        deploymentSource: "otel" as const,
        helmSource: true,
        detected: { otel: true, obi: false, labels: false, error: "missing k8s labels" },
      })),
    });
    await flush();
    expect(locked.byId("tm-enabled")!.props.disabled).toBe(true);
    expect(selects.findLast((s) => s.id === "tm-source")!.disabled).toBe(true);
    expect(textOf(locked.root)).toContain("missing k8s labels");
    locked.dispose();
  });
});

describe("ClusterEditModal: an extra tab's keys", () => {
  it("lists them in the shortcut help while that tab is open", () => {
    const tab: ClusterEditExtraTab = {
      id: "alerts",
      label: "Alerts",
      shortcuts: [["t", "Send a test alert"]],
      dirty: () => false,
      validate: () => null,
      save: async () => null,
      discard: () => {},
      render: () => createNode("alerts-panel") as unknown as JSX.Element,
    };
    const m = mount({ extraTabs: [tab], initialTab: "alerts" });
    m.fireKey("?");
    expect(textOf(m.root)).toContain("Send a test alert");
    m.dispose();
  });
});

describe("ClusterEditModal: tab keys, deployment wording and source badges", () => {
  it("still takes a number key on a focused tab, and scrolls the YAML from a key inside its box", () => {
    const m = mount();
    const tabTarget = { tagName: "BUTTON", getAttribute: (k: string) => (k === "role" ? "tab" : null) };
    m.fireKey("2", { target: tabTarget });
    expect(m.tabs()[1]!.props["aria-selected"]).toBe(true);

    m.btn("RBAC YAML")!.props.onClick();
    const line = { tagName: "SPAN", getAttribute: () => null };
    rbacState.box.contains = (n: unknown) => n === line;
    expect(m.fireKey("G", { target: line }).preventDefault).toHaveBeenCalled();
    expect(rbacState.box.scrollTop).toBe(1000);
    m.dispose();
  });

  it("gives a reason for read-only even when the server names none", () => {
    const m = mount({ writable: false });
    expect(textOf(m.root)).toContain("Read-only: the clusters cannot be saved here. Cluster store changes are disabled.");
    m.dispose();
  });

  it("points at Helm values for a config-managed cluster in-cluster", () => {
    const m = mount({ cluster: { ...remoteCluster, managed: true }, inCluster: true });
    const text = textOf(m.root);
    expect(text).toContain("Managed by Helm clusters.remote.");
    expect(text).toContain("update them in your Helm values.");
    expect(text).not.toContain("--clusters-config");
    m.dispose();
  });
});
