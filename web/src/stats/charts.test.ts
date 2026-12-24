import { afterEach, describe, expect, it, vi } from "vitest";
import { createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { BarChart, BarList, LineChart, ShareBar } from "./charts";
import { fmtCount, fmtMs } from "./chart";

afterEach(() => vi.unstubAllGlobals());

function mount(fn: () => any): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(fn, root);
  return { root, dispose };
}

function keyEvent(key: string) {
  let prevented = false;
  let stopped = false;
  return {
    key,
    preventDefault: () => (prevented = true),
    stopPropagation: () => (stopped = true),
    get prevented() {
      return prevented;
    },
    get stopped() {
      return stopped;
    },
  };
}

describe("BarChart", () => {
  const times = [Date.UTC(2026, 10, 30, 12, 0) / 1000, Date.UTC(2026, 10, 30, 13, 0) / 1000, Date.UTC(2026, 10, 30, 14, 0) / 1000];

  it("renders empty state when all values are zero", () => {
    const { root, dispose } = mount(() => BarChart({ label: "Turns", times, step: "hour", series: [{ key: "a", label: "A", color: "var(--c1)", values: [0, 0, 0] }], fmt: fmtCount }));
    expect(textOf(root)).toContain("no data yet");
    expect(findAll(root, "svg")).toHaveLength(0);
    dispose();
  });

  it("updates gridline x2, X-axis labels reactively on wide resize, and avoids duplicate integer Y ticks", () => {
    let roCb: (() => void) | undefined;
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          roCb = cb;
        }
        observe() {}
        disconnect() {}
      },
    );

    const { root, dispose } = mount(() =>
      BarChart({
        label: "Security events over time",
        times,
        step: "hour",
        series: [{ key: "bad", label: "Failed", color: "var(--err)", values: [0, 0, 1] }],
        fmt: fmtCount,
      }),
    );

    const wrap = findAll(root, "div").find((n) => n.props.class === "sc-wrap")! as any;
    const gridBefore = findAll(root, "line").filter((l) => l.props.class === "sc-grid");
    expect(gridBefore[0]!.props.x2).toBe(630);
    // Distinct Y-axis labels [0, 1] when max=1 with fmtCount (never duplicate "0")
    expect(findAll(root, "text").filter((t) => t.props["text-anchor"] === "end").map(textOf)).toEqual(["0", "1"]);

    wrap.clientWidth = 1200;
    roCb!();
    const gridAfter = findAll(root, "line").filter((l) => l.props.class === "sc-grid");
    expect(gridAfter[0]!.props.x2).toBe(1190);
    const xTicks = findAll(root, "text").filter((t) => t.props["text-anchor"] === "middle");
    expect(Number(xTicks.at(-1)!.props.x)).toBeGreaterThan(800);
    dispose();
  });

  it("renders stacked bars, handles ResizeObserver, hover, keyboard navigation, and unit suffix", () => {
    let observed: unknown;
    let disconnected = false;
    let roCb: (() => void) | undefined;
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          roCb = cb;
        }
        observe(el: unknown) {
          observed = el;
        }
        disconnect() {
          disconnected = true;
        }
      },
    );

    const { root, dispose } = mount(() =>
      BarChart({
        label: "Tokens",
        times,
        step: "hour",
        series: [
          { key: "in", label: "In", color: "var(--c1)", values: [10, 0, 30] },
          { key: "out", label: "Out", color: "var(--c2)", values: [5, 20] },
        ],
        fmt: fmtCount,
        unit: " tok",
      }),
    );

    const wrap = findAll(root, "div").find((n) => n.props.class === "sc-wrap")!;
    expect(wrap.props["aria-label"]).toBe("Tokens: In 40, Out 25 in total");
    expect(observed).toBe(wrap);

    // Simulate resize measurements
    (wrap as unknown as { clientWidth: number }).clientWidth = 500;
    roCb!();
    expect(findAll(root, "svg")[0]!.props.viewBox).toBe("0 0 500 190");

    (wrap as unknown as { clientWidth: number }).clientWidth = 100;
    roCb!();
    expect(findAll(root, "svg")[0]!.props.viewBox).toBe("0 0 280 190");

    // Hover first column (pct < 50 -> translateX(-12%))
    const hits = findAll(root, "rect").filter((r) => r.props.class === "sc-hit");
    expect(hits).toHaveLength(3);
    hits[0]!.props.onMouseEnter();
    let tip = findAll(root, "div").find((n) => n.props.class === "sc-tip")!;
    expect(tip.props.style.transform).toBe("translateX(-12%)");
    expect(textOf(tip)).toContain("2026-11-30 12:00 UTC");
    expect(textOf(tip)).toContain("In: 10 tok");
    expect(textOf(tip)).toContain("Out: 5 tok");

    // Hover last column (pct >= 50 -> translateX(-88%), missing value in Out -> 0)
    hits[2]!.props.onMouseEnter();
    tip = findAll(root, "div").find((n) => n.props.class === "sc-tip")!;
    expect(tip.props.style.transform).toBe("translateX(-88%)");
    expect(textOf(tip)).toContain("Out: 0 tok");

    // Mouse leave clears tooltip, and pointer move attaches fixed cursor-following positioning
    wrap.props.onMouseLeave();
    expect(findAll(root, "div").find((n) => n.props.class === "sc-tip")).toBeUndefined();
    hits[0]!.props.onMouseEnter({ clientX: 200, clientY: 300 });
    tip = findAll(root, "div").find((n) => n.props.class === "sc-tip")!;
    expect(tip.props.style.position).toBe("fixed");
    wrap.props.onMouseMove({ clientX: 250, clientY: 320 });
    tip = findAll(root, "div").find((n) => n.props.class === "sc-tip")!;
    expect(tip.props.style.left).toBe("264px");
    wrap.props.onMouseLeave();
    expect(findAll(root, "div").find((n) => n.props.class === "sc-tip")).toBeUndefined();

    // Keyboard: non-arrow ignored
    const enter = keyEvent("Enter");
    wrap.props.onKeyDown(enter);
    expect(enter.prevented).toBe(false);
    expect(findAll(root, "div").find((n) => n.props.class === "sc-tip")).toBeUndefined();

    // ArrowRight from null selects index 0
    const right = keyEvent("ArrowRight");
    wrap.props.onKeyDown(right);
    expect(right.prevented && right.stopped).toBe(true);
    expect(textOf(findAll(root, "div").find((n) => n.props.class === "sc-tip")!)).toContain("12:00 UTC");

    // ArrowRight moves to index 1
    wrap.props.onKeyDown(keyEvent("ArrowRight"));
    expect(textOf(findAll(root, "div").find((n) => n.props.class === "sc-tip")!)).toContain("13:00 UTC");

    // Blur clears tooltip
    wrap.props.onBlur();
    expect(findAll(root, "div").find((n) => n.props.class === "sc-tip")).toBeUndefined();

    // ArrowLeft from null selects last index (2)
    wrap.props.onKeyDown(keyEvent("ArrowLeft"));
    expect(textOf(findAll(root, "div").find((n) => n.props.class === "sc-tip")!)).toContain("14:00 UTC");

    dispose();
    expect(disconnected).toBe(true);
  });

  it("works without ResizeObserver and with day step", () => {
    vi.stubGlobal("ResizeObserver", undefined);
    const dayTimes = [Date.UTC(2026, 10, 29) / 1000, Date.UTC(2026, 10, 30) / 1000];
    const { root, dispose } = mount(() =>
      BarChart({
        label: "Daily",
        times: dayTimes,
        step: "day",
        series: [{ key: "q", label: "Q", color: "var(--c1)", values: [4, 6] }],
        fmt: fmtCount,
      }),
    );
    const hits = findAll(root, "rect").filter((r) => r.props.class === "sc-hit");
    hits[0]!.props.onMouseEnter();
    expect(textOf(findAll(root, "div").find((n) => n.props.class === "sc-tip")!)).toContain("Q: 4");
    expect(textOf(root)).toContain("11-30");
    dispose();
  });
});

