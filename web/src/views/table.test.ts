import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { HELM_GROUP } from "../helm";
import type { Binding } from "../keys";
import { Registry, type ResourceInfo } from "../resources";
import { createRouter } from "../router";
import { createTableModel } from "../table/model";
import { DISCOVERY } from "../test/fixtures";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { ContainersList, openDebug, openShell, ResourceList, TableFrame, tableKeys } from "./TableView";
import { ApiError } from "../api";
import { TIMEOUT_TITLE } from "../apiProblem";
import { setRowMenuSource } from "../components/ContextMenu";

const h = vi.hoisted(() => ({
  getObjectJson: vi.fn(),
  deleteObject: vi.fn(),
  restartObject: vi.fn(),
  scaleObject: vi.fn(),
  uninstallHelm: vi.fn(),
  objectAction: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  favs: ["", "default"] as string[],
  vtProps: null as any,
  frameTitle: null as any,
  actionDlgProps: null as any,
  bulkDlgProps: null as any,
  fwdDlgProps: null as any,
  debugDlgProps: null as any,
  lazyLoaders: [] as { loader: () => Promise<unknown>; onCancel: (p: any) => void }[],
}));

vi.mock("../test/renderer", async (orig) => {
  const m = await orig<typeof import("../test/renderer")>();
  return {
    ...m,
    createElement: (tag: string) => {
      const n = m.createElement(tag) as any;
      n.select = () => {};
      return n;
    },
  };
});

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...a: unknown[]) => h.getObjectJson(...a),
  deleteObject: (...a: unknown[]) => h.deleteObject(...a),
  restartObject: (...a: unknown[]) => h.restartObject(...a),
  scaleObject: (...a: unknown[]) => h.scaleObject(...a),
  uninstallHelm: (...a: unknown[]) => h.uninstallHelm(...a),
  objectAction: (...a: unknown[]) => h.objectAction(...a),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../components/TrafficCallers", () => ({
  default: (p: { kind: string; namespace: string; name: string }) => {
    if (p.name === "unreadable") throw new Error("no callers");
    return `[callers of ${p.kind} ${p.namespace}/${p.name}]`;
  },
}));

vi.mock("../favs", () => ({
  favourites: () => h.favs,
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: { title?: any; children: unknown }) => {
    h.frameTitle = p.title;
    void p.title?.name;
    void p.title?.scope;
    void p.title?.count;
    void p.title?.filter;
    void p.title?.extra;
    return p.children;
  },
  Banner: (p: { children: unknown }) => p.children,
}));

vi.mock("../table/VirtualTable", () => ({
  VirtualTable: (p: any) => {
    h.vtProps = p;
    void p.label;
    void p.cellClass;
    void p.rowState;
    void p.rowActions;
    void p.markable;
    return p.empty ?? null;
  },
}));

vi.mock("../components/Lazy", () => ({
  lazyDialog: (loader: () => Promise<unknown>, label: string, onCancel: (p: any) => void) => {
    h.lazyLoaders.push({ loader, onCancel });
    return (p: any) => {
      if (label.includes("bulk")) {
        h.bulkDlgProps = p;
        void p.action;
        void p.rows;
        void p.res;
        void p.what;
        void p.hidden;
        void p.protectedNamespaces;
        void p.flash;
      } else if (label.includes("port forward")) {
        h.fwdDlgProps = p;
        void p.target;
      } else if (label.includes("debug")) {
        h.debugDlgProps = p;
        void p.target;
        void p.features;
      } else {
        h.actionDlgProps = p;
        void p.kind;
        void p.res;
        void p.path;
        void p.name;
        void p.title;
        void p.flash;
      }
      return null;
    };
  },
}));

const reg = new Registry([
  ...DISCOVERY,
  { group: "rbac.authorization.k8s.io", version: "v1", resource: "roles", kind: "Role", shortNames: [], namespaced: true, verbs: ["get", "list", "watch"] },
  { group: "rbac.authorization.k8s.io", version: "v1", resource: "clusterroles", kind: "ClusterRole", shortNames: [], namespaced: false, verbs: ["get", "list", "watch"] },
  { group: "rbac.authorization.k8s.io", version: "v1", resource: "rolebindings", kind: "RoleBinding", shortNames: [], namespaced: true, verbs: ["get", "list", "watch"] },
]);

const helmRes: ResourceInfo = {
  group: HELM_GROUP,
  version: "v1",
  resource: "helmreleases",
  kind: "HelmRelease",
  title: "Helm Releases",
  urlName: "helm",
  gvr: `${HELM_GROUP}/v1/helmreleases`,
  namespaced: true,
  shortNames: [],
  verbs: ["get", "list"],
};

function makeEnv(url = "/ns/default/pods", features: Record<string, unknown> = { exec: true, edit: true, delete: true, portForward: true, secretReveal: true, scale: true, restart: true, nodeOps: true, cronOps: true }) {
  const [path, query] = url.split("?");
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, path!, query ? "?" + query : "");
  const navigate = vi.spyOn(router, "navigate");
  const flash = vi.fn();
  const back = vi.fn();
  const rememberCursor = vi.fn();
  let view: ViewHandle | null = null;
  let onFrame: ((f: any) => void) | undefined;
  const subscribe = vi.fn((_gvr: string, _ns: string, cb: (f: any) => void, _opts?: any) => {
    onFrame = cb;
    return () => {};
  });
  const env = {
    reg,
    router,
    me: { username: "admin", groups: ["k9w:super-admin"], features, protectedNamespaces: ["kube-system"] },
    ws: { subscribe },
    currentNs: () => "default",
    flash,
    back,
    setView: (v: ViewHandle | null) => (view = v),
    rememberCursor,
    recallCursor: vi.fn(() => undefined as { ns: string; name: string } | undefined),
    missingNs: () => undefined as string | undefined,
  } as unknown as Env;
  return { env, router, navigate, flash, back, rememberCursor, subscribe, frame: (f: any) => onFrame?.(f), view: () => view! };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getObjectJson.mockReset();
  h.deleteObject.mockReset().mockResolvedValue({});
  h.restartObject.mockReset().mockResolvedValue({});
  h.scaleObject.mockReset().mockResolvedValue({});
  h.uninstallHelm.mockReset().mockResolvedValue({});
  h.objectAction.mockReset().mockResolvedValue({});
  h.vtProps = null;
  h.actionDlgProps = null;
  h.bulkDlgProps = null;
  h.fwdDlgProps = null;
  vi.stubGlobal("document", {
    activeElement: null,
    getElementById: vi.fn(() => ({ focus: vi.fn() })),
    querySelector: () => null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("tableKeys & openShell & TableFrame", () => {
  it("handles all tableKeys actions including sorting and usage checks", () => {
    const { env, flash, back } = makeEnv();
    const m = createTableModel();
    m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }, { name: "AGE", priority: 0 }, { name: "CPU", priority: 0 }] });
    m.apply({
      id: "1",
      t: "rows",
      rows: [
        { uid: "1", ns: "default", name: "a", cells: ["a", "1m", "n/a"] },
        { uid: "2", ns: "default", name: "b", cells: ["b", "2m", "n/a"] },
      ],
    });
    const k = (action: string) => tableKeys(env, m, { action } as Binding);
    expect(k("down")).toBe(true);
    expect(k("up")).toBe(true);
    expect(k("bottom")).toBe(true);
    expect(k("top")).toBe(true);
    expect(k("pageDown")).toBe(true);
    expect(k("pageUp")).toBe(true);
    expect(k("wide")).toBe(true);
    expect(k("sortName")).toBe(true);
    expect(flash).toHaveBeenLastCalledWith("sorted by NAME ascending");
    expect(k("sortName")).toBe(true);
    expect(flash).toHaveBeenLastCalledWith("sorted by NAME descending");
    expect(k("sortReady")).toBe(true);
    expect(flash).toHaveBeenLastCalledWith("no READY column in this view", "warn");
    expect(k("sortMem")).toBe(true);
    expect(flash).toHaveBeenLastCalledWith("no MEM column in this view", "warn");
    expect(k("sortCpu")).toBe(true);
    expect(flash).toHaveBeenLastCalledWith("no CPU figures to sort by: is metrics-server installed?", "warn");

    // With CPU usage present
    m.apply({ id: "1", t: "rows", rows: [{ uid: "1", ns: "default", name: "a", cells: ["a", "1m", "10m"] }] });
    expect(k("sortCpu")).toBe(true);
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("sorted by CPU"));

    // Escape clears filter first, then calls back
    m.setFilter("abc");
    expect(k("escape")).toBe(true);
    expect(m.filter()).toBe("");
    expect(k("escape")).toBe(true);
    expect(back).toHaveBeenCalled();

    expect(k("unknown")).toBe(false);
    m.dispose();
  });

  it("openShell checks exec feature", () => {
    const t1 = makeEnv("/ns/default/pods", { exec: false });
    openShell(t1.env, { ns: "default", resource: "pods", name: "p", view: "shell" });
    expect(t1.flash).toHaveBeenCalledWith("shell is disabled on this server (features.exec is false)", "err");
    expect(t1.navigate).not.toHaveBeenCalled();

    const t2 = makeEnv("/ns/default/pods", { exec: true });
    openShell(t2.env, { ns: "default", resource: "pods", name: "p", view: "shell" });
    expect(t2.navigate).toHaveBeenCalled();
  });

  it("TableFrame renders stale, error, notice, filterError, loading, and empty states", async () => {
    const { env } = makeEnv();
    const m = createTableModel();
    m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    m.apply({ id: "1", t: "rows", rows: [{ uid: "1", ns: "default", name: "p1", cells: ["p1"] }] });
    m.apply({ id: "1", t: "err", code: 400, message: "bad selector" } as any);
    m.apply({ id: "1", t: "stale", message: "watch paused" } as any);
    m.setFilter("/[bad");

    const onActivate = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(TableFrame as any, {
              m,
              title: "Pods",
              scope: "default",
              namespaced: true,
              label: "Pods in default",
              error: "prop error",
              notice: "prop notice",
              explain: (c: number) => (c === 400 ? "Explained. " : ""),
              onActivate,
            });
          },
        }) as any,
      root,
    );

    await vi.advanceTimersByTimeAsync(1100);
    const txt = textOf(root);
    // When both stale and error overlap on a populated table, only one StaleBanner renders (no stacked banners).
    expect(txt).toContain("watch paused");
    expect(txt).toContain("prop error");
    expect(txt).toContain("stale · retrying");
    expect(txt).not.toContain("Explained. 400: bad selector");
    expect(txt).toContain("prop notice");
    h.vtProps.onActivate();
    expect(onActivate).toHaveBeenCalled();
    // Single wrapper inside Frame: toggling banners keeps Solid's array reconciliation from moving #main-grid and blurring it.
    expect(root.kids).toHaveLength(1);
    expect(root.kids[0]!.tag).toBe("div");
    expect(root.kids[0]!.props.style).toEqual({ display: "contents" });

    // Without stale, the activeProblem StaleBanner renders with explain prefix
    const m2 = createTableModel();
    m2.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    m2.apply({ id: "1", t: "rows", rows: [{ uid: "1", ns: "default", name: "p1", cells: ["p1"] }] });
    m2.apply({ id: "1", t: "err", code: 400, message: "bad selector" } as any);
    const root2 = createNode("root");
    const dispose2 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(TableFrame as any, {
              m: m2,
              title: "Pods",
              scope: "default",
              namespaced: true,
              label: "Pods in default",
              explain: (c: number) => (c === 400 ? "Explained. " : ""),
            });
          },
        }) as any,
      root2,
    );
    expect(textOf(root2)).toContain("Explained. 400: bad selector");
    dispose2();
    m2.dispose();

    dispose();
    m.dispose();
  });
});

