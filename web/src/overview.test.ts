import { describe, expect, it, vi } from "vitest";
import { at, NOW, REPORT } from "./test/overview";
import { age, blocksOf, cpuText, filterRows, healthText, memText, objectDescribe, objectList, selectable, stepBlock } from "./overview";


const reg = {
  byGroupResource: (g: string, r: string) =>
    (({ "/pods": { urlName: "pods", namespaced: true }, "/nodes": { urlName: "nodes", namespaced: false }, "apps/deployments": { urlName: "deployments", namespaced: true } }) as Record<string, any>)[`${g}/${r}`] as any,
};


describe("overview rows", () => {
  it("formats ages and amounts as k9s does", () => {
    expect([age(at(5), NOW), age(at(300), NOW), age(at(7200), NOW), age(at(5 * 86400), NOW)]).toEqual(["5s", "5m", "2h", "5d"]);
    expect([cpuText(250), cpuText(1500), cpuText(12000)]).toEqual(["250m", "1.5", "12"]);
    expect([memText(512 * 2 ** 20), memText(1.25 * 2 ** 30), memText(16 * 2 ** 30)]).toEqual(["512Mi", "1.3Gi", "16Gi"]);
  });

  it("builds the four blocks", () => {
    const [att, ns, cl, ev] = blocksOf(REPORT, NOW);
    expect(att!.rows.map((r) => [r.level, ...r.cells.slice(0, 4)])).toEqual([
      ["crit", "Pod", "shop/web-1", "CrashLoopBackOff", "5m"],
      ["warn", "Node", "n2", "Cordoned", "2h"],
    ]);
    expect(ns!.rows.map((r) => [r.level, ...r.cells])).toEqual([
      ["crit", "shop", "4", "1", "2", "1.5", "3Gi"],
      ["dim", "empty", "0", "0", "0", "n/a", "n/a"],
    ]);
    expect(cl!.rows.map((r) => r.cells.join(": "))).toEqual([
      "Version: v1.31.0",
      "Nodes: 3/3 ready, 1 cordoned",
      "CPU: 1 of 4 cores (25%)",
      "Memory: 7Gi of 8Gi (88%)",
      "Health: warn: pods warn (1 failing), events no access (! for details)",
    ]);
    expect(cl!.rows.find((r) => r.key === "mem")!.level).toBe("warn");
    expect(ev!.rows.map((r) => (r.heading ? `# ${r.cells[0]}` : r.cells.slice(0, 3).join(" ")))).toEqual([
      "# Warning events, last hour (2)",
      "×7 BackOff Pod/shop/web-1",
      "# Changed workloads, last hour (1)",
      "Deployment scaled to 3 shop/web",
    ]);
  });

  it("hides the cluster block without nodes, and Tab skips it", () => {
    const blocks = blocksOf({ ...REPORT, cluster: undefined }, NOW);
    const hidden = blocks.map((b) => !!b.hidden);
    expect(hidden).toEqual([false, false, true, false]);
    expect(stepBlock(1, 1, hidden)).toBe(3);
    expect(stepBlock(3, 1, hidden)).toBe(0);
    expect(stepBlock(0, -1, hidden)).toBe(3);
    expect(stepBlock(3, -1, hidden)).toBe(1);
  });

  it("filters a block as a list filters, keeping its headings", () => {
    const ev = blocksOf(REPORT, NOW)[3]!;
    expect(filterRows(ev.rows, "scaled").map((r) => r.key)).toEqual(["h-events", "h-changes", "c|Deployment|shop|web"]);
    expect(selectable(filterRows(blocksOf(REPORT, NOW)[1]!.rows, "!shop")).map((r) => r.key)).toEqual(["empty"]);
    expect(filterRows(blocksOf(REPORT, NOW)[0]!.rows, "^pod.*crash").map((r) => r.cells[1])).toEqual(["shop/web-1"]);
  });

  it("says the health in a few words", () => {
    expect(healthText({ severity: "ok", sections: { nodes: "ok", pods: "info" }, failingPods: 0 })).toBe("healthy");
    expect(healthText({ severity: "crit", sections: { nodes: "crit" }, failingPods: 0 })).toBe("crit: nodes crit");
  });
});

