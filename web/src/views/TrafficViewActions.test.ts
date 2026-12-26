// The :traffic view's own behaviour: graph mode, keys, hidden namespaces, images, errors and
// refresh. The graph, the panel, the list and the dialog are tested on their own.
import { createRoot, createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { currentCluster } from "../cluster";
import type { Binding } from "../keys";
import { ALL_NS } from "../router";
import { createComponent, createNode, findAll, insert, render, textOf, type Node } from "../test/renderer";
import { TRAFFIC_DISCLAIMER, type TrafficEdge, type TrafficMap, type TrafficNode } from "../traffic";
import { NOT_MOVED } from "../trafficNsLayout";
import { trafficPrefsKey } from "../trafficPrefs";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import TrafficView from "./TrafficView";

const h = vi.hoisted(() => ({
  getMap: vi.fn(),
  getFocus: vi.fn(),
  selected: undefined as { uid: string } | undefined,
  model: null as any,
  table: null as any,
  graph: null as any,
  panel: null as any,
  pane: null as any,
  menu: null as any,
  modal: null as any,
  items: null as any,
  tableKeys: vi.fn((..._a: unknown[]) => false),
  focusGrid: vi.fn(),
  copyImage: vi.fn(async (..._a: unknown[]) => {}),
  downloadBlob: vi.fn(),
  preset: vi.fn(),
  favs: ["", "shop", "data"] as string[],
  hidden: false,
  vis: null as null | (() => void),
  graphBoom: false,
}));

vi.mock("../traffic", async (orig) => ({
  ...(await orig<typeof import("../traffic")>()),
  getTrafficMap: (...a: unknown[]) => h.getMap(...a),
  getTrafficFocus: (...a: unknown[]) => h.getFocus(...a),
}));
vi.mock("../table/model", async (orig) => {
  const real = await orig<typeof import("../table/model")>();
  return { createTableModel: () => (h.model = Object.assign(real.createTableModel(), { selectedRow: () => h.selected })) };
});
vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...a: unknown[]) => h.tableKeys(...a),
  TableFrame: (p: any) => {
    h.table = p;
    const el = createNode("table-frame");
    insert(el, () => p.bar);
    insert(el, () => p.foot);
    return el;
  },
}));
vi.mock("./TrafficGraph", () => ({
  default: (p: any) => {
    if (h.graphBoom) throw new Error("chunk lost");
    h.graph = p;
    return createNode("graph");
  },
}));
vi.mock("./TrafficNodePanel", () => ({
  TrafficNodePanel: (p: any) => {
    h.panel = p;
    const el = createNode("node-panel");
    insert(el, () => p.view);
    return el;
  },
}));
vi.mock("./TrafficObjectPane", () => ({ TrafficObjectPane: (p: any) => ((h.pane = p), createNode("object-pane")) }));
vi.mock("../components/Splitter", () => ({ Splitter: () => createNode("splitter") }));
vi.mock("./TrafficNsMenu", () => ({ TrafficNsMenu: (p: any) => ((h.menu = p), createNode("ns-menu")) }));
vi.mock("./TrafficEdgeModal", () => ({ TrafficEdgeModal: (p: any) => ((h.modal = p), createNode("edge-modal")) }));
vi.mock("../components/AdminBar", () => ({ ToolbarActions: (p: any) => ((h.items = () => p.items), createNode("bar")) }));
vi.mock("../components/Frame", () => ({
  Frame: (p: any) => {
    const el = createNode("frame");
    el.props.title = () => p.title;
    insert(el, () => p.children);
    return el;
  },
  Banner: (p: any) => {
    const el = createNode("banner");
    insert(el, () => p.children);
    return el;
  },
}));
vi.mock("../blob", () => ({ copyImage: (...a: unknown[]) => h.copyImage(...a), downloadBlob: (...a: unknown[]) => h.downloadBlob(...a) }));
vi.mock("../clusters", async (orig) => ({ ...(await orig<typeof import("../clusters")>()), presetClusterEdit: (...a: unknown[]) => h.preset(...a) }));
vi.mock("../favs", () => ({ favourites: () => h.favs }));
vi.mock("../viewLoad", async (orig) => ({
  ...(await orig<typeof import("../viewLoad")>()),
  isPageHidden: () => h.hidden,
  onVisibilityChange: (fn: () => void) => ((h.vis = fn), () => (h.vis = null)),
}));

const wl = (ns: string, name: string, extra: Partial<TrafficNode> = {}): TrafficNode => ({ id: `Deployment/${ns}/${name}`, kind: "Deployment", namespace: ns, name, traced: true, ...extra });
const web = wl("shop", "web");
const pay = wl("shop", "pay");
const db = wl("data", "pg");
const ext: TrafficNode = { id: "External", kind: "External", name: "MariaDB", traced: false };
const edge = (from: TrafficNode, to: TrafficNode, o: Partial<TrafficEdge> = {}): TrafficEdge => ({ from: from.id, to: to.id, kind: "request", rps: 5, source: "otel", directed: true, ...o });
const EDGES = [edge(web, pay, { failedRatio: 0.2 }), edge(pay, db, { kind: "database" }), edge(pay, ext)];
const MAP: TrafficMap = { supported: true, source: "otel", window: "15m", windows: ["15m", "1h"], asOf: "2026-12-22T12:00:00Z", nodes: [web, pay, db, ext], edges: EDGES, quiet: [wl("shop", "idle", { traced: false }), wl("data", "sleepy")] };

interface Opts {
  ns?: string;
  name?: string;
  focus?: boolean;
  superAdmin?: boolean;
  resources?: boolean;
  /** The calls with other namespaces: on in these tests unless said otherwise. */
  others?: boolean;
  /** Starts on the table in these tests; the app starts on the graph. */
  view?: "graph";
}

