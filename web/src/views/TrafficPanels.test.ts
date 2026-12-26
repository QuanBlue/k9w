// The pieces around the traffic map: the side panel of a workload, the namespace list, the detail
// of an arrow and the callers notice of Delete and Scale dialogs.
import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import TrafficCallers from "../components/TrafficCallers";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import type { TrafficEdge, TrafficEdgeDetail, TrafficNode } from "../traffic";
import { EnvCtx, type Env } from "./env";
import { TrafficEdgeModal } from "./TrafficEdgeModal";
import { TrafficNodePanel, type TrafficNodePanelProps } from "./TrafficNodePanel";
import { TrafficNsMenu } from "./TrafficNsMenu";

const h = vi.hoisted(() => ({ edge: vi.fn(), callers: vi.fn(), ai: true }));
vi.mock("../traffic", async (orig) => ({
  ...(await orig<typeof import("../traffic")>()),
  getTrafficEdge: (...a: unknown[]) => h.edge(...a),
  getTrafficCallers: (...a: unknown[]) => h.callers(...a),
}));
vi.mock("../ai/visibility", () => ({ assistantOn: () => h.ai }));
vi.mock("../components/Dialogs", () => ({ Modal: (p: any) => [p.children, p.foot, ((el) => ((el.props.onClick = p.onCancel), el))(createNode("modal-cancel"))] }));

const walk = (n: Node): Node[] => [n, ...n.kids.flatMap(walk)];
const byClass = (root: Node, c: string) => walk(root).filter((n) => String(n.props.class ?? "").split(" ").includes(c));
const button = (root: Node, text: string) => findAll(root, "button").find((b) => textOf(b).trim() === text)!;
const flush = () => new Promise<void>((r) => setTimeout(r, 0));
const ev = (o: Record<string, unknown> = {}) => ({ preventDefault: vi.fn(), stopPropagation: vi.fn(), ...o }) as any;

function mount(make: () => unknown) {
  const root = createNode("root");
  const dispose = render(() => make() as any, root);
  return { root, dispose };
}

const wl = (ns: string, name: string, extra: Partial<TrafficNode> = {}): TrafficNode => ({ id: `Deployment/${ns}/${name}`, kind: "Deployment", namespace: ns, name, traced: true, ...extra });
const call = (from: string, to: string, extra: Partial<TrafficEdge> = {}): TrafficEdge => ({ from, to, kind: "request", rps: 4, source: "otel", directed: true, ...extra });

beforeEach(() => {
  h.ai = true;
  h.edge.mockReset();
  h.callers.mockReset();
  vi.stubGlobal("HTMLInputElement", class {});
  vi.stubGlobal("document", { querySelector: () => null, getElementById: () => ({ scrollIntoView: vi.fn() }), addEventListener: vi.fn(), removeEventListener: vi.fn() });
});
afterEach(() => void vi.unstubAllGlobals());

