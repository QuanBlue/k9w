import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type AdminCluster, type ClusterTest, type SettingInfo, type SettingsState } from "../api";
import type { Binding } from "../keys";
import { CONNECTION_ADMIN_ONLY } from "../access";
import { adminRoute } from "../admin";
import { takeSettingFocus } from "../adminSettings";
import { lookClass, presetClusterEdit, rbacClass, takeClusterEditPreset } from "../clusters";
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
  getClusterSizing: vi.fn(),
  putClusterSizing: vi.fn(),
  getClusterAI: vi.fn(),
  putClusterAI: vi.fn(),
  getClusterDebug: vi.fn(),
  putClusterDebug: vi.fn(),
  testClusterDebug: vi.fn(),
  resetClusterDebug: vi.fn(),
  checkClusterAccess: vi.fn(),
  getClusterTraffic: vi.fn(),
  putClusterTraffic: vi.fn(),
  getClusterSecurity: vi.fn(),
  putClusterSecurity: vi.fn(),
  getMe: vi.fn(),
  listAlertsOverview: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  focusGrid: vi.fn(),
  tableKeys: vi.fn((..._a: unknown[]) => false),
  frameProps: null as any,
  toolbarProps: null as any,
  rowActionsProps: null as any,
  clusterDlgProps: null as any,
  editModalProps: null as any,
  alertsPanelProps: null as any,
  alertsSave: vi.fn<() => Promise<string | null>>(),
  alertsDiscard: vi.fn(),
  promotedDlgProps: null as any,
  confirmDlgProps: null as any,
  rbacDlgProps: null as any,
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
  getClusterSizing: (...a: unknown[]) => h.getClusterSizing(...a),
  putClusterSizing: (...a: unknown[]) => h.putClusterSizing(...a),
  getClusterAI: (...a: unknown[]) => h.getClusterAI(...a),
  putClusterAI: (...a: unknown[]) => h.putClusterAI(...a),
  getClusterDebug: (...a: unknown[]) => h.getClusterDebug(...a),
  putClusterDebug: (...a: unknown[]) => h.putClusterDebug(...a),
  testClusterDebug: (...a: unknown[]) => h.testClusterDebug(...a),
  resetClusterDebug: (...a: unknown[]) => h.resetClusterDebug(...a),
  checkClusterAccess: (...a: unknown[]) => h.checkClusterAccess(...a),
  getMe: (...a: unknown[]) => h.getMe(...a),
}));

vi.mock("../traffic", async (orig) => ({
  ...(await orig<typeof import("../traffic")>()),
  getClusterTraffic: (...a: unknown[]) => h.getClusterTraffic(...a),
  putClusterTraffic: (...a: unknown[]) => h.putClusterTraffic(...a),
}));

vi.mock("../security", async (orig) => ({
  ...(await orig<typeof import("../security")>()),
  getClusterSecurity: (...a: unknown[]) => h.getClusterSecurity(...a),
  putClusterSecurity: (...a: unknown[]) => h.putClusterSecurity(...a),
}));