describe("where a row leads", () => {
  it("opens the list of an object filtered to it, with the cursor on it", () => {
    expect(objectList({ kind: "Pod", namespace: "shop", name: "web-1" }, reg)).toEqual({ route: { ns: "shop", resource: "pods", filter: "web-1" }, cursor: { ns: "shop", name: "web-1" } });
    expect(objectList({ kind: "Node", name: "n2" }, reg)).toEqual({ route: { ns: "_", resource: "nodes", filter: "n2" }, cursor: { ns: "", name: "n2" } });
    expect(objectDescribe({ kind: "Deployment", namespace: "shop", name: "web" }, reg)).toEqual({ ns: "shop", resource: "deployments", name: "web", view: "describe" });
    expect(objectList({ kind: "Widget", namespace: "shop", name: "x" }, reg)).toBeNull();
    expect(objectList({ kind: "Pod", name: "no-namespace" }, reg)).toBeNull();
  });

  it("getOverview fetches /api/overview and stepBlock returns from when all blocks are hidden", async () => {
    const { getOverview, stepBlock, BLOCKS } = await import("./overview");
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ nodes: [], work: [], changes: [], notes: [] }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    const rep = await getOverview();
    expect(rep.notes).toEqual([]);
    expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining("/api/overview"), expect.objectContaining({ headers: expect.objectContaining({ "X-K9w-Background": "1" }) }));
    vi.unstubAllGlobals();

    expect(stepBlock(2, 1, BLOCKS.map(() => true))).toBe(2);
    expect(objectList({ kind: "Pod", namespace: "shop", name: "p1" }, { byGroupResource: () => undefined })).toBeNull();

    // Additional overview formatting/branch coverage
    const { percent } = await import("./overview");
    expect(age("not-a-date", 1000)).toBe("");
    expect(percent({ used: 5, alloc: 0 })).toBe(0);
    expect(healthText({ severity: "info", sections: { nodes: "no_access", pods: "timeout", events: "error", api: "ok" }, failingPods: 0 })).toContain("nodes no access");
    expect(healthText({ severity: "warn", sections: {}, failingPods: 0 })).toBe("warn");
    const blocks = blocksOf(
      {
        at: "2026-01-01T00:00:00Z",
        limited: false,
        attention: [],
        namespaces: [{ name: "empty", pods: 0, failing: 0, workloads: 0 }],
        cluster: {
          version: "",
          nodes: 2,
          ready: 2,
          cordoned: 1,
          truncated: true,
          cpu: { used: 950, alloc: 1000 },
          mem: { used: 800, alloc: 1000 },
          metricsNote: undefined,
          health: { severity: "warn", sections: { pods: "warn" }, failingPods: 1 },
        },
        events: [{ reason: "BackOff", count: 2, occurrences: 2, newest: "2026-01-01T00:00:00Z", message: "restarting" }],
        changes: [{ kind: "Deployment", namespace: "shop", name: "web", what: "updated", at: "2026-01-01T00:00:00Z" }],
        notes: [],
      },
      Date.parse("2026-01-01T00:01:00Z"),
    );
    expect(blocks.find((b) => b.id === "namespaces")!.rows[0]!.level).toBe("dim");
    expect(blocks.find((b) => b.id === "cluster")!.rows[1]!.level).toBe("warn");
    expect(blocks.find((b) => b.id === "cluster")!.rows[2]!.level).toBe("crit");
    expect(blocks.find((b) => b.id === "cluster")!.rows[3]!.level).toBe("warn");
    expect(blocks.find((b) => b.id === "events")!.rows.some((r) => r.key === "e|BackOff" && r.level === "warn")).toBe(true);
  });
});