function mount(o: Opts = {}) {
  const ns = o.ns ?? "shop";
  const key = trafficPrefsKey("ann", currentCluster());
  store.set(key, JSON.stringify({ view: o.view ?? "table", ...JSON.parse(store.get(key) ?? "{}") }));
  if (o.others !== false) store.set(key, JSON.stringify({ others: true, ...JSON.parse(store.get(key) ?? "{}") }));
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const navigate = vi.fn();
  const back = vi.fn();
  const [user, setUser] = createSignal("ann");
  const env = {
    reg: { byGroupResource: (_g: string, r: string) => (o.resources === false ? undefined : { urlName: r }) },
    router: { navigate, back },
    me: { get username() { return user(); }, superAdmin: o.superAdmin ?? true, groups: ["k9w:super-admin"], mode: "local", features: {} },
    flash,
    back,
    setFullScreen: vi.fn(),
    setView: (v: ViewHandle | null) => (view = v),
  } as unknown as Env;
  const [route, setRoute] = createSignal({ ns, resource: "traffic", name: o.name });
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(TrafficView as any, {
            get route() {
              return route() as any;
            },
            focusRes: o.focus ? ({ kind: "Deployment", urlName: "deployments" } as any) : undefined,
          });
        },
      }) as any,
    root,
  );
  const act = (action: string, key = "") => view!.act!({ action } as Binding, { key } as KeyboardEvent);
  const item = (k: string) => (h.items!() as any[]).find((i) => i.key === k);
  return { env, root, dispose, view: () => view!, act, item, flash, navigate, back, setRoute, setUser };
}

/** Reads a prop without leaving a memo behind that outlives the component. */
const peek = <T>(read: () => T): T =>
  createRoot((dispose) => {
    const v = read();
    dispose();
    return v;
  });
const walk = (n: Node): Node[] => [n, ...n.kids.flatMap(walk)];
const byClass = (root: Node, c: string) => walk(root).filter((n) => String(n.props.class ?? "").split(" ").includes(c));
const has = (root: Node, tag: string) => findAll(root, tag).length > 0;
const button = (root: Node, text: string) => findAll(root, "button").find((b) => textOf(b).trim().replace(/\s+/g, " ") === text)!;
const tick = () => vi.advanceTimersByTimeAsync(20);
const toGraph = async (t: ReturnType<typeof mount>) => {
  t.act("tmView");
  await tick();
  await tick();
};
const selectEdge = (from: TrafficNode, to: TrafficNode) => (h.selected = { uid: h.model.keys().find((k: string) => k.startsWith(`${from.id}\0${to.id}\0`))! });

let store: Map<string, string>;
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
  vi.setSystemTime(new Date("2026-12-22T12:00:30Z"));
  vi.clearAllMocks();
  Object.assign(h, { selected: undefined, table: null, graph: null, panel: null, menu: null, modal: null, items: null, hidden: false, vis: null, graphBoom: false, favs: ["", "shop", "data"] });
  h.getMap.mockReset().mockResolvedValue(MAP);
  h.getFocus.mockReset().mockResolvedValue({ ...MAP, focus: pay.id });
  store = new Map();
  vi.stubGlobal("localStorage", { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) });
  vi.stubGlobal("window", { isSecureContext: true });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("traffic view: one namespace", () => {
  it("leaves out the other namespaces until asked, in the table and the graph", async () => {
    const t = mount({ others: false });
    await tick();
    expect(h.model.keys()).toHaveLength(2);
    expect(t.item("o")).toMatchObject({ label: "other namespaces", active: false, hidden: false });
    expect(t.item("o").title).toContain("1 workload not shown now");
    expect(t.item("n").hidden).toBe(true);
    t.act("tmNs");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("press o"), "info");
    await toGraph(t);
    expect(h.graph.nodes.map((n: TrafficNode) => n.id)).toEqual([web.id, pay.id, ext.id]);
    t.act("tmOthers");
    await tick();
    expect(h.graph.nodes).toHaveLength(4);
    expect(h.graph.edges).toHaveLength(3);
    expect([...store.values()].join()).toContain('"others":true');
    t.item("o").onClick();
    await tick();
    expect(h.graph.nodes).toHaveLength(3);
    t.dispose();
  });

  it("hides the group of unlisted namespaces too, and says where the calls are", async () => {
    const rest: TrafficNode = { id: "OtherNamespaces", kind: "OtherNamespaces", traced: false };
    h.getMap.mockResolvedValue({ ...MAP, nodes: [web, rest], edges: [edge(rest, web)], quiet: [] });
    const t = mount({ others: false });
    await tick();
    expect(h.model.keys()).toHaveLength(0);
    expect(peek(() => h.table.empty)).toMatchObject({ text: "No calls inside shop in this window." });
    expect(t.item("o").title).not.toContain("workload");
    t.dispose();
  });

  it("has no such switch for all namespaces or around one object", async () => {
    for (const o of [{ ns: ALL_NS }, { focus: true, name: "pay" }]) {
      const t = mount({ ...o, others: false });
      await tick();
      expect(t.view().hidden).toContain("tmOthers");
      expect(t.item("o").hidden).toBe(true);
      expect(h.model.keys()).toHaveLength(3);
      t.act("tmOthers");
      expect(h.model.keys()).toHaveLength(3);
      t.dispose();
    }
  });
});

