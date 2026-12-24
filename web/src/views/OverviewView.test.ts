// The parts of OverviewView that need more of a DOM than overview.test.ts gives: the borders
// between the cards (drag, keys, reset, kept per shape and reloaded after sign-in), the mouse
// wheel, the timeline's columns and tooltip, the node list of the cluster card, and the clicks
// that land on a card or a tile a refresh just changed. Every element of the DOM-less renderer
// gets listeners, a style and a classList here (the mock of ../test/renderer below).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { TIMEOUT_TITLE } from "../apiProblem";
import type { Binding } from "../keys";
import { BINDINGS } from "../keys";
import type { OverviewReport, SlotTop } from "../overview";
import { notifyPrefsApplied } from "../prefsBus";
import { createRouter } from "../router";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { at, REPORT } from "../test/overview";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import OverviewView from "./OverviewView";

const h = vi.hoisted(() => ({ report: null as unknown, pressed: [] as string[] }));
vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  request: async (path: string) => {
    if (path !== "/api/overview") throw new Error(path);
    if (h.report instanceof Error) throw h.report;
    return h.report;
  },
}));
vi.mock("../components/Frame", () => ({
  Frame: (p: { children: unknown }) => p.children,
  Banner: (p: { level: string; children: unknown }) => [`{${p.level}}`, p.children],
}));
vi.mock("../pressKey", () => ({ pressKey: (k: string) => h.pressed.push(k) }));
// The tooltip of the timeline is portalled to the body in the app; here it stays in place.
vi.mock("solid-js/web", async (orig) => ({ ...(await orig<typeof import("solid-js/web")>()), Portal: (p: { children: unknown }) => p.children }));
// Elements with the bits of a DOM element the view uses.
vi.mock("../test/renderer", async (orig) => {
  const r = await orig<typeof import("../test/renderer")>();
  return {
    ...r,
    createElement: (tag: string) => {
      const n = r.createElement(tag) as any;
      const classes = new Set<string>();
      n.listeners = {} as Record<string, (e: unknown) => void>;
      n.addEventListener = (t: string, f: (e: unknown) => void) => (n.listeners[t] = f);
      n.removeEventListener = (t: string) => delete n.listeners[t];
      n.querySelector = () => null;
      n.style = {};
      n.classList = { add: (...c: string[]) => c.forEach((x) => classes.add(x)), remove: (...c: string[]) => c.forEach((x) => classes.delete(x)), contains: (c: string) => classes.has(c) };
      return n;
    },
  };
});

const tick = () => vi.advanceTimersByTimeAsync(50);
const reg = {
  byGroupResource: (g: string, r: string) =>
    (({ "/pods": { urlName: "pods", namespaced: true }, "/nodes": { urlName: "nodes", namespaced: false }, "apps/deployments": { urlName: "deployments", namespaced: true } }) as Record<string, any>)[`${g}/${r}`],
};

function setup(opts: { path?: string } = {}) {
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, opts.path ?? "/ns/_/overview");
  const go = router.navigate.bind(router);
  const nav = vi.spyOn(router, "navigate").mockImplementation((r, o) => (r.resource === "overview" ? go(r, o) : undefined));
  let view: ViewHandle | null = null;
  const cursors = new Map<string, { ns: string; name: string }>();
  const flash = vi.fn();
  const env = {
    router,
    reg,
    me: { cluster: "kind-dev" },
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
  return { root, nav, press, act, view: () => view!, flash, dispose, router, back: env.back as ReturnType<typeof vi.fn> };
}

const rowsOf = (root: Node) => findAll(root, "div").filter((d) => d.props["data-key"] !== undefined);
const rowNode = (root: Node, key: string) => rowsOf(root).find((d) => d.props["data-key"] === key)!;
const card = (root: Node, block: string) => findAll(root, "section").find((s) => s.props["data-block"] === block)!;
const grid = (root: Node) => findAll(root, "div").find((d) => d.props.id === "main-grid")! as any;
const cols = (root: Node) => findAll(root, "div").filter((d) => d.props["data-col"] !== undefined);
const splits = (root: Node, dir: "col" | "row") => findAll(root, "div").filter((d) => d.props.class === `ov-split ov-split-${dir}`) as any[];
const ev = (more: Record<string, unknown> = {}) => ({ preventDefault: vi.fn(), stopPropagation: vi.fn(), ...more });
/** The hit areas of the columns of the first chart (Warnings) of the timeline under n. */
const hits = (n: Node) => findAll(n, "rect").filter((r) => r.props.class === "ov-cols-hit");

