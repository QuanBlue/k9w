import { beforeEach, describe, expect, it, vi } from "vitest";
import { clampSplit, loadFrac, parseFrac, saveFrac, splitRange } from "./splitter";

describe("clampSplit", () => {
  it("keeps both sides at their minimum", () => {
    expect(clampSplit(10, 1000, 20, 300, 300)).toBe(300);
    expect(clampSplit(900, 1000, 20, 300, 300)).toBe(680);
    expect(clampSplit(500, 1000, 20, 300, 300)).toBe(500);
  });
  it("gives the sized pane its minimum when the container is too narrow for both", () => {
    expect(clampSplit(500, 500, 20, 300, 300)).toBe(300);
  });
  it("range", () => {
    expect(splitRange(1000, 20, 300, 300)).toEqual({ min: 300, max: 680 });
    expect(splitRange(400, 20, 300, 300)).toEqual({ min: 300, max: 300 });
  });
});

describe("saved width", () => {
  beforeEach(() => {
    const m = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => m.get(k) ?? null,
      setItem: (k: string, v: string) => void m.set(k, v),
      removeItem: (k: string) => void m.delete(k),
    });
  });
  it("parses only sane fractions", () => {
    expect(parseFrac("0.4")).toBe(0.4);
    expect(parseFrac(null)).toBeNull();
    expect(parseFrac("abc")).toBeNull();
    expect(parseFrac("0")).toBeNull();
    expect(parseFrac("2")).toBeNull();
  });
  it("round-trips, and null forgets it", () => {
    expect(loadFrac("k9w.t")).toBeNull();
    saveFrac("k9w.t", 0.123456);
    expect(loadFrac("k9w.t")).toBe(0.1235);
    saveFrac("k9w.t", null);
    expect(loadFrac("k9w.t")).toBeNull();
  });
  it("tolerates throwing storage", () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
      removeItem: () => {
        throw new Error("denied");
      },
    });
    expect(loadFrac("k9w.t")).toBeNull();
    expect(() => saveFrac("k9w.t", 0.5)).not.toThrow();
    vi.unstubAllGlobals();
  });
});
