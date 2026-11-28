import { describe, expect, it } from "vitest";
import { sliceLines } from "./select";

const L = ["apiVersion: v1", "kind: Pod", "", "metadata:", "  name: web"];

describe("copy from the text view", () => {
  it("one line, part of it", () => {
    expect(sliceLines(L, { line: 1, col: 6 }, { line: 1, col: 9 })).toBe("Pod");
  });
  it("across lines: one newline between them, blank lines kept once", () => {
    expect(sliceLines(L, { line: 1, col: 0 }, { line: 3, col: 9 })).toBe("kind: Pod\n\nmetadata:");
  });
  it("either drag direction", () => {
    expect(sliceLines(L, { line: 4, col: 4 }, { line: 3, col: 0 })).toBe("metadata:\n  na");
  });
  it("past the end of a line or the text snaps to the line end", () => {
    expect(sliceLines(L, { line: 0, col: 12 }, { line: 1, col: Infinity })).toBe("v1\nkind: Pod");
    expect(sliceLines(L, { line: 3, col: 0 }, { line: 99, col: 0 })).toBe("metadata:\n  name: web");
  });
  it("nothing to copy", () => {
    expect(sliceLines([], { line: 0, col: 0 }, { line: 0, col: 1 })).toBe("");
  });
});
