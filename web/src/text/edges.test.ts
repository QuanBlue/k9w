import { describe, expect, it } from "vitest";
import { cuesFor, sameCues } from "./edges";

const row = (i: number, chars: number) => ({ top: i * 18, height: 18, chars });
const view = { top: 0, height: 90, left: 0, width: 100, cw: 10 }; // 10 characters wide, 5 rows

describe("cut-line markers", () => {
  it("marks lines wider than the view on the right", () => {
    const cues = cuesFor([row(0, 5), row(1, 10), row(2, 11), row(3, 40)], view);
    expect(cues).toEqual([
      { y: 36, height: 18, left: false, right: true },
      { y: 54, height: 18, left: false, right: true },
    ]);
  });
  it("scrolled sideways: every non-empty line is cut on the left", () => {
    const cues = cuesFor([row(0, 0), row(1, 3), row(2, 15), row(3, 25)], { ...view, left: 50 });
    expect(cues).toEqual([
      { y: 18, height: 18, left: true, right: false },
      { y: 36, height: 18, left: true, right: false },
      { y: 54, height: 18, left: true, right: true },
    ]);
  });
  it("only lines in the viewport, placed relative to it", () => {
    const cues = cuesFor([row(0, 40), row(10, 40), row(20, 40)], { ...view, top: 170 });
    expect(cues).toEqual([{ y: 10, height: 18, left: false, right: true }]);
  });
  it("compares marker lists", () => {
    const a = cuesFor([row(0, 40)], view);
    expect(sameCues(a, cuesFor([row(0, 41)], view))).toBe(true);
    expect(sameCues(a, [])).toBe(false);
  });
});
