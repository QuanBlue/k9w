import { afterEach, describe, expect, it, vi } from "vitest";
import { lineAt, prefixRows, readWrap, rowsOf, WRAP_KEY, writeWrap } from "./wrap";

describe("text wrap layout", () => {
  it("rows per line", () => {
    expect(rowsOf(0, 80)).toBe(1);
    expect(rowsOf(80, 80)).toBe(1);
    expect(rowsOf(81, 80)).toBe(2);
    expect(rowsOf(10, 0)).toBe(10);
  });
  it("prefix rows and the line on a row", () => {
    const p = prefixRows(["a".repeat(5), "b".repeat(25), "", "c".repeat(11)], 10);
    expect([...p]).toEqual([0, 1, 4, 5, 7]);
    expect(lineAt(p, 0)).toBe(0);
    expect(lineAt(p, 1)).toBe(1);
    expect(lineAt(p, 3)).toBe(1);
    expect(lineAt(p, 4)).toBe(2);
    expect(lineAt(p, 6)).toBe(3);
    expect(lineAt(p, 99)).toBe(3);
    expect(lineAt(prefixRows([], 10), 3)).toBe(0);
  });
});

describe("the wrap choice is stored", () => {
  afterEach(() => vi.unstubAllGlobals());
  it("reads and writes k9w.text.wrap", () => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    });
    expect(readWrap()).toBe(false);
    writeWrap(true);
    expect(store.get(WRAP_KEY)).toBe("1");
    expect(readWrap()).toBe(true);
    writeWrap(false);
    expect(store.has(WRAP_KEY)).toBe(false);
  });
  it("off when storage is not available", () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("denied");
      },
    });
    expect(readWrap()).toBe(false);
  });
});