describe("traffic view: graph", () => {
  it("opens the graph and returns to the table, with its keys", async () => {
    const t = mount();
    await tick();
    expect(t.view().hidden).toEqual(["tmHops", "tmGroup", "tmImage", "tmCopy", "tmReset"]);
    expect(t.item("o")).toMatchObject({ label: "other namespaces: on", active: true });
    expect(t.view().ctxs).toContain("nsKeys");
    expect(t.view().filter).toBeDefined();
    expect(t.item("v").label).toBe("graph");
    await toGraph(t);
    expect(has(t.root, "graph")).toBe(true);
    expect(t.view().hidden).toEqual(["tmHops"]);
    expect(t.view().filter).toBeUndefined();
    expect(t.view().labels).toMatchObject({ tmView: "Table" });
    expect(t.item("v").title).toBe("Switch to table view (v)");
    expect(t.item("n").hidden).toBe(true);
    const title = findAll(t.root, "frame")[0]!.props.title();
    expect(title).toMatchObject({ name: "Traffic", scope: "shop", count: "3", extra: "15m · otel · graph" });
    t.item("v").onClick();
    await tick();
    expect(has(t.root, "table-frame")).toBe(true);
    t.dispose();
  });

  it("picks a card, opens its panel on Enter and closes it with Esc before leaving", async () => {
    const t = mount();
    await tick();
    await toGraph(t);
    h.graph.onSelectNode(pay.id);
    expect(t.view().selection!()).toEqual({ ns: "shop", name: "pay" });
    h.graph.onSelectNode(ext.id);
    expect(t.view().selection!()).toBeUndefined();
    h.graph.onSelectNode(null);
    expect(t.view().selection!()).toBeUndefined();
    h.graph.onSelectNode(db.id);
    h.graph.onPick(db.id);
    expect(has(t.root, "node-panel")).toBe(false);
    t.act("select");
    await tick();
    expect(h.graph.picked).toBe(db.id);
    expect(h.graph.sideOpen).toBe(true);
    expect(h.panel.node.id).toBe(db.id);
    expect(h.panel.edges).toEqual(EDGES);
    expect(h.panel.nodeById.get(web.id)).toEqual(web);
    expect(peek(() => h.panel.partial)).toBe("Only its traffic with shop is on this map.");
    expect(h.panel.window).toBe("15m");
    expect(peek(() => h.panel.onFocus)).toBeDefined();
    // With the panel open a click on another card moves it there.
    h.graph.onPick(web.id);
    expect(h.panel.node.id).toBe(web.id);
    expect(peek(() => h.panel.partial)).toBeUndefined();
    t.act("escape");
    expect(has(t.root, "node-panel")).toBe(false);
    expect(t.back).not.toHaveBeenCalled();
    t.act("escape");
    expect(t.back).toHaveBeenCalled();
    h.graph.onPick(web.id, true);
    h.panel.onClose();
    expect(has(t.root, "node-panel")).toBe(false);
    t.dispose();
  });

  it("describes and focuses the selected card, and opens arrow details", async () => {
    const t = mount();
    await tick();
    await toGraph(t);
    t.act("describe");
    t.act("tmFocus");
    expect(t.navigate).not.toHaveBeenCalled();
    h.graph.onSelectNode(pay.id);
    // Beside the graph, not as a page.
    t.act("describe");
    expect(t.navigate).not.toHaveBeenCalled();
    expect(h.pane.route).toEqual({ ns: "shop", resource: "deployments", name: "pay", view: "describe" });
    expect(h.panel.node.id).toBe(pay.id);
    t.act("tmFocus");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "shop", resource: "deployments", name: "pay", view: "traffic" }, { child: true });
    h.graph.onFocusNode(ext);
    expect(t.flash).toHaveBeenLastCalledWith("External (MariaDB) is not a Kubernetes workload or Service", "warn");
    h.graph.onPick(pay.id, true);
    h.panel.onTab(db, "logs");
    expect(h.pane.route).toEqual({ ns: "data", resource: "deployments", name: "pg", view: "logs" });
    h.panel.onTab(ext, "describe");
    expect(t.flash).toHaveBeenLastCalledWith("External (MariaDB) has no Kubernetes object to describe", "warn");
    h.panel.onFocus(web);
    h.graph.onOpenEdge(EDGES[1]);
    expect(h.modal.edge).toBe(EDGES[1]);
    expect(h.modal.fromNode).toEqual(pay);
    expect(h.modal.toNode).toEqual(db);
    // While the dialog is open the view takes no key.
    t.navigate.mockClear();
    t.act("describe");
    expect(t.navigate).not.toHaveBeenCalled();
    h.modal.onDescribe(web);
    expect(has(t.root, "edge-modal")).toBe(false);
    h.graph.onOpenEdge(EDGES[0]);
    h.modal.onClose();
    expect(has(t.root, "edge-modal")).toBe(false);
    t.dispose();
  });

  it("opens a view in the panel, gives it the keys while it is in use and closes it for another card", async () => {
    const t = mount({ view: "graph" });
    await tick();
    await tick();
    h.graph.onPick(pay.id, true);
    expect(has(t.root, "splitter")).toBe(true); // the details have the same width as the views
    h.panel.onTab(pay, "pods");
    expect(has(t.root, "object-pane")).toBe(true);
    expect(has(t.root, "splitter")).toBe(true);
    expect(peek(() => h.graph.paned)).toBe(true);
    const inner = { ctxs: ["table"], helpTitle: "Pods", act: vi.fn() };
    h.pane.onView(inner);
    expect(t.view()).toBe(inner);
    // The keyboard goes back to the graph and to the panel again.
    const cols = byClass(t.root, "tm-graph-cols")[0]!;
    cols.props.onFocusIn({ target: { closest: () => null } });
    expect(t.view().helpTitle).toBe("Traffic map");
    cols.props.onPointerDown({ target: { closest: () => ({}) } });
    expect(t.view()).toBe(inner);
    h.pane.onFullScreen(true);
    expect(peek(() => h.panel.max)).toBe(true);
    expect(t.env.setFullScreen).toHaveBeenLastCalledWith(true);
    h.pane.onBack();
    expect(has(t.root, "object-pane")).toBe(false);
    expect(has(t.root, "node-panel")).toBe(true);
    expect(peek(() => h.panel.max)).toBe(false);
    expect(t.view().helpTitle).toBe("Traffic map");
    h.panel.onTab(pay, "logs");
    h.graph.onPick(web.id);
    expect(h.panel.node.id).toBe(web.id);
    expect(has(t.root, "object-pane")).toBe(false);
    t.dispose();
  });

  it("comes back from a page to the graph with the same details open", async () => {
    const first = mount({ view: "graph" });
    await tick();
    await tick();
    h.graph.onPick(pay.id, true);
    h.panel.onTab(pay, "pods");
    const at = { ns: "shop", resource: "pods", name: "pay-1", view: "containers" };
    h.pane.onRoute(at);
    h.panel.onPage();
    expect(first.navigate).toHaveBeenLastCalledWith(at, { child: true });
    first.dispose();
    // Another map in between does not use it up.
    const other = mount({ focus: true, name: "pay" });
    await tick();
    expect(has(other.root, "node-panel")).toBe(false);
    other.dispose();
    const again = mount({ view: "graph" });
    await tick();
    await tick();
    expect(has(again.root, "graph")).toBe(true);
    expect(h.panel.node.id).toBe(pay.id);
    expect(peek(() => h.panel.tab)).toBe("pods");
    expect(h.pane.route).toEqual(at);
    again.dispose();
    const third = mount();
    await tick();
    expect(has(third.root, "node-panel")).toBe(false);
    third.dispose();
  });

  it("remembers the table once it was chosen", async () => {
    const t = mount({ view: "graph" });
    await tick();
    await tick();
    expect(has(t.root, "graph")).toBe(true);
    t.act("tmView");
    await tick();
    expect(has(t.root, "table-frame")).toBe(true);
    expect(JSON.parse(store.get(trafficPrefsKey("ann", "default"))!).view).toBe("table");
    t.dispose();
  });

  it("does nothing for a kind the server does not serve", async () => {
    const t = mount({ resources: false });
    await tick();
    selectEdge(web, pay);
    t.act("describe");
    t.act("tmFocus");
    expect(t.navigate).not.toHaveBeenCalled();
    t.dispose();
  });

  it("switches grouping, stores moved cards and resets them", async () => {
    const t = mount();
    await tick();
    const before = [...store.values()];
    t.act("tmGroup");
    t.act("tmReset");
    expect([...store.values()]).toEqual(before);
    await toGraph(t);
    const tools = () => h.graph.tools as any[];
    const tool = (icon: string) => tools().find((x) => x.icon === icon);
    expect(tool("group").title).toBe("Group by role (b)");
    expect(tool("undo").hidden).toBe(true);
    h.graph.onMoved({ groups: { "ns:shop": [1, 2] }, cards: {} });
    expect(tool("undo").hidden).toBe(false);
    expect(h.graph.moved.groups).toHaveProperty("ns:shop");
    tool("undo").onClick();
    expect(h.graph.moved).toEqual(NOT_MOVED);
    h.graph.onMoved({ groups: { "ns:shop": [1, 2] }, cards: {} });
    t.act("tmReset");
    expect(h.graph.moved).toEqual(NOT_MOVED);
    t.act("tmGroup");
    expect(h.graph.groupBy).toBe("role");
    expect(t.flash).toHaveBeenLastCalledWith("graph by role");
    expect(tool("group").title).toBe("Group by namespace (b)");
    tool("group").onClick();
    expect(t.flash).toHaveBeenLastCalledWith("graph by namespace");
    expect(store.get(trafficPrefsKey("ann", "default"))).toContain('"by":"ns"');
    t.dispose();
  });

  it("saves and copies the whole map as an image", async () => {
    const t = mount();
    await tick();
    await toGraph(t);
    // Before the graph hands out its painter there is nothing to take.
    t.act("tmImage");
    expect(h.downloadBlob).not.toHaveBeenCalled();
    const blob = new Blob(["png"]);
    const make = vi.fn(async (..._a: string[]) => blob);
    h.graph.onImage(make);
    t.act("tmImage");
    await tick();
    expect(make.mock.calls[0]![0]).toBe("Traffic map: shop (cluster default)");
    expect(make.mock.calls[0]![1]).toMatch(/^last 15m to 2026-12-2\d \d\d:\d\d .+ · No arrow means not seen, not unused\.$/);
    expect(h.downloadBlob).toHaveBeenCalledWith(expect.stringMatching(/^k9w-traffic-default-shop-.*\.png$/), blob);
    expect(t.flash).toHaveBeenLastCalledWith("image saved");
    t.act("tmCopy");
    await tick();
    expect(h.copyImage).toHaveBeenCalled();
    expect(t.flash).toHaveBeenLastCalledWith("image copied");
    h.copyImage.mockRejectedValueOnce(new Error("denied"));
    (h.graph.tools as any[]).find((x) => x.icon === "copy").onClick();
    await tick();
    expect(t.flash).toHaveBeenLastCalledWith("cannot copy the image: denied", "err");
    make.mockRejectedValueOnce("no canvas");
    (h.graph.tools as any[]).find((x) => x.icon === "save").onClick();
    await tick();
    expect(t.flash).toHaveBeenLastCalledWith("cannot save the image: no canvas", "err");
    // The title notes what the picture leaves out.
    h.graph.onHideNs("data");
    t.act("tmFailing");
    await tick();
    t.act("tmImage");
    await tick();
    expect(make.mock.lastCall![1]).toContain("failing calls only · 1 namespace hidden");
    t.dispose();
  });

  it("names the picture of all namespaces and counts several hidden ones", async () => {
    h.getMap.mockResolvedValue({ ...MAP, asOf: undefined });
    store.set(trafficPrefsKey("ann", "default"), JSON.stringify({ hidden: ["data", "other"] }));
    const t = mount({ ns: ALL_NS });
    await tick();
    await toGraph(t);
    const make = vi.fn(async (..._a: string[]) => new Blob());
    h.graph.onImage(make);
    t.act("tmImage");
    await tick();
    expect(make.mock.calls[0]![0]).toBe("Traffic map: all (cluster default)");
    expect(make.mock.calls[0]![1]).toContain("2 namespaces hidden");
    expect(h.downloadBlob).toHaveBeenCalledWith(expect.stringContaining("-all-"), expect.anything());
    t.dispose();
  });

  it("refuses the graph when there is nothing to draw, and falls back when it grows too big", async () => {
    h.getMap.mockResolvedValue({ ...MAP, nodes: [], edges: [], quiet: [] });
    const t = mount();
    await tick();
    t.act("tmView");
    expect(t.flash).toHaveBeenLastCalledWith("no traffic graph to show", "info");
    expect(t.item("v").disabled).toBe(true);
    h.getMap.mockResolvedValue(MAP);
    t.act("tmRefresh");
    await tick();
    await toGraph(t);
    h.getMap.mockResolvedValue({ ...MAP, nodes: Array.from({ length: 151 }, (_, i) => wl("shop", `n${i}`)) });
    t.act("tmRefresh");
    await tick();
    expect(has(t.root, "table-frame")).toBe(true);
    expect(t.view().hidden).toContain("tmView");
    expect(t.item("v").title).toContain("Graph view is hidden above");
    t.dispose();
  });

  it("says the graph could not be loaded", async () => {
    h.graphBoom = true;
    const t = mount();
    await tick();
    await toGraph(t);
    expect(textOf(findAll(t.root, "banner")[0]!)).toContain("chunk lost");
    t.dispose();
  });
});