describe("ResourceList", () => {
  function mountList(url: string, res: ResourceInfo, opts: { features?: Record<string, boolean>; cursor?: { ns: string; name: string }; reg?: Registry } = {}) {
    const t = makeEnv(url, opts.features);
    if (opts.reg) (t.env as { reg: Registry }).reg = opts.reg;
    if (opts.cursor) (t.env.recallCursor as any).mockReturnValue(opts.cursor);
    const initialRoute = t.router.route();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(ResourceList as any, { route: initialRoute, res });
          },
        }) as any,
      root,
    );
    return { ...t, root, dispose };
  }

  it("handles pods list: cursor restore, marks, bulk, nav, filter, nsFav, and write dialogs", async () => {
    const podRes = reg.byGroupResource("", "pods")!;
    const t = mountList("/ns/default/pods", podRes, { cursor: { ns: "default", name: "p2" } });
    t.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.frame({
      id: "1",
      t: "rows",
      rows: [
        { uid: "u1", ns: "default", name: "p1", cells: ["p1"] },
        { uid: "u2", ns: "default", name: "p2", cells: ["p2"] },
      ],
    });
    expect(t.view().selection?.()).toEqual({ ns: "default", name: "p2" });

    const act = (action: string, key = "") => t.view().act({ action } as Binding, { key } as KeyboardEvent);

    // Filter commit and escape clear
    t.view().filter!.set("p1");
    t.view().filter!.commit!("p1");
    act("escape");
    expect(t.view().filter!.value()).toBe("");

    // Marking + bulk delete + single-only warning + escape clear marks
    act("markRow");
    act("markRange");
    act("markAll");
    act("setImage"); // SINGLE_ONLY while marked -> warn
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("acts on one row"), "warn");
    act("delete"); // opens BulkDialog
    expect(h.bulkDlgProps).toBeTruthy();
    expect(h.bulkDlgProps.path({ ns: "default", name: "p1" })).toContain("pods/default/p1");
    h.bulkDlgProps.onDone(["u1"]);
    h.bulkDlgProps.onClose();
    act("escape"); // clears remaining marks
    act("markClear");

    // Nav actions on pod
    act("select"); // containers
    act("describe");
    act("yaml");
    act("logs");
    act("prevLogs");
    act("allLogs");
    act("shell");
    act("history");
    act("xray");
    act("portForward");
    expect(h.fwdDlgProps).toBeTruthy();
    h.fwdDlgProps.onClose();

    // nsFav
    act("nsFav", "0"); // "" -> _all
    act("nsFav", "1"); // "default"
    act("nsFav", "9"); // missing
    expect(t.flash).toHaveBeenLastCalledWith("no namespace on <9>", "warn");

    // Delete dialog -> type confirmation name & submit
    act("delete");
    expect(textOf(t.root)).toContain("Delete Pod default/p1");
    expect(textOf(t.root)).not.toContain("Protected namespace");
    findAll(t.root, "input")[0]!.props.onInput({ currentTarget: { value: "p1" } });
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.deleteObject).toHaveBeenCalled();

    // Protected namespace warning on Delete + rowActions ⋯ button
    const rowMenuSpy = vi.fn();
    const { setRowMenuSource } = await import("../components/ContextMenu");
    setRowMenuSource(rowMenuSpy);
    const raRoot = createNode("root");
    const stopRa = render(() => h.vtProps.rowActions("default/p1"), raRoot);
    const moreBtn = findAll(raRoot, "button")[0]!;
    const morePd = vi.fn();
    moreBtn.props.onMouseDown({ preventDefault: morePd });
    expect(morePd).toHaveBeenCalledTimes(1);
    moreBtn.props.onClick({ stopPropagation() {}, clientX: 5, clientY: 6, currentTarget: {} });
    expect(rowMenuSpy).toHaveBeenCalledTimes(1);
    stopRa();
    setRowMenuSource(undefined);

    const tp = mountList("/ns/kube-system/pods", podRes);
    tp.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tp.frame({ id: "1", t: "rows", rows: [{ uid: "kube-system/coredns", ns: "kube-system", name: "coredns", cells: ["coredns"] }] });
    tp.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    expect(textOf(tp.root)).toContain("Protected namespace (kube-system): deleting resources here can disrupt the cluster.");
    tp.dispose();

    // Kill dialog -> type confirmation name & submit with error to exercise write() catch
    h.deleteObject.mockRejectedValueOnce(new Error("forbidden"));
    act("kill");
    expect(textOf(t.root)).toContain("Kill Pod default/p1");
    findAll(t.root, "input")[0]!.props.onInput({ currentTarget: { value: "p1" } });
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("forbidden"), "err");

    // Edit & decode on Secret
    t.dispose();

    const secretRes = reg.byGroupResource("", "secrets")!;
    const ts = mountList("/ns/default/secrets", secretRes);
    ts.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    ts.frame({ id: "1", t: "rows", rows: [{ uid: "s1", ns: "default", name: "sec", cells: ["sec"] }] });
    ts.view().act({ action: "decode" } as Binding, {} as KeyboardEvent);
    expect(ts.navigate).toHaveBeenCalledWith({ ns: "default", resource: "secrets", name: "sec", view: "decode" }, { child: true });
    ts.dispose();
  });

  it("handles deployments (scale, restart, setImage, drill-down pods), nodes (cordon, uncordon, drain), cronjobs (trigger, suspend/resume, drill-down jobs)", async () => {
    // Deployment: scale, restart, setImage
    const deployRes = reg.byGroupResource("apps", "deployments")!;
    const td = mountList("/ns/default/deployments", deployRes);
    td.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    td.frame({ id: "1", t: "rows", rows: [{ uid: "d1", ns: "default", name: "web", cells: ["web"] }] });
    const actD = (action: string) => td.view().act({ action } as Binding, {} as KeyboardEvent);

    // Scale dialog (success fetch + submit)
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { replicas: 3 } } });
    actD("scale");
    await vi.advanceTimersByTimeAsync(10);
    findAll(td.root, "input").find((n) => n.props.id === "scale-replicas")!.props.onInput({ currentTarget: { value: "0" } });
    expect(textOf(td.root)).toContain("Scaling to 0 stops all pods of this workload.");
    findAll(td.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.scaleObject).toHaveBeenCalled();

    // Scale dialog (failed fetch)
    h.getObjectJson.mockRejectedValueOnce(new Error("err"));
    actD("scale");
    await vi.advanceTimersByTimeAsync(10);
    findAll(td.root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();

    // Restart dialog
    actD("restart");
    findAll(td.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.restartObject).toHaveBeenCalled();

    // Set image dialog
    actD("setImage");
    expect(h.actionDlgProps?.kind).toBe("image");
    h.actionDlgProps.onClose();
    td.dispose();

    // Node: cordon, uncordon, drain
    const nodeRes = reg.byGroupResource("", "nodes")!;
    const tn = mountList("/ns/_/nodes", nodeRes);
    tn.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tn.frame({ id: "1", t: "rows", rows: [{ uid: "n1", ns: "", name: "node-1", cells: ["node-1"] }] });
    const actN = (action: string) => tn.view().act({ action } as Binding, {} as KeyboardEvent);
    actN("cordon");
    findAll(tn.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    actN("uncordon");
    findAll(tn.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    actN("drain");
    expect(h.actionDlgProps?.kind).toBe("drain");
    h.actionDlgProps.onClose();
    tn.dispose();

    // CronJob: trigger (returns job), suspend, resume, error
    const cjRes = reg.byGroupResource("batch", "cronjobs")!;
    const tc = mountList("/ns/default/cronjobs", cjRes);
    tc.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tc.frame({ id: "1", t: "rows", rows: [{ uid: "c1", ns: "default", name: "nightly", cells: ["nightly"] }] });
    const actC = (action: string) => tc.view().act({ action } as Binding, {} as KeyboardEvent);

    h.objectAction.mockResolvedValueOnce({ job: "nightly-123" });
    actC("trigger");
    findAll(tc.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(tc.flash).toHaveBeenLastCalledWith(expect.stringContaining("created Job nightly-123"));

    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { suspend: false } } });
    actC("suspend");
    await vi.advanceTimersByTimeAsync(10);
    findAll(tc.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);

    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { suspend: true } } });
    actC("suspend");
    await vi.advanceTimersByTimeAsync(10);
    findAll(tc.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);

    h.getObjectJson.mockRejectedValueOnce(new Error("boom"));
    actC("suspend");
    await vi.advanceTimersByTimeAsync(10);
    expect(tc.flash).toHaveBeenLastCalledWith("boom", "err");
    tc.dispose();

    // Drill-down: Deployment -> pods (success + selector conflict + podQueryFor error + fetch error)
    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default", name: "web" }, spec: { selector: { matchLabels: { app: "web" } } } } });
    const drill1 = mountList("/ns/default/deployments/web/pods?f=-l%20app%3Dother", deployRes);
    await vi.advanceTimersByTimeAsync(10);
    expect(drill1.subscribe).toHaveBeenCalled();
    drill1.dispose();

    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default", name: "web" }, spec: {} } });
    const drill2 = mountList("/ns/default/deployments/web/pods", deployRes);
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(drill2.root)).toContain("has an empty selector");
    drill2.dispose();

    h.getObjectJson.mockRejectedValueOnce(new Error("gone"));
    const drill3 = mountList("/ns/default/deployments/web/pods", deployRes);
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(drill3.root)).toContain("cannot read Deployment web: gone");
    drill3.dispose();

    // Drill-down: CronJob -> jobs
    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { uid: "cj-uid" } } });
    const drill4 = mountList("/ns/default/cronjobs/nightly/jobs", cjRes);
    await vi.advanceTimersByTimeAsync(10);
    drill4.frame({ id: "1", t: "rows", rows: [] });
    drill4.dispose();
  });

  it("handles namespaces, CRDs, RoleBindings, jumpOwner, Helm releases, and filter notices", async () => {
    // Namespace enter -> switchNs
    const nsRes = reg.byGroupResource("", "namespaces")!;
    const tns = mountList("/ns/_/namespaces", nsRes);
    tns.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tns.frame({ id: "1", t: "rows", rows: [{ uid: "1", ns: "", name: "prod", cells: ["prod"] }] });
    tns.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(tns.navigate).toHaveBeenCalledWith({ ns: "prod", resource: "pods" }, { child: true });
    tns.dispose();

    // CRD enter -> instances (found and not found)
    const crdRes = reg.byGroupResource("apiextensions.k8s.io", "customresourcedefinitions")!;
    const tcrd = mountList("/ns/_/customresourcedefinitions", crdRes);
    tcrd.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tcrd.frame({
      id: "1",
      t: "rows",
      rows: [
        { uid: "1", ns: "", name: "certificates.cert-manager.io", cells: ["certificates.cert-manager.io"] },
        { uid: "2", ns: "", name: "unknown.example.io", cells: ["unknown.example.io"] },
      ],
    });
    tcrd.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(tcrd.navigate).toHaveBeenCalledWith({ ns: "default", resource: expect.stringContaining("certificates") }, { child: true });
    tcrd.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    tcrd.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(tcrd.flash).toHaveBeenLastCalledWith(expect.stringContaining("not in the cluster's discovery"), "warn");
    tcrd.dispose();

    // RoleBinding -> openRoleRules (Role, ClusterRole, invalid, error)
    const rbRes = reg.byGroupResource("rbac.authorization.k8s.io", "rolebindings")!;
    const trb = mountList("/ns/default/rolebindings", rbRes);
    trb.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    trb.frame({ id: "1", t: "rows", rows: [{ uid: "1", ns: "default", name: "rb1", cells: ["rb1"] }] });

    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default" }, roleRef: { kind: "ClusterRole", name: "view" } } });
    trb.view().act({ action: "rules" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(trb.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "clusterroles", name: "view", view: "rules" }, { child: true });

    h.getObjectJson.mockResolvedValueOnce({ object: {} });
    trb.view().act({ action: "rules" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(trb.flash).toHaveBeenLastCalledWith(expect.stringContaining("no usable roleRef"), "err");

    h.getObjectJson.mockRejectedValueOnce(new Error("rb err"));
    trb.view().act({ action: "rules" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(trb.flash).toHaveBeenLastCalledWith("rb err", "err");
    trb.dispose();

    // jumpOwner: no owner, unknown kind, different resource, same resource, error
    const podRes = reg.byGroupResource("", "pods")!;
    const tp = mountList("/ns/default/pods", podRes);
    tp.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tp.frame({ id: "1", t: "rows", rows: [{ uid: "1", ns: "default", name: "p1", cells: ["p1"] }] });

    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: {} } });
    tp.view().act({ action: "jumpOwner" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(tp.flash).toHaveBeenLastCalledWith("Pod default/p1 has no owner", "warn");

    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default", ownerReferences: [{ controller: true, apiVersion: "foo/v1", kind: "Mystery", name: "m1" }] } } });
    tp.view().act({ action: "jumpOwner" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(tp.flash).toHaveBeenLastCalledWith(expect.stringContaining("which k9w cannot list"), "warn");

    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default", ownerReferences: [{ controller: true, apiVersion: "v1", kind: "Pod", name: "p1" }] } } });
    tp.view().act({ action: "jumpOwner" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(tp.flash).toHaveBeenLastCalledWith("owner: Pod p1");

    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default", ownerReferences: [{ controller: true, apiVersion: "apps/v1", kind: "ReplicaSet", name: "rs1" }] } } });
    tp.view().act({ action: "jumpOwner" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(tp.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "replicasets" }, { child: true });

    h.getObjectJson.mockRejectedValueOnce(new Error("owner err"));
    tp.view().act({ action: "jumpOwner" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(tp.flash).toHaveBeenLastCalledWith("owner err", "err");
    tp.dispose();

    // Helm release: label filter notice, select -> values, values key (enabled + disabled), uninstall
    const th = mountList("/ns/default/helm?filter=-l%20app%3Dx", helmRes);
    expect(textOf(th.root)).toContain("Label filters do not apply to Helm releases");
    th.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    th.frame({ id: "1", t: "rows", rows: [{ uid: "h1", ns: "default", name: "rel1", cells: ["rel1"] }] });
    th.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(th.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "helm", name: "rel1", view: "values" }, { child: true });
    th.view().act({ action: "values" } as Binding, {} as KeyboardEvent);
    expect(th.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "helm", name: "rel1", view: "values" }, { child: true });
    th.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    findAll(th.root, "input")[0]!.props.onInput({ currentTarget: { value: "rel1" } });
    findAll(th.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.uninstallHelm).toHaveBeenCalledWith("default", "rel1");
    th.dispose();

    // Helm values disabled
    const thOff = mountList("/ns/default/helm", helmRes, { features: { secretReveal: false } });
    thOff.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    thOff.frame({ id: "1", t: "rows", rows: [{ uid: "h1", ns: "default", name: "rel1", cells: ["rel1"] }] });
    thOff.view().act({ action: "values" } as Binding, {} as KeyboardEvent);
    expect(thOff.flash).toHaveBeenLastCalledWith(expect.any(String), "err");
    thOff.dispose();

    // Invalid label selector notice + disabled write action
    const tbad = mountList("/ns/default/pods?filter=-l%20%3D%3D%3D", podRes, { features: { readOnly: true } });
    expect(textOf(tbad.root)).toContain("Invalid label selector");
    tbad.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tbad.frame({ id: "1", t: "rows", rows: [{ uid: "p1", ns: "default", name: "p1", cells: ["p1"] }] });
    tbad.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    expect(tbad.flash).toHaveBeenLastCalledWith(expect.any(String), "err");
    tbad.dispose();

    // Exercise lazyDialog loaders and onCancel callbacks
    for (const item of h.lazyLoaders) {
      const onClose = vi.fn();
      item.onCancel({ onClose });
      expect(onClose).toHaveBeenCalled();
      await item.loader();
    }
  });

  it("covers sort URL sync, explain, empty-table actions, roles, services, cluster jumpOwner, drill edge cases", async () => {
    const podRes = reg.byGroupResource("", "pods")!;
    // Sort in URL + sortName action + explain callback on 400 vs 500
    const ts = mountList("/ns/default/pods?filter=-l%20app%3Dx&sort=-NAME", podRes);
    ts.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    ts.frame({ id: "1", t: "err", code: 400, message: "bad" });
    expect(textOf(ts.root)).toContain("The cluster refused the label filter.");
    ts.frame({ id: "1", t: "err", code: 500, message: "oops" });
    expect(textOf(ts.root)).not.toContain("The cluster refused the label filter.");
    ts.view().act({ action: "sortName" } as Binding, {} as KeyboardEvent);
    ts.dispose();

    // Empty table: all row-requiring actions no-op cleanly
    const te = mountList("/ns/default/pods", podRes);
    for (const a of ["select", "markRow", "describe", "yaml", "logs", "prevLogs", "allLogs", "shell", "edit", "delete", "values", "history", "rules", "jumpOwner", "xray", "portForward"]) {
      te.view().act({ action: a } as Binding, {} as KeyboardEvent);
    }
    expect(te.view().selection?.()).toBeUndefined();
    te.dispose();

    // Roles enterLabel ("Rules") & Service portForward (kind: "service") & namespaced RoleBinding
    const roleRes = reg.byGroupResource("rbac.authorization.k8s.io", "roles")!;
    const tr = mountList("/ns/default/roles", roleRes);
    expect(tr.view().labels?.select).toBe("Rules");
    tr.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tr.frame({ id: "1", t: "rows", rows: [{ uid: "r1", ns: "default", name: "r1", cells: ["r1"] }] });
    tr.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(tr.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "roles", name: "r1", view: "rules" }, { child: true });
    tr.dispose();

    const svcRes = reg.byGroupResource("", "services")!;
    const tsvc = mountList("/ns/default/services", svcRes);
    tsvc.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tsvc.frame({ id: "1", t: "rows", rows: [{ uid: "s1", ns: "default", name: "s1", cells: ["s1"] }] });
    tsvc.view().act({ action: "portForward" } as Binding, {} as KeyboardEvent);
    expect(h.fwdDlgProps?.target).toEqual({ kind: "service", ns: "default", name: "s1" });
    tsvc.dispose();

    const rbRes = reg.byGroupResource("rbac.authorization.k8s.io", "rolebindings")!;
    const trb2 = mountList("/ns/default/rolebindings", rbRes);
    trb2.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    trb2.frame({ id: "1", t: "rows", rows: [{ uid: "1", ns: "default", name: "rb1", cells: ["rb1"] }] });
    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default" }, roleRef: { kind: "Role", name: "edit-role" } } });
    trb2.view().act({ action: "rules" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(trb2.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "roles", name: "edit-role", view: "rules" }, { child: true });
    trb2.dispose();

    // jumpOwner with cluster prefix and stale route
    const tc = mountList("/c/prod/ns/default/pods", podRes);
    tc.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tc.frame({ id: "1", t: "rows", rows: [{ uid: "1", ns: "default", name: "p1", cells: ["p1"] }] });
    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default", ownerReferences: [{ controller: true, apiVersion: "apps/v1", kind: "ReplicaSet", name: "rs1" }] } } });
    tc.view().act({ action: "jumpOwner" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(tc.navigate).toHaveBeenLastCalledWith({ cluster: "prod", ns: "default", resource: "replicasets" }, { child: true });

    let resolveStale!: (v: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (resolveStale = r)));
    tc.view().act({ action: "jumpOwner" } as Binding, {} as KeyboardEvent);
    tc.router.navigate({ cluster: "prod", ns: "default", resource: "services" });
    resolveStale({ object: { metadata: {} } });
    await vi.advanceTimersByTimeAsync(10);
    tc.dispose();

    // Drill-down: joinSelectors error (selErr) and stale resolve/reject (!alive)
    const depRes = reg.byGroupResource("apps", "deployments")!;
    h.getObjectJson.mockResolvedValueOnce({
      object: { metadata: { namespace: "default", name: "web" }, spec: { selector: { matchLabels: { app: "web" } } } },
    });
    const longSel = Array.from({ length: 102 }, (_, i) => `k${String(i).padStart(3, "0")}=v${String(i).padStart(3, "0")}`).join(",");
    const tdSel = mountList(`/ns/default/deployments/web/pods?filter=${encodeURIComponent("-l " + longSel)}`, depRes);
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(tdSel.root)).toContain("The filter is not applied");
    tdSel.dispose();

    let resDrill!: (v: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (resDrill = r)));
    const td1 = mountList("/ns/default/deployments/web/pods", depRes);
    td1.dispose();
    resDrill({ object: {} });
    await vi.advanceTimersByTimeAsync(10);

    let rejDrill!: (e: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((_, rej) => (rejDrill = rej)));
    const td2 = mountList("/ns/default/deployments/web/pods", depRes);
    td2.dispose();
    rejDrill(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
  });
  it("the rest: title marks, waiting banners, sort and filter addresses, enter labels, owners and roles without a namespace, late answers", async () => {
    const A = (t: { view: () => ViewHandle }, action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
    const cols = { id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] };
    const rowsOf = (ns: string, ...names: string[]) => names.map((n) => ({ uid: n, ns, name: n, cells: [n] }));
    const scaleInput = (root: Node) => findAll(root, "input").find((n) => n.props.id === "scale-replicas");

    // TableFrame: a mark in the title, a stall while still loading, the rows that came so far, an error without a code.
    {
      const { env } = makeEnv();
      const m = createTableModel();
      m.apply(cols as any);
      m.apply({ id: "1", t: "rows", rows: rowsOf("default", "p1", "p2"), more: true } as any);
      m.toggleMark("p1");
      m.apply({ id: "1", t: "stale", message: "watch paused" } as any);
      const root = createNode("root");
      const dispose = render(() => createComponent(EnvCtx.Provider as any, { value: env, get children() { return createComponent(TableFrame as any, { m, title: "Pods", label: "Pods" }); } }) as any, root);
      expect(textOf(root)).toContain("Still waiting: watch paused. Trying again.");
      // The "Loading… N rows" line is gone: the view slot shows a spinner (LoadSpinner) while the view loads.
      expect(textOf(root)).not.toContain("Loading…");
      m.apply({ id: "1", t: "err", message: "down" } as any);
      expect(textOf(root)).toContain("stale · retrying");
      expect(textOf(root)).toContain("down");
      expect(textOf(root)).not.toContain(": down");
      dispose();
      m.dispose();
    }

    // The same sort key twice: descending.
    {
      const { env, flash } = makeEnv();
      const m = createTableModel();
      m.apply(cols as any);
      tableKeys(env, m, { action: "sortName" } as Binding);
      tableKeys(env, m, { action: "sortName" } as Binding);
      expect(flash.mock.calls.map((c) => c[0])).toEqual(expect.arrayContaining([expect.stringContaining("descending"), expect.stringContaining("ascending")]));
      m.dispose();
      const u = createTableModel();
      u.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }, { name: "CPU", priority: 0 }] } as any);
      u.apply({ id: "1", t: "rows", rows: [{ uid: "a", ns: "default", name: "a", cells: ["a", "10m"] }] } as any);
      tableKeys(env, u, { action: "sortCpu" } as Binding);
      expect(flash).toHaveBeenLastCalledWith("sorted by CPU descending");
      u.dispose();
    }

    const podRes = reg.byGroupResource("", "pods")!;
    // A sort taken out of the address: the model follows and writes nothing back; a second label filter keeps the focus.
    {
      const t = mountList("/ns/default/pods?sort=-NAME&filter=-l%20app%3Dx", podRes);
      t.frame(cols);
      t.frame({ id: "1", t: "rows", rows: rowsOf("default", "p1") });
      const subs = t.subscribe.mock.calls.length;
      t.navigate.mockClear();
      t.router.navigate({ ...t.router.route(), sort: undefined }, { replace: true });
      t.router.navigate({ ...t.router.route(), filter: "-l app=y" }, { replace: true });
      expect(t.navigate).toHaveBeenCalledTimes(2);
      expect(t.subscribe.mock.calls.length).toBe(subs + 1);
      expect(t.subscribe.mock.calls.at(-1)![3]).toEqual({ labelSelector: "app=y" });
      t.dispose();
    }

    // Marks: a marked row that went away while loading leaves nothing to delete; edit with a mark acts on the cursor's row.
    {
      const t = mountList("/ns/default/pods", podRes);
      t.frame(cols);
      t.frame({ id: "1", t: "rows", rows: rowsOf("default", "p1", "p2"), more: true });
      A(t, "markRow");
      t.frame({ id: "1", t: "diff", del: ["p1"] });
      A(t, "delete");
      expect(h.bulkDlgProps).toBeNull();
      A(t, "edit");
      expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "p2", view: "edit" }, { child: true });
      t.dispose();
    }

    // Helm releases enter their values.
    {
      const t = mountList("/ns/default/helm", helmRes);
      expect(t.view().labels?.select).toBe("Values");
      t.dispose();
    }

    // Enter on a CronJob lists its jobs; on a ConfigMap it describes; on a cluster-scoped row the address has no namespace.
    {
      const t = mountList("/ns/default/cronjobs", reg.byGroupResource("batch", "cronjobs")!);
      t.frame(cols);
      t.frame({ id: "1", t: "rows", rows: rowsOf("default", "c1") });
      A(t, "select");
      expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "cronjobs", name: "c1", view: "jobs" }, { child: true });

      // s: the answer comes after another dialog opened, so it opens nothing.
      let ok!: (v: unknown) => void;
      h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (ok = r)));
      A(t, "suspend");
      A(t, "delete");
      ok({ object: { spec: { suspend: true } } });
      await vi.advanceTimersByTimeAsync(10);
      expect(textOf(t.root)).toContain("Delete");
      expect(textOf(t.root)).not.toContain("Resume");
      t.dispose();

      const tc = mountList("/ns/default/configmaps", reg.byGroupResource("", "configmaps")!);
      tc.frame(cols);
      tc.frame({ id: "1", t: "rows", rows: rowsOf("default", "cm1") });
      A(tc, "select");
      expect(tc.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "configmaps", name: "cm1", view: "describe" }, { child: true });
      tc.dispose();

      const tn = mountList("/ns/_/nodes", reg.byGroupResource("", "nodes")!);
      tn.frame(cols);
      tn.frame({ id: "1", t: "rows", rows: rowsOf("", "n1") });
      A(tn, "describe");
      expect(tn.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes", name: "n1", view: "describe" }, { child: true });
      tn.dispose();
    }

    // A CRD of a cluster-scoped kind opens its objects without a namespace.
    {
      const crdRes = reg.byGroupResource("apiextensions.k8s.io", "customresourcedefinitions")!;
      const t = mountList("/ns/_/customresourcedefinitions", crdRes);
      t.frame(cols);
      t.frame({ id: "1", t: "rows", rows: rowsOf("", "clusterroles.rbac.authorization.k8s.io") });
      A(t, "select");
      expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "clusterroles" }, { child: true });
      t.dispose();
    }

    // Owners: a Node (cluster-scoped), and a ReplicaSet of an object that names no namespace.
    {
      const t = mountList("/ns/default/pods", podRes);
      t.frame(cols);
      t.frame({ id: "1", t: "rows", rows: rowsOf("default", "p1") });
      h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default", ownerReferences: [{ controller: true, apiVersion: "v1", kind: "Node", name: "n1" }] } } });
      A(t, "jumpOwner");
      await vi.advanceTimersByTimeAsync(10);
      expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes" }, { child: true });
      expect(t.rememberCursor).toHaveBeenLastCalledWith("/ns/_/nodes", "", "n1");
      t.dispose();

      const t2 = mountList("/ns/default/pods", podRes);
      t2.frame(cols);
      t2.frame({ id: "1", t: "rows", rows: rowsOf("default", "p1") });
      h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { ownerReferences: [{ controller: true, apiVersion: "apps/v1", kind: "ReplicaSet", name: "rs1" }] } } });
      A(t2, "jumpOwner");
      await vi.advanceTimersByTimeAsync(10);
      expect(t2.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "replicasets" }, { child: true });
      t2.dispose();
    }

    // Role rules of a binding: a ClusterRole has no namespace; without RBAC in discovery the plain names are used.
    {
      const rbRes = reg.byGroupResource("rbac.authorization.k8s.io", "rolebindings")!;
      const t = mountList("/ns/default/rolebindings", rbRes, { reg: new Registry(DISCOVERY) });
      t.frame(cols);
      t.frame({ id: "1", t: "rows", rows: rowsOf("default", "rb1") });
      h.getObjectJson.mockResolvedValueOnce({ object: { roleRef: { kind: "ClusterRole", name: "view" } } });
      A(t, "rules");
      await vi.advanceTimersByTimeAsync(10);
      expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "clusterroles", name: "view", view: "rules" }, { child: true });
      h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { namespace: "default" }, roleRef: { kind: "Role", name: "edit" } } });
      A(t, "rules");
      await vi.advanceTimersByTimeAsync(10);
      expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "roles", name: "edit", view: "rules" }, { child: true });
      t.dispose();
    }

    // Drill-downs: a CronJob's jobs when discovery has no Jobs and the object has no uid; a node's pods (no label selector).
    {
      const noJobs = new Registry(DISCOVERY.filter((r) => r.resource !== "jobs"));
      const cjRes = reg.byGroupResource("batch", "cronjobs")!;
      h.getObjectJson.mockResolvedValueOnce({ object: { metadata: {} } });
      const t = mountList("/ns/default/cronjobs/c1/jobs", cjRes, { reg: noJobs });
      await vi.advanceTimersByTimeAsync(10);
      expect(t.subscribe).toHaveBeenLastCalledWith(cjRes.gvr, "default", expect.any(Function), { labelSelector: undefined });
      t.dispose();

      const nodeRes = reg.byGroupResource("", "nodes")!;
      h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { name: "n1" } } });
      const tn = mountList("/ns/_/nodes/n1/pods", nodeRes);
      await vi.advanceTimersByTimeAsync(10);
      expect(tn.subscribe.mock.calls.at(-1)![1]).toBe("");
      expect(tn.subscribe.mock.calls.at(-1)![3]?.labelSelector).toBeUndefined();
      tn.dispose();
    }

    // Scale: the count arrives after another dialog opened (both answers), and a spec without replicas.
    {
      const depRes = reg.byGroupResource("apps", "deployments")!;
      const t = mountList("/ns/default/deployments", depRes);
      t.frame(cols);
      t.frame({ id: "1", t: "rows", rows: rowsOf("default", "web") });
      let ok!: (v: unknown) => void;
      h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (ok = r)));
      A(t, "scale");
      A(t, "delete");
      ok({ object: { spec: { replicas: 3 } } });
      await vi.advanceTimersByTimeAsync(10);
      expect(textOf(t.root)).toContain("Delete");
      expect(scaleInput(t.root)).toBeUndefined();

      let no!: (e: unknown) => void;
      h.getObjectJson.mockImplementationOnce(() => new Promise((_, r) => (no = r)));
      A(t, "scale");
      A(t, "delete");
      no(new Error("gone"));
      await vi.advanceTimersByTimeAsync(10);
      expect(scaleInput(t.root)).toBeUndefined();
      t.dispose();

      const t2 = mountList("/ns/default/deployments", depRes);
      t2.frame(cols);
      t2.frame({ id: "1", t: "rows", rows: rowsOf("default", "web") });
      h.getObjectJson.mockResolvedValueOnce({ object: { spec: {} } });
      A(t2, "scale");
      await vi.advanceTimersByTimeAsync(10);
      expect(scaleInput(t2.root)?.props.value).toBe("");
      t2.dispose();
    }

    // Object change history: enabled on tracked resources, ignored when no row is selected.
    {
      const depRes = reg.byGroupResource("apps", "deployments")!;
      const t = mountList("/ns/default/deployments", depRes, { features: { history: true } });
      expect(t.view().ctxs).toContain("changes");
      t.frame(cols);
      t.frame({ id: "1", t: "rows", rows: [] });
      A(t, "changes");
      expect(t.navigate).not.toHaveBeenCalled();
      t.frame({ id: "1", t: "rows", rows: rowsOf("default", "web") });
      A(t, "changes");
      expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "deployments", name: "web", view: "changes" }, { child: true });
      t.dispose();

      // Pods are not in history resources, so "changes" context is omitted even when feature is on.
      const tp = mountList("/ns/default/pods", podRes, { features: { history: true } });
      expect(tp.view().ctxs).not.toContain("changes");
      tp.dispose();
    }
  });

});

