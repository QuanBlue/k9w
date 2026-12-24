// Mounts the real OverviewView (src/test/renderer.ts) on a canned report: the summary's cards
// filter in place and open their details with Enter or 1-4 (child views of their own address), the keys move between cards and rows,
// Enter and d go where the row says, and the report is read again while the page is visible only.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import { BINDINGS } from "../keys";
import { createRouter } from "../router";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { fitRows } from "../overview";
import { REPORT } from "../test/overview";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import OverviewView from "./OverviewView";

const h = vi.hoisted(() => ({ reads: 0, report: null as unknown, pressed: [] as string[] }));
vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  request: async (path: string) => {
    if (path !== "/api/overview") throw new Error(path);
    h.reads++;
    if (h.report instanceof Error) throw h.report;
    return h.report;
  },
}));
// The frame shows its title as [name|scope|extra]; a banner as {level} and its text.
vi.mock("../components/Frame", () => ({
  Frame: (p: { title: { name: string; scope?: string; extra?: string }; children: unknown }) => [() => `[${p.title.name}|${p.title.scope}|${p.title.extra ?? ""}]`, p.children],
  Banner: (p: { level: string; children: unknown }) => [`{${p.level}}`, p.children],
}));
vi.mock("../pressKey", () => ({ pressKey: (k: string) => h.pressed.push(k) }));

const tick = () => vi.advanceTimersByTimeAsync(50);
const reg = {
  byGroupResource: (g: string, r: string) =>
    (({ "/pods": { urlName: "pods", namespaced: true }, "/nodes": { urlName: "nodes", namespaced: false }, "apps/deployments": { urlName: "deployments", namespaced: true } }) as Record<string, any>)[`${g}/${r}`],
};

let visibility = "visible";
let onVis: (() => void) | undefined;

function setup(opts: { path?: string; reg?: unknown; meCluster?: string; cursors?: [string, { ns: string; name: string }][]; mark?: unknown } = {}) {
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, opts.path ?? "/ns/_/overview");
  // Overview addresses move the router (the summary and its details are this view); others leave
  // it, which unmounts it in the app: here they are only recorded.
  const go = router.navigate.bind(router);
  const nav = vi.spyOn(router, "navigate").mockImplementation((r, o) => (r.resource === "overview" ? go(r, o) : undefined));
  let view: ViewHandle | null = null;
  const cursors = new Map<string, { ns: string; name: string }>(opts.cursors ?? []);
  const flash = vi.fn();
  const env = {
    router,
    reg: opts.reg ?? reg,
    me: { cluster: "meCluster" in opts ? opts.meCluster : "kind-dev" },
    back: vi.fn(),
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
          return createComponent(OverviewView as any, {
            get route() {
              return router.route();
            },
            cluster: opts.mark,
          });
        },
      }) as any,
    root,
  );
  const press = (key: string, shiftKey = false) => {
    const b = BINDINGS.find((x) => view!.ctxs.includes(x.ctx) && x.keys.includes(key)) as Binding;
    view!.act(b, { key, shiftKey } as KeyboardEvent);
  };
  const act = (action: string, e: Partial<KeyboardEvent> = {}) => view!.act({ action } as Binding, e as KeyboardEvent);
  return { root, nav, press, act, view: () => view!, cursors, flash, dispose, router, back: env.back as ReturnType<typeof vi.fn> };
}

/** The row nodes (cards and details) by their key. */
const rowsOf = (root: Node) => findAll(root, "div").filter((d) => d.props["data-key"] !== undefined);
const rowNode = (root: Node, key: string) => rowsOf(root).find((d) => d.props["data-key"] === key)!;
const ev = () => ({ preventDefault: vi.fn(), stopPropagation: vi.fn() });
const grid = (root: Node) => findAll(root, "div").find((d) => d.props.id === "main-grid")!;