describe("traffic view: namespaces", () => {
  it("hides namespaces from the graph and shows them again", async () => {
    const t = mount({ ns: "shop" });
    await tick();
    await toGraph(t);
    const eye = () => (h.graph.tools as any[]).find((x) => x.icon === "eye");
    expect(eye().badge).toBe(0);
    h.graph.onHideNs("data");
    expect(t.flash).toHaveBeenLastCalledWith("data hidden; its button above the map shows it again");
    expect(h.graph.nodes.map((n: TrafficNode) => n.id)).not.toContain(db.id);
    expect(h.graph.edges).toHaveLength(2);
    expect(eye().title).toBe("Show or hide namespaces, 1 hidden (n)");
    expect(textOf(t.root)).not.toContain("sleepy");
    // The panel keeps every arrow of the map.
    h.graph.onPick(pay.id, true);
    expect(h.panel.edges).toHaveLength(3);
    button(t.root, "data +").props.onClick();
    expect(h.graph.nodes.map((n: TrafficNode) => n.id)).toContain(db.id);
    expect(h.focusGrid).toHaveBeenCalled();
    t.dispose();
  });

  it("opens the list with the workloads per namespace and stores what it hides", async () => {
    store.set(trafficPrefsKey("ann", "default"), JSON.stringify({ hidden: ["gone", "shop"] }));
    const t = mount();
    await tick();
    expect(t.item("n")).toMatchObject({ label: "namespaces: 1 hidden", active: true, hidden: false });
    t.item("n").onClick();
    await tick();
    expect(h.menu.rows).toEqual([
      { ns: "data", count: 2 },
      { ns: "gone", count: 0 },
    ]);
    expect(h.menu.hidden).toEqual(["gone"]);
    // The view takes no key while the list is open.
    t.act("tmNs");
    t.act("tmWindow");
    expect(h.getMap).toHaveBeenCalledTimes(1);
    h.menu.onChange(["data"]);
    // The namespace of the route keeps its own stored choice.
    expect(JSON.parse(store.get(trafficPrefsKey("ann", "default"))!).hidden).toEqual(["data", "shop"]);
    h.menu.onClose();
    expect(has(t.root, "ns-menu")).toBe(false);
    // The arrow into the hidden namespace is gone.
    expect(h.model.keys()).toHaveLength(2);
    t.dispose();
  });

  it("names eight hidden ones, offers the rest and all at once", async () => {
    const names = Array.from({ length: 10 }, (_, i) => `ns${i}`);
    store.set(trafficPrefsKey("ann", "default"), JSON.stringify({ hidden: names }));
    const t = mount();
    await tick();
    expect(byClass(t.root, "tm-quiet-chip").filter((b) => String(b.props["aria-label"]).startsWith("Show namespace"))).toHaveLength(8);
    button(t.root, "2 more…").props.onClick();
    await tick();
    expect(has(t.root, "ns-menu")).toBe(true);
    h.menu.onClose();
    button(t.root, "Show all").props.onClick();
    expect(byClass(t.root, "tm-hidden")).toHaveLength(0);
    t.dispose();
  });

  it("says why the table is empty: hidden namespaces or failures only", async () => {
    h.getMap.mockResolvedValue({ ...MAP, nodes: [web, db], edges: [edge(web, db)] });
    store.set(trafficPrefsKey("ann", "default"), JSON.stringify({ hidden: ["data"] }));
    const t = mount();
    await tick();
    expect(peek(() => h.table.empty)).toEqual({ text: "Nothing to show with the namespaces you hid.", hint: "Press n to show them." });
    store.clear();
    button(t.root, "data +").props.onClick();
    t.act("tmFailing");
    await tick();
    expect(peek(() => h.table.empty.hint)).toBe("Press e to show all edges.");
    t.act("tmFailing");
    expect(t.flash).toHaveBeenLastCalledWith("showing all edges");
    t.dispose();
  });

  it("keeps the choice of each account apart", async () => {
    store.set(trafficPrefsKey("bob", "default"), JSON.stringify({ hidden: ["data"] }));
    const t = mount();
    await tick();
    expect(h.model.keys()).toHaveLength(3);
    t.setUser("bob");
    expect(h.model.keys()).toHaveLength(2);
    t.dispose();
  });

  it("has no list without another namespace", async () => {
    h.getMap.mockResolvedValue({ ...MAP, nodes: [web, pay], edges: [edge(web, pay)], quiet: [] });
    const t = mount();
    await tick();
    t.act("tmNs");
    expect(t.flash).toHaveBeenLastCalledWith("no other namespace on this map", "info");
    expect(has(t.root, "ns-menu")).toBe(false);
    t.dispose();
  });
});

