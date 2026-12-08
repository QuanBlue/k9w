import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type Features } from "../api";
import { completions, parseCommand } from "../command";
import { bindingFor, bindingsFor, type Binding } from "../keys";
import { hintsFrom } from "../components/Header";
import { Registry } from "../resources";
import { applyBody, applyRightSize, changesOf, flaggedOf, getRightSizing, nextPeriod, periodText, SIZING_COLS, sizingRows, statusText, totalSaving, type SizingRow } from "../rightsizing";
import { createComponent, createNode, render, textOf } from "../test/renderer";
import { rowState, stateCols } from "../table/status";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import RightSizingView from "./RightSizingView";

const h = vi.hoisted(() => ({
  request: vi.fn(),
  objectAction: vi.fn(),
  tableKeys: vi.fn(),
  selected: undefined as { uid: string } | undefined,
  frameProps: null as any,
  confirmProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  request: (...args: unknown[]) => h.request(...args),
  objectAction: (...args: unknown[]) => h.objectAction(...args),
}));

vi.mock("../auth/stepup", () => ({ withStepUp: (f: () => unknown) => f() }));

vi.mock("../table/model", async (orig) => {
  const real = await orig<typeof import("../table/model")>();
  return { createTableModel: () => Object.assign(real.createTableModel(), { selectedRow: () => h.selected }) };
});

vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (props: any) => {
    h.confirmProps = props;
    return createNode("confirm");
  },
}));

vi.mock("./TableView", () => ({
  focusGrid: () => {},
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    return createNode("table-frame");
  },
}));

const MI = 1 << 20;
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

  it("reads the report and applies through the API", async () => {
    h.request.mockResolvedValue({});
    await getRightSizing("a b", "30d");
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing?namespace=a%20b&period=30d", {});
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
    expect(bindingFor({ key: "u" } as KeyboardEvent, ["global", "nav", "table", "rightsizing"])?.action).toBe("rightsize");
  });
});

const features = { readOnly: false, rightsizing: true } as Features;

function setup(me: { features?: Features; access?: unknown } = {}) {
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
          return createComponent(RightSizingView as any, { route: { ns: "shop", resource: "rightsizing" } });
        },
      }) as any,
    root,
  );
  const act = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);
  return { env, flash, navigate, view: () => view!, act, dispose };
}

const report = { supported: true, source: "prometheus", minHours: 24, period: "7d", periods: ["1d", "7d", "30d", "90d", "180d"], coveredHours: 168, rows: [app, side, young] };

describe("RightSizingView", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    h.request.mockReset().mockResolvedValue(report);
    h.objectAction.mockReset().mockResolvedValue({ containers: 2 });
    h.tableKeys.mockReset().mockReturnValue(false);
    h.selected = { uid: "shop/Deployment/web/app" };
    h.confirmProps = null;
  });
  afterEach(() => vi.useRealTimers());

  it("shows the saving, confirms the change of every flagged container and applies it", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.extra).toBe("7d · saving 1155m CPU, 1158Mi · from prometheus");
    expect(h.frameProps.error).toBeNull();
    expect(t.view().ctxs).toContain("rightsizing");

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
    expect(t.flash).toHaveBeenCalledWith("applied the suggested resources to Deployment shop/web");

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

  it("cycles the period, asks the server for it and says why a period is skipped", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing?namespace=shop&period=7d", { background: false });
    t.act("rsPeriod");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing?namespace=shop&period=30d", { background: false });
    // Own samples answer 1d, 7d and 30d only: 90d and 180d are skipped, with the reason.
    h.request.mockResolvedValue({ ...report, source: "metrics-server", period: "30d", periods: ["1d", "7d", "30d"], coveredHours: 72 });
    t.act("rsRefresh");
    await vi.advanceTimersByTimeAsync(10);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.extra).toContain("3d of 30d");
    expect(h.frameProps.extra).toContain("from metrics-server");
    t.act("rsPeriod");
    expect(t.flash).toHaveBeenLastCalledWith("90d and 180d need a Prometheus", "info");
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing?namespace=shop&period=1d", { background: false });
    // Skipping a single period uses singular "needs".
    h.request.mockResolvedValue({ ...report, period: "30d", periods: ["1d", "7d", "30d", "180d"] });
    t.act("rsPeriod"); // 1d -> 7d
    t.act("rsPeriod"); // 7d -> 30d
    await vi.advanceTimersByTimeAsync(10);
    t.act("rsPeriod"); // 30d -> 180d, skipping only 90d
    expect(t.flash).toHaveBeenLastCalledWith("90d needs a Prometheus", "info");
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing?namespace=shop&period=180d", { background: false });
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
    const hints = hintsFrom(bindingsFor(["global", "nav", "table", "rightsizing"]));
    expect(hints.map((x) => `${x.key} ${x.label}`)).toEqual(["u Apply", "d Describe", "p Period", "r Read again", "? Help"].sort((a, b) => a.slice(2).localeCompare(b.slice(2))));
  });

  it("lets a viewer look but not apply", async () => {
    const t = setup({ access: { role: "viewer" } });
    await vi.advanceTimersByTimeAsync(10);
    t.act("rightsize");
    expect(h.confirmProps).toBeNull();
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("read-only"), "warn");
    t.dispose();
  });

  it("hides the action on a read-only server and says why a cluster has no data", async () => {
    h.request.mockResolvedValue({ supported: false, message: "only for the cluster k9w runs in", minHours: 24, rows: [] });
    const t = setup({ features: { ...features, readOnly: true } });
    await vi.advanceTimersByTimeAsync(10);
    expect(t.view().hidden).toEqual(["rightsize"]);
    expect(h.frameProps.error).toBe("only for the cluster k9w runs in");
    expect(h.frameProps.extra).toBe("");
    t.dispose();
  });
});

