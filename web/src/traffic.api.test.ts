// The traffic API client and its plain helpers: request URLs, limits, labels and formats.
import { afterEach, describe, expect, it, vi } from "vitest";
import * as api from "./api";
import {
  buildTrafficTable,
  canShowGraph,
  compareEdges,
  edgeCellClass,
  edgeKindLabel,
  edgeRowState,
  emptyStateFor,
  filterEdges,
  formatBytesPerSec,
  formatCallersNotice,
  formatFailed,
  formatLatency,
  formatRps,
  getClusterTraffic,
  getTrafficCallers,
  getTrafficEdge,
  getTrafficFocus,
  getTrafficMap,
  graphLimitHint,
  nextWindow,
  nodeBaseLabel,
  nodeKindShort,
  nodeLabel,
  nodeResource,
  putClusterTraffic,
  splitLabel,
  staleAgeText,
  type TrafficEdge,
  type TrafficNode,
} from "./traffic";

afterEach(() => void vi.restoreAllMocks());

const edge = (o: Partial<TrafficEdge> = {}): TrafficEdge => ({ from: "a", to: "b", kind: "request", source: "otel", directed: true, ...o });
const node = (kind: TrafficNode["kind"], o: Partial<TrafficNode> = {}): TrafficNode => ({ id: "n1", kind, traced: true, ...o });

describe("traffic requests", () => {
  it("builds the map, focus, edge, callers and admin URLs", async () => {
    const req = vi.spyOn(api, "request").mockResolvedValue({} as never);
    const signal = new AbortController().signal;
    await getTrafficMap("", "15m");
    await getTrafficMap("shop", "1h", { signal });
    await getTrafficFocus({ kind: "Deployment", namespace: "shop", name: "web" }, 2, "24h");
    await getTrafficEdge("a/b", "c", "7d");
    await getTrafficCallers({ kind: "Service", namespace: "shop", name: "web" });
    await getClusterTraffic("c/1");
    await putClusterTraffic("c/1", { enabled: true });
    expect(req.mock.calls.map((c) => c[0])).toEqual([
      "/api/traffic?window=15m",
      "/api/traffic?window=1h&namespace=shop",
      "/api/traffic/focus?kind=Deployment&namespace=shop&name=web&hops=2&window=24h",
      "/api/traffic/edge?from=a%2Fb&to=c&window=7d",
      "/api/traffic/callers?kind=Service&namespace=shop&name=web",
      "/api/admin/clusters/c%2F1/traffic",
      "/api/admin/clusters/c%2F1/traffic",
    ]);
    expect(req.mock.calls[1]![1]).toEqual({ signal });
    expect(req.mock.calls[6]![1]).toEqual({ method: "PUT", body: { enabled: true } });
  });
});

