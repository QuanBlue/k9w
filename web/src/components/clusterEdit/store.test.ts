// The Edit cluster modal's store, slices and save order, driven without the view.
import { createRoot } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type AdminCluster, type ClusterAIView, type ClusterDebugView, type MetricsView } from "../../api";
import type { TrafficAdmin } from "../../traffic";
import type { ClusterEditExtraTab } from "../clusterEdit";
import { createClusterEditStore } from "./store";
import { entriesOf, rowOf, type ClusterEditModalProps } from "./types";

const h = vi.hoisted(() => ({
  users: vi.fn(async () => ({ users: [{ username: "alice" }] })),
  groups: vi.fn(async () => ({ groups: [{ name: "team-a" }] })),
  namespaces: vi.fn(async () => ["dev", "prod"]),
  reset: vi.fn(async (_c: string): Promise<unknown> => ({})),
}));
vi.mock("../../api", async (orig) => ({
  ...(await orig<typeof import("../../api")>()),
  listUsers: () => h.users(),
  listGroups: () => h.groups(),
  getNamespaces: () => h.namespaces(),
  resetClusterDebug: (c: string) => h.reset(c),
}));
vi.mock("../../auth/stepup", () => ({ withStepUp: <T>(fn: () => Promise<T>) => fn() }));

const remote: AdminCluster = {
  id: "prod",
  displayName: "Production",
  server: "https://prod:6443",
  authKind: "token",
  primary: false,
  status: "ok",
  mode: "impersonation",
  access: [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }],
};
const primary: AdminCluster = { ...remote, id: "default", primary: true, accessNamespaces: ["dev", "ops"] };

const debugView = (over: Partial<ClusterDebugView> = {}): ClusterDebugView => ({
  enabled: false,
  nodeEnabled: false,
  nodeNamespace: "default",
  source: "default",
  execEnabled: true,
  globalEnabled: true,
  writable: true,
  canEdit: true,
  ...over,
});
const trafficView = (over: Partial<TrafficAdmin> = {}): TrafficAdmin =>
  ({ cluster: "prod", enabled: false, enabledSource: "deployment", deploymentEnabled: false, source: "auto", sourceSource: "deployment", writable: true, ...over }) as TrafficAdmin;
const aiView = (over: Partial<ClusterAIView> = {}): ClusterAIView => ({
  cluster: "prod",
  mode: "all",
  models: [],
  availableModels: [{ ref: "p/m1", label: "M1", provider: "p" }],
  aiEnabled: true,
  writable: true,
  ...over,
});
const metricsView = (over: Partial<MetricsView> = {}): MetricsView => ({
  cluster: "prod",
  source: "override",
  override: { url: "http://old:9090", authType: "none", insecureSkipTLSVerify: false },
  writable: true,
  ...over,
});

const flush = () => new Promise<void>((r) => setTimeout(r, 0));
const disposers: (() => void)[] = [];

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal("document", { querySelectorAll: () => [], getElementById: () => null });
});
afterEach(() => {
  disposers.splice(0).forEach((d) => d());
  vi.unstubAllGlobals();
});

function setup(over: Partial<ClusterEditModalProps> = {}) {
  const props: ClusterEditModalProps = {
    cluster: remote,
    writable: true,
    onTestCluster: vi.fn(async () => ({ ok: true }) as never),
    onSaveGeneral: vi.fn(async () => null),
    onSavePrimary: vi.fn(),
    onSaveAccess: vi.fn(async () => ({})),
    onSaveLook: vi.fn(async () => null),
    onLoadMetrics: vi.fn(async () => metricsView()),
    onSaveMetrics: vi.fn(async () => null),
    onTestMetrics: vi.fn(async () => ({ ok: true, tookMs: 1 }) as never),
    onClearMetrics: vi.fn(async () => null),
    onLoadSizing: vi.fn(async () => ({ enabled: false, enabledSource: "deployment" as const, deploymentEnabled: false, writable: true })),
    onSaveSizing: vi.fn(async (enabled: boolean) => ({ enabled })),
    onMarkRbacApplied: vi.fn(async () => true),
    onSaved: vi.fn(),
    onFlash: vi.fn(),
    onClose: vi.fn(),
    ...over,
  };
  const store = createRoot((dispose) => {
    disposers.push(dispose);
    return createClusterEditStore(props);
  });
  return { store, props };
}