describe("LineChart", () => {
  const times = [Date.UTC(2026, 10, 29) / 1000, Date.UTC(2026, 10, 30) / 1000];

  it("renders empty state when all values are null or zero", () => {
    const { root, dispose } = mount(() =>
      LineChart({
        label: "Latency",
        times,
        step: "day",
        lines: [{ key: "p50", label: "p50", color: "var(--c1)", values: [null, 0] }],
        fmt: fmtMs,
      }),
    );
    expect(textOf(root)).toContain("no data yet");
    dispose();
  });

  it("renders lines, dots for positive values, and tooltip showing no data for nulls", () => {
    const { root, dispose } = mount(() =>
      LineChart({
        label: "Latency",
        times,
        step: "day",
        lines: [
          { key: "p50", label: "p50", color: "var(--c1)", values: [500, null] },
          { key: "p95", label: "p95", color: "var(--c2)", values: [1200, 2400] },
        ],
        fmt: fmtMs,
      }),
    );
    const wrap = findAll(root, "div").find((n) => n.props.class === "sc-wrap")!;
    expect(wrap.props["aria-label"]).toBe("Latency: p50, p95");
    expect(findAll(root, "path")).toHaveLength(2);
    // 3 non-null positive points -> 3 circles
    expect(findAll(root, "circle")).toHaveLength(3);

    const hits = findAll(root, "rect").filter((r) => r.props.class === "sc-hit");
    hits[1]!.props.onMouseEnter({ clientX: 300, clientY: 280 });
    const tip = findAll(root, "div").find((n) => n.props.class === "sc-tip")!;
    expect(tip.props.style.position).toBe("fixed");
    expect(textOf(tip)).toContain("2026-11-30 (UTC day)");
    expect(textOf(tip)).toContain("p50: no data");
    expect(textOf(tip)).toContain("p95: 2.4s");

    wrap.props.onMouseMove({ clientX: 320, clientY: 290 });
    expect(findAll(root, "div").find((n) => n.props.class === "sc-tip")!.props.style.left).toBe("334px");
    wrap.props.onMouseLeave();
    expect(findAll(root, "div").find((n) => n.props.class === "sc-tip")).toBeUndefined();
    wrap.props.onBlur();
    dispose();
  });
});

