import { describe, expect, it, vi } from "vitest";
import { at, NOW, REPORT } from "./test/overview";
import { OVERVIEW_BLOCKS } from "./names";
import { fitRows, summaryLayout } from "./overview";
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

describe("the summary fills the frame", () => {
  it("lays the cards out with no empty slot, whichever are shown", () => {
    expect(summaryLayout(["attention", "namespaces", "cluster", "events"])).toMatchObject({ cols: "3fr 2fr", rows: "1fr 1fr", areas: '"att ns" "ev cl"' });
    // No nodes: Needs attention at full height on the left, the other two stacked on the right.
    expect(summaryLayout(["attention", "namespaces", "events"])).toEqual({ cols: "3fr 2fr", rows: "1fr 1fr", areas: '"att ns" "att ev"', area: { attention: "att", namespaces: "ns", events: "ev" } });
    // Given its lines, the top right card takes those (at most half) and the one below the rest.
    expect(summaryLayout(["attention", "namespaces", "events"], { namespaces: 5 }).rows).toBe("min(calc(var(--row-h) * 5), 50%) 1fr");
    expect(summaryLayout(["attention", "namespaces", "events"], { namespaces: 2 }).rows).toBe("min(calc(var(--row-h) * 4), 50%) 1fr");
    expect(summaryLayout(["attention", "namespaces", "cluster", "events"], { namespaces: 5 }).rows).toBe("1fr 1fr");
    expect(summaryLayout(["attention", "events"])).toMatchObject({ rows: "1fr", areas: '"att ev"' });
    expect(summaryLayout(["namespaces", "events"])).toMatchObject({ cols: "1fr 1fr", areas: '"ns ev"' });
    expect(summaryLayout(["events"])).toMatchObject({ cols: "1fr", areas: '"ev"' });
  });

  it("shows as many rows as fit, and +N more only when some are cut", () => {
    expect(fitRows(4, 10, 3)).toEqual({ shown: 4, more: 0 }); // header + 4 rows fit in 10 lines
    expect(fitRows(9, 10, 3)).toEqual({ shown: 9, more: 0 }); // exactly
    expect(fitRows(10, 10, 3)).toEqual({ shown: 8, more: 2 }); // a line for "+2 more"
    expect(fitRows(30, 1, 3)).toEqual({ shown: 0, more: 30 });
    expect(fitRows(30, null, 3)).toEqual({ shown: 3, more: 27 }); // not measured: the fallback
    expect(fitRows(2, null, 3)).toEqual({ shown: 2, more: 0 });
  });

  it("leaves out the columns that are n/a on every row, with a note", () => {
    const r: OverviewReport = { ...REPORT, namespaces: REPORT.namespaces.map(({ cpu: _c, mem: _m, ...n }) => n) };
    const ns = blocksOf(r, NOW)[1]!;
    expect(ns.header).toEqual(["NAMESPACE", "PODS", "FAILING", "WORKLOADS"]);
    expect(ns.rows[0]!.cells).toEqual(["shop", "4", "1", "2"]);
    expect(ns.note).toBe("no metrics: CPU and MEM hidden");
    expect(ns.cols).toBe("minmax(12ch, 1fr) 6ch 9ch 11ch");
    // With metrics on some rows the columns stay, n/a where a namespace has none.
    expect(blocksOf(REPORT, NOW)[1]!.note).toBeUndefined();
  });

  it("drops the KIND column when every row is of one kind, else gives it the longest kind's width", () => {
    const pods: OverviewReport = { ...REPORT, attention: REPORT.attention.filter((a) => a.kind === "Pod") };
    const att = blocksOf(pods, NOW)[0]!;
    expect(att.header.slice(0, 2)).toEqual(["POD (NAMESPACE/NAME)", "REASON"]);
    expect(att.rows[0]!.cells.slice(0, 3)).toEqual(["shop/web-1", "CrashLoopBackOff", "5m"]);
    expect([att.num, att.cardCells]).toEqual([[2], 3]);
    const mixed = blocksOf({ ...REPORT, attention: [...REPORT.attention, { severity: "warn", kind: "PersistentVolumeClaim", namespace: "shop", name: "data", reason: "Pending", message: "pending", since: at(600) }] }, NOW)[0]!;
    expect(mixed.cols!.startsWith("22ch ")).toBe(true);
    expect(blocksOf(REPORT, NOW)[0]!.cols!.startsWith("5ch ")).toBe(true); // Pod, Node: "KIND" itself
  });
});

