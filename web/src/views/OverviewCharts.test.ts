// The overview's small charts, mounted alone: their text, labels and clicks.
import { describe, expect, it, vi } from "vitest";
import type { Kpi } from "../overview";
import { ONLY_FAILING } from "../overview";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { Badges, Columns, Gauge, KpiStrip, MiniBar, ReasonChips, StackBar } from "./OverviewCharts";

function mount(C: (p: any) => any, props: Record<string, unknown>): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(C as any, props as any) as any, root);
  return { root, dispose };
}
const ev = () => ({ preventDefault: vi.fn(), stopPropagation: vi.fn() });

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
      { key: "pods", label: "Pods", value: "4", level: "warn", title: "Pods running" },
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
    t.dispose();
  });

  it("Gauge: used over allocatable, the requests tick when known", () => {
    const g = mount(Gauge, { label: "CPU", used: 1, alloc: 4, req: 6, text: "1/4 cores", level: "warn" });
    const root = findAll(g.root, "span")[0]!;
    expect(root.props["aria-label"]).toBe("CPU: 1/4 cores");
    expect(findAll(g.root, "i")[0]!.props.style).toEqual({ width: "25%" });
    const tick = findAll(g.root, "b")[0]!;
    expect(tick.props.title).toBe("requests 100%");
    expect(tick.props.style).toEqual({ left: "100%" });
    g.dispose();
    // No allocatable: an empty bar and no tick, even with requests.
    const z = mount(Gauge, { label: "MEM", used: 5, alloc: 0, req: 1, text: "?", level: "dim" });
    expect(findAll(z.root, "i")[0]!.props.style).toEqual({ width: "0%" });
    expect(findAll(z.root, "b")).toHaveLength(0);
    z.dispose();
    const n = mount(Gauge, { label: "MEM", used: 1, alloc: 2, text: "1/2", level: "ok" });
    expect(findAll(n.root, "b")).toHaveLength(0);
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
    expect(findAll(t.root, "title").map(textOf)).toEqual(["Running: 3 of 4", "Failed: 1 of 4"]);
    const legend = findAll(t.root, "span").filter((s) => s.props.classList && "ov-zero" in s.props.classList);
    expect(legend.map((s) => s.props.classList["ov-zero"])).toEqual([false, true, false]);
    expect(textOf(legend[0]!)).toBe("Running 3");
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
