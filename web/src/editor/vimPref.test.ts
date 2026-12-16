import { afterEach, describe, expect, it, vi } from "vitest";
import { setPrefChangedHandler } from "../prefsBus";
import { readVim, VIM_KEY, writeVim } from "./vimPref";

function memStore(init: Record<string, string> = {}) {
  const m = new Map(Object.entries(init));
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
    m,
  };
}

afterEach(() => {
  setPrefChangedHandler(undefined);
  vi.unstubAllGlobals();
});

describe("vimPref", () => {
  it("defaults to on, reads and writes k9w.vim, migrates legacy k9w:vim, and notifies prefs sync", () => {
    const store = memStore();
    vi.stubGlobal("localStorage", store);
    const changed = vi.fn();
    setPrefChangedHandler(changed);

    expect(readVim()).toBe(true);

    // Legacy key respected until overwritten
    store.m.set("k9w:vim", "false");
    expect(readVim()).toBe(false);

    writeVim(true);
    expect(readVim()).toBe(true);
    expect(store.m.has(VIM_KEY)).toBe(false);
    expect(store.m.has("k9w:vim")).toBe(false);
    expect(changed).toHaveBeenCalledTimes(1);

    writeVim(false);
    expect(readVim()).toBe(false);
    expect(store.m.get(VIM_KEY)).toBe("0");
    expect(changed).toHaveBeenCalledTimes(2);
  });

  it("handles blocked or missing localStorage gracefully", () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("blocked");
      },
      setItem: () => {
        throw new Error("blocked");
      },
      removeItem: () => {
        throw new Error("blocked");
      },
    });
    expect(readVim()).toBe(true);
    expect(() => writeVim(false)).not.toThrow();
  });
});
