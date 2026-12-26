import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import { createComponent, createNode, findAll, insert, render, textOf } from "../test/renderer";
import { TRAFFIC_DISCLAIMER, type TrafficMap } from "../traffic";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import TrafficView from "./TrafficView";

const h = vi.hoisted(() => ({
  getMap: vi.fn(),
  getFocus: vi.fn(),
  getEdge: vi.fn(),
  tableKeys: vi.fn((..._a: unknown[]) => false),
  focusGrid: vi.fn(),
  selected: undefined as { uid: string } | undefined,
  model: null as any,
  frameProps: null as any,
  view: "table" as "table" | "graph",
}));

vi.mock("../traffic", async (orig) => ({
  ...(await orig<typeof import("../traffic")>()),
  getTrafficMap: (...a: unknown[]) => h.getMap(...a),
  getTrafficFocus: (...a: unknown[]) => h.getFocus(...a),
  getTrafficEdge: (...a: unknown[]) => h.getEdge(...a),
}));

vi.mock("../table/model", async (orig) => {
  const real = await orig<typeof import("../table/model")>();
  return {
    createTableModel: () => {
      h.model = Object.assign(real.createTableModel(), { selectedRow: () => h.selected });
      return h.model;
    },
  };
});

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    const el = createNode("table-frame");
    insert(el, () => props.bar);
    insert(el, () => props.foot);
    return el;
  },
}));

vi.mock("./TrafficObjectPane", () => ({ TrafficObjectPane: () => createNode("object-pane") }));
vi.mock("./TrafficGraph", () => ({ default: () => createNode("graph") }));
vi.mock("../trafficPrefs", async (orig) => {
  const real = await orig<typeof import("../trafficPrefs")>();
  return { ...real, loadTrafficPrefs: () => ({ ...real.parseTrafficPrefs(null), view: h.view }) };
});

vi.mock("./TrafficEdgeModal", () => ({
  TrafficEdgeModal: (props: any) => {
    const el = createNode("edge-modal");
    el.props = props;
    return el;
  },
}));

const SAMPLE_MAP: TrafficMap = {
  supported: true,
  source: "otel+obi",
  window: "15m",
  windows: ["15m", "1h", "24h", "7d"],
  asOf: "2026-12-22T12:00:00Z",
  nodes: [
    { id: "Deployment/shop/web", kind: "Deployment", namespace: "shop", name: "web", traced: true },
    { id: "Deployment/shop/pay", kind: "Deployment", namespace: "shop", name: "pay", traced: true },
    { id: "External", kind: "External", name: "MariaDB", traced: false },
  ],
  edges: [
    { from: "Deployment/shop/web", to: "Deployment/shop/pay", kind: "request", rps: 12.0, failedRatio: 0.08, source: "otel", directed: true },
    { from: "Deployment/shop/pay", to: "External", kind: "database", rps: 20.0, failedRatio: 0, source: "otel", directed: true },
  ],
  quiet: [{ id: "Deployment/shop/worker", kind: "Deployment", namespace: "shop", name: "worker", traced: false }],
};

function mountView(ns = "shop") {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const navigate = vi.fn();
  const back = vi.fn();
  const env = {
    reg: { byGroupResource: (_g: string, r: string) => ({ urlName: r }) },
    router: { navigate, back, route: () => ({ ns, resource: "traffic" }) },
    me: {
      username: "admin",
      groups: ["k9w:super-admin"],
      mode: "local",
      superAdmin: true,
      features: { readOnly: false, exec: false, secretReveal: false, portForward: false, trafficmap: true },
      csrfToken: "",
    },
    currentNs: () => ns,
    flash,
    back,
    setView: (v: ViewHandle | null) => (view = v),
    setFullScreen: vi.fn(),
    rememberCursor: vi.fn(),
    recallCursor: () => undefined,
    usageHistory: () => [],
    missingNs: () => undefined,
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(TrafficView as any, { route: { ns, resource: "traffic" } });
        },
      }) as any,
    root,
  );
  return { env, root, dispose, getView: () => view, flash, navigate, back };
}

const flush = () => new Promise((r) => setTimeout(r, 20));