/** Measured cards: every list has room for 20 rows (the events card shows none until measured). */
function roomy() {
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
  return () => {
    for (const o of observers) {
      o.el.clientHeight = 360;
      o.cb();
    }
  };
}

/** A store for localStorage. */
function storage() {
  const m = new Map<string, string>();
  return { m, getItem: (k: string) => m.get(k) ?? null, setItem: vi.fn((k: string, v: string) => void m.set(k, v)), removeItem: vi.fn((k: string) => void m.delete(k)) };
}

const top = (t: SlotTop | null, i: number) => Array.from({ length: 12 }, (_, j) => (j === i ? t : null));
/** A report with a timeline: slot 10 one BackOff and a change, slot 11 three warnings (on a pod) and two changes of one Deployment. */
const TL: OverviewReport = {
  ...REPORT,
  warningTimeline: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 3],
  warningTop: top({ reasons: [{ name: "BackOff", count: 1 }] }, 10).map((t, j) => (j === 11 ? { reasons: [{ name: "BackOff", count: 2 }], objects: [{ name: "Pod/shop/web-1", count: 3 }] } : t)),
  events: [...REPORT.events, { reason: "NoObject", count: 1, occurrences: 1, newest: at(30), message: "an event without an object" }],
  changes: [
    { kind: "Deployment", namespace: "shop", name: "web", what: "scaled to 3", by: "kubectl", at: at(400) },
    { kind: "Deployment", namespace: "shop", name: "api", what: "image", at: at(30) },
    { kind: "Deployment", namespace: "shop", name: "api", what: "image again", at: at(20) },
  ],
};