describe("traffic view: focus", () => {
  it("asks around one object, toggles hops and keeps namespaces whole", async () => {
    store.set(trafficPrefsKey("ann", "default"), JSON.stringify({ hidden: ["data"] }));
    const t = mount({ focus: true, name: "pay" });
    await tick();
    expect(h.getFocus).toHaveBeenLastCalledWith({ kind: "Deployment", namespace: "shop", name: "pay" }, 1, "15m", expect.objectContaining({ background: false }));
    expect(t.view().ctxs).not.toContain("nsKeys");
    expect(t.view().hidden).toContain("tmNs");
    expect(t.item("h").label).toBe("1 hop");
    expect(t.item("n").hidden).toBe(true);
    t.act("tmNs");
    t.act("nsFav", "0");
    expect(t.navigate).not.toHaveBeenCalled();
    t.item("h").onClick();
    await tick();
    expect(h.getFocus).toHaveBeenLastCalledWith(expect.anything(), 2, "15m", expect.anything());
    expect(t.item("h").label).toBe("2 hops");
    t.act("tmHops");
    await tick();
    expect(t.flash).toHaveBeenLastCalledWith("hops: 1");
    expect(h.table.scope).toBe("shop/pay");
    // Focus and describe from a row take the other end of the focused object.
    selectEdge(web, pay);
    t.act("describe");
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ name: "web" }), { child: true });
    selectEdge(pay, db);
    t.act("describe");
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ name: "pg" }), { child: true });
    await toGraph(t);
    expect(h.graph.scopeKey).toBe("focus:Deployment/shop/pay:1|ns|");
    expect((h.graph.tools as any[]).find((x) => x.icon === "eye").hidden).toBe(true);
    h.graph.onPick(pay.id, true);
    expect(peek(() => h.panel.partial)).toBeUndefined();
    expect(peek(() => h.panel.onFocus)).toBeUndefined();
    h.graph.onPick(web.id, true);
    expect(peek(() => h.panel.partial)).toContain("Only the arrows of this map are listed");
    t.dispose();
  });

  it("has no hops outside a focused map", async () => {
    const t = mount();
    await tick();
    t.act("tmHops");
    expect(t.flash).not.toHaveBeenCalled();
    t.dispose();
  });
});

