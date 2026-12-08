import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type AdminCluster, type ClusterTest, type SettingInfo, type SettingsState } from "../api";
import type { Binding } from "../keys";
import { CONNECTION_ADMIN_ONLY } from "../access";
import { lookClass, rbacClass } from "../clusters";
import { CLUSTER_PAGES, pageOfColumn } from "../glossary";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { ClustersView } from "./ClustersView";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import type { SettingsStore } from "./settingsStore";

const h = vi.hoisted(() => ({
  listAdminClusters: vi.fn(),
  addCluster: vi.fn(),
  updateCluster: vi.fn(),
  deleteCluster: vi.fn(),
  testNewCluster: vi.fn(),
  testStoredCluster: vi.fn(),
  putClusterAccess: vi.fn(),
  markRbacApplied: vi.fn(),
  getMetricsSource: vi.fn(),
  putMetricsSource: vi.fn(),
  clearMetricsSource: vi.fn(),
  testMetricsSource: vi.fn(),
  getSizingSwitch: vi.fn(),
  putSizingSwitch: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  focusGrid: vi.fn(),
  tableKeys: vi.fn((..._a: unknown[]) => false),
  frameProps: null as any,
  toolbarProps: null as any,
  rowActionsProps: null as any,
  clusterDlgProps: null as any,
  primaryDlgProps: null as any,
  accessDlgProps: null as any,
  lookDlgProps: null as any,
  metricsDlgProps: null as any,
  alertsDlgProps: null as any,
  promotedDlgProps: null as any,
  confirmDlgProps: null as any,
  rbacDlgProps: null as any,
  editModalProps: null as any,
  glossaryProps: null as any,
  column: "",
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listAdminClusters: (...a: unknown[]) => h.listAdminClusters(...a),
  addCluster: (...a: unknown[]) => h.addCluster(...a),
  updateCluster: (...a: unknown[]) => h.updateCluster(...a),
  deleteCluster: (...a: unknown[]) => h.deleteCluster(...a),
  testNewCluster: (...a: unknown[]) => h.testNewCluster(...a),
  testStoredCluster: (...a: unknown[]) => h.testStoredCluster(...a),
  putClusterAccess: (...a: unknown[]) => h.putClusterAccess(...a),
  markRbacApplied: (...a: unknown[]) => h.markRbacApplied(...a),
  getMetricsSource: (...a: unknown[]) => h.getMetricsSource(...a),
  putMetricsSource: (...a: unknown[]) => h.putMetricsSource(...a),
  clearMetricsSource: (...a: unknown[]) => h.clearMetricsSource(...a),
  testMetricsSource: (...a: unknown[]) => h.testMetricsSource(...a),
  getSizingSwitch: (...a: unknown[]) => h.getSizingSwitch(...a),
  putSizingSwitch: (...a: unknown[]) => h.putSizingSwitch(...a),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../components/Lazy", () => ({
  lazyDialog: (_load: unknown, _what: string, _close: unknown) => (p: any) => {
    h.alertsDlgProps = p;
    return createNode("alerts-dlg");
  },
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...a: unknown[]) => h.tableKeys(...a),
  TableFrame: (p: any) => {
    h.frameProps = p;
    void p.error;
    return [p.bar ?? null, p.foot ?? null];
  },
}));

vi.mock("../components/AdminBar", () => ({
  ToolbarActions: (p: any) => {
    h.toolbarProps = p;
    return null;
  },
  RowActions: (p: any) => {
    h.rowActionsProps = p;
    return null;
  },
}));

vi.mock("../components/ClusterDialog", () => ({
  ClusterDialog: (p: any) => {
    h.clusterDlgProps = p;
    void p.cluster;
    void p.restricted;
    return null;
  },
}));

vi.mock("../components/PrimaryDialog", () => ({
  PrimaryDialog: (p: any) => {
    h.primaryDlgProps = p;
    void p.kubeconfig;
    void p.context;
    void p.managed;
    void p.restricted;
    return null;
  },
}));

vi.mock("../components/AccessDialog", () => ({
  AccessDialog: (p: any) => {
    h.accessDlgProps = p;
    void p.cluster;
    void p.restricted;
    return null;
  },
}));

vi.mock("../components/LookDialog", () => ({
  LookDialog: (p: any) => {
    h.lookDlgProps = p;
    void p.cluster;
    return null;
  },
}));

vi.mock("../components/MetricsDialog", () => ({
  MetricsDialog: (p: any) => {
    h.metricsDlgProps = p;
    void p.cluster;
    return null;
  },
}));

vi.mock("../components/AccountDialogs", () => ({
  PromotedLinksDialog: (p: any) => {
    h.promotedDlgProps = p;
    void p.links;
    return null;
  },
}));

vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (p: any) => {
    h.confirmDlgProps = p;
    void p.title;
    void p.confirmLabel;
    void p.danger;
    void p.typeName;
    return p.message ?? null;
  },
}));

