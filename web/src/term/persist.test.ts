// The stored terminal tabs: only checked targets come back, at most the limit, never a token.
import { describe, expect, it } from "vitest";
import { cleanTarget, loadTabs, saveTabs, storeKey, type TermTarget } from "./persist";

function memStore(init: Record<string, string> = {}) {
  const m = new Map(Object.entries(init));
  return {
    m,
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
  };
}

const shell: TermTarget = { cluster: "default", mode: "shell", ns: "team", pod: "api-0", container: "app" };
const node: TermTarget = { cluster: "lab", mode: "node", node: "worker-1", image: "busybox:1.36", profile: "sysadmin" };

describe("terminal tab persistence", () => {
  it("keys the store by base path and user", () => {
    expect(storeKey("alice")).toBe("k9w.terminals:alice");
    expect(storeKey("alice", "/k9w")).toBe("k9w.terminals/k9w:alice");
  });

  it("round-trips the targets and removes the key when no tab is left", () => {
    const s = memStore();
    saveTabs(s, "k", [shell, node]);
    expect(JSON.parse(s.m.get("k")!)).toEqual({ v: 1, tabs: [shell, node] });
    expect(loadTabs(s, "k", 8)).toEqual([shell, node]);
    saveTabs(s, "k", []);
    expect(s.m.has("k")).toBe(false);
  });

  it("keeps the newest tabs up to the limit", () => {
    const tabs = ["a", "b", "c"].map((p) => ({ ...shell, pod: p }));
    const s = memStore({ k: JSON.stringify({ v: 1, tabs }) });
    expect(loadTabs(s, "k", 2).map((t) => t.pod)).toEqual(["b", "c"]);
    expect(loadTabs(s, "k", 0)).toEqual([]);
  });

  it("drops what it would not open: bad JSON, other versions, broken targets, extra fields", () => {
    expect(loadTabs(memStore({ k: "{" }), "k", 8)).toEqual([]);
    expect(loadTabs(memStore({ k: JSON.stringify({ v: 2, tabs: [shell] }) }), "k", 8)).toEqual([]);
    expect(loadTabs(null, "k", 8)).toEqual([]);
    expect(cleanTarget({ ...shell, session: "secret-token" })).toEqual(shell);
    expect(cleanTarget({ ...shell, mode: "rm" })).toBeNull();
    expect(cleanTarget({ ...shell, cluster: "Bad Cluster!" })).toBeNull();
    expect(cleanTarget({ ...shell, pod: "a/b" })).toBeNull();
    expect(cleanTarget({ cluster: "lab", mode: "node" })).toBeNull();
    expect(cleanTarget({ ...node, profile: "root" })).toBeNull();
    expect(cleanTarget({ ...node, image: "" })).toBeNull();
    expect(cleanTarget("x")).toBeNull();
  });

  it("survives a store that throws", () => {
    const bad = {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("quota");
      },
      removeItem: () => {},
    };
    expect(loadTabs(bad, "k", 8)).toEqual([]);
    expect(() => saveTabs(bad, "k", [shell])).not.toThrow();
  });
});
