import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { adminRoute } from "../admin";
import { takeClusterEditPreset } from "../clusters";
import { ApiError, type Features } from "../api";
import { completions, parseCommand } from "../command";
import { bindingFor, bindingsFor, type Binding } from "../keys";
import { hintsFrom } from "../components/Header";
import { Registry } from "../resources";
import { applyBody, applyRightSize, changesOf, flaggedOf, nextPeriod, periodText, SIZING_COLS, sizingRows, statusText, totalSaving, type SizingRow } from "../rightsizing";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { rowState, stateCols } from "../table/status";
import { sortValue } from "../table/sort";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import RightSizingView from "./RightSizingView";

const h = vi.hoisted(() => ({
  request: vi.fn(),
  objectAction: vi.fn(),
  tableKeys: vi.fn(),
  focusGrid: vi.fn(),
  download: vi.fn(),
  selected: undefined as { uid: string } | undefined,
  model: null as any,
  frameProps: null as any,
  confirmProps: null as any,
  pickerProps: null as any,
  optionsProps: null as any,
  projProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  request: (...args: unknown[]) => h.request(...args),
  objectAction: (...args: unknown[]) => h.objectAction(...args),
}));

vi.mock("../auth/stepup", () => ({ withStepUp: (f: () => unknown) => f() }));

vi.mock("../sizing", async (orig) => ({ ...(await orig<typeof import("../sizing")>()), downloadBytes: (...a: unknown[]) => h.download(...a) }));

vi.mock("../table/model", async (orig) => {
  const real = await orig<typeof import("../table/model")>();
  return {
    createTableModel: () => {
      h.model = Object.assign(real.createTableModel(), { selectedRow: () => h.selected });
      return h.model;
    },
  };
});

vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (props: any) => {
    h.confirmProps = props;
    return createNode("confirm");
  },
}));

vi.mock("../components/Picker", () => ({
  Picker: (props: any) => {
    h.pickerProps = props;
    return createNode("picker");
  },
}));

vi.mock("./SizingParts", async (orig) => ({
  ...(await orig<typeof import("./SizingParts")>()),
  OptionsDialog: (props: any) => {
    h.optionsProps = props;
    return createNode("options");
  },
  ProjectionPage: (props: any) => {
    h.projProps = props;
    return createNode("projection");
  },
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    return createNode("table-frame");
  },
}));

const MI = 1 << 20;
const GI = 2 ** 30;
const app: SizingRow = {
  namespace: "shop",
  kind: "Deployment",
  name: "web",
  container: "app",
  replicas: 3,
  current: { cpuRequest: 500, cpuLimit: -1, memRequest: 512 * MI, memLimit: 1024 * MI },
  usage: { cpuP95: 100, memP95: 100 * MI, memMax: 120 * MI, hours: 168 },
  status: "over",
  suggested: { cpuRequest: 115, cpuLimit: -1, memRequest: 126 * MI, memLimit: 1024 * MI },
  cpuSave: 385,
  memSave: 386 * MI,
};
const side: SizingRow = { ...app, container: "proxy", init: true, status: "under", oomRisk: true, throttle: true, cpuSave: 0, memSave: 0, current: { cpuRequest: -1, cpuLimit: 50, memRequest: -1, memLimit: -1 }, suggested: { cpuRequest: 115, cpuLimit: 115, memRequest: 126 * MI, memLimit: -1 } };
const young: SizingRow = { ...app, name: "new", status: "collecting", usage: { cpuP95: 0, memP95: 0, memMax: 0, hours: 5.5 }, cpuSave: 0, memSave: 0, suggested: { cpuRequest: -1, cpuLimit: -1, memRequest: -1, memLimit: -1 } };

describe("right-sizing data", () => {
  it("renders the rows, the status and the saving of all replicas", () => {
    const [a, b, c] = sizingRows([app, side, young], 24);
    const col = (row: typeof a, name: string) => row!.cells[SIZING_COLS.findIndex((x) => x.name === name)];
    expect(a!.uid).toBe("shop/Deployment/web/app");
    expect([col(a, "CPU/R"), col(a, "CPU/L"), col(a, "CPU/S"), col(a, "MEM/S"), col(a, "CPU/W"), col(a, "MEM/W")]).toEqual(["500m", "-", "115m", "126Mi", "1155m", "1158Mi"]);
    expect(col(b, "STATUS")).toBe("under (OOM risk, throttling)");
    expect(col(c, "STATUS")).toBe("collecting data (5h of 24h)");
    expect([col(c, "CPU/S"), col(c, "MEM/S")]).toEqual(["-", "-"]);
    expect(statusText(app, 24)).toBe("over");
    expect(totalSaving([app, side])).toEqual({ cpu: 1155, mem: 1158 * MI });
    const sc = stateCols(SIZING_COLS);
    expect([a, b, c].map((r) => rowState(sc, r!.cells))).toEqual(["st-warn", "st-err", "st-done"]);
  });

  it("changes only what differs, and nothing without a verdict", () => {
    expect(changesOf(app)).toEqual([
      { field: "requests.cpu", from: "500m", to: "115m" },
      { field: "requests.memory", from: "512Mi", to: "126Mi" },
    ]);
    expect(changesOf(young)).toEqual([]);
    expect(changesOf({ ...app, status: "ok" })).toEqual([]);
    expect(flaggedOf([app, side, young], app).map((r) => r.container)).toEqual(["app", "proxy"]);
    expect(applyBody([side, young])).toEqual([{ name: "proxy", init: true, requests: { cpu: "115m", memory: "126Mi" }, limits: { cpu: "115m" } }]);
  });

  it("applies through the API", async () => {
    await applyRightSize(app, []);
    expect(h.objectAction).toHaveBeenLastCalledWith("rightsize", "apps/v1/deployments/shop/web", { containers: [] });
  });

  it("has a command only when the server has it on", () => {
    const reg = new Registry([]);
    const on = { rightSizing: true };
    for (const w of ["rightsizing", "rsz"]) expect(parseCommand(w, reg, on)).toEqual({ kind: "rightsizing" });
    expect(parseCommand("rightsizing shop", reg, on)).toEqual({ kind: "rightsizing", ns: "shop" });
    expect(parseCommand("rightsizing all", reg, on)).toEqual({ kind: "rightsizing", ns: "" });
    expect(parseCommand("rightsizing a b", reg, on)?.kind).toBe("error");
    expect(parseCommand("rightsizing", reg)?.kind).toBe("error");
    expect(completions("right", reg, [], on)).toContain("rightsizing");
    expect(completions("rightsizing s", reg, ["shop"], on)).toContain("rightsizing shop");
    expect(bindingFor({ key: "u" } as KeyboardEvent, ["global", "nav", "table", "nsKeys", "rightsizing"])?.action).toBe("rightsize");
    for (const [key, action] of [["]", "rsTab"], ["[", "rsTab"], ["0", "nsFav"], ["1", "nsFav"], ["v", "rsGroup"], ["o", "rsOptions"], ["x", "rsExport"]])
      expect(bindingFor({ key } as KeyboardEvent, ["global", "nav", "table", "nsKeys", "rightsizing"])?.action).toBe(action);
  });
});