describe("ContainersList", () => {
  it("covers stale resolve/reject, initial error, empty actions, tableKeys, and portForward disabled", async () => {
    // Initial error (first === true) + empty row actions + tableKeys + portForward disabled
    h.getObjectJson.mockRejectedValueOnce(new Error("boom"));
    const t = makeEnv("/ns/_/pods/web-0/containers", { exec: true, portForward: false });
    const initialRoute = t.router.route();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(ContainersList as any, { route: initialRoute });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("cannot read pod web-0: boom");
    expect(t.view().ctxs).not.toContain("pf");
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "portForward" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    h.vtProps.onActivate();
    dispose();

    // Stale resolve and reject after cleanup
    let resC!: (v: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (resC = r)));
    const t2 = makeEnv("/ns/default/pods/web-0/containers");
    const d2 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t2.env,
          get children() {
            return createComponent(ContainersList as any, { route: t2.router.route() });
          },
        }) as any,
      createNode("root"),
    );
    d2();
    resC({ object: { spec: { containers: [] } } });
    await vi.advanceTimersByTimeAsync(10);

    let rejC!: (e: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((_, rej) => (rejC = rej)));
    const t3 = makeEnv("/ns/default/pods/web-0/containers");
    const d3 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t3.env,
          get children() {
            return createComponent(ContainersList as any, { route: t3.router.route() });
          },
        }) as any,
      createNode("root"),
    );
    d3();
    rejC(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
  });
  it("loads containers, restores cursor, coalesces diffs, handles errors and all actions", async () => {
    let resolve2!: (v: unknown) => void;
    h.getObjectJson
      .mockResolvedValueOnce({ object: { spec: { containers: [{ name: "c1" }, { name: "c2" }] } } })
      .mockImplementationOnce(() => new Promise((r) => (resolve2 = r)))
      .mockRejectedValueOnce(new Error("reload err"));

    const t = makeEnv("/ns/default/pods/web-0/containers", { exec: true, portForward: true });
    (t.env.recallCursor as any).mockReturnValue({ ns: "", name: "c2" });
    const initialRoute = t.router.route();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(ContainersList as any, { route: initialRoute });
          },
        }) as any,
      root,
    );

    await vi.advanceTimersByTimeAsync(10);
    const act = (action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
    act("select");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "logs", container: "c2" }, { child: true });
    act("prevLogs");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "logs", container: "c2", previous: true }, { child: true });
    // The logs of all containers are the pod's: a container row offers no such key.
    expect(t.view().ctxs).not.toContain("alllogs");
    t.navigate.mockClear();
    act("allLogs");
    expect(t.navigate).not.toHaveBeenCalled();
    act("shell");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "shell", container: "c2" }, { child: true });
    act("portForward");
    expect(h.fwdDlgProps?.target).toEqual({ kind: "pod", ns: "default", name: "web-0", container: "c2" });
    h.fwdDlgProps.onClose();

    // Watch diff triggers throttled reload; second diff while inflight coalesces
    t.frame({ id: "1", t: "diff" });
    await vi.advanceTimersByTimeAsync(1000);
    t.frame({ id: "1", t: "diff" });
    await vi.advanceTimersByTimeAsync(1000);
    resolve2({ object: { spec: { containers: [{ name: "c1" }, { name: "c2" }] } } });
    await vi.advanceTimersByTimeAsync(10);
    await vi.advanceTimersByTimeAsync(1000);
    expect(textOf(root)).toContain("cannot read pod web-0: reload err");

    dispose();
  });
});

