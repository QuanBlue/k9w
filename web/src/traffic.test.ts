import { describe, expect, it, vi } from "vitest";
import { completions, parseCommand } from "./command";
import { FALLBACK, Registry } from "./resources";
import { sortValue } from "./table/sort";
import {
  buildTrafficTable,
  canShowGraph,
  edgeCellClass,
  edgeRowState,
  emptyStateFor,
  filterEdges,
  formatBytesPerSec,
  formatCallersNotice,
  formatFailed,
  formatLatency,
  formatRps,
  GRAPH_MAX_EDGES,
  GRAPH_MAX_NODES,
  isDescribableNode,
  nextWindow,
  nodeLabel,
  splitLabel,
  staleAgeText,
  type TrafficCode,
  type TrafficEdge,
  type TrafficNode,
} from "./traffic";
import TrafficCallers from "./components/TrafficCallers";
import { createComponent, createNode, render, textOf } from "./test/renderer";

const reg = new Registry(FALLBACK);

describe("traffic command parser & completions", () => {
  it("refuses :traffic and :tm when features.trafficmap is off", () => {
    for (const cmd of [":traffic", ":tm", ":traffic shop", ":tm all"]) {
      const r = parseCommand(cmd, reg, { trafficMap: false });
      expect(r).toEqual({
        kind: "error",
        message: "traffic map is disabled; enable it in Admin > Clusters > Edit > General",
      });
    }
  });

  it("parses :traffic and :tm with optional namespace or all when enabled", () => {
    expect(parseCommand(":traffic", reg, { trafficMap: true })).toEqual({ kind: "traffic" });
    expect(parseCommand(":tm", reg, { trafficMap: true })).toEqual({ kind: "traffic" });
    expect(parseCommand(":traffic shop", reg, { trafficMap: true })).toEqual({ kind: "traffic", ns: "shop" });
    expect(parseCommand(":tm all", reg, { trafficMap: true })).toEqual({ kind: "traffic", ns: "" });
    expect(parseCommand(":traffic -A", reg, { trafficMap: true })).toEqual({ kind: "traffic", ns: "" });
    expect(parseCommand(":traffic BAD_NS", reg, { trafficMap: true })).toMatchObject({ kind: "error" });
    expect(parseCommand(":traffic a b", reg, { trafficMap: true })).toMatchObject({ kind: "error" });
  });

  it("completes :traffic and :tm only when enabled, plus namespaces", () => {
    expect(completions("traff", reg, ["default", "shop"], { trafficMap: false })).not.toContain("traffic");
    expect(completions("traff", reg, ["default", "shop"], { trafficMap: true })).toContain("traffic");
    expect(completions("t", reg, ["default", "shop"], { trafficMap: true })).toContain("tm");
    expect(completions("traffic s", reg, ["default", "shop"], { trafficMap: true })).toEqual(["traffic shop"]);
    expect(completions("tm a", reg, ["default", "shop"], { trafficMap: true })).toEqual(["tm all"]);
  });
});