describe("traffic view: table keys", () => {
  it("leaves list keys to the table and acts on the selected row", async () => {
    const t = mount();
    await tick();
    h.tableKeys.mockReturnValueOnce(true);
    t.act("tmWindow");
    expect(t.flash).not.toHaveBeenCalled();
    // Without a selected row these do nothing.
    t.act("select");
    t.act("tmFocus");
    t.act("describe");
    expect(t.view().selection!()).toBeUndefined();
    expect(has(t.root, "edge-modal")).toBe(false);
    h.table.onActivate();
    expect(has(t.root, "edge-modal")).toBe(false);

    selectEdge(web, pay);
    expect(t.view().selection!()).toEqual({ ns: "shop", name: "pay" });
    h.table.onActivate();
    expect(h.modal.edge).toEqual(EDGES[0]);
    h.modal.onFocus(web);
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ name: "web", view: "traffic" }), { child: true });

    expect(h.table.rowState(h.selected!.uid)).toBe("st-err");
    expect(h.table.cellClass("KIND", "request", h.selected!.uid)).toBe("tm-faint");
    const cell = h.table.cellView("TO", h.selected!.uid);
    expect(cell).toBeUndefined();
    expect(h.table.cellView("RPS", h.selected!.uid)).toBeUndefined();
    expect(h.table.cellView("TO", "nothing")).toBeUndefined();
    selectEdge(pay, db);
    const holder = createNode("cell");
    insert(holder, h.table.cellView("TO", h.selected!.uid));
    expect(textOf(holder)).toBe("data/pg");
    const from = createNode("cell");
    insert(from, h.table.cellView("FROM", h.selected!.uid));
    expect(textOf(from)).toBe("");
    t.dispose();
  });

  it("focuses the caller when the callee is outside, and says when neither is a workload", async () => {
    const other: TrafficNode = { id: "UntracedCaller", kind: "UntracedCaller", traced: false };
    h.getMap.mockResolvedValue({ ...MAP, nodes: [web, ext, other], edges: [edge(web, ext), edge(other, ext)] });
    const t = mount();
    await tick();
    selectEdge(web, ext);
    t.act("tmFocus");
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ name: "web" }), { child: true });
    selectEdge(other, ext);
    t.act("tmFocus");
    expect(t.flash).toHaveBeenLastCalledWith("no Kubernetes object on this row to focus", "warn");
    t.act("describe");
    expect(t.flash).toHaveBeenLastCalledWith("no Kubernetes object on this row to describe", "warn");
    expect(t.view().selection!()).toBeUndefined();
    t.dispose();
  });

  it("goes to a favourite namespace by its digit", async () => {
    const t = mount();
    await tick();
    t.act("nsFav", "0");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: ALL_NS, resource: "traffic" });
    t.act("nsFav", "2");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "data", resource: "traffic" });
    t.act("nsFav", "7");
    expect(t.flash).toHaveBeenLastCalledWith("no namespace on <7>", "warn");
    t.dispose();
  });

  it("cycles the window only when another is offered", async () => {
    h.getMap.mockResolvedValue({ ...MAP, windows: ["15m"] });
    const t = mount();
    await tick();
    t.act("tmWindow");
    expect(h.getMap).toHaveBeenCalledTimes(1);
    t.item("t").onClick();
    t.item("e").onClick();
    expect(t.item("e").label).toBe("failing: on");
    t.item("r").onClick();
    await tick();
    expect(h.getMap).toHaveBeenCalledTimes(2);
    h.table.onRetry();
    expect(h.getMap).toHaveBeenCalledTimes(3);
    t.dispose();
  });

  it("notes a cut result, server notes, and quiet workloads", async () => {
    h.getMap.mockResolvedValue({ ...MAP, truncated: true, notes: ["sampled"], focus: undefined });
    const t = mount();
    await tick();
    expect(textOf(t.root)).toContain("Result cut short");
    expect(textOf(t.root)).toContain("sampled");
    expect(textOf(t.root)).toContain("Quiet workloads (2 without an arrow in this window)");
    expect(textOf(t.root)).toContain("not traced");
    const details = findAll(t.root, "details")[0]!;
    expect(details.props.open).toBe(false);
    details.props.onToggle({ currentTarget: { open: true } });
    expect(details.props.open).toBe(true);
    button(t.root, "idle").props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ name: "idle", view: "traffic" }), { child: true });
    await toGraph(t);
    expect(textOf(t.root)).toContain("Result cut short");
    t.dispose();
  });
});