describe("TrafficView", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.selected = undefined;
    h.frameProps = null;
    h.getMap.mockResolvedValue(SAMPLE_MAP);
  });

  afterEach(() => {
    vi.clearAllTimers();
  });

  it("starts on the graph", async () => {
    h.view = "graph";
    const { root, dispose, getView } = mountView();
    await flush();
    h.view = "table";
    expect(findAll(root, "graph")).toHaveLength(1);
    expect(getView()?.labels?.tmView).toBe("Table");
    dispose();
  });

  it("loads the table when it was chosen, displays permanent disclaimer, and opens edge detail on Enter", async () => {
    const { root, dispose, getView } = mountView();
    await flush();

    expect(h.getMap).toHaveBeenCalledWith("shop", "15m", expect.any(Object));
    expect(textOf(root)).toContain(TRAFFIC_DISCLAIMER);
    expect(textOf(root)).toContain("worker");
    expect(textOf(root)).toContain("not traced");

    // Select first edge and press Enter -> opens edge detail modal
    h.selected = { uid: h.model.keys()[0] };
    getView()?.act?.({ action: "select" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(findAll(root, "edge-modal")).toHaveLength(1);
    dispose();
  });

  it("cycles window with t, toggles failing edges with e, and describes only Kubernetes objects", async () => {
    const { dispose, getView, flash, navigate } = mountView();
    await flush();

    // e toggles failing only (filters 2 edges down to 1)
    getView()?.act?.({ action: "tmFailing" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.model.keys()).toHaveLength(1);

    // t cycles window 15m -> 1h
    getView()?.act?.({ action: "tmWindow" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.getMap).toHaveBeenLastCalledWith("shop", "1h", expect.any(Object));

    // d on edge to Kubernetes object describes pay
    h.selected = { uid: h.model.keys()[0] };
    getView()?.act?.({ action: "describe" } as Binding, {} as KeyboardEvent);
    expect(navigate).toHaveBeenCalledWith(
      expect.objectContaining({ ns: "shop", name: "pay", view: "describe" }),
      { child: true },
    );
    expect(flash).toHaveBeenCalled();
    dispose();
  });

  it("shows empty state with next step for no_series and marks stale maps with age", async () => {
    h.getMap.mockResolvedValueOnce({
      supported: false,
      code: "no_series",
      window: "15m",
      windows: ["15m", "1h", "24h", "7d"],
      nodes: [],
      edges: [],
      quiet: [],
    });
    const m1 = mountView();
    await flush();
    expect(textOf(m1.root)).toContain("service_graph");
    expect(textOf(m1.root)).toContain(TRAFFIC_DISCLAIMER);
    m1.dispose();

    h.getMap.mockResolvedValueOnce({ ...SAMPLE_MAP, stale: true, asOf: new Date(Date.now() - 5 * 60_000).toISOString() });
    const m2 = mountView();
    await flush();
    expect(textOf(m2.root)).toContain("Stale map");
    expect(textOf(m2.root)).toContain("5m old");
    m2.dispose();
  });

  it("blocks graph mode above 150 nodes or 400 edges with a hint", async () => {
    const manyNodes = Array.from({ length: 151 }, (_, i) => ({
      id: `Deployment/shop/svc-${i}`,
      kind: "Deployment" as const,
      namespace: "shop",
      name: `svc-${i}`,
      traced: true,
    }));
    h.getMap.mockResolvedValueOnce({ ...SAMPLE_MAP, nodes: manyNodes });
    const { root, dispose, getView, flash } = mountView();
    await flush();

    expect(textOf(root)).toContain("above 150 nodes or 400 edges");
    getView()?.act?.({ action: "tmView" } as Binding, {} as KeyboardEvent);
    expect(flash).toHaveBeenCalledWith(expect.stringContaining("above 150 nodes or 400 edges"), "warn");
    dispose();
  });
});

describe("TrafficView: first load failure, a fresh stale map, no edges", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.selected = undefined;
    h.frameProps = null;
  });

  it("says the map cannot be read and leaves an empty table", async () => {
    h.getMap.mockRejectedValue(new Error("boom"));
    const m = mountView();
    await flush();
    expect(JSON.stringify(h.frameProps.problem ?? h.frameProps.error ?? "") + textOf(m.root)).toContain("cannot read traffic map");
    expect(h.model.loading()).toBe(false);
    m.dispose();
  });

  it("titles a fresh map with no source by its window, and words an empty one", async () => {
    h.getMap.mockResolvedValue({ ...SAMPLE_MAP, stale: false, source: undefined, edges: [] });
    const m = mountView();
    await flush();
    expect(h.frameProps.extra).toBe("15m");
    m.getView()?.act?.({ action: "tmView" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(textOf(m.root)).not.toContain("[stale");
    expect(h.frameProps.empty).toEqual({ text: "No traffic edges to show.", hint: TRAFFIC_DISCLAIMER });
    m.dispose();
  });
});

describe("TrafficView: a refresh that fails", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.selected = undefined;
    h.frameProps = null;
  });

  it("keeps the rows of the last answer", async () => {
    h.getMap.mockResolvedValueOnce(SAMPLE_MAP).mockRejectedValue(new Error("boom"));
    const m = mountView();
    await flush();
    const rows = h.model.keys().length;
    expect(rows).toBeGreaterThan(0);
    m.getView()?.act?.({ action: "tmRefresh" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.getMap).toHaveBeenCalledTimes(2);
    expect(h.model.keys()).toHaveLength(rows);
    m.dispose();
  });
});