const features = { readOnly: false, rightsizing: true } as Features;

function setup(me: { features?: Features; access?: unknown; mode?: string; groups?: string[] } = {}, ns = "shop") {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const navigate = vi.fn();
  const env = {
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back: vi.fn(),
    me: { features, ...me },
    reg: { byGroupResource: (_g: string, r: string) => ({ urlName: r }) },
    router: { navigate },
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(RightSizingView as any, { route: { ns, resource: "rightsizing" } });
        },
      }) as any,
    root,
  );
  const act = (action: string, key = "") => view!.act({ action } as Binding, { key } as KeyboardEvent);
  return { env, flash, navigate, view: () => view!, act, dispose };
}

const params = { headroomPercent: 20, horizonDays: 90, pvcStepGiB: 5, pvcStepLargeGiB: 10, pvcStepAboveGiB: 50, targetUtilisationPercent: 70 };
const total = { namespace: "", containers: 3, collecting: 1, cpuRequest: 3000, cpuLimit: 0, cpuP95: 300, cpuSuggested: 1000, memRequest: 3 * GI, memLimit: 0, memP95: GI, memSuggested: 2 * GI };
const workloads = { available: true, minHours: 24, coveredHours: 168, rows: [app, side, young], byNamespace: [{ ...total, namespace: "shop" }], total };
const pvc = {
  namespace: "shop",
  name: "data-db-0",
  storageClass: "fast",
  phase: "Bound",
  specBytes: 100 * GI,
  statusBytes: 100 * GI,
  capacityBytes: 100 * GI,
  usage: { usedNow: 20 * GI, p95: 19 * GI, max: 20 * GI, atStart: 15 * GI, hasStart: true },
  status: "over" as const,
  growthPerDay: GI / 6,
  growthSource: "period" as const,
  suggestedBytes: 60 * GI,
};
const ptotal = { key: "shop", count: 1, noData: 0, beforeBytes: 100 * GI, afterBytes: 60 * GI, usedBytes: 20 * GI };
const pvcs = { available: true, horizonDays: 90, rows: [pvc], byNamespace: [ptotal], byStorageClass: [{ ...ptotal, key: "fast" }], total: { ...ptotal, key: "" } };
const nodes = {
  available: true,
  usageAvailable: true,
  podsKnown: true,
  rows: [
    {
      name: "worker-1",
      roles: ["worker"],
      zone: "a",
      instanceType: "m5.xlarge",
      ready: true,
      capacity: { cpuMilli: 4000, memBytes: 16 * GI, diskBytes: 0 },
      allocatable: { cpuMilli: 3900, memBytes: 15 * GI, diskBytes: 0 },
      pods: 23,
      requests: { cpuMilli: 2000, memBytes: 6 * GI },
      limits: { cpuMilli: 4000, memBytes: 8 * GI },
      usage: { source: "node-exporter", cpuP95: 1200, cpuMax: 2500, memP95: 8 * GI, memMax: 9 * GI },
    },
  ],
  total: { count: 1, workers: 1, capacity: { cpuMilli: 4000, memBytes: 16 * GI }, allocatable: { cpuMilli: 3900, memBytes: 15 * GI }, requests: { cpuMilli: 2000, memBytes: 6 * GI }, limits: { cpuMilli: 4000, memBytes: 8 * GI }, usageP95: { cpuMilli: 0, memBytes: 0 }, usageMaxSum: { cpuMilli: 0, memBytes: 0 } },
};
const need = (n: number) => ({ byCpu: n, byMem: n, nodes: n, limit: "cpu" });
const workers = { vm: { vcpu: 8, ramGiB: 32 }, utilisation: 0.7, byCurrentRequests: need(2), bySuggestedRequests: need(1), byP95: need(1) };

/** The report as the API answers for the sections in the URL. */
function reportFor(path: string) {
  const q = new URL(path, "http://x").searchParams;
  const secs = (q.get("sections") ?? "").split(",");
  return {
    cluster: "default",
    period: q.get("period"),
    periods: ["1d", "7d", "30d", "90d", "180d"],
    source: "prometheus",
    params,
    generatedAt: "2026-12-08T10:00:00Z",
    sections: secs,
    ...(secs.includes("workloads") ? { workloads } : {}),
    ...(secs.includes("pvcs") ? { pvcs } : {}),
    ...(secs.includes("nodes") ? { nodes } : {}),
    ...(q.get("vcpu") ? { workers } : {}),
  };
}

const colNames = () => h.model.cols().map((c: { name: string }) => c.name);
function renderBar() {
  const box = createNode("bar");
  const dispose = render(() => h.frameProps.bar, box);
  const metaEl = findAll(box, "div").find((n) => n.props.class === "rs-meta");
  const descEl = findAll(box, "p").find((n) => n.props.class === "rs-desc");
  const out = { all: textOf(box), meta: metaEl ? textOf(metaEl) : "", desc: descEl ? textOf(descEl) : "" };
  dispose();
  return out;
}