/** Opens a tab and lets its loaders answer. */
async function open(s: ReturnType<typeof setup>, tab: Parameters<ReturnType<typeof setup>["store"]["selectTab"]>[0]) {
  s.store.selectTab(tab);
  await flush();
}

describe("access rows", () => {
  it("adds a typed namespace to the entry without a predicate to accept drafts", () => {
    const row = { ...rowOf({ subject: "user", name: "bo", role: "viewer", namespaces: ["a"] }), draft: " b " };
    expect(entriesOf([row])[0]!.namespaces).toEqual(["a", "b"]);
    expect(entriesOf([row], () => false)[0]!.namespaces).toEqual(["a"]);
  });

  it("flags an invalid draft with its row number and ignores a commit on a missing row", () => {
    const { store } = setup();
    store.acAddRow();
    store.acPatch(1, { name: "bo", draft: "Bad_NS" });
    expect(store.acDraftProblem()).toContain("row 2: namespace \"Bad_NS\"");
    store.acCommit(99);
    store.acPatch(1, { draft: "fine" });
    expect(store.acDraftProblem()).toBe("");
    expect(store.acNsOptions(99)).toEqual([]);
  });

  it("keeps the blocked namespace note while the draft still names it and drops it once changed", () => {
    const { store } = setup({ cluster: primary });
    store.acAddRow();
    store.acPatch(1, { name: "bo", draft: "zzz" });
    store.acCommit(1);
    expect(store.acWantedNs()).toBe("zzz");
    store.acPatch(1, { draft: "zzz " });
    expect(store.acWantedNs()).toBe("zzz");
    store.acPatch(1, { draft: "de" });
    expect(store.acWantedNs()).toBe("");
    expect(store.acNonExistentNs()).toBe("");
  });

  it("on Done commits an acceptable draft, or drops it and notes why", async () => {
    h.namespaces.mockResolvedValueOnce(["dev"]);
    const { store } = setup({ cluster: primary });
    store.ensureAccessHints();
    await flush();
    store.acAddRow();
    store.acPatch(1, { name: "bo", draft: "dev" });
    store.acDoneEditing(1);
    expect(store.acRows()[1]!.namespaces).toEqual(["dev"]);

    store.acPatch(1, { draft: "ops" });
    store.acDoneEditing(1);
    expect(store.acRows()[1]!.draft).toBe("");
    expect(store.acNonExistentNs()).toBe("ops");

    store.acPatch(1, { draft: "zzz" });
    store.acDoneEditing(1);
    expect(store.acWantedNs()).toBe("zzz");

    store.acPatch(1, { draft: "Bad_NS" });
    store.acDoneEditing(1);
    expect(store.acRows()[1]!).toMatchObject({ draft: "", namespaces: ["dev"] });
    expect(store.acRowMissingNs(1)).toEqual([]);
  });

  it("does not let a restricted admin add a row when Helm lists no namespaces", () => {
    const { store } = setup({ cluster: { ...primary, accessNamespaces: [] }, restricted: true });
    store.acAddRow();
    expect(store.acRows()).toHaveLength(1);
  });

  it("offers roles up to the shared ceiling, counting an acceptable draft namespace", () => {
    const { store } = setup({
      cluster: { ...remote, mode: "shared", ceiling: { known: true, wide: "none", namespaces: [{ name: "dev", max: "viewer" }], hidden: 0 } as never },
    });
    store.acAddRow();
    store.acPatch(1, { name: "bo", draft: "dev" });
    const opts = store.acRoleOptions(1, ["viewer", "editor"]);
    expect(opts[0]).toMatchObject({ value: "viewer", disabled: false });
    expect(opts[1]).toMatchObject({ value: "editor", disabled: true });
    expect(opts[1]!.note).toContain("in dev");
  });

  it("sorts check results by namespace then role and reads an empty answer as no result", async () => {
    const item = (namespace: string, role: string, status: string) => ({ namespace, role, status }) as never;
    const answers: unknown[] = [
      { items: [item("b", "viewer", "no_binding"), item("a", "viewer", "no_binding"), item("a", "editor", "no_binding")] },
      {},
    ];
    const onCheckAccess = vi.fn(async () => answers.shift() as never);
    const { store } = setup({
      cluster: { ...remote, access: [{ subject: "user", name: "bo", role: "viewer", namespaces: ["a"] }] },
      onCheckAccess,
    });
    store.runAccessCheck();
    await flush();
    expect(store.acNoBindingItems().map((x) => `${x.namespace}/${x.role}`)).toEqual(["a/editor", "a/viewer", "b/viewer"]);
    store.recheckAccess();
    await flush();
    expect(store.acNoBindingItems()).toEqual([]);
  });

  it("drops the answers of superseded checks and of a closed modal", async () => {
    const settle: ((ok: boolean) => void)[] = [];
    const onCheckAccess = vi.fn(
      () =>
        new Promise<never>((res, rej) => {
          settle.push((ok) => (ok ? res({ items: [{ namespace: "a", role: "viewer", status: "no_binding" }] } as never) : rej(new Error("late"))));
        }),
    );
    const s = setup({
      cluster: { ...remote, access: [{ subject: "user", name: "bo", role: "viewer", namespaces: ["a"] }] },
      onCheckAccess,
    });
    s.store.runAccessCheck();
    s.store.runAccessCheck();
    s.store.runAccessCheck();
    settle[0]!(true);
    settle[1]!(false);
    await flush();
    expect(s.store.acChecking()).toBe(true);
    expect(s.store.acCheckErr()).toBe("");
    expect(s.store.acNoBindingItems()).toEqual([]);
    disposers.splice(0).forEach((d) => d());
    settle[2]!(false);
    await flush();
    expect(s.store.acCheckErr()).toBe("");
  });

  it("names a check failure that carries no text", async () => {
    const { store } = setup({
      cluster: { ...remote, access: [{ subject: "user", name: "bo", role: "viewer", namespaces: ["a"] }] },
      onCheckAccess: vi.fn(() => Promise.reject(new Error(""))),
    });
    store.runAccessCheck();
    await flush();
    expect(store.acCheckErr()).toBe("could not check namespace access");
  });
});