beforeEach(() => {
  vi.useFakeTimers();
  h.reads = 0;
  h.report = REPORT;
  h.pressed = [];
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
  it("opens on the summary: the cards, no long list; Tab moves the focus, Enter opens the card", async () => {
    const t = setup();
    await tick();
    const text = textOf(t.root);
    for (const s of ["Needs attention", "Namespaces", "Cluster & nodes", "Warning events & changes", "shop/web-1", "CrashLoopBackOff", "3/3 ready, 1 cordoned", "2 Warning events in 1 reason, 1 changed workload"]) expect(text).toContain(s);
    expect(text).not.toContain("scaled to 3"); // the changes are listed in the detail only
    expect(t.view().ctxs).toEqual(["global", "nav", "overview"]);
    expect(t.view().filter).toBeUndefined();
    t.press("Tab");
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("2");
    t.press("j");
    t.press("k");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "namespaces" }, { child: true });
    // The card is remembered for the way back.
    expect(t.cursors.get("/ns/_/overview")).toEqual({ ns: "1", name: "" });
    expect(t.router.route().name).toBe("namespaces");
    expect(textOf(t.root)).toContain("empty");
    t.dispose();
  });

  it("opens a detail with 1-4; there the rows act, and 1-4 and Tab switch details in place", async () => {
    const t = setup();
    await tick();
    t.press("1");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention" }, { child: true });
    await tick();
    // Enter on the first row: the pod's list, filtered to it, cursor on it, as a child view.
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods", filter: "web-1" }, { child: true });
    expect(t.cursors.get("/ns/shop/pods")).toEqual({ ns: "shop", name: "web-1" });
    // j: the cordoned node; d describes it.
    t.press("j");
    t.press("d");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes", name: "n2", view: "describe" }, { child: true });
    // 2: namespaces in place; Enter opens the pods of the namespace.
    t.press("2");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "namespaces" }, { replace: true });
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods" }, { child: true });
    // Tab: the cluster. Its facts (Nodes, CPU, Health) never take the cursor: it sits on a node,
    // and a double click on Health still opens the diagnostic (!).
    t.press("Tab");
    t.press("g");
    expect(rowNode(t.root, "health").props["aria-selected"]).toBe(false);
    expect(rowNode(t.root, "nodes").props["aria-selected"]).toBe(false);
    rowNode(t.root, "health").props.onDblClick();
    expect(h.pressed).toEqual(["!"]);
    // 4: the events; Enter on the event group opens its object, and the row is remembered.
    t.press("4");
    await tick();
    expect(textOf(t.root)).toContain("scaled to 3");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods", filter: "web-1" }, { child: true });
    expect(t.cursors.get("/ns/_/overview/events")).toEqual({ ns: "3", name: "e|BackOff" });
    // Esc without a filter: back (to the summary).
    t.press("Escape");
    expect(t.back).toHaveBeenCalled();
    t.dispose();
  });

  it("c filters Needs attention in place on the summary; Enter opens it with that preset", async () => {
    const t = setup();
    await tick();
    t.press("Tab"); // another card focused: c brings the focus back
    t.press("c");
    expect(t.nav).not.toHaveBeenCalled(); // in place: the address stays
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("1");
    await tick();
    expect(textOf(t.root)).toContain("/reason CrashLoopBackOff&gt;");
    expect(textOf(t.root)).not.toContain("n2Cordoned"); // the cordoned node's row is filtered out
    // Esc clears the card's filter first, without going back.
    t.press("Escape");
    await tick();
    expect(t.back).not.toHaveBeenCalled();
    expect(textOf(t.root)).not.toContain("/reason");
    t.press("c");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention", only: "CrashLoopBackOff" }, { child: true });
    await tick();
    expect(textOf(t.root)).not.toContain("n2");
    t.press("c");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention", only: "Cordoned" }, { replace: true });
    t.press("c");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention" }, { replace: true });
    t.dispose();
  });

  it("filters a detail; Esc clears the filter first", async () => {
    const t = setup();
    await tick();
    t.press("2");
    await tick();
    t.view().filter!.set("empty");
    await tick();
    // Inside an open card the filter key has nothing to warn about.
    t.flash.mockClear();
    t.act("filter");
    expect(t.flash).not.toHaveBeenCalled();
    expect(textOf(t.root)).not.toContain("1.5"); // the shop row's CPU is filtered out
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "empty", resource: "pods" }, { child: true });
    t.press("Escape");
    expect(t.view().filter!.value()).toBe("");
    expect(t.back).not.toHaveBeenCalled();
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
});

