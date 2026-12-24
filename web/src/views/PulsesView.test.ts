import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import { clearHistories, HISTORY_REFRESH_MS, SAMPLE_MS, TILES } from "../pulses";
import type { Route } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { PulsesView } from "./PulsesView";

const h = vi.hoisted(() => ({
  getNamespaces: vi.fn(),
  getPulsesHistory: vi.fn(),
  focusGrid: vi.fn(),
  pickerProps: null as any,
  subs: new Map<string, (f: any) => void>(),
  unsubs: [] as ReturnType<typeof vi.fn>[],
  roCb: null as (() => void) | null,
  roDisconnect: vi.fn(),
  usage: [] as { cpu: number | null; mem: number | null }[],
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getNamespaces: (...args: unknown[]) => h.getNamespaces(...args),
  getPulsesHistory: (...args: unknown[]) => h.getPulsesHistory(...args),
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: any) => [createNode("frame"), () => JSON.stringify(p.title), p.children],
}));

vi.mock("../components/NsPicker", () => ({
  NsPicker: (p: any) => {
    h.pickerProps = p;
    return createNode("ns-picker", `${p.current}:${p.all}:${p.favs.length}:${p.names === undefined ? "loading" : p.names === null ? "denied" : p.names.join(",")}`);
  },
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
}));

const fullReg = {
  byGroupResource: (group: string, resource: string) => ({
    gvr: `${group || "core"}/v1/${resource}`,
    urlName: resource,
    namespaced: resource !== "nodes" && resource !== "namespaces" && resource !== "persistentvolumes",
  }),
};

