// Alt chords of the terminal area: named from the physical key (layouts and macOS Option change e.key).
import { describe, expect, it } from "vitest";
import { altKeyName, BINDINGS, displayKey } from "./keys";

const ev = (key: string, code: string, o: Partial<{ ctrlKey: boolean; metaKey: boolean; altKey: boolean }> = {}) => ({
  key,
  code,
  ctrlKey: false,
  metaKey: false,
  altKey: true,
  ...o,
});

describe("alt chords", () => {
  it("names digits, letters, the backslash, arrows and Tab from the code", () => {
    expect(altKeyName(ev("¡", "Digit1"))).toBe("A-1");
    expect(altKeyName(ev("∑", "KeyW"))).toBe("A-w");
    expect(altKeyName(ev("«", "Backslash"))).toBe("A-\\");
    expect(altKeyName(ev("ArrowLeft", "ArrowLeft"))).toBe("A-ArrowLeft");
    expect(altKeyName(ev("Tab", "Tab"))).toBe("A-Tab");
  });

  it("is null without Alt or with Ctrl or Meta", () => {
    expect(altKeyName(ev("1", "Digit1", { altKey: false }))).toBeNull();
    expect(altKeyName(ev("1", "Digit1", { ctrlKey: true }))).toBeNull();
    expect(altKeyName(ev("1", "Digit1", { metaKey: true }))).toBeNull();
  });

  it("shows them as alt-x", () => {
    expect(displayKey("A-w")).toBe("alt-w");
    expect(displayKey("A-ArrowRight")).toBe("alt-→");
    expect(displayKey("A-Tab")).toBe("alt-tab");
  });

  it("binds every terminal action in the term context", () => {
    const term = BINDINGS.filter((b) => b.ctx === "term").map((b) => b.action);
    for (const a of ["termTab", "termStep", "termNew", "termClose", "termSplit", "termPane"]) expect(term).toContain(a);
  });
});

describe("Alt chords in the key hints", () => {
  it("shows both arrows", () => {
    expect([displayKey("A-ArrowLeft"), displayKey("A-ArrowRight")]).toEqual(["alt-←", "alt-→"]);
  });
});
