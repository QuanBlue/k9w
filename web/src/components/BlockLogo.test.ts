import { describe, expect, it } from "vitest";
import { blockLogo, blockRows } from "./BlockLogo";

describe("block logo", () => {
  it("has six rows and every row is as wide as the others", () => {
    const rows = blockRows("K9W");
    expect(rows).toHaveLength(6);
    expect(new Set(rows.map((r) => [...r].length)).size).toBe(1);
    for (const r of rows) expect(r).toMatch(/^[█╗╔╝╚║═ ]+$/);
  });

  it("the accent and the bright part are each rectangular, and joined they are the word", () => {
    const { dim, hi } = blockLogo();
    expect(new Set(dim.map((r) => [...r].length)).size).toBe(1);
    expect(new Set(hi.map((r) => [...r].length)).size).toBe(1);
    expect(dim.map((r, i) => r + hi[i]!)).toEqual(blockRows("K9W"));
  });

  it("draws something in every row", () => {
    for (const r of blockRows("K9W")) expect(r.trim().length).toBeGreaterThan(0);
  });
});