describe("overview view: the rest of the page", () => {
  it("shows the frame title, the read errors as inline problem/stale states, and reads again on r", async () => {
    h.report = new Error("boom");
    const t = setup({ meCluster: undefined });
    expect(textOf(t.root)).toContain("[Overview|default|]");
    await tick();
    expect(textOf(t.root)).toContain("cannot read the overview: boom");
    expect(textOf(t.root)).toContain("Retry");
    expect(textOf(t.root)).not.toContain("Reading the cluster");
    h.report = { ...REPORT, limited: true };
    t.act("ovRefresh");
    expect(t.flash).toHaveBeenLastCalledWith("reading the overview again");
    await tick();
    expect(textOf(t.root)).toContain("[Overview|default|your namespaces]");
    expect(textOf(t.root)).not.toContain("cannot read the overview");
    h.report = new Error("again");
    t.act("ovRefresh");
    await tick();
    expect(textOf(t.root)).toContain("stale · retrying");
    expect(textOf(t.root)).toContain("cannot read the overview: again");
    expect(textOf(t.root)).toContain("Needs attention"); // the last report stays
    t.dispose();
  });

  it("says it is reading before the first report", () => {
    const t = setup();
    expect(textOf(t.root)).toContain("Reading the cluster…");
    t.dispose();
  });

  it("says the API server is slow when the first report takes long", async () => {
    h.report = new Promise(() => {});
    const t = setup();
    await vi.advanceTimersByTimeAsync(5000);
    expect(textOf(t.root)).toContain("Waiting for the API server… (5s)");
    t.dispose();
  });

  it("does not read twice at once, and drops a read that ends after the page closed", async () => {
    let resolve!: (r: unknown) => void;
    h.report = new Promise((r) => (resolve = r));
    const t = setup();
    t.act("ovRefresh"); // still reading: no second request
    expect(h.reads).toBe(1);
    resolve(REPORT);
    await tick();
    expect(textOf(t.root)).toContain("Needs attention");
    h.report = new Promise((r) => (resolve = r));
    t.act("ovRefresh");
    expect(h.reads).toBe(2);
    t.dispose();
    resolve({ ...REPORT, attention: [] });
    await tick();
    expect(textOf(t.root)).not.toContain("Reading");

    let reject!: (e: unknown) => void;
    h.report = new Promise((_, r) => (reject = r));
    const t2 = setup();
    t2.dispose();
    reject(new Error("late"));
    await tick();
    expect(textOf(t2.root)).not.toContain("late");
  });

  it("a tile, a card and a card's row open the detail; the mouse does not take the focus", async () => {
    const t = setup();
    await tick();
    const tile = findAll(t.root, "li").find((l) => l.props["data-kpi"] === "failing")!;
    // A click on a tile focuses its card with its preset, in place; a double click opens the detail.
    tile.props.onClick();
    expect(t.nav).not.toHaveBeenCalled();
    await tick();
    expect(textOf(t.root)).toContain("/failing pods");
    t.press("Escape");
    tile.props.onDblClick();
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention", only: "failing" }, { child: true });
    t.router.navigate({ ns: "_", resource: "overview" });
    await tick();

    const card = findAll(t.root, "section").find((s) => s.props["data-block"] === "cluster")!;
    const md = ev();
    card.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    card.props.onClick();
    expect(t.nav).not.toHaveBeenCalledWith(expect.objectContaining({ name: "cluster" }), expect.anything());
    card.props.onDblClick({ target: { closest: () => null } });
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "cluster" }, { child: true });
    t.router.navigate({ ns: "_", resource: "overview" });
    await tick();

    // A row of the namespaces card: the detail opens on it, the card's own click is not run.
    const row = rowNode(t.root, "empty");
    const rmd = ev();
    row.props.onMouseDown(rmd);
    expect(rmd.preventDefault).toHaveBeenCalled();
    const e = ev();
    row.props.onClick(e);
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(t.nav).not.toHaveBeenCalledWith(expect.objectContaining({ name: "namespaces" }), expect.anything());
    row.props.onDblClick(e);
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "namespaces" }, { child: true });
    await tick();
    expect(rowNode(t.root, "empty").props["aria-selected"]).toBe(true);
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "empty", resource: "pods" }, { child: true });
    t.dispose();
  });

  it("starts on a remembered detail row of a remote cluster; nothing to act on before the report", async () => {
    const t = setup({ path: "/c/lab/ns/_/overview/namespaces", cursors: [["/c/lab/ns/_/overview/namespaces", { ns: "1", name: "empty" }]] });
    t.act("select");
    t.act("down");
    expect(t.nav).not.toHaveBeenCalled();
    await tick();
    expect(rowNode(t.root, "empty").props["aria-selected"]).toBe(true);
    expect(rowNode(t.root, "shop").props["aria-selected"]).toBe(false);
    // 1 in place, Enter: the list's cursor memory is that of the remote cluster's address.
    t.press("1");
    expect(t.nav).toHaveBeenLastCalledWith({ cluster: "lab", ns: "_", resource: "overview", name: "attention" }, { replace: true });
    await tick();
    t.press("Enter");
    expect(t.cursors.get("/c/lab/ns/shop/pods")).toEqual({ ns: "shop", name: "web-1" });
    t.dispose();

    // A detail without a remembered row starts on its first one.
    const t2 = setup({ path: "/ns/_/overview/namespaces", cursors: [["/ns/_/overview/namespaces", { ns: "1", name: "" }]] });
    await tick();
    expect(rowNode(t2.root, "shop").props["aria-selected"]).toBe(true);
    t2.dispose();
  });

  it("moves between cards and rows with g G, the page keys and Shift-Tab; d asks for a card first", async () => {
    const t = setup();
    await tick();
    const active = () => t.view().numHints!.find((x) => x.active)!.key;
    t.act("bottom");
    expect(active()).toBe("4");
    t.act("top");
    expect(active()).toBe("1");
    t.act("up");
    expect(active()).toBe("4");
    t.act("pageDown");
    expect(active()).toBe("1");
    t.act("ovNext", { shiftKey: true });
    expect(active()).toBe("4");
    t.act("describe");
    expect(t.flash).toHaveBeenLastCalledWith("d describes a row: open a card first (Enter)", "warn");
    t.act("filter");
    expect(t.flash).toHaveBeenLastCalledWith("open a card first (Enter or 1-4) to filter it", "warn");

    t.press("1");
    await tick();
    const scrollIntoView = vi.fn();
    (grid(t.root) as any).querySelector = vi.fn(() => ({ scrollIntoView })) as any;
    const sel = () => rowsOf(t.root).find((r) => r.props["aria-selected"] === true)!.props["data-key"];
    const first = sel();
    t.act("bottom");
    const last = sel();
    expect(last).not.toBe(first);
    await Promise.resolve();
    expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    t.act("top");
    expect(sel()).toBe(first);
    t.act("pageDown");
    expect(sel()).toBe(last);
    t.act("pageUp");
    expect(sel()).toBe(first);
    (grid(t.root) as any).querySelector = vi.fn(() => null);
    t.act("down");
    await Promise.resolve();
    // Shift-Tab in a detail: the previous detail, in place; Tab: the next.
    t.act("ovNext", { shiftKey: true });
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "events" }, { replace: true });
    t.act("ovNext");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention" }, { replace: true });
    // A chip of the detail sets the preset.
    await tick();
    findAll(t.root, "button").find((b) => b.props["data-reason"] === "Cordoned")!.props.onClick(ev());
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention", only: "Cordoned" }, { replace: true });
    await tick();
    expect(textOf(t.root)).toContain("/reason Cordoned");
    // d on a row that is no object (a namespace).
    t.press("2");
    await tick();
    t.act("describe");
    expect(t.flash).toHaveBeenLastCalledWith("d describes an object: pick a row of Needs attention or Warning events & changes", "warn");
    // The filter of a detail reads "" once the page is back on the summary.
    const f = t.view().filter!;
    f.set("zzz");
    await tick();
    expect(textOf(t.root)).toContain("No row matches the filter.");
    t.router.navigate({ ns: "_", resource: "overview" });
    expect(f.value()).toBe("");
    t.dispose();
  });

  it("c with no reasons shows every reason", async () => {
    h.report = { ...REPORT, attention: [] };
    const t = setup();
    await tick();
    t.act("ovReason");
    expect(t.flash).toHaveBeenLastCalledWith("needs attention: every reason");
    // On the summary the reason is applied in place: no navigation.
    expect(t.nav).not.toHaveBeenCalled();
    t.dispose();
  });

  it("says when the cluster serves no list or view for a row", async () => {
    const t = setup({ reg: { byGroupResource: () => undefined } });
    await tick();
    t.press("1");
    await tick();
    t.press("Enter");
    expect(t.flash).toHaveBeenLastCalledWith("k9w has no list of Pod objects", "warn");
    t.press("d");
    expect(t.flash).toHaveBeenLastCalledWith("k9w has no view of Pod objects", "warn");
    t.press("2");
    await tick();
    const calls = t.flash.mock.calls.length;
    t.press("Enter"); // no pods resource: nothing happens
    expect(t.flash.mock.calls.length).toBe(calls);
    t.press("3");
    await tick();
    rowNode(t.root, "nodes").props.onDblClick();
    expect(t.flash).toHaveBeenLastCalledWith("this cluster does not serve nodes", "warn");
    expect(t.nav).not.toHaveBeenCalledWith(expect.objectContaining({ resource: "nodes" }), expect.anything());
    t.dispose();
  });

  it("moves the focus off a remembered card that is hidden", async () => {
    h.report = { ...REPORT, cluster: undefined };
    const t = setup({ cursors: [["/ns/_/overview", { ns: "2", name: "" }]] });
    await tick();
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("4");
    t.dispose();
  });

  it("fits a card's rows to its height, with a line for the note", async () => {
    const observers: { cb: () => void; el: any }[] = [];
    vi.stubGlobal(
      "ResizeObserver",
      class {
        o: { cb: () => void; el: any };
        constructor(cb: () => void) {
          this.o = { cb, el: null };
          observers.push(this.o);
        }
        observe(el: unknown) {
          this.o.el = el;
        }
        disconnect() {}
      },
    );
    let rowH = "";
    vi.stubGlobal("getComputedStyle", () => ({ getPropertyValue: () => rowH }));
    const names = ["a", "b", "c", "d", "e", "f"];
    h.report = { ...REPORT, namespaces: names.map((name) => ({ name, pods: 1, failing: 0, workloads: 1 })) };
    const t = setup();
    await tick();
    expect(textOf(t.root)).toContain("no metrics: CPU and MEM hidden");
    // 3 lines of 18 px (no --row-h): one goes to the note, one to the header, one to "+N more".
    for (const o of observers) {
      o.el.clientHeight = 54;
      o.cb();
    }
    const nsCard = findAll(t.root, "section").find((s) => s.props["data-block"] === "namespaces")!;
    const want = fitRows(6, 2, 5);
    expect(rowsOf(nsCard)).toHaveLength(want.shown);
    expect(textOf(nsCard)).toContain(`+${want.more} more`);
    // With --row-h set: 54 / 27 = 2 lines.
    rowH = "27px";
    for (const o of observers) o.cb();
    expect(textOf(nsCard)).toContain(`+${fitRows(6, 1, 5).more} more`);
    t.dispose();
  });

  it("draws the last hour, the pods by phase, the counts in words; heading and plain rows do nothing", async () => {
    const event = REPORT.events[0]!;
    const change = REPORT.changes[0]!;
    h.report = {
      ...REPORT,
      events: [{ ...event, count: 1 }],
      changes: [change, { ...change, name: "api" }],
      warningTimeline: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1],
      pods: { total: 4, running: 2, pending: 1, failed: 0, succeeded: 0, crashLoop: 1, unknown: 0 },
      namespaces: [],
      attentionTruncated: true,
      notes: ["metrics-server is not installed"],
    };
    const t = setup({ mark: { label: "LAB" } });
    await tick();
    let text = textOf(t.root);
    expect(text).toContain("1 Warning event in 1 reason, 2 changed workloads in the last hour");
    expect(text).toContain("Warnings");
    expect(text).toContain("No namespace to show.");
    expect(text).toContain("LAB");
    expect(text).toContain(" · metrics-server is not installed");
    expect(text).toContain("the lists are cut");

    t.press("3");
    await tick();
    text = textOf(t.root);
    expect(text).toContain("Running 2");
    expect(text).toContain("CrashLoop 1");
    expect(text).toContain("LAB");
    // The version row has no target: a click or a double click does nothing.
    const version = rowNode(t.root, "version");
    version.props.onClick(ev());
    version.props.onDblClick();
    expect(version.props["aria-selected"]).toBe(false);
    const nav = t.nav.mock.calls.length;

    t.press("4");
    await tick();
    const head = rowNode(t.root, "h-events");
    expect(head.props.role).toBe("presentation");
    expect(head.props["aria-selected"]).toBeUndefined();
    head.props.onClick(ev());
    head.props.onDblClick();
    expect(t.nav.mock.calls.length).toBe(nav + 1); // only the 4
    // A double click on a row opens it.
    const target = rowsOf(t.root).find((r) => r.props.role === "row" && r.props["data-key"] !== "h-changes" && String(r.props["data-key"]).startsWith("c|"))!;
    target.props.onClick(ev());
    expect(target.props["aria-selected"]).toBe(true);
    target.props.onDblClick();
    expect(t.nav).toHaveBeenLastCalledWith(expect.objectContaining({ ns: "shop", resource: "deployments" }), { child: true });
    t.dispose();

    h.report = { ...REPORT, events: [event, { ...event, reason: "Failed" }] };
    const t2 = setup();
    await tick();
    expect(textOf(t2.root)).toContain("4 Warning events in 2 reasons, 1 changed workload");
    t2.press("2");
    await tick();
    t2.dispose();
  });

  it("says a namespaces detail is empty", async () => {
    h.report = { ...REPORT, namespaces: [] };
    const t = setup({ path: "/ns/_/overview/namespaces" });
    await tick();
    expect(textOf(t.root)).toContain("No namespace to show.");
    t.dispose();
  });
});

