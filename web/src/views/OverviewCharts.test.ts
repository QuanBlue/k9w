// The overview's small charts, mounted alone: their text, labels and clicks.
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Kpi } from "../overview";
import { ONLY_FAILING } from "../overview";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { Badges, Columns, Gauge, KpiStrip, MiniBar, ReasonChips, StackBar, Timeline, type SlotInfo } from "./OverviewCharts";

// The tooltip of the timeline is portalled to the body in the app; here it stays in place.
vi.mock("solid-js/web", async (orig) => ({ ...(await orig<typeof import("solid-js/web")>()), Portal: (p: { children: unknown }) => p.children }));
// Elements with a style and a querySelector, as the timeline's tooltip needs.
vi.mock("../test/renderer", async (orig) => {
  const r = await orig<typeof import("../test/renderer")>();
  return { ...r, createElement: (tag: string) => Object.assign(r.createElement(tag), { style: {}, querySelector: () => null }) };
});

function mount(C: (p: any) => any, props: Record<string, unknown>): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(C as any, props as any) as any, root);
  return { root, dispose };
}
const ev = (more: Record<string, unknown> = {}) => ({ preventDefault: vi.fn(), stopPropagation: vi.fn(), ...more });

describe("overview charts", () => {
  it("MiniBar: the share as a width, clamped; the level and class when given", () => {
    const a = mount(MiniBar, { share: 1.7 });
    const bar = findAll(a.root, "span")[0]!;
    expect(bar.props.class).toBe("ov-minibar ");
    expect(bar.props.classList).toEqual({ "lv-undefined": false });
    expect(findAll(a.root, "i")[0]!.props.style).toEqual({ width: "100%" });
    a.dispose();
    const b = mount(MiniBar, { share: -1, level: "crit", class: "x" });
    expect(findAll(b.root, "span")[0]!.props.class).toBe("ov-minibar x");
    expect(findAll(b.root, "span")[0]!.props.classList).toEqual({ "lv-crit": true });
    expect(findAll(b.root, "i")[0]!.props.style).toEqual({ width: "0%" });
    b.dispose();
  });

  it("KpiStrip: a tile per item, a gauge only when known, a click picks it", () => {
    const onPick = vi.fn();
    const items: Kpi[] = [
      { key: "cpu", label: "CPU", value: "25%", level: "ok", gauge: 0.25, block: 2, title: "CPU used" },
      { key: "pods", label: "Pods", value: "4", level: "warn", block: 1, title: "Pods running" },
    ];
    const t = mount(KpiStrip, { items, onPick });
    const lis = findAll(t.root, "li");
    expect(lis.map((l) => l.props["data-kpi"])).toEqual(["cpu", "pods"]);
    expect(lis[1]!.props.class).toBe("ov-kpi lv-warn");
    expect(textOf(lis[0]!)).toBe("CPU:25%CPU used");
    expect(findAll(lis[0]!, "i")).toHaveLength(1);
    expect(findAll(lis[1]!, "i")).toHaveLength(0);
    const md = ev();
    lis[1]!.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    lis[1]!.props.onClick();
    expect(onPick).toHaveBeenCalledWith(items[1]);
    lis[1]!.props.onDblClick(); // no onOpen: nothing
    t.dispose();
    const onOpen = vi.fn();
    const o = mount(KpiStrip, { items, onPick, onOpen });
    findAll(o.root, "li")[0]!.props.onDblClick();
    expect(onOpen).toHaveBeenCalledWith(items[0]);
    o.dispose();
  });

  it("Gauge: used over allocatable, the requests tick when known", () => {
    const g = mount(Gauge, { label: "CPU", used: 1, alloc: 4, req: 6, text: "1/4 cores", level: "warn" });
    const root = findAll(g.root, "span")[0]!;
    expect(root.props["aria-label"]).toBe("CPU: 1/4 cores");
    expect(findAll(g.root, "i")[0]!.props.style).toEqual({ width: "25%" });
    const tick = findAll(g.root, "b")[0]!;
    expect(tick.props.title).toBeUndefined();
    expect(tick.props.style).toEqual({ left: "100%" });

    // Hover shows .ov-chart-tip and tracks cursor; leave hides it
    expect(findAll(g.root, "span").find((s) => s.props.class === "ov-chart-tip")).toBeUndefined();
    root.props.onMouseEnter({ clientX: 180, clientY: 240 });
    let gtip = findAll(g.root, "span").find((s) => s.props.class === "ov-chart-tip")!;
    expect(gtip.props.style.position).toBe("fixed");
    expect(textOf(gtip)).toBe("CPU: 1/4 cores · requests 100%");
    root.props.onMouseMove({ clientX: 210, clientY: 250 });
    gtip = findAll(g.root, "span").find((s) => s.props.class === "ov-chart-tip")!;
    expect(gtip.props.style.left).toBe("224px");
    root.props.onMouseLeave();
    expect(findAll(g.root, "span").find((s) => s.props.class === "ov-chart-tip")).toBeUndefined();
    g.dispose();
    // No allocatable: an empty bar and no tick, even with requests.
    const z = mount(Gauge, { label: "MEM", used: 5, alloc: 0, req: 1, text: "?", level: "dim" });
    expect(findAll(z.root, "i")[0]!.props.style).toEqual({ width: "0%" });
    expect(findAll(z.root, "b")).toHaveLength(0);
    z.dispose();
    const n = mount(Gauge, { label: "MEM", used: 1, alloc: 2, text: "1/2", level: "ok" });
    expect(findAll(n.root, "b")).toHaveLength(0);
    findAll(n.root, "span")[0]!.props.onMouseEnter({ clientX: 1, clientY: 1 });
    expect(textOf(findAll(n.root, "span").find((s) => s.props.class === "ov-chart-tip")!)).toBe("MEM: 1/2");
    n.dispose();
  });

  it("StackBar: a rect per non-zero part, every part in the legend", () => {
    const parts = [
      { key: "run", label: "Running", value: 3, color: "var(--ok)" },
      { key: "pend", label: "Pending", value: 0, color: "var(--pending)" },
      { key: "fail", label: "Failed", value: 1, color: "var(--err)" },
    ];
    const t = mount(StackBar, { label: "Pods", parts });
    expect(findAll(t.root, "span")[0]!.props["aria-label"]).toBe("Pods: Running 3, Pending 0, Failed 1");
    const rects = findAll(t.root, "rect");
    expect(rects.map((r) => [r.props.x, r.props.width, r.props.fill])).toEqual([
      [0, 75, "var(--ok)"],
      [75, 25, "var(--err)"],
    ]);
    expect(findAll(t.root, "title")).toHaveLength(0);
    const legend = findAll(t.root, "span").filter((s) => s.props.classList && "ov-zero" in s.props.classList);
    expect(legend.map((s) => s.props.classList["ov-zero"])).toEqual([false, true, false]);
    expect(textOf(legend[0]!)).toBe("Running 3");

    // Hover segment shows .ov-chart-tip with breakdown and fixed cursor coords; leave hides it
    rects[0]!.props.onMouseEnter({ clientX: 160, clientY: 260 });
    const stip = findAll(t.root, "span").find((s) => s.props.class === "ov-chart-tip")!;
    expect(stip.props.style.position).toBe("fixed");
    expect(textOf(stip)).toContain("Running: 3 of 4 (75%)");
    const stackWrap = findAll(t.root, "span")[0]!;
    stackWrap.props.onMouseMove({ clientX: 190, clientY: 270 });
    expect(findAll(t.root, "span").find((s) => s.props.class === "ov-chart-tip")!.props.style.left).toBe("204px");
    stackWrap.props.onMouseLeave();
    expect(findAll(t.root, "span").find((s) => s.props.class === "ov-chart-tip")).toBeUndefined();

    // Legend hover & mousemove/mouseleave for positive and zero parts
    legend[1]!.props.onMouseEnter({ clientX: 110, clientY: 210 });
    legend[1]!.props.onMouseMove({ clientX: 115, clientY: 210 });
    expect(findAll(t.root, "span").find((s) => s.props.class === "ov-chart-tip")).toBeUndefined();
    legend[0]!.props.onMouseEnter({ clientX: 120, clientY: 220 });
    expect(textOf(findAll(t.root, "span").find((s) => s.props.class === "ov-chart-tip")!)).toContain("Running: 3 of 4 (75%)");
    legend[0]!.props.onMouseMove({ clientX: 140, clientY: 230 });
    expect(findAll(t.root, "span").find((s) => s.props.class === "ov-chart-tip")!.props.style.left).toBe("154px");
    legend[0]!.props.onMouseLeave();
    expect(findAll(t.root, "span").find((s) => s.props.class === "ov-chart-tip")).toBeUndefined();
    t.dispose();
  });

  it("Badges: one per item, coloured by level", () => {
    const t = mount(Badges, { items: [{ label: "api", level: "ok" }, { label: "pods", level: "crit" }] });
    const items = findAll(t.root, "span").filter((s) => s.props.role === "listitem");
    expect(items.map((s) => [s.props.class, textOf(s)])).toEqual([
      ["ov-badge lv-ok", "api"],
      ["ov-badge lv-crit", "pods"],
    ]);
    t.dispose();
  });

  it("ReasonChips: shown for several reasons, a preset, or always; the chips toggle", () => {
    const one = [{ reason: "BackOff", count: 2, level: "warn" as const }];
    const two = [...one, { reason: "Cordoned", count: 1, level: "crit" as const }];
    const none = mount(ReasonChips, { items: one, active: "", onPick: vi.fn() });
    expect(findAll(none.root, "button")).toHaveLength(0);
    none.dispose();
    const empty = mount(ReasonChips, { items: [], active: "", onPick: vi.fn(), always: true });
    expect(findAll(empty.root, "button")).toHaveLength(0);
    empty.dispose();
    const always = mount(ReasonChips, { items: one, active: "", onPick: vi.fn(), always: true });
    expect(findAll(always.root, "button").map(textOf)).toEqual(["All 2", "BackOff 2"]);
    always.dispose();

    const onPick = vi.fn();
    const t = mount(ReasonChips, { items: two, active: "", onPick, failing: 3 });
    const btns = findAll(t.root, "button");
    expect(btns.map(textOf)).toEqual(["All 3", "Failing pods 3", "BackOff 2", "Cordoned 1"]);
    expect(btns[0]!.props["aria-pressed"]).toBe(true);
    expect(btns[3]!.props.class).toBe("ov-chip lv-crit");
    for (const b of btns) {
      const md = ev();
      b.props.onMouseDown(md);
      expect(md.preventDefault).toHaveBeenCalled();
    }
    const e = ev();
    btns[0]!.props.onClick(e);
    expect(e.stopPropagation).toHaveBeenCalled();
    btns[1]!.props.onClick(ev());
    btns[2]!.props.onClick(ev());
    expect(onPick.mock.calls.map((c) => c[0])).toEqual(["", ONLY_FAILING, "BackOff"]);
    t.dispose();

    // With a preset on: its chip is pressed and a click turns it off.
    const pick2 = vi.fn();
    const on = mount(ReasonChips, { items: one, active: "BackOff", onPick: pick2, failing: 1 });
    const b2 = findAll(on.root, "button");
    expect(b2.map((b) => b.props["aria-pressed"])).toEqual([false, false, true]);
    b2[2]!.props.onClick(ev());
    on.dispose();
    const onF = mount(ReasonChips, { items: one, active: ONLY_FAILING, onPick: pick2, failing: 1 });
    const b3 = findAll(onF.root, "button");
    expect(b3[1]!.props["aria-pressed"]).toBe(true);
    b3[1]!.props.onClick(ev());
    expect(pick2.mock.calls.map((c) => c[0])).toEqual(["", ""]);
    onF.dispose();
  });

  it("Columns: a column per slot with its time, the total beside", () => {
    const values = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 1];
    const t = mount(Columns, { label: "Warnings", values, color: "red", unit: "events" });
    const svg = findAll(t.root, "svg")[0]!;
    expect(svg.props["aria-label"]).toBe("Warnings per 5 minutes over the last hour, the oldest first: 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 1; 3 in all");
    // The time of a column is the Timeline's tooltip now: a column only holds its slot number, and reports hover and click.
    const slots = findAll(t.root, "g");
    expect(slots.map((g) => g.props["data-slot"])).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11]);
    expect(findAll(t.root, "title")).toHaveLength(0);
    const hits = findAll(t.root, "rect").filter((r) => r.props.class === "ov-cols-hit");
    expect(hits).toHaveLength(12);
    expect(findAll(t.root, "rect").filter((r) => r.props.fill === "red").length).toBeGreaterThan(0);
    expect(textOf(findAll(t.root, "span").find((s) => s.props.class === "ov-cols-total")!)).toBe("3 events");
    t.dispose();
  });
});