describe("ShareBar", () => {
  it("renders custom empty text when total is zero", () => {
    const { root, dispose } = mount(() =>
      ShareBar({
        label: "Outcomes",
        parts: [{ key: "ok", label: "Done", color: "var(--ok)", value: 0 }],
        empty: "no turns",
      }),
    );
    expect(textOf(root)).toContain("no turns");
    dispose();
  });

  it("renders segments for positive parts and marks zero parts in legend", () => {
    const { root, dispose } = mount(() =>
      ShareBar({
        label: "Outcomes",
        parts: [
          { key: "ok", label: "Done", color: "var(--ok)", value: 3 },
          { key: "err", label: "Failed", color: "var(--err)", value: 1 },
          { key: "cancel", label: "Cancelled", color: "var(--dim)", value: 0 },
        ],
      }),
    );
    const svg = findAll(root, "svg")[0]!;
    expect(svg.props["aria-label"]).toBe("Outcomes: Done 75%, Failed 25%");
    const rects = findAll(root, "rect");
    expect(rects).toHaveLength(2);
    expect(rects[0]!.props.width).toBe(75);
    expect(rects[1]!.props.x).toBe(75);
    expect(findAll(root, "title")).toHaveLength(0);

    const items = findAll(root, "li");
    expect(items).toHaveLength(3);
    expect(items[0]!.props.classList).toEqual({ "sc-zero": false });
    expect(items[2]!.props.classList).toEqual({ "sc-zero": true });

    // Hovering a positive segment shows fixed cursor-following share tooltip; zero legend item does not; mouseleave clears
    expect(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-share"))).toBeUndefined();
    rects[0]!.props.onMouseEnter({ clientX: 160, clientY: 220 });
    const tip = findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-share"))!;
    expect(tip).toBeDefined();
    expect(tip.props.style.position).toBe("fixed");
    expect(textOf(tip)).toContain("Done: 3 / 4 (75%)");
    const shareWrap = findAll(root, "div").find((d) => d.props.class === "sc-share-wrap")!;
    shareWrap.props.onMouseMove({ clientX: 180, clientY: 230 });
    expect(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-share"))!.props.style.left).toBe("194px");
    shareWrap.props.onMouseLeave();
    expect(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-share"))).toBeUndefined();
    items[2]!.props.onMouseEnter();
    items[2]!.props.onMouseMove({ clientX: 150, clientY: 210 });
    expect(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-share"))).toBeUndefined();
    items[0]!.props.onMouseEnter({ clientX: 100, clientY: 200 });
    expect(textOf(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-share"))!)).toContain("Done: 3 / 4 (75%)");
    items[0]!.props.onMouseMove({ clientX: 120, clientY: 210 });
    expect(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-share"))!.props.style.left).toBe("134px");
    items[0]!.props.onMouseLeave();
    expect(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-share"))).toBeUndefined();
    dispose();
  });
});

describe("BarList", () => {
  it("renders empty fallback when there are no rows", () => {
    const { root, dispose } = mount(() => BarList({ label: "Users", rows: [], color: "var(--c1)", empty: "nobody" }));
    expect(textOf(root)).toContain("nobody");
    dispose();
  });

  it("renders bars with optional sub text and zero-value bar width", () => {
    const { root, dispose } = mount(() =>
      BarList({
        label: "Users",
        color: "var(--c1)",
        rows: [
          { name: "alice", value: 100, text: "100", sub: "$1.20" },
          { name: "bob", value: 1, text: "1" },
          { name: "carol", value: 0, text: "0" },
        ],
      }),
    );
    const items = findAll(root, "li");
    expect(items).toHaveLength(3);
    expect(items[0]!.props.title).toBeUndefined();
    expect(items[1]!.props.title).toBeUndefined();
    expect(textOf(items[0]!)).toContain("$1.20");
    const bars = findAll(root, "i");
    expect(bars[0]!.props.style.width).toBe("100%");
    expect(bars[1]!.props.style.width).toBe("1.5%");
    expect(bars[2]!.props.style.width).toBe("0%");

    // Hovering / focusing a row displays themed .sc-tip-list tooltip (cursor-following on pointer move) and leaving hides it
    items[0]!.props.onMouseEnter({ clientX: 250, clientY: 320 });
    let tip = findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-list"))!;
    expect(tip.props.style.position).toBe("fixed");
    expect(textOf(tip)).toContain("alice: 100");
    expect(textOf(tip)).toContain("$1.20");
    items[0]!.props.onMouseMove({ clientX: 270, clientY: 340 });
    tip = findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-list"))!;
    expect(tip.props.style.left).toBe("284px");
    findAll(root, "div").find((d) => d.props.class === "sc-list-wrap")!.props.onMouseLeave();
    expect(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-list"))).toBeUndefined();

    items[1]!.props.onFocus();
    tip = findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-list"))!;
    expect(textOf(tip)).toContain("bob: 1");
    items[1]!.props.onBlur();
    expect(findAll(root, "div").find((d) => String(d.props.class ?? "").includes("sc-tip-list"))).toBeUndefined();
    dispose();
  });

  it("supports flagged bars and picking non-other rows via click and keyboard", () => {
    const picked: string[] = [];
    const { root, dispose } = mount(() =>
      BarList({
        label: "IPs",
        color: "var(--c1)",
        onPick: (name) => picked.push(name),
        rows: [
          { name: "10.0.0.1", value: 10, text: "10", flagged: true },
          { name: "other", value: 2, text: "2" },
        ],
      }),
    );
    const items = findAll(root, "li");
    const bars = findAll(root, "i");
    expect(items[0]!.props.classList).toEqual({ "sc-flag": true, "sc-pick": true, "sc-picked": false });
    expect(items[0]!.props.tabindex).toBe(0);
    expect(items[0]!.props.role).toBe("button");
    expect(bars[0]!.props.style.background).toBe("var(--error)");

    // "other" row is not pickable
    expect(items[1]!.props.classList).toEqual({ "sc-flag": false, "sc-pick": false, "sc-picked": false });
    expect(items[1]!.props.tabindex).toBeUndefined();
    expect(items[1]!.props.role).toBeUndefined();
    expect(bars[1]!.props.style.background).toBe("var(--c1)");

    items[0]!.props.onClick();
    items[1]!.props.onClick();
    expect(picked).toEqual(["10.0.0.1"]);

    const enter = keyEvent("Enter");
    items[0]!.props.onKeyDown(enter);
    expect(enter.prevented && enter.stopped).toBe(true);
    const space = keyEvent(" ");
    items[0]!.props.onKeyDown(space);
    expect(space.prevented && space.stopped).toBe(true);
    const esc = keyEvent("Escape");
    items[0]!.props.onKeyDown(esc);
    expect(esc.prevented).toBe(false);
    const otherEnter = keyEvent("Enter");
    items[1]!.props.onKeyDown(otherEnter);
    expect(otherEnter.prevented).toBe(false);
    expect(picked).toEqual(["10.0.0.1", "10.0.0.1", "10.0.0.1"]);
    dispose();
  });

  it("marks the row picked last, so that coming back finds it", () => {
    const { root, dispose } = mount(() =>
      BarList({
        label: "IPs",
        color: "var(--c1)",
        onPick: () => {},
        picked: "172.22.2.0",
        rows: [
          { name: "10.0.0.1", value: 10, text: "10" },
          { name: "172.22.2.0", value: 26, text: "26", flagged: true },
        ],
      }),
    );
    const items = findAll(root, "li");
    expect(items[0]!.props["data-picked"]).toBeUndefined();
    expect(items[1]!.props["data-picked"]).toBe("");
    expect(items[1]!.props["aria-current"]).toBe("true");
    expect(items[1]!.props.classList["sc-picked"]).toBe(true);
    dispose();
  });
});

describe("charts with a custom format and pointer-less hovering", () => {
  const times = [0, 3600];
  const tip = (root: Node, cls: string) => findAll(root, "div").find((d) => String(d.props.class ?? "").includes(cls))!;

  it("keeps fractional axis steps for durations, and whole ones for counts", () => {
    const bars = mount(() => BarChart({ label: "Latency", times, step: "hour", series: [{ key: "a", label: "A", color: "red", values: [1, 0] }], fmt: fmtMs }));
    const ticks = (r: Node) => findAll(r, "text").filter((t) => t.props["text-anchor"] === "end").map(textOf);
    expect(ticks(bars.root).length).toBeGreaterThan(2);
    bars.dispose();
    const lines = mount(() => LineChart({ label: "Users", times, step: "hour", lines: [{ key: "a", label: "A", color: "red", values: [1, 1] }], fmt: fmtCount }));
    expect(ticks(lines.root)).toEqual(["0", "1"]);
    lines.dispose();
  });

  it("anchors the share tooltip to its segment on the side with room", () => {
    const { root, dispose } = mount(() => ShareBar({ label: "Turns", parts: [{ key: "a", label: "A", color: "red", value: 1 }, { key: "b", label: "B", color: "blue", value: 8 }, { key: "c", label: "C", color: "gray", value: 1 }] }));
    const seg = (i: number) => findAll(root, "rect")[i]!;
    const at = (i: number) => (seg(i).props.onMouseEnter({}), tip(root, "sc-tip-share").props.style);
    expect(at(0)).toEqual({ left: "5%", transform: "translateX(-12%)" });
    expect(at(1)).toEqual({ left: "50%", transform: "translateX(-50%)" });
    expect(at(2)).toEqual({ left: "95%", transform: "translateX(-88%)" });
    dispose();
  });

  it("keeps the tooltip when another row loses focus, and shows no share of nothing", () => {
    const { root, dispose } = mount(() => BarList({ label: "IPs", color: "green", rows: [{ name: "a", value: 0, text: "0", flagged: true }, { name: "b", value: 0, text: "0" }] }));
    const items = findAll(root, "li");
    items[0]!.props.onFocus();
    items[1]!.props.onBlur();
    const t = tip(root, "sc-tip-list");
    expect(textOf(t).trim()).toBe("a: 0");
    expect(findAll(t, "span")[0]!.props.style.background).toBe("var(--error)");
    dispose();
  });
});
