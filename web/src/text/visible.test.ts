import { describe, expect, it } from "vitest";
import { formatCell } from "../table/format";
import { visible } from "./visible";

describe("visible", () => {
  it("marks soft hyphens, tag characters and the Arabic letter mark", () => {
    expect(visible("a\u00ADb\u061Cc\u{E0041}d")).toBe("a‹U+00AD›b‹U+061C›c‹U+E0041›d");
  });
  it("keeps ordinary emoji and scripts", () => {
    const s = "🚀 кластер 日本語";
    expect(visible(s)).toBe(s);
  });
  it("is applied to table cells", () => {
    expect(formatCell(undefined, "evil\u202Etxt.exe")).toBe("evil‹U+202E›txt.exe");
    expect(formatCell(undefined, 3)).toBe("3");
  });
});
