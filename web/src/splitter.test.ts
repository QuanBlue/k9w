import { beforeEach, describe, expect, it, vi } from "vitest";
import { clampSplit, loadFrac, parseFrac, saveFrac, splitKey, splitRange } from "./splitter";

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
});

describe("splitKey", () => {
  it("moves the divider the way the arrow points", () => {
    expect(splitKey("ArrowLeft", 400, 300, 700, 20, "end")).toBe(420);
    expect(splitKey("ArrowRight", 400, 300, 700, 20, "end")).toBe(380);
    expect(splitKey("ArrowRight", 400, 300, 700, 20, "start")).toBe(420);
    expect(splitKey("ArrowLeft", 400, 300, 700, 20, "start")).toBe(380);
  });
  it("clamps, Home and End go to the ends, other keys are none of its business", () => {
    expect(splitKey("ArrowLeft", 690, 300, 700, 20, "end")).toBe(700);
    expect(splitKey("Home", 400, 300, 700, 20, "end")).toBe(300);
    expect(splitKey("End", 400, 300, 700, 20, "end")).toBe(700);
    expect(splitKey("a", 400, 300, 700, 20, "end")).toBeNull();
  });
});
