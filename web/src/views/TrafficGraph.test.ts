// The SVG graph of :traffic mounted on the DOM-less test renderer: keys, pointer drags, zoom.
import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import type { TrafficEdge, TrafficNode } from "../traffic";
import { NOT_MOVED, type Moved } from "../trafficNsLayout";
import TrafficGraph, { type TrafficGraphProps } from "./TrafficGraph";

const h = vi.hoisted(() => ({ png: vi.fn(async (..._a: unknown[]) => new Blob(["x"])) }));
vi.mock("../trafficImage", () => ({ trafficPng: (...a: unknown[]) => h.png(...a) }));

const wl = (ns: string, name: string, extra: Partial<TrafficNode> = {}): TrafficNode => ({ id: `Deployment/${ns}/${name}`, kind: "Deployment", namespace: ns, name, traced: true, ...extra });
const call = (from: TrafficNode, to: TrafficNode, extra: Partial<TrafficEdge> = {}): TrafficEdge => ({ from: from.id, to: to.id, kind: "request", rps: 5, source: "otel", directed: true, ...extra });

const web = wl("shop", "web", { ready: 2, desired: 2 });
const pay = wl("shop", "pay", { ready: 1, desired: 2 });
const db = wl("data", "postgres-with-a-very-long-name", { ready: 0, desired: 1, traced: false });
const off = wl("shop", "off", { ready: 0, desired: 0 });
const ext: TrafficNode = { id: "External", kind: "External", name: "MariaDB", traced: false };
const NODES = [web, pay, db, off, ext];
const EDGES = [
  call(web, pay, { failedRatio: 0.01 }),
  call(pay, db, { failedRatio: 0.5, kind: "database" }),
  call(web, off, { source: "obi", rps: undefined, bytesPerSec: 10 }),
  call(db, ext, { directed: false, rps: undefined }),
];

const BOX = { left: 0, top: 0, width: 1000, height: 600 };
let box = { ...BOX };
let resize: () => void = () => {};
let disconnected = 0;
let frames: (() => void)[] = [];
let cancelled = 0;
let svgExtra: Record<string, unknown>;

beforeEach(() => {
  box = { ...BOX };
  frames = [];
  cancelled = 0;
  disconnected = 0;
  h.png.mockClear();
  svgExtra = { setPointerCapture: vi.fn(), releasePointerCapture: vi.fn() };
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(fn: () => void) {
        resize = fn;
      }
      observe(el: any) {
        Object.assign(el, { getBoundingClientRect: () => ({ ...box }) }, svgExtra);
      }
      disconnect() {
        disconnected++;
      }
    },
  );
  vi.stubGlobal("requestAnimationFrame", (fn: () => void) => frames.push(fn));
  vi.stubGlobal("cancelAnimationFrame", () => void cancelled++);
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

interface Opts extends Partial<TrafficGraphProps> {
  /** Without it, the graph does not move what onMoved reports. */
  keepMoves?: boolean;
}

