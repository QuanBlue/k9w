import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import { clearHistories, SAMPLE_MS, TILES } from "../pulses";
import type { Route } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { PulsesView } from "./PulsesView";

const h = vi.hoisted(() => ({
  getNamespaces: vi.fn(),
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

function setup(opts: { ns?: string; cluster?: string; reg?: { byGroupResource: (group: string, resource: string) => unknown }; recalled?: { ns: string; name: string } } = {}) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const back = vi.fn();
  const navigate = vi.fn();
  const rememberCursor = vi.fn();
  const recallCursor = vi.fn(() => opts.recalled);
  const env = {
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
  h.getNamespaces.mockReset();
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
  it("renders tiles, updates from ws subscriptions and usage history, samples periodically, and handles navigation & ns picker", async () => {
    h.usage = [{ cpu: 45, mem: 60 }];
    const t = setup({ ns: "default", cluster: "c-main", recalled: { ns: "", name: "1" } });
    expect(h.focusGrid).toHaveBeenCalled();

    // Trigger ResizeObserver
    const grid = findAll(t.root, "div").find((d) => d.props.id === "main-grid")!;
    (grid as any).clientWidth = 800;
    h.roCb!();

    // Usage tiles show percentages
    expect(textOf(t.root)).toContain("45%");
    expect(textOf(t.root)).toContain("60%");

    // Feed ws frames to pods (ok with good+bad), events (ok with 0 rows -> total === 0), deployments (noaccess), services (error with msg), jobs (error without msg)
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

    // pulseJump valid & out-of-range
    t.view().act({ action: "pulseJump" } as Binding, { key: "0" } as KeyboardEvent);
    t.view().act({ action: "pulseJump" } as Binding, { key: "99" } as KeyboardEvent);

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

    // Route with ns="_all" covers ALL_NS branch + cluster-scoped ok tile (persistentvolumes) + pre-existing history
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

    // Route with ns="_" opening a namespaced tile navigates to ALL_NS; opening a cluster-scoped tile navigates to "_"
    const tClusterNs = setup({ ns: "_", cluster: "c-clusterns" });
    const podIdx = TILES.findIndex((x) => !("usage" in x.src) && x.src.resource === "pods");
    const usageIdx = TILES.findIndex((x) => "usage" in x.src);
    tClusterNs.view().act({ action: "pulseJump" } as Binding, { key: String(podIdx) } as KeyboardEvent);
    expect(tClusterNs.navigate).toHaveBeenLastCalledWith({ ns: "_all", resource: "pods" }, { child: true });
    tClusterNs.view().act({ action: "pulseJump" } as Binding, { key: String(usageIdx) } as KeyboardEvent);
    expect(tClusterNs.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes" }, { child: true });
    tClusterNs.dispose();
  });
});