vi.mock("../components/GlossaryDialog", () => ({
  columnUnderMouse: () => h.column,
  GlossaryDialog: (p: any) => {
    h.glossaryProps = p;
    void p.start;
    return null;
  },
}));

vi.mock("../components/EditModal", () => ({
  EditModal: (p: any) => {
    h.editModalProps = p;
    void p.title;
    void p.items;
    void p.note;
    return p.head.map((row: any) => row[1]);
  },
}));

vi.mock("../components/RbacDialog", () => ({
  RbacDialog: (p: any) => {
    h.rbacDlgProps = p;
    void p.cluster;
    void p.stale;
    void p.shared;
    void p.onApplied;
    void p.onFlash;
    return null;
  },
}));

function makeCluster(overrides: Partial<AdminCluster> = {}): AdminCluster {
  return {
    id: "prod",
    displayName: "Production",
    server: "https://prod.example.com:6443",
    mode: "impersonation",
    primary: false,
    status: "ok",
    version: "v1.30.0",
    access: [],
    rbacStale: false,
    ...overrides,
  };
}

function makeStore(opts: { state?: SettingsState | null; readOnly?: boolean } = {}) {
  const [state, setState] = createSignal<SettingsState | null>(
    opts.state === undefined
      ? {
          settings: [
            { key: "kubeconfig", group: "network", kind: "string", value: "/old/kc", default: "", source: "web", confirm: false, help: "" },
            { key: "context", group: "network", kind: "string", value: "old-ctx", default: "", source: "default", confirm: false, help: "" },
          ],
          restartedAt: "t1",
          file: "/data/settings.json",
          pending: null,
        }
      : opts.state,
  );
  const [error, setError] = createSignal<string | null>(null);
  const edits = new Map<string, string | null>();
  const requestSave = vi.fn();
  const store = {
    state,
    error,
    readOnly: () => opts.readOnly ?? false,
    changes: () => [...edits.entries()].map(([key, value]) => ({ key, value })),
    edit: vi.fn((s: SettingInfo, v: string | null) => edits.set(s.key, v)),
    unedit: vi.fn((k: string) => edits.delete(k)),
    requestSave,
  } as unknown as SettingsStore;
  return { store, setState, setError, edits, requestSave };
}