describe("traffic limits and labels", () => {
  it("cycles the offered windows and keeps the current one when none is offered", () => {
    expect(nextWindow("15m")).toBe("1h");
    expect(nextWindow("7d", [])).toBe("15m");
    expect(nextWindow("15m", ["15m", "24h"])).toBe("24h");
    expect(nextWindow("1h", ["2y" as never])).toBe("1h");
  });

  it("limits the graph by nodes and edges", () => {
    expect(canShowGraph(new Array(150), new Array(400))).toBe(true);
    expect(canShowGraph([], new Array(401))).toBe(false);
    expect(graphLimitHint(151, 2)).toContain("151 nodes, 2 edges");
  });

  it("names every kind of node, its resource and short form", () => {
    expect(nodeBaseLabel(undefined, "x")).toBe("x");
    expect(nodeBaseLabel(node("OtherNamespaces"), "")).toBe("Other namespaces");
    expect(nodeBaseLabel(node("External"), "")).toBe("External");
    expect(nodeBaseLabel(node("External", { name: "db" }), "")).toBe("External (db)");
    expect(nodeBaseLabel(node("UntracedCaller"), "")).toBe("Untraced caller");
    expect(nodeBaseLabel(node("Unresolved"), "")).toBe("Unresolved service");
    expect(nodeBaseLabel(node("Unresolved", { name: "u" }), "")).toBe("Unresolved service (u)");
    expect(nodeBaseLabel(node("Deployment"), "")).toBe("n1");
    expect(nodeBaseLabel(node("Deployment", { name: "web", namespace: "a" }), "", { routeNs: "b" })).toBe("a/web");
    expect(nodeBaseLabel(node("Deployment", { name: "web" }), "", { showNs: true })).toBe("web");
    expect(nodeLabel(node("Service", { name: "s", namespace: "a", traced: false }), "")).toBe("s (not traced)");
    expect(nodeLabel(node("Service", { name: "s", namespace: "a" }), "")).toBe("s");
    expect(nodeLabel(undefined, "x")).toBe("x");
    const kinds = ["Deployment", "StatefulSet", "DaemonSet", "Service", "OtherNamespaces", "External", "UntracedCaller", "Unresolved"] as const;
    expect(kinds.map(nodeKindShort)).toEqual(["deploy", "sts", "ds", "svc", "other ns", "external", "untraced", "unresolved"]);
    expect(kinds.map((k) => nodeResource(k)?.resource)).toEqual(["deployments", "statefulsets", "daemonsets", "services", undefined, undefined, undefined, undefined]);
    expect(edgeKindLabel("database")).toBe("db");
    expect(edgeKindLabel("network")).toBe("network");
    expect(splitLabel(node("External", { name: "db" }), "x", { showNs: true })).toEqual(["", "External (db)"]);
    expect(splitLabel(node("Deployment", { name: "web", namespace: "a" }), "x", { showNs: true })).toEqual(["a/", "web"]);
  });

  it("formats absent and extreme figures", () => {
    expect([undefined, null, 0, 0.05, 1.25, 120].map((v) => formatRps(v))).toEqual(["-", "-", "0.0", "0.05", "1.3", "120"]);
    expect([undefined, 0, 0.0005, 0.02, 0.5, 1.5].map((v) => formatFailed(v))).toEqual(["-", "0.0%", "0.05% warn", "2.0% warn", "50.0% fail", "100% fail"]);
    expect([undefined, 5, 2048, 3 * 1024 ** 2, 5 * 1024 ** 3].map((v) => formatBytesPerSec(v))).toEqual(["-", "5 B/s", "2.0 KB/s", "3.0 MB/s", "5.0 GB/s"]);
    expect([undefined, 0.0002, 0.02, 2].map((v) => formatLatency(v))).toEqual(["-", "200 µs", "20.0 ms", "2.00 s"]);
    const now = Date.parse("2026-12-10T00:00:00Z");
    const ago = (s: number) => new Date(now - s * 1000).toISOString();
    expect([undefined, "bad", ago(5), ago(120), ago(7200), ago(200000), ago(-50)].map((v) => staleAgeText(v, now))).toEqual(["", "", "<1m", "2m", "2h", "2d", "<1m"]);
    expect(staleAgeText(new Date().toISOString())).toBe("<1m");
  });
});

