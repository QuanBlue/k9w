import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { EMPTY_OPTS, type ProjectionResult, type ReportParams, type SizingOpts } from "../sizing";
import { OptionsDialog, ProjectionPage, SizingBar, type MetaItem, type ProjectionApi } from "./SizingParts";

const h = vi.hoisted(() => ({
  getProjection: vi.fn(),
  modalCancel: null as null | (() => void),
  title: null as any,
}));

vi.mock("../sizing", async (orig) => ({ ...(await orig<typeof import("../sizing")>()), getProjection: (...a: unknown[]) => h.getProjection(...a) }));

vi.mock("../components/Dialogs", () => ({
  Modal: (p: { onCancel: () => void; foot: unknown; children: unknown }) => {
    h.modalCancel = p.onCancel;
    void p.foot;
    return p.children;
  },
}));
vi.mock("../components/MenuBox", () => ({ Hints: () => null }));
vi.mock("../components/Frame", () => ({
  Frame: (p: { title: unknown; children: unknown }) => {
    h.title = p.title;
    return p.children;
  },
  Banner: (p: { children: unknown }) => p.children,
}));

const params: ReportParams = { headroomPercent: 25, horizonDays: 120, pvcStepGiB: 5, pvcStepLargeGiB: 10, pvcStepAboveGiB: 50, targetUtilisationPercent: 65 };
const GI = 2 ** 30;
const measures = (k: number) => ({ cpuRequest: 4000 * k, cpuP95: 1000 * k, cpuSuggested: 2000 * k, memRequest: 8 * GI * k, memP95: 2 * GI * k, memSuggested: 4 * GI * k, pvcBefore: 100 * GI * k, pvcAfter: 60 * GI * k });
const need = { byCpu: 2, byMem: 3, nodes: 3, limit: "mem" };
const result: ProjectionResult = {
  cluster: "c1",
  total: measures(1),
  params,
  rows: [{ label: "Q1", users: 200, factor: 2, totals: measures(2), perUser: { cpuMilli: 20, memMiB: 41, pvcGiB: 0.6 }, workersSuggested: need, workersP95: { ...need, nodes: 2 } }],
};

// The dialog selects the text of its first field: the nodes of the test renderer have no select().
const selects: unknown[] = [];
beforeAll(() => {
  Object.defineProperty(Object.prototype, "select", {
    configurable: true,
    value() {
      selects.push(this);
    },
  });
});
afterAll(() => {
  delete (Object.prototype as any).select;
});

const inputs = (root: Node) => findAll(root, "input");
const byLabel = (root: Node, label: string) => inputs(root).find((n) => n.props["aria-label"] === label)!;
const plain = (n: Node) => textOf(n).replace(/&lt;/g, "<").replace(/&gt;/g, ">").trim();
const buttons = (root: Node, text: string) => findAll(root, "button").filter((b) => plain(b) === text || b.props["aria-label"] === text);
const type = (n: Node, v: string) => n.props.onInput({ currentTarget: { value: v } });