function setup(opts: { groups?: string[]; adminClusters?: string[]; mode?: string; store?: SettingsStore } = {}) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const navigate = vi.fn();
  const env = {
    me: {
      username: "admin",
      groups: opts.groups ?? ["k9w:super-admin"],
      adminClusters: opts.adminClusters,
      mode: opts.mode ?? "local",
      features: {},
      csrfToken: "",
    },
    router: { navigate },
    flash,
    setView: (v: ViewHandle | null) => {
      view = v;
    },
  } as unknown as Env;
  const s = opts.store ? { store: opts.store, setState: vi.fn(), setError: vi.fn(), edits: new Map(), requestSave: vi.fn() } : makeStore();
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(ClustersView as any, { store: s.store });
        },
      }) as any,
    root,
  );
  return { root, env, flash, navigate, storeWrap: s, view: () => view!, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.listAdminClusters.mockReset();
  h.addCluster.mockReset();
  h.updateCluster.mockReset();
  h.deleteCluster.mockReset();
  h.testNewCluster.mockReset();
  h.testStoredCluster.mockReset();
  h.putClusterAccess.mockReset();
  h.markRbacApplied.mockReset();
  h.withStepUp.mockImplementation((fn: () => Promise<unknown>) => fn());
  h.focusGrid.mockReset();
  h.tableKeys.mockReset().mockReturnValue(false);
  h.frameProps = null;
  h.toolbarProps = null;
  h.rowActionsProps = null;
  h.clusterDlgProps = null;
  h.primaryDlgProps = null;
  h.accessDlgProps = null;
  h.lookDlgProps = null;
  h.metricsDlgProps = null;
  h.alertsDlgProps = null;
  h.getMetricsSource.mockReset();
  h.putMetricsSource.mockReset();
  h.clearMetricsSource.mockReset();
  h.testMetricsSource.mockReset();
  h.promotedDlgProps = null;
  h.confirmDlgProps = null;
  h.rbacDlgProps = null;
  h.editModalProps = null;
  h.glossaryProps = null;
  h.column = "";
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("ClustersView", () => {
  it("loads clusters, renders banners/cellClass/rowActions/toolbar, handles periodic refresh, inflight coalescing, and non-admin state", async () => {
    const primary = makeCluster({ id: "default", displayName: "Primary", primary: true, mode: "shared", lastError: "dial timeout" });
    const remote = makeCluster({ id: "prod", rbacStale: true });

    let resolveFirst!: (v: unknown) => void;
    h.listAdminClusters
      .mockImplementationOnce(() => new Promise((r) => (resolveFirst = r)))
      .mockResolvedValue({ clusters: [primary, remote], writable: true });

    const t = setup();
    // While first load is inflight: background load is ignored, non-background sets reread=true
    await vi.advanceTimersByTimeAsync(60_000);
    t.view().act({ action: "clusterRefresh" } as Binding, {} as KeyboardEvent);
    expect(h.listAdminClusters).toHaveBeenCalledTimes(1);

    resolveFirst({ clusters: [primary, remote], writable: false, storeProblem: "read-only volume" });
    await vi.advanceTimersByTimeAsync(10);
    // reread triggered a second load
    expect(h.listAdminClusters).toHaveBeenCalledTimes(2);
    expect(textOf(t.root)).toContain("prod · RBAC manifest out of date — y view · apply with kubectl · mark applied");
    expect(textOf(t.root)).toContain("default · shared identity — Kubernetes audits them as the kubeconfig, not per user");
    expect(textOf(t.root)).toContain("dial timeout");
    expect(h.focusGrid).toHaveBeenCalled();

    // cellClass covers STATUS, MODE, and other columns
    expect(h.frameProps.cellClass("STATUS", "ok")).toBeTruthy();
    expect(h.frameProps.cellClass("MODE", "shared identity")).toBeTruthy();
    expect(h.frameProps.cellClass("NAME", "prod")).toBeUndefined();

    // rowActions for primary, remote, and unknown uid
    const rowRoot = createNode("ra");
    const d1 = render(() => h.frameProps.rowActions("default"), rowRoot);
    // One "edit" button per row; it opens the edit modal with the cluster's facts and actions.
    expect(h.rowActionsProps.items.map((i: any) => i.label)).toEqual(["edit"]);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.title).toBe("Edit cluster default");
    expect(h.editModalProps.note).toBeUndefined(); // the reread made the store writable again
    const primaryItems = h.editModalProps.items;
    expect(primaryItems.map((i: any) => i.label)).toEqual(["edit connection", "access", "mark", "metrics", "test", "delete"]);
    expect(primaryItems[5].hidden).toBe(true); // the primary has no delete
    expect(primaryItems[0].title).toBe("Edit the kubeconfig and context (e)");
    primaryItems[4].onClick(); // test on primary
    d1();
    await vi.advanceTimersByTimeAsync(10);
    const focused = h.focusGrid.mock.calls.length;
    h.editModalProps.onClose();
    expect(h.focusGrid.mock.calls.length).toBe(focused + 1);

    const d2 = render(() => h.frameProps.rowActions("prod"), rowRoot);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.title).toBe("Edit cluster prod");
    expect(h.editModalProps.items).toHaveLength(6);
    expect(h.editModalProps.items[5].hidden).toBe(false);
    expect(h.editModalProps.items[0].title).toBe("Edit (e)");
    h.editModalProps.onClose();
    d2();

    // Trigger alerts dialog via key n (not in the row menu or old edit modal).
    t.view().act({ action: "clusterAlerts" } as Binding, {} as KeyboardEvent);
    expect(h.alertsDlgProps?.cluster?.id).toBe("prod");
    h.alertsDlgProps.onCancel();

    const d3 = render(() => h.frameProps.rowActions("missing"), rowRoot);
    expect(h.rowActionsProps.items).toEqual([]);
    d3();

    // tableKeys short-circuit
    h.tableKeys.mockReturnValueOnce(true);
    t.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    expect(h.clusterDlgProps).toBeNull();

    // Toolbar clicks & onActivate (open cluster)
    h.toolbarProps.items[0].onClick();
    expect(h.clusterDlgProps?.cluster).toBeUndefined();
    h.clusterDlgProps.onCancel();
    h.toolbarProps.items[1].onClick();
    expect(h.accessDlgProps?.cluster.id).toBe("prod"); // the row the last edit button selected
    h.accessDlgProps.onCancel();

    h.frameProps.onActivate();
    expect(t.navigate).toHaveBeenCalledWith(expect.objectContaining({ cluster: "prod" }));

    t.dispose();

    // Non-admin user gets error banner, empty rowActions, and no clusters ctx
    h.listAdminClusters.mockReset();
    const tNon = setup({ groups: ["k9w:viewer"] });
    expect(h.listAdminClusters).not.toHaveBeenCalled();
    expect(h.frameProps.error).toContain("cluster administration is for members");
    expect(tNon.view().ctxs).not.toContain("clusters");
    const dNon = render(() => h.frameProps.rowActions("default"), rowRoot);
    expect(h.rowActionsProps.items).toEqual([]);
    dNon();
    tNon.dispose();
  });

  it("handles primary cluster edit via settingsStore (loading, unchanged, save, error, cancel)", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary], writable: true });

    // Store still loading
    const loadingStore = makeStore({ state: null });
    const t0 = setup({ store: loadingStore.store });
    await vi.advanceTimersByTimeAsync(10);
    t0.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    expect(t0.flash).toHaveBeenLastCalledWith("the settings are still loading", "warn");
    t0.dispose();

    // Loaded store: unchanged -> warn; changed + reset web setting -> requestSave + onAfter; store error -> flash & drop
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    expect(h.primaryDlgProps).toBeTruthy();

    // Unchanged values
    h.primaryDlgProps.onSave({ kubeconfig: "/old/kc", context: "old-ctx" });
    expect(t.flash).toHaveBeenLastCalledWith("the connection is unchanged", "warn");

    // Change kubeconfig to "" (source=web -> reset to null) and context to "new-ctx"
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.primaryDlgProps.onSave({ kubeconfig: "", context: "new-ctx" });
    expect(t.storeWrap.requestSave).toHaveBeenCalledTimes(1);
    const [onAfter, onCancel] = t.storeWrap.requestSave.mock.calls[0]!;
    onAfter();
    expect(h.listAdminClusters).toHaveBeenCalled();

    // Trigger store error while primaryEdits is active
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.primaryDlgProps.onSave({ kubeconfig: "/new/kc", context: "old-ctx" });
    t.storeWrap.setError("restart failed");
    expect(t.flash).toHaveBeenLastCalledWith("restart failed", "err");

    // Cancel callback drops edits cleanly even when called twice
    onCancel();

    // Missing setting keys in store are skipped gracefully
    t.storeWrap.setState({ settings: [], restartedAt: "t1", file: "", pending: null });
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.primaryDlgProps.onSave({ kubeconfig: "/x", context: "y" });
    expect(t.flash).toHaveBeenLastCalledWith("the connection is unchanged", "warn");

    t.dispose();
  });

  it("handles add/edit/test/access/look/rbac/delete dialogs and all API error codes", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    const remote = makeCluster({ id: "prod", rbacStale: true });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary, remote], writable: true });

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);

    // Primary cannot be deleted (target() warns)
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("primary cluster"), "warn");

    // Select remote "prod"
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "prod");

    // Test stored cluster: ok+impersonate (info), ok+warnings (warn), and all adminError branches
    const okTest: ClusterTest = { ok: true, canImpersonate: true, mode: "impersonation", version: "v1.30", warnings: [] };
    h.testStoredCluster.mockResolvedValueOnce(okTest);
    t.view().act({ action: "clusterTest" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("prod:"), "info");

    h.testStoredCluster.mockResolvedValueOnce({ ...okTest, warnings: ["slow"] });
    t.view().act({ action: "clusterTest" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("(slow)"), "warn");

    for (const err of [
      new ApiError(401, "stepup_required", "step up"),
      new ApiError(403, "admin_required", "admin only"),
      new ApiError(503, "clusters_unavailable", "store offline"),
      new ApiError(500, "internal", "boom"),
      new Error("network down"),
    ]) {
      h.testStoredCluster.mockRejectedValueOnce(err);
      t.view().act({ action: "clusterTest" } as Binding, {} as KeyboardEvent);
      await vi.advanceTimersByTimeAsync(10);
      expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("test prod:"), "err");
    }

    // Add cluster form: onTest (new), onRbac, onSave errors (failedTest, invalid_cluster, cluster_exists, stepup_required, generic), and success
    t.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    const form = {
      id: "stage",
      displayName: "Staging",
      server: "https://stage.example.com",
      auth: "token" as const,
      token: "tok",
      ca: "",
      cert: "",
      key: "",
      kubeconfig: "",
      context: "",
      insecure: false,
      label: "",
      color: "",
    };
    h.testNewCluster.mockResolvedValueOnce(okTest);
    await expect(h.clusterDlgProps.onTest(form)).resolves.toEqual(okTest);

    // Open generic RBAC manifest from add dialog (cluster undefined -> "")
    h.clusterDlgProps.onRbac();
    expect(h.rbacDlgProps?.cluster).toBeUndefined();
    expect(h.rbacDlgProps?.onApplied).toBeUndefined();
    h.rbacDlgProps.onCancel();

    const failTestErr = new ApiError(502, "cluster_unreachable", "502 test failed", undefined, { test: { ok: false, error: "refused" } });
    h.addCluster.mockRejectedValueOnce(failTestErr);
    expect(await h.clusterDlgProps.onSave(form, false)).toEqual(expect.objectContaining({ test: { ok: false, error: "refused" } }));

    h.addCluster.mockRejectedValueOnce(new ApiError(400, "invalid_cluster", "bad url"));
    expect(await h.clusterDlgProps.onSave(form, false)).toEqual({ text: "bad url" });

    h.addCluster.mockRejectedValueOnce(new ApiError(409, "cluster_exists", "exists"));
    expect(await h.clusterDlgProps.onSave(form, false)).toEqual({ field: "id", text: "a cluster with this id already exists" });

    h.addCluster.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await h.clusterDlgProps.onSave(form, false)).toEqual({ text: "cancelled: saving needs a two-factor verification" });

    h.addCluster.mockRejectedValueOnce(new Error("500 oops"));
    expect(await h.clusterDlgProps.onSave(form, false)).toEqual({ text: "oops" });

    h.addCluster.mockResolvedValueOnce({ cluster: makeCluster({ id: "stage" }) });
    expect(await h.clusterDlgProps.onSave(form, true)).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("cluster stage added: :ctx stage opens it");

    // Edit cluster form: onTest (stored), onSave success
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.testStoredCluster.mockResolvedValueOnce(okTest);
    await expect(h.clusterDlgProps.onTest(form)).resolves.toEqual(okTest);
    h.updateCluster.mockResolvedValueOnce({ cluster: remote });
    expect(await h.clusterDlgProps.onSave(form, false)).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("cluster prod saved");

    // Access dialog: stepup error, generic error, success (non-stale), success (stale + promoted links -> onClose opens RBAC)
    t.view().act({ action: "clusterAccess" } as Binding, {} as KeyboardEvent);
    h.putClusterAccess.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await h.accessDlgProps.onSave([])).toContain("two-factor verification");
    h.putClusterAccess.mockRejectedValueOnce(new Error("500 bad"));
    expect(await h.accessDlgProps.onSave([])).toBe("bad");

    h.putClusterAccess.mockResolvedValueOnce({ cluster: { ...remote, rbacStale: false } });
    expect(await h.accessDlgProps.onSave([])).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("access to prod saved");

    // Calling onAccessSave when dlg is no longer "access" returns null
    expect(await h.accessDlgProps.onSave([])).toBeNull();

    t.view().act({ action: "clusterAccess" } as Binding, {} as KeyboardEvent);
    h.putClusterAccess.mockResolvedValueOnce({
      cluster: { ...remote, rbacStale: true },
      promoted: [{ username: "bob", link: "https://k9w/setup/1", expiresAt: "2026-12-06T00:00:00Z" }],
    });
    expect(await h.accessDlgProps.onSave([])).toBeNull();
    expect(h.promotedDlgProps?.links).toHaveLength(1);
    h.promotedDlgProps.onClose();
    expect(h.rbacDlgProps?.cluster).toBe("prod");

    // RBAC dialog onApplied: success and failure
    h.markRbacApplied.mockResolvedValueOnce({});
    expect(await h.rbacDlgProps.onApplied()).toBe(true);
    expect(t.flash).toHaveBeenLastCalledWith("prod: the RBAC manifest is recorded as applied");

    h.markRbacApplied.mockRejectedValueOnce(new Error("denied"));
    expect(await h.rbacDlgProps.onApplied()).toBe(false);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("mark applied:"), "err");
    h.rbacDlgProps.onCancel();

    // clusterRbac action directly
    t.view().act({ action: "clusterRbac" } as Binding, {} as KeyboardEvent);
    expect(h.rbacDlgProps?.cluster).toBe("prod");
    h.rbacDlgProps.onCancel();

    // Look dialog: stepup error, generic error, success, and stale call
    t.view().act({ action: "clusterLook" } as Binding, {} as KeyboardEvent);
    h.updateCluster.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await h.lookDlgProps.onSave({ label: "PROD", color: "red" })).toContain("two-factor verification");
    h.updateCluster.mockRejectedValueOnce(new Error("500 fail"));
    expect(await h.lookDlgProps.onSave({ label: "PROD", color: "red" })).toBe("fail");
    h.updateCluster.mockResolvedValueOnce({ cluster: remote });
    expect(await h.lookDlgProps.onSave({ label: "PROD", color: "red" })).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("header label of prod saved"));
    expect(await h.lookDlgProps.onSave({ label: "PROD", color: "red" })).toBeNull();

    // Metrics source dialog: load, save (stepup, error, success), test without the secret in the config, remove
    t.view().act({ action: "clusterMetrics" } as Binding, {} as KeyboardEvent);
    expect(h.metricsDlgProps.cluster.id).toBe("prod");
    h.getMetricsSource.mockResolvedValueOnce({ cluster: "prod", source: "none", writable: true });
    await h.metricsDlgProps.load();
    expect(h.getMetricsSource).toHaveBeenCalledWith("prod");
    const mbody = { kind: "prometheus", url: "http://prom:9090", authType: "bearer", insecureSkipTLSVerify: false, secret: "tok" };
    h.putMetricsSource.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await h.metricsDlgProps.onSave(mbody)).toContain("two-factor verification");
    h.putMetricsSource.mockRejectedValueOnce(new Error("400 url: required"));
    expect(await h.metricsDlgProps.onSave(mbody)).toBe("url: required");
    h.putMetricsSource.mockResolvedValueOnce({});
    expect(await h.metricsDlgProps.onSave(mbody)).toBeNull();
    expect(h.putMetricsSource).toHaveBeenLastCalledWith("prod", mbody);
    expect(t.flash).toHaveBeenLastCalledWith("metrics source of prod saved");
    expect(await h.metricsDlgProps.onSave(mbody)).toBeNull();
    t.view().act({ action: "clusterMetrics" } as Binding, {} as KeyboardEvent);
    h.testMetricsSource.mockResolvedValueOnce({ ok: true });
    await h.metricsDlgProps.onTest(mbody);
    expect(h.testMetricsSource).toHaveBeenCalledWith("prod", { config: { kind: "prometheus", url: "http://prom:9090", authType: "bearer", insecureSkipTLSVerify: false }, secret: "tok" });
    h.clearMetricsSource.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await h.metricsDlgProps.onClear()).toContain("two-factor verification");
    h.clearMetricsSource.mockRejectedValueOnce(new Error("500 broken"));
    expect(await h.metricsDlgProps.onClear()).toBe("broken");
    h.clearMetricsSource.mockResolvedValueOnce({});
    expect(await h.metricsDlgProps.onClear()).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("metrics source of prod removed");
    expect(await h.metricsDlgProps.onClear()).toBeNull();
    expect(await h.metricsDlgProps.onTest(mbody)).toBeUndefined();

    // Delete dialog: cancel, confirm success, confirm error
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    expect(h.confirmDlgProps?.typeName).toBe("prod");
    h.confirmDlgProps.onCancel();

    h.deleteCluster.mockResolvedValueOnce({});
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("cluster prod deleted");

    h.deleteCluster.mockRejectedValueOnce(new Error("cannot delete"));
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("delete:"), "err");

    t.dispose();
  });

  it("handles restricted cluster-admin, read-only store, empty list, load errors, and stale unmount", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    const remote = makeCluster({ id: "prod" });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary, remote], writable: true });

    // Restricted cluster admin (not super-admin, but has adminClusters)
    const tr = setup({ groups: ["k9w:viewer"], adminClusters: ["prod"] });
    await vi.advanceTimersByTimeAsync(10);

    tr.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("add cluster:"), "warn");
    tr.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("Press m for the label and colour"), "warn");
    tr.view().act({ action: "clusterRbac" } as Binding, {} as KeyboardEvent);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("RBAC YAML:"), "warn");

    // Select remote prod: delete is forbidden for restricted admin; edit sends only displayName/label/color
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "prod");
    tr.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("delete cluster: prod:"), "warn");

    tr.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.updateCluster.mockResolvedValueOnce({ cluster: remote });
    await h.clusterDlgProps.onSave({
      id: "prod",
      displayName: "  New Prod  ",
      server: "https://ignored",
      auth: "token",
      token: "",
      ca: "",
      cert: "",
      key: "",
      kubeconfig: "",
      context: "",
      insecure: false,
      label: "PROD",
      color: "red",
    }, false);
    expect(h.updateCluster).toHaveBeenCalledWith("prod", { displayName: "New Prod", label: "PROD", color: "red" });
    tr.dispose();

    // Read-only store (writable: false without storeProblem -> default message)
    h.listAdminClusters.mockResolvedValueOnce({ clusters: [remote], writable: false });
    const tro = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(tro.root)).toContain("the clusters cannot be saved here");
    tro.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    expect(tro.flash).toHaveBeenLastCalledWith(expect.stringContaining("the clusters cannot be saved here"), "err");
    tro.dispose();

    // Load error on first load + empty list actions
    h.listAdminClusters.mockRejectedValueOnce(new Error("server down"));
    const te = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the clusters: server down");
    for (const a of ["clusterEdit", "clusterAccess", "clusterLook", "clusterMetrics", "clusterAlerts", "clusterTest", "clusterDelete", "select"]) {
      te.view().act({ action: a } as Binding, {} as KeyboardEvent);
    }
    te.view().act({ action: "clusterRbac" } as Binding, {} as KeyboardEvent);
    expect(h.rbacDlgProps?.cluster).toBeUndefined();
    te.dispose();

    // Stale resolve and reject after cleanup
    let resLate!: (v: unknown) => void;
    h.listAdminClusters.mockImplementationOnce(() => new Promise((r) => (resLate = r)));
    const ts1 = setup();
    ts1.dispose();
    resLate({ clusters: [remote], writable: true });
    await vi.advanceTimersByTimeAsync(10);

    let rejLate!: (e: unknown) => void;
    h.listAdminClusters.mockImplementationOnce(() => new Promise((_, rej) => (rejLate = rej)));
    const ts2 = setup();
    ts2.dispose();
    rejLate(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
  });
});

