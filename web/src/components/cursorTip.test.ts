import { afterEach, describe, expect, it, vi } from "vitest";
import { cursorPt, cursorTipStyle } from "./cursorTip";

afterEach(() => vi.unstubAllGlobals());

describe("cursorPt", () => {
  it("extracts finite pointer coordinates and returns null otherwise", () => {
    expect(cursorPt({ clientX: 120, clientY: 240 })).toEqual({ x: 120, y: 240 });
    expect(cursorPt(null)).toBeNull();
    expect(cursorPt(undefined)).toBeNull();
    expect(cursorPt({})).toBeNull();
    expect(cursorPt({ clientX: Number.NaN, clientY: 10 })).toBeNull();
    expect(cursorPt({ clientX: 10, clientY: Number.POSITIVE_INFINITY })).toBeNull();
  });
});

describe("cursorTipStyle", () => {
  it("places tooltip above-right normally and flips near right or top edges", () => {
    vi.stubGlobal("window", { innerWidth: 1000, innerHeight: 800 });

    expect(cursorTipStyle({ x: 200, y: 300 })).toEqual({
      position: "fixed",
      left: "214px",
      top: "288px",
      right: "auto",
      bottom: "auto",
      transform: "translate(0, -100%)",
      "z-index": 60,
    });

    // Near right edge -> flips horizontally
    expect(cursorTipStyle({ x: 900, y: 300 })).toEqual({
      position: "fixed",
      left: "888px",
      top: "288px",
      right: "auto",
      bottom: "auto",
      transform: "translate(-100%, -100%)",
      "z-index": 60,
    });

    // Near top edge (e.g. header pulse) -> flips below pointer
    expect(cursorTipStyle({ x: 200, y: 30 })).toEqual({
      position: "fixed",
      left: "214px",
      top: "48px",
      right: "auto",
      bottom: "auto",
      transform: "translate(0, 0)",
      "z-index": 60,
    });
  });
});
