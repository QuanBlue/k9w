// Mounts the real OverviewView (src/test/renderer.ts) on a canned report: the keys move between
// blocks and rows, Enter and d go where the row says, and the report is read again while the
// page is visible only.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import { BINDINGS } from "../keys";
import { createRouter } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { REPORT } from "../test/overview";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import OverviewView from "./OverviewView";

const h = vi.hoisted(() => ({ reads: 0, report: null as unknown, pressed: [] as string[], requestImpl: null as ((path: string) => Promise<unknown>) | null }));
vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  request: async (path: string) => {
    if (path !== "/api/overview") throw new Error(path);
    h.reads++;
    if (h.requestImpl) return h.requestImpl(path);
    return h.report;
  },
}));
vi.mock("../components/Frame", () => ({
  Frame: (p: { title: unknown; children: unknown }) => [createNode("frame-title", ""), () => JSON.stringify(p.title), p.children],
  Banner: (p: { level: string; children: unknown }) => [createNode("banner", p.level), p.children],
}));
vi.mock("../pressKey", () => ({ pressKey: (k: string) => h.pressed.push(k) }));

const tick = () => vi.advanceTimersByTimeAsync(50);
const reg = {
  byGroupResource: (g: string, r: string) =>
    (({ "/pods": { urlName: "pods", namespaced: true }, "/nodes": { urlName: "nodes", namespaced: false }, "apps/deployments": { urlName: "deployments", namespaced: true } }) as Record<string, any>)[`${g}/${r}`],
};

let visibility = "visible";
let onVis: (() => void) | undefined;