describe("ContainersList: watch frames", () => {
  it("reads the pod once for diffs that come close together, and not for other frames", async () => {
    h.getObjectJson.mockResolvedValue({ object: { spec: { containers: [{ name: "c1" }] } } });
    const t = makeEnv("/ns/default/pods/web-0/containers");
    const root = createNode("root");
    const dispose = render(() => createComponent(EnvCtx.Provider as any, { value: t.env, get children() { return createComponent(ContainersList as any, { route: t.router.route() }); } }) as any, root);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getObjectJson).toHaveBeenCalledTimes(1);
    t.frame({ id: "1", t: "rows", rows: [] });
    t.frame({ id: "1", t: "diff" });
    t.frame({ id: "1", t: "diff" });
    await vi.advanceTimersByTimeAsync(1010);
    expect(h.getObjectJson).toHaveBeenCalledTimes(2);
    dispose();
  });
});

describe("TableFrame controls", () => {
  it("renders <Retry> on stale/err banners and <Clear filter> when filter hides rows", () => {
    const t = makeEnv("/ns/default/pods");
    const retryNow = vi.fn();
    (t.env.ws as any).retryNow = retryNow;
    const m = createTableModel();
    m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    m.apply({ id: "1", t: "stale", code: 504, message: "watch paused" });
    m.setFilter("missing");
    const onClearFilter = vi.fn();
    const onReconnect = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(TableFrame as any, { m, title: "Pods", scope: "default", namespaced: true, label: "Pods", onClearFilter, onReconnect });
          },
        }) as any,
      root,
    );
    const reconn = findAll(root, "button").find((b) => textOf(b).includes("Retry"))!;
    const pd = vi.fn();
    reconn.props.onMouseDown({ preventDefault: pd });
    reconn.props.onClick();
    expect(onReconnect).toHaveBeenCalledTimes(1);
    const clr = findAll(root, "button").find((b) => textOf(b).includes("Clear filter"))!;
    clr.props.onMouseDown({ preventDefault: pd });
    clr.props.onClick();
    expect(pd).toHaveBeenCalledTimes(2);
    expect(onClearFilter).toHaveBeenCalledTimes(1);
    dispose();

    // Error problem panel <Retry> with fallback env.ws.retryNow
    m.apply({ id: "1", t: "err", code: 503, message: "upstream unavailable" });
    const rootErr = createNode("root-err");
    const dErr = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(TableFrame as any, { m, title: "Pods", scope: "default", namespaced: true, label: "Pods" });
          },
        }) as any,
      rootErr,
    );
    const errReconn = findAll(rootErr, "button").find((b) => textOf(b).includes("Retry"))!;
    const pdErr = vi.fn();
    errReconn.props.onMouseDown({ preventDefault: pdErr });
    expect(pdErr).toHaveBeenCalledTimes(1);
    errReconn.props.onClick();
    expect(retryNow).toHaveBeenCalledTimes(1);
    dErr();
    m.dispose();
  });

  it("ResourceList wires onReconnect and onClearFilter to TableFrame", () => {
    const t = makeEnv("/ns/default/pods");
    const retryNow = vi.fn();
    (t.env.ws as any).retryNow = retryNow;
    const root = createNode("root");
    const pod = reg.byGroupResource("", "pods")!;
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(ResourceList as any, { route: t.router.route(), res: pod });
          },
        }) as any,
      root,
    );
    t.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.frame({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name: "p1", cells: ["p1"] }] });
    t.frame({ id: "1", t: "stale", code: 504, message: "paused" });
    t.view().filter!.set("no-match");

    const reconn = findAll(root, "button").find((b) => textOf(b).includes("Retry"))!;
    reconn.props.onClick();
    expect(retryNow).toHaveBeenCalledTimes(1);
    expect(t.subscribe).toHaveBeenCalledTimes(2);

    const clr = findAll(root, "button").find((b) => textOf(b).includes("Clear filter"))!;
    clr.props.onClick();
    expect(t.view().filter!.value()).toBe("");
    dispose();
  });
});

