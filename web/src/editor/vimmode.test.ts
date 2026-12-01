import { describe, expect, it } from "vitest";
import { modeLabel } from "./vimmode";

describe("modeLabel", () => {
  it("names the modes like vim", () => {
    expect(modeLabel("normal")).toBe("-- NORMAL --");
    expect(modeLabel("insert")).toBe("-- INSERT --");
    expect(modeLabel("replace")).toBe("-- REPLACE --");
    expect(modeLabel("visual")).toBe("-- VISUAL --");
    expect(modeLabel("visual", "linewise")).toBe("-- VISUAL LINE --");
    expect(modeLabel("visual", "blockwise")).toBe("-- VISUAL BLOCK --");
  });
});