describe("RightSizingView", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    h.request.mockReset().mockImplementation((path: string) => Promise.resolve(reportFor(path)));
    h.objectAction.mockReset().mockResolvedValue({ containers: 2 });
    h.download.mockReset();
    h.focusGrid.mockReset();
    h.tableKeys.mockReset().mockReturnValue(false);
    h.selected = { uid: "shop/Deployment/web/app" };
    h.confirmProps = h.pickerProps = h.optionsProps = h.projProps = null;
  });
  afterEach(() => vi.useRealTimers());

  it("titles an all-namespaces report by what a row stands for", async () => {
    const t = setup({}, "_all");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.titleScope).toBe("workload");
    t.dispose();
  });

  it("reads no list after an apply that ends while the projection is open", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    let done!: (v: unknown) => void;
    h.objectAction.mockReturnValueOnce(new Promise((r) => (done = r)));
    t.act("rightsize");
    h.confirmProps.onConfirm();
    t.act("rsTab", "[");
    const reads = h.request.mock.calls.length;
    done({ containers: 2 });
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("applied the suggested resources to Deployment shop/web", "ok");
    expect(h.request.mock.calls.length).toBe(reads);
    t.dispose();
  });

  it("shows the saving, confirms the change of every flagged container and applies it", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request.mock.calls[0]![0]).toBe("/api/rightsizing/report?namespace=shop&period=7d&sections=workloads");
    expect(h.frameProps.extra).toBeUndefined();
    // The title names the namespace (when one) and what a row stands for, instead of "all"
    expect(h.frameProps.titleScope).toBe("shop · workload");
    expect(renderBar().meta).toBe("period 7d · headroom 20% · source prometheus · saving 1155m CPU, 1158Mi");
    expect(h.frameProps.error).toBeNull();
    expect(t.view().ctxs).toContain("rightsizing");
    expect(h.model.total()).toBe(3);

    t.act("describe");
    expect(t.navigate).toHaveBeenCalledWith({ ns: "shop", resource: "deployments", name: "web", view: "describe" }, { child: true });

    t.act("rightsize");
    expect(h.objectAction).not.toHaveBeenCalled();
    const box = createNode("box");
    render(() => h.confirmProps.message, box);
    const message = textOf(box);
    expect(message).toContain("requests.cpu: 500m -> 115m");
    expect(message).toContain("limits.cpu: 50m -> 115m");
    expect(message).toContain("restarts the pods of this workload (rolling update) and may change their QoS class");
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.objectAction.mock.calls[0]![2].containers.map((c: { name: string }) => c.name)).toEqual(["app", "proxy"]);
    expect(t.flash).toHaveBeenCalledWith("applied the suggested resources to Deployment shop/web", "ok");

    h.objectAction.mockRejectedValueOnce(new ApiError(403, "forbidden", "no"));
    t.act("select");
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("refused by Kubernetes"), "err");

    h.selected = { uid: "shop/Deployment/new/app" };
    h.confirmProps = null;
    t.act("rightsize");
    expect(h.confirmProps).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("new: still collecting data", "warn");

    h.request.mockRejectedValueOnce(new Error("offline"));
    t.act("rsRefresh");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("offline");
    t.dispose();
  });

  it("switches tabs with ] / [, switches namespaces with 0-9, asks only for the section of the tab and lists it", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.view().ctxs).toContain("nsKeys");
    expect(t.view().numHints).toBeUndefined();

    t.act("nsFav", "0");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_all", resource: "rightsizing" });
    t.act("nsFav", "1");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "rightsizing" });
    t.act("nsFav", "9");
    expect(t.flash).toHaveBeenLastCalledWith("no namespace on <9>", "warn");

    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing/report?namespace=shop&period=7d&sections=pvcs", { background: false, signal: expect.any(AbortSignal) });
    expect(colNames()).toEqual(["NAME", "STORAGECLASS", "PHASE", "SIZE", "USED", "P95", "MAX", "GROWTH/D", "AFTER", "DIFF", "VERDICT"]);
    expect(h.model.keys()).toHaveLength(1);
    expect(h.frameProps.extra).toBeUndefined();
    expect(renderBar().meta).toBe("period 7d · headroom 20% · horizon 90d · source prometheus");
    expect(h.frameProps.foot).toBeTruthy();
    // The verdict and the figures of the owner's sheet, in GiB with one decimal.
    const row = h.model.selectedRow?.();
    expect(row).toBeDefined();
    expect(t.view().hidden).toEqual(expect.arrayContaining(["rightsize", "describe"]));
    expect(t.view().labels).toBeUndefined();

    t.act("rsGroup");
    expect(colNames()).toEqual(["NAME", "COUNT", "NODATA", "SIZE", "USED", "AFTER", "DIFF"]);
    expect(renderBar().meta).toBe("period 7d · headroom 20% · group by namespace · horizon 90d · source prometheus");
    expect(t.flash).toHaveBeenLastCalledWith("grouped by namespace");
    t.act("rsGroup");
    expect(h.model.keys()).toEqual(["fast"]);
    expect(renderBar().meta).toBe("period 7d · headroom 20% · group by StorageClass · horizon 90d · source prometheus");
    expect(t.flash).toHaveBeenLastCalledWith("grouped by StorageClass");
    t.act("rsGroup");
    expect(colNames()[1]).toBe("STORAGECLASS");

    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(colNames()).toContain("CPU/X");
    expect(h.model.keys()).toEqual(["worker-1"]);
    expect(h.frameProps.namespaced).toBe(false);
    t.act("rsGroup");
    expect(t.flash).toHaveBeenLastCalledWith("nothing to group here", "info");
    // Without a machine size the line says how to get one.
    expect(h.frameProps.foot).toBeTruthy();

    t.act("rsTab", "]");
    expect(h.projProps).toMatchObject({ ns: "shop", period: "7d" });
    expect(t.view().filter).toBeUndefined();
    const before = h.request.mock.calls.length;
    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request.mock.calls.length).toBe(before + 1);
    expect(colNames()[0]).toBe("NAME");
    expect(colNames()).toContain("CPU/S");
    expect(t.view().labels).toEqual({ select: "Review" });
    // [ from Workloads wraps back to Projection.
    t.act("rsTab", "[");
    expect(t.view().labels).toEqual({ select: "Edit" });
    t.dispose();
  });

  it("groups workloads by namespace with the totals of the report", async () => {
    const t = setup({}, "");
    await vi.advanceTimersByTimeAsync(10);
    // All namespaces: the model adds the NAMESPACE column of the other lists.
    expect(h.frameProps.scope).toBeDefined();
    t.act("rsGroup");
    expect(colNames()).toEqual(["NAME", "CONTAINERS", "COLLECTING", "CPU/R", "CPU/L", "CPU/P", "CPU/S", "MEM/R", "MEM/L", "MEM/P", "MEM/S"]);
    expect(h.model.keys()).toEqual(["shop"]);
    t.dispose();
  });

  it("says why a section is not available and keeps a volume list that has rows", async () => {
    h.request.mockImplementation((path: string) => {
      const r = reportFor(path) as any;
      if (path.includes("sections=nodes")) r.nodes = { available: false, message: "needs Prometheus: node metrics", usageAvailable: false, podsKnown: false, rows: [], total: nodes.total };
      if (path.includes("sections=pvcs")) r.pvcs = { ...pvcs, available: false, message: "needs Prometheus: kubelet_volume_stats_used_bytes", rows: [{ ...pvc, usage: undefined, status: "no-data" }] };
      return Promise.resolve(r);
    });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsTab", "]");
    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBe("needs Prometheus: node metrics");
    t.act("rsTab", "[");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBeNull();
    expect(h.frameProps.notice).toContain("needs Prometheus: kubelet_volume_stats_used_bytes");
    expect(h.model.keys()).toHaveLength(1);
    t.dispose();
  });

  it("sets the options, remembers them, and asks the server for them", async () => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsOptions");
    expect(h.optionsProps.params).toEqual(params);
    h.optionsProps.onApply({ headroom: "30", horizon: "180", vcpu: "8", ramGiB: "32", target: "75" });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing/report?namespace=shop&period=7d&sections=workloads&headroom=30&horizon=180&target=75&vcpu=8&ramGiB=32", { background: false, signal: expect.any(AbortSignal) });
    expect(JSON.parse(store.get("k9w.sizing.opts")!)).toEqual({ headroom: "30", horizon: "180", vcpu: "8", ramGiB: "32", target: "75" });
    t.dispose();
    // A new view starts from what was remembered.
    const again = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request.mock.calls.at(-1)![0]).toContain("headroom=30");
    again.dispose();
    vi.unstubAllGlobals();
  });

  it("exports: reads the sections it lacks, then builds and downloads the file", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsExport");
    expect(h.pickerProps.items.map((i: { value: string }) => i.value)).toEqual(["xlsx", "csv-tab", "csv-all"]);
    h.pickerProps.onPick("xlsx");
    await vi.advanceTimersByTimeAsync(50);
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing/report?namespace=shop&period=7d&sections=pvcs%2Cnodes", {});
    // The export code is imported on first use, which is slow on a busy machine.
    await vi.waitFor(() => expect(h.download).toHaveBeenCalledTimes(1), { timeout: 10_000 });
    const [name, mime, bytes] = h.download.mock.calls[0]!;
    expect(name).toMatch(/^k9w-sizing-default-7d-\d{8}\.xlsx$/);
    expect(mime).toContain("spreadsheetml");
    expect(bytes[0]).toBe(0x50); // a zip: "PK"
    expect(bytes[1]).toBe(0x4b);

    h.download.mockReset();
    h.focusGrid.mockClear();
    t.act("rsExport");
    h.pickerProps.onPick("csv-tab");
    expect(h.focusGrid).toHaveBeenCalledTimes(1);
    await vi.waitFor(() => expect(h.download).toHaveBeenCalled());
    expect(h.download.mock.calls[0]![0]).toMatch(/\.csv$/);
    expect(new TextDecoder().decode(h.download.mock.calls[0]![2])).toContain("NAMESPACE,KIND,NAME,CONTAINER");

    h.download.mockReset();
    t.act("rsExport");
    h.pickerProps.onPick("csv-all");
    await vi.waitFor(() => expect(h.download).toHaveBeenCalled());
    expect(h.download.mock.calls[0]![0]).toMatch(/\.zip$/);

    // Clicking the toolbar "export (x)" button opens the same picker and returns focus on pick.
    h.download.mockReset();
    h.focusGrid.mockClear();
    h.pickerProps = null;
    const barBox = createNode("bar");
    const stopBar = render(() => h.frameProps.bar, barBox);
    const expBtn = findAll(barBox, "button").find((b) => textOf(b) === "export (x)")!;
    expect(expBtn.props.tabindex).toBe("-1");
    expBtn.props.onClick({ stopPropagation: vi.fn() });
    expect(h.pickerProps?.items.map((i: { value: string }) => i.value)).toEqual(["xlsx", "csv-tab", "csv-all"]);
    h.pickerProps.onPick("csv-tab");
    expect(h.focusGrid).toHaveBeenCalledTimes(1);
    await vi.waitFor(() => expect(h.download).toHaveBeenCalled());
    expect(h.download.mock.calls[0]![0]).toMatch(/\.csv$/);
    stopBar();

    // Nothing to export from the projection until it has numbers; its toolbar button opens the same picker.
    t.act("rsTab", "[");
    h.download.mockReset();
    h.pickerProps = null;
    h.projProps.onExport();
    expect(h.pickerProps?.items.map((i: { value: string }) => i.value)).toEqual(["xlsx", "csv-tab", "csv-all"]);
    h.pickerProps.onPick("csv-tab");
    await vi.advanceTimersByTimeAsync(50);
    expect(h.download).not.toHaveBeenCalled();
    expect(t.flash).toHaveBeenLastCalledWith("the projection has no numbers yet: type the users first", "warn");
    t.dispose();
  });

  it("cycles the period, asks the server for it and says why a period is skipped", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsPeriod");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing/report?namespace=shop&period=30d&sections=workloads", { background: false, signal: expect.any(AbortSignal) });
    // Own samples answer 1d, 7d and 30d only: 90d and 180d are skipped, with the reason.
    h.request.mockImplementation((path: string) => Promise.resolve({ ...reportFor(path), source: "metrics-server", periods: ["1d", "7d", "30d"], workloads: { ...workloads, coveredHours: 72 } }));
    t.act("rsRefresh");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.extra).toBeUndefined();
    expect(renderBar().meta).toContain("period 3d of 30d");
    expect(renderBar().meta).toContain("source metrics-server");
    t.act("rsPeriod");
    expect(t.flash).toHaveBeenLastCalledWith("90d and 180d need a Prometheus", "info");
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing/report?namespace=shop&period=1d&sections=workloads", { background: false, signal: expect.any(AbortSignal) });
    // Skipping a single period uses singular "needs".
    h.request.mockImplementation((path: string) => Promise.resolve({ ...reportFor(path), source: "metrics-server", periods: ["1d", "7d", "30d", "180d"] }));
    t.act("rsPeriod"); // 1d -> 7d
    t.act("rsPeriod"); // 7d -> 30d
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsPeriod"); // 30d -> 180d, skipping only 90d
    expect(t.flash).toHaveBeenLastCalledWith("90d needs a Prometheus", "info");
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing/report?namespace=shop&period=180d&sections=workloads", { background: false, signal: expect.any(AbortSignal) });
    t.dispose();
  });

  it("picks the next period among those the source offers", () => {
    expect(nextPeriod("7d", undefined)).toEqual({ period: "30d", skipped: [] });
    expect(nextPeriod("30d", ["1d", "7d", "30d"])).toEqual({ period: "1d", skipped: ["90d", "180d"] });
    expect(nextPeriod("30d", ["1d", "7d", "30d", "90d", "180d"])).toEqual({ period: "90d", skipped: [] });
    expect(nextPeriod("180d", ["1d", "7d", "30d", "90d", "180d"])).toEqual({ period: "1d", skipped: [] });
    expect(periodText({ period: "30d", coveredHours: 720 })).toBe("30d");
    expect(periodText({ period: "30d", coveredHours: 72 })).toBe("3d of 30d");
    expect(periodText({ period: "7d", coveredHours: 6.5 })).toBe("6h of 7d");
  });

  it("shows hints in the style of the other lists", () => {
    const hints = hintsFrom(bindingsFor(["global", "nav", "table", "nsKeys", "rightsizing"]));
    expect(hints.map((x) => x.label).sort()).toEqual(["Apply", "Describe", "Export", "Group rows", "Help", "Next/prev tab", "Options", "Period", "Read again"].sort());
  });

  it("sorts the plain figures of its tables by value", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    // set while the view lives: another list's SIZE column is text again afterwards
    expect(sortValue("SIZE", "9.5")).toBeLessThan(sortValue("SIZE", "10.5") as number);
    expect(sortValue("DIFF", "+5.0")).toBe(5);
    t.dispose();
    expect(sortValue("SIZE", "9.5")).toBe("9.5");
  });

  it("lets a viewer look but not apply", async () => {
    const t = setup({ access: { role: "viewer" } });
    await vi.advanceTimersByTimeAsync(10);
    t.act("rightsize");
    expect(h.confirmProps).toBeNull();
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("read-only"), "warn");
    t.dispose();
  });

  it("says that the Prometheus has no container metrics instead of waiting for data", async () => {
    const noData = "no usage data: this Prometheus holds no container metrics";
    h.request.mockResolvedValue({ ...reportFor("?sections=workloads"), workloads: { ...workloads, noData, coveredHours: 0, rows: [young] } });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.notice).toBe(noData);
    expect(renderBar().meta).not.toContain("0h of");
    t.dispose();
  });

  it("hides the action on a read-only server and says why a cluster has no data", async () => {
    h.request.mockResolvedValue({ ...reportFor("?sections=workloads"), source: "none", workloads: { available: false, message: "needs Prometheus: right-sizing for this cluster", minHours: 24, coveredHours: 0, rows: [], byNamespace: [], total } });
    const t = setup({ features: { ...features, readOnly: true } });
    await vi.advanceTimersByTimeAsync(10);
    expect(t.view().hidden).toEqual(["rightsize"]);
    expect(h.frameProps.error).toBe("needs Prometheus: right-sizing for this cluster");
    expect(h.frameProps.extra).toBeUndefined();
    expect(renderBar().meta).toBe("period 7d · headroom 20%");
    t.dispose();
  });
});

