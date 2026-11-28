import { describe, expect, it } from "vitest";
import { gauge, levelOf, loadHistory, push, saveHistory, spark, summary, yRange } from "./pulse";

describe("pulse gauge", () => {
  it("fills in eighths of a cell", () => {
    expect(gauge(0, 4)).toEqual({ fill: "", rest: "░░░░" });
    expect(gauge(50, 4)).toEqual({ fill: "██", rest: "░░" });
    expect(gauge(100, 4)).toEqual({ fill: "████", rest: "" });
    expect(gauge(10, 4)).toEqual({ fill: "▍", rest: "░░░" }); // 3.2 eighths -> 3
    expect(gauge(null, 3)).toEqual({ fill: "", rest: "░░░" });
    expect(gauge(250, 2)).toEqual({ fill: "██", rest: "" });
  });
});

describe("pulse sparkline", () => {
  it("scales the y axis to the data, at least 10 points", () => {
    expect(yRange([12, 13])).toEqual({ lo: 7, hi: 18 });
    expect(yRange([0, 1])).toEqual({ lo: 0, hi: 10 });
    expect(yRange([20, 80])).toEqual({ lo: 14, hi: 86 });
    expect(yRange([99, 100])).toEqual({ lo: 90, hi: 100 });
    expect(yRange([null])).toEqual({ lo: 0, hi: 100 });
  });

  it("draws one sample per character, newest on the right", () => {
    // lo..hi is 0..100: the 0 still shows one eighth, the 100 a full cell.
    const s = spark([0, 100], 3, 1);
    expect(s.rows).toEqual([" ▁█"]);
    expect(s.levels).toEqual([null, "ok", "hot"]);
    expect(spark([1, 2, 3, 4], 2, 1).rows[0]!.length).toBe(2); // keeps the newest
  });

  it("stacks rows, top first, in eighths", () => {
    // 0..100: 50 is half of 16 eighths, a full bottom row and an empty top.
    expect(spark([0, 50, 100], 3, 2).rows).toEqual(["  █", "▁██"]);
    // A lone 7.5 sits mid-axis (2..13): 8 of 16 eighths.
    expect(spark([null, 7.5], 2, 2).rows).toEqual(["  ", " █"]);
    expect(spark([], 3, 2).rows).toEqual(["   ", "   "]);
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
