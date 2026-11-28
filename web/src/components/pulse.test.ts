import { describe, expect, it } from "vitest";
import { barCells, levelOf, push, summary, window } from "./pulse";

describe("pulse charts", () => {
  it("draws a bar in eighths of a cell, top row first", () => {
    expect(barCells(0, 2)).toEqual([" ", " "]);
    expect(barCells(50, 2)).toEqual([" ", "█"]);
    expect(barCells(100, 2)).toEqual(["█", "█"]);
    expect(barCells(75, 2)).toEqual(["▄", "█"]);
    expect(barCells(1, 5)).toEqual([" ", " ", " ", " ", "▁"]); // a sliver, never invisible
    expect(barCells(null, 3)).toEqual([" ", " ", " "]);
    expect(barCells(250, 1)).toEqual(["█"]);
  });

  it("right-aligns the latest samples in the chart width", () => {
    expect(window([1, 2, 3], 5)).toEqual([null, null, 1, 2, 3]);
    expect(window([1, 2, 3, 4], 2)).toEqual([3, 4]);
    expect(window([1], 0)).toEqual([]);
  });

  it("summarises the known samples", () => {
    expect(summary([10, null, 30])).toEqual({ now: 30, avg: 20, max: 30 });
    expect(summary([null, null])).toEqual({ now: null, avg: null, max: null });
    expect(summary([40, null])).toEqual({ now: null, avg: 40, max: 40 });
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
});

describe("pulse history storage", () => {
  it("round-trips and drops stale history", async () => {
    const { loadHistory, saveHistory } = await import("./pulse");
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
