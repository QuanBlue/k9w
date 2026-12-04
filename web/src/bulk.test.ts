import { describe, expect, it } from "vitest";
import { ApiError } from "./api";
import { confirmWord, isBulkAction, namespaceCounts, riskyNamespaces, runBulk, summary, type BulkResult, type BulkRow } from "./bulk";

const pods = { group: "", resource: "pods" };
const deploys = { group: "apps", resource: "deployments", scalable: true };
const nodes = { group: "", resource: "nodes" };
const namespaces = { group: "", resource: "namespaces" };
const rows = (n: number, ns = "default"): BulkRow[] => Array.from({ length: n }, (_, i) => ({ key: `k${i}`, ns, name: `r${i}` }));

describe("which keys act on marks", () => {
  it("offers what the resource has", () => {
    expect(isBulkAction("delete", deploys)).toBe(true);
    expect(isBulkAction("kill", pods)).toBe(true);
    expect(isBulkAction("kill", deploys)).toBe(false);
    expect(isBulkAction("restart", deploys)).toBe(true);
    expect(isBulkAction("restart", pods)).toBe(false);
    expect(isBulkAction("scale", deploys)).toBe(true);
    expect(isBulkAction("cordon", nodes)).toBe(true);
    expect(isBulkAction("drain", nodes)).toBe(false);
    expect(isBulkAction("setImage", deploys)).toBe(false);
    expect(isBulkAction("edit", deploys)).toBe(false);
  });
});

describe("the confirm dialog", () => {
  it("counts the namespaces; a Namespace object is its own", () => {
    expect(namespaceCounts([...rows(2, "b"), ...rows(1, "a")], pods)).toEqual([
      ["a", 1],
      ["b", 2],
    ]);
    expect(namespaceCounts([{ key: "x", ns: "", name: "team" }], namespaces)).toEqual([["team", 1]]);
  });

  it("names system and protected namespaces", () => {
    const list = [...rows(1, "kube-system"), ...rows(1, "openshift-etcd"), ...rows(1, "k9w"), ...rows(1, "default")];
    expect(riskyNamespaces(list, pods, ["k9w"])).toEqual(["k9w", "kube-system", "openshift-etcd"]);
    expect(riskyNamespaces([{ key: "x", ns: "", name: "kube-public" }], namespaces)).toEqual(["kube-public"]);
    expect(riskyNamespaces(rows(1, ""), nodes, ["k9w"])).toEqual([]);
  });

  it("asks for the typed count", () => {
    expect(confirmWord("delete", rows(2), pods)).toBe("2");
    expect(confirmWord("kill", rows(1), pods)).toBe("1");
    expect(confirmWord("restart", rows(5), deploys)).toBeUndefined();
    expect(confirmWord("restart", rows(6), deploys)).toBe("6");
    expect(confirmWord("scale", rows(2, "kube-system"), deploys)).toBe("2");
    expect(confirmWord("restart", rows(2, "prod"), deploys, ["prod"])).toBe("2");
  });
});

describe("running a batch", () => {
  async function run(fail: Record<string, ApiError>, stopAfter = Infinity) {
    const out: Record<string, BulkResult> = {};
    const sent: string[] = [];
    await runBulk({
      action: "delete",
      rows: rows(4),
      run: async (r) => {
        sent.push(r.name);
        const e = fail[r.name];
        if (e) throw e;
      },
      onResult: (r, res) => (out[r.name] = res),
      stopped: () => sent.length >= stopAfter,
    });
    return { out, sent };
  }

  it("goes on after a failed row and says how each went", async () => {
    const { out, sent } = await run({ r1: new ApiError(403, "namespace_protected", "namespace k9w is protected"), r2: new ApiError(504, "outcome_unknown", "no clear answer") });
    expect(sent).toEqual(["r0", "r1", "r2", "r3"]);
    expect(Object.values(out).map((r) => r.status)).toEqual(["done", "failed", "unknown", "done"]);
    expect(out.r1!.message).toContain("namespace k9w is protected");
    expect(summary("delete", Object.values(out))).toEqual({ ok: false, text: "2 of 4 deleted, 1 failed, 1 unknown" });
  });

  it("stops at a refused step-up: the rest is not sent", async () => {
    const { out, sent } = await run({ r1: new ApiError(401, "stepup_required", "verify") });
    expect(sent).toEqual(["r0", "r1"]);
    expect(Object.values(out).map((r) => r.status)).toEqual(["done", "failed", "skipped", "skipped"]);
  });

  it("stops when asked", async () => {
    const { out, sent } = await run({}, 2);
    expect(sent).toEqual(["r0", "r1"]);
    expect(Object.values(out).map((r) => r.status)).toEqual(["done", "done", "skipped", "skipped"]);
    expect(summary("delete", Object.values(out)).text).toBe("2 of 4 deleted, 2 skipped");
  });
});