describe("overview view: card rows and detail notes", () => {
  it("a row of each card opens its detail on that row; the cluster's nodes row opens the nodes", async () => {
    // The events card shows no rows until it is measured: give every card room.
    const observers: { cb: () => void; el: any }[] = [];
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(private cb: () => void) {}
        observe(el: any) {
          observers.push({ cb: this.cb, el });
        }
        disconnect() {}
      },
    );
    vi.stubGlobal("getComputedStyle", () => ({ getPropertyValue: () => "" }));
    const t = setup();
    await tick();
    const openFrom = async (block: string, pick: (card: Node) => Node, name: string) => {
      t.router.navigate({ ns: "_", resource: "overview" });
      await tick();
      for (const o of observers) {
        o.el.clientHeight = 500;
        o.cb();
      }
      const card = findAll(t.root, "section").find((s) => s.props["data-block"] === block)!;
      const target = pick(card);
      const before = t.nav.mock.calls.length;
      target.props.onClick(ev());
      // A click only focuses; a double click (or Enter) opens the detail.
      expect(t.nav.mock.calls.length).toBe(before);
      if (target.props.onDblClick) target.props.onDblClick({ ...ev(), target: { closest: () => null } });
      else card.props.onDblClick({ target: { closest: () => null } });
      expect(t.nav).toHaveBeenLastCalledWith(expect.objectContaining({ name }), { child: true });
      await tick();
    };
    // Needs attention: a reason chip of the card, then a row.
    await openFrom("attention", (c) => findAll(c, "button").find((b) => b.props["data-reason"] === "Cordoned")!, "attention");
    expect(t.router.route().only).toBe("Cordoned");
    await openFrom("attention", (c) => rowsOf(c).find((r) => r.props.role === "row")!, "attention");
    // The cluster card: the nodes row opens the detail but takes no cursor (a fact); a double
    // click on it there opens the nodes.
    await openFrom("cluster", (c) => rowsOf(c).find((r) => r.props["data-key"] === "nodes")!, "cluster");
    expect(rowNode(t.root, "nodes").props["aria-selected"]).toBe(false);
    rowNode(t.root, "nodes").props.onDblClick();
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes" }, { child: true });
    // The events card: a row.
    await openFrom("events", (c) => rowsOf(c).find((r) => r.props.role === "row")!, "events");
    t.dispose();
  });

  it("a detail says when the nodes may not be read, and shows the block's note", async () => {
    h.report = { ...REPORT, cluster: undefined };
    const t = setup({ path: "/ns/_/overview/cluster" });
    await tick();
    expect(textOf(t.root)).toContain("You may not read the nodes of this cluster.");
    t.dispose();

    h.report = { ...REPORT, namespaces: [{ name: "a", pods: 1, failing: 0, workloads: 1 }] };
    const t2 = setup({ path: "/ns/_/overview/namespaces" });
    await tick();
    expect(textOf(t2.root)).toContain("no metrics: CPU and MEM hidden");
    t2.dispose();
  });
});

describe("overview view: hidden at mount", () => {
  it("does not start the timer while the tab is hidden, and starts it when shown", async () => {
    visibility = "hidden";
    const t = setup();
    await tick();
    expect(h.reads).toBe(1);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.reads).toBe(1);
    visibility = "visible";
    onVis!();
    await tick();
    expect(h.reads).toBe(2);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(h.reads).toBe(3);
    t.dispose();
  });
});
