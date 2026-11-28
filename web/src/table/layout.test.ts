import { describe, expect, it } from "vitest";
import { columnTemplate, GAP_CH, isNumericCol } from "./layout";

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
    for (const n of ["Restarts", "CPU", "MEM", "%CPU/R", "%CPU/L", "%MEM/R", "%MEM/L", "CPU/A", "%CPU", "MEM/A", "%MEM", "GPU/A", "GPU/C", "PODS"]) {
      expect(isNumericCol({ name: n, priority: 0, type: "string" }), n).toBe(true);
    }
    for (const n of ["NAME", "READY", "STATUS", "IP", "NODE", "AGE", "ROLE", "TAINTS"]) {
      expect(isNumericCol({ name: n, priority: 0, type: "string" }), n).toBe(false);
    }
  });
});
