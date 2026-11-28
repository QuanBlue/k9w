import { describe, expect, it } from "vitest";
import { createWheelStepper } from "./wheel";

describe("wheel stepper", () => {
  it("moves exactly one row per mouse wheel notch, whatever its pixel size", () => {
    const step = createWheelStepper();
    expect(step(100, 0, 0)).toBe(1); // Chrome on Windows
    expect(step(100, 0, 50)).toBe(1); // the next notch of the same spin
    expect(step(300, 0, 100)).toBe(1); // high scroll-lines setting
    expect(step(-100, 0, 1000)).toBe(-1);
    expect(step(-53, 0, 1100)).toBe(-1); // macOS / scaled notch
  });

  it("treats line and page deltas as one notch", () => {
    const step = createWheelStepper();
    expect(step(3, 1, 0)).toBe(1); // Firefox: 3 lines per notch
    expect(step(-3, 1, 1000)).toBe(-1);
    expect(step(1, 2, 2000)).toBe(1);
  });

  it("accumulates small trackpad deltas within a gesture", () => {
    const step = createWheelStepper();
    expect(step(20, 0, 0)).toBe(0);
    expect(step(20, 0, 10)).toBe(0);
    expect(step(20, 0, 20)).toBe(1);
    expect(step(30, 0, 30)).toBe(0); // 10 carried + 30
    expect(step(10, 0, 40)).toBe(1);
  });

  it("drops the remainder after a pause or a direction change", () => {
    const step = createWheelStepper();
    expect(step(30, 0, 0)).toBe(0);
    expect(step(30, 0, 500)).toBe(0); // pause: starts again from 30
    expect(step(-30, 0, 510)).toBe(0); // reverse: starts again from -30
    expect(step(-30, 0, 520)).toBe(-1);
  });

  it("never returns -0 and ignores zero deltas", () => {
    const step = createWheelStepper();
    expect(Object.is(step(-10, 0, 0), 0)).toBe(true);
    expect(step(0, 0, 10)).toBe(0);
  });
});