describe("Debug action wiring (pods, containers, nodes)", () => {
  const dbgFeatures = {
    enabled: true,
    node: true,
    images: [{ image: "busybox:1.36", description: "basic shell tools" }],
    profiles: ["general" as const],
  };

  it("opens DebugDialog from pods list and launches /debug route, and hides/flashes when disabled", () => {
    const pod = reg.byGroupResource("", "pods")!;
    // Disabled: hidden includes "debug", pressing debug flashes error
    const tOff = makeEnv("/ns/default/pods", { exec: true });
    const rootOff = createNode("root");
    const dOff = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: tOff.env,
          get children() {
            return createComponent(ResourceList as any, { route: tOff.router.route(), res: pod });
          },
        }) as any,
      rootOff,
    );
    tOff.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tOff.frame({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name: "web-0", cells: ["web-0"] }] });
    expect(tOff.view().hidden).toContain("debug");
    tOff.view().act({ action: "debug" } as Binding, {} as KeyboardEvent);
    expect(tOff.flash).toHaveBeenCalledWith(expect.stringContaining("feature-debug"), "err");
    expect(tOff.flash).toHaveBeenCalledWith(expect.stringContaining("Admin > Server > Debug"), "err");
    dOff();

    // Enabled: opens DebugDialog and navigates to /debug on start
    h.debugDlgProps = null;
    const tOn = makeEnv("/ns/default/pods", { exec: true, debug: dbgFeatures });
    const rootOn = createNode("root");
    const dOn = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: tOn.env,
          get children() {
            return createComponent(ResourceList as any, { route: tOn.router.route(), res: pod });
          },
        }) as any,
      rootOn,
    );
    tOn.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tOn.frame({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name: "web-0", cells: ["web-0"] }] });
    expect(tOn.view().hidden).not.toContain("debug");
    tOn.view().act({ action: "debug" } as Binding, {} as KeyboardEvent);
    expect(h.debugDlgProps?.target).toEqual({ kind: "pod", ns: "default", name: "web-0" });
    h.debugDlgProps.onStart({ op: "debug", mode: "ephemeral", ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general" });
    expect(tOn.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "debug" }, { child: true });
    dOn();
  });

  it("opens DebugDialog from ContainersList with pre-selected container", async () => {
    h.debugDlgProps = null;
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "app" }] } } });
    const t = makeEnv("/ns/default/pods/web-0/containers", { exec: true, debug: dbgFeatures });
    const initialRoute = t.router.route();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(ContainersList as any, { route: initialRoute });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(t.view().hidden).not.toContain("debug");
    t.view().act({ action: "debug" } as Binding, {} as KeyboardEvent);
    expect(h.debugDlgProps?.target).toEqual({ kind: "pod", ns: "default", name: "web-0", container: "app" });
    h.debugDlgProps.onStart({ op: "debug", mode: "ephemeral", ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general", target: "app" });
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "debug" }, { child: true });
    dispose();
  });

  it("opens DebugDialog from nodes list only when node debug is enabled and user is cluster-level admin", () => {
    const node = reg.byGroupResource("", "nodes")!;
    h.debugDlgProps = null;
    const tEditor = makeEnv("/ns/_/nodes", { exec: true, debug: dbgFeatures });
    (tEditor.env.me as any).mode = "local";
    (tEditor.env.me as any).access = { role: "editor", all: true, namespaces: [] };
    const r1 = createNode("root");
    const d1 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: tEditor.env,
          get children() {
            return createComponent(ResourceList as any, { route: tEditor.router.route(), res: node });
          },
        }) as any,
      r1,
    );
    tEditor.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tEditor.frame({ id: "1", t: "rows", rows: [{ uid: "n1", ns: "", name: "worker-1", cells: ["worker-1"] }] });
    tEditor.view().act({ action: "nodeDebug" } as Binding, {} as KeyboardEvent);
    expect(h.debugDlgProps).toBeNull();
    expect(tEditor.flash).toHaveBeenCalledWith(expect.stringContaining("admin"), "err");
    d1();

    const tAdmin = makeEnv("/ns/_/nodes", { exec: true, debug: dbgFeatures });
    (tAdmin.env.me as any).mode = "local";
    (tAdmin.env.me as any).access = { role: "cluster-admin", all: true, namespaces: [] };
    const r2 = createNode("root");
    const d2 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: tAdmin.env,
          get children() {
            return createComponent(ResourceList as any, { route: tAdmin.router.route(), res: node });
          },
        }) as any,
      r2,
    );
    tAdmin.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    tAdmin.frame({ id: "1", t: "rows", rows: [{ uid: "n1", ns: "", name: "worker-1", cells: ["worker-1"] }] });
    expect(tAdmin.view().hidden).not.toContain("nodeDebug");
    tAdmin.view().act({ action: "nodeDebug" } as Binding, {} as KeyboardEvent);
    expect(h.debugDlgProps?.target).toEqual({ kind: "node", name: "worker-1" });
    h.debugDlgProps.onStart({ op: "debug", mode: "node", node: "worker-1", image: "busybox:1.36", profile: "general" });
    expect(tAdmin.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes", name: "worker-1", view: "debug" }, { child: true });
    d2();
  });

  it("shows marked bulk scope in rowMenu and disables namespace picker on drill-down views (A-11, A-15)", () => {
    const pod = reg.byGroupResource("", "pods")!;
    const t = makeEnv("/ns/default/pods");
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(ResourceList as any, { route: t.router.route(), res: pod });
          },
        }) as any,
      root,
    );
    t.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.frame({
      id: "1",
      t: "rows",
      rows: [
        { uid: "u1", ns: "default", name: "web-0", cells: ["web-0"] },
        { uid: "u2", ns: "default", name: "web-1", cells: ["web-1"] },
      ],
    });
    expect(t.view().rowMenu?.()).toEqual({ hidden: [], labels: {} });
    // Mark two rows
    t.view().act({ action: "markAll" } as Binding, {} as KeyboardEvent);
    const rm = t.view().rowMenu?.()!;
    expect(rm.title).toBe("2 marked pods");
    expect(rm.labels.delete).toBe("Delete (2 marked)");
    expect(rm.labels.kill).toBe("Kill (2 marked)");
    expect(rm.disabled).toContain("setImage");
    expect(rm.extra).toEqual([{ label: "Clear marks", key: "ctrl-\\", press: "C-\\", divider: true }]);
    dispose();

    // Drill-down view (CronJob's Jobs): Frame title must NOT have namespaced=true (clickable namespace switcher)
    h.getObjectJson.mockResolvedValueOnce({ object: { metadata: { uid: "cj-1", namespace: "default", name: "nightly" } } });
    const cj = reg.byGroupResource("batch", "cronjobs")!;
    const tDrill = makeEnv("/ns/default/cronjobs/nightly/jobs");
    const rDrill = createNode("root");
    const dDrill = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: tDrill.env,
          get children() {
            return createComponent(ResourceList as any, { route: tDrill.router.route(), res: cj });
          },
        }) as any,
      rDrill,
    );
    expect(h.frameTitle?.namespaced).toBe(false);
    dDrill();
  });
});