describe("loaders", () => {
  it("reports loads that fail without an Error object", async () => {
    const fail = () => Promise.reject("boom");
    const s = setup({ onLoadAI: fail, onLoadDebug: fail, onLoadTraffic: fail });
    s.store.initMount();
    await open(s, "debug");
    expect(s.store.aiLoadErr()).toBe("cannot read AI model settings");
    expect(s.store.debugLoadErr()).toBe("cannot read debug settings");
    expect(s.store.trafficLoadErr()).toBe("cannot read traffic map settings");
  });

  it("treats an AI view without models as none and a debug view without namespace as default", async () => {
    const s = setup({
      onLoadAI: vi.fn(async () => aiView({ models: undefined })),
      onLoadDebug: vi.fn(async () => debugView({ nodeNamespace: "" })),
    });
    s.store.onAIAll();
    expect(s.store.aiModels()).toEqual([]);
    s.store.initMount();
    await open(s, "debug");
    expect(s.store.aiModels()).toEqual([]);
    expect(s.store.debugNodeNS()).toBe("default");
  });

  it("does not test debug readiness without a tester or while one is running", async () => {
    const none = setup({ onLoadDebug: vi.fn(async () => debugView()) });
    await open(none, "debug");
    await none.store.runDebugTest();
    expect(none.store.debugTest()).toBeNull();

    let done = () => {};
    const onTestDebug = vi.fn(() => new Promise<never>((r) => (done = () => r({ ok: true } as never))));
    const one = setup({ onTestDebug });
    const first = one.store.runDebugTest();
    await one.store.runDebugTest();
    done();
    await first;
    expect(onTestDebug).toHaveBeenCalledTimes(1);
  });

  it("shows why the readiness test failed", async () => {
    const s = setup({ onTestDebug: vi.fn(() => Promise.reject(new ApiError(502, "502", "unreachable"))) });
    await s.store.runDebugTest();
    expect(s.store.debugErr()).toBe("unreachable");
    expect(s.store.debugTesting()).toBe(false);
  });

  it("tests the namespace in use for a reader who cannot edit", async () => {
    const onTestDebug = vi.fn(async () => ({ ok: true }) as never);
    const s = setup({ restricted: true, onTestDebug, onLoadDebug: vi.fn(async () => debugView({ nodeNamespace: "ops" })) });
    await s.store.runDebugTest();
    await open(s, "debug");
    await s.store.runDebugTest();
    expect(onTestDebug.mock.calls).toEqual([["default"], ["ops"]]);
    await s.store.resetDebugToDeployment();
    expect(h.reset).not.toHaveBeenCalled();
  });

  it("shows why a reset to deployment defaults failed", async () => {
    h.reset.mockRejectedValueOnce(new ApiError(500, "500", "nope"));
    const s = setup({ onLoadDebug: vi.fn(async () => debugView({ source: "web" })) });
    await open(s, "debug");
    await s.store.resetDebugToDeployment();
    expect(s.store.debugErr()).toBe("nope");
    expect(s.store.debugResetting()).toBe(false);
  });

  it("clears a staged reset when undone", async () => {
    const s = setup({ onLoadDebug: vi.fn(async () => debugView({ source: "web" })) });
    await open(s, "debug");
    s.store.stageDebugRemove();
    expect(s.store.debugDirty()).toBe(true);
    s.store.undoDebugRemove();
    expect(s.store.debugDirty()).toBe(false);
  });
});

