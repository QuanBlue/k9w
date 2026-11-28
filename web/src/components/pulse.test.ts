import { describe, expect, it } from "vitest";
import { dots, levelOf, loadHistory, meter, push, saveHistory, summary, yRange } from "./pulse";

describe("pulse chart", () => {
  it("scales the y axis to the data, at least 10 points", () => {
    expect(yRange([12, 13])).toEqual({ lo: 7, hi: 18 });
    expect(yRange([0, 1])).toEqual({ lo: 0, hi: 10 });
    expect(yRange([20, 80])).toEqual({ lo: 14, hi: 86 });
    expect(yRange([99, 100])).toEqual({ lo: 90, hi: 100 });
    expect(yRange([null])).toEqual({ lo: 0, hi: 100 });
  });

  it("lights dots from the bottom, the newest sample in the right column", () => {
    // y axis 0..100 for [0, 100]; 4 rows: 0 -> 1 dot, 100 -> 4 dots.
    expect(dots([0, 100], 3, 4)).toEqual({ cols: [{ n: 0, v: null }, { n: 1, v: 0 }, { n: 4, v: 100 }], lo: 0, hi: 100 });
  });

  it("leaves gaps dark and keeps only what fits", () => {
    expect(dots([5, null, 7], 3, 4).cols.map((c) => c.n)).toEqual([2, 0, 3]); // axis 1..11
    expect(dots([100, 0, 0], 2, 4).cols.map((c) => c.v)).toEqual([0, 0]);
    expect(dots([], 2, 4).cols).toEqual([{ n: 0, v: null }, { n: 0, v: null }]);
  });

  it("draws an htop meter, one cell lit for any load", () => {
    expect(meter(50, 10)).toEqual({ lit: "|||||", rest: "     " });
    expect(meter(1, 10)).toEqual({ lit: "|", rest: "         " });
    expect(meter(0, 4)).toEqual({ lit: "", rest: "    " });
    expect(meter(null, 4)).toEqual({ lit: "", rest: "    " });
    expect(meter(150, 4)).toEqual({ lit: "||||", rest: "" });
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