describe("OptionsDialog", () => {
  function open(opts: SizingOpts, p?: ReportParams) {
    const onApply = vi.fn();
    const onCancel = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(OptionsDialog as any, { opts, params: p, onApply, onCancel }) as any, root);
    return { root, onApply, onCancel, dispose };
  }
  beforeEach(() => {
    selects.length = 0;
  });

  it("shows the defaults of the administrator as hints, and puts the cursor in the first field", () => {
    const d = open({ ...EMPTY_OPTS, vcpu: "8", ramGiB: "32" }, params);
    const fields = inputs(d.root);
    expect(fields.map((f) => f.props.placeholder)).toEqual(["25", "120", "65", "none", "none"]);
    expect(fields.map((f) => f.props.value)).toEqual(["", "", "", "8", "32"]);
    expect(selects).toEqual([fields[0]]);
    d.dispose();
    const plain = open(EMPTY_OPTS);
    expect(inputs(plain.root).map((f) => f.props.placeholder)).toEqual(["20", "90", "70", "none", "none"]);
    plain.dispose();
  });

  it("applies what was typed, trimmed, and says what is wrong instead of applying it", () => {
    const d = open(EMPTY_OPTS);
    const [headroom, horizon, target, vcpu, ram] = inputs(d.root) as [Node, Node, Node, Node, Node];
    const form = findAll(d.root, "form")[0]!;
    const submit = () => {
      const preventDefault = vi.fn();
      form.props.onSubmit({ preventDefault });
      expect(preventDefault).toHaveBeenCalled();
    };
    type(headroom, " 30 ");
    type(horizon, "180");
    type(target, "75");
    type(vcpu, "8");
    // the machine size needs both fields
    expect(textOf(d.root)).toContain("machine size: give both the vCPU and the RAM (GiB), or neither");
    expect(findAll(d.root, "button")[0]!.props.disabled).toBe(true);
    submit();
    expect(d.onApply).not.toHaveBeenCalled();
    type(ram, "32");
    expect(textOf(d.root)).not.toContain("machine size: give both");
    expect(findAll(d.root, "button")[0]!.props.disabled).toBe(false);
    submit();
    expect(d.onApply).toHaveBeenCalledWith({ headroom: "30", horizon: "180", target: "75", vcpu: "8", ramGiB: "32" });
    type(headroom, "abc");
    expect(textOf(d.root)).toContain("headroom: a number");
    d.dispose();
  });

  it("clears the fields with Defaults and leaves with Cancel or the Modal's own way out", () => {
    const d = open({ headroom: "30", horizon: "180", vcpu: "8", ramGiB: "32", target: "75" });
    buttons(d.root, "<Defaults>")[0]!.props.onClick();
    expect(inputs(d.root).map((f) => f.props.value)).toEqual(["", "", "", "", ""]);
    buttons(d.root, "<Cancel>")[0]!.props.onClick();
    expect(d.onCancel).toHaveBeenCalledTimes(1);
    h.modalCancel!();
    expect(d.onCancel).toHaveBeenCalledTimes(2);
    d.dispose();
  });
});