describe("RightSizingView: the rest", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    h.request.mockReset().mockResolvedValue(report);
    h.objectAction.mockReset().mockResolvedValue({ containers: 2 });
    h.tableKeys.mockReset().mockReturnValue(false);
    h.selected = { uid: "shop/Deployment/web/app" };
    h.confirmProps = null;
  });
  afterEach(() => vi.useRealTimers());

  it("gives the frame its scope, a hint, Enter, and a notice of the errors and a cut list", async () => {
    h.request.mockResolvedValue({ ...report, errors: ["metrics of shop/web: timeout"], truncated: true });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.scope).toBe("shop");
    expect(h.frameProps.notice).toBe("metrics of shop/web: timeout; the list is cut short: choose a namespace to see all of it");
    const bar = createNode("bar");
    render(() => h.frameProps.bar, bar);
    expect(textOf(bar)).toContain("p95 and peak of use against requests and limits");
    h.frameProps.onActivate();
    expect(h.confirmProps).not.toBeNull(); // Enter reviews the selected workload
    expect(t.view().selection!()).toEqual({ ns: "shop", name: "web" });
    h.selected = undefined;
    expect(t.view().selection!()).toBeUndefined();
    t.dispose();
  });

  it("no saving and no source: no extra; no notice without errors; no message: a default", async () => {
    h.request.mockResolvedValue({ supported: true, minHours: 24, rows: [young] });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.extra).toBe("");
    expect(h.frameProps.notice).toBeNull();
    t.dispose();
    h.request.mockResolvedValue({ supported: false, minHours: 24, rows: [] });
    const t2 = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBe("right-sizing is not available for this cluster");
    t2.dispose();
  });

  it("before the report, and without a selection, the keys do nothing; the table's own keys go first", async () => {
    let resolve!: (r: unknown) => void;
    h.request.mockReturnValue(new Promise((r) => (resolve = r)));
    const t = setup();
    t.act("rightsize"); // no report yet: the selected row is not one of its rows
    expect(t.flash).not.toHaveBeenCalled();
    expect(h.confirmProps).toBeNull();
    resolve(report);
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
    h.request.mockResolvedValue({ ...report, rows: [{ ...app, status: "ok" }] });
    const t = setup();
    (t.env.reg as any).byGroupResource = () => undefined;
    await vi.advanceTimersByTimeAsync(10);
    t.act("rightsize");
    expect(t.flash).toHaveBeenCalledWith("web: nothing to change", "warn");
    t.act("describe");
    expect(t.navigate).not.toHaveBeenCalled();
    t.dispose();
  });

  it("a first read that fails shows an empty table; reads again every minute; a read that ends late is dropped", async () => {
    h.request.mockRejectedValueOnce(new Error("offline"));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBe("cannot read the suggestions: offline");
    expect(h.frameProps.m.loading()).toBe(false);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(h.request).toHaveBeenCalledTimes(2);
    expect(h.request).toHaveBeenLastCalledWith("/api/rightsizing?namespace=shop&period=7d", { background: true });
    expect(h.frameProps.error).toBeNull();
    // r twice: the first answer, arriving last, is dropped (an error too).
    let first!: (r: unknown) => void;
    let fail!: (e: unknown) => void;
    h.request.mockReturnValueOnce(new Promise((r) => (first = r))).mockReturnValueOnce(new Promise((_, r) => (fail = r)));
    t.act("rsRefresh");
    t.act("rsRefresh");
    h.request.mockResolvedValue({ ...report, source: "metrics-server" });
    t.act("rsRefresh");
    await vi.advanceTimersByTimeAsync(10);
    first({ ...report, source: "stale" });
    fail(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.extra).toContain("from metrics-server");
    expect(h.frameProps.error).toBeNull();
    // Closed while reading: the answer is dropped and no timer is left.
    let last!: (r: unknown) => void;
    h.request.mockReturnValueOnce(new Promise((r) => (last = r)));
    t.act("rsRefresh");
    t.dispose();
    last({ ...report, source: "after" });
    await vi.advanceTimersByTimeAsync(120_000);
    expect(h.frameProps.extra).toContain("from metrics-server");
  });
});