vi.mock("./alerts/api", async (orig) => ({
  ...(await orig<typeof import("./alerts/api")>()),
  listAlertsOverview: (...a: unknown[]) => h.listAlertsOverview(...a),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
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

vi.mock("../components/ClusterEditModal", () => ({
  ClusterEditModal: (p: any) => {
    h.editModalProps = p;
    void p.cluster;
    void p.initialTab;
    void p.restricted;
    void p.writable;
    void p.storeProblem;
    void p.kubeconfig;
    void p.context;
    void p.settingsLoading;
    void p.managed;
    void p.onFlash;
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

vi.mock("./alerts/ClusterAlertsPanel", () => ({
  default: (p: any) => {
    h.alertsPanelProps = p;
    void p.onFlash;
    p.ref?.({ isDirty: () => false, save: h.alertsSave, discard: h.alertsDiscard, focus: () => {} });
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
  h.getMetricsSource.mockReset();
  h.putMetricsSource.mockReset();
  h.clearMetricsSource.mockReset();
  h.testMetricsSource.mockReset();
  h.getClusterSizing.mockReset();
  h.putClusterSizing.mockReset();
  h.getClusterAI.mockReset();
  h.putClusterAI.mockReset();
  h.listAlertsOverview.mockReset().mockResolvedValue({ clusters: [], superAdmin: true });
  h.withStepUp.mockImplementation((fn: () => Promise<unknown>) => fn());
  h.focusGrid.mockReset();
  h.tableKeys.mockReset().mockReturnValue(false);
  h.frameProps = null;
  h.toolbarProps = null;
  h.rowActionsProps = null;
  h.clusterDlgProps = null;
  h.editModalProps = null;
  h.alertsPanelProps = null;
  h.alertsSave.mockReset().mockResolvedValue(null);
  h.alertsDiscard.mockReset();
  h.promotedDlgProps = null;
  h.confirmDlgProps = null;
  h.rbacDlgProps = null;
  h.glossaryProps = null;
  h.column = "";
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const SAMPLE_FORM = {
  id: "stage",
  displayName: "Staging",
  mode: "token" as const,
  server: "https://stage.example.com",
  token: "tok",
  caData: "",
  clientCert: "",
  clientKey: "",
  kubeconfig: "",
  context: "",
  insecure: false,
  label: "",
  color: "",
};

describe("ClustersView", () => {
  it("loads clusters, renders banners/cellClass/rowActions/toolbar, handles periodic refresh, inflight coalescing, and non-admin state", async () => {
    const primary = makeCluster({ id: "default", displayName: "Primary", primary: true, mode: "shared", lastError: "dial timeout" });
    const remote = makeCluster({ id: "prod", rbacStale: true });

    let resolveFirst!: (v: unknown) => void;
    h.listAdminClusters
      .mockImplementationOnce(() => new Promise((r) => (resolveFirst = r)))
      .mockResolvedValue({ clusters: [primary, remote], writable: true });

    const t = setup();
    await vi.advanceTimersByTimeAsync(60_000);
    t.view().act({ action: "clusterRefresh" } as Binding, {} as KeyboardEvent);
    expect(h.listAdminClusters).toHaveBeenCalledTimes(1);

    resolveFirst({ clusters: [primary, remote], writable: false, storeProblem: "read-only volume" });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listAdminClusters).toHaveBeenCalledTimes(2);
    expect(textOf(t.root)).toContain("prod · RBAC manifest out of date — y view · apply with kubectl · mark applied");
    expect(textOf(t.root)).toContain("default · shared identity — Kubernetes audits them as the kubeconfig, not per user");
    expect(textOf(t.root)).toContain("dial timeout");
    expect(h.focusGrid).toHaveBeenCalled();

    // cellClass covers STATUS, MODE, ALERTS, and other columns
    expect(h.frameProps.cellClass("STATUS", "ok")).toBeTruthy();
    expect(h.frameProps.cellClass("MODE", "shared identity")).toBeTruthy();
    expect(h.frameProps.cellClass("ALERTS", "on")).toBe("cl-ok");
    expect(h.frameProps.cellClass("ALERTS", "off")).toBe("cl-bad");
    expect(h.frameProps.cellClass("NAME", "prod")).toBeUndefined();

    // rowActions for primary, remote, and unknown uid: clicking edit opens unified ClusterEditModal on general tab
    const rowRoot = createNode("ra");
    const d1 = render(() => h.frameProps.rowActions("default"), rowRoot);
    expect(h.rowActionsProps.items.map((i: any) => i.label)).toEqual(["edit"]);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.cluster.id).toBe("default");
    expect(h.editModalProps.initialTab).toBe("general");
    expect(h.editModalProps.writable).toBe(true);
    const focused = h.focusGrid.mock.calls.length;
    h.editModalProps.onClose();
    expect(h.focusGrid.mock.calls.length).toBe(focused + 1);
    d1();

    const d2 = render(() => h.frameProps.rowActions("prod"), rowRoot);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.cluster.id).toBe("prod");
    expect(h.editModalProps.initialTab).toBe("general");
    h.editModalProps.onClose();
    d2();

    // Trigger alerts tab via key n (not in the row menu).
    t.view().act({ action: "clusterAlerts" } as Binding, {} as KeyboardEvent);
    expect(h.editModalProps?.cluster?.id).toBe("prod");
    expect(h.editModalProps?.initialTab).toBe("alerts");
    const alertsTab = h.editModalProps.extraTabs?.[0];
    expect(alertsTab).toMatchObject({ id: "alerts", label: "Alerts", shortcut: "n" });
    expect(alertsTab.dirty()).toBe(false);
    // Before mounting lazy panel, save resolves null and discard is safe.
    expect(await alertsTab.save()).toBeNull();
    alertsTab.discard();
    // Mount lazy panel inside Suspense and exercise ref callbacks + dirty tracking.
    const tabRoot = createNode("tab");
    const dt = render(() => alertsTab.render(), tabRoot);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.alertsPanelProps?.cluster?.id).toBe("prod");
    expect(h.alertsPanelProps?.embedded).toBe(true);
    h.alertsPanelProps.onDirtyChange(true);
    expect(alertsTab.dirty()).toBe(true);
    expect(await alertsTab.save()).toBeNull();
    expect(h.alertsSave).toHaveBeenCalledTimes(1);
    alertsTab.discard();
    expect(h.alertsDiscard).toHaveBeenCalledTimes(1);
    expect(alertsTab.dirty()).toBe(false);
    dt();
    h.editModalProps.onClose();

    const d3 = render(() => h.frameProps.rowActions("missing"), rowRoot);
    expect(h.rowActionsProps.items).toEqual([]);
    d3();

    // tableKeys short-circuit
    h.tableKeys.mockReturnValueOnce(true);
    t.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    expect(h.clusterDlgProps).toBeNull();

    // Toolbar: only Add (Access lives in Edit > Access), which opens ClusterDialog
    expect(h.toolbarProps.items).toHaveLength(1);
    h.toolbarProps.items[0].onClick();
    expect(h.clusterDlgProps?.cluster).toBeUndefined();
    h.clusterDlgProps.onCancel();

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

  it("handles primary cluster edit via ClusterEditModal + settingsStore (loading, unchanged, save, error, cancel)", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary], writable: true });

    // Store still loading: modal still opens with settingsLoading=true so other tabs work
    const loadingStore = makeStore({ state: null });
    const t0 = setup({ store: loadingStore.store });
    await vi.advanceTimersByTimeAsync(10);
    t0.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    expect(h.editModalProps.cluster.id).toBe("default");
    expect(h.editModalProps.settingsLoading).toBe(true);
    t0.dispose();

    // Loaded store: unchanged -> warn; changed + reset web setting -> requestSave + onAfter; store error -> flash & drop
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    expect(h.editModalProps.settingsLoading).toBe(false);

    h.editModalProps.onSavePrimary({ kubeconfig: "/old/kc", context: "old-ctx" });
    expect(t.flash).toHaveBeenLastCalledWith("the connection is unchanged", "warn");

    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.editModalProps.onSavePrimary({ kubeconfig: "", context: "new-ctx" });
    expect(t.storeWrap.requestSave).toHaveBeenCalledTimes(1);
    const [onAfter, onCancel] = t.storeWrap.requestSave.mock.calls[0]!;
    onAfter();
    expect(h.listAdminClusters).toHaveBeenCalled();

    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.editModalProps.onSavePrimary({ kubeconfig: "/new/kc", context: "old-ctx" });
    t.storeWrap.setError("restart failed");
    expect(t.flash).toHaveBeenLastCalledWith("restart failed", "err");
    onCancel();

    // Missing setting keys in store are skipped gracefully
    t.storeWrap.setState({ settings: [], restartedAt: "t1", file: "", pending: null });
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.editModalProps.onSavePrimary({ kubeconfig: "/x", context: "y" });
    expect(t.flash).toHaveBeenLastCalledWith("the connection is unchanged", "warn");

    t.dispose();
  });

  it("opens ClusterEditModal on the right tab for e/x/m/p/R/y shortcuts and wires all callbacks & error codes", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    const remote = makeCluster({ id: "prod", rbacStale: true });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary, remote], writable: true });

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);

    // Primary cannot be deleted
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("primary cluster"), "warn");

    // Select remote "prod"
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "prod");

    // Test stored cluster via key `t`: ok, warnings, shared, and all adminError branches
    const okTest: ClusterTest = { ok: true, canImpersonate: true, mode: "impersonation", version: "v1.30", warnings: [] };
    h.testStoredCluster.mockResolvedValueOnce(okTest);
    t.view().act({ action: "clusterTest" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("prod:"), "info");

    h.testStoredCluster.mockResolvedValueOnce({ ...okTest, canImpersonate: false, mode: "shared" });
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

    // Add cluster form (a): onTest, onRbac, all error codes, and success
    t.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    h.testNewCluster.mockResolvedValueOnce(okTest);
    await expect(h.clusterDlgProps.onTest(SAMPLE_FORM)).resolves.toEqual(okTest);

    h.clusterDlgProps.onRbac();
    expect(h.rbacDlgProps?.cluster).toBeUndefined();
    expect(h.rbacDlgProps?.onApplied).toBeUndefined();
    h.rbacDlgProps.onCancel();

    const failTestErr = new ApiError(502, "cluster_unreachable", "502 test failed", undefined, { test: { ok: false, error: "refused" } });
    h.addCluster.mockRejectedValueOnce(failTestErr);
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, false)).toEqual(expect.objectContaining({ test: { ok: false, error: "refused" } }));
    h.addCluster.mockRejectedValueOnce(new ApiError(400, "invalid_cluster", "bad url"));
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, false)).toEqual({ text: "bad url" });
    h.addCluster.mockRejectedValueOnce(new ApiError(409, "cluster_exists", "exists"));
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, false)).toEqual({ field: "id", text: "a cluster with this id already exists" });
    h.addCluster.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, false)).toEqual({ text: "cancelled: saving needs a two-factor verification" });
    h.addCluster.mockRejectedValueOnce(new ApiError(500, "internal", "disk full"));
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, false)).toEqual({ text: "disk full" });
    h.addCluster.mockRejectedValueOnce(new Error("500 oops"));
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, false)).toEqual({ text: "oops" });
    h.addCluster.mockResolvedValueOnce({ cluster: makeCluster({ id: "stage" }) });
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, true)).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("cluster stage added: :ctx stage opens it", "ok");

    // Shortcuts open the modal on each corresponding tab
    for (const [action, tab] of [
      ["clusterEdit", "general"],
      ["clusterAccess", "access"],
      ["clusterLook", "look"],
      ["clusterMetrics", "metrics"],
      ["clusterSizing", "rightsizing"],
      ["clusterRbac", "rbac"],
    ] as const) {
      t.view().act({ action } as Binding, {} as KeyboardEvent);
      expect(h.editModalProps.cluster.id).toBe("prod");
      expect(h.editModalProps.initialTab).toBe(tab);
    }

    // Exercise every callback wired into ClusterEditModal
    const em = h.editModalProps;

    expect(em.inCluster).toBe(false);

    // onTestCluster (null = stored, form = form body)
    h.testStoredCluster.mockResolvedValueOnce(okTest);
    await expect(em.onTestCluster(null)).resolves.toEqual(okTest);
    expect(h.testStoredCluster).toHaveBeenLastCalledWith("prod");

    h.testStoredCluster.mockResolvedValueOnce(okTest);
    await expect(em.onTestCluster(SAMPLE_FORM)).resolves.toEqual(okTest);
    expect(h.testStoredCluster).toHaveBeenLastCalledWith("prod", expect.objectContaining({ server: "https://stage.example.com" }));

    // onSaveGeneral: all error variants + success
    h.updateCluster.mockRejectedValueOnce(failTestErr);
    expect(await em.onSaveGeneral(SAMPLE_FORM, false)).toEqual(expect.objectContaining({ test: { ok: false, error: "refused" } }));
    h.updateCluster.mockRejectedValueOnce(new ApiError(400, "invalid_cluster", "bad server"));
    expect(await em.onSaveGeneral(SAMPLE_FORM, false)).toEqual({ text: "bad server" });
    h.updateCluster.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await em.onSaveGeneral(SAMPLE_FORM, false)).toEqual({ text: "cancelled: saving needs a two-factor verification" });
    h.updateCluster.mockRejectedValueOnce(new ApiError(500, "internal", "broken"));
    expect(await em.onSaveGeneral(SAMPLE_FORM, false)).toEqual({ text: "broken" });
    h.updateCluster.mockResolvedValueOnce({ cluster: remote });
    expect(await em.onSaveGeneral(SAMPLE_FORM, false)).toBeNull();

    // onSaveAccess: stepup, error, success with promoted links
    h.putClusterAccess.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await em.onSaveAccess([])).toEqual({ error: "cancelled: saving needs a two-factor verification" });
    h.putClusterAccess.mockRejectedValueOnce(new Error("500 bad"));
    expect(await em.onSaveAccess([])).toEqual({ error: "bad" });
    const links = [{ username: "bob", link: "https://k9w/setup/1", expiresAt: "2026-12-06T00:00:00Z" }];
    h.putClusterAccess.mockResolvedValueOnce({ cluster: { ...remote, rbacStale: true }, promoted: links });
    expect(await em.onSaveAccess([])).toEqual({ rbacStale: true, promoted: links });

    // onSaveLook: stepup, error, success
    h.updateCluster.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await em.onSaveLook({ label: "PROD", color: "red" })).toContain("two-factor verification");
    h.updateCluster.mockRejectedValueOnce(new Error("500 fail"));
    expect(await em.onSaveLook({ label: "PROD", color: "red" })).toBe("fail");
    h.updateCluster.mockResolvedValueOnce({ cluster: remote });
    expect(await em.onSaveLook({ label: "PROD", color: "red" })).toBeNull();

    // Metrics: load, save, test, clear
    h.getMetricsSource.mockResolvedValueOnce({ cluster: "prod", source: "none", writable: true });
    await em.onLoadMetrics();
    expect(h.getMetricsSource).toHaveBeenCalledWith("prod");

    const mbody = { kind: "prometheus" as const, url: "http://prom:9090", authType: "bearer" as const, insecureSkipTLSVerify: false, secret: "tok" };
    h.putMetricsSource.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await em.onSaveMetrics(mbody)).toContain("two-factor verification");
    h.putMetricsSource.mockRejectedValueOnce(new Error("400 url: required"));
    expect(await em.onSaveMetrics(mbody)).toBe("url: required");
    h.putMetricsSource.mockResolvedValueOnce({});
    expect(await em.onSaveMetrics(mbody)).toBeNull();

    h.testMetricsSource.mockResolvedValueOnce({ ok: true });
    await em.onTestMetrics(mbody);
    expect(h.testMetricsSource).toHaveBeenCalledWith("prod", {
      config: { kind: "prometheus", url: "http://prom:9090", authType: "bearer", insecureSkipTLSVerify: false },
      secret: "tok",
    });

    h.clearMetricsSource.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await em.onClearMetrics()).toContain("two-factor verification");
    h.clearMetricsSource.mockRejectedValueOnce(new Error("500 broken"));
    expect(await em.onClearMetrics()).toBe("broken");
    h.clearMetricsSource.mockResolvedValueOnce({});
    expect(await em.onClearMetrics()).toBeNull();

    // Right-sizing: load, save (stepup, error, success) per cluster
    h.getClusterSizing.mockResolvedValueOnce({ enabled: false, enabledSource: "deployment", deploymentEnabled: false });
    await em.onLoadSizing();
    expect(h.getClusterSizing).toHaveBeenCalledWith("prod");

    h.putClusterSizing.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await em.onSaveSizing(true)).toEqual({ error: "cancelled: saving needs a two-factor verification" });
    h.putClusterSizing.mockRejectedValueOnce(new Error("500 store read-only"));
    expect(await em.onSaveSizing(true)).toEqual({ error: "store read-only" });
    h.putClusterSizing.mockResolvedValueOnce({ enabled: true });
    expect(await em.onSaveSizing(true)).toEqual({ enabled: true });
    expect(h.putClusterSizing).toHaveBeenLastCalledWith("prod", true);

    // AI Assistant: load, save (stepup, error, success) per cluster
    h.getClusterAI.mockResolvedValueOnce({ cluster: "prod", mode: "all", models: [], availableModels: [], aiEnabled: true, writable: true });
    await em.onLoadAI();
    expect(h.getClusterAI).toHaveBeenCalledWith("prod");

    h.putClusterAI.mockRejectedValueOnce(new ApiError(401, "stepup_required", "stepup"));
    expect(await em.onSaveAI({ mode: "off" })).toEqual({ error: "cancelled: saving needs a two-factor verification" });
    h.putClusterAI.mockRejectedValueOnce(new Error("500 ai denied"));
    expect(await em.onSaveAI({ mode: "off" })).toEqual({ error: "ai denied" });
    const aiSaved = { cluster: "prod", mode: "off" as const, models: [], availableModels: [], aiEnabled: true, writable: true };
    h.putClusterAI.mockResolvedValueOnce(aiSaved);
    expect(await em.onSaveAI({ mode: "off" })).toEqual({ view: aiSaved });
    expect(h.putClusterAI).toHaveBeenLastCalledWith("prod", { mode: "off" });

    // RBAC mark applied: success and failure
    h.markRbacApplied.mockResolvedValueOnce({});
    expect(await em.onMarkRbacApplied()).toBe(true);
    expect(t.flash).toHaveBeenLastCalledWith("prod: the RBAC manifest is recorded as applied", "ok");

    h.markRbacApplied.mockRejectedValueOnce(new Error("denied"));
    expect(await em.onMarkRbacApplied()).toBe(false);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("mark applied:"), "err");

    // onSaved: flash, promoted links opening RBAC tab after close, and partial save with promoted links without then
    em.onClose();
    em.onSaved({ saved: ["access"], allDone: true, rbacStale: true, promoted: links });
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("access to prod saved; its RBAC manifest is out of date"), "warn");
    expect(h.promotedDlgProps?.links).toEqual(links);
    h.promotedDlgProps.onClose();
    expect(h.editModalProps.cluster.id).toBe("prod");
    expect(h.editModalProps.initialTab).toBe("rbac");

    // Saving AI policy refreshes the assistant model info dynamically.
    em.onSaved({ saved: ["ai"], allDone: true });
    await vi.advanceTimersByTimeAsync(10);

    // Partial save with promoted links (no then -> closing promoted leaves edit modal open)
    em.onSaved({ saved: [], allDone: false, promoted: links });
    h.promotedDlgProps.onClose();

    // Promoted links with no open dlg restores focus to grid
    em.onClose();
    em.onSaved({ saved: ["access"], allDone: true, rbacStale: false, promoted: links });
    const fBefore = h.focusGrid.mock.calls.length;
    h.promotedDlgProps.onClose();
    expect(h.focusGrid.mock.calls.length).toBe(fBefore + 1);

    // Delete dialog: cancel, confirm success, confirm error
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    expect(h.confirmDlgProps?.typeName).toBe("prod");
    h.confirmDlgProps.onCancel();

    h.deleteCluster.mockResolvedValueOnce({});
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("cluster prod deleted", "ok");

    h.deleteCluster.mockRejectedValueOnce(new Error("cannot delete"));
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    h.confirmDlgProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("delete:"), "err");

    t.dispose();
  });

  it("handles restricted cluster-admin permissions, read-only store, empty list, load errors, and stale unmount", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    const remote = makeCluster({ id: "prod" });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary, remote], writable: true });

    const tr = setup({ groups: ["k9w:viewer"], adminClusters: ["default", "prod"] });
    await vi.advanceTimersByTimeAsync(10);

    // Restricted admin cannot add, open Right-sizing, open RBAC YAML, or delete
    tr.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("add cluster:"), "warn");
    tr.view().act({ action: "clusterSizing" } as Binding, {} as KeyboardEvent);
    expect(tr.flash).toHaveBeenLastCalledWith("right-sizing on or off: only members of k9w:super-admin can switch it", "warn");
    tr.view().act({ action: "clusterRbac" } as Binding, {} as KeyboardEvent);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("RBAC YAML:"), "warn");

    // Primary edit opens modal in restricted mode (so Access / Label & colour / Metrics are still reachable)
    tr.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    expect(h.editModalProps.cluster.id).toBe("default");
    expect(h.editModalProps.restricted).toBe(true);
    expect(h.editModalProps.settingsLoading).toBe(false);

    // Metrics shortcut opens modal on metrics tab (read-only inside modal)
    tr.view().act({ action: "clusterMetrics" } as Binding, {} as KeyboardEvent);
    expect(h.editModalProps.initialTab).toBe("metrics");
    expect(h.editModalProps.restricted).toBe(true);

    // Remote prod: delete forbidden; General save sends ONLY displayName (trimmed or undefined)
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "prod");
    tr.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    expect(tr.flash).toHaveBeenLastCalledWith(expect.stringContaining("delete cluster: prod:"), "warn");

    tr.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    h.updateCluster.mockResolvedValueOnce({ cluster: remote });
    await h.editModalProps.onSaveGeneral({ ...SAMPLE_FORM, displayName: "  New Prod  ", label: "PROD", color: "red" }, false);
    expect(h.updateCluster).toHaveBeenLastCalledWith("prod", { displayName: "New Prod" });

    h.updateCluster.mockResolvedValueOnce({ cluster: remote });
    await h.editModalProps.onSaveGeneral({ ...SAMPLE_FORM, displayName: "   " }, false);
    expect(h.updateCluster).toHaveBeenLastCalledWith("prod", { displayName: undefined });

    expect(h.toolbarProps.items[0].title).toBe(CONNECTION_ADMIN_ONLY);
    tr.dispose();

    // Read-only store (writable: false without storeProblem -> default message)
    h.listAdminClusters.mockResolvedValueOnce({ clusters: [remote], writable: false });
    const tro = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(tro.root)).toContain("the clusters cannot be saved here");
    tro.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    expect(tro.flash).toHaveBeenLastCalledWith(expect.stringContaining("the clusters cannot be saved here"), "err");
    tro.dispose();

    // Load error on first load + empty list actions (y opens generic RbacDialog)
    h.listAdminClusters.mockRejectedValueOnce(new Error("server down"));
    const te = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the clusters: server down");
    for (const a of ["clusterEdit", "clusterAccess", "clusterLook", "clusterMetrics", "clusterAlerts", "clusterSizing", "clusterTest", "clusterDelete", "select"]) {
      te.view().act({ action: a } as Binding, {} as KeyboardEvent);
    }
    te.view().act({ action: "clusterRbac" } as Binding, {} as KeyboardEvent);
    expect(h.rbacDlgProps?.cluster).toBeUndefined();
    h.rbacDlgProps.onCancel();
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