describe("ProjectionPage", () => {
  const store = new Map<string, string>();
  const KEY = "k9w.sizing.projection";
  const saved = () => JSON.parse(store.get(KEY) ?? "{}");

  function open(over: { cluster?: string; ns?: string; period?: string; opts?: SizingOpts; meta?: readonly MetaItem[]; tabs?: readonly { id: string; title: string }[]; activeTab?: string; onTab?: (id: string) => void } = {}) {
    const [period, setPeriod] = createSignal(over.period ?? "7d");
    const [opts, setOpts] = createSignal(over.opts ?? EMPTY_OPTS);
    const onResult = vi.fn();
    const onExport = vi.fn();
    let api!: ProjectionApi;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ProjectionPage as any, {
          cluster: over.cluster ?? "c1",
          ns: over.ns ?? "shop",
          get period() {
            return period() as any;
          },
          get opts() {
            return opts();
          },
          scope: "shop",
          title: "Right-sizing",
          meta: over.meta ?? [
            { label: "period", value: "7d" },
            { label: "headroom", value: "20%" },
          ],
          tabs: over.tabs,
          activeTab: over.activeTab,
          onTab: over.onTab,
          onExport,
          api: (a: ProjectionApi) => (api = a),
          onResult,
        }) as any,
      root,
    );
    const grid = () => findAll(root, "div").find((n) => n.props.id === "main-grid")!;
    return { root, onResult, onExport, api: () => api, dispose, setPeriod, setOpts, grid };
  }
  const wait = (ms = 600) => vi.advanceTimersByTimeAsync(ms);

  beforeEach(() => {
    vi.useFakeTimers();
    store.clear();
    vi.stubGlobal("localStorage", { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) });
    h.getProjection.mockReset().mockResolvedValue(result);
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("starts empty: four rows of targets, no numbers, nothing asked while no users are typed", async () => {
    const p = open();
    expect(h.title).toEqual({ name: "Right-sizing", scope: "shop" });
    const metaEl = findAll(p.root, "div").find((n) => n.props.class === "rs-meta")!;
    expect(textOf(metaEl)).toBe("period 7d · headroom 20%");
    expect(findAll(metaEl, "span").filter((n) => n.props.class === "rs-meta-k").map(textOf)).toEqual(["period", "headroom"]);
    expect(findAll(metaEl, "span").filter((n) => n.props.class === "rs-meta-v").map(textOf)).toEqual(["7d", "20%"]);
    const expBtn = buttons(p.root, "export (x)")[0]!;
    expect(expBtn.props.tabindex).toBe("-1");
    expect(expBtn.props.class).toContain("adm-tb");
    expBtn.props.onClick({ stopPropagation: vi.fn() });
    expect(p.onExport).toHaveBeenCalledTimes(1);
    // Single wrapper inside Frame: toggling the error banner keeps #main-grid (and active inputs) from losing focus.
    expect(p.root.kids).toHaveLength(1);
    expect(p.root.kids[0]!.tag).toBe("div");
    expect(p.root.kids[0]!.props.style).toEqual({ display: "contents" });
    expect(inputs(p.root).map((n) => n.props["aria-label"])).toEqual(["users now", ...[1, 2, 3, 4].flatMap((i) => [`label of row ${i}`, `users of Q${i}`])]);
    expect(findAll(p.root, "table")).toHaveLength(1); // no namespaces, no result
    await wait();
    expect(h.getProjection).not.toHaveBeenCalled();
    expect(p.onResult).toHaveBeenLastCalledWith(null);
    expect(saved().c1.targets).toHaveLength(4);
    p.dispose();

    // SizingBar without meta items omits .rs-meta and still renders the export button and description.
    const onExport = vi.fn();
    const empty = createNode("root");
    const stop = render(() => createComponent(SizingBar as any, { meta: [], note: "just a note", onExport }) as any, empty);
    expect(findAll(empty, "div").find((n) => n.props.class === "rs-meta")).toBeUndefined();
    expect(textOf(findAll(empty, "p")[0]!)).toBe("just a note");
    buttons(empty, "export (x)")[0]!.props.onClick({ stopPropagation: vi.fn() });
    expect(onExport).toHaveBeenCalledTimes(1);
    stop();

    // SizingBar with clickable tabs and toolbar callbacks renders interactive controls
    const onTab = vi.fn();
    const onPeriod = vi.fn();
    const onGroup = vi.fn();
    const onOptions = vi.fn();
    const onRefresh = vi.fn();
    const withTabs = createNode("root");
    const stopTabs = render(
      () =>
        createComponent(SizingBar as any, {
          meta: [],
          note: "with tabs",
          tabs: [{ id: "workloads", title: "Workloads" }, { id: "nodes", title: "Nodes" }],
          activeTab: "workloads",
          onTab,
          onPeriod,
          onGroup,
          onOptions,
          onRefresh,
          onExport,
        }) as any,
      withTabs,
    );
    const tabs = findAll(withTabs, "button").filter((b) => b.props.role === "tab");
    expect(tabs).toHaveLength(2);
    expect(tabs[0]!.props["aria-selected"]).toBe(true);
    const pdTab = vi.fn();
    tabs[1]!.props.onMouseDown({ preventDefault: pdTab });
    expect(pdTab).toHaveBeenCalledTimes(1);
    tabs[1]!.props.onClick();
    expect(onTab).toHaveBeenCalledWith("nodes");
    for (const [lbl, spy] of [["period (p)", onPeriod], ["group (v)", onGroup], ["options (o)", onOptions], ["refresh (r)", onRefresh]] as const) {
      buttons(withTabs, lbl)[0]!.props.onClick({ stopPropagation: vi.fn() });
      expect(spy).toHaveBeenCalledTimes(1);
    }
    stopTabs();

    // ProjectionPage passes activeTab and onTab through to SizingBar
    const onProjTab = vi.fn();
    const pTabs = open({
      tabs: [{ id: "workloads", title: "Workloads" }, { id: "projection", title: "Projection" }],
      activeTab: "projection",
      onTab: onProjTab,
    });
    const projTabBtns = findAll(pTabs.root, "button").filter((b) => b.props.role === "tab");
    expect(projTabBtns[1]!.props["aria-selected"]).toBe(true);
    projTabBtns[0]!.props.onClick();
    expect(onProjTab).toHaveBeenCalledWith("workloads");
    pTabs.dispose();
  });

  it("asks for the projection a moment after the last key and shows the numbers", async () => {
    const p = open();
    type(byLabel(p.root, "users now"), " 100 ");
    type(byLabel(p.root, "users of Q1"), "200");
    await wait(300);
    type(byLabel(p.root, "users of Q2"), "400"); // another key: the wait starts again
    await wait(300);
    expect(h.getProjection).not.toHaveBeenCalled();
    h.getProjection.mockImplementationOnce(() => new Promise(() => {})); // never ends: the page says it is calculating
    await wait(300);
    expect(h.getProjection).toHaveBeenCalledTimes(1);
    expect(h.getProjection.mock.calls[0]![0]).toEqual({
      namespace: "shop",
      period: "7d",
      users: { current: 100, targets: [{ label: "Q1", users: 200 }, { label: "Q2", users: 400 }] },
    });
    expect(textOf(p.root)).toContain("Calculating...");
    p.setPeriod("30d"); // a new period asks again
    await wait();
    expect(h.getProjection).toHaveBeenCalledTimes(2);
    expect(h.getProjection.mock.calls[1]![0].period).toBe("30d");
    const text = textOf(p.root);
    expect(text).not.toContain("Calculating...");
    for (const want of ["PVC AFTER", "WORKERS (P95)", "Now", "Q1", "3 (mem)", "2 (mem)", "0.600"]) expect(text).toContain(want);
    expect(p.onResult).toHaveBeenLastCalledWith({ input: expect.objectContaining({ current: "100" }), result });
    // the second table of the result has a row per target plus Now
    const tables = findAll(p.root, "table");
    expect(findAll(tables.at(-1)!, "tr")).toHaveLength(3);
    // the machine size of the options travels with it
    p.setOpts({ ...EMPTY_OPTS, vcpu: "8", ramGiB: "32" });
    await wait();
    expect(h.getProjection.mock.calls[2]![0].vm).toEqual({ vcpu: 8, ramGiB: 32 });
    p.dispose();
  });

  it("says what is wrong with the numbers, and what went wrong when the server could not calculate", async () => {
    const p = open();
    type(byLabel(p.root, "users of Q1"), "200");
    await wait();
    expect(textOf(p.root)).toContain("current users: a whole number above 0");
    expect(h.getProjection).not.toHaveBeenCalled();
    h.getProjection.mockRejectedValueOnce(new Error("offline"));
    type(byLabel(p.root, "users now"), "100");
    await wait();
    expect(textOf(p.root)).toContain("cannot calculate the projection: offline");
    expect(p.onResult).toHaveBeenLastCalledWith(null);
    // clearing the users takes the message away
    type(byLabel(p.root, "users of Q1"), "");
    await wait();
    expect(textOf(p.root)).not.toContain("cannot calculate");
    p.dispose();
  });

  it("drops an answer that ends after a newer question, and after the page is closed", async () => {
    const p = open();
    type(byLabel(p.root, "users now"), "100");
    type(byLabel(p.root, "users of Q1"), "200");
    let late!: (r: unknown) => void;
    let fail!: (e: unknown) => void;
    h.getProjection.mockReturnValueOnce(new Promise((r) => (late = r))).mockReturnValueOnce(new Promise((_, r) => (fail = r)));
    await wait();
    type(byLabel(p.root, "users of Q1"), "300");
    await wait();
    expect(h.getProjection).toHaveBeenCalledTimes(2);
    h.getProjection.mockResolvedValueOnce({ ...result, cluster: "newest" });
    type(byLabel(p.root, "users of Q1"), "400");
    await wait();
    expect(h.getProjection).toHaveBeenCalledTimes(3);
    late(result); // the first question, answered last
    fail(new Error("late")); // the second one, failing after the third
    await wait(10);
    expect(p.onResult).toHaveBeenLastCalledWith({ input: expect.anything(), result: { ...result, cluster: "newest" } });
    expect(textOf(p.root)).not.toContain("cannot calculate");
    // closed while a question is out: the page keeps quiet and no timer is left
    let end!: (r: unknown) => void;
    h.getProjection.mockReturnValueOnce(new Promise((r) => (end = r)));
    type(byLabel(p.root, "users of Q1"), "500");
    await wait();
    p.dispose();
    expect(p.onResult).toHaveBeenLastCalledWith(null);
    const calls = p.onResult.mock.calls.length;
    end(result);
    await wait(2000);
    expect(p.onResult.mock.calls.length).toBe(calls);
  });

  it("adds and removes targets, within the limit of 24, and clears them all", async () => {
    const p = open();
    const add = () => buttons(p.root, "<Add a row>")[0]!;
    add().props.onClick();
    expect(inputs(p.root).at(-1)!.props["aria-label"]).toBe("users of Q5");
    expect(saved().c1.targets.map((t: { label: string }) => t.label)).toEqual(["Q1", "Q2", "Q3", "Q4", "Q5"]);
    buttons(p.root, "remove Q2")[0]!.props.onClick();
    expect(saved().c1.targets.map((t: { label: string }) => t.label)).toEqual(["Q1", "Q3", "Q4", "Q5"]);
    for (let i = 0; i < 20; i++) add().props.onClick();
    expect(saved().c1.targets).toHaveLength(24);
    expect(add().props.disabled).toBe(true);
    add().props.onClick(); // a click that gets through changes nothing
    expect(saved().c1.targets).toHaveLength(24);
    // a row with no label is named by its place
    type(byLabel(p.root, "label of row 1"), "");
    expect(byLabel(p.root, "users of row 1")).toBeDefined();
    expect(buttons(p.root, "remove row 1")).toHaveLength(1);
    buttons(p.root, "<Clear>")[0]!.props.onClick();
    expect(saved().c1.targets.map((t: { label: string }) => t.label)).toEqual(["Q1", "Q2", "Q3", "Q4"]);
    p.dispose();
  });

  it("keeps the users of namespaces that scale on their own, per target, and sends them", async () => {
    store.set(KEY, JSON.stringify({ c1: { current: "50", targets: [{ label: "A", users: "100" }, { label: "", users: "" }], perNamespace: [{ namespace: "shop", current: "10", users: ["20", ""] }] } }));
    const p = open();
    expect(textOf(p.root)).toContain("NAMESPACE");
    expect(byLabel(p.root, "shop: users now").props.value).toBe("10");
    expect(byLabel(p.root, "shop: users of A").props.value).toBe("20");
    expect(byLabel(p.root, "shop: users of ").props.value).toBe("");
    await wait();
    expect(h.getProjection.mock.calls[0]![0].perNamespace).toEqual([{ namespace: "shop", current: 10, targets: [{ label: "A", users: 20 }] }]);
    // adding a target adds a field to each namespace; removing one takes it away
    buttons(p.root, "<Add a row>")[0]!.props.onClick();
    expect(saved().c1.perNamespace[0].users).toEqual(["20", "", ""]);
    buttons(p.root, "remove A")[0]!.props.onClick();
    expect(saved().c1.perNamespace[0].users).toEqual(["", ""]);
    // edit them
    type(byLabel(p.root, "shop: users now"), "12");
    type(byLabel(p.root, "namespace"), " prod ");
    type(byLabel(p.root, "prod: users of Q3"), "7");
    expect(saved().c1.perNamespace[0]).toEqual({ namespace: "prod", current: "12", users: ["", "7"] });
    // a second namespace, then none
    buttons(p.root, "<Add a namespace with its own users>")[0]!.props.onClick();
    expect(saved().c1.perNamespace).toHaveLength(2);
    expect(saved().c1.perNamespace[1]).toEqual({ namespace: "", current: "", users: ["", ""] });
    expect(byLabel(p.root, "namespace: users now")).toBeDefined();
    buttons(p.root, "remove namespace")[0]!.props.onClick();
    buttons(p.root, "remove prod")[0]!.props.onClick();
    expect(findAll(p.root, "table")).toHaveLength(2); // the users and the result: no table of namespaces
    // no more than 200 of them
    for (let i = 0; i < 201; i++) buttons(p.root, "<Add a namespace with its own users>")[0]!.props.onClick();
    expect(saved().c1.perNamespace).toHaveLength(200);
    p.dispose();
  });

  it("moves the cursor on request, and Esc in a field returns to the page", () => {
    const p = open();
    const first = byLabel(p.root, "users now");
    const focus = vi.fn();
    first.focus = focus;
    p.api().edit();
    expect(focus).toHaveBeenCalledTimes(1);
    const back = vi.fn();
    p.grid().focus = back;
    const key = (k: string) => ({ key: k, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    const other = key("a");
    first.props.onKeyDown(other);
    expect(other.preventDefault).not.toHaveBeenCalled();
    expect(back).not.toHaveBeenCalled();
    const esc = key("Escape");
    first.props.onKeyDown(esc);
    expect(esc.preventDefault).toHaveBeenCalled();
    expect(esc.stopPropagation).toHaveBeenCalled();
    expect(back).toHaveBeenCalledWith({ preventScroll: true });
    p.dispose();
  });

  it("edits one namespace and leaves the other, and keeps the table when the current users are cleared", async () => {
    store.set(KEY, JSON.stringify({ c1: { current: "50", targets: [{ label: "A", users: "100" }], perNamespace: [{ namespace: "shop", current: "10", users: ["20"] }, { namespace: "pay", current: "5", users: ["8"] }] } }));
    const p = open();
    await wait();
    type(byLabel(p.root, "shop: users now"), "11");
    type(byLabel(p.root, "shop: users of A"), "22");
    expect(saved().c1.perNamespace).toEqual([
      { namespace: "shop", current: "11", users: ["22"] },
      { namespace: "pay", current: "5", users: ["8"] },
    ]);
    await wait();
    type(byLabel(p.root, "users now"), "");
    await wait();
    expect(textOf(p.root)).toContain("current users: a whole number above 0");
    expect(findAll(p.root, "table").length).toBeGreaterThan(0);
    p.dispose();
  });
});