describe("overview timeline", () => {
  afterEach(() => vi.unstubAllGlobals());
  const values = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 1];
  const info = vi.fn(
    (i: number): SlotInfo => ({
      window: `slot ${i}`,
      lines: [
        { text: "2 warnings", level: "warn", head: true },
        { text: "BackOff", count: "×2", sub: true },
        { text: "click", dim: true, hint: true },
      ],
    }),
  );
  const tipOf = (root: Node) => findAll(root, "div").find((d) => d.props.class === "ov-tip");
  const boxOf = (root: Node) => findAll(root, "div").find((d) => d.props.class === "ov-timeline")! as any;
  const hitsOf = (root: Node) => findAll(root, "rect").filter((r) => r.props.class === "ov-cols-hit");
  const flush = () => new Promise<void>((r) => queueMicrotask(r));

  it("in a card: both charts stacked; hovering a column shows its tooltip, kept inside the window", async () => {
    const onPick = vi.fn();
    const t = mount(Timeline, { warnings: values, changes: values, pinned: -1, info, onPick });
    const box = boxOf(t.root);
    expect(box.props.classList).toEqual({ "ov-timeline-grow": false, "ov-timeline-side": true });
    expect(findAll(t.root, "div").filter((d) => d.props.class === "ov-tl-pane")).toHaveLength(2);
    expect(tipOf(t.root)).toBeUndefined();
    // The chart and the window it is placed in.
    box.querySelector = (s: string) => (s === ".ov-cols-svg" ? { getBoundingClientRect: () => ({ left: 0, width: 1200 }) } : null);
    box.getBoundingClientRect = () => ({ top: 100, bottom: 130 });
    vi.stubGlobal("window", { innerWidth: 1000, innerHeight: 800 });
    hitsOf(t.root)[3]!.props.onMouseEnter();
    const tip = tipOf(t.root)! as any;
    Object.assign(tip, { offsetWidth: 200, offsetHeight: 50 });
    await flush();
    expect(tip.props["data-slot"]).toBe(3);
    expect(textOf(tip)).toBe("slot 32 warningsBackOff×2click");
    const lines = findAll(tip, "div").filter((d) => String(d.props.class).startsWith("ov-tip-line"));
    expect(lines.map((l) => l.props.class)).toEqual(["ov-tip-line lv-warn", "ov-tip-line lv-ok", "ov-tip-line lv-ok"]);
    expect(lines.map((l) => l.props.classList)).toEqual([
      { "ov-tip-dim": false, "ov-tip-head": true, "ov-tip-sub": false, "ov-tip-hint": false },
      { "ov-tip-dim": false, "ov-tip-head": false, "ov-tip-sub": true, "ov-tip-hint": false },
      { "ov-tip-dim": true, "ov-tip-head": false, "ov-tip-sub": false, "ov-tip-hint": true },
    ]);
    // Centred over slot 3 (x 350), above the chart.
    expect(tip.style).toEqual({ left: "250px", top: "44px" });
    // The last slot near the window's right edge, the chart at the top: inside, below it.
    box.getBoundingClientRect = () => ({ top: 20, bottom: 50 });
    hitsOf(t.root)[11]!.props.onMouseEnter();
    await flush();
    expect(tip.style).toEqual({ left: "796px", top: "56px" });
    // Moving the pointer follows the cursor
    box.props.onMouseMove({ clientX: 400, clientY: 300 });
    await flush();
    expect(tip.style).toEqual({ left: "414px", top: "238px" });
    // A window that reports no size is taken as 1280×800: the tip still flips to the left of the pointer and drops below it.
    vi.stubGlobal("window", { innerWidth: 0, innerHeight: 0 });
    box.props.onMouseMove({ clientX: 1270, clientY: 10 });
    await flush();
    expect(tip.style).toEqual({ left: "1056px", top: "28px" });
    vi.stubGlobal("window", { innerWidth: 1000, innerHeight: 800 });
    box.props.onMouseMove({ clientX: 400, clientY: 300 });
    await flush();
    expect(findAll(t.root, "g").find((g) => g.props["data-slot"] === 11)!.props.classList).toEqual({ hi: true, pinned: false });
    // A click picks the slot, not the card's click.
    const e = ev();
    hitsOf(t.root)[11]!.props.onClick(e);
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(onPick).toHaveBeenCalledWith(11);
    hitsOf(t.root)[12 + 4]!.props.onClick(ev()); // the changes chart
    expect(onPick).toHaveBeenLastCalledWith(4);
    // The pointer leaves: no tooltip, and a placement queued before is dropped.
    hitsOf(t.root)[2]!.props.onMouseEnter();
    box.props.onMouseLeave();
    await flush();
    expect(tipOf(t.root)).toBeUndefined();
    t.dispose();
  });

  it("does not place the tooltip before the chart is drawn", async () => {
    const t = mount(Timeline, { warnings: null, changes: values, pinned: -1, info, onPick: vi.fn() });
    // No warnings (an older server): the changes only.
    expect(findAll(t.root, "span").filter((s) => s.props.class === "ov-cols-label").map(textOf)).toEqual(["Changes"]);
    hitsOf(t.root)[0]!.props.onMouseEnter();
    const tip = tipOf(t.root)! as any;
    await flush();
    expect(tip.style).toEqual({});
    t.dispose();
  });

  it("the arrows move a keyboard cursor over the slots; the mouse, a blur or other keys end it", async () => {
    const onPick = vi.fn();
    const t = mount(Timeline, { warnings: values, changes: values, grow: true, pinned: 5, info, onPick });
    const box = boxOf(t.root);
    hitsOf(t.root)[1]!.props.onClick(ev());
    hitsOf(t.root)[12 + 2]!.props.onClick(ev());
    expect(onPick.mock.calls).toEqual([[1], [2]]);
    // In the full view: side by side, no panes.
    expect(box.props.classList).toEqual({ "ov-timeline-grow": true, "ov-timeline-side": false });
    expect(findAll(t.root, "div").filter((d) => d.props.class === "ov-tl-pane")).toHaveLength(0);
    expect(findAll(t.root, "span").filter((s) => s.props.class === "ov-cols-label").map(textOf)).toEqual(["Warnings", "Changes"]);
    const key = (k: string) => {
      const e = ev({ key: k });
      box.props["on:keydown"](e);
      return e;
    };
    expect(key("Enter").preventDefault).not.toHaveBeenCalled();
    // From nothing, ← starts at the newest slot; the end holds.
    const left = key("ArrowLeft");
    expect(left.preventDefault).toHaveBeenCalled();
    expect(left.stopPropagation).toHaveBeenCalled();
    expect(tipOf(t.root)!.props["data-slot"]).toBe(11);
    key("ArrowRight");
    expect(tipOf(t.root)!.props["data-slot"]).toBe(11);
    key("ArrowLeft");
    expect(tipOf(t.root)!.props["data-slot"]).toBe(10);
    // The pointer leaving does not end a keyboard cursor; moving the mouse, then leaving, does.
    box.props.onMouseLeave();
    expect(tipOf(t.root)!.props["data-slot"]).toBe(10);
    box.props.onMouseMove();
    box.props.onMouseLeave();
    expect(tipOf(t.root)).toBeUndefined();
    key("ArrowLeft");
    box.props.onBlur();
    expect(tipOf(t.root)).toBeUndefined();
    t.dispose();

    // A press focuses the chart for its arrows; from nothing, → starts at the oldest slot.
    const t2 = mount(Timeline, { warnings: values, changes: values, pinned: -1, info, onPick: vi.fn() });
    const b2 = boxOf(t2.root);
    const md = ev();
    b2.focus = vi.fn();
    b2.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    expect(b2.focus).toHaveBeenCalledWith({ preventScroll: true });
    b2.props["on:keydown"](ev({ key: "ArrowRight" }));
    expect(tipOf(t2.root)!.props["data-slot"]).toBe(0);
    b2.props["on:keydown"](ev({ key: "ArrowLeft" }));
    expect(tipOf(t2.root)!.props["data-slot"]).toBe(0);
    t2.dispose();
  });

  it("Columns without handlers: hovering and clicking do nothing", () => {
    const t = mount(Columns, { label: "Changes", values, color: "blue", unit: "changes" });
    const hit = hitsOf(t.root)[0]!;
    hit.props.onMouseEnter();
    const e = ev();
    hit.props.onClick(e);
    expect(e.stopPropagation).toHaveBeenCalled();
    t.dispose();
  });
});
