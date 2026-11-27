import { describe, expect, it } from "vitest";
import { actionFor, BINDINGS, isTypingTarget, keyName, type KeyEventLike } from "./keys";

const div = { tagName: "DIV" } as unknown as EventTarget;
const ev = (key: string, target: EventTarget | null = div, mods: Partial<KeyEventLike> = {}): KeyEventLike => ({
  key,
  target,
  ctrlKey: false,
  metaKey: false,
  altKey: false,
  ...mods,
});
const el = (o: object) => o as unknown as EventTarget;

describe("keyboard dispatcher", () => {
  it.each([
    ["j", "down"],
    ["ArrowDown", "down"],
    ["k", "up"],
    ["ArrowUp", "up"],
    ["g", "top"],
    ["G", "bottom"],
    ["/", "filter"],
    [":", "command"],
    ["Escape", "escape"],
    ["?", "help"],
  ])("%s -> %s", (key, action) => {
    expect(actionFor(ev(key))).toBe(action);
  });

  it("maps Ctrl-f / Ctrl-b to page moves", () => {
    expect(actionFor(ev("f", div, { ctrlKey: true }))).toBe("pageDown");
    expect(actionFor(ev("b", div, { ctrlKey: true }))).toBe("pageUp");
    expect(actionFor(ev("F", div, { ctrlKey: true }))).toBe("pageDown");
  });

  it("leaves Meta/Alt combos and unbound keys to the browser", () => {
    expect(actionFor(ev("j", div, { metaKey: true }))).toBeNull();
    expect(actionFor(ev("j", div, { altKey: true }))).toBeNull();
    expect(actionFor(ev("x"))).toBeNull();
    expect(keyName(ev("ArrowLeft", div, { ctrlKey: true }))).toBeNull();
  });

  it.each([
    [{ tagName: "INPUT", type: "text" }],
    [{ tagName: "INPUT" }],
    [{ tagName: "input", type: "search" }],
    [{ tagName: "TEXTAREA" }],
    [{ tagName: "SELECT" }],
    [{ tagName: "DIV", isContentEditable: true }],
  ])("ignores every key while typing in %j", (target) => {
    for (const b of BINDINGS) for (const k of b.keys) {
      const [key, ctrl] = k.startsWith("C-") ? [k.slice(2), true] : [k, false];
      expect(actionFor(ev(key, el(target), { ctrlKey: ctrl }))).toBeNull();
    }
  });

  it("still handles keys on non-text controls", () => {
    expect(isTypingTarget(el({ tagName: "INPUT", type: "checkbox" }))).toBe(false);
    expect(isTypingTarget(el({ tagName: "BUTTON" }))).toBe(false);
    expect(isTypingTarget(null)).toBe(false);
    expect(actionFor(ev("j", el({ tagName: "INPUT", type: "checkbox" })))).toBe("down");
  });

  it("binds each key at most once", () => {
    const all = BINDINGS.flatMap((b) => b.keys);
    expect(new Set(all).size).toBe(all.length);
  });
});