describe("ClustersView notices, glossary and edit modal", () => {
  const ev = () => ({ preventDefault: vi.fn() });

  it("chips move the cursor, (i) opens the glossary on the column under the mouse, read-only titles and marks", async () => {
    const a = makeCluster({ id: "a", rbacStale: true, mode: "shared", label: "PROD", color: "red" });
    const b = makeCluster({ id: "b", rbacStale: true });
    h.listAdminClusters.mockResolvedValue({ clusters: [a, b], writable: false });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).toContain("Read-only: the clusters cannot be saved here. Changes are disabled.");
    expect(h.toolbarProps.items[0].title).toBe("Cannot add: the clusters cannot be saved here");
    expect(h.toolbarProps.items[1].title).toBe("Cannot change: the clusters cannot be saved here");

    // The stale notice names a and b (a comma between), the shared one names a.
    const chips = findAll(t.root, "button").filter((x) => x.props.class === "cl-chip");
    expect(chips.map(textOf)).toEqual(["a", "b", "a"]);
    expect(textOf(t.root)).toContain("aPROD,b");
    const md = ev();
    chips[1]!.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    const focused = h.focusGrid.mock.calls.length;
    chips[1]!.props.onClick();
    expect(h.frameProps.m.selectedKey()).toBe("b");
    expect(h.focusGrid.mock.calls.length).toBe(focused + 1);

    // "(i) more" and "ⓘ Columns (i)": the glossary, on the page of the column under the mouse.
    const links = findAll(t.root, "button").filter((x) => x.props.class === "linklike");
    expect(links.map(textOf)).toEqual(["ⓘ Columns (i)", "(i) more", "(i) more"]);
    for (const l of links) l.props.onMouseDown(ev());
    h.column = "STATUS";
    links[1]!.props.onClick();
    expect(h.glossaryProps.title).toBe("Clusters: columns and terms");
    expect(h.glossaryProps.start).toBe(pageOfColumn(CLUSTER_PAGES, "STATUS"));
    expect(h.glossaryProps.start).toBeGreaterThan(0);
    h.glossaryProps.onClose();
    h.column = "";
    links[0]!.props.onClick();
    expect(h.glossaryProps.start).toBe(0);
    h.glossaryProps.onClose();

    // MARK cells: the colour of the row's cluster, none for an empty cell.
    expect(h.frameProps.cellClass("MARK", "PROD", "a")).toBe(`cl-markc ${lookClass("red")}`);
    expect(h.frameProps.cellClass("MARK", "X", "nope")).toBe("cl-markc");
    expect(h.frameProps.cellClass("MARK", "", "a")).toBeUndefined();
    expect(h.frameProps.cellClass("RBAC", "stale", "a")).toBe(rbacClass("stale"));

    // The edit modal of a: its mark, the read-only note.
    const ra = createNode("ra");
    const d = render(() => h.frameProps.rowActions("a"), ra);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.note).toBe("Read-only: the clusters cannot be saved here.");
    expect(textOf(t.root)).toContain("PROD");
    expect(textOf(t.root)).not.toContain("none (m sets one)");
    d();

    // a is gone on the next read: its modal closes; b's has no mark.
    h.listAdminClusters.mockResolvedValue({ clusters: [b], writable: false, storeProblem: "disk full" });
    t.view().act({ action: "clusterRefresh" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).not.toContain("PROD");
    const d2 = render(() => h.frameProps.rowActions("b"), ra);
    h.rowActionsProps.items[0].onClick();
    expect(textOf(t.root)).toContain("none (m sets one)");
    expect(h.editModalProps.note).toBe("Read-only: disk full.");
    d2();

    // A later read that fails keeps the rows and says why.
    h.listAdminClusters.mockRejectedValue(new Error("down"));
    t.view().act({ action: "clusterRefresh" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the clusters");
    expect(h.frameProps.m.selectedKey()).toBe("b");
    t.dispose();
  });

  it("a shared-identity test that passes is info; a restricted admin's edit modal and empty name; other save errors", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    const remote = makeCluster({ id: "prod" });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary, remote], writable: true });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "prod");
    h.testStoredCluster.mockResolvedValueOnce({ ok: true, canImpersonate: false, mode: "shared", version: "v1.30", warnings: [] });
    t.view().act({ action: "clusterTest" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("prod:"), "info");

    // A save refused for another reason: the server's words.
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    const form = h.clusterDlgProps;
    h.updateCluster.mockRejectedValueOnce(new ApiError(500, "internal", "broken"));
    expect(await form.onSave({ id: "prod", displayName: "P", server: "https://p", auth: "token", token: "", ca: "", cert: "", key: "", kubeconfig: "", context: "", insecure: false, label: "", color: "" }, false)).toEqual({ text: "broken" });
    // The form's test after it closed: there is no stored cluster to test, so it tests the values as new.
    h.clusterDlgProps.onCancel();
    h.testNewCluster.mockResolvedValueOnce({ ok: true });
    await form.onTest({ id: "prod", displayName: "", server: "https://p", auth: "token", token: "", ca: "", cert: "", key: "", kubeconfig: "", context: "", insecure: false, label: "", color: "" });
    expect(h.testNewCluster).toHaveBeenCalledTimes(1);
    t.dispose();

    const tr = setup({ groups: ["k9w:viewer"], adminClusters: ["default", "prod"] });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.toolbarProps.items[0].title).toBe(CONNECTION_ADMIN_ONLY);
    const ra = createNode("ra");
    const d1 = render(() => h.frameProps.rowActions("default"), ra);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.items[0]).toMatchObject({ label: "edit connection", title: CONNECTION_ADMIN_ONLY, disabled: true });
    d1();
    const d2 = render(() => h.frameProps.rowActions("prod"), ra);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.items[5]).toMatchObject({ label: "delete", title: CONNECTION_ADMIN_ONLY, disabled: true, hidden: false });
    d2();
    // A blank name is sent as no name.
    tr.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.updateCluster.mockResolvedValueOnce({ cluster: remote });
    await h.clusterDlgProps.onSave({ id: "prod", displayName: "   ", server: "", auth: "token", token: "", ca: "", cert: "", key: "", kubeconfig: "", context: "", insecure: false, label: "", color: "" }, false);
    expect(h.updateCluster).toHaveBeenLastCalledWith("prod", { displayName: undefined, label: undefined, color: undefined });
    tr.dispose();
  });

  it("the right-sizing switch (R): confirm, step-up, result and errors; a cluster admin only looks at the source", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    const remote = makeCluster({ id: "prod" });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary, remote], writable: true });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);

    h.getSizingSwitch.mockResolvedValueOnce({ enabled: false, source: "deployment", deploymentEnabled: false });
    t.view().act({ action: "clusterSizing" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.confirmDlgProps).toBeTruthy();
    h.putSizingSwitch.mockResolvedValueOnce({ enabled: true });
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.putSizingSwitch).toHaveBeenLastCalledWith(true);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("right-sizing is on"));

    h.getSizingSwitch.mockResolvedValueOnce({ enabled: true, source: "web", deploymentEnabled: false });
    t.view().act({ action: "clusterSizing" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    h.putSizingSwitch.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.putSizingSwitch).toHaveBeenLastCalledWith(false);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("two-factor verification"), "warn");

    h.getSizingSwitch.mockRejectedValueOnce(new Error("500 broken"));
    t.view().act({ action: "clusterSizing" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("right-sizing:"), "warn");
    t.dispose();

    const tr = setup({ groups: ["k9w:viewer"], adminClusters: ["prod"] });
    await vi.advanceTimersByTimeAsync(10);
    h.getMetricsSource.mockResolvedValueOnce({ cluster: "prod", source: "override", override: { kind: "victoria" }, writable: false });
    tr.view().act({ action: "clusterMetrics" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("victoria"), "info");
    expect(h.metricsDlgProps).toBeNull();
    tr.dispose();
  });
});