describe("navigation", () => {
  it("falls back to Connection when the chosen section is not offered", () => {
    const { store } = setup();
    store.setGenSection("traffic");
    expect(store.genSection()).toBe("connection");
  });

  it("reports an unknown tab as clean", () => {
    const { store } = setup();
    expect(store.isDirtyTab("alerts")).toBe(false);
  });

  it("opens General on a folded section, only super-admins past Label & colour", () => {
    const sup = setup({ onLoadTraffic: vi.fn(async () => trafficView()) });
    sup.store.selectTab("traffic");
    expect(sup.store.genSection()).toBe("traffic");
    const adm = setup({ restricted: true });
    adm.store.selectTab("traffic");
    expect(adm.store.genSection()).toBe("connection");
    adm.store.openRbacSection();
    expect(adm.store.rbacOpen()).toBe(false);
  });

  it("brings the Traffic map switch into view, on selecting it and on opening there", async () => {
    const focus = vi.fn();
    vi.stubGlobal("document", { querySelectorAll: () => [], getElementById: (id: string) => (id === "tm-enabled" ? { focus } : null) });
    const scrollIntoView = vi.fn();
    const onLoadTraffic = vi.fn(async () => trafficView());
    const picked = setup({ onLoadTraffic });
    picked.store.setTrafficSectionEl({ scrollIntoView } as never);
    picked.store.selectTab("traffic");
    await flush();
    const opened = setup({ onLoadTraffic, initialTab: "traffic" });
    opened.store.setTrafficSectionEl({ scrollIntoView } as never);
    opened.store.initMount();
    await flush();
    expect(scrollIntoView).toHaveBeenCalledTimes(2);
    expect(focus).toHaveBeenCalledTimes(2);
  });
});