const wlPath = "/api/rightsizing/report?namespace=shop&period=7d&sections=workloads";
/** The workloads report, with what a case changes. */
const report = (over: Record<string, unknown> = {}, wl: Record<string, unknown> = {}) => ({ ...reportFor(wlPath), workloads: { ...workloads, ...wl }, ...over }) as any;

describe("RightSizingView: the rest", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    h.request.mockReset().mockResolvedValue(report());
    h.objectAction.mockReset().mockResolvedValue({ containers: 2 });
    h.tableKeys.mockReset().mockReturnValue(false);
    h.selected = { uid: "shop/Deployment/web/app" };
    h.confirmProps = null;
  });
  afterEach(() => vi.useRealTimers());

  it("gives the frame its scope, a hint, Enter, and a notice of the errors and a cut list", async () => {
    h.request.mockResolvedValue(report({ errors: ["metrics of shop/web: timeout"] }, { truncated: true }));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.scope).toBe("shop");
    expect(h.frameProps.notice).toBe("metrics of shop/web: timeout; the list is cut short: choose a namespace to see all of it");
    const bar = renderBar();
    expect(bar.desc).toContain("p95 and peak of use against requests and limits");
    expect(bar.meta).toBe("period 7d · headroom 20% · source prometheus · saving 1155m CPU, 1158Mi");
    h.frameProps.onActivate();
    expect(h.confirmProps).not.toBeNull(); // Enter reviews the selected workload
    expect(t.view().selection!()).toEqual({ ns: "shop", name: "web" });
    h.selected = undefined;
    expect(t.view().selection!()).toBeUndefined();
    t.dispose();
  });

  it("no saving and no source: only period and headroom in meta; no notice without errors; no message: a default", async () => {
    h.request.mockResolvedValue(report({ source: "none" }, { rows: [young], byNamespace: [], coveredHours: 5 }));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.extra).toBeUndefined();
    expect(renderBar().meta).toBe("period 5h of 7d \u00b7 headroom 20%");
    expect(h.frameProps.notice).toBeNull();
    t.dispose();
    h.request.mockResolvedValue(report({}, { available: false, rows: [] }));
    const t2 = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBe("not available for this cluster");
    t2.dispose();
  });

  it("before the report, and without a selection, the keys do nothing; the table's own keys go first", async () => {
    let resolve!: (r: unknown) => void;
    h.request.mockReturnValue(new Promise((r) => (resolve = r)));
    const t = setup();
    t.act("rightsize"); // no report yet: the selected row is not one of its rows
    expect(t.flash).not.toHaveBeenCalled();
    expect(h.confirmProps).toBeNull();
    resolve(report());
    await vi.advanceTimersByTimeAsync(10);
    h.selected = undefined;
    t.act("rightsize");
    t.act("describe");
    expect(h.confirmProps).toBeNull();
    expect(t.navigate).not.toHaveBeenCalled();
    h.selected = { uid: "shop/Deployment/web/app" };
    h.tableKeys.mockReturnValue(true);
    t.act("rightsize");
    expect(h.confirmProps).toBeNull();
    t.dispose();
  });

  it("a workload with nothing flagged has nothing to change; a kind without a list opens nothing", async () => {
    h.request.mockResolvedValue(report({}, { rows: [{ ...app, status: "ok" }] }));
    const t = setup();
    (t.env.reg as any).byGroupResource = () => undefined;
    await vi.advanceTimersByTimeAsync(10);
    t.act("rightsize");
    expect(t.flash).toHaveBeenCalledWith("web: nothing to change", "warn");
    t.act("describe");
    expect(t.navigate).not.toHaveBeenCalled();
    t.dispose();
  });

  it("a first read that fails shows an empty table; reads again every two minutes; a read that ends late is dropped", async () => {
    h.request.mockRejectedValueOnce(new Error("offline"));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBe("cannot read the report: offline");
    expect(h.frameProps.m.loading()).toBe(false);
    await vi.advanceTimersByTimeAsync(120_000);
    expect(h.request).toHaveBeenCalledTimes(2);
    expect(h.request).toHaveBeenLastCalledWith(wlPath, { background: true, signal: expect.any(AbortSignal) });
    expect(h.frameProps.error).toBeNull();
    // An answer that ends after the period changed belongs to the old one: dropped (an error too).
    let first!: (r: unknown) => void;
    let fail!: (e: unknown) => void;
    h.request.mockReturnValueOnce(new Promise((r) => (first = r))).mockReturnValueOnce(new Promise((_, r) => (fail = r)));
    t.act("rsRefresh");
    t.act("rsRefresh");
    h.request.mockResolvedValue(report({ source: "metrics-server" }));
    t.act("rsPeriod");
    await vi.advanceTimersByTimeAsync(10);
    first(report({ source: "stale" }));
    fail(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
    expect(renderBar().meta).toContain("source metrics-server");
    expect(h.frameProps.error).toBeNull();
    // Closed while reading: the answer is dropped and no timer is left.
    let last!: (r: unknown) => void;
    h.request.mockReturnValueOnce(new Promise((r) => (last = r)));
    t.act("rsRefresh");
    t.dispose();
    last(report({ source: "after" }));
    await vi.advanceTimersByTimeAsync(240_000);
    expect(renderBar().meta).toContain("source metrics-server");
  });
});