describe("TableView: retry, debug refusals and traffic", () => {
  const act = (t: ReturnType<typeof makeEnv>, action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
  const show = (t: ReturnType<typeof makeEnv>, component: unknown, props: Record<string, unknown>) => {
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(component as any, props);
          },
        }) as any,
      root,
    );
    return { root, dispose };
  };
  const rowsOf = (t: ReturnType<typeof makeEnv>, name: string) => {
    t.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.frame({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name, cells: [name] }] });
  };

  it("refuses to open a debug terminal when the feature is off", () => {
    const t = makeEnv("/ns/default/pods", { exec: true });
    openDebug(t.env, { ns: "default", resource: "pods", name: "web-0", view: "debug" }, { op: "debug", mode: "ephemeral", ns: "default", pod: "web-0", image: "busybox", profile: "general" });
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("feature-debug"), "err");
    expect(t.navigate).not.toHaveBeenCalled();
  });

  it("retries the list on the retry key and ignores debug keys without a row", () => {
    const t = makeEnv("/ns/default/pods", { exec: true });
    const retryNow = vi.fn();
    (t.env.ws as any).retryNow = retryNow;
    const m = show(t, ResourceList, { route: t.router.route(), res: reg.byGroupResource("", "pods")! });
    t.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.frame({ id: "1", t: "rows", rows: [] });
    for (const a of ["debug", "nodeDebug", "traffic"]) act(t, a);
    expect(t.flash).not.toHaveBeenCalled();
    expect(t.navigate).not.toHaveBeenCalled();
    t.frame({ id: "1", t: "err", code: 503, message: "down" });
    expect(t.view().ctxs).toContain("retry");
    const before = t.subscribe.mock.calls.length;
    act(t, "retry");
    expect(retryNow.mock.calls.length + t.subscribe.mock.calls.length).toBeGreaterThan(before);
    m.dispose();
  });

  it("names who calls a workload before deleting or stopping it, and opens its traffic view", async () => {
    const t = makeEnv("/ns/default/deployments", { delete: true, scale: true, trafficmap: true });
    h.getObjectJson.mockResolvedValue({ object: { spec: { replicas: 2 } } });
    const m = show(t, ResourceList, { route: t.router.route(), res: reg.byGroupResource("apps", "deployments")! });
    rowsOf(t, "api");
    expect(t.view().ctxs).toContain("traffic");
    act(t, "traffic");
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ resource: "deployments", name: "api", view: "traffic" }), { child: true });

    act(t, "delete");
    await vi.waitFor(() => expect(textOf(m.root)).toContain("[callers of Deployment default/api]"));
    findAll(m.root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(textOf(m.root)).not.toContain("[callers of");

    act(t, "scale");
    await vi.advanceTimersByTimeAsync(10);
    const input = findAll(m.root, "input")[0]!;
    input.props.onInput({ currentTarget: { value: "0" } });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("[callers of Deployment default/api]"));
    m.dispose();
  });

  it("reads the containers again on the retry key or button, and refuses debug when it is off", async () => {
    h.getObjectJson.mockRejectedValueOnce(new Error("boom")).mockRejectedValueOnce(new Error("still"));
    h.getObjectJson.mockResolvedValue({ object: { spec: { containers: [{ name: "app" }] } } });
    const t = makeEnv("/ns/default/pods/web-0/containers", { exec: true });
    const m = show(t, ContainersList, { route: t.router.route() });
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(m.root)).toContain("boom");
    act(t, "retry");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(m.root)).toContain("still");
    findAll(m.root, "button").find((b) => textOf(b).includes("Retry"))!.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(m.root)).not.toContain("still");
    expect(h.getObjectJson).toHaveBeenCalledTimes(3);
    act(t, "debug");
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("feature-debug"), "err");
    m.dispose();
  });

  it("closes the container debug dialog without starting anything", async () => {
    h.debugDlgProps = null;
    h.getObjectJson.mockResolvedValue({ object: { spec: { containers: [{ name: "app" }] } } });
    const t = makeEnv("/ns/default/pods/web-0/containers", { exec: true, debug: { enabled: true, images: [{ image: "busybox" }], profiles: ["general"] } });
    const m = show(t, ContainersList, { route: t.router.route() });
    await vi.advanceTimersByTimeAsync(10);
    act(t, "debug");
    h.debugDlgProps.onClose();
    expect(t.navigate).not.toHaveBeenCalled();
    m.dispose();
  });

  it("keeps the delete dialog usable when the callers note cannot be drawn", async () => {
    const t = makeEnv("/ns/default/deployments", { delete: true, trafficmap: true });
    const m = show(t, ResourceList, { route: t.router.route(), res: reg.byGroupResource("apps", "deployments")! });
    rowsOf(t, "unreadable");
    act(t, "delete");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(m.root)).toContain("Delete Deployment default/unreadable");
    expect(textOf(m.root)).not.toContain("[callers of");
    m.dispose();
  });

  it("gives the r key to retry when the list failed before any row, instead of restart", () => {
    const t = makeEnv("/ns/default/deployments", { restart: true });
    const m = show(t, ResourceList, { route: t.router.route(), res: reg.byGroupResource("apps", "deployments")! });
    expect(t.view().ctxs).toContain("restart");
    t.frame({ id: "1", t: "err", code: 503, message: "down" });
    expect(t.view().ctxs).toContain("retry");
    expect(t.view().ctxs).not.toContain("restart");
    m.dispose();
  });

  it("says node debug is off when the node list has no debug feature", () => {
    const t = makeEnv("/ns/_/nodes", { exec: true });
    const m = show(t, ResourceList, { route: t.router.route(), res: reg.byGroupResource("", "nodes")! });
    t.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.frame({ id: "1", t: "rows", rows: [{ uid: "n1", ns: "", name: "worker-1", cells: ["worker-1"] }] });
    act(t, "nodeDebug");
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("debug"), "err");
    m.dispose();
  });
});

