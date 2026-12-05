import { describe, expect, it } from "vitest";
import { at, NOW, REPORT } from "./test/overview";
import { OVERVIEW_BLOCKS } from "./names";
import { age, blockIndex, BLOCKS, blocksOf, byReason, ONLY_FAILING, onlyLabel, topRows, changeTimeline, cpuText, filterRows, healthBadges, healthText, kpis, memText, nextReason, objectDescribe, objectList, reasonCounts, selectable, stepBlock, warningTimeline, type OverviewReport } from "./overview";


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
});

describe("the details of the overview", () => {
  it("has one address per block", () => {
    expect(BLOCKS.map((b) => b.id)).toEqual(OVERVIEW_BLOCKS);
    expect([blockIndex("attention"), blockIndex("events"), blockIndex(undefined), blockIndex("pods")]).toEqual([0, 3, -1, -1]);
  });
});

describe("the charts of the overview", () => {
  const rich: OverviewReport = {
    ...REPORT,
    attention: [
      ...REPORT.attention,
      { severity: "warn", kind: "Pod", namespace: "shop", name: "old", reason: "Restarts", message: "restarted 9 times, the last 12h ago", since: at(12 * 3600) },
      { severity: "warn", kind: "Pod", namespace: "shop", name: "new", reason: "Restarts", message: "restarted 6 times, the last 5m ago", since: at(300) },
      { severity: "warn", kind: "Pod", namespace: "shop", name: "wait", reason: "Pending", message: "unschedulable", since: at(600) },
    ],
    namespaces: [
      { name: "quiet", pods: 0, failing: 0, workloads: 1, cpu: 0, mem: 0 },
      { name: "busy", pods: 9, failing: 0, workloads: 3, cpu: 500, mem: 2 ** 30 },
      ...REPORT.namespaces,
    ],
    cluster: { ...REPORT.cluster!, requests: { cpu: 2000, mem: 2 ** 30 }, allocatable: { cpu: 4000, mem: 8 * 2 ** 30 } },
    pods: { total: 14, running: 10, pending: 1, failed: 1, succeeded: 1, crashLoop: 1, unknown: 0 },
    warningTimeline: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1],
  };

  it("counts block 1 by reason, the worst first, and a chip filters it", () => {
    expect(reasonCounts(rich).map((r) => [r.reason, r.count, r.level])).toEqual([
      ["CrashLoopBackOff", 1, "crit"],
      ["Pending", 1, "warn"],
      ["Cordoned", 1, "warn"],
      ["Restarts", 2, "warn"],
    ]);
    const rows = blocksOf(rich, NOW)[0]!.rows;
    expect(byReason(rows, "Restarts").map((r) => r.cells[1])).toEqual(["shop/old", "shop/new"]);
    expect(byReason(rows, "").length).toBe(5);
    // "Failing pods": the pods the tile counts, not the old restarts nor the node.
    expect(byReason(rows, ONLY_FAILING).map((r) => r.cells[1])).toEqual(["shop/web-1", "shop/new", "shop/wait"]);
    expect([onlyLabel(ONLY_FAILING), onlyLabel("Pending")]).toEqual(["failing pods", "reason Pending"]);
    // The summary card: the three worst rows, never a faded one.
    expect(topRows(rows, 3).map((r) => r.cells[1])).toEqual(["shop/web-1", "n2", "shop/new"]); // the rows in the order of the report
    // A restart older than an hour is faded; a recent one is not.
    expect(rows.filter((r) => r.faded).map((r) => r.cells[1])).toEqual(["shop/old"]);
    expect([nextReason(["A", "B"], ""), nextReason(["A", "B"], "A"), nextReason(["A", "B"], "B"), nextReason([], "A"), nextReason(["A"], "gone")]).toEqual(["A", "B", "", "", "A"]);
  });

  it("sorts the namespaces by failing, then pods, with bars scaled to the column and the empty ones dim", () => {
    const ns = blocksOf(rich, NOW)[1]!.rows;
    expect(ns.map((r) => [r.key, r.level])).toEqual([
      ["shop", "crit"],
      ["busy", "ok"],
      ["empty", "dim"],
      ["quiet", "dim"],
    ]);
    expect(ns[0]!.bars).toEqual({ 4: 1, 5: 1 });
    expect(ns[1]!.bars).toEqual({ 4: 500 / 1500, 5: 1 / 3 });
    expect(ns[2]!.bars).toEqual({}); // no metrics: no bar, "n/a"
  });

  it("draws the cluster as gauges, a pod phase bar and health badges", () => {
    const cl = blocksOf(rich, NOW)[2]!.rows;
    const cpu = cl.find((r) => r.key === "cpu")!;
    expect(cpu.cells[1]).toBe("1 of 4 cores (25%, requests 50%)");
    expect(cpu.viz).toMatchObject({ kind: "gauge", used: 1000, alloc: 4000, req: 2000 });
    const pods = cl.find((r) => r.key === "pods")!;
    expect(pods.cells[1]).toBe("Running 10, Pending 1, CrashLoop 1, Failed 1, Succeeded 1");
    expect(pods.viz).toMatchObject({ kind: "stack" });
    expect(cl.find((r) => r.key === "health")!.viz).toEqual({
      kind: "badges",
      items: [
        { label: "warn", level: "warn" },
        { label: "nodes ok", level: "ok" },
        { label: "pods warn (1 failing)", level: "warn" },
        { label: "events no access", level: "dim" },
        { label: "api ok", level: "ok" },
      ],
    });
    expect(healthBadges({ severity: "ok", sections: {}, failingPods: 0 })).toEqual([]);
    // Without the pod counts (an older server), no phase bar.
    expect(blocksOf(REPORT, NOW)[2]!.rows.some((r) => r.key === "pods")).toBe(false);
  });

  it("puts the tiles in a strip, coloured only when they need attention", () => {
    expect(kpis(rich).map((k) => [k.key, k.value, k.level])).toEqual([
      ["nodes", "3/3", "warn"], // one cordoned
      ["pods", "10/14", "ok"],
      ["failing", "1", "crit"],
      ["warnings", "2", "warn"],
      ["cpu", "25%", "ok"],
      ["mem", "88%", "warn"],
    ]);
    expect(kpis(rich).find((k) => k.key === "cpu")!.gauge).toBe(0.25);
    // A user who may not read the nodes: no node, CPU or memory tile.
    expect(kpis({ ...rich, cluster: undefined }).map((k) => k.key)).toEqual(["pods", "failing", "warnings"]);
    const quiet = kpis({ ...rich, namespaces: [], events: [], cluster: { ...rich.cluster!, cordoned: 0, cpu: undefined, mem: undefined, metricsNote: "metrics-server is not installed" } });
    expect(quiet.map((k) => [k.key, k.value, k.level])).toEqual([
      ["nodes", "3/3", "ok"],
      ["pods", "10/14", "ok"],
      ["failing", "0", "ok"],
      ["warnings", "0", "ok"],
      ["cpu", "n/a", "dim"],
      ["mem", "n/a", "dim"],
    ]);
  });

  it("counts the changes per 5 minutes of the last hour, the oldest first", () => {
    const r: OverviewReport = { ...rich, at: at(0), changes: [at(60), at(240), at(600), at(3599), at(4000)].map((t, i) => ({ kind: "Deployment", namespace: "shop", name: `d${i}`, what: "spec changed", at: t })) };
    expect(changeTimeline(r)).toEqual([1, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 2]); // 10 min ago is in the 10-15 min slot
    expect(warningTimeline(rich)).toEqual(rich.warningTimeline);
    expect(warningTimeline(REPORT)).toBeNull();
  });
});