describe("ClustersView notices, glossary and read-only modal", () => {
  const ev = () => ({ preventDefault: vi.fn() });

  it("chips move the cursor, (i) opens the glossary on the column under the mouse, read-only titles and marks", async () => {
    const a = makeCluster({ id: "a", rbacStale: true, mode: "shared", label: "PROD", color: "red" });
    const b = makeCluster({ id: "b", rbacStale: true });
    h.listAdminClusters.mockResolvedValue({ clusters: [a, b], writable: false });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).toContain("Read-only: the clusters cannot be saved here. Changes are disabled.");
    expect(h.toolbarProps.items[0].title).toBe("Cannot add: the clusters cannot be saved here");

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

    expect(h.frameProps.cellClass("MARK", "PROD", "a")).toBe(`cl-markc ${lookClass("red")}`);
    expect(h.frameProps.cellClass("MARK", "X", "nope")).toBe("cl-markc");
    expect(h.frameProps.cellClass("MARK", "", "a")).toBeUndefined();
    expect(h.frameProps.cellClass("RBAC", "stale", "a")).toBe(rbacClass("stale"));

    // Read-only store passes writable=false and storeProblem to ClusterEditModal
    const ra = createNode("ra");
    const d = render(() => h.frameProps.rowActions("a"), ra);
    h.rowActionsProps.items[0].onClick();
    expect(h.editModalProps.writable).toBe(false);
    expect(h.editModalProps.cluster.id).toBe("a");
    d();

    // Cluster list refreshes with storeProblem and removes "a" -> modal fallback keeps "a" safely
    h.listAdminClusters.mockResolvedValue({ clusters: [b], writable: false, storeProblem: "disk full" });
    t.view().act({ action: "clusterRefresh" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.editModalProps.storeProblem).toBe("disk full");

    // Promoted links then-callback when cluster was removed falls back to captured cluster
    const links2 = [{ username: "u", link: "https://k9w/setup/2", expiresAt: "2026-12-06T00:00:00Z" }];
    h.editModalProps.onSaved({ saved: ["access"], allDone: true, rbacStale: true, promoted: links2 });
    h.promotedDlgProps.onClose();
    expect(h.editModalProps.cluster.id).toBe("a");
    expect(h.editModalProps.initialTab).toBe("rbac");

    // A later read that fails keeps the rows and says why
    h.listAdminClusters.mockRejectedValue(new Error("down"));
    t.view().act({ action: "clusterRefresh" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the clusters");
    expect(h.frameProps.m.selectedKey()).toBe("b");

    // Non-existent row returns empty rowActions
    const dMiss = render(() => h.frameProps.rowActions("nope"), ra);
    expect(h.rowActionsProps.items).toEqual([]);
    dMiss();

    t.dispose();
  });

  it("populates alerts map, handles alerts overview errors, wires Alerts tab onChanged/onOpenSetting, opens cluster edit preset, and guards deleting managed clusters", async () => {
    const primary = makeCluster({ id: "default", primary: true });
    const managed = makeCluster({ id: "cfg", managed: true });
    const prod = makeCluster({ id: "prod" });

    // Non-empty alerts overview populates alertsMap; Alerts tab wires onChanged and super-admin onOpenSetting.
    h.listAlertsOverview.mockResolvedValueOnce({
      superAdmin: true,
      clusters: [{ cluster: "prod", primary: false, enabled: true, enabledSource: "web", deploymentEnabled: false, tokenSet: true, linked: true, open: 2 }],
    });
    h.listAdminClusters.mockResolvedValue({ clusters: [primary, prod, managed], writable: true });
    presetClusterEdit({ clusterId: "prod", tab: "rightsizing" });

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.editModalProps?.cluster?.id).toBe("prod");
    expect(h.editModalProps?.initialTab).toBe("rightsizing");
    h.editModalProps.onClose();

    // Open Alerts tab as super-admin: invoke onChanged and onOpenSetting.
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "prod");
    t.view().act({ action: "clusterAlerts" } as Binding, {} as KeyboardEvent);
    const alertsTab = h.editModalProps.extraTabs?.[0];
    const tabRoot = createNode("tab");
    const dt = render(() => alertsTab.render(), tabRoot);
    await vi.advanceTimersByTimeAsync(10);
    const loadsBefore = h.listAdminClusters.mock.calls.length;
    h.alertsPanelProps.onChanged();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listAdminClusters.mock.calls.length).toBeGreaterThan(loadsBefore);
    h.alertsPanelProps.onOpenSetting("feature-ai");
    expect(takeSettingFocus()).toBe("feature-ai");
    expect(t.navigate).toHaveBeenCalledWith(adminRoute("server"));
    dt();

    // Config-managed clusters cannot be deleted from the UI.
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "cfg");
    t.view().act({ action: "clusterDelete" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("managed by --clusters-config"), "warn");
    t.dispose();

    // Alerts overview failure is swallowed; preset without clusterId falls back to primary; restricted admin omits onOpenSetting.
    h.listAlertsOverview.mockRejectedValueOnce(new Error("alerts down"));
    presetClusterEdit({ clusterId: "", tab: "alerts" });
    const tr = setup({ groups: ["k9w:viewer"], adminClusters: ["default", "prod"] });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.editModalProps?.cluster?.id).toBe("default");
    expect(h.editModalProps?.initialTab).toBe("alerts");
    const rTabRoot = createNode("rtab");
    const drt = render(() => h.editModalProps.extraTabs?.[0].render(), rTabRoot);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.alertsPanelProps.onOpenSetting).toBeUndefined();
    drt();
    takeClusterEditPreset();
    tr.dispose();
  });

  it("wires ClusterEditModal Debug tab load/save/test/openSetting and refreshes /api/me on debug save", async () => {
    const prod = makeCluster({ id: "prod" });
    h.listAdminClusters.mockResolvedValue({ clusters: [prod], writable: true });
    h.getClusterDebug.mockResolvedValueOnce({
      enabled: false,
      nodeEnabled: false,
      nodeNamespace: "default",
      source: "default",
      execEnabled: true,
      globalEnabled: true,
      writable: true,
      canEdit: true,
    });
    h.putClusterDebug.mockResolvedValueOnce({
      enabled: true,
      nodeEnabled: true,
      nodeNamespace: "ops-debug",
      source: "web",
      execEnabled: true,
      globalEnabled: true,
      writable: true,
      canEdit: true,
    });
    h.testClusterDebug.mockResolvedValueOnce({ cluster: "prod", nodeNamespace: "ops-debug", ok: true, checks: [] });
    h.getMe.mockResolvedValueOnce({ auth: true, user: "admin", groups: ["k9w:super-admin"] });

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);

    const loaded = await h.editModalProps.onLoadDebug();
    expect(h.getClusterDebug).toHaveBeenCalledWith("prod");
    expect(loaded.nodeNamespace).toBe("default");

    const saved = await h.editModalProps.onSaveDebug({ enabled: true, nodeEnabled: true, nodeNamespace: "ops-debug" });
    expect(h.putClusterDebug).toHaveBeenCalledWith("prod", { enabled: true, nodeEnabled: true, nodeNamespace: "ops-debug" });
    expect(saved.view.enabled).toBe(true);

    const tested = await h.editModalProps.onTestDebug("ops-debug");
    expect(h.testClusterDebug).toHaveBeenCalledWith("prod", "ops-debug");
    expect(tested.ok).toBe(true);

    h.editModalProps.onSaved({ saved: ["debug"], allDone: true });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getMe).toHaveBeenCalledWith({ background: true, cluster: "prod" });

    h.editModalProps.onOpenSetting("feature-debug");
    expect(takeSettingFocus()).toBe("feature-debug");
    expect(t.navigate).toHaveBeenCalledWith(adminRoute("server"));
    t.dispose();
  });
});

