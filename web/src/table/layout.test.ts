import { describe, expect, it } from "vitest";
import { columnTemplate, fitWidths, GAP_CH, isNumericCol, MIN_FIT_CH } from "./layout";

describe("column widths", () => {
  it("shares the leftover width equally across the columns", () => {
    // NAME 18, STATUS 6, AGE 3 chars; 8 px per char; 1000 px of room
    const natural = (18 + 6 + 3 + 3 * GAP_CH) * 8; // 288 px
    const extra = Math.floor((1000 - natural) / 3);
    expect(columnTemplate([18, 6, 3], 1000, 8)).toBe(
      `calc(${18 + GAP_CH}ch + ${extra}px) calc(${6 + GAP_CH}ch + ${extra}px) minmax(calc(${3 + GAP_CH}ch + ${extra}px), 1fr)`,
    );
  });
  it("never shrinks a column below its natural width", () => {
    expect(columnTemplate([40, 40, 40], 300, 8)).toBe(`${40 + GAP_CH}ch ${40 + GAP_CH}ch minmax(${40 + GAP_CH}ch, 1fr)`);
  });
  it("keeps natural widths before the frame is measured", () => {
    expect(columnTemplate([5, 7], 0, 0)).toBe(`${5 + GAP_CH}ch minmax(${7 + GAP_CH}ch, 1fr)`);
    expect(columnTemplate([], 1000, 8)).toBe("");
  });
});

describe("numeric columns are right-aligned", () => {
  it("by Table API type", () => {
    expect(isNumericCol({ name: "Desired", priority: 0, type: "integer" })).toBe(true);
    expect(isNumericCol({ name: "Ratio", priority: 0, type: "number" })).toBe(true);
    expect(isNumericCol({ name: "Name", priority: 0, type: "string" })).toBe(false);
  });
  it("by name when the API says string (RESTARTS carries '(55s ago)')", () => {
    for (const n of ["Restarts", "CPU", "MEM", "%CPU/R", "%CPU/L", "%MEM/R", "%MEM/L", "CPU/A", "%CPU", "MEM/A", "%MEM", "GPU/A", "GPU/C", "PODS", "NODES", "LATENCY", "RECOVERY CODES"]) {
      expect(isNumericCol({ name: n, priority: 0, type: "string" }), n).toBe(true);
    }
    for (const n of ["NAME", "READY", "STATUS", "IP", "NODE", "AGE", "ROLE", "TAINTS"]) {
      expect(isNumericCol({ name: n, priority: 0, type: "string" }), n).toBe(false);
    }
  });
});

describe("fitting columns into the frame", () => {
  const sum = (w: number[]) => w.reduce((a, x) => a + x + GAP_CH, 0);
  it("squeezes the widest column first", () => {
    const w = fitWidths([20, 48, 6, 14, 12], 100 * 8, 8, 0);
    expect(sum(w)).toBeLessThanOrEqual(100);
    expect(w[0]).toBe(20);
    expect(w[1]).toBeLessThan(48);
    expect(w[4]).toBe(12);
  });
  it("keeps room for the row buttons", () => {
    const w = fitWidths([20, 48, 6], 100 * 8, 8, 30 * 8);
    expect(sum(w)).toBeLessThanOrEqual(70);
  });
  it("leaves columns that already fit, and the unmeasured frame, alone", () => {
    expect(fitWidths([10, 10], 1000, 8)).toEqual([10, 10]);
    expect(fitWidths([60, 60], 0, 0)).toEqual([60, 60]);
  });
  it("never goes below the minimum width", () => {
    expect(fitWidths([30, 30, 30], 10 * 8, 8).every((x) => x >= MIN_FIT_CH)).toBe(true);
  });
  it("protects the NAME column at protectIdx (e.g. index 1 in all-namespaces tables) before squeezing it", () => {
    // NAMESPACE 20, NAME 32, RESTARTS 16, NODE 24 -> total 104ch; room 80ch
    const w = fitWidths([20, 32, 16, 24], 80 * 8, 8, 0, 1);
    expect(sum(w)).toBeLessThanOrEqual(80);
    expect(w[1]).toBe(32); // NAME untouched while NAMESPACE/RESTARTS/NODE yield
    expect(w[0]!).toBeLessThan(20);
  });
});
