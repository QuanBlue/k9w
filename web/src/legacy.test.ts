import { describe, expect, it } from "vitest";
import { migrateStorage } from "./legacy";

function fakeStorage(init: Record<string, string>): Storage & { m: Map<string, string> } {
  const m = new Map(Object.entries(init));
  return {
    m,
    get length() {
      return m.size;
    },
    key: (i: number) => [...m.keys()][i] ?? null,
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
    clear: () => m.clear(),
  };
}

describe("w9s → k9w storage migration", () => {
  it("moves old keys, renames the old light theme and keeps newer values", () => {
    const s = fakeStorage({
      "w9s.theme": "w9s-light",
      "w9s.theme.auto": '{"dark":"nord","light":"w9s-light"}',
      "w9s.guide.seen": "1",
      "k9w.guide.seen": "2",
      other: "x",
    });
    migrateStorage(s);
    expect(Object.fromEntries(s.m)).toEqual({
      "k9w.theme": "k9w-light",
      "k9w.theme.auto": '{"dark":"nord","light":"k9w-light"}',
      "k9w.guide.seen": "2",
      other: "x",
    });
  });

  it("removes the guide language, old and new (the guide is English only)", () => {
    const s = fakeStorage({ "w9s.guide.lang": "vi", "k9w.guide.lang": "vi", "k9w.theme": "nord" });
    migrateStorage(s);
    expect(Object.fromEntries(s.m)).toEqual({ "k9w.theme": "nord" });
  });

  it("is a no-op without old keys", () => {
    const s = fakeStorage({ "k9w.theme": "nord" });
    migrateStorage(s);
    expect(Object.fromEntries(s.m)).toEqual({ "k9w.theme": "nord" });
  });
});