function setup(opts: { url?: string; cluster?: string; savedCursor?: { ns: string; name: string }; regOverride?: typeof reg } = {}) {
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, opts.url ?? "/ns/_/overview");
  const start = router.route();
  const nav = vi.spyOn(router, "navigate");
  let view: ViewHandle | null = null;
  const cursors = new Map<string, { ns: string; name: string }>();
  if (opts.savedCursor) cursors.set(opts.url ?? "/ns/_/overview", opts.savedCursor);
  const flash = vi.fn();
  const back = vi.fn();
  const env = {
    router,
    reg: opts.regOverride ?? reg,
    me: { cluster: opts.cluster ?? "kind-dev" },
    back,
    flash,
    setView: (v: ViewHandle | null) => (view = v),
    rememberCursor: (p: string, ns: string, name: string) => cursors.set(p, { ns, name }),
    recallCursor: (p: string) => cursors.get(p),
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(OverviewView as any, { route: start });
        },
      }) as any,
    root,
  );
  const press = (key: string, shiftKey = false) => {
    const b = BINDINGS.find((x) => view!.ctxs.includes(x.ctx) && x.keys.includes(key)) as Binding;
    view!.act(b, { key, shiftKey } as KeyboardEvent);
  };
  return { root, nav, press, view: () => view!, cursors, flash, back, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.reads = 0;
  h.report = REPORT;
  h.pressed = [];
  h.requestImpl = null;
  visibility = "visible";
  vi.stubGlobal("document", {
    get visibilityState() {
      return visibility;
    },
    addEventListener: (t: string, f: () => void) => t === "visibilitychange" && (onVis = f),
    removeEventListener() {},
    querySelector: () => null,
  });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("overview view", () => {
  it("shows the four blocks and moves with 1-4, Tab and j/k", async () => {
    const t = setup();
    await tick();
    const text = textOf(t.root);
    for (const s of ["Needs attention", "Namespaces", "Cluster & nodes", "Warning events & changes", "shop/web-1", "CrashLoopBackOff", "3/3 ready, 1 cordoned", "scaled to 3"]) expect(text).toContain(s);
    expect(t.view().ctxs).toEqual(["global", "nav", "overview"]);
    // Enter on the first row of block 1: the pod's list, filtered to it, cursor on it, as a child view.
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods", filter: "web-1" }, { child: true });
    expect(t.cursors.get("/ns/shop/pods")).toEqual({ ns: "shop", name: "web-1" });
    // j: the cordoned node; d describes it.
    t.press("j");
    t.press("d");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes", name: "n2", view: "describe" }, { child: true });
    // 2: namespaces; Enter opens the pods of the namespace.
    t.press("2");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods" }, { child: true });
    // Tab: the cluster block; its Health row opens the diagnostic (!).
    t.press("Tab");
    t.press("G");
    t.press("Enter");
    expect(h.pressed).toEqual(["!"]);
    // Shift-Tab back to namespaces, Tab twice to events: Enter on the event group opens its object.
    t.press("Tab", true);
    t.press("4");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods", filter: "web-1" }, { child: true });
    // The cursor block and row are remembered for Esc back to the overview.
    expect(t.cursors.get("/ns/_/overview")).toEqual({ ns: "3", name: "e|BackOff" });
    t.dispose();
  });

  it("filters the block with the cursor; Esc clears the filter first", async () => {
    const t = setup();
    await tick();
    t.press("2");
    t.view().filter!.set("empty");
    await tick();
    expect(textOf(t.root)).not.toContain("1.5"); // the shop row's CPU is filtered out
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "empty", resource: "pods" }, { child: true });
    t.press("Escape");
    expect(t.view().filter!.value()).toBe("");
    t.dispose();
  });

  it("hides the cluster block of a user who may not read the nodes", async () => {
    h.report = { ...REPORT, limited: true, cluster: undefined };
    const t = setup();
    await tick();
    expect(textOf(t.root)).not.toContain("Cluster & nodes");
    expect(textOf(t.root)).toContain("counted over your namespaces only");
    t.press("3");
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("may not read the nodes"), "warn");
    t.dispose();
  });

  it("reads the report every 10 s while visible, not while hidden", async () => {
    const t = setup();
    await tick();
    expect(h.reads).toBe(1);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(h.reads).toBe(2);
    visibility = "hidden";
    onVis!();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(h.reads).toBe(2);
    visibility = "visible";
    onVis!();
    await tick();
    expect(h.reads).toBe(3);
    t.dispose();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(h.reads).toBe(3);
  });

  it("handles navigation keys, refresh, mouse clicks, notes, truncation, and error banners", async () => {
    h.report = { ...REPORT, notes: ["metrics-server missing"], attentionTruncated: true };
    const t = setup({ savedCursor: { ns: "2", name: "nodes" }, cluster: "", url: "/c/prod/ns/_/overview" });
    await tick();

    // Notes and truncation footer
    expect(textOf(t.root)).toContain("metrics-server missing");
    expect(textOf(t.root)).toContain("the lists are cut");

    // Enter on cluster nodes row navigates to nodes
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes" }, { child: true });

    // d on non-object row warns
    t.press("d");
    expect(t.flash).toHaveBeenLastCalledWith("d describes an object: pick a row of blocks 1 or 4", "warn");

    // Movement keys: k, g, PageDown, PageUp, r (refresh), Esc (back)
    t.press("1");
    t.press("PageDown");
    t.press("PageUp");
    t.press("k");
    t.press("g");
    // Open object with cluster route set -> remembers cursor with cluster prefix
    t.press("Enter");
    expect(t.cursors.get("/c/prod/ns/shop/pods")).toEqual({ ns: "shop", name: "web-1" });

    // Refresh key triggers manual refresh
    const before = h.reads;
    t.press("r");
    await tick();
    expect(h.reads).toBe(before + 1);
    expect(t.flash).toHaveBeenCalledWith("reading the overview again");

    // Escape with no filter calls env.back()
    t.press("Escape");
    expect(t.back).toHaveBeenCalledTimes(1);

    // Mouse interactions: title click + mousedown, row click + dblclick + mousedown
    const scrollIntoView = vi.fn();
    const grid = findAll(t.root, "div").find((d) => d.props.id === "main-grid")!;
    (grid as any).querySelector = () => ({ scrollIntoView });

    const titles = findAll(t.root, "div").filter((d) => d.props.class === "ov-title");
    const preventDefault = vi.fn();
    titles[0]!.props.onMouseDown({ preventDefault });
    titles[0]!.props.onClick();
    expect(preventDefault).toHaveBeenCalled();

    const rows = findAll(t.root, "div").filter((d) => typeof d.props.class === "string" && d.props.class.startsWith("ov-tr lv-"));
    const targetRow = rows.find((r) => String(r.props["data-key"] ?? "").includes("web-1"))!;
    targetRow.props.onMouseDown({ preventDefault });
    targetRow.props.onClick();
    targetRow.props.onDblClick();
    await tick();
    expect(scrollIntoView).toHaveBeenCalled();

    // Refresh failure while report already loaded -> warn banner
    h.requestImpl = () => Promise.reject(new Error("timeout"));
    t.press("r");
    await tick();
    expect(textOf(t.root)).toContain("could not read the overview again (timeout): showing the last one");

    t.dispose();
  });

  it("handles initial error, missing registry resources, empty blocks, hidden mount, busy guard, and stale unmount", async () => {
    // Initial error when report is null -> err banner
    h.requestImpl = () => Promise.reject(new Error("cluster unreachable"));
    const tErr = setup();
    await tick();
    expect(textOf(tErr.root)).toContain("cannot read the overview: cluster unreachable");
    // Actions on empty/null report do nothing
    tErr.press("j");
    tErr.press("Enter");
    tErr.dispose();

    // Empty registry -> missing nodes, pods, and unknown object kinds
    h.requestImpl = null;
    h.report = { ...REPORT, attention: [{ severity: "crit", kind: "Widget", namespace: "shop", name: "w1", reason: "Broken", message: "bad", since: REPORT.at }], events: [], changes: [] };
    const emptyReg = { byGroupResource: () => undefined };
    const tNoReg = setup({ regOverride: emptyReg });
    await tick();
    // Object list missing
    tNoReg.press("Enter");
    expect(tNoReg.flash).toHaveBeenLastCalledWith("k9w has no list of Widget objects", "warn");
    // Object describe missing
    tNoReg.press("d");
    expect(tNoReg.flash).toHaveBeenLastCalledWith("k9w has no view of Widget objects", "warn");
    // Namespace pods missing
    tNoReg.press("2");
    tNoReg.press("Enter");
    // Nodes missing
    tNoReg.press("3");
    tNoReg.press("Enter");
    expect(tNoReg.flash).toHaveBeenLastCalledWith("this cluster does not serve nodes", "warn");
    // Empty block 1 (attention: []) -> shows empty fallback; filter -> shows filter no-match fallback
    tNoReg.press("4");
    tNoReg.press("j");
    tNoReg.press("Enter");
    tNoReg.press("1");
    tNoReg.view().filter!.set("zzz");
    await tick();
    expect(textOf(tNoReg.root)).toContain("No row matches the filter.");
    tNoReg.dispose();

    h.report = { ...REPORT, attention: [] };
    const tEmpty = setup();
    await tick();
    expect(textOf(tEmpty.root)).toContain("Nothing needs attention.");
    const emptyTitle = findAll(tEmpty.root, "div").find((d) => d.props.class === "ov-title")!;
    emptyTitle.props.onClick();
    tEmpty.dispose();

    // Restored cursor on block 2 (cluster) when cluster is hidden -> shifts block away
    h.report = { ...REPORT, limited: true, cluster: undefined };
    const tHiddenBlock = setup({ savedCursor: { ns: "2", name: "nodes" } });
    await tick();
    expect(tHiddenBlock.view().filter!.label).not.toContain("cluster");
    tHiddenBlock.dispose();

    // Mounted while document is hidden -> does not start interval, busy guard skips concurrent refresh, unmount ignores stale resolve/reject
    visibility = "hidden";
    let resolvePending!: (v: unknown) => void;
    h.requestImpl = () => new Promise((r) => (resolvePending = r));
    const tBusy = setup();
    const readsAfterMount = h.reads;
    tBusy.press("r"); // busy === true -> skipped
    expect(h.reads).toBe(readsAfterMount);
    tBusy.dispose();
    resolvePending(REPORT); // !alive -> ignored
    await tick();

    let rejectPending!: (e: unknown) => void;
    h.requestImpl = () => new Promise((_, rej) => (rejectPending = rej));
    const tStaleErr = setup();
    tStaleErr.dispose();
    rejectPending(new Error("late"));
    await tick();
    expect(textOf(tStaleErr.root)).not.toContain("late");
  });
});
