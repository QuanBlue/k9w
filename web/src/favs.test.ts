import { beforeEach, describe, expect, it, vi } from "vitest";
import { favourites, forgetRecent, recentKey, setRecentCluster, useNamespace } from "./favs";

/** A Storage on a Map: the tests run in node, without one. */
function memoryStorage(): Storage {
  const m = new Map<string, string>();
  return {
    get length() {
      return m.size;
    },
    key: (i: number) => [...m.keys()][i] ?? null,
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, String(v)),
    removeItem: (k: string) => void m.delete(k),
    clear: () => m.clear(),
  };
}

describe("recent namespaces", () => {
  beforeEach(() => {
    vi.stubGlobal("localStorage", memoryStorage());
    setRecentCluster("default");
    forgetRecent();
  });

  it("are kept per cluster", () => {
    useNamespace("team-a");
    setRecentCluster("lab");
    expect(favourites()).toEqual(["", "default"]);
    useNamespace("staging");
    expect(favourites()).toEqual(["", "default", "staging"]);
    setRecentCluster("default");
    expect(favourites()).toEqual(["", "default", "team-a"]);
    expect(JSON.parse(localStorage.getItem(recentKey("lab")) ?? "[]")).toEqual(["staging"]);
  });

  it("are all forgotten at sign-out", () => {
    useNamespace("team-a");
    setRecentCluster("lab");
    useNamespace("staging");
    forgetRecent();
    expect(localStorage.getItem(recentKey("default"))).toBeNull();
    expect(localStorage.getItem(recentKey("lab"))).toBeNull();
  });
});
