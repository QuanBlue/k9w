import { describe, expect, it } from "vitest";
import { firstUsable, keyNote, pickUsable, UNAVAILABLE, usable } from "./models";
import type { ModelInfo } from "./wire";

const m = (ref: string, extra: Partial<ModelInfo> = {}): ModelInfo => ({ ref, label: ref, provider: "p", redact: false, ...extra });

describe("ai/models", () => {
  it("usable returns false only when unavailable is truthy", () => {
    expect(usable(m("a"))).toBe(true);
    expect(usable(m("b", { unavailable: true }))).toBe(false);
    expect(UNAVAILABLE).toContain(":aikeys");
  });

  it("keyNote describes own and shared keys and stays empty otherwise", () => {
    expect(keyNote(m("a", { key: "own" }))).toBe("own key");
    expect(keyNote(m("a", { key: "shared" }))).toBe("shared key");
    expect(keyNote(m("a", { key: "own", unavailable: true }))).toBe("");
    expect(keyNote(m("a"))).toBe("");
  });

  it("pickUsable prefers saved usable, then first usable, then first model, else empty", () => {
    const list = [m("u1", { unavailable: true }), m("ok1"), m("ok2")];
    expect(pickUsable(list, "ok2")).toBe("ok2");
    expect(pickUsable(list, "u1")).toBe("ok1");
    expect(pickUsable(list, null)).toBe("ok1");
    expect(pickUsable([m("u1", { unavailable: true }), m("u2", { unavailable: true })], null)).toBe("u1");
    expect(pickUsable([], "ok1")).toBe("");
  });

  it("firstUsable returns index of first usable model or 0 when none are usable", () => {
    expect(firstUsable([m("u1", { unavailable: true }), m("ok1")])).toBe(1);
    expect(firstUsable([m("u1", { unavailable: true })])).toBe(0);
    expect(firstUsable([])).toBe(0);
  });
});
