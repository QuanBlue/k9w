import { describe, expect, it } from "vitest";
import { levelOf, loadHistory, plot, push, saveHistory, summary, yRange } from "./pulse";

describe("pulse chart", () => {
  it("scales the y axis to the data, at least 10 points", () => {
    expect(yRange([12, 13])).toEqual({ lo: 7, hi: 18 });
    expect(yRange([0, 1])).toEqual({ lo: 0, hi: 10 });
    expect(yRange([20, 80])).toEqual({ lo: 14, hi: 86 });
    expect(yRange([99, 100])).toEqual({ lo: 90, hi: 100 });
    expect(yRange([null])).toEqual({ lo: 0, hi: 100 });
  });

  it("plots the newest sample on the right edge, 1px inside top and bottom", () => {
    const p = plot([0, 100], 4, 10);
    expect(p.line).toBe("M0 9L4 1");
    expect(p.area).toBe("M0 10L0 9L4 1L4 10Z");
    expect(p).toMatchObject({ lo: 0, hi: 100 });
  });

  it("breaks the line at gaps, draws lone samples as ticks, keeps only what fits", () => {
    // y axis 1..11: 5 -> 5.8, 7 -> 4.2.
    expect(plot([5, null, 7], 8, 10).line).toBe("M-2 5.8L0 5.8M6 4.2L8 4.2");
    expect(plot([100, 0, 0], 4, 10).line).toBe("M0 9L4 9"); // two fit, the 100 is gone
    expect(plot([], 40, 10)).toMatchObject({ line: "", area: "" });
  });
});

describe("pulse summary and history", () => {
  it("summarises the known samples", () => {
    expect(summary([10, null, 30])).toEqual({ now: 30, avg: 20, max: 30 });
    expect(summary([null, null])).toEqual({ now: null, avg: null, max: null });
  });

  it("keeps a capped history", () => {
    expect(push([1, 2, 3], 4, 3)).toEqual([2, 3, 4]);
    expect(push([], 1)).toEqual([1]);
  });

  it("colours by k9s-like thresholds", () => {
    expect(levelOf(69)).toBe("ok");
    expect(levelOf(70)).toBe("warn");
    expect(levelOf(90)).toBe("hot");
  });

  it("round-trips the tab's history and drops stale or broken data", () => {
    const m = new Map<string, string>();
    const store = { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) };
    saveHistory([{ cpu: 1, mem: 2 }], 1000, store);
    expect(loadHistory(2000, store)).toEqual([{ cpu: 1, mem: 2 }]);
    expect(loadHistory(1000 + 240 * 15_000 + 1, store)).toEqual([]);
    m.set("w9s.pulse", "{not json");
    expect(loadHistory(2000, store)).toEqual([]);
    expect(loadHistory(2000, undefined)).toEqual([]);
  });
});