describe("RightSizingView: tabs in detail", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    h.request.mockReset().mockImplementation((path: string) => Promise.resolve(reportFor(path)));
    h.objectAction.mockReset().mockResolvedValue({ containers: 2 });
    h.download.mockReset();
    h.focusGrid.mockReset();
    h.tableKeys.mockReset().mockReturnValue(false);
    h.selected = { uid: "shop/Deployment/web/app" };
    h.confirmProps = h.pickerProps = h.optionsProps = h.projProps = null;
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("gives the frame the name of the tab and the options dialog the options in force", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.label).toBe("Right-sizing: Workloads");
    t.act("rsOptions");
    expect(h.optionsProps.opts).toEqual({ headroom: "", horizon: "", vcpu: "", ramGiB: "", target: "" });
    expect(h.optionsProps.params).toEqual(params);
    t.dispose();
  });

  it("tells what the volumes and the nodes could not give", async () => {
    h.request.mockImplementation((path: string) => {
      const r = reportFor(path) as any;
      r.errors = ["x: boom"];
      if (path.includes("sections=pvcs")) r.pvcs = { ...pvcs, truncated: true, listError: "pvc list: denied" };
      if (path.includes("sections=nodes")) r.nodes = { ...nodes, truncated: true, podsKnown: false, podsMessage: "pods unknown", usageAvailable: false, usageMessage: "no usage" };
      return Promise.resolve(r);
    });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.notice).toBe("x: boom; the list of volumes is cut short: choose a namespace to see all of it; pvc list: denied");
    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.notice).toBe("x: boom; the list of nodes is cut short; pods unknown; no usage");
    t.dispose();
  });

  it("the projection tab: its keys, the dialogs, and an export without a report", async () => {
    const focus = vi.fn();
    vi.stubGlobal("document", { getElementById: (id: string) => (id === "main-grid" ? { focus } : null) });
    h.request.mockRejectedValue(new Error("offline"));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsTab", "[");
    const p = h.projProps;
    expect(p.ns).toBe("shop");
    expect(p.period).toBe("7d");
    expect(p.scope).toBe("shop");
    expect(p.title).toBe("Right-sizing");
    expect(p.opts).toEqual({ headroom: "", horizon: "", vcpu: "", ramGiB: "", target: "" });
    expect(p.cluster).toEqual(expect.any(String));
    expect(p.meta).toEqual([{ label: "period", value: "7d" }]);
    // the table of the frame has nothing to say here
    expect(h.frameProps.error).toBeNull();
    const edit = vi.fn();
    p.api({ edit });
    t.act("select");
    expect(edit).toHaveBeenCalledTimes(1);
    t.act("escape");
    expect(t.env.back).toHaveBeenCalledTimes(1);
    t.act("rsRefresh");
    expect(t.flash).toHaveBeenLastCalledWith("the projection updates as you type", "info");
    const reads = h.request.mock.calls.length;
    p.onTab("projection"); // already there
    expect(h.request.mock.calls.length).toBe(reads);

    // The dialog owns the keys; closing it gives the focus back to the page.
    t.act("rsOptions");
    t.act("rsTab", "]");
    expect(t.view().labels).toEqual({ select: "Edit" });
    h.optionsProps.onCancel();
    expect(focus).toHaveBeenCalledTimes(1);

    // Without a report there is nothing but the typed users to export; picking returns focus to the page too.
    t.act("rsExport");
    h.pickerProps.onPick("csv-tab");
    await vi.advanceTimersByTimeAsync(50);
    expect(t.flash).toHaveBeenLastCalledWith("the projection has no numbers yet: type the users first", "warn");
    expect(focus).toHaveBeenCalledTimes(2);
    p.onResult({ input: {}, result: {} });
    t.act("rsExport");
    h.pickerProps.onPick("csv-tab");
    await vi.advanceTimersByTimeAsync(50);
    expect(t.flash).toHaveBeenLastCalledWith("nothing to export without a report: open another tab first", "warn");
    expect(focus).toHaveBeenCalledTimes(3);
    t.act("rsExport");
    h.pickerProps.onPick("xlsx");
    await vi.advanceTimersByTimeAsync(50);
    expect(t.flash).toHaveBeenLastCalledWith("cannot export: offline", "err");
    expect(h.download).not.toHaveBeenCalled();
    expect(focus).toHaveBeenCalledTimes(4);
    t.act("rsExport");
    h.pickerProps.onCancel();
    expect(focus).toHaveBeenCalledTimes(5);
    expect(p.activeTab).toBe("projection");
    p.onOptions();
    expect(h.optionsProps).toBeDefined();
    h.optionsProps.onCancel();
    expect(focus).toHaveBeenCalledTimes(6);
    p.onTab("workloads");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.label).toBe("Right-sizing: Workloads");
    t.dispose();
  });

  it("an answer that ends while the projection is open fills no table and starts no read", async () => {
    let answer!: (r: unknown) => void;
    h.request.mockReturnValue(new Promise((r) => (answer = r)));
    const t = setup();
    t.act("rsTab", "[");
    answer(reportFor(wlPath));
    await vi.advanceTimersByTimeAsync(10);
    h.request.mockClear();
    await vi.advanceTimersByTimeAsync(120_000);
    expect(h.request).not.toHaveBeenCalled(); // the tab of the timer is not a list
    t.dispose();
  });

  it("an export whose read ends after the period changed is dropped", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    let answer!: (r: unknown) => void;
    h.request.mockReturnValueOnce(new Promise((r) => (answer = r)));
    t.act("rsExport");
    h.pickerProps.onPick("xlsx");
    t.act("rsPeriod");
    answer(reportFor("/api/rightsizing/report?namespace=shop&period=7d&sections=pvcs,nodes"));
    await vi.advanceTimersByTimeAsync(50);
    expect(h.download).not.toHaveBeenCalled();
    expect(t.flash).not.toHaveBeenCalledWith(expect.stringContaining("exported"));
    t.dispose();
  });

  it("the rows of a grouped list, or of another tab, are not workloads to apply", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsGroup");
    expect(t.view().selection!()).toBeUndefined();
    t.act("rightsize");
    t.act("describe");
    expect(h.confirmProps).toBeNull();
    expect(t.navigate).not.toHaveBeenCalled();
    t.dispose();
  });

  it("names the headroom of the options while there is no report", async () => {
    vi.stubGlobal("localStorage", { getItem: () => JSON.stringify({ headroom: "30" }), setItem: () => {} });
    h.request.mockRejectedValue(new Error("offline"));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.extra).toBeUndefined();
    expect(renderBar().meta).toBe("period 7d · headroom 30%");
    t.dispose();
  });

  it("adds the NAMESPACE column of the other lists to the rows of all namespaces, but not to nodes or groups", async () => {
    const t = setup({}, "");
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsTab", "]");
    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.model.keys()).toEqual(["worker-1"]);
    t.act("rsTab", "[");
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsGroup");
    expect(h.model.keys()).toEqual(["shop"]);
    t.dispose();
  });

  it("handles SizingBar tab/options/refresh clicks and super-admin cluster jump buttons", async () => {
    const t = setup({ mode: "local", groups: ["k9w:super-admin"] });
    await vi.advanceTimersByTimeAsync(10);

    // Interactive SizingBar callbacks passed by TableFrame
    const barRoot = createNode("bar");
    const dBar = render(() => h.frameProps.bar, barRoot);
    const tabs = findAll(barRoot, "button").filter((b) => b.props.role === "tab");
    tabs[1]!.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.label).toBe("Right-sizing: Volumes");
    const optBtn = findAll(barRoot, "button").find((b) => textOf(b).includes("options (o)"))!;
    optBtn.props.onClick({ stopPropagation: vi.fn() });
    expect(h.optionsProps).toBeDefined();
    h.optionsProps.onCancel();
    const refBtn = findAll(barRoot, "button").find((b) => textOf(b).includes("refresh (r)"))!;
    const reqsBefore = h.request.mock.calls.length;
    refBtn.props.onClick({ stopPropagation: vi.fn() });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request.mock.calls.length).toBeGreaterThan(reqsBefore);
    dBar();
    t.dispose();

    // Super-admin jump button: disabled -> rightsizing tab; prometheus/metrics -> metrics tab
    h.request.mockRejectedValueOnce(new Error("Right-sizing is disabled"));
    const tOff = setup({ mode: "local", groups: ["k9w:super-admin"] });
    await vi.advanceTimersByTimeAsync(10);
    const barOff = createNode("bar-off");
    const dOff = render(() => h.frameProps.bar, barOff);
    const btnOff = findAll(barOff, "button").find((b) => String(b.props.class ?? "").includes("banner-jump"))!;
    expect(textOf(btnOff)).toContain("Enable Right-sizing");
    btnOff.props.onClick();
    expect(takeClusterEditPreset()).toEqual({ clusterId: expect.any(String), tab: "rightsizing" });
    expect(tOff.navigate).toHaveBeenCalledWith(adminRoute("clusters"));
    dOff();
    tOff.dispose();

    h.request.mockRejectedValueOnce(new Error("Configure a Prometheus metrics source"));
    const tProm = setup({ mode: "local", groups: ["k9w:super-admin"] });
    await vi.advanceTimersByTimeAsync(10);
    const barProm = createNode("bar-prom");
    const dProm = render(() => h.frameProps.bar, barProm);
    const btnProm = findAll(barProm, "button").find((b) => String(b.props.class ?? "").includes("banner-jump"))!;
    expect(textOf(btnProm)).toContain("Configure Metrics source");
    btnProm.props.onClick();
    expect(takeClusterEditPreset()).toEqual({ clusterId: expect.any(String), tab: "metrics" });
    expect(tProm.navigate).toHaveBeenCalledWith(adminRoute("clusters"));
    dProm();
    tProm.dispose();
  });

  it("notes on the nodes tab what is missing or cut, and offers no grouping there", async () => {
    h.request.mockImplementation((path: string) => {
      const r = reportFor(path);
      return Promise.resolve({ ...r, ...("nodes" in r ? { nodes: { ...nodes, truncated: true, podsKnown: false, podsMessage: "pods are not readable", usageAvailable: false, usageMessage: "no node metrics" } } : {}) });
    });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsTab", "]");
    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    const bar = renderBar();
    expect(bar.all).not.toContain("Cycle grouping");
    expect(h.frameProps.notice).toBe("the list of nodes is cut short; pods are not readable; no node metrics");
    t.dispose();
    h.request.mockImplementation((path: string) => Promise.resolve(reportFor(path)));
    const u = setup();
    await vi.advanceTimersByTimeAsync(10);
    u.act("rsTab", "]");
    u.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.notice).toBeNull();
    u.dispose();
    t.dispose();
  });

  it("says a workload has no usage data when the whole report has none", async () => {
    h.request.mockImplementation((path: string) => Promise.resolve({ ...reportFor(path), workloads: { ...workloads, noData: true, rows: [young] } }));
    h.selected = { uid: "shop/Deployment/new/app" };
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rightsize");
    expect(t.flash).toHaveBeenLastCalledWith("new: no usage data, see the message above the table", "warn");
    t.dispose();
  });

  it("leaves the table alone when a report arrives after the projection was opened, and has nothing to export from it alone", async () => {
    let done!: (v: unknown) => void;
    h.request.mockReturnValueOnce(new Promise((r) => (done = r)));
    const t = setup();
    t.act("rsTab", "[");
    h.projProps.onResult({ input: {}, result: {} });
    t.act("rsExport");
    h.pickerProps.onPick("csv-tab");
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("nothing to export without a report: open another tab first", "warn");
    done(reportFor("/api/rightsizing/report?period=7d&sections=workloads"));
    await vi.advanceTimersByTimeAsync(10);
    expect(h.download).not.toHaveBeenCalled();
    t.dispose();
  });

  it("does not schedule another read while the page is hidden", async () => {
    let hidden = false;
    vi.stubGlobal("document", { get hidden() { return hidden; }, get visibilityState() { return hidden ? "hidden" : "visible"; }, addEventListener() {}, removeEventListener() {} });
    hidden = true;
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    const reads = h.request.mock.calls.length;
    await vi.advanceTimersByTimeAsync(600_000);
    expect(h.request.mock.calls.length).toBe(reads);
    t.dispose();
    vi.unstubAllGlobals();
  });
});