describe("save", () => {
  it("refuses a new row outside the Helm namespaces", async () => {
    const s = setup({ cluster: primary });
    s.store.acAddRow();
    s.store.acPatch(1, { name: "bo", namespaces: ["zzz"], none: false });
    await s.store.save();
    expect(s.store.acErr()).toContain("zzz not in Helm");
    expect(s.props.onSaveAccess).not.toHaveBeenCalled();
  });

  it("refuses the first new row above the shared ceiling, passing those within it", async () => {
    const s = setup({
      cluster: { ...remote, mode: "shared", access: [], ceiling: { known: true, wide: "viewer", namespaces: [], hidden: 0 } as never },
    });
    const before = s.store.acRows().length;
    s.store.acAddRow();
    s.store.acPatch(before, { name: "ok", role: "viewer", none: false });
    s.store.acAddRow();
    s.store.acPatch(before + 1, { name: "high", role: "admin", none: false });
    await s.store.save();
    expect(s.store.acErr()).toContain(`(high):`);
    expect(s.store.acErr()).toContain("above what the kubeconfig can back");
    expect(s.props.onSaveAccess).not.toHaveBeenCalled();
  });

  it("keeps the RBAC state when the server says nothing about it", async () => {
    const s = setup();
    s.store.acAddRow();
    s.store.acPatch(1, { name: "bo" });
    await s.store.save();
    expect(s.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ saved: ["access"], rbacStale: undefined }));
    expect(s.store.rbacStale()).toBe(false);
    expect(s.props.onClose).toHaveBeenCalled();
  });

  it("takes the requested right-sizing value when the server does not echo it", async () => {
    const s = setup({ onSaveSizing: vi.fn(async () => ({})) });
    s.store.initMount();
    await flush();
    s.store.onSizingChange(true);
    await s.store.save();
    expect(s.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ sizingEnabled: true }));
    expect(s.store.sizingDirty()).toBe(false);
  });

  async function traffic(over: Partial<ClusterEditModalProps>, view = trafficView()) {
    const s = setup({ onLoadTraffic: vi.fn(async () => view), ...over });
    s.store.initMount();
    await flush();
    return s;
  }

  it("saves only the traffic fields Helm does not set, and keeps its own copy without an echoed view", async () => {
    const onSaveTraffic = vi.fn(async () => ({}));
    const s = await traffic({ onSaveTraffic, cluster: primary }, trafficView({ deploymentEnabled: true, enabled: true }));
    s.store.onTrafficSourceChange("obi");
    await s.store.save();
    expect(onSaveTraffic).toHaveBeenCalledWith({ source: "obi" });
    expect(s.store.trafficView()).toMatchObject({ source: "obi", sourceSource: "web", enabledSource: "deployment" });
    expect(s.store.trafficDirty()).toBe(false);

    const sw = await traffic({ onSaveTraffic }, trafficView({ helmSource: "otel", source: "otel" } as never));
    sw.store.onTrafficEnabledChange(true);
    await sw.store.save();
    expect(onSaveTraffic).toHaveBeenLastCalledWith({ enabled: true });
    expect(sw.store.trafficView()).toMatchObject({ enabled: true, enabledSource: "web", sourceSource: "deployment" });
  });

  it("reports a refused traffic save by name, and saves nothing without a saver", async () => {
    const s = await traffic({ onSaveTraffic: vi.fn(async () => ({ error: "no" })) });
    s.store.onTrafficEnabledChange(true);
    await s.store.save();
    expect(s.store.trafficErr()).toBe("no");
    expect(s.store.saveSummary()).toContain("Traffic map");

    const n = await traffic({});
    n.store.onTrafficEnabledChange(true);
    await n.store.save();
    expect(n.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ saved: [], trafficEnabled: undefined }));
  });

  it("builds the AI policy from the request when no view comes back", async () => {
    const onSaveAI = vi.fn(async () => ({}));
    const s = setup({ onLoadAI: vi.fn(async () => aiView()), onSaveAI });
    s.store.initMount();
    await flush();
    s.store.onAIModeChange("selected");
    s.store.onAIModelToggle("p/m1", true);
    await s.store.save();
    expect(onSaveAI).toHaveBeenCalledWith({ mode: "selected", models: ["p/m1"] });
    expect(s.store.aiView()).toMatchObject({ mode: "selected", models: ["p/m1"] });
    expect(s.store.aiDirty()).toBe(false);
    s.store.onAIModeChange("off");
    await s.store.save();
    expect(s.store.aiView()).toMatchObject({ mode: "off", models: [] });
  });

  it("falls back to the default source after removing a metrics override", async () => {
    const s = setup({ onLoadMetrics: vi.fn(async () => metricsView({ default: { url: "http://dep:9090", authType: "none" } })) });
    await open(s, "metrics");
    s.store.stageMetricsRemove();
    await s.store.save();
    expect(s.store.metricsView()).toMatchObject({ source: "default", override: undefined });
    expect(s.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ metricsCleared: true }));
  });

  async function debugSave(over: Partial<ClusterEditModalProps>, view = debugView()) {
    const s = setup({ onLoadDebug: vi.fn(async () => view), ...over });
    await open(s, "debug");
    return s;
  }
  const bare = (over: Partial<ClusterDebugView>) => ({ enabled: false, nodeEnabled: false, nodeNamespace: "default", source: "web", ...over }) as ClusterDebugView;

  it("resets debug settings through the saver when there is no reset call", async () => {
    const onSaveDebug = vi.fn(async () => ({}));
    const s = await debugSave({ onSaveDebug }, bare({ enabled: true }));
    s.store.stageDebugRemove();
    await s.store.save();
    expect(onSaveDebug).toHaveBeenCalledWith({ enabled: false, nodeEnabled: false, nodeNamespace: "default" });
    expect(s.store.debugView()).toMatchObject({ source: "default", enabled: false, globalEnabled: true, canEdit: true, writable: true, execEnabled: true });

    const known = await debugSave({ onSaveDebug }, debugView({ source: "web", enabled: true, globalEnabled: false }));
    known.store.stageDebugRemove();
    await known.store.save();
    expect(known.store.debugView()!.globalEnabled).toBe(false);
  });

  it("says so when a staged debug reset has no way to be sent, or is refused", async () => {
    const none = await debugSave({}, debugView({ source: "web" }));
    none.store.stageDebugRemove();
    await none.store.save();
    expect(none.store.debugErr()).toBe("cannot reset debug settings");
    expect(none.store.saveSummary()).toContain("Debug");
  });

  it("keeps the values it sent when the debug save echoes nothing", async () => {
    const onSaveDebug = vi.fn(async (_b: unknown) => ({}));
    const s = await debugSave({ onSaveDebug }, bare({ source: "default" }));
    s.store.onDebugEnabledChange(true);
    s.store.onDebugNodeEnabledChange(true);
    s.store.onDebugNodeNSInput("  ");
    await s.store.save();
    expect(onSaveDebug).not.toHaveBeenCalled();
    expect(s.store.debugErr()).toContain("Node debug namespace");

    s.store.onDebugNodeNSInput("ops");
    await s.store.save();
    expect(s.store.debugView()).toMatchObject({ source: "web", enabled: true, nodeNamespace: "ops", globalEnabled: true, canEdit: true });
    expect(s.store.debugDirty()).toBe(false);
  });

  it("sends the last good namespace when node debug is off and the typed one is invalid", async () => {
    const onSaveDebug = vi.fn(async () => ({}));
    const s = await debugSave({ onSaveDebug }, debugView({ nodeNamespace: "ops", globalEnabled: false }));
    s.store.onDebugEnabledChange(true);
    s.store.onDebugNodeNSInput("Bad_NS");
    await s.store.save();
    expect(onSaveDebug).toHaveBeenLastCalledWith({ enabled: true, nodeEnabled: false, nodeNamespace: "ops" });
    expect(s.store.debugView()!.globalEnabled).toBe(false);

    s.store.onDebugNodeNSInput("");
    s.store.onDebugEnabledChange(false);
    await s.store.save();
    expect(onSaveDebug).toHaveBeenLastCalledWith({ enabled: false, nodeEnabled: false, nodeNamespace: "default" });
  });

  it("leaves debug changes unsent when there is no saver", async () => {
    const s = await debugSave({});
    s.store.onDebugEnabledChange(true);
    await s.store.save();
    expect(s.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ saved: [] }));
  });

  it("shows why the debug save was refused and why the settings could not be read", async () => {
    const refused = await debugSave({ onSaveDebug: vi.fn(async () => ({ error: "forbidden" })) });
    refused.store.onDebugEnabledChange(true);
    await refused.store.save();
    expect(refused.store.debugErr()).toBe("forbidden");

    h.namespaces.mockRejectedValueOnce(new Error("no list"));
    const fail = () => Promise.reject(new Error("503 down"));
    const s = setup({ onLoadDebug: fail, onLoadTraffic: fail });
    s.store.initMount();
    await open(s, "debug");
    expect(s.store.debugLoadErr()).toBe("down");
    expect(s.store.trafficLoadErr()).toBe("down");
    expect(s.store.debugSpaces()).toEqual([]);
  });

  it("applies the deployment's settings after a reset and says so", async () => {
    h.reset.mockResolvedValueOnce(debugView({ source: "deployment", enabled: true }));
    const s = await debugSave({}, debugView({ source: "web" }));
    await s.store.resetDebugToDeployment();
    expect(h.reset).toHaveBeenCalledWith("prod");
    expect(s.store.debugEnabled()).toBe(true);
    expect(s.props.onFlash).toHaveBeenCalledWith("Cluster debug settings reset to deployment defaults.", "ok");
  });

  it("shows why the debug save was refused and why the settings could not be read", async () => {
    const refused = await debugSave({ onSaveDebug: vi.fn(async () => ({ error: "forbidden" })) });
    refused.store.onDebugEnabledChange(true);
    await refused.store.save();
    expect(refused.store.debugErr()).toBe("forbidden");

    h.namespaces.mockRejectedValueOnce(new Error("no list"));
    const fail = () => Promise.reject(new Error("503 down"));
    const s = setup({ onLoadDebug: fail, onLoadTraffic: fail });
    s.store.initMount();
    await open(s, "debug");
    expect(s.store.debugLoadErr()).toBe("down");
    expect(s.store.trafficLoadErr()).toBe("down");
    expect(s.store.debugSpaces()).toEqual([]);
  });

  it("applies the deployment's settings after a reset and says so", async () => {
    h.reset.mockResolvedValueOnce(debugView({ source: "deployment", enabled: true }));
    const s = await debugSave({}, debugView({ source: "web" }));
    await s.store.resetDebugToDeployment();
    expect(h.reset).toHaveBeenCalledWith("prod");
    expect(s.store.debugEnabled()).toBe(true);
    expect(s.props.onFlash).toHaveBeenCalledWith("Cluster debug settings reset to deployment defaults.", "ok");
  });

  it("saves an extra tab that needs no validation", async () => {
    const tab: ClusterEditExtraTab = { id: "alerts", label: "Alerts", dirty: () => true, render: () => null };
    const s = setup({ extraTabs: [tab] });
    await s.store.save();
    expect(s.props.onSaved).toHaveBeenCalledWith(expect.objectContaining({ saved: ["alerts"] }));
  });
});