describe("ClustersView: the sizing switch and the metrics look, for those who may not set them", () => {
  const act = (t: { view: () => ViewHandle }, action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);

  it("R is refused to a cluster admin, and a failure of the switch says what the server said", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    const remote = makeCluster({ id: "prod" });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary, remote], writable: true });
    const tr = setup({ groups: ["k9w:viewer"], adminClusters: ["prod"] });
    await vi.advanceTimersByTimeAsync(10);
    act(tr, "clusterSizing");
    expect(tr.flash).toHaveBeenLastCalledWith("right-sizing on or off: only members of k9w:super-admin can switch it", "warn");
    expect(h.getSizingSwitch).not.toHaveBeenCalled();
    tr.dispose();

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    h.getSizingSwitch.mockResolvedValueOnce({ enabled: true, enabledSource: "deployment", deploymentEnabled: true });
    act(t, "clusterSizing");
    await vi.advanceTimersByTimeAsync(10);
    const box = createNode("box");
    render(() => h.confirmDlgProps.message, box);
    expect(textOf(box)).toContain("the default of the deployment; the chart value is on");
    expect(h.confirmDlgProps.confirmLabel).toBe("Turn off");
    h.putSizingSwitch.mockRejectedValueOnce(new Error("500 the store is read-only"));
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("right-sizing: the store is read-only", "err");
    t.dispose();
  });

  it("a cluster admin looks at the metrics source: the deployment's, none, one with a kind or without, or why not", async () => {
    const remote = makeCluster({ id: "prod" });
    h.listAdminClusters.mockResolvedValue({ clusters: [remote], writable: true });
    const tr = setup({ groups: ["k9w:viewer"], adminClusters: ["prod"] });
    await vi.advanceTimersByTimeAsync(10);
    const look = async (v: unknown) => {
      h.getMetricsSource.mockResolvedValueOnce(v);
      act(tr, "clusterMetrics");
      await vi.advanceTimersByTimeAsync(10);
    };
    await look({ cluster: "prod", source: "default", writable: false });
    expect(tr.flash).toHaveBeenLastCalledWith("metrics source of prod: the deployment's Prometheus. Only members of k9w:super-admin set or test it.", "info");
    await look({ cluster: "prod", source: "none", writable: false });
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("metrics source of prod: none."), "info");
    await look({ cluster: "prod", source: "override", writable: false });
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("metrics source of prod: set."), "info");
    h.getMetricsSource.mockRejectedValueOnce(new Error("403 forbidden"));
    act(tr, "clusterMetrics");
    await vi.advanceTimersByTimeAsync(10);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("metrics source: "), "warn");
    // the edit modal of a row that is not there offers nothing
    const ra = createNode("ra");
    const d = render(() => h.frameProps.rowActions("nope"), ra);
    expect(h.rowActionsProps.items).toEqual([]);
    d();
    tr.dispose();
  });
});