function mount(o: Opts = {}) {
  const [nodes, setNodes] = createSignal<readonly TrafficNode[]>(o.nodes ?? NODES);
  const [edges, setEdges] = createSignal<readonly TrafficEdge[]>(o.edges ?? EDGES);
  const [selected, setSelected] = createSignal<string | null>(o.selectedNodeId ?? null);
  const [picked, setPicked] = createSignal<string | null>(o.picked ?? null);
  const [sideOpen, setSideOpen] = createSignal(o.sideOpen ?? false);
  const [scope, setScope] = createSignal("s1");
  const [moved, setMoved] = createSignal<Moved>(o.moved ?? NOT_MOVED);
  const [by, setBy] = createSignal(o.groupBy ?? "ns");
  const calls = { select: vi.fn(), pick: vi.fn(), focus: vi.fn(), open: vi.fn(), moved: vi.fn(), hide: vi.fn() };
  let image: ((t: string, n: string) => Promise<Blob>) | undefined;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(TrafficGraph as any, {
        get scopeKey() {
          return scope();
        },
        get nodes() {
          return nodes();
        },
        get edges() {
          return edges();
        },
        focusId: o.focusId,
        showNs: o.showNs,
        routeNs: o.routeNs,
        get selectedNodeId() {
          return selected();
        },
        onSelectNode: (id: any) => {
          calls.select(id);
          setSelected(id);
        },
        get picked() {
          return picked();
        },
        onPick: (id: any, open: any) => {
          calls.pick(id, open);
          setPicked(id);
        },
        get sideOpen() {
          return sideOpen();
        },
        tools: o.tools ?? [],
        onFocusNode: calls.focus,
        onOpenEdge: calls.open,
        get groupBy() {
          return by();
        },
        get moved() {
          return moved();
        },
        onMoved: (m: any) => {
          calls.moved(m);
          if (o.keepMoves !== false) setMoved(m);
        },
        onHideNs: calls.hide,
        onImage: (f: any) => (image = f),
      }),
    root,
  );
  const svg = () => findAll(root, "svg").find((s) => s.props.class === "tm-svg")!;
  const stage = () => findAll(root, "div").find((d) => d.props.id === "main-grid")!;
  const all = () => walk(root);
  const byClass = (c: string) => all().filter((n) => String(n.props.class ?? "").split(" ").includes(c));
  const card = (n: TrafficNode) => byClass("tm-node").find((g) => g.props["aria-label"].startsWith(n.kind === "External" ? "External" : o.showNs ? `${n.namespace}/${n.name}` : n.name!))!;
  const head = (id: string) => walk(all().find((n) => n.props["data-zone-head"] === id)!);
  const viewBox = () => (svg().props.viewBox as string).split(" ").map(Number);
  return { root, dispose, calls, svg, stage, byClass, card, head, viewBox, setNodes, setEdges, setSelected, setSideOpen, setScope, setMoved, setBy, setPicked, selected, moved, image: () => image };
}

const walk = (n: Node): Node[] => [n, ...n.kids.flatMap(walk)];
const tick = () => new Promise<void>((r) => queueMicrotask(r));
const ev = (o: Record<string, unknown> = {}) => ({ preventDefault: vi.fn(), stopPropagation: vi.fn(), button: 0, buttons: 1, clientX: 0, clientY: 0, pointerId: 1, type: "pointerup", target: { closest: () => null }, ...o }) as any;
const key = (t: ReturnType<typeof mount>, k: string, o: Record<string, unknown> = {}) => {
  const e = ev({ key: k, ...o });
  t.stage().props.onKeyDown(e);
  return e;
};
/** Where the card is drawn. */
const place = (g: Node) => {
  const r = findAll(g, "rect")[0]!.props;
  return [r.x as number, r.y as number];
};

