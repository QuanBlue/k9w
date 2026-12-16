import { afterEach, describe, expect, it, vi } from "vitest";
import { clampShare, flexPair, loadSizes, parseSizes, saveSizes, SIZES_KEY, summaryColumns } from "./overviewSplit";

function memStore(init: Record<string, string> = {}) {
  const m = new Map(Object.entries(init));
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
    m,
  };
}

describe("overview summary columns", () => {
  it("lays the cards out in columns with no empty slot, whichever are shown", () => {
    const four = summaryColumns(["attention", "namespaces", "cluster", "events"]);
    expect(four.cols).toEqual([
      ["attention", "cluster"],
      ["namespaces", "events"],
    ]);
    expect(four).toMatchObject({ colDefault: 0.55, shape: "attention+cluster|namespaces+events", splitters: ["col", "row0", "row1"] });
    // No nodes: Needs attention at full height on the left, the other two stacked on the right.
    const three = summaryColumns(["attention", "namespaces", "events"]);
    expect(three).toMatchObject({ cols: [["attention"], ["namespaces", "events"]], splitters: ["col", "row1"], topBasis: [null, null] });
    // Given its lines, the top right card takes those (at least 4, at most half).
    expect(summaryColumns(["attention", "namespaces", "events"], { namespaces: 5 }).topBasis[1]).toBe("min(calc(var(--row-h) * 5), 50%)");
    expect(summaryColumns(["attention", "namespaces", "events"], { namespaces: 2 }).topBasis[1]).toBe("min(calc(var(--row-h) * 4), 50%)");
    expect(summaryColumns(["attention", "namespaces", "cluster", "events"], { namespaces: 5 }).topBasis).toEqual([null, null]);
    expect(summaryColumns(["attention", "events"])).toMatchObject({ cols: [["attention"], ["events"]], colDefault: 0.55, splitters: ["col"] });
    expect(summaryColumns(["namespaces", "events"])).toMatchObject({ colDefault: 0.5, shape: "namespaces|events" });
    expect(summaryColumns(["events"])).toMatchObject({ cols: [["events"]], splitters: [] });
    expect(summaryColumns([])).toMatchObject({ cols: [], splitters: [] });
  });
});

describe("overview splitters", () => {
  it("clamps a border so each side keeps its minimum", () => {
    expect(clampShare(300, 1000, 100, 100)).toBe(0.3);
    expect(clampShare(20, 1000, 100, 100)).toBe(0.1); // the first side's minimum
    expect(clampShare(990, 1000, 100, 200)).toBe(0.8); // the second side's minimum
    expect(clampShare(500, 150, 100, 100)).toBe(0.5); // no room for both: in their ratio
    expect(clampShare(500, 150, 100, 50)).toBe(0.6667);
    expect(clampShare(500, 0, 100, 100)).toBe(0.5);
    expect(clampShare(Number.NaN, 1000, 100, 100)).toBe(0.5);
    expect(flexPair(0.3)).toEqual(["0.3 1 0px", "0.7 1 0px"]);
  });

  it("keeps the sizes per shape, and drops what does not fit the shape", () => {
    const st = memStore();
    const four = ["col", "row0", "row1"];
    expect(loadSizes("a|b", four, st)).toEqual({});
    saveSizes("a+d|b+c", { col: 0.7, row1: 0.25 }, st);
    saveSizes("a|b+d", { col: 0.4 }, st);
    expect(loadSizes("a+d|b+c", four, st)).toEqual({ col: 0.7, row1: 0.25 });
    expect(loadSizes("a|b+d", ["col", "row1"], st)).toEqual({ col: 0.4 });
    // Another shape (a card hidden or shown again) starts from its defaults.
    expect(loadSizes("a|d", ["col"], st)).toEqual({});
    // A border the shape has not, or a share out of range, is ignored.
    expect(parseSizes({ s: { col: 0.5, row0: 0.99, row1: "x", row7: 0.5 } }, "s", ["col", "row0", "row1"])).toEqual({ col: 0.5 });
    expect(parseSizes({ s: [0.5] }, "s", ["col"])).toEqual({});
    // A reset (no sizes left) removes the shape, then the key.
    saveSizes("a+d|b+c", {}, st);
    expect(JSON.parse(st.m.get(SIZES_KEY)!)).toEqual({ "a|b+d": { col: 0.4 } });
    saveSizes("a|b+d", {}, st);
    expect(st.m.has(SIZES_KEY)).toBe(false);
  });

  it("survives a broken or missing store", () => {
    expect(loadSizes("s", ["col"], memStore({ [SIZES_KEY]: "{nope" }))).toEqual({});
    expect(loadSizes("s", ["col"], memStore({ [SIZES_KEY]: "[1]" }))).toEqual({});
    expect(loadSizes("s", ["col"], undefined)).toEqual({});
    const full = { ...memStore(), setItem: () => { throw new Error("quota"); } };
    expect(() => saveSizes("s", { col: 0.5 }, full)).not.toThrow();
    expect(() => saveSizes("s", { col: 0.5 }, undefined)).not.toThrow();
    // Out-of-range shares are stripped on save
    const st = memStore();
    saveSizes("s", { col: 0.5, bad: 0.99, low: 0.01 }, st);
    expect(loadSizes("s", ["col", "bad", "low"], st)).toEqual({ col: 0.5 });
  });

  it("uses global localStorage by default and tolerates a throwing getter", () => {
    const st = memStore();
    vi.stubGlobal("localStorage", st);
    saveSizes("a|b", { col: 0.4 });
    expect(loadSizes("a|b", ["col"])).toEqual({ col: 0.4 });
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      get() {
        throw new Error("SecurityError");
      },
    });
    expect(loadSizes("a|b", ["col"])).toEqual({});
    vi.unstubAllGlobals();
    delete (globalThis as { localStorage?: unknown }).localStorage;
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});