let visibility = "visible";
beforeEach(() => {
  vi.useFakeTimers();
  h.report = REPORT;
  h.pressed = [];
  visibility = "visible";
  vi.stubGlobal("document", {
    get visibilityState() {
      return visibility;
    },
    addEventListener() {},
    removeEventListener() {},
    querySelector: () => null,
  });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("overview view: the borders between the cards", () => {
  /** A Split's neighbours and the measures it reads (a char 8 px, a row 20 px). */
  function dom(probeWidth = 80, rowH = "20") {
    const body = { classList: { add: vi.fn(), remove: vi.fn() } };
    const probe = { style: {} as Record<string, string>, getBoundingClientRect: () => ({ width: probeWidth }), remove: vi.fn() };
    vi.stubGlobal("document", { visibilityState: "visible", addEventListener() {}, removeEventListener() {}, querySelector: () => null, body, createElement: () => probe });
    vi.stubGlobal("getComputedStyle", () => ({ getPropertyValue: () => rowH }));
    return { body, probe };
  }
  const sides = (el: any, a: number, b: number) => {
    el.previousElementSibling = { getBoundingClientRect: () => ({ width: a, height: a }) };
    el.nextElementSibling = { getBoundingClientRect: () => ({ width: b, height: b }) };
    el.appendChild = vi.fn();
  };

  it("drags the column border, saves it on release, and the arrows, Home and a double click move or reset it", async () => {
    const store = storage();
    vi.stubGlobal("localStorage", store);
    const { body, probe } = dom();
    const t = setup();
    await tick();
    const [split] = splits(t.root, "col");
    expect(split.props["aria-orientation"]).toBe("vertical");
    expect(split.props["aria-valuenow"]).toBe(50);
    expect(cols(t.root)[0]!.props.style["--ov-flex"]).toBe("0.55 1 0px"); // Needs attention's column: 55% by default
    sides(split, 600, 400);
    // Only the main button drags.
    split.props.onPointerDown(ev({ button: 2, clientX: 100 }));
    expect(body.classList.add).not.toHaveBeenCalled();
    split.setPointerCapture = vi.fn();
    split.hasPointerCapture = () => true;
    split.releasePointerCapture = vi.fn();
    const down = ev({ button: 0, clientX: 100, pointerId: 7 });
    split.props.onPointerDown(down);
    expect(down.preventDefault).toHaveBeenCalled();
    expect(split.setPointerCapture).toHaveBeenCalledWith(7);
    expect(body.classList.add).toHaveBeenCalledWith("splitting", "splitting-col");
    expect(split.classList.contains("dragging")).toBe(true);
    expect(probe.remove).toHaveBeenCalled(); // the probe that measured a character is gone again
    split.props.onPointerMove({ clientX: 200 });
    expect(cols(t.root)[0]!.props.style["--ov-flex"]).toBe("0.7 1 0px");
    expect(store.setItem).not.toHaveBeenCalled(); // not kept until released
    split.props.onPointerUp({ pointerId: 7 });
    expect(split.releasePointerCapture).toHaveBeenCalledWith(7);
    expect(body.classList.remove).toHaveBeenCalledWith("splitting", "splitting-col", "splitting-row");
    expect(split.classList.contains("dragging")).toBe(false);
    expect(JSON.parse(store.m.get("k9w.overview.sizes")!)).toEqual({ "attention+cluster|namespaces+events": { col: 0.7 } });
    // A new share is measured on the next frame for the screen readers.
    vi.stubGlobal("requestAnimationFrame", (f: () => void) => f());
    split.props.onPointerDown(ev({ button: 0, clientX: 100, pointerId: 8 }));
    split.props.onPointerMove({ clientX: 120 });
    expect(split.props["aria-valuenow"]).toBe(60);
    // Released without a capture: nothing to release.
    split.hasPointerCapture = () => false;
    split.releasePointerCapture.mockClear();
    split.props.onPointerUp({ pointerId: 8 });
    expect(split.releasePointerCapture).not.toHaveBeenCalled();
    expect(JSON.parse(store.m.get("k9w.overview.sizes")!)["attention+cluster|namespaces+events"].col).toBe(0.62);
    // A move or a release without a drag does nothing; a press released without a move keeps the size.
    store.setItem.mockClear();
    split.props.onPointerMove({ clientX: 500 });
    split.props.onPointerUp({ pointerId: 1 });
    split.props.onPointerDown(ev({ button: 0, clientX: 100, pointerId: 9 }));
    split.props.onPointerUp({ pointerId: 9 });
    expect(store.setItem).not.toHaveBeenCalled();
    // The keys: ← and → step two characters (16 px of 1000), other keys are the app's.
    const key = (k: string) => {
      const e = ev({ key: k });
      split.props["on:keydown"](e);
      return e;
    };
    expect(key("ArrowUp").preventDefault).not.toHaveBeenCalled();
    expect(key("ArrowRight").stopPropagation).toHaveBeenCalled();
    expect(cols(t.root)[0]!.props.style["--ov-flex"]).toBe("0.616 1 0px");
    key("ArrowLeft");
    expect(cols(t.root)[0]!.props.style["--ov-flex"]).toBe("0.584 1 0px");
    // Home and a double click: the default again, and the shape's entry is gone.
    key("Home");
    expect(cols(t.root)[0]!.props.style["--ov-flex"]).toBe("0.55 1 0px");
    expect(store.m.has("k9w.overview.sizes")).toBe(false);
    key("ArrowRight");
    const dbl = ev();
    split.props.onDblClick(dbl);
    expect(dbl.stopPropagation).toHaveBeenCalled();
    expect(cols(t.root)[0]!.props.style["--ov-flex"]).toBe("0.55 1 0px");
    // A click or a press on a border takes no focus and is not the card's.
    const md = ev();
    split.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    const click = ev();
    split.props.onClick(click);
    expect(click.stopPropagation).toHaveBeenCalled();
    t.dispose();
    expect(body.classList.remove).toHaveBeenLastCalledWith("splitting", "splitting-col", "splitting-row");
  });

  it("drags a border between two cards by rows, with the default measures when the CSS gives none", async () => {
    vi.stubGlobal("localStorage", storage());
    const { body } = dom(0, ""); // no width for the probe, no --row-h: 8 px and 18 px
    const t = setup();
    await tick();
    const [left, right] = splits(t.root, "row");
    expect(left.props["aria-orientation"]).toBe("horizontal");
    sides(left, 300, 300);
    left.props.onPointerDown(ev({ button: 0, clientY: 100 }));
    expect(body.classList.add).toHaveBeenCalledWith("splitting", "splitting-row");
    left.props.onPointerMove({ clientY: 160 });
    left.props.onPointerUp({});
    // The top card and the one below share the column 0.6 / 0.4.
    const attention = card(t.root, "attention");
    const cluster = card(t.root, "cluster");
    expect([attention.props.style["--ov-flex"], cluster.props.style["--ov-flex"]]).toEqual(["0.6 1 0px", "0.4 1 0px"]);
    // ↓ moves by a row (18 px of 600), ↑ back; the column's other border is its own.
    sides(right, 300, 300);
    right.props["on:keydown"](ev({ key: "ArrowDown" }));
    expect(card(t.root, "namespaces").props.style["--ov-flex"]).toBe("0.53 1 0px");
    right.props["on:keydown"](ev({ key: "ArrowUp" }));
    expect(card(t.root, "namespaces").props.style["--ov-flex"]).toBe("0.47 1 0px");
    right.props["on:keydown"](ev({ key: "ArrowLeft" })); // not a key of a row border
    expect(card(t.root, "namespaces").props.style["--ov-flex"]).toBe("0.47 1 0px");
    t.dispose();
  });

  it("takes the account's sizes when they arrive after sign-in", async () => {
    const store = storage();
    vi.stubGlobal("localStorage", store);
    const t = setup();
    await tick();
    expect(cols(t.root)[0]!.props.style["--ov-flex"]).toBe("0.55 1 0px");
    store.m.set("k9w.overview.sizes", JSON.stringify({ "attention+cluster|namespaces+events": { col: 0.3, row1: 0.25 } }));
    notifyPrefsApplied();
    expect(cols(t.root)[0]!.props.style["--ov-flex"]).toBe("0.3 1 0px");
    expect(card(t.root, "namespaces").props.style["--ov-flex"]).toBe("0.25 1 0px");
    expect(card(t.root, "events").props.style["--ov-flex"]).toBe("0.75 1 0px");
    t.dispose();
  });
});

describe("overview view: the mouse wheel", () => {
  const wheel = (t: ReturnType<typeof setup>, e: Record<string, unknown>) => {
    const w = ev({ deltaY: 100, deltaMode: 0, timeStamp: (wheel.ts += 1000), ...e });
    grid(t.root).listeners.wheel(w);
    return w;
  };
  wheel.ts = 0;
  /** A wheel target inside the card of a block, its row keys those of the card. */
  const inCard = (block: string | null, keys: (string | null)[]) => ({
    closest: () => ({
      getAttribute: () => block,
      querySelectorAll: () => keys.map((k) => ({ getAttribute: () => k })),
    }),
  });

  it("moves the cursor of the card under the pointer, and of the detail", async () => {
    const t = setup();
    await tick();
    const keys = rowsOf(card(t.root, "attention")).filter((r) => r.props.role === "row").map((r) => String(r.props["data-key"]));
    expect(keys).toHaveLength(2);
    // Not a plain vertical turn: the page's own (zoom, sideways), not prevented.
    for (const e of [{ shiftKey: true }, { ctrlKey: true }, { metaKey: true }, { deltaY: 0 }]) expect(wheel(t, e).preventDefault).not.toHaveBeenCalled();
    // A small trackpad move is not a row yet.
    expect(wheel(t, { deltaY: 10, target: inCard("attention", keys) }).preventDefault).toHaveBeenCalled();
    expect(rowNode(t.root, keys[0]!).props["aria-selected"]).toBe(false);
    // Over Needs attention: its first row, then the next; the card takes the focus.
    t.press("Tab");
    wheel(t, { target: inCard("attention", [...keys, null]) });
    expect(rowNode(t.root, keys[0]!).props["aria-selected"]).toBe(true);
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("1");
    wheel(t, { target: inCard("attention", keys) });
    expect(rowNode(t.root, keys[1]!).props["aria-selected"]).toBe(true);
    // Outside a card, on a card it does not know, or with no target: nothing moves.
    for (const target of [null, {}, { closest: () => null }, inCard(null, keys), inCard("nope", keys)]) wheel(t, { target });
    expect(rowNode(t.root, keys[1]!).props["aria-selected"]).toBe(true);
    // In a detail the wheel moves its cursor.
    t.press("1");
    await tick();
    wheel(t, { deltaY: -100 });
    expect(rowNode(t.root, keys[0]!).props["aria-selected"]).toBe(true);
    t.dispose();
    expect(grid(t.root).listeners.wheel).toBeUndefined();
  });

  it("does not move into the hidden cluster card", async () => {
    h.report = { ...REPORT, cluster: undefined };
    const t = setup();
    await tick();
    wheel(t, { target: inCard("cluster", ["nodes"]) });
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("1");
    t.dispose();
  });

  it("lets narrow screens scroll vertically without intercepting the summary wheel", async () => {
    vi.stubGlobal("window", { innerWidth: 600 });
    h.report = REPORT;
    const t = setup();
    await tick();
    expect(wheel(t, { target: inCard("attention", ["p1"]) }).preventDefault).not.toHaveBeenCalled();
    t.dispose();
    vi.unstubAllGlobals();
  });
});

describe("overview view: the timeline of the last hour", () => {
  it("a column filters the events card in place; its tooltip says what the slot holds", async () => {
    h.report = TL;
    const measure = roomy();
    const t = setup();
    await tick();
    measure();
    const events = card(t.root, "events");
    expect(textOf(events)).toContain("scaled to 3");
    // The tooltip of an empty slot, of slot 10 and of slot 11.
    const tip = () => textOf(findAll(t.root, "div").find((d) => d.props.class === "ov-tip")!);
    hits(events)[0]!.props.onMouseEnter();
    expect(tip()).toContain("0 warnings0 changesclick: the rows of these 5 minutes");
    hits(events)[10]!.props.onMouseEnter();
    expect(tip()).toContain("1 warningBackOff×11 changeDeployment/shop/web×1");
    hits(events)[11]!.props.onMouseEnter();
    expect(tip()).toContain("3 warningsBackOff×2onPod/shop/web-1×32 changesDeployment/shop/api×2");
    // A click on slot 11: the card shows its rows only and says so; Events is the focused card.
    const e = ev();
    hits(events)[11]!.props.onClick(e);
    expect(e.stopPropagation).toHaveBeenCalled();
    await tick();
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("4");
    expect(textOf(events)).toMatch(/&lt;\/\d\d:\d\d–\d\d:\d\d \(5m ago–now\)&gt;/);
    expect(textOf(events)).not.toContain("scaled to 3");
    expect(tip()).toContain("click: every row again");
    // The detail keeps the slot, says it in its title, and its chart unpins it.
    t.press("Enter");
    await tick();
    expect(t.router.route().name).toBe("events");
    const detail = card(t.root, "events");
    expect(textOf(detail)).toMatch(/\(5m ago–now\)&gt;/);
    expect(textOf(detail)).not.toContain("scaled to 3");
    hits(detail)[11]!.props.onClick(ev());
    await tick();
    expect(textOf(card(t.root, "events"))).toContain("scaled to 3");
    hits(card(t.root, "events"))[10]!.props.onClick(ev());
    await tick();
    expect(textOf(card(t.root, "events"))).toContain("scaled to 3");
    expect(textOf(card(t.root, "events"))).not.toContain("image again");
    t.dispose();
  });

  it("Esc on the summary clears the slot of the focused events card before going back", async () => {
    h.report = TL;
    const measure = roomy();
    const t = setup();
    await tick();
    measure();
    hits(card(t.root, "events"))[11]!.props.onClick(ev());
    await tick();
    t.press("Escape");
    await tick();
    expect(t.back).not.toHaveBeenCalled();
    expect(textOf(card(t.root, "events"))).toContain("scaled to 3");
    t.press("Escape");
    expect(t.back).toHaveBeenCalled();
    t.dispose();
  });

  it("a report without the Warning counts per slot still has the changes and their tooltip", async () => {
    const t = setup();
    await tick();
    const events = card(t.root, "events");
    hits(events)[0]!.props.onMouseEnter();
    const tip = textOf(findAll(t.root, "div").find((d) => d.props.class === "ov-tip")!);
    expect(tip).not.toContain("warning");
    expect(tip).toContain("0 changes");
    t.dispose();
  });
});

describe("overview view: card rows", () => {
  const NODES: OverviewReport = {
    ...TL,
    cluster: {
      ...REPORT.cluster!,
      nodes: 3,
      nodeRows: [
        { name: "n1", ready: true, cpu: 50, mem: 95, pods: 10, roles: ["control-plane"], version: "v1.31.0", since: at(3 * 86400) },
        { name: "n2", ready: true, cordoned: true, cpu: 10, mem: 20 },
      ],
    },
  };

  it("the cluster card lists the nodes under their header; a node row takes the cursor and opens the detail on it", async () => {
    h.report = NODES;
    const t = setup();
    await tick();
    const cluster = card(t.root, "cluster");
    const head = rowNode(cluster, "h-nodelist");
    expect(textOf(head)).toBe("NODESTATUSCPUMEM");
    expect(head.props.style).toEqual({ "--ov-cols": expect.stringContaining("minmax(10ch, 1fr)") });
    expect(head.props.classList["ov-hgrid"]).toBe(true);
    expect(textOf(rowNode(cluster, "node|n1"))).toBe("n1Ready50%95%");
    rowNode(cluster, "node|n2").props.onClick(ev());
    expect(rowNode(cluster, "node|n2").props["aria-selected"]).toBe(true);
    rowNode(cluster, "node|n2").props.onDblClick(ev());
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "cluster" }, { child: true });
    await tick();
    expect(rowNode(t.root, "node|n2").props["aria-selected"]).toBe(true);
    // d on a node describes it.
    t.press("d");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes", name: "n2", view: "describe" }, { child: true });
    t.dispose();
  });

  it("a double click on a heading or a row without a target opens nothing; one on a chip or the chart does not open the card", async () => {
    h.report = TL;
    const measure = roomy();
    const t = setup();
    await tick();
    measure();
    const events = card(t.root, "events");
    const before = t.nav.mock.calls.length;
    rowNode(events, "h-events").props.onDblClick(ev());
    rowNode(events, "e|NoObject").props.onClick(ev());
    rowNode(events, "e|NoObject").props.onDblClick(ev());
    events.props.onDblClick({ target: { closest: (s: string) => (s.includes(".ov-timeline") ? {} : null) } });
    expect(t.nav.mock.calls.length).toBe(before);
    events.props.onDblClick({ target: {} });
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "events" }, { child: true });
    t.dispose();
  });

  it("a tile in a detail switches to its detail with its preset", async () => {
    const t = setup({ path: "/ns/_/overview/namespaces" });
    await tick();
    findAll(t.root, "li").find((l) => l.props["data-kpi"] === "failing")!.props.onClick();
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention", only: "failing" }, { replace: true });
    t.dispose();
  });
});