describe("traffic graph", () => {
  it("draws a card per workload with its pods, health and failures, and one arrow per edge", async () => {
    const t = mount({ showNs: true, groupBy: "role", focusId: web.id });
    await tick();
    expect(t.byClass("tm-node")).toHaveLength(5);
    expect(t.byClass("tm-edge")).toHaveLength(4);
    const labels = t.byClass("tm-node").map((n) => n.props["aria-label"]);
    expect(labels).toContain("data/postgres-with-a-very-long-name, deploy, 0/1 ready, not traced, 50.0% of calls fail");
    expect(labels).toContain("shop/off, deploy, scaled to 0");
    // A long name is cut; a peer outside goes by its own name.
    expect(textOf(t.root)).toContain("postgres-with-a-ve…");
    expect(textOf(t.root)).toContain("MariaDB");
    const dot = (n: TrafficNode) => findAll(t.card(n), "circle")[0]!.props.class;
    expect([dot(web), dot(pay), dot(db), dot(off)]).toEqual(["tm-node-dot tm-dot-ok", "tm-node-dot tm-dot-warn", "tm-node-dot tm-dot-err", "tm-node-dot tm-dot-none"]);
    expect(t.byClass("tm-zone-hint").length).toBeGreaterThan(0);
    expect(t.byClass("tm-node-alert").map((a) => a.props.class)).toContain("tm-node-alert tm-arrow-err");
    // The focused card starts selected.
    expect(t.selected()).toBe(web.id);
    t.dispose();
  });

  it("opens an edge from its line or its figures", async () => {
    const t = mount();
    await tick();
    const e = ev();
    t.byClass("tm-edge")[0]!.props.onClick(e);
    t.byClass("tm-edge-pill")[0]!.props.onClick(e);
    expect(t.calls.open).toHaveBeenCalledTimes(2);
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(t.calls.open.mock.calls[0]![0]).toHaveProperty("from");
    t.dispose();
  });

  it("with many arrows labels only failing ones and those of the current card", async () => {
    const many = Array.from({ length: 16 }, (_, i) => wl("shop", `w${i}`));
    const edges = many.slice(1).map((n, i) => call(many[0]!, n, { failedRatio: i === 3 ? 0.2 : 0 }));
    const leaf = wl("shop", "zz");
    const other = wl("shop", "zz2");
    const t = mount({ nodes: [...many, leaf, other], edges: [...edges, call(leaf, other)], selectedNodeId: leaf.id });
    await tick();
    // The selected card's arrow and the failing one.
    expect(t.byClass("tm-edge-pill")).toHaveLength(2);
    t.dispose();
  });

  it("offers its tools with their badge, and zooms with the corner buttons", async () => {
    const onClick = vi.fn();
    const t = mount({
      tools: [
        { icon: "eye", title: "Show or hide", onClick, badge: 3 },
        { icon: "save", title: "Save", onClick },
        { icon: "copy", title: "Copy", onClick, hidden: true },
      ],
    });
    await tick();
    const buttons = findAll(t.root, "button");
    expect(buttons.map((b) => b.props.title)).toEqual(["Show or hide", "Save", "Zoom in (+)", "Zoom out (-)", "Reset view (z)"]);
    expect(textOf(buttons[0]!)).toContain("3");
    buttons[0]!.props.onClick();
    expect(onClick).toHaveBeenCalled();
    const fit = t.viewBox()[2]!;
    buttons[2]!.props.onClick();
    expect(t.viewBox()[2]!).toBeLessThan(fit);
    buttons[3]!.props.onClick();
    buttons[3]!.props.onClick();
    expect(t.viewBox()[2]!).toBeGreaterThan(fit);
    buttons[4]!.props.onClick();
    expect(t.viewBox()[2]!).toBe(fit);
    t.dispose();
  });

  it("zooms with + = - and z, and with the wheel around the pointer", async () => {
    const t = mount();
    await tick();
    const fit = t.viewBox();
    for (const k of ["+", "="]) expect(key(t, k).preventDefault).toHaveBeenCalled();
    expect(t.viewBox()[2]!).toBeLessThan(fit[2]!);
    key(t, "-");
    key(t, "z");
    expect(t.viewBox()).toEqual(fit);
    const e = ev({ deltaY: -1, clientX: 0, clientY: 0 });
    t.svg().props.onWheel(e);
    expect(e.preventDefault).toHaveBeenCalled();
    const zoomed = t.viewBox();
    expect(zoomed[2]!).toBeLessThan(fit[2]!);
    // The top left corner was under the pointer and stays there.
    expect(zoomed[0]!).toBeCloseTo(fit[0]!, 0);
    t.svg().props.onWheel(ev({ deltaY: 1 }));
    expect(t.viewBox()[2]!).toBeCloseTo(fit[2]!, 0);
    t.dispose();
  });

  it("leaves keys with a modifier and unknown keys alone", async () => {
    const t = mount();
    await tick();
    for (const e of [key(t, "j", { ctrlKey: true }), key(t, "q"), key(t, "Escape"), key(t, "ArrowDown", { altKey: true })]) expect(e.preventDefault).not.toHaveBeenCalled();
    t.dispose();
  });

  it("walks the cards with arrows, j and k; Enter opens the details and Esc lets go", async () => {
    const t = mount({ groupBy: "role" });
    await tick();
    const first = t.selected();
    key(t, "j");
    const second = t.selected();
    expect(second).not.toBe(first);
    key(t, "k");
    expect(t.selected()).toBe(first);
    key(t, "ArrowUp");
    key(t, "ArrowDown");
    expect(t.selected()).toBe(first);
    key(t, "ArrowRight");
    const right = t.selected();
    expect(right).not.toBe(first);
    key(t, "ArrowLeft");
    expect(t.selected()).not.toBe(right);
    // Nothing further left: the selection stays.
    for (let i = 0; i < 6; i++) key(t, "ArrowLeft");
    const edge = t.selected();
    key(t, "ArrowLeft");
    expect(t.selected()).toBe(edge);
    const e = key(t, "Enter");
    expect(e.preventDefault).toHaveBeenCalled();
    expect(t.calls.pick).toHaveBeenLastCalledWith(edge, true);
    key(t, "Escape");
    expect(t.calls.pick).toHaveBeenLastCalledWith(null, undefined);
    t.setSelected(null);
    expect(t.calls.select).toHaveBeenCalled();
    t.dispose();
  });

  it("Enter with no card to open does nothing", async () => {
    const t = mount({ nodes: [], edges: [] });
    await tick();
    expect(t.calls.select).toHaveBeenLastCalledWith(null);
    expect(key(t, "Enter").preventDefault).not.toHaveBeenCalled();
    key(t, "j");
    expect(t.calls.pick).not.toHaveBeenCalled();
    t.dispose();
  });

  it("moves the view to a card the keys select outside it", async () => {
    box = { left: 0, top: 0, width: 200, height: 120 };
    const t = mount({ groupBy: "role", nodes: [...NODES, wl("shop", "lonely")] });
    await tick();
    // Too small to read: starts closer than the fit, at the busiest card.
    expect(t.viewBox()[2]!).toBeCloseTo(200 / 0.7, 0);
    const seen = new Set<string>();
    for (let i = 0; i < 6; i++) {
      key(t, "j");
      const g = t.byClass("tm-node").find((n) => n.props["aria-pressed"])!;
      const [x, y] = place(g);
      const [vx, vy, vw, vh] = t.viewBox();
      expect(x! + 4).toBeGreaterThan(vx! - 4);
      expect(y! + 4).toBeGreaterThan(vy! - 4);
      expect(x!).toBeLessThan(vx! + vw!);
      expect(y!).toBeLessThan(vy! + vh!);
      seen.add(t.selected()!);
    }
    expect(seen.size).toBe(6);
    t.dispose();
  });

  it("starts at the focused card when the map is too small to read", async () => {
    box = { left: 0, top: 0, width: 200, height: 2000 };
    const t = mount({ focusId: ext.id, groupBy: "role" });
    await tick();
    const [x] = place(t.card(ext));
    const [vx, , vw] = t.viewBox();
    expect(x!).toBeGreaterThanOrEqual(vx!);
    expect(x!).toBeLessThan(vx! + vw!);
    t.dispose();
  });

  it("starts at the first card when a map too big to read has no arrows", async () => {
    box = { left: 0, top: 0, width: 100, height: 60 };
    const t = mount({ nodes: Array.from({ length: 12 }, (_, i) => wl("shop", `lone${i}`)), edges: [] });
    await tick();
    const [vx, vy, vw, vh] = t.viewBox();
    const [x, y] = place(t.byClass("tm-node").find((n) => n.props["aria-pressed"])!);
    expect(vw!).toBeCloseTo(100 / 0.7, 0);
    expect(x!).toBeLessThan(vx! + vw!);
    expect(y!).toBeLessThan(vy! + vh!);
    t.dispose();
  });

  it("steps back the cards not linked to the pointed one, and only for a mouse", async () => {
    const t = mount();
    await tick();
    t.card(web).props.onPointerEnter(ev({ pointerType: "touch" }));
    expect(t.byClass("tm-node").some((n) => n.props.classList?.["tm-node-away"])).toBe(false);
    t.card(web).props.onPointerEnter(ev({ pointerType: "mouse" }));
    const cls = (n: TrafficNode, c: string) => t.card(n).props.classList[c];
    expect(cls(pay, "tm-node-linked")).toBe(true);
    expect(cls(db, "tm-node-away")).toBe(true);
    expect(cls(web, "tm-node-linked")).toBe(false);
    expect(t.byClass("tm-edge").filter((e) => e.props.classList["tm-edge-hot"])).toHaveLength(2);
    expect(t.byClass("tm-edge").filter((e) => e.props.classList["tm-edge-run"])).toHaveLength(2);
    t.card(web).props.onPointerLeave();
    expect(cls(db, "tm-node-away")).toBe(false);
    // A card that is gone no longer holds the highlight.
    t.card(web).props.onPointerEnter(ev({ pointerType: "mouse" }));
    t.setNodes([pay, db, ext]);
    expect(cls(db, "tm-node-away")).toBe(false);
    t.dispose();
  });

  it("a click picks a card and opens its details a moment later; a double click focuses it", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const t = mount();
    await vi.advanceTimersByTimeAsync(0);
    t.card(pay).props.onFocus();
    expect(t.selected()).toBe(pay.id);
    t.card(web).props.onClick(ev());
    expect(t.calls.pick).toHaveBeenLastCalledWith(web.id, undefined);
    // Picked and selected: the rest steps back.
    expect(t.card(db).props.classList["tm-node-away"]).toBe(true);
    await vi.advanceTimersByTimeAsync(300);
    expect(t.calls.pick).toHaveBeenLastCalledWith(web.id, true);
    t.calls.pick.mockClear();
    t.card(pay).props.onClick(ev());
    t.card(pay).props.onDblClick(ev());
    await vi.advanceTimersByTimeAsync(300);
    expect(t.calls.focus).toHaveBeenCalledWith(pay);
    expect(t.calls.pick).toHaveBeenCalledTimes(1);
    // With the details open there is nothing left to open.
    t.setSideOpen(true);
    await vi.advanceTimersByTimeAsync(10);
    t.calls.pick.mockClear();
    t.card(web).props.onClick(ev());
    await vi.advanceTimersByTimeAsync(300);
    expect(t.calls.pick).toHaveBeenCalledTimes(1);
    t.dispose();
    expect(disconnected).toBe(1);
  });

  it("keeps the map's size while the details are open and fits again afterwards", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const t = mount();
    await vi.advanceTimersByTimeAsync(0);
    const fit = t.viewBox();
    t.setSideOpen(true);
    box = { ...BOX, width: 600 };
    await vi.advanceTimersByTimeAsync(10);
    const open = t.viewBox();
    // Same scale, the left edge where it was.
    expect(open[2]!).toBeCloseTo((fit[2]! * 600) / 1000, 0);
    expect(open[0]!).toBeCloseTo(fit[0]!, 0);
    t.setSideOpen(false);
    box = { ...BOX };
    resize();
    expect(t.viewBox()[2]!).toBeCloseTo(fit[2]!, 0);
    // Zoomed by the user while open: that view stays.
    t.setSideOpen(true);
    await vi.advanceTimersByTimeAsync(10);
    key(t, "+");
    const zoomed = t.viewBox();
    t.setSideOpen(false);
    expect(t.viewBox()).toEqual(zoomed);
    // Already zoomed when the details open: nothing changes.
    t.setSideOpen(true);
    await vi.advanceTimersByTimeAsync(10);
    expect(t.viewBox()).toEqual(zoomed);
    t.dispose();
  });

  it("scrolls the picked card out from under the details that open", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const t = mount({ groupBy: "role" });
    await vi.advanceTimersByTimeAsync(0);
    const far = t.byClass("tm-node").reduce((a, b) => (place(b)[0]! > place(a)[0]! ? b : a));
    far.props.onClick(ev());
    t.setSideOpen(true);
    box = { ...BOX, width: 300 };
    await vi.advanceTimersByTimeAsync(10);
    const [vx, , vw] = t.viewBox();
    const r = findAll(far, "rect")[0]!.props;
    expect(r.x + r.width).toBeLessThanOrEqual(vx! + vw!);
    t.dispose();
  });

  it("a click beside the cards drops the pick; a pan does not", async () => {
    const t = mount({ picked: web.id });
    await tick();
    const svg = t.svg();
    // A press on a card is the card's.
    svg.props.onPointerDown(ev({ target: { closest: () => ({}) } }));
    svg.props.onPointerUp(ev());
    expect(t.calls.pick).not.toHaveBeenCalled();
    svg.props.onPointerDown(ev());
    svg.props.onPointerUp(ev());
    expect(t.calls.pick).toHaveBeenLastCalledWith(null, undefined);
    t.calls.pick.mockClear();
    const before = t.viewBox();
    svg.props.onPointerDown(ev({ clientX: 100, clientY: 100 }));
    svg.props.onPointerMove(ev({ clientX: 160, clientY: 100 }));
    svg.props.onPointerUp(ev());
    expect(t.calls.pick).not.toHaveBeenCalled();
    expect(t.viewBox()[0]!).toBeLessThan(before[0]!);
    expect(svgExtra.releasePointerCapture).toHaveBeenCalled();
    // A press that hardly moves is still a click.
    svg.props.onPointerDown(ev({ clientX: 10 }));
    svg.props.onPointerMove(ev({ clientX: 12 }));
    svg.props.onPointerUp(ev());
    expect(t.calls.pick).toHaveBeenLastCalledWith(null, undefined);
    // A move without a press changes nothing.
    const now = t.viewBox();
    svg.props.onPointerMove(ev({ clientX: 500 }));
    expect(t.viewBox()).toEqual(now);
    t.dispose();
  });

  it("moves the drawn picture while panning and zooming, and draws the map again once at the end", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const style = { transform: "" };
    const cls = new Set<string>();
    Object.assign(svgExtra, { style, classList: { add: (c: string) => cls.add(c), remove: (c: string) => cls.delete(c) } });
    const t = mount();
    await vi.advanceTimersByTimeAsync(0);
    const svg = t.svg();
    const before = t.viewBox();
    svg.props.onPointerDown(ev({ clientX: 100, clientY: 100 }));
    svg.props.onPointerMove(ev({ clientX: 130, clientY: 100 }));
    svg.props.onPointerMove(ev({ clientX: 160, clientY: 100 }));
    expect(frames).toHaveLength(1);
    frames.shift()!();
    expect(style.transform).toMatch(/^translate\((60|59\.9+\d*|60\.0+\d*)px, 0px\) scale\(1\)$/);
    expect(cls.has("tm-gliding")).toBe(true);
    expect(t.viewBox()).toEqual(before);
    svg.props.onPointerUp(ev());
    expect(style.transform).toBe("");
    expect(cls.size).toBe(0);
    expect(t.viewBox()[0]!).toBeLessThan(before[0]!);
    // The wheel: steps add up, and the map is drawn when it stops.
    const panned = t.viewBox();
    svg.props.onWheel(ev({ deltaY: -1 }));
    svg.props.onWheel(ev({ deltaY: -1 }));
    frames.shift()!();
    expect(style.transform).toContain(`scale(${1.15 * 1.15}`.slice(0, 10));
    expect(t.viewBox()).toEqual(panned);
    await vi.advanceTimersByTimeAsync(200);
    expect(t.viewBox()[2]!).toBeCloseTo(panned[2]! / 1.15 / 1.15, 0);
    // Gone in the middle of it: no frame is left behind.
    svg.props.onWheel(ev({ deltaY: -1 }));
    t.dispose();
    expect(cancelled).toBeGreaterThan(0);
  });

  it("drags a card to a new place and does not open it", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const t = mount();
    await vi.advanceTimersByTimeAsync(0);
    const svg = t.svg();
    const [x, y] = place(t.card(web));
    t.card(web).props.onPointerDown(ev({ clientX: 10, clientY: 10 }));
    svg.props.onPointerMove(ev({ clientX: 12, clientY: 10 }));
    expect(svg.props.classList?.["tm-moving"]).toBeFalsy();
    svg.props.onPointerMove(ev({ clientX: 80, clientY: 90 }));
    expect(svg.props.classList["tm-moving"]).toBe(true);
    // Later moves are drawn once per frame.
    svg.props.onPointerMove(ev({ clientX: 90, clientY: 100 }));
    svg.props.onPointerMove(ev({ clientX: 100, clientY: 110 }));
    expect(frames).toHaveLength(1);
    frames.shift()!();
    expect(place(t.card(web))).not.toEqual([x, y]);
    svg.props.onPointerUp(ev());
    expect(t.calls.moved).toHaveBeenCalledTimes(1);
    expect(t.moved().cards).toHaveProperty(web.id);
    expect(svg.props.classList["tm-moving"]).toBe(false);
    // The click that ends the drag opens nothing.
    t.calls.pick.mockClear();
    t.card(web).props.onClick(ev());
    await vi.advanceTimersByTimeAsync(300);
    expect(t.calls.pick.mock.calls.map((c) => c[1])).not.toContain(true);
    // Reset: the first arrangement again.
    t.setMoved(NOT_MOVED);
    expect(place(t.card(web))).toEqual([x, y]);
    t.dispose();
  });

  it("drags a namespace panel; a cancelled drag puts it back", async () => {
    const t = mount();
    await tick();
    const svg = t.svg();
    const grip = () => t.head("ns:shop").find((n) => n.props.class === "tm-zone-head")!;
    const [x, y] = place(t.card(web));
    grip().props.onPointerDown(ev());
    svg.props.onPointerMove(ev({ clientX: -40, clientY: 500 }));
    const e = ev();
    t.card(web).props.onPointerEnter({ ...e, pointerType: "mouse" });
    expect(t.card(db).props.classList["tm-node-away"]).toBe(false);
    svg.props.onPointerUp(ev({ type: "pointercancel" }));
    expect(t.calls.moved).toHaveBeenLastCalledWith(NOT_MOVED);
    expect(place(t.card(web))).toEqual([x, y]);
    grip().props.onPointerDown(ev());
    svg.props.onPointerMove(ev({ clientX: 0, clientY: 900 }));
    svg.props.onPointerUp(ev());
    expect(t.moved().groups).toHaveProperty("ns:shop");
    expect(place(t.card(web))[1]!).toBeGreaterThan(y!);
    t.dispose();
  });

  it("forgets a press let go outside, ignores other buttons, and cancels its frame on leave", async () => {
    const t = mount();
    await tick();
    const svg = t.svg();
    t.card(web).props.onPointerDown(ev({ button: 2 }));
    svg.props.onPointerMove(ev({ clientX: 100 }));
    t.card(web).props.onPointerDown(ev());
    svg.props.onPointerMove(ev({ clientX: 100, buttons: 0 }));
    expect(svg.props.classList?.["tm-moving"]).toBeFalsy();
    t.card(web).props.onPointerDown(ev());
    svg.props.onPointerMove(ev({ clientX: 50 }));
    svg.props.onPointerMove(ev({ clientX: 60 }));
    t.dispose();
    expect(cancelled).toBe(1);
  });

  it("draws no frame once the drag already ended", async () => {
    const t = mount();
    await tick();
    const svg = t.svg();
    t.card(web).props.onPointerDown(ev());
    svg.props.onPointerMove(ev({ clientX: 50 }));
    svg.props.onPointerMove(ev({ clientX: 60 }));
    svg.props.onPointerUp(ev());
    frames.shift()!();
    expect(svg.props.classList["tm-moving"]).toBe(false);
    t.dispose();
  });

  it("moves panels and cards with Shift and the arrows, and from the panel title", async () => {
    const t = mount();
    await tick();
    const id = t.selected()!;
    const e = key(t, "ArrowRight", { shiftKey: true });
    expect(e.preventDefault).toHaveBeenCalled();
    expect(t.calls.moved).toHaveBeenCalledTimes(1);
    expect(t.selected()).toBe(id);
    const grip = t.head("ns:shop").find((n) => n.props.class === "tm-zone-head")!;
    grip.props.onKeyDown(ev({ key: "ArrowDown" }));
    expect(t.calls.moved).toHaveBeenCalledTimes(2);
    const enter = ev({ key: "Enter" });
    grip.props.onKeyDown(enter);
    expect(enter.stopPropagation).toHaveBeenCalled();
    const other = ev({ key: "x" });
    grip.props.onKeyDown(other);
    expect(other.stopPropagation).not.toHaveBeenCalled();
    expect(grip.props["aria-label"]).toContain("Namespace shop, 3 shown");
    expect(t.head("external").find((n) => n.props.class === "tm-zone-head")!.props["aria-label"]).toContain("shown: drag");
    t.dispose();
  });

  it("by role there is nothing to move", async () => {
    const t = mount({ groupBy: "role" });
    await tick();
    t.card(web).props.onPointerDown(ev());
    t.svg().props.onPointerMove(ev({ clientX: 100 }));
    key(t, "ArrowDown", { shiftKey: true });
    expect(t.calls.moved).not.toHaveBeenCalled();
    t.dispose();
  });

  it("hides another namespace from its panel, not the one of the route", async () => {
    const t = mount({ routeNs: "shop" });
    await tick();
    expect(t.head("ns:shop").some((n) => n.props.class === "tm-zone-btn")).toBe(false);
    const btn = t.head("ns:data").find((n) => n.props.class === "tm-zone-btn")!;
    const e = ev();
    btn.props.onClick(e);
    expect(t.calls.hide).toHaveBeenCalledWith("data");
    expect(e.stopPropagation).toHaveBeenCalled();
    t.dispose();
  });

  it("keeps the selected card under the eye when a refresh moves it", async () => {
    const t = mount({ groupBy: "role", selectedNodeId: pay.id });
    await tick();
    key(t, "+");
    const at = () => {
      const [x, y] = place(t.card(pay));
      const [vx, vy] = t.viewBox();
      return [x! - vx!, y! - vy!];
    };
    const before = at();
    const front = wl("edge", "traefik");
    t.setNodes([...NODES, front]);
    t.setEdges([...EDGES, call(front, web)]);
    expect(at()[0]).toBeCloseTo(before[0]!, 0);
    expect(at()[1]).toBeCloseTo(before[1]!, 0);
    // Without the selected card any card that stayed serves.
    t.setSelected(null);
    t.setSelected("gone");
    t.setNodes(NODES);
    t.setEdges(EDGES);
    expect(t.viewBox()).toHaveLength(4);
    // Nothing in common: the view stays as it is.
    const view = t.viewBox();
    t.setNodes([wl("x", "y")]);
    t.setEdges([]);
    expect(t.viewBox()).toEqual(view);
    t.dispose();
  });

  it("starts over at a new scope or grouping, and ignores a second report of the same size", async () => {
    const t = mount();
    await tick();
    const fit = t.viewBox();
    key(t, "+");
    resize();
    t.setScope("s2");
    await tick();
    expect(t.viewBox()).toEqual(fit);
    t.setBy("role");
    expect(t.byClass("tm-zone-hint").length).toBeGreaterThan(0);
    t.dispose();
  });

  it("hands out the image of the whole map and takes it back", async () => {
    const t = mount();
    await tick();
    const make = t.image()!;
    await make("title", "note");
    expect(h.png).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({ width: expect.any(Number), height: expect.any(Number) }), "title", "note");
    t.dispose();
    expect(t.image()).toBeUndefined();
  });

  it("works without ResizeObserver", async () => {
    vi.stubGlobal("ResizeObserver", undefined);
    const t = mount();
    await tick();
    expect(t.viewBox()[2]!).toBeGreaterThan(0);
    // With no size measured there is nothing to scroll; the keys still walk the cards.
    const first = t.selected();
    key(t, "ArrowRight");
    key(t, "j");
    expect(t.selected()).not.toBe(first);
    t.dispose();
  });
});
