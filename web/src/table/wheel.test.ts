import { describe, expect, it } from "vitest";
import { createWheelStepper } from "./wheel";

describe("wheel stepper", () => {
  it("moves one row per row-height of pixel delta", () => {
    const step = createWheelStepper(18);
    expect(step(54, 0, 0)).toBe(3);
    expect(step(-18, 0, 1000)).toBe(-1);
  });

  it("accumulates small trackpad deltas within a gesture", () => {
    const step = createWheelStepper(18);
    expect(step(6, 0, 0)).toBe(0);
    expect(step(6, 0, 10)).toBe(0);
    expect(step(6, 0, 20)).toBe(1);
  });

  it("drops the remainder after a pause or a direction change", () => {
    const step = createWheelStepper(18);
    expect(step(12, 0, 0)).toBe(0);
    expect(step(12, 0, 500)).toBe(0); // pause: starts again from 12
    expect(step(-12, 0, 510)).toBe(0); // reverse: starts again from -12
    expect(step(-12, 0, 520)).toBe(-1);
  });

  it("handles line and page delta modes and caps a single event", () => {
    const step = createWheelStepper(16);
    expect(step(3, 1, 0)).toBe(3);
    expect(step(1, 2, 1000)).toBe(10);
    expect(step(5000, 0, 2000)).toBe(10);
  });
});
