import { describe, expect, it } from "vitest";
import { keyAction, nextName, whenText } from "./rows";

const key = (k: string, mods: { ctrlKey?: boolean; metaKey?: boolean; altKey?: boolean } = {}) => ({ key: k, ctrlKey: false, metaKey: false, altKey: false, ...mods });

describe("passkeys list", () => {
  it("moves like the tables, staying inside the list", () => {
    expect(keyAction(key("j"), 0, 3)).toEqual({ kind: "move", to: 1 });
    expect(keyAction(key("ArrowDown"), 2, 3)).toEqual({ kind: "move", to: 2 });
    expect(keyAction(key("k"), 0, 3)).toEqual({ kind: "move", to: 0 });
    expect(keyAction(key("G"), 0, 3)).toEqual({ kind: "move", to: 2 });
    expect(keyAction(key("g"), 2, 3)).toEqual({ kind: "move", to: 0 });
    expect(keyAction(key("j"), 0, 0)).toBeUndefined();
  });

  it("adds, renames and deletes, leaving browser shortcuts alone", () => {
    expect(keyAction(key("a"), 0, 0)).toEqual({ kind: "add" });
    expect(keyAction(key("r"), 0, 1)).toEqual({ kind: "rename" });
    expect(keyAction(key("d"), 0, 1)).toEqual({ kind: "delete" });
    expect(keyAction(key("d", { ctrlKey: true }), 0, 1)).toEqual({ kind: "delete" });
    for (const k of ["r", "a"]) expect(keyAction(key(k, { ctrlKey: true }), 0, 1)).toBeUndefined();
    expect(keyAction(key("r", { metaKey: true }), 0, 1)).toBeUndefined();
    expect(keyAction(key("Enter"), 0, 1)).toBeUndefined();
    expect(keyAction(key("Escape"), 0, 1)).toBeUndefined();
  });

  it("suggests a free name", () => {
    expect(nextName([])).toBe("My passkey");
    expect(nextName(["My passkey", "My passkey 2", "work"])).toBe("My passkey 3");
  });

  it("shows times to the minute, and a dash for none", () => {
    expect(whenText("2026-12-01T10:20:30Z")).toMatch(/^2026-1[12]-\d\d \d\d:\d\d$/);
    expect(whenText(undefined)).toBe("-");
    expect(whenText("0001-01-01T00:00:00Z", "never")).toBe("never");
    expect(whenText("nonsense")).toBe("-");
  });
});