describe("traffic table", () => {
  it("orders failing first, then calls, then network links, then bytes, then id", () => {
    const list = [
      edge({ to: "net", kind: "network", bytesPerSec: 5 }),
      edge({ to: "net2", kind: "network", bytesPerSec: 9 }),
      edge({ to: "slow", rps: 1 }),
      edge({ to: "fast", rps: 9 }),
      edge({ to: "bad", rps: 1, failedRatio: 0.2 }),
      edge({ to: "none" }),
      edge({ to: "none", failedRatio: -1, kind: "network", rps: 0 }),
    ];
    expect([...list].sort(compareEdges).map((e) => e.to)).toEqual(["bad", "fast", "slow", "none", "none", "net2", "net"]);
  });

  it("shows only the columns that have data, with direction for undirected links", () => {
    const nodes = [node("Deployment", { id: "a", name: "a", namespace: "n" }), node("Deployment", { id: "b", name: "b", namespace: "n", traced: false })];
    const full = buildTrafficTable(nodes, [edge({ rps: 1, failedRatio: 0.5, bytesPerSec: 2 }), edge({ directed: false, from: "b", to: "a" })]);
    expect(full.cols.map((c) => c.name)).toEqual(["FROM", "DIR", "TO", "RPS", "FAILED", "BYTES/S", "KIND"]);
    expect(full.rows.map((r) => r.cells[1])).toEqual(["->", "<->"]);
    const bare = buildTrafficTable(nodes, [edge()]);
    expect(bare.cols.map((c) => c.name)).toEqual(["FROM", "TO", "KIND"]);
    expect(filterEdges([edge(), edge({ failedRatio: 0 }), edge({ failedRatio: 0.1 })], true)).toHaveLength(1);
  });

  it("colours rows and cells by failures and tracing", () => {
    const byId = new Map([["b", node("Deployment", { id: "b", name: "b", namespace: "n", traced: false })]]);
    expect([edge({ failedRatio: 0.5 }), edge({ failedRatio: 0.01 }), edge(), undefined].map(edgeRowState)).toEqual(["st-err", "st-warn", "st-ok", "st-ok"]);
    expect(edgeCellClass("TO", "b", undefined, byId)).toBeUndefined();
    expect(edgeCellClass("TO", "b", edge(), byId)).toBe("tm-untraced");
    expect(edgeCellClass("FROM", "a", edge(), byId)).toBeUndefined();
    expect(edgeCellClass("FAILED", "", edge({ failedRatio: 0.5 }), byId)).toBe("tm-cell-err");
    expect(edgeCellClass("FAILED", "", edge({ failedRatio: 0.01 }), byId)).toBe("tm-cell-warn");
    expect(edgeCellClass("FAILED", "", edge(), byId)).toBe("tm-faint");
    expect(edgeCellClass("KIND", "db", edge(), byId)).toBe("tm-faint");
    expect(edgeCellClass("RPS", "-", edge(), byId)).toBe("tm-faint");
    expect(edgeCellClass("RPS", "1.0", edge(), byId)).toBeUndefined();
  });

  it("explains an empty map by its code, with the server's message first", () => {
    const codes = ["no_source", "no_series", "no_labels", "no_traffic", "unreachable", undefined] as const;
    expect(codes.map((c) => emptyStateFor(c, undefined, "1h").action)).toEqual(["metrics", "guide", "guide", "window", "retry", "metrics"]);
    for (const c of codes) expect(emptyStateFor(c, "said", "1h").title).toBe("said");
    expect(emptyStateFor("no_traffic", "", "1h").title).toBe("No traffic seen in the last 1h.");
  });
});

describe("callers notice", () => {
  const caller = (kind: TrafficNode["kind"], name?: string) => ({ node: node(kind, { id: name ?? kind, name, namespace: "shop" }) });
  const res = (o: object) => ({ supported: true, window: "24h", callers: [], otherNamespaces: false, untracedCaller: false, ...o }) as never;

  it("is absent when unsupported", () => {
    expect(formatCallersNotice(null)).toBeNull();
    expect(formatCallersNotice(res({ supported: false }))).toBeNull();
  });

  it("names up to five callers once each, and the unseen kinds", () => {
    expect(formatCallersNotice(res({ callers: undefined }))!.hasCallers).toBe(false);
    expect(formatCallersNotice(res({ callers: [{ node: undefined }] }))!.hasCallers).toBe(false);
    const many = ["a", "b", "c", "d", "e", "f", "g", "a"].map((n) => caller("Deployment", n));
    expect(formatCallersNotice(res({ callers: many }), "shop")!.text).toBe("Called by a, b, c, d, e (+2 more) in the last 24 h.");
    expect(formatCallersNotice(res({ callers: [caller("OtherNamespaces")] }))!.text).toBe("Called by callers in other namespaces in the last 24 h.");
    expect(formatCallersNotice(res({ callers: [caller("UntracedCaller")], otherNamespaces: true }))!.text).toBe("Called by callers in other namespaces and untraced callers in the last 24 h.");
    expect(formatCallersNotice(res({ callers: [caller("Deployment", "web")], otherNamespaces: true, untracedCaller: true }), "shop")!.text).toBe("Called by web, callers in other namespaces and untraced callers in the last 24 h.");
  });
});