describe("traffic formatting, columns, filtering and labels", () => {
  const nodes: TrafficNode[] = [
    { id: "Deployment/shop/web", kind: "Deployment", namespace: "shop", name: "web", traced: true },
    { id: "Deployment/shop/pay", kind: "Deployment", namespace: "shop", name: "pay", traced: true },
    { id: "StatefulSet/shop/cache", kind: "StatefulSet", namespace: "shop", name: "cache", traced: false },
    { id: "OtherNamespaces", kind: "OtherNamespaces", traced: true },
    { id: "External", kind: "External", name: "MariaDB", traced: false },
    { id: "UntracedCaller", kind: "UntracedCaller", traced: false },
    { id: "Unresolved", kind: "Unresolved", traced: false },
  ];

  it("formats absent figures as '-' and never 0", () => {
    expect(formatRps(undefined)).toBe("-");
    expect(formatRps(Number.NaN)).toBe("-");
    expect(formatRps(0)).toBe("0.0");
    expect(formatRps(41.23)).toBe("41.2");
    expect(formatRps(125.6)).toBe("126");

    expect(formatFailed(undefined)).toBe("-");
    expect(formatFailed(0)).toBe("0.0%");
    expect(formatFailed(0.002)).toBe("0.2% warn");
    expect(formatFailed(0.076)).toBe("7.6% fail");

    expect(formatBytesPerSec(undefined)).toBe("-");
    expect(formatBytesPerSec(512)).toBe("512 B/s");
    expect(formatBytesPerSec(2048)).toBe("2.0 KB/s");
    expect(formatBytesPerSec(3 * 1024 * 1024)).toBe("3.0 MB/s");

    expect(formatLatency(undefined)).toBe("-");
    expect(formatLatency(0.014)).toBe("14.0 ms");
    expect(formatLatency(1.25)).toBe("1.25 s");
  });

  it("sorts BYTES/S values by magnitude across units", () => {
    expect(sortValue("BYTES/S", "512 B/s")).toBe(512);
    expect(sortValue("BYTES/S", "2.0 KB/s")).toBe(2048);
    expect(sortValue("BYTES/S", "1.5 MB/s")).toBe(1.5 * 1024 * 1024);
    expect(Number.isNaN(sortValue("BYTES/S", "-") as number)).toBe(true);
  });

  it("renders special node labels and marks untraced workloads without describe on synthetic nodes", () => {
    expect(nodeLabel(nodes[2], "StatefulSet/shop/cache")).toBe("cache (not traced)");
    expect(nodeLabel(nodes[3], "OtherNamespaces")).toBe("Other namespaces");
    expect(nodeLabel(nodes[4], "External")).toBe("External (MariaDB)");
    expect(nodeLabel(nodes[5], "UntracedCaller")).toBe("Untraced caller");
    expect(nodeLabel(nodes[6], "Unresolved")).toBe("Unresolved service");

    expect(isDescribableNode(nodes[0])).toBe(true);
    expect(isDescribableNode(nodes[2])).toBe(true);
    expect(isDescribableNode(nodes[3])).toBe(false);
    expect(isDescribableNode(nodes[4])).toBe(false);
    expect(isDescribableNode(nodes[5])).toBe(false);
    expect(isDescribableNode(nodes[6])).toBe(false);
  });

  it("shows RPS, FAILED, BYTES/S and DIR columns only when present, and marks undirected edges with <->", () => {
    const otelOnly: TrafficEdge[] = [
      { from: "Deployment/shop/web", to: "Deployment/shop/pay", kind: "request", rps: 12, failedRatio: 0.08, source: "otel", directed: true },
      { from: "Deployment/shop/web", to: "StatefulSet/shop/cache", kind: "database", rps: 40, failedRatio: 0, source: "otel", directed: true },
    ];
    const t1 = buildTrafficTable(nodes, otelOnly);
    expect(t1.cols.map((c) => c.name)).toEqual(["FROM", "TO", "RPS", "FAILED", "KIND"]);
    expect(t1.rows[0]!.cells).toEqual(["web", "pay", "12.0", "8.0% fail", "request"]);
    expect(t1.rows[1]!.cells).toEqual(["web", "cache", "40.0", "0.0%", "db"]);

    expect(edgeRowState(otelOnly[0])).toBe("st-err");
    expect(edgeRowState(otelOnly[1])).toBe("st-ok");
    expect(edgeCellClass("FAILED", "8.0% fail", otelOnly[0], t1.nodeById)).toBe("tm-cell-err");
    expect(edgeCellClass("TO", "cache", otelOnly[1], t1.nodeById)).toBe("tm-untraced");

    const obiUndirected: TrafficEdge[] = [
      { from: "Deployment/shop/pay", to: "StatefulSet/shop/cache", kind: "network", bytesPerSec: 4096, source: "obi", directed: false },
    ];
    const t2 = buildTrafficTable(nodes, obiUndirected);
    expect(t2.cols.map((c) => c.name)).toEqual(["FROM", "DIR", "TO", "BYTES/S", "KIND"]);
    expect(t2.rows[0]!.cells).toEqual(["pay", "<->", "cache", "4.0 KB/s", "network"]);
  });

  it("puts failures first, then calls by rate, then network links by bytes", () => {
    const e = (to: string, o: Partial<TrafficEdge>): TrafficEdge => ({ from: "a", to, kind: "request", source: "otel", directed: true, ...o });
    const list = [
      e("small-link", { kind: "network", bytesPerSec: 10 }),
      e("big-link", { kind: "network", bytesPerSec: 9000 }),
      e("slow", { rps: 1, failedRatio: 0 }),
      e("busy", { rps: 50, failedRatio: 0 }),
      e("failing", { rps: 0.1, failedRatio: 0.3 }),
    ];
    const t = buildTrafficTable([], list);
    expect(t.rows.map((r) => r.cells[1])).toEqual(["failing", "busy", "slow", "big-link", "small-link"]);
    // The table sorts by name when no column is chosen.
    expect([...t.rows].sort((x, y) => x.name.localeCompare(y.name))).toEqual(t.rows);
  });

  it("splits the namespace from the name", () => {
    expect(splitLabel(nodes[0], "", { showNs: true })).toEqual(["shop/", "web"]);
    expect(splitLabel(nodes[0], "")).toEqual(["", "web"]);
    expect(splitLabel(nodes[4], "", { showNs: true })).toEqual(["", "External (MariaDB)"]);
  });

  it("filters to failing edges only and cycles windows", () => {
    const edges: TrafficEdge[] = [
      { from: "a", to: "b", kind: "request", rps: 10, failedRatio: 0, source: "otel", directed: true },
      { from: "a", to: "c", kind: "request", rps: 5, failedRatio: 0.02, source: "otel", directed: true },
      { from: "a", to: "d", kind: "network", bytesPerSec: 100, source: "obi", directed: false },
    ];
    expect(filterEdges(edges, false)).toHaveLength(3);
    expect(filterEdges(edges, true).map((e) => e.to)).toEqual(["c"]);

    expect(nextWindow("15m")).toBe("1h");
    expect(nextWindow("7d")).toBe("15m");
    expect(nextWindow("15m", ["15m", "24h"])).toBe("24h");
  });

  it("enforces graph node/edge caps and formats stale age", () => {
    const mkNodes = (n: number): TrafficNode[] => Array.from({ length: n }, (_, i) => ({ id: `n${i}`, kind: "Deployment", namespace: "ns", name: `n${i}`, traced: true }));
    const mkEdges = (n: number): TrafficEdge[] => Array.from({ length: n }, (_, i) => ({ from: `n0`, to: `n${i}`, kind: "request", source: "otel", directed: true }));
    expect(canShowGraph(mkNodes(GRAPH_MAX_NODES), mkEdges(GRAPH_MAX_EDGES))).toBe(true);
    expect(canShowGraph(mkNodes(GRAPH_MAX_NODES + 1), [])).toBe(false);
    expect(canShowGraph([], mkEdges(GRAPH_MAX_EDGES + 1))).toBe(false);

    const now = Date.parse("2026-12-22T12:00:00Z");
    expect(staleAgeText("2026-12-22T11:55:00Z", now)).toBe("5m");
    expect(staleAgeText("2026-12-22T11:59:45Z", now)).toBe("<1m");
    expect(staleAgeText("2026-12-22T09:00:00Z", now)).toBe("3h");
  });
});