describe("overview: the rarer reports", () => {
  const clusterRows = (r: OverviewReport) => blocksOf(r, NOW)[2]!.rows;
  const cell = (r: OverviewReport, key: string) => clusterRows(r).find((x) => x.key === key);

  it("an empty summary still has one area", () => {
    expect(summaryLayout([])).toEqual({ cols: "1fr", rows: "1fr", areas: '"."', area: {} });
  });

  it("orders unknown reasons before Restarts, then by count, then by name", () => {
    const item = (reason: string) => ({ severity: "warn" as const, kind: "Pod", namespace: "a", name: reason, reason, message: "", since: at(1) });
    const r: OverviewReport = { ...REPORT, attention: [item("Restarts"), item("Zeta"), item("Alpha"), item("Beta"), item("Beta"), item("Pending")] };
    expect(reasonCounts(r).map((c) => `${c.reason}:${c.count}`)).toEqual(["Pending:1", "Beta:2", "Alpha:1", "Zeta:1", "Restarts:1"]);
  });

  it("a cluster with nodes down, more not read, no metrics, no health and quiet pods", () => {
    const r: OverviewReport = {
      ...REPORT,
      events: [],
      changes: [],
      pods: { total: 2, running: 2, pending: 0, crashLoop: 0, failed: 0, succeeded: 0, unknown: 0 },
      cluster: { version: "", nodes: 3, ready: 2, cordoned: 0, truncated: true, metricsNote: "metrics-server is not installed" },
    };
    expect(cell(r, "version")!.cells[1]).toBe("n/a");
    expect(cell(r, "nodes")).toMatchObject({ level: "crit", cells: ["Nodes", "2/3 ready (more not read)"] });
    expect(cell(r, "cpu")).toMatchObject({ level: "dim", cells: ["CPU", "n/a (metrics-server is not installed)"], viz: undefined });
    expect(cell(r, "pods")!.level).toBe("ok");
    expect(cell(r, "health")).toBeUndefined();
    const ev = blocksOf(r, NOW)[3]!.rows.map((x) => x.cells[0]);
    expect(ev).toEqual(["Warning events, last hour (0)", "  none", "Changed workloads, last hour (0)", "  none"]);
    const k = kpis(r);
    expect(k.find((x) => x.key === "nodes")!.level).toBe("crit");
    expect(k.find((x) => x.key === "cpu")).toMatchObject({ value: "n/a", level: "dim", title: "CPU: metrics-server is not installed" });

    const bare: OverviewReport = { ...r, cluster: { nodes: 1, ready: 1, cordoned: 0 } };
    expect(cell(bare, "nodes")!.level).toBe("ok");
    expect(cell(bare, "mem")!.cells[1]).toBe("n/a");
    expect(kpis(bare).find((x) => x.key === "mem")).toMatchObject({ level: "dim", title: "Memory: no metrics" });
    expect(kpis(bare).find((x) => x.key === "nodes")!.level).toBe("ok");
  });

  it("health rows and badges for every severity and state", () => {
    const h = (severity: "ok" | "info" | "warn" | "crit", sections: Record<string, string>) => ({ ...REPORT, cluster: { ...REPORT.cluster!, health: { severity, sections, failingPods: 0 } } });
    const crit = cell(h("crit", { nodes: "crit", pods: "timeout", events: "error", api: "skipped" }), "health")!;
    expect(crit.level).toBe("crit");
    expect(crit.viz).toEqual({
      kind: "badges",
      items: [
        { label: "crit", level: "crit" },
        { label: "nodes crit", level: "crit" },
        { label: "pods timed out", level: "dim" },
        { label: "events n/a", level: "dim" },
        { label: "api skipped", level: "dim" },
      ],
    });
    const ok = cell(h("ok", { nodes: "ok" }), "health")!;
    expect(ok.level).toBe("ok");
    expect((ok.viz as { items: unknown[] }).items[0]).toEqual({ label: "healthy", level: "ok" });
  });

  it("an object of an unknown kind has no describe view", () => {
    const reg = { byGroupResource: () => undefined };
    expect(objectDescribe({ kind: "Widget", namespace: "a", name: "w" }, reg as never)).toBeNull();
  });
});

describe("overview: a limited report without pod counts", () => {
  it("counts the pods of the namespaces, says so, and an empty filter keeps every row", () => {
    const r: OverviewReport = { ...REPORT, limited: true, attention: [], pods: undefined };
    expect(kpis(r).find((x) => x.key === "pods")).toMatchObject({ value: "4/4", title: "4 of 4 pods running in your namespaces" });
    expect(blocksOf(r, NOW)[0]!.empty).toBe("Nothing needs attention in your namespaces.");
    const rows = blocksOf(REPORT, NOW)[3]!.rows;
    expect(filterRows(rows, "")).toEqual(rows);
  });
});
