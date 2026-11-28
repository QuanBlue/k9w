import { describe, expect, it } from "vitest";
import { GLYPHS, logoRects } from "./logo-shape";

describe("logo", () => {
  it("every letter has the same height and even rows", () => {
    for (const [ch, rows] of Object.entries(GLYPHS)) {
      expect(rows.length, ch).toBe(7);
      expect(new Set(rows.map((r) => r.length)).size, ch).toBe(1);
    }
  });
  it("draws the letters side by side, top to bottom", () => {
    const rs = logoRects();
    expect(Math.min(...rs.map(([, y]) => y))).toBe(0);
    expect(Math.max(...rs.map(([, y, , h]) => y + h))).toBe(14);
    expect(Math.max(...rs.map(([x, , w]) => x + w))).toBe(10 + 2 + 8 + 2 + 8);
  });
});