describe("traffic view: sparse answers", () => {
  const bare = { supported: true, window: "15m", windows: ["15m", "1h"] } as unknown as TrafficMap;

  it("treats missing lists as empty", async () => {
    store.set(trafficPrefsKey("ann", "default"), JSON.stringify({ hidden: ["data"] }));
    h.getMap.mockResolvedValue(bare);
    const t = mount();
    await tick();
    expect(textOf(t.root)).toContain("No traffic seen in the last 15m.");
    t.act("tmNs");
    expect(h.menu.rows).toEqual([{ ns: "data", count: 0 }]);
    h.menu.onClose();
    t.act("tmFailing");
    expect(h.model.keys()).toEqual([]);
    t.dispose();
  });

  it("has no rows for a map without lists and nothing hidden", async () => {
    h.getMap.mockResolvedValue(bare);
    const t = mount();
    await tick();
    expect(h.model.keys()).toEqual([]);
    expect(t.item("v").disabled).toBe(true);
    t.dispose();
  });

  it("draws the panel of a map that came without arrows", async () => {
    h.getMap.mockResolvedValue({ ...bare, nodes: [web] });
    const t = mount();
    await tick();
    await toGraph(t);
    h.graph.onSelectNode(web.id);
    expect(peek(() => h.graph.selectedNodeId)).toBe(web.id);
    expect(peek(() => h.graph.showNs)).toBe(false);
    expect(peek(() => h.graph.routeNs)).toBe("shop");
    h.graph.onPick(web.id, true);
    expect(peek(() => h.panel.edges)).toEqual([]);
    t.dispose();
  });

  it("shows a cut result without server notes, and a quiet workload without a namespace", async () => {
    h.getMap.mockResolvedValue({ ...MAP, truncated: true, quiet: [{ id: "Unresolved", kind: "Unresolved", traced: false }] });
    store.set(trafficPrefsKey("ann", "default"), JSON.stringify({ hidden: ["data"] }));
    const t = mount();
    await tick();
    expect(textOf(t.root)).toContain("Result cut short");
    expect(textOf(t.root)).toContain("Unresolved service");
    button(t.root, "Unresolved service").props.onClick();
    expect(t.flash).toHaveBeenLastCalledWith("Unresolved service is not a Kubernetes workload or Service", "warn");
    t.dispose();
  });

  it("keeps the focused object when only failures are shown, and its callers when nothing else is described", async () => {
    h.getFocus.mockResolvedValue({ ...MAP, focus: pay.id, edges: [edge(ext, pay), edge(pay, db)] });
    const t = mount({ focus: true, name: "pay" });
    await tick();
    selectEdge(ext, pay);
    t.act("describe");
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ name: "pay" }), { child: true });
    await toGraph(t);
    expect(peek(() => h.graph.focusId)).toBe(pay.id);
    t.act("tmFailing");
    await tick();
    expect(findAll(t.root, "frame")[0]!.props.title()).toMatchObject({ namespaced: false, count: "0" });
    expect(h.graph.nodes.map((n: TrafficNode) => n.id)).toEqual([pay.id]);
    t.dispose();
  });

  it("names a cluster-wide picture \"all\" and labels the table by its scope", async () => {
    const t = mount({ ns: "_" });
    await tick();
    expect(peek(() => h.table.label)).toBe("Traffic map in undefined");
    expect(peek(() => h.table.namespaced)).toBe(true);
    selectEdge(web, pay);
    t.act("select");
    expect(peek(() => h.modal.window)).toBe("15m");
    h.modal.onClose();
    await toGraph(t);
    h.graph.onImage(async () => new Blob());
    t.act("tmImage");
    await tick();
    expect(h.downloadBlob).toHaveBeenCalledWith(expect.stringMatching(/^k9w-traffic-default-all-/), expect.anything());
    t.dispose();
  });
});