describe("ClustersView: traffic and debug settings of a cluster", () => {
  const stepup = () => new ApiError(401, "stepup_required", "stepup");
  const needs2fa = { error: "cancelled: saving needs a two-factor verification" };

  async function openEdit() {
    h.listAdminClusters.mockResolvedValue({ clusters: [makeCluster({ id: "prod" })], writable: true });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "clusterEdit" } as Binding, {} as KeyboardEvent);
    return { ...t, em: h.editModalProps };
  }

  it("loads and saves traffic settings, saying why a save failed", async () => {
    const t = await openEdit();
    h.getClusterTraffic.mockResolvedValueOnce({ enabled: false });
    await expect(t.em.onLoadTraffic()).resolves.toEqual({ enabled: false });
    expect(h.getClusterTraffic).toHaveBeenCalledWith("prod");
    h.putClusterTraffic.mockRejectedValueOnce(stepup()).mockRejectedValueOnce(new Error("500 source down")).mockResolvedValueOnce({ enabled: true });
    expect(await t.em.onSaveTraffic({ enabled: true })).toEqual(needs2fa);
    expect(await t.em.onSaveTraffic({ enabled: true })).toEqual({ error: "source down" });
    expect(await t.em.onSaveTraffic({ enabled: true })).toEqual({ view: { enabled: true } });
    expect(h.putClusterTraffic).toHaveBeenLastCalledWith("prod", { enabled: true });
    t.dispose();
  });

  it("loads and saves security check settings, saying why a save failed", async () => {
    const t = await openEdit();
    h.getClusterSecurity.mockResolvedValueOnce({ enabled: false });
    await expect(t.em.onLoadSecurity()).resolves.toEqual({ enabled: false });
    expect(h.getClusterSecurity).toHaveBeenCalledWith("prod");
    h.putClusterSecurity.mockRejectedValueOnce(stepup()).mockRejectedValueOnce(new Error("500 forbidden")).mockResolvedValueOnce({ enabled: true });
    expect(await t.em.onSaveSecurity({ enabled: true })).toEqual(needs2fa);
    expect(await t.em.onSaveSecurity({ enabled: true })).toEqual({ error: "forbidden" });
    expect(await t.em.onSaveSecurity({ enabled: true })).toEqual({ view: { enabled: true } });
    expect(h.putClusterSecurity).toHaveBeenLastCalledWith("prod", { enabled: true });
    t.dispose();
  });

  it("saves and resets debug settings, saying why it failed", async () => {
    const t = await openEdit();
    h.putClusterDebug.mockReset().mockRejectedValueOnce(stepup()).mockRejectedValueOnce(new Error("500 read-only"));
    expect(await t.em.onSaveDebug({ enabled: true })).toEqual(needs2fa);
    expect(await t.em.onSaveDebug({ enabled: true })).toEqual({ error: "read-only" });

    h.resetClusterDebug.mockResolvedValueOnce({ source: "default" });
    expect(await t.em.onResetDebug()).toEqual({ view: { source: "default" } });
    // An empty answer: the settings are read again.
    h.resetClusterDebug.mockResolvedValueOnce(null);
    h.getClusterDebug.mockReset().mockResolvedValueOnce({ source: "helm" });
    expect(await t.em.onResetDebug()).toEqual({ view: { source: "helm" } });
    h.resetClusterDebug.mockRejectedValueOnce(stepup()).mockRejectedValueOnce(new Error("500 nope"));
    expect(await t.em.onResetDebug()).toEqual(needs2fa);
    expect(await t.em.onResetDebug()).toEqual({ error: "nope" });
    t.dispose();
  });

  it("asks the server about the cluster's access rights", async () => {
    const t = await openEdit();
    h.checkClusterAccess.mockResolvedValueOnce({ checks: [] });
    await t.em.onCheckAccess(true);
    expect(h.checkClusterAccess).toHaveBeenCalledWith("prod", { refresh: true });
    t.dispose();
  });

  it("tests the stored metrics source when the form is unchanged", async () => {
    const t = await openEdit();
    h.testMetricsSource.mockResolvedValueOnce({ ok: true });
    await t.em.onTestMetrics(null);
    expect(h.testMetricsSource).toHaveBeenCalledWith("prod");
    t.dispose();
  });

  it("reads the cluster's features again after traffic settings change, and keeps quiet if that fails", async () => {
    const t = await openEdit();
    h.getMe.mockReset().mockRejectedValueOnce(new Error("offline"));
    t.em.onSaved({ saved: ["traffic"], allDone: true });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getMe).toHaveBeenCalledWith({ background: true, cluster: "prod" });
    expect(t.flash).not.toHaveBeenCalledWith(expect.stringContaining("offline"), expect.anything());
    t.dispose();
  });
});

