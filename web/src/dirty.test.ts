import { describe, expect, it } from "vitest";
import { emptyForm } from "./clusters";
import { closeAction, isDirty, sameValue } from "./dirty";

describe("dirty check", () => {
  it("compares plain values", () => {
    expect(sameValue("a", "a")).toBe(true);
    expect(sameValue("a", "b")).toBe(false);
    expect(sameValue(null, "")).toBe(false);
    expect(sameValue(false, 0)).toBe(false);
  });

  it("compares arrays by position and objects by key", () => {
    expect(sameValue(["a", "b"], ["a", "b"])).toBe(true);
    expect(sameValue(["a", "b"], ["b", "a"])).toBe(false);
    expect(sameValue(["a"], ["a", "b"])).toBe(false);
    expect(sameValue({ x: 1, y: [2] }, { y: [2], x: 1 })).toBe(true);
    expect(sameValue({ x: 1 }, { x: 1, y: undefined })).toBe(false);
    expect(sameValue({ x: 1 }, { y: 1 })).toBe(false);
  });

  it("compares Sets without regard to order", () => {
    expect(sameValue(new Set(["a", "b"]), new Set(["b", "a"]))).toBe(true);
    expect(sameValue(new Set(["a", "b"]), new Set(["a", "c"]))).toBe(false);
    expect(sameValue(new Set(["a"]), new Set(["a", "b"]))).toBe(false);
    expect(sameValue(new Set(["a"]), ["a"])).toBe(false);
  });

  it("a cluster form is dirty after one keystroke and clean again when put back", () => {
    const initial = emptyForm();
    expect(isDirty(initial, { ...initial })).toBe(false);
    expect(isDirty(initial, { ...initial, id: "p" })).toBe(true);
    const typed = { ...initial, id: "p" };
    expect(isDirty(initial, { ...typed, id: initial.id })).toBe(false);
    expect(isDirty(initial, { ...initial, allowedGroups: ["x"] })).toBe(true);
    expect(isDirty(initial, { ...initial, insecure: !initial.insecure })).toBe(true);
  });
});

describe("closing a form dialog", () => {
  it("closes a clean form at once, asks about a dirty one, ignores a second request while asking", () => {
    expect(closeAction(false, false)).toBe("close");
    expect(closeAction(true, false)).toBe("ask");
    expect(closeAction(true, true)).toBe("ignore");
    expect(closeAction(false, true)).toBe("ignore");
  });
});