describe("traffic view: loading and failures", () => {
  it("explains why there is no map and leads to the settings", async () => {
    h.getMap.mockResolvedValue({ supported: false, code: "no_source", window: "15m", windows: [], nodes: [], edges: [], quiet: [] });
    const t = mount();
    await tick();
    expect(textOf(t.root)).toContain("No metrics source is configured");
    expect(textOf(t.root)).toContain(TRAFFIC_DISCLAIMER);
    button(t.root, "Configure Metrics source →").props.onClick();
    expect(h.preset).toHaveBeenCalledWith({ clusterId: "default", tab: "metrics" });
    expect(t.navigate).toHaveBeenCalled();
    t.dispose();
  });

  it("offers a wider window, and a retry, where those help", async () => {
    h.getMap.mockResolvedValue({ ...MAP, edges: [] });
    const a = mount();
    await tick();
    button(a.root, "Try wider window (t)").props.onClick();
    await tick();
    expect(h.getMap).toHaveBeenLastCalledWith("shop", "1h", expect.anything());
    a.dispose();

    h.getMap.mockResolvedValue({ supported: false, code: "unreachable", window: "15m", windows: [], nodes: [], edges: [], quiet: [] });
    const b = mount();
    await tick();
    h.getMap.mockClear();
    button(b.root, "Retry (r)").props.onClick();
    expect(h.getMap).toHaveBeenCalledTimes(1);
    b.dispose();
  });

  it("shows a failed first read and reads again a minute later", async () => {
    h.getMap.mockRejectedValue(new ApiError(502, "x", "bad gateway"));
    const t = mount({ superAdmin: false });
    await tick();
    expect(textOf(t.root)).toContain("The API server is unreachable.");
    expect(button(t.root, "Retry (r)")).toBeDefined();
    h.getMap.mockResolvedValue(MAP);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(h.getMap).toHaveBeenLastCalledWith("shop", "15m", expect.objectContaining({ background: true }));
    expect(textOf(t.root)).not.toContain("unreachable");
    t.dispose();
  });

  it("keeps the last map as stale when a refresh fails, with its age", async () => {
    const t = mount();
    await tick();
    h.getMap.mockRejectedValueOnce(new ApiError(502, "x", "bad gateway"));
    await vi.advanceTimersByTimeAsync(60_000);
    expect(textOf(t.root)).toContain("Stale map");
    expect(h.table.extra).toContain("[stale");
    await vi.advanceTimersByTimeAsync(15_000);
    expect(textOf(t.root)).toContain("Stale map (1m old)");
    await toGraph(t);
    expect(findAll(t.root, "frame")[0]!.props.title().extra).toContain("[stale 1m]");
    button(t.root, "&lt;Retry&gt; (r)").props.onClick();
    await tick();
    expect(textOf(t.root)).not.toContain("Stale map");
    // An unreachable source keeps the last good map too, with its own words.
    h.getMap.mockResolvedValueOnce({ supported: false, code: "unreachable", message: "source down", window: "15m", windows: [], nodes: [], edges: [], quiet: [] });
    t.act("tmRefresh");
    await tick();
    expect(textOf(t.root)).toContain("source down");
    t.dispose();
  });

  it("ages a stale map without a server time from when it was read", async () => {
    h.getMap.mockResolvedValue({ ...MAP, asOf: undefined, stale: true });
    const t = mount();
    await tick();
    expect(textOf(t.root)).toContain("Stale map (<1m old)");
    expect(textOf(t.root)).toContain("metrics source did not answer the latest refresh.");
    t.dispose();
  });

  it("stops reading while the page is hidden and reads when it returns", async () => {
    const t = mount();
    await tick();
    h.hidden = true;
    h.vis!();
    await vi.advanceTimersByTimeAsync(120_000);
    expect(h.getMap).toHaveBeenCalledTimes(1);
    t.act("tmRefresh");
    await vi.advanceTimersByTimeAsync(120_000);
    expect(h.getMap).toHaveBeenCalledTimes(2);
    h.hidden = false;
    h.vis!();
    await tick();
    expect(h.getMap).toHaveBeenCalledTimes(3);
    t.dispose();
    expect(h.vis).toBeNull();
  });

  it("drops answers of a scope that was left", async () => {
    let ok!: (v: TrafficMap) => void;
    let fail!: (e: unknown) => void;
    h.getMap.mockReturnValueOnce(new Promise((r) => (ok = r))).mockReturnValueOnce(new Promise((_, r) => (fail = r)));
    const t = mount();
    await tick();
    t.setRoute({ ns: "data", resource: "traffic", name: undefined });
    t.setRoute({ ns: "_", resource: "traffic", name: undefined });
    await tick();
    ok({ ...MAP, edges: [] });
    fail(new ApiError(500, "x", "old"));
    await tick();
    expect(textOf(t.root)).not.toContain("old");
    expect(h.model.keys()).toHaveLength(3);
    h.getMap.mockRejectedValueOnce(new ApiError(0, "aborted", "cancelled"));
    t.act("tmRefresh");
    await tick();
    expect(textOf(t.root)).not.toContain("cancelled");
    t.dispose();
  });
});