describe("ClustersView: presets with nothing to match and failures without a code", () => {
  const stepupNeeded = new ApiError(401, "stepup_required", "stepup");

  it("opens the first cluster when the preset names none that is there, and nothing when there is none", async () => {
    h.listAdminClusters.mockResolvedValue({ clusters: [makeCluster({ id: "a" }), makeCluster({ id: "b" })], writable: true });
    presetClusterEdit({ clusterId: "gone", tab: "general" });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.editModalProps.cluster.id).toBe("a");
    t.dispose();

    h.editModalProps = null;
    h.listAdminClusters.mockResolvedValue({ clusters: [], writable: true });
    presetClusterEdit({ clusterId: "gone", tab: "general" });
    const u = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.editModalProps).toBeNull();
    u.dispose();
  });

  it("keeps the dialog's cluster after it left the list, and words a failed add or save", async () => {
    h.listAdminClusters.mockResolvedValue({ clusters: [makeCluster({ id: "prod" })], writable: true });
    presetClusterEdit({ clusterId: "prod", tab: "alerts" });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    const tab = createNode("tab");
    const dt = render(() => h.editModalProps.extraTabs[0].render(), tab);
    await vi.advanceTimersByTimeAsync(10);
    h.listAdminClusters.mockResolvedValue({ clusters: [], writable: true });
    h.alertsPanelProps.onChanged();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.alertsPanelProps.cluster.id).toBe("prod");
    h.updateCluster.mockRejectedValueOnce(new Error("503 gone"));
    expect(await h.editModalProps.onSaveGeneral(SAMPLE_FORM, false)).toEqual({ text: "gone" });
    dt();
    h.editModalProps.onClose();
    t.view().act({ action: "clusterAdd" } as Binding, {} as KeyboardEvent);
    h.addCluster.mockRejectedValueOnce(stepupNeeded);
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, false)).toEqual({ text: "cancelled: saving needs a two-factor verification" });
    h.addCluster.mockRejectedValueOnce(new ApiError(500, "internal", "disk full"));
    expect(await h.clusterDlgProps.onSave(SAMPLE_FORM, false)).toEqual({ text: "disk full" });
    t.dispose();
  });

  it("offers a cluster admin no way to the server settings", async () => {
    h.listAdminClusters.mockResolvedValue({ clusters: [makeCluster({ id: "prod" })], writable: true });
    presetClusterEdit({ clusterId: "prod", tab: "general" });
    const t = setup({ groups: ["k9w:viewer"], adminClusters: ["prod"] });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.editModalProps.onOpenSetting).toBeUndefined();
    t.dispose();
  });
});
