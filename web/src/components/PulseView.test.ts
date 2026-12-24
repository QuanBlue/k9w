import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import type { Node as BaseNode } from "../test/renderer";
import type { Usage } from "./Header";

const domState = vi.hoisted(() => ({
  boxWidth: 320,
  boxHeight: 54,
  probeWidth: 80, // 8px per char
  lineHeight: "18px",
  roCallbacks: [] as (() => void)[],
  roDisconnect: vi.fn(),
}));

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as BaseNode & {
        clientWidth: number;
        clientHeight: number;
        getBoundingClientRect: () => { width: number };
      };
      Object.defineProperties(n, {
        clientWidth: { get: () => domState.boxWidth, configurable: true },
        clientHeight: { get: () => domState.boxHeight, configurable: true },
      });
      n.getBoundingClientRect = () => ({ width: domState.probeWidth });
      return n;
    },
  };
});

import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { Meter, Pulse } from "./Pulse";

beforeEach(() => {
  domState.boxWidth = 320;
  domState.boxHeight = 54;
  domState.probeWidth = 80;
  domState.lineHeight = "18px";
  domState.roCallbacks = [];
  domState.roDisconnect = vi.fn();
  vi.stubGlobal("getComputedStyle", () => ({ lineHeight: domState.lineHeight }));
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(cb: () => void) {
        domState.roCallbacks.push(cb);
      }
      observe() {}
      disconnect() {
        domState.roDisconnect();
      }
    },
  );
});

afterEach(() => vi.unstubAllGlobals());

describe("Meter", () => {
  it("renders htop meter for known, zero, and null values", () => {
    const r1 = createNode("root");
    const d1 = render(
      () => createComponent(Meter as any, { name: "CPU", samples: [10, 20, 75], now: 75 }) as any,
      r1,
    );
    expect(textOf(r1)).toContain("75%");
    expect(r1.kids[0]!.props.class).toContain("pl-warn");
    expect(r1.kids[0]!.props["aria-label"]).toContain("CPU 75%");
    d1();

    const r2 = createNode("root");
    const d2 = render(
      () => createComponent(Meter as any, { name: "MEM", samples: [null], now: null }) as any,
      r2,
    );
    expect(textOf(r2)).toContain("n/a");
    expect(r2.kids[0]!.props.class).toContain("pl-na");
    d2();

    const r3 = createNode("root");
    const d3 = render(
      () => createComponent(Meter as any, { name: "CPU", samples: [0], now: null }) as any,
      r3,
    );
    expect(textOf(r3)).toContain("0%");
    d3();
  });
});

describe("Pulse", () => {
  it("hides charts when narrow, draws SVG dot paths when wide, shows collecting and n/a states", () => {
    const root = createNode("root");
    let setHistory!: (h: Usage[]) => void;
    const dispose = render(() => {
      const [history, setH] = createSignal<Usage[]>([]);
      setHistory = setH;
      return createComponent(Pulse as any, {
        get history() {
          return history();
        },
      }) as any;
    }, root);

    // Narrow initially (wide=false) -> nothing rendered inside
    expect(findAll(root, "svg")).toHaveLength(0);

    // Trigger outer ResizeObserver with wide width (>= PULSE_MIN_WIDTH)
    domState.boxWidth = 400;
    domState.roCallbacks[0]!();
    // Moving mouse over plot before Metric ResizeObserver runs hits !gg guard cleanly
    const cpuPlotEarly = findAll(root, "div").find((d) => d.props.class === "pulse-plot")!;
    cpuPlotEarly.props.onMouseMove({ clientX: 10, clientY: 10 });
    expect(findAll(root, "span").some((s) => s.props.class === "pulse-tip")).toBe(false);
    // Now Metric components mounted and registered their ResizeObservers; trigger them with empty history
    domState.roCallbacks.slice(1).forEach((cb) => cb());
    expect(findAll(root, "svg")).toHaveLength(2);
    expect(textOf(root)).toContain("collecting…");

    // Provide real CPU/MEM samples across ok/warn/hot/null levels
    setHistory([
      { cpu: null, mem: 10 },
      { cpu: 25, mem: 75 },
      { cpu: 95, mem: 40 },
    ]);
    expect(textOf(root)).toContain("95%");
    expect(textOf(root)).toContain("last");
    const paths = findAll(root, "path");
    expect(paths.some((p) => p.props.class === "pd-hot" && p.props.d.length > 0)).toBe(true);
    expect(paths.some((p) => p.props.class === "pd-off" && p.props.d.length > 0)).toBe(true);

    // Native title lives on .pulse-head (not <figure>) so .pulse-plot only shows the fixed cursor-following .pulse-tip
    const fig = findAll(root, "figure").find((f) => f.props["data-metric"] === "cpu")!;
    expect(fig.props.title).toBeUndefined();
    const figHead = findAll(fig, "figcaption")[0]!;
    expect(figHead.props.title).toContain("CPU in use");
    const cpuPlot = findAll(root, "div").find((d) => d.props.class === "pulse-plot")!;
    // Hovering left empty column (c.v === null) leaves hovered() undefined
    cpuPlot.props.onMouseMove({ clientX: 0, clientY: 24 });
    expect(findAll(root, "span").some((s) => s.props.class === "pulse-tip")).toBe(false);
    cpuPlot.props.onMouseMove({ clientX: 398, clientY: 24 });
    expect(findAll(root, "line").some((l) => l.props.class === "pd-cursor")).toBe(true);
    const ptip = findAll(root, "span").find((s) => s.props.class === "pulse-tip")!;
    expect(ptip.props.style.position).toBe("fixed");
    expect(textOf(ptip)).toBe("CPU 95% · now");
    // An event without a pointer position pins the tip to the side away from the hovered column.
    cpuPlot.props.onMouseMove({ clientX: 398 });
    expect(findAll(root, "span").find((s) => s.props.class === "pulse-tip")!.props.style).toEqual({ left: "4px" });
    setHistory(Array.from({ length: 300 }, () => ({ cpu: 50, mem: 10 })));
    cpuPlot.props.onMouseMove({ clientX: 0 });
    expect(findAll(root, "span").find((s) => s.props.class === "pulse-tip")!.props.style).toEqual({ right: "4px" });
    cpuPlot.props.onMouseLeave();
    expect(findAll(root, "span").some((s) => s.props.class === "pulse-tip")).toBe(false);

    // Fallback when history has only nulls (metrics-server unavailable)
    setHistory([{ cpu: null, mem: null }]);
    // The charts stay, empty, and say n/a (why is in their tooltip).
    expect(textOf(root)).toContain("CPU n/a");
    expect(textOf(root)).toContain("Memory n/a");

    // Zero lineHeight fallback ("normal" -> NaN -> 18) and zero width returns undefined graph
    setHistory([{ cpu: 50, mem: 50 }]);
    domState.lineHeight = "normal";
    domState.boxWidth = 0;
    domState.roCallbacks.slice(1).forEach((cb) => cb());

    dispose();
    expect(domState.roDisconnect).toHaveBeenCalled();
  });
});
