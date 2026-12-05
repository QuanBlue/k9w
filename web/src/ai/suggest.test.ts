import { describe, expect, it } from "vitest";
import { rotate, starters } from "./suggest";

const pod = { namespace: "default", gvr: "v1/pods", name: "crashy", view: "table" };

describe("starters", () => {
  it("asks about the pod in the context first", () => {
    const l = starters(pod, 6);
    expect(l).toHaveLength(6);
    expect(l[0]).toBe("Why is crashy restarting or not ready?");
    expect(l[1]).toContain("logs of crashy");
  });
  it("asks about a namespace when no object is selected", () => {
    const l = starters({ namespace: "shop", gvr: "v1/pods", name: "", view: "table" }, 6);
    expect(l[0]).toBe("Summarise the health of namespace shop");
    expect(l).toContain("What changed in shop in the last hour?");
  });
  it("uses the namespace object itself", () => {
    expect(starters({ namespace: "", gvr: "v1/namespaces", name: "shop", view: "table" }, 2)[0]).toContain("namespace shop");
  });
  it("is general without a context, with no duplicates, and respects the limit", () => {
    const l = starters(null, 4);
    expect(l).toHaveLength(4);
    expect(l[0]).toBe("Which pods are failing?");
    expect(new Set(starters(pod, 6)).size).toBe(6);
    expect(starters(pod, 0)).toEqual([]);
    expect(starters(null, 99).length).toBeLessThanOrEqual(10);
  });
  it("handles workloads, nodes and unknown kinds, and shortens long names", () => {
    expect(starters({ namespace: "a", gvr: "apps/v1/deployments", name: "web", view: "table" }, 1)[0]).toContain("web");
    expect(starters({ namespace: "", gvr: "v1/nodes", name: "n1", view: "table" }, 1)[0]).toContain("node n1");
    expect(starters({ namespace: "a", gvr: "example.io/v1/widgets", name: "w", view: "yaml" }, 1)[0]).toBe("Explain widget w");
    expect(starters({ namespace: "a", gvr: "v1/pods", name: "x".repeat(100), view: "table" }, 1)[0]!.length).toBeLessThan(90);
  });
});

describe("rotate", () => {
  it("takes n from an index, round the list", () => {
    expect(rotate(["a", "b", "c"], 2, 2)).toEqual(["c", "a"]);
    expect(rotate(["a"], 5, 3)).toEqual(["a"]);
    expect(rotate([], 0, 3)).toEqual([]);
  });
});

describe("suggest services starter", () => {
  it("returns service-specific starters", () => {
    const s = starters({ gvr: "v1/services", namespace: "shop", name: "api", view: "describe" }, 4);
    expect(s[0]).toContain("endpoints");
  });
});