describe("RightSizingView: scrolling the projection and a hidden page", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    h.request.mockReset().mockResolvedValue(report());
    h.tableKeys.mockReset().mockReturnValue(false);
    h.projProps = null;
  });
  afterEach(() => vi.unstubAllGlobals());

  it("scrolls the projection page with the movement keys", async () => {
    const grid = { clientHeight: 100, scrollHeight: 900, scrollBy: vi.fn(), scrollTo: vi.fn(), focus: vi.fn() };
    let el: unknown = grid;
    vi.stubGlobal("document", { getElementById: () => el });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsTab", "[");
    for (const a of ["down", "up", "pageDown", "pageUp"]) t.act(a);
    expect(grid.scrollBy.mock.calls.map((c) => c[0].top)).toEqual([48, -48, 90, -90]);
    t.act("top");
    t.act("bottom");
    expect(grid.scrollTo.mock.calls.map((c) => c[0].top)).toEqual([0, 900]);
    el = null; // the page is not drawn yet
    t.act("down");
    expect(grid.scrollBy).toHaveBeenCalledTimes(4);
    t.dispose();
  });

  it("stops reading while the page is hidden and reads again when it is shown, except on the projection", async () => {
    let hidden = false;
    const listeners: (() => void)[] = [];
    vi.stubGlobal("document", {
      get hidden() {
        return hidden;
      },
      visibilityState: "visible",
      getElementById: () => null,
      addEventListener: (_: string, f: () => void) => listeners.push(f),
      removeEventListener: () => {},
    });
    const show = async (v: boolean) => {
      hidden = !v;
      for (const f of listeners) f();
      await vi.advanceTimersByTimeAsync(10);
    };
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    const reads = () => h.request.mock.calls.length;
    const first = reads();
    await show(false);
    await vi.advanceTimersByTimeAsync(600_000);
    expect(reads()).toBe(first);
    await show(true);
    expect(reads()).toBe(first + 1);
    t.act("rsTab", "[");
    const onProjection = reads();
    await show(false);
    await show(true);
    expect(reads()).toBe(onProjection);
    t.dispose();
  });

  it("says why there is no usage data on the volumes tab", async () => {
    h.request.mockImplementation((path: string) => {
      const r = reportFor(path) as any;
      if (path.includes("sections=pvcs")) r.pvcs = { ...pvcs, noData: "no volume metrics in this Prometheus" };
      return Promise.resolve(r);
    });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.notice).toBe("no volume metrics in this Prometheus");
    t.dispose();
  });

  it("repeats what the server says when a volume list is kept although volumes are not available", async () => {
    h.request.mockImplementation((path: string) => {
      const r = reportFor(path) as any;
      if (path.includes("sections=pvcs")) r.pvcs = { ...pvcs, available: false, message: "no volume statistics" };
      return Promise.resolve(r);
    });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsTab", "]");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.notice).toBe("no volume statistics");
    expect(h.frameProps.problem).toBeNull();
    const before = h.request.mock.calls.length;
    h.frameProps.onRetry();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request.mock.calls.length).toBe(before + 1);
    t.dispose();
  });
});
