import { describe, expect, it } from "vitest";
import { clampAfterDelete, checkTitle, withoutConv, withTitle } from "./convEdit";

const c = (id: string, title = id) => ({ id, title, model: "m", updated: "2026-01-01T10:00:00Z" });

describe("checkTitle", () => {
  it("trims", () => {
    expect(checkTitle("  my pods \n")).toEqual({ ok: true, title: "my pods" });
  });
  it("refuses empty", () => {
    expect(checkTitle("   ").ok).toBe(false);
    expect(checkTitle("").ok).toBe(false);
  });
  it("counts characters, not bytes", () => {
    expect(checkTitle("é".repeat(80)).ok).toBe(true);
    expect(checkTitle("é".repeat(81)).ok).toBe(false);
    expect(checkTitle("😀".repeat(80)).ok).toBe(true);
    expect(checkTitle("😀".repeat(81)).ok).toBe(false);
  });
  it("refuses control characters", () => {
    for (const bad of ["a\u0000b", "a\nb", "a\tb", "a\u007fb", "a\u0085b"]) expect(checkTitle(bad).ok).toBe(false);
  });
});

describe("list updates", () => {
  it("removes one", () => {
    expect(withoutConv([c("a"), c("b")], "a").map((x) => x.id)).toEqual(["b"]);
  });
  it("renames one and keeps the order", () => {
    const l = [c("a"), c("b")];
    expect(withTitle(l, "b", "new").map((x) => x.title)).toEqual(["a", "new"]);
    expect(l[1]?.title).toBe("b");
  });
  it("leaves the list alone for an unknown id", () => {
    const l = [c("a")];
    expect(withTitle(l, "zz", "x")).toBe(l);
  });
  it("keeps the selection in range", () => {
    expect(clampAfterDelete(2, 2)).toBe(1);
    expect(clampAfterDelete(0, 0)).toBe(0);
    expect(clampAfterDelete(1, 1, 1)).toBe(1);
    expect(clampAfterDelete(3, 2, 1)).toBe(2);
  });
});