describe("overview view: clicks that land after a refresh changed the page", () => {
  it("a tile of the cluster that a refresh hid, or a detail row after Esc, does nothing", async () => {
    const t = setup();
    await tick();
    const cpuTile = findAll(t.root, "li").find((l) => l.props["data-kpi"] === "cpu")!;
    h.report = { ...REPORT, cluster: undefined };
    t.act("ovRefresh");
    await tick();
    expect(card(t.root, "cluster")).toBeUndefined();
    cpuTile.props.onClick();
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("1");
    t.dispose();

    h.report = REPORT;
    const t2 = setup({ path: "/ns/_/overview/attention" });
    await tick();
    const row = rowsOf(t2.root).filter((r) => r.props.role === "row")[1]!;
    t2.router.navigate({ ns: "_", resource: "overview" });
    await tick();
    row.props.onClick();
    t2.router.navigate({ ns: "_", resource: "overview", name: "attention" });
    await tick();
    // The cursor is still on the first row: the late click picked nothing.
    expect(rowsOf(t2.root).filter((r) => r.props.role === "row")[0]!.props["aria-selected"]).toBe(true);
    t2.dispose();
  });
});

describe("overview view: retry and keys that need an open card", () => {
  const retry = (root: Node) => findAll(root, "button").find((b) => /retry/i.test(textOf(b)))!.props.onClick as () => void;

  it("reads again from the problem panel, and from the banner over a page that went stale", async () => {
    vi.useFakeTimers();
    roomy();
    h.report = new Error("boom");
    const t = setup();
    await tick();
    expect(textOf(t.root)).toContain("boom");
    h.report = REPORT;
    retry(t.root)();
    await tick();
    expect(textOf(t.root)).not.toContain("boom");

    t.act("filter");
    expect(t.flash).toHaveBeenLastCalledWith("open a card first (Enter or 1-4) to filter it", "warn");

    // A refresh of the timer fails: the page stays and is marked stale.
    h.report = new Error("gone away");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(textOf(t.root)).toContain("gone away");
    h.report = REPORT;
    retry(t.root)();
    await tick();
    expect(textOf(t.root)).not.toContain("gone away");
    t.dispose();
  });
});

describe("overview view: a stale page and a window that reports no width", () => {
  it("shows the server's own words after the problem, and takes a width of 0 for a wide screen", async () => {
    roomy();
    vi.stubGlobal("window", { innerWidth: 0 });
    const t = setup();
    await tick();
    const wheel = ev({ deltaY: 100, deltaMode: 0, timeStamp: 1000, target: null });
    grid(t.root);
    const rootNode = findAll(t.root, "div").find((d) => (d as any).listeners?.wheel) as any;
    rootNode.listeners.wheel(wheel);
    expect(wheel.preventDefault).toHaveBeenCalled();

    h.report = new ApiError(504, "apiserver_timeout", "504", undefined, { error: { message: "etcd is slow" } });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(textOf(t.root)).toContain(`${TIMEOUT_TITLE} (etcd is slow)`);
    t.dispose();
  });
});
