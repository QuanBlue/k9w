import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { HELM_GROUP } from "../helm";
import type { Binding } from "../keys";
import { Registry, type ResourceInfo } from "../resources";
import { createRouter } from "../router";
import { createTableModel } from "../table/model";
import { DISCOVERY } from "../test/fixtures";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { ContainersList, openShell, ResourceList, TableFrame, tableKeys } from "./TableView";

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
  actionDlgProps: null as any,
  bulkDlgProps: null as any,
  fwdDlgProps: null as any,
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

vi.mock("../favs", () => ({
  favourites: () => h.favs,
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: { title?: any; children: unknown }) => {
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

function makeEnv(url = "/ns/default/pods", features: Record<string, boolean> = { exec: true, edit: true, delete: true, portForward: true, secretReveal: true, scale: true, restart: true, nodeOps: true, cronOps: true }) {
  const [path, query] = url.split("?");
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, path!, query ? "?" + query : "");
  const navigate = vi.spyOn(router, "navigate");
  const flash = vi.fn();
  const back = vi.fn();
  const rememberCursor = vi.fn();
  let view: ViewHandle | null = null;
  let onFrame: ((f: any) => void) | undefined;
  const subscribe = vi.fn((_gvr: string, _ns: string, cb: (f: any) => void) => {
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
    expect(txt).toContain("watch paused");
    expect(txt).toContain("prop error");
    expect(txt).toContain("Explained. 400: bad selector. These rows are old.");
    expect(txt).toContain("prop notice");
    h.vtProps.onActivate();
    expect(onActivate).toHaveBeenCalled();

    dispose();
    m.dispose();
  });
});

describe("ResourceList", () => {
  function mountList(url: string, res: ResourceInfo, opts: { features?: Record<string, boolean>; cursor?: { ns: string; name: string } } = {}) {
    const t = makeEnv(url, opts.features);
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
    findAll(t.root, "input")[0]!.props.onInput({ currentTarget: { value: "p1" } });
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.deleteObject).toHaveBeenCalled();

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
    act("allLogs");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "logs", container: "*" }, { child: true });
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