describe("traffic empty states", () => {
  it.each<TrafficCode>(["no_source", "no_series", "no_labels", "no_traffic", "unreachable"])(
    "returns title and actionable next step for %s",
    (code) => {
      const info = emptyStateFor(code, undefined, "15m");
      expect(info.title.length).toBeGreaterThan(5);
      expect(info.nextStep.length).toBeGreaterThan(10);
      expect(info.action).toBeTruthy();
    },
  );
});

describe("delete / scale-to-0 callers notice", () => {
  it("formats named callers, hidden callers in other namespaces, and empty 24 h state", () => {
    expect(
      formatCallersNotice({
        supported: true,
        window: "24h",
        callers: [
          { node: { id: "Deployment/shop/web", kind: "Deployment", namespace: "shop", name: "web", traced: true } },
          { node: { id: "Deployment/shop/checkout", kind: "Deployment", namespace: "shop", name: "checkout", traced: true } },
        ],
        otherNamespaces: false,
        untracedCaller: false,
      }, "shop"),
    ).toEqual({ hasCallers: true, text: "Called by web, checkout in the last 24 h." });

    expect(
      formatCallersNotice({
        supported: true,
        window: "24h",
        callers: [{ node: { id: "Deployment/shop/web", kind: "Deployment", namespace: "shop", name: "web", traced: true } }],
        otherNamespaces: true,
        untracedCaller: false,
      }, "shop"),
    ).toEqual({ hasCallers: true, text: "Called by web and callers in other namespaces in the last 24 h." });

    expect(
      formatCallersNotice({
        supported: true,
        window: "24h",
        callers: [],
        otherNamespaces: false,
        untracedCaller: false,
      }, "shop"),
    ).toEqual({
      hasCallers: false,
      text: "No caller seen in 24 h. Callers without tracing are not visible, so this does not prove it is unused.",
    });

    expect(
      formatCallersNotice({ supported: false, window: "24h", callers: [], otherNamespaces: false, untracedCaller: false }),
    ).toBeNull();
  });

  it("TrafficCallers stays silent on fetch errors and never blocks", async () => {
    const spy = vi.spyOn(globalThis, "fetch").mockRejectedValueOnce(new Error("boom"));
    const root = createNode("root");
    const dispose = render(() => createComponent(TrafficCallers as any, { kind: "Deployment", namespace: "shop", name: "api" }) as any, root);
    await new Promise((r) => setTimeout(r, 20));
    expect(textOf(root)).toBe("");
    dispose();
    spy.mockRestore();
  });
});
