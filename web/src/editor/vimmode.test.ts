import { describe, expect, it } from "vitest";
import { escapeLeaves, modeLabel } from "./vimmode";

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

describe("escapeLeaves", () => {
  it("leaves from a fresh or idle normal mode", () => {
    expect(escapeLeaves(undefined)).toBe(true);
    expect(escapeLeaves({ inputState: { keyBuffer: [], prefixRepeat: [], motionRepeat: [] } })).toBe(true);
  });
  it("is vim's in insert, visual and ex mode", () => {
    expect(escapeLeaves({ insertMode: true })).toBe(false);
    expect(escapeLeaves({ visualMode: true })).toBe(false);
    expect(escapeLeaves({ exMode: true })).toBe(false);
  });
  it("is vim's when a command is pending", () => {
    expect(escapeLeaves({ inputState: { keyBuffer: ["d"] } })).toBe(false);
    expect(escapeLeaves({ inputState: { operator: "delete" } })).toBe(false);
    expect(escapeLeaves({ inputState: { prefixRepeat: ["3"] } })).toBe(false);
    expect(escapeLeaves({ inputState: { registerName: "a" } })).toBe(false);
  });
});