describe("traffic workload panel", () => {
  const web = wl("shop", "web", { ready: 1, desired: 2, traced: false });
  const pay = wl("shop", "pay");
  const db = wl("data", "pg");
  const nodeById = new Map([web, pay, db].map((n) => [n.id, n]));

  function panel(o: Partial<TrafficNodePanelProps> & { env?: Partial<Env> } = {}) {
    const calls = { open: vi.fn(), focus: vi.fn(), go: vi.fn(), close: vi.fn(), ask: vi.fn(), page: vi.fn() };
    const env = { askAi: calls.ask, me: {}, ...o.env } as unknown as Env;
    const t = mount(() =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(TrafficNodePanel as any, {
            node: web,
            edges: [],
            nodeById,
            window: "15m",
            onOpenEdge: calls.open,
            onFocus: calls.focus,
            tab: null,
            onTab: calls.go,
            onPage: calls.page,
            onClose: calls.close,
            ...o,
          });
        },
      }),
    );
    return { ...t, calls };
  }

  it("lists callers, callees and links with their failures, and asks about them", async () => {
    const edges = [call(pay.id, web.id, { failedRatio: 0.2 }), call(web.id, db.id, { failedRatio: 0.01 }), call(web.id, pay.id), call(web.id, db.id, { directed: false, rps: undefined, bytesPerSec: 2048 })];
    const t = panel({ edges, partial: "only some" });
    const text = textOf(t.root);
    expect(text).toContain("Pods1/2 ready");
    expect(text).toContain("20.0% of the calls to it fail.");
    expect(text).toContain("Called by[1]");
    expect(text).toContain("Network links");
    expect(text).toContain("pg data");
    expect(text).toContain("2.0 KB/s");
    expect(text).toContain("only some");
    const rows = byClass(t.root, "tm-side-row");
    expect(rows).toHaveLength(4);
    rows[0]!.props.onClick();
    expect(t.calls.open).toHaveBeenCalledWith(edges[0]);
    button(t.root, "Focus").props.onClick();
    expect(t.calls.focus).toHaveBeenCalledWith(web);
    button(t.root, "Describe").props.onClick();
    button(t.root, "Pods").props.onClick();
    button(t.root, "Logs").props.onClick();
    expect(t.calls.go.mock.calls.map((c) => c[1])).toEqual(["describe", "pods", "logs"]);
    byClass(t.root, "tm-side-x")[0]!.props.onClick();
    expect(t.calls.close).toHaveBeenCalled();

    const q = byClass(t.root, "tm-side-q")[0]!;
    q.props.onClick();
    expect(t.calls.ask).toHaveBeenLastCalledWith(expect.stringContaining("Why do calls to web fail?"));
    const form = byClass(t.root, "tm-side-form")[0]!;
    const submit = () => form.props.onSubmit(ev());
    const input = findAll(t.root, "input")[0]!;
    const ask = button(t.root, "Ask");
    expect(ask.props.disabled).toBe(true);
    submit();
    expect(t.calls.ask).toHaveBeenCalledTimes(1);
    input.props.onInput({ currentTarget: { value: "is it slow?" } });
    expect(ask.props.disabled).toBe(false);
    submit();
    expect(t.calls.ask).toHaveBeenLastCalledWith(expect.stringMatching(/^is it slow\?/));
    expect(input.props.value).toBe("");
    t.dispose();
  });

  it("shows a view in place of the details, with its own keys", () => {
    const view = createNode("pane-view");
    const t = panel({ tab: "pods", view: view as any });
    expect(findAll(t.root, "pane-view")).toHaveLength(1);
    expect(byClass(t.root, "tm-side-sec")).toHaveLength(0);
    expect(button(t.root, "Pods").props["aria-pressed"]).toBe(true);
    expect(button(t.root, "Details").props["aria-pressed"]).toBe(false);
    expect(button(t.root, "Focus")).toBeUndefined();
    byClass(t.root, "tm-side-full")[0]!.props.onClick();
    expect(t.calls.page).toHaveBeenCalled();
    button(t.root, "Details").props.onClick();
    expect(t.calls.go).toHaveBeenLastCalledWith(web, null);
    t.dispose();
    expect(byClass(panel().root, "tm-side-full")).toHaveLength(0);
  });

  it("says what is known about calls", () => {
    const verdict = (edges: TrafficEdge[]) => {
      const t = panel({ edges });
      const out = byClass(t.root, "tm-verdict").map(textOf).join();
      t.dispose();
      return out;
    };
    expect(verdict([])).toBe(""); // the bar of "Called by" says it
    expect(verdict([call(pay.id, web.id, { rps: undefined, bytesPerSec: 1 })])).toBe("Traffic reaches it; only its bytes are measured, not calls or failures.");
    expect(verdict([call(pay.id, web.id)])).toBe("Calls reach it; the source does not tell whether they fail.");
    expect(verdict([call(pay.id, web.id, { failedRatio: 0 })])).toBe("No call to it failed.");
  });

  it("tells a peer's own name first and where it is after it, and says so when a list is empty", () => {
    const job: TrafficNode = { id: "u1", kind: "Unresolved", name: "batch/report-1", traced: false };
    const lost: TrafficNode = { id: "u2", kind: "Unresolved", traced: false };
    const t = panel({ edges: [call(web.id, job.id), call(web.id, lost.id), call(web.id, db.id), call(web.id, pay.id)], nodeById: new Map([web, pay, db, job, lost].map((n) => [n.id, n])) });
    const row = (s: string) => byClass(t.root, "tm-side-peer").map(textOf).find((x) => x.includes(s));
    expect(row("report-1")).toBe("report-1 batch · unresolved");
    expect(row("Unresolved")).toBe("Unresolved service");
    expect(row("pg")).toBe("pg data");
    expect(row("pay")).toBe("pay");
    expect(textOf(t.root)).toContain("Called bynone seen");
    expect(textOf(t.root)).not.toContain("Network links");
    t.dispose();
  });

  it("describes a peer outside the cluster, without actions", () => {
    const ext: TrafficNode = { id: "External", kind: "External", traced: false };
    const t = panel({ node: ext, edges: [], env: { askAi: undefined } });
    expect(textOf(t.root)).toContain("outside the cluster");
    expect(textOf(t.root)).toContain("Calls in-");
    expect(button(t.root, "Describe")).toBeUndefined();
    expect(byClass(t.root, "tm-side-ask")).toHaveLength(0);
    t.dispose();
  });

  it("offers no focus without the handler and no assistant when it is off", () => {
    h.ai = false;
    const t = panel({ onFocus: undefined });
    expect(button(t.root, "Focus")).toBeUndefined();
    expect(byClass(t.root, "tm-side-ask")).toHaveLength(0);
    t.dispose();
  });

  it("closes on Escape and keeps typing and button keys from the map", () => {
    let modal = false;
    (document as any).querySelector = () => (modal ? {} : null);
    const t = panel();
    const aside = findAll(t.root, "aside")[0]!;
    const press = (o: Record<string, unknown>) => {
      const e = ev({ defaultPrevented: false, target: {}, ...o });
      aside.props["on:keydown"](e);
      return e;
    };
    modal = true;
    press({ key: "Escape" });
    expect(t.calls.close).not.toHaveBeenCalled();
    modal = false;
    press({ key: "Escape", defaultPrevented: true });
    expect(t.calls.close).not.toHaveBeenCalled();
    expect(press({ key: "Escape" }).preventDefault).toHaveBeenCalled();
    expect(t.calls.close).toHaveBeenCalledTimes(1);
    for (const key of ["Enter", " "]) expect(press({ key }).stopPropagation).toHaveBeenCalled();
    expect(press({ key: "j", target: new (globalThis as any).HTMLInputElement() }).stopPropagation).toHaveBeenCalled();
    expect(press({ key: "j" }).stopPropagation).not.toHaveBeenCalled();
    t.dispose();
  });
});