const DBG = { enabled: true, node: true, images: [{ image: "busybox", description: "" }], profiles: ["general" as const] };

describe("TableView: less common states", () => {
  const act = (t: ReturnType<typeof makeEnv>, action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
  const show = (t: ReturnType<typeof makeEnv>, component: unknown, props: Record<string, unknown>) => {
    const root = createNode("root");
    const dispose = render(
      () => createComponent(EnvCtx.Provider as any, { value: t.env, get children() { return createComponent(component as any, props); } }) as any,
      root,
    );
    return { root, dispose };
  };
  const rowsOf = (t: ReturnType<typeof makeEnv>, name: string) => {
    t.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.frame({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name, cells: [name] }] });
  };
  const aborted = () => Promise.reject(new ApiError(0, "aborted", "request cancelled"));

  it("keeps the cluster of the current page when a debug terminal opens", () => {
    const t = makeEnv("/c/prod/ns/default/pods", { exec: true, debug: DBG });
    openDebug(t.env, { ns: "default", resource: "pods", name: "web-0", view: "debug" }, { op: "debug", mode: "ephemeral", ns: "default", pod: "web-0", image: "busybox", profile: "general" });
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ cluster: "prod", view: "debug" }), { child: true });
  });

  it("shows the caller's empty message until a filter hides everything, and marks a problem that will not be retried", () => {
    const t = makeEnv();
    const m = createTableModel();
    m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    m.apply({ id: "1", t: "rows", rows: [] });
    const a = show(t, TableFrame, { m, title: "Pods", label: "Pods", empty: { text: "Nothing shared yet", hint: "Add one" } });
    expect(textOf(a.root)).toContain("Nothing shared yet");
    m.setFilter("zz");
    expect(textOf(a.root)).not.toContain("Nothing shared yet");
    a.dispose();

    m.setFilter("");
    m.apply({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "d", name: "a", cells: ["a"] }] });
    const b = show(t, TableFrame, { m, title: "Pods", label: "Pods", problem: { kind: "error", title: "gone", retrying: false } });
    expect(h.frameTitle.extra).toBe("[stale]");
    b.dispose();
    m.dispose();
  });

  it("names a slow API server without a detail, and offers no retry where there is none", () => {
    const t = makeEnv();
    const m = createTableModel();
    m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    m.apply({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "d", name: "a", cells: ["a"] }] });
    m.apply({ id: "1", t: "stale", code: 504, message: "" });
    const a = show(t, TableFrame, { m, title: "Pods", label: "Pods" });
    expect(textOf(a.root)).toContain(TIMEOUT_TITLE);
    expect(findAll(a.root, "button").some((b) => textOf(b).includes("Retry"))).toBe(false);
    a.dispose();

    m.apply({ id: "1", t: "rows", rows: [] });
    m.apply({ id: "1", t: "err", code: 500, message: "broken" });
    const c = show(t, TableFrame, { m, title: "Pods", label: "Pods" });
    expect(textOf(c.root)).toContain("broken");
    expect(findAll(c.root, "button").some((b) => textOf(b).includes("Retry"))).toBe(false);
    c.dispose();

    m.apply({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "d", name: "a", cells: ["a"] }] });
    m.setFilter("zz");
    const d = show(t, TableFrame, { m, title: "Pods", label: "Pods" });
    findAll(d.root, "button").find((b) => textOf(b).includes("Clear filter"))!.props.onClick();
    expect(m.filter()).toBe("");
    d.dispose();
    m.dispose();
  });

  it("stays quiet when a lookup behind a key is cancelled", async () => {
    for (const [url, res, action] of [
      ["/ns/default/cronjobs", reg.byGroupResource("batch", "cronjobs")!, "suspend"],
      ["/ns/default/pods", reg.byGroupResource("", "pods")!, "jumpOwner"],
      ["/ns/default/rolebindings", reg.byGroupResource("rbac.authorization.k8s.io", "rolebindings")!, "rules"],
    ] as const) {
      const t = makeEnv(url);
      const m = show(t, ResourceList, { route: t.router.route(), res });
      rowsOf(t, "x");
      h.getObjectJson.mockImplementationOnce(aborted);
      act(t, action);
      await vi.advanceTimersByTimeAsync(10);
      expect(h.getObjectJson).toHaveBeenCalled();
      expect(t.flash).not.toHaveBeenCalled();
      m.dispose();
      h.getObjectJson.mockClear();
    }
  });

  it("offers Uninstall for marked releases, and opens the row menu where the click was", () => {
    const t = makeEnv("/ns/default/helm");
    const m = show(t, ResourceList, { route: t.router.route(), res: helmRes });
    rowsOf(t, "rel");
    act(t, "markRow");
    const menu = t.view().rowMenu!();
    expect(menu.labels.delete).toMatch(/^Uninstall/);
    const at: unknown[] = [];
    setRowMenuSource((p) => at.push(p));
    const row = createNode("root");
    const done = render(() => h.vtProps.rowActions("u1"), row);
    const button = findAll(row, "button")[0]!;
    button.props.onClick({ stopPropagation() {}, currentTarget: {}, clientX: 7, clientY: 9 });
    button.props.onClick({ stopPropagation() {}, currentTarget: {} });
    expect(at).toEqual([{ x: 7, y: 9 }, { x: 0, y: 0 }]);
    setRowMenuSource(undefined);
    done();
    m.dispose();
  });

  it("asks for a scale without a traffic note when the traffic map is off", () => {
    const t = makeEnv("/ns/default/deployments");
    const m = show(t, ResourceList, { route: t.router.route(), res: reg.byGroupResource("apps", "deployments")! });
    rowsOf(t, "web");
    h.getObjectJson.mockResolvedValue({ object: { spec: { replicas: 1 } } });
    act(t, "scale");
    expect(textOf(m.root)).toContain("Scale");
    expect(textOf(m.root)).not.toContain("callers of");
    m.dispose();
  });

  it("keeps the containers shown when retrying after a later failure, and remembers no cursor without a row", async () => {
    h.getObjectJson
      .mockResolvedValueOnce({ object: { spec: { containers: [{ name: "app" }] } } })
      .mockRejectedValueOnce(new Error("later"))
      .mockResolvedValue({ object: { spec: { containers: [{ name: "app" }] } } });
    const t = makeEnv("/ns/default/pods/web-0/containers", { exec: true, debug: DBG });
    const c = show(t, ContainersList, { route: t.router.route() });
    await vi.advanceTimersByTimeAsync(10);
    t.frame({ id: "1", t: "diff" });
    await vi.advanceTimersByTimeAsync(1010);
    expect(textOf(c.root)).toContain("later");
    act(t, "retry");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(c.root)).not.toContain("later");

    h.debugDlgProps = null;
    act(t, "debug");
    t.rememberCursor.mockClear();
    h.getObjectJson.mockResolvedValue({ object: {} });
    t.frame({ id: "1", t: "diff" });
    await vi.advanceTimersByTimeAsync(1010);
    h.debugDlgProps.onStart({ op: "debug", mode: "ephemeral", ns: "default", pod: "web-0", image: "busybox", profile: "general" });
    expect(t.rememberCursor).not.toHaveBeenCalled();
    expect(t.navigate).toHaveBeenCalled();
    c.dispose();
  });
});
