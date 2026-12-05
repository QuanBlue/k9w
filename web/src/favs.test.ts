import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { favourites, forgetRecent, namespaceLimit, recentKey, setNamespaceLimit, setRecentCluster, touchRecent, useNamespace } from "./favs";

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

  afterEach(() => {
    setNamespaceLimit(null);
    vi.unstubAllGlobals();
  });

  it("are all forgotten at sign-out", () => {
    useNamespace("team-a");
    setRecentCluster("lab");
    useNamespace("staging");
    localStorage.setItem("other.key", "keep");
    forgetRecent();
    expect(localStorage.getItem(recentKey("default"))).toBeNull();
    expect(localStorage.getItem(recentKey("lab"))).toBeNull();
    expect(localStorage.getItem("other.key")).toBe("keep");
  });

  it("handles invalid/non-array/throwing storage, default/invalid namespaces, and namespace limits", async () => {
    expect(touchRecent(["a"], "default")).toEqual(["a"]);
    expect(touchRecent(["a"], "BAD_NS")).toEqual(["a"]);
    // repeated/ignored useNamespace does nothing
    useNamespace("default");
    useNamespace("team-a");
    useNamespace("team-a");
    expect(favourites()).toEqual(["", "default", "team-a"]);

    // non-array JSON and invalid JSON on cluster switch
    localStorage.setItem(recentKey("c1"), JSON.stringify({ not: "array" }));
    setRecentCluster("c1");
    expect(favourites()).toEqual(["", "default"]);

    localStorage.setItem(recentKey("c2"), "{bad json");
    setRecentCluster("c2");
    expect(favourites()).toEqual(["", "default"]);

    // no localStorage on cluster switch and initial load
    vi.stubGlobal("localStorage", undefined);
    setRecentCluster("c3");
    expect(favourites()).toEqual(["", "default"]);

    // throwing storage on setItem and forgetRecent
    vi.stubGlobal("localStorage", {
      get length() {
        throw new Error("denied");
      },
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
      removeItem: () => {
        throw new Error("denied");
      },
      key: () => null,
    });
    expect(() => useNamespace("team-b")).not.toThrow();
    expect(() => forgetRecent()).not.toThrow();

    // namespaceLimit deduplication and filtering
    setNamespaceLimit(["team-a", "team-c"]);
    setNamespaceLimit(["team-a", "team-c"]); // same list no-op
    expect(namespaceLimit()).toEqual(["team-a", "team-c"]);
    useNamespace("team-b");
    useNamespace("team-c");
    expect(favourites()).toEqual(["team-a", "team-c"]);

    // module load when localStorage is defined
    vi.resetModules();
    const st = memoryStorage();
    st.setItem(recentKey("default"), JSON.stringify(["loaded-ns"]));
    vi.stubGlobal("localStorage", st);
    const fresh = await import("./favs");
    expect(fresh.favourites()).toEqual(["", "default", "loaded-ns"]);
  });
});