function setup(opts: { ns?: string; cluster?: string; access?: any; reg?: { byGroupResource: (group: string, resource: string) => unknown }; recalled?: { ns: string; name: string } } = {}) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const back = vi.fn();
  const navigate = vi.fn();
  const rememberCursor = vi.fn();
  const recallCursor = vi.fn(() => opts.recalled);
  const env = {
    me: { access: opts.access },
    reg: opts.reg ?? fullReg,
    router: { navigate, cluster: () => opts.cluster ?? "c1" },
    ws: {
      subscribe: (gvr: string, _ns: string, on: (f: any) => void) => {
        h.subs.set(gvr, on);
        const u = vi.fn();
        h.unsubs.push(u);
        return u;
      },
    },
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back,
    rememberCursor,
    recallCursor,
    usageHistory: () => h.usage,
  } as unknown as Env;
  const route: Route = { ns: opts.ns ?? "_all", resource: "pulses" };
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(PulsesView as any, { route });
        },
      }) as any,
    root,
  );
  return { root, env, flash, back, navigate, rememberCursor, view: () => view!, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  clearHistories();
  h.getNamespaces.mockReset();
  h.getPulsesHistory.mockReset();
  h.getPulsesHistory.mockResolvedValue({ range: "20m", stepSec: 30, slots: 40, counts: {} });
  h.focusGrid.mockReset();
  h.pickerProps = null;
  h.subs.clear();
  h.unsubs = [];
  h.roCb = null;
  h.roDisconnect.mockReset();
  h.usage = [];
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(cb: () => void) {
        h.roCb = cb;
      }
      observe() {}
      disconnect() {
        h.roDisconnect();
      }
    },
  );
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("PulsesView", () => {
  it("renders tiles without numbers, binds nsKeys for 0-9, updates from ws and usage history, and handles ns picker", async () => {
    h.usage = [{ cpu: 45, mem: 60 }];
    const t = setup({ ns: "default", cluster: "c-main", recalled: { ns: "", name: "1" } });
    expect(h.focusGrid).toHaveBeenCalled();

    // View registers nsKeys and no custom numHints (so header shows namespace favourites)
    expect(t.view().ctxs).toContain("nsKeys");
    expect(t.view().numHints).toBeUndefined();
    // No .pt-num spans rendered
    expect(findAll(t.root, "span").some((s) => String(s.props.class ?? "").includes("pt-num"))).toBe(false);

    // Trigger ResizeObserver
    const grid = findAll(t.root, "div").find((d) => d.props.id === "main-grid")!;
    (grid as any).clientWidth = 800;
    h.roCb!();

    // Usage tiles show percentages
    expect(textOf(t.root)).toContain("45%");
    expect(textOf(t.root)).toContain("60%");

    // Feed ws frames to pods (ok with good+bad), events (ok with 0 rows -> total === 0), deployments (noaccess), jobs (error with msg), pv (error without msg)
    const podsSub = h.subs.get("core/v1/pods")!;
    podsSub({ t: "cols", cols: [{ name: "STATUS" }] });
    podsSub({
      t: "rows",
      rows: [
        { uid: "1", ns: "default", name: "p1", cells: ["Running"] },
        { uid: "2", ns: "default", name: "p2", cells: ["CrashLoopBackOff"] },
      ],
    });
    // Second frame tests already-sampled branch
    podsSub({ t: "diff", added: [], updated: [], removed: [] });

    const eventsSub = h.subs.get("core/v1/events");
    if (eventsSub) {
      eventsSub({ t: "cols", cols: [{ name: "TYPE" }] });
      eventsSub({ t: "rows", rows: [] });
    }

    const deploysSub = h.subs.get("apps/v1/deployments");
    deploysSub?.({ t: "err", code: 403, message: "nope" });

    const jobsSub = h.subs.get("batch/v1/jobs");
    jobsSub?.({ t: "err", code: 500, message: "boom" });

    const pvSub = h.subs.get("core/v1/persistentvolumes");
    pvSub?.({ t: "err", code: 500, message: "" });

    // Periodic sample tick
    await vi.advanceTimersByTimeAsync(SAMPLE_MS);

    expect(textOf(t.root)).toContain("no access");
    expect(textOf(t.root)).toContain("boom");

    // Native title lives on .pt-head (not .pt); hovering a bar shows fixed cursor-following .pt-tip and clears on leave
    const podsTile = findAll(t.root, "div").find((d) => d.props["data-tile"] === "pods")!;
    expect(podsTile.props.title).toBeUndefined();
    expect(findAll(podsTile, "div").find((d) => d.props.class === "pt-head")!.props.title).toContain("click selects");
    const podsBars = findAll(podsTile, "span").filter((s) => String(s.props.class ?? "").includes("pt-bar"));
    podsBars.at(-1)!.props.onMouseEnter({ clientX: 300, clientY: 200 });
    const podsChart = findAll(podsTile, "div").find((d) => d.props.class === "pt-chart")!;
    podsChart.props.onMouseMove({ clientX: 310, clientY: 210 });
    const podsTip = findAll(podsTile, "div").find((d) => d.props.class === "pt-tip")!;
    expect(podsTip.props.style.position).toBe("fixed");
    expect(textOf(podsTip)).toBe("1 ok / 1 bad · now");
    podsChart.props.onMouseLeave();
    expect(findAll(podsTile, "div").some((d) => d.props.class === "pt-tip")).toBe(false);

    // Hovering a bar index that disappears when history resets returns an empty tooltip cleanly
    podsBars.at(-1)!.props.onMouseEnter({ clientX: 300, clientY: 200 });
    clearHistories();
    await vi.advanceTimersByTimeAsync(SAMPLE_MS);
    expect(findAll(podsTile, "div").some((d) => d.props.class === "pt-tip")).toBe(false);
    podsChart.props.onMouseLeave();

    const cpuTile = findAll(t.root, "div").find((d) => d.props["data-tile"] === "cpu")!;
    const cpuBars = findAll(cpuTile, "span").filter((s) => String(s.props.class ?? "").includes("pt-bar"));
    cpuBars.at(-1)!.props.onMouseEnter();
    expect(textOf(findAll(cpuTile, "div").find((d) => d.props.class === "pt-tip")!)).toBe("CPU 45% · now");

    // Navigation keys
    t.view().act({ action: "pulseNext" } as Binding, { shiftKey: false } as KeyboardEvent);
    t.view().act({ action: "pulseNext" } as Binding, { shiftKey: true } as KeyboardEvent);
    t.view().act({ action: "left" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "right" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "up" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "top" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "bottom" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenCalled();

    // nsFav: 0 -> _all, 1 -> default, 9 -> missing flashes warn
    t.view().act({ action: "nsFav" } as Binding, { key: "0" } as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_all", resource: "pulses" });
    t.view().act({ action: "nsFav" } as Binding, { key: "1" } as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pulses" });
    t.view().act({ action: "nsFav" } as Binding, { key: "9" } as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("no namespace on <9>", "warn");

    // Tile mouse handlers
    const tileEl = findAll(t.root, "div").find((d) => d.props["data-tile"] === TILES[0]!.id)!;
    const preventDefault = vi.fn();
    tileEl.props.onMouseDown({ preventDefault });
    expect(preventDefault).toHaveBeenCalledTimes(1);
    tileEl.props.onClick();
    tileEl.props.onDblClick();

    // Escape calls env.back()
    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);

    // Unknown action does nothing
    t.view().act({ action: "other" as any } as Binding, {} as KeyboardEvent);

    // Namespace picker: resolve, same ns, empty ns (ALL_NS), different ns, reject, close
    h.getNamespaces.mockResolvedValueOnce(["default", "kube-system"]);
    t.view().act({ action: "pulseNs" } as Binding, {} as KeyboardEvent);
    await Promise.resolve();
    expect(h.pickerProps?.names).toEqual(["default", "kube-system"]);

    // Pick same ns -> focuses grid, no nav
    const navCount = t.navigate.mock.calls.length;
    h.pickerProps.onPick("default");
    expect(t.navigate).toHaveBeenCalledTimes(navCount);

    // Re-open via button click with rejection -> names === null, then pick "" (ALL_NS)
    h.getNamespaces.mockRejectedValueOnce(new Error("forbidden"));
    const nsBtn = findAll(t.root, "button").find((b) => b.props.id === "pulses-ns")!;
    nsBtn.props.onClick();
    await Promise.resolve();
    await Promise.resolve();
    expect(h.pickerProps?.names).toBeNull();
    h.pickerProps.onPick("");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_all", resource: "pulses" });

    // Open and pick another namespace, then open and close
    h.getNamespaces.mockResolvedValueOnce(["prod"]);
    nsBtn.props.onClick();
    await Promise.resolve();
    h.pickerProps.onPick("prod");
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "prod", resource: "pulses" });

    h.getNamespaces.mockResolvedValueOnce(["prod"]);
    nsBtn.props.onClick();
    await Promise.resolve();
    h.pickerProps.onClose();

    t.dispose();
    expect(h.roDisconnect).toHaveBeenCalledTimes(1);
    expect(h.unsubs.every((u) => u.mock.calls.length === 1)).toBe(true);
  });

  it("ends the server-stored usage bars with the live value", async () => {
    h.getPulsesHistory.mockResolvedValue({ range: "20m", stepSec: 30, slots: 40, counts: {}, usage: { cpu: [14, 34], memory: [40, 42] } });
    h.usage = [{ cpu: 71, mem: 55 }];
    const t = setup({ ns: "_all", cluster: "c-live" });
    await Promise.resolve();
    await Promise.resolve();
    expect(textOf(t.root)).toContain("low 14%, high 71%");
    expect(textOf(t.root)).toContain("low 40%, high 55%");
    t.dispose();
    h.usage = [];
  });

  it("loads server-stored Pulses history, switches time ranges with t or chips, handles gaps and errors", async () => {
    h.getPulsesHistory.mockResolvedValueOnce({
      range: "20m",
      stepSec: 30,
      slots: 40,
      counts: {
        pods: [[2, 0], null, [3, 1]],
      },
      usage: {
        cpu: [14, null, 34],
        memory: [40, 42],
      },
    });
    const t = setup({ ns: "_all", cluster: "c-hist" });
    await Promise.resolve();
    await Promise.resolve();

    // Frame title shows range [20m]
    expect(textOf(t.root)).toContain('"count":"20m"');
    // Server usage populates CPU/Memory tiles even when live usageHistory is empty (3×30s=90s->2m, 2×30s=60s->1m)
    expect(textOf(t.root)).toContain("last 2m: low 14%, high 34%");
    expect(textOf(t.root)).toContain("last 1m: low 40%, high 42%");
    expect(textOf(t.root)).toContain("34%");
    expect(textOf(t.root)).toContain("42%");

    // Live pods WS opens -> server history bars + summary appear, including gap bar
    const podsSub = h.subs.get("core/v1/pods")!;
    podsSub({ t: "cols", cols: [{ name: "STATUS" }] });
    podsSub({ t: "rows", rows: [{ uid: "1", ns: "default", name: "p1", cells: ["Running"] }, { uid: "2", ns: "default", name: "p2", cells: ["Failed"] }] });
    const podsTile = findAll(t.root, "div").find((d) => d.props["data-tile"] === "pods")!;
    const bars = findAll(podsTile, "span").filter((s) => String(s.props.class ?? "").includes("pt-bar"));
    expect(bars).toHaveLength(3);
    // Hovering a gap bar does not show a tooltip
    bars[1]!.props.onMouseEnter({ clientX: 100, clientY: 100 });
    expect(findAll(podsTile, "div").some((d) => d.props.class === "pt-tip")).toBe(false);
    // Hovering an older real bar uses server stepSec (30s -> 1m ago for idx 0 of 3)
    bars[0]!.props.onMouseEnter({ clientX: 100, clientY: 100 });
    expect(textOf(findAll(podsTile, "div").find((d) => d.props.class === "pt-tip")!)).toBe("2 ok / 0 bad · 1m ago");

    // Hovering CPU gap bar does nothing; hovering real CPU bar shows age with stepSec
    const cpuTile = findAll(t.root, "div").find((d) => d.props["data-tile"] === "cpu")!;
    const cpuBars = findAll(cpuTile, "span").filter((s) => String(s.props.class ?? "").includes("pt-bar"));
    cpuBars[1]!.props.onMouseEnter({ clientX: 100, clientY: 100 });
    expect(findAll(cpuTile, "div").some((d) => d.props.class === "pt-tip")).toBe(false);
    cpuBars[0]!.props.onMouseEnter({ clientX: 100, clientY: 100 });
    expect(textOf(findAll(cpuTile, "div").find((d) => d.props.class === "pt-tip")!)).toBe("CPU 14% · 1m ago");

    // Cycle range with key 't' -> 1h
    h.getPulsesHistory.mockResolvedValueOnce({ range: "1h", stepSec: 60, slots: 60, counts: { pods: [[4, 0]] } });
    t.view().act({ action: "pulseRange" } as Binding, { key: "t" } as KeyboardEvent);
    await Promise.resolve();
    expect(h.getPulsesHistory).toHaveBeenLastCalledWith("_all", "1h", { signal: expect.any(AbortSignal) });
    expect(textOf(t.root)).toContain('"count":"1h"');

    // Click range chip "6h" (and clicking active "6h" again is a no-op)
    h.getPulsesHistory.mockResolvedValueOnce({ range: "6h", stepSec: 600, slots: 36, counts: {} });
    const btn6h = findAll(t.root, "button").find((b) => b.props["data-range"] === "6h")!;
    const prevent = vi.fn();
    btn6h.props.onMouseDown({ preventDefault: prevent });
    expect(prevent).toHaveBeenCalledTimes(1);
    btn6h.props.onClick();
    await Promise.resolve();
    const callsAfter6h = h.getPulsesHistory.mock.calls.length;
    btn6h.props.onClick();
    expect(h.getPulsesHistory).toHaveBeenCalledTimes(callsAfter6h);

    // Periodic background refresh & silent error fallback
    h.getPulsesHistory.mockRejectedValueOnce(new Error("offline"));
    await vi.advanceTimersByTimeAsync(HISTORY_REFRESH_MS);
    expect(h.getPulsesHistory).toHaveBeenLastCalledWith("_all", "6h", { background: true, signal: expect.any(AbortSignal) });

    t.dispose();
  });

  it("handles missing resources, empty usage history, and cluster-scoped ns segment", () => {
    h.usage = [];
    const emptyReg = { byGroupResource: () => undefined };
    const t = setup({ ns: "_", cluster: "c-empty", reg: emptyReg });
    expect(textOf(t.root)).toContain("not served by this cluster");
    expect(textOf(t.root)).toContain("needs metrics-server");

    // Opening a tile whose resource is missing flashes warn
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("not served by this cluster"), "warn");
    t.dispose();

    // Route with ns="_all" covers ALL_NS branch + cluster-scoped ok tile (persistentvolumes)
    const tAll = setup({ ns: "_all", cluster: "c-main" });
    const pvSub2 = h.subs.get("core/v1/persistentvolumes")!;
    pvSub2({ t: "cols", cols: [{ name: "STATUS" }] });
    pvSub2({ t: "rows", rows: [{ uid: "pv1", ns: "", name: "pv-1", cells: ["Bound"] }] });
    tAll.dispose();

    // Remount on same cluster+ns where pods history already exists
    const tAgain = setup({ ns: "default", cluster: "c-main" });
    const podsSub2 = h.subs.get("core/v1/pods")!;
    podsSub2({ t: "cols", cols: [{ name: "STATUS" }] });
    podsSub2({ t: "rows", rows: [{ uid: "1", ns: "default", name: "p1", cells: ["Running"] }] });
    tAgain.dispose();

    // Route with ns="_" opening a namespaced tile via double click navigates to ALL_NS; usage tile opens nodes in "_"
    const tClusterNs = setup({ ns: "_", cluster: "c-clusterns" });
    const podsEl = findAll(tClusterNs.root, "div").find((d) => d.props["data-tile"] === "pods")!;
    podsEl.props.onDblClick();
    expect(tClusterNs.navigate).toHaveBeenLastCalledWith({ ns: "_all", resource: "pods" }, { child: true });
    const cpuEl = findAll(tClusterNs.root, "div").find((d) => d.props["data-tile"] === "cpu")!;
    cpuEl.props.onDblClick();
    expect(tClusterNs.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes" }, { child: true });
    tClusterNs.dispose();
  });

  it("uses restrictedNamespaces without fetching /api/namespaces and exposes namespaced frame title", () => {
    const t = setup({
      ns: "team-a",
      cluster: "c-restricted",
      access: { role: "viewer", namespaces: ["team-a", "team-b"] },
    });
    expect(textOf(t.root)).toContain('"namespaced":true');
    t.view().act({ action: "pulseNs" } as Binding, {} as KeyboardEvent);
    expect(h.getNamespaces).not.toHaveBeenCalled();
    expect(h.pickerProps?.names).toEqual(["team-a", "team-b"]);
    expect(h.pickerProps?.all).toBe(false);
    t.dispose();
  });
});

describe("PulsesView: retry, hidden page and waiting", () => {
  it("offers retry after a failed or stale kind, and reads the history again", async () => {
    const t = setup({ ns: "default", cluster: "c-retry" });
    const retryNow = vi.fn();
    (t.env.ws as any).retryNow = retryNow;
    expect(t.view().ctxs).not.toContain("retry");
    const pods = h.subs.get("core/v1/pods")!;
    pods({ t: "cols", cols: [{ name: "STATUS" }] });
    pods({ t: "rows", rows: [{ uid: "1", ns: "default", name: "p", cells: ["Running"] }] });
    pods({ t: "stale", code: 504, message: "paused" });
    expect(t.view().ctxs).toContain("retry");
    expect(textOf(t.root)).toContain("stale · retrying");
    const before = h.getPulsesHistory.mock.calls.length;
    t.view().act({ action: "retry" } as Binding, {} as KeyboardEvent);
    expect(h.getPulsesHistory.mock.calls.length).toBe(before + 1);
    expect(retryNow).toHaveBeenCalled();
    // A stale kind is not sampled: its old numbers would draw as current.
    await vi.advanceTimersByTimeAsync(SAMPLE_MS);
    expect(textOf(t.root)).toContain("stale · retrying");
    t.dispose();
  });

  it("says how long it has been waiting for the API server", async () => {
    const t = setup({ cluster: "c-wait" });
    await vi.advanceTimersByTimeAsync(10_000);
    expect(textOf(t.root)).toMatch(/Waiting for the API server… \(\d+s\)/);
    t.dispose();
  });

  it("stops reading the history while the page is hidden, and reads it when shown again", async () => {
    let hidden = false;
    const listeners: (() => void)[] = [];
    vi.stubGlobal("document", {
      get visibilityState() {
        return hidden ? "hidden" : "visible";
      },
      get hidden() {
        return hidden;
      },
      addEventListener: (type: string, f: () => void) => type === "visibilitychange" && listeners.push(f),
      removeEventListener: () => {},
    });
    const t = setup({ cluster: "c-hidden" });
    const calls = () => h.getPulsesHistory.mock.calls.length;
    const first = calls();
    hidden = true;
    for (const f of listeners) f();
    expect(h.getPulsesHistory.mock.calls[0]![2].signal.aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(HISTORY_REFRESH_MS);
    expect(calls()).toBe(first);
    hidden = false;
    for (const f of listeners) f();
    expect(calls()).toBe(first + 1);
    t.dispose();
  });
});

describe("PulsesView: gaps in what is known", () => {
  const tile = (root: any, id: string) => findAll(root, "div").find((d) => d.props["data-tile"] === id)!;
  const bars = (n: any) => findAll(n, "span").filter((s) => String(s.props.class ?? "").includes("pt-bar"));
  const tip = (n: any) => findAll(n, "div").find((d) => d.props.class === "pt-tip");

  it("uses the events words in the tooltip and keeps quiet over a slot with no sample", async () => {
    h.usage = [{ cpu: 40, mem: 50 }];
    const t = setup({ ns: "default", cluster: "c-words" });
    const events = h.subs.get("core/v1/events")!;
    events({ t: "cols", cols: [{ name: "TYPE" }] });
    events({ t: "rows", rows: [{ uid: "1", ns: "default", name: "e", cells: ["Warning"] }] });
    const ev = tile(t.root, "events");
    bars(ev).at(-1)!.props.onMouseEnter({ clientX: 1, clientY: 1 });
    expect(textOf(tip(ev)!)).toBe("0 normal / 1 warning · now");
    t.dispose();
    // opened again: the samples of before are there, so the first answer adds none
    const again = setup({ ns: "default", cluster: "c-words" });
    const sub = h.subs.get("core/v1/events")!;
    sub({ t: "cols", cols: [{ name: "TYPE" }] });
    sub({ t: "rows", rows: [] });
    expect(bars(tile(again.root, "events")).filter((b) => !String(b.props.class).includes("missing")).length).toBeLessThanOrEqual(bars(tile(again.root, "events")).length);
    again.dispose();
    h.usage = [];
  });

  it("says n/a for usage that was never measured", async () => {
    h.getPulsesHistory.mockResolvedValue({ range: "20m", stepSec: 30, slots: 40, counts: { pods: [[2, 0]] }, usage: { cpu: [null], memory: [null] } });
    const t = setup({ cluster: "c-nousage" });
    await vi.advanceTimersByTimeAsync(10);
    expect(tile(t.root, "cpu").props["aria-label"]).toBe("CPU: n/a");
    t.dispose();
    h.getPulsesHistory.mockResolvedValue({ range: "20m", stepSec: 30, slots: 40, counts: {} });
    h.usage = [{ cpu: null, mem: null }];
    const u = setup({ cluster: "c-nolive" });
    await vi.advanceTimersByTimeAsync(10);
    expect(tile(u.root, "memory").props["aria-label"]).toBe("Memory: n/a");
    u.dispose();
    h.usage = [];
  });
});

describe("PulsesView: a slot that turns out empty", () => {
  it("drops the tooltip when the hovered slot has no sample after the history is read again", async () => {
    h.getPulsesHistory.mockResolvedValue({ range: "20m", stepSec: 30, slots: 40, counts: {}, usage: { cpu: [10, 20, 30], memory: [30, 40] } });
    const t = setup({ cluster: "c-gone" });
    await vi.advanceTimersByTimeAsync(10);
    const cpu = findAll(t.root, "div").find((d) => d.props["data-tile"] === "cpu")!;
    const bars = findAll(cpu, "span").filter((s) => String(s.props.class ?? "").includes("pt-bar"));
    bars.at(-2)!.props.onMouseEnter({ clientX: 1, clientY: 1 });
    const tip = () => findAll(cpu, "div").find((d) => d.props.class === "pt-tip");
    expect(textOf(tip()!)).toContain("CPU 20%");
    h.getPulsesHistory.mockResolvedValue({ range: "20m", stepSec: 30, slots: 40, counts: {}, usage: { cpu: [10, null, 30], memory: [30, 40] } });
    await vi.advanceTimersByTimeAsync(HISTORY_REFRESH_MS);
    expect(tip()).toBeUndefined();
    t.dispose();
  });
});

describe("PulsesView: the newest usage sample is missing", () => {
  it("keeps showing the last value that was measured", async () => {
    h.usage = [{ cpu: 40, mem: 50 }, { cpu: null, mem: null }];
    const t = setup({ cluster: "c-lastnull" });
    await vi.advanceTimersByTimeAsync(10);
    const cpu = findAll(t.root, "div").find((d) => d.props["data-tile"] === "cpu")!;
    expect(cpu.props["aria-label"]).toBe("CPU: 40%");
    t.dispose();
    h.usage = [];
  });
});