describe("traffic namespace list", () => {
  let keydown: (e: any) => void;
  const rows = [
    { ns: "alpha", count: 1 },
    { ns: "beta", count: 3 },
    { ns: "gamma", count: 0 },
  ];
  function menu(list = rows, hidden: string[] = []) {
    const scroll = vi.fn();
    const focusList = vi.fn();
    const focusFilter = vi.fn();
    (document as any).getElementById = () => ({ scrollIntoView: scroll });
    (document as any).addEventListener = (_t: string, fn: any) => (keydown = fn);
    const [hid, setHid] = createSignal(hidden);
    const onChange = vi.fn((h2: string[]) => setHid(h2));
    const onClose = vi.fn();
    const t = mount(() =>
      createComponent(TrafficNsMenu as any, {
        rows: list,
        get hidden() {
          return hid();
        },
        onChange,
        onClose,
      }),
    );
    const listEl = findAll(t.root, "div").find((d) => d.props.role === "listbox")!;
    const filter = findAll(t.root, "input")[0]!;
    listEl.focus = focusList;
    filter.focus = focusFilter;
    const press = (key: string, o: Record<string, unknown> = {}) => {
      const e = ev({ key, target: listEl, ...o });
      keydown(e);
      return e;
    };
    const options = () => findAll(t.root, "div").filter((d) => d.props.role === "option");
    const cur = () => options().find((o) => o.props.classList.sel)!;
    const type = (v: string) => filter.props.onInput({ currentTarget: { value: v } });
    return { ...t, onChange, onClose, press, options, cur, type, filter, listEl, scroll, focusList, focusFilter };
  }

  it("shows each namespace with its count and toggles it by click, Enter and space", async () => {
    const t = menu(rows, ["beta"]);
    await flush();
    expect(t.focusList).toHaveBeenCalled();
    expect(t.options().map((o) => textOf(o).replace(/\s+/g, " "))).toEqual(["[x] alpha 1 workload", "[ ] beta 3 workloads", "[x] gamma not seen in this window"]);
    expect(textOf(t.root)).toContain("(2/3)");
    t.press("Enter");
    expect(t.onChange).toHaveBeenLastCalledWith(["beta", "alpha"]);
    t.press(" ");
    expect(t.onChange).toHaveBeenLastCalledWith(["beta"]);
    t.options()[1]!.props.onClick();
    expect(t.onChange).toHaveBeenLastCalledWith([]);
    expect(t.cur().props.id).toBe("tmns-opt-beta");
    t.press("o");
    expect(t.onChange).toHaveBeenLastCalledWith(["alpha", "gamma"]);
    t.press("a");
    expect(t.onChange).toHaveBeenLastCalledWith([]);
    t.dispose();
  });

  it("moves with arrows, j k g G Home End and stays at the ends", () => {
    const t = menu();
    const at = () => t.cur().props.id.slice("tmns-opt-".length);
    const seq = ["ArrowDown", "j", "j", "ArrowUp", "k", "k", "End", "Home", "G", "g"].map((k) => (t.press(k), at()));
    expect(seq).toEqual(["beta", "gamma", "gamma", "beta", "alpha", "alpha", "gamma", "alpha", "gamma", "alpha"]);
    expect(t.scroll).toHaveBeenCalledWith({ block: "nearest" });
    t.dispose();
  });

  it("closes on a click on the backdrop, not inside", () => {
    const t = menu();
    const back = findAll(t.root, "div").find((d) => d.props["data-menu"] !== undefined)!;
    const down = (target: unknown) => back.props.onMouseDown({ target, currentTarget: back, preventDefault: vi.fn() });
    down(t.listEl);
    expect(t.onClose).not.toHaveBeenCalled();
    down(back);
    expect(t.onClose).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("filters: typing stays in the field, Escape clears, then closes", () => {
    const t = menu();
    t.press("/");
    expect(t.focusFilter).toHaveBeenCalled();
    const typed = t.press("a", { target: t.filter });
    expect(typed.stopPropagation).toHaveBeenCalled();
    expect(typed.preventDefault).not.toHaveBeenCalled();
    t.type("be");
    expect(t.options()).toHaveLength(1);
    expect(t.cur().props.id).toBe("tmns-opt-beta");
    t.press("ArrowDown", { target: t.filter });
    t.type("zz");
    expect(textOf(t.root)).toContain('no namespace matches "zz"');
    t.press("j");
    t.press("Enter");
    t.press("o");
    expect(t.onChange).not.toHaveBeenCalled();
    t.press("Escape", { target: t.filter });
    expect(t.options()).toHaveLength(3);
    expect(t.onClose).not.toHaveBeenCalled();
    t.press("q");
    t.press("n");
    expect(t.onClose).toHaveBeenCalledTimes(2);
    t.dispose();
  });

  it("leaves chords and other keys alone, and copes with no namespace", () => {
    const t = menu([], []);
    expect(t.press("ArrowDown", { ctrlKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(t.press("x").preventDefault).not.toHaveBeenCalled();
    t.press("Enter");
    expect(t.onChange).not.toHaveBeenCalled();
    expect(t.listEl.props["aria-activedescendant"]).toBeUndefined();
    t.dispose();
  });
});

describe("traffic arrow detail", () => {
  const web = wl("shop", "web", { ready: 2, desired: 2 });
  const pay = wl("shop", "pay", { traced: false });
  const points = (o: (i: number) => Partial<TrafficEdgeDetail["points"][number]>) => Array.from({ length: 4 }, (_, i) => ({ t: 1_700_000_000 + i * 3600, ...o(i) }));

  function modal(edge: TrafficEdge, o: { window?: "15m" | "24h" | "7d"; from?: TrafficNode; to?: TrafficNode } = {}) {
    const calls = { focus: vi.fn(), describe: vi.fn(), close: vi.fn() };
    const t = mount(() => createComponent(TrafficEdgeModal as any, { edge, fromNode: o.from, toNode: o.to, window: o.window ?? "15m", onFocus: calls.focus, onDescribe: calls.describe, onClose: calls.close }));
    const plot = () => byClass(t.root, "tm-chart-plot")[0]!;
    return { ...t, calls, plot };
  }
  it("focuses and describes either end, and names ends it does not know by id", () => {
    h.edge.mockReturnValue(new Promise(() => {}));
    const both = modal(call(web.id, pay.id), { from: web, to: pay });
    for (const b of findAll(both.root, "button").filter((x) => /^(Focus|Describe) /.test(x.props["aria-label"] ?? ""))) b.props.onClick();
    expect(both.calls.focus.mock.calls.map((c) => c[0])).toEqual([web, pay]);
    expect(both.calls.describe.mock.calls.map((c) => c[0])).toEqual([web, pay]);
    both.dispose();
    const none = modal(call("x:one", "x:two", { directed: false }));
    expect(textOf(none.root)).toContain("Between ");
    expect(textOf(none.root)).toContain("outside the known workloads");
    expect(byClass(none.root, "tm-end-name").map((n) => textOf(n))).toEqual([expect.stringContaining("one"), expect.stringContaining("two")]);
    none.dispose();
  });

  const verdictOf = (rps: number, ratio: number) => {
    h.edge.mockReturnValueOnce(new Promise(() => {}));
    const t = modal(call(web.id, pay.id, { rps, failedRatio: ratio }));
    const v = textOf(byClass(t.root, "tm-verdict")[0]!);
    t.dispose();
    return v.replace(/^[✓▲] /, "");
  };

  it("says how often calls fail", () => {
    expect(verdictOf(10, 0)).toBe("No failed calls in the last 15m.");
    expect(verdictOf(20, 0.1)).toBe("10.0% of the calls fail: about 2.0 a second.");
    expect(verdictOf(1, 0.1)).toBe("10.0% of the calls fail: about 6 a minute.");
    expect(verdictOf(0.01, 0.1)).toBe("10.0% of the calls fail: about 4 an hour.");
    expect(verdictOf(0.001, 0.01)).toBe("1.0% of the calls fail: less than one an hour.");
  });

  it("shows both ends, the figures while loading, and their actions", () => {
    h.edge.mockReturnValue(new Promise(() => {}));
    const t = modal(call(web.id, pay.id, { failedRatio: 0.5, bytesPerSec: 3000, source: "obi" }), { from: web, to: pay });
    const text = textOf(t.root);
    expect(text).toContain("shop · Deployment · 2/2 ready");
    expect(text).toContain("shop · Deployment · not traced");
    expect(text).toContain("Loading the trend…");
    expect(text).toContain("p50");
    expect(text).toContain("Network traffic2.9 KB/s");
    expect(text).toContain("Measured by OBI (network)");
    expect(byClass(t.root, "tm-mid")[0]!.props.classList["tm-mid-err"]).toBe(true);
    findAll(t.root, "button").filter((b) => textOf(b).trim() === "Focus")[0]!.props.onClick();
    findAll(t.root, "button").filter((b) => textOf(b).trim() === "Describe")[1]!.props.onClick();
    expect(t.calls.focus).toHaveBeenCalledWith(web);
    expect(t.calls.describe).toHaveBeenCalledWith(pay);
    button(t.root, "Close").props.onClick();
    walk(t.root).find((n) => n.tag === "modal-cancel")!.props.onClick();
    expect(t.calls.close).toHaveBeenCalledTimes(2);
    t.dispose();
  });

  it("an undirected link outside the known workloads has bytes only", async () => {
    h.edge.mockResolvedValue({ supported: false, points: [] });
    const t = modal(call("a", "b", { directed: false, rps: undefined, kind: "network", bytesPerSec: 5 }));
    await flush();
    const text = textOf(t.root);
    expect(text).toContain("outside the known workloads");
    expect(text).toContain("No trend is available for this arrow.");
    expect(text).toContain("Bytes per second, last 15m");
    expect(text).toContain("Measured by traces");
    expect(byClass(t.root, "tm-verdict")).toHaveLength(0);
    expect(byClass(t.root, "tm-mid")[0]!.props.classList["tm-mid-both"]).toBe(true);
    t.dispose();
  });

  it("reports an empty window and a failed request, and ignores an answer after closing", async () => {
    h.edge.mockResolvedValueOnce({ supported: true, points: [] });
    const a = modal(call(web.id, pay.id));
    await flush();
    expect(textOf(a.root)).toContain("No points in this window.");
    expect(textOf(a.root)).toContain("Requests per second");
    a.dispose();

    h.edge.mockRejectedValueOnce(new Error("boom"));
    const b = modal(call(web.id, pay.id));
    await flush();
    expect(textOf(b.root)).toContain("Could not load the trend: boom");
    expect(b.plot().props.role).toBe("alert");
    b.dispose();

    let ok!: (v: unknown) => void;
    let fail!: (e: unknown) => void;
    h.edge.mockReturnValueOnce(new Promise((r) => (ok = r))).mockReturnValueOnce(new Promise((_, r) => (fail = r)));
    for (const settle of [() => ok({ supported: true, points: [] }), () => fail(new Error("late"))]) {
      const c = modal(call(web.id, pay.id));
      c.dispose();
      settle();
      await flush();
    }
    h.edge.mockRejectedValueOnce(new ApiError(0, "aborted", "gone"));
    const d = modal(call(web.id, pay.id));
    await flush();
    expect(textOf(d.root)).toContain("Loading the trend…");
    d.dispose();
    expect(h.edge.mock.calls[0]![3].signal.aborted).toBe(true);
  });

  it("reads the values of a request trend with the mouse and the keys", async () => {
    h.edge.mockResolvedValue({ supported: true, p50: 0.01, p95: 2, points: points((i) => ({ rps: i === 1 ? undefined : 10 + i, failedRatio: i === 3 ? 0.5 : i === 2 ? 0 : undefined })) });
    const t = modal(call(web.id, pay.id), { window: "24h" });
    await flush();
    expect(textOf(t.root)).toContain("10.0 ms");
    expect(textOf(t.root)).toContain("2.00 s");
    expect(textOf(t.root)).toContain("failed");
    const plot = t.plot();
    expect(plot.props["aria-label"]).toContain("Trend over 24h, peak 13.0 rps.");
    const tip = () => walk(t.root).find((n) => n.props["data-traffic-tip"] !== undefined);
    const move = (x: number, width = 100) => plot.props.onMouseMove({ currentTarget: { getBoundingClientRect: () => ({ left: 0, width }) }, clientX: x });
    move(0, 0);
    expect(tip()).toBeUndefined();
    move(0);
    expect(textOf(tip()!)).toContain("Requests10.0 rps");
    expect(tip()!.props.style.left).toBeDefined();
    move(100);
    expect(textOf(tip()!)).toContain("Failed6.5 rps (50.0%)");
    expect(tip()!.props.style.right).toBeDefined();
    move(33);
    expect(textOf(tip()!)).toContain("no data");
    expect(textOf(tip()!)).not.toContain("Failed");
    plot.props.onMouseLeave();
    expect(tip()).toBeUndefined();
    const press = (key: string) => {
      const e = ev({ key });
      plot.props.onKeyDown(e);
      return e;
    };
    expect(press("x").preventDefault).not.toHaveBeenCalled();
    press("ArrowRight");
    expect(textOf(tip()!)).toContain("10.0 rps");
    press("ArrowRight");
    expect(textOf(tip()!)).toContain("no data");
    press("ArrowLeft");
    press("ArrowLeft");
    expect(textOf(tip()!)).toContain("10.0 rps");
    plot.props.onBlur();
    press("ArrowLeft");
    expect(textOf(tip()!)).toContain("13.0 rps");
    press("ArrowRight");
    expect(textOf(tip()!)).toContain("13.0 rps");
    t.dispose();
  });

  it("names the time of day alone in a short window, and focuses Close once shown", async () => {
    h.edge.mockResolvedValue({ supported: true, points: points((i) => ({ rps: i + 1 })) });
    const t = modal(call(web.id, pay.id), { window: "15m" });
    const close = findAll(t.root, "button").find((b) => textOf(b).includes("Close"))! as Node & { isConnected?: boolean };
    const focus = vi.fn();
    close.isConnected = true;
    close.focus = focus;
    await flush();
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
    t.plot().props.onKeyDown(ev({ key: "ArrowRight" }));
    expect(textOf(walk(t.root).find((n) => n.props["data-traffic-tip"] !== undefined)!)).toMatch(/^\d\d:\d\d:\d\dRequests1\.0 rps/);
    t.dispose();
  });

  it("draws a byte trend over days with a zero axis", async () => {
    h.edge.mockResolvedValue({ supported: true, points: points((i) => ({ bytesPerSec: (i + 1) * 1024 })) });
    const t = modal(call("a", "b", { rps: undefined }), { window: "7d" });
    await flush();
    const text = textOf(t.root);
    expect(text).toContain("Bytes per second, last 7d");
    expect(textOf(byClass(t.root, "tm-chart-y")[0]!)).toMatch(/^0.*KB$/);
    expect(t.plot().props["aria-label"]).toContain("peak 4.0 KB/s");
    t.plot().props.onKeyDown(ev({ key: "ArrowRight" }));
    expect(textOf(t.root)).toContain("Bytes1.0 KB/s");
    t.dispose();
  });
});

describe("callers notice in dialogs", () => {
  const notice = (t: { root: Node }) => walk(t.root).find((n) => n.props["data-traffic-callers"] !== undefined);

  it("warns when something calls the workload", async () => {
    h.callers.mockResolvedValue({ supported: true, callers: [{ node: wl("shop", "web") }], otherNamespaces: false, untracedCaller: false });
    const t = mount(() => createComponent(TrafficCallers as any, { kind: "Deployment", namespace: "shop", name: "pay" }));
    expect(notice(t)).toBeUndefined();
    await flush();
    expect(textOf(notice(t)!)).toBe("Called by web in the last 24 h.");
    expect(notice(t)!.props.class).toBe("confirm-warn");
    expect(h.callers.mock.calls[0]![0]).toEqual({ kind: "Deployment", namespace: "shop", name: "pay" });
    t.dispose();
  });

  it("is a plain hint without callers, silent on errors, late answers and missing names", async () => {
    h.callers.mockResolvedValueOnce({ supported: true, callers: [] });
    const a = mount(() => createComponent(TrafficCallers as any, { kind: "Deployment", namespace: "shop", name: "pay" }));
    await flush();
    expect(notice(a)!.props.class).toBe("cl-hint");
    a.dispose();

    h.callers.mockRejectedValueOnce(new Error("no"));
    const b = mount(() => createComponent(TrafficCallers as any, { kind: "Deployment", namespace: "shop", name: "pay" }));
    await flush();
    expect(notice(b)).toBeUndefined();
    b.dispose();

    let ok!: (v: unknown) => void;
    h.callers.mockReturnValueOnce(new Promise((r) => (ok = r)));
    const c = mount(() => createComponent(TrafficCallers as any, { kind: "Deployment", namespace: "shop", name: "pay" }));
    c.dispose();
    ok({ supported: true, callers: [] });
    await flush();
    expect(notice(c)).toBeUndefined();

    h.callers.mockClear();
    const d = mount(() => createComponent(TrafficCallers as any, { kind: "Deployment", namespace: "", name: "pay" }));
    expect(h.callers).not.toHaveBeenCalled();
    d.dispose();
  });
});
