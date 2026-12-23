import { afterEach, describe, expect, it, vi } from "vitest";
import {
  applyBody,
  applyRightSize,
  changesOf,
  cpuText,
  flaggedOf,
  getRightSizing,
  memText,
  nextPeriod,
  PERIODS,
  periodText,
  resourceOf,
  RIGHTSIZING_RES,
  SIZING_COLS,
  sizingId,
  sizingRows,
  statusText,
  totalSaving,
  type Period,
  type SizingRow,
} from "./rightsizing";

const MI = 1 << 20;

const baseRow = (more: Partial<SizingRow> = {}): SizingRow => ({
  namespace: "prod",
  kind: "Deployment",
  name: "web",
  container: "app",
  replicas: 2,
  current: { cpuRequest: 500, cpuLimit: 1000, memRequest: 512 * MI, memLimit: 1024 * MI },
  usage: { cpuP95: 120, memP95: 200 * MI, memMax: 256 * MI, hours: 24 },
  status: "over",
  suggested: { cpuRequest: 200, cpuLimit: 1000, memRequest: 256 * MI, memLimit: -1 },
  cpuSave: 300,
  memSave: 256 * MI,
  ...more,
});

afterEach(() => vi.unstubAllGlobals());

describe("rightsizing formatting and rows", () => {
  it("formats CPU, memory, IDs, status text, and table rows", () => {
    expect(RIGHTSIZING_RES).toBe("rightsizing");
    expect(SIZING_COLS).toHaveLength(15);
    expect(cpuText(-1)).toBe("-");
    expect(cpuText(250)).toBe("250m");
    expect(memText(-1)).toBe("-");
    expect(memText(100 * MI + 1)).toBe("101Mi");

    const over = baseRow();
    expect(sizingId(over)).toBe("prod/Deployment/web/app");
    expect(statusText(over, 24)).toBe("over");
    expect(statusText(baseRow({ status: "under", oomRisk: true, throttle: true }), 24)).toBe("under (OOM risk, throttling)");
    expect(statusText(baseRow({ status: "under", oomRisk: true }), 24)).toBe("under (OOM risk)");
    expect(statusText(baseRow({ status: "under", throttle: true }), 24)).toBe("under (throttling)");
    expect(statusText(baseRow({ status: "collecting", usage: { cpuP95: 0, memP95: 0, memMax: 0, hours: 3.9 } }), 24)).toBe("collecting data (3h of 24h)");

    const collecting = baseRow({
      container: "sidecar",
      status: "collecting",
      usage: { cpuP95: 0, memP95: 0, memMax: 0, hours: 0 },
      cpuSave: 0,
      memSave: 0,
    });
    const rows = sizingRows([over, collecting], 24);
    expect(rows).toHaveLength(2);
    expect(rows[0]).toEqual({
      uid: "prod/Deployment/web/app",
      ns: "prod",
      name: "web",
      cells: ["web", "Deployment", "app", "over", "500m", "1000m", "120m", "200m", "512Mi", "1024Mi", "200Mi", "256Mi", "256Mi", "600m", "512Mi"],
    });
    expect(rows[1]!.cells.slice(3)).toEqual(["collecting data (0h of 24h)", "500m", "1000m", "-", "-", "512Mi", "1024Mi", "-", "-", "-", "-", "-"]);
    // A source without container metrics: waiting does not help, so it does not say "collecting".
    expect(sizingRows([collecting], 24, true)[0]!.cells[3]).toBe("no usage data");

    expect(totalSaving([over, collecting])).toEqual({ cpu: 600, mem: 512 * MI });
  });

  it("computes diffs, apply bodies, workload grouping, and resource plural", () => {
    const over = baseRow();
    expect(changesOf(over)).toEqual([
      { field: "requests.cpu", from: "500m", to: "200m" },
      { field: "requests.memory", from: "512Mi", to: "256Mi" },
    ]);
    const underInit = baseRow({
      container: "init-db",
      init: true,
      status: "under",
      current: { cpuRequest: 100, cpuLimit: 200, memRequest: 128 * MI, memLimit: 256 * MI },
      suggested: { cpuRequest: 100, cpuLimit: 400, memRequest: 128 * MI, memLimit: 512 * MI },
    });
    expect(changesOf(underInit)).toEqual([
      { field: "limits.cpu", from: "200m", to: "400m" },
      { field: "limits.memory", from: "256Mi", to: "512Mi" },
    ]);
    const ok = baseRow({ status: "ok" });
    const unchanged = baseRow({
      container: "same",
      suggested: { cpuRequest: 500, cpuLimit: 1000, memRequest: 512 * MI, memLimit: 1024 * MI },
    });
    expect(changesOf(ok)).toEqual([]);
    expect(changesOf(unchanged)).toEqual([]);

    expect(applyBody([over, unchanged, underInit])).toEqual([
      { name: "app", requests: { cpu: "200m", memory: "256Mi" }, limits: {} },
      { name: "init-db", init: true, requests: {}, limits: { cpu: "400m", memory: "512Mi" } },
    ]);

    const otherNs = baseRow({ namespace: "dev" });
    const otherKind = baseRow({ kind: "StatefulSet" });
    const otherName = baseRow({ name: "api" });
    expect(flaggedOf([over, underInit, ok, unchanged, otherNs, otherKind, otherName], over).map((r) => r.container)).toEqual(["app", "init-db"]);
    expect(resourceOf("Deployment")).toBe("deployments");

    // Period cycling and formatting, including fallback when no offered period matches PERIODS.
    expect(nextPeriod("7d", undefined)).toEqual({ period: "30d", skipped: [] });
    expect(nextPeriod("30d", ["1d", "7d", "30d"])).toEqual({ period: "1d", skipped: ["90d", "180d"] });
    expect(nextPeriod("30d", PERIODS)).toEqual({ period: "90d", skipped: [] });
    expect(nextPeriod("7d", ["unknown" as Period])).toEqual({ period: "7d", skipped: [] });
    expect(periodText({ period: "7d", coveredHours: 168 })).toBe("7d");
    expect(periodText({ period: "30d", coveredHours: 72 })).toBe("3d of 30d");
    expect(periodText({ period: "7d", coveredHours: 12.9 })).toBe("12h of 7d");
  });
});

describe("rightsizing API calls", () => {
  it("fetches the report and posts apply actions", async () => {
    const calls: [string, RequestInit][] = [];
    vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
      calls.push([String(url), init]);
      return new Response(JSON.stringify({ supported: true, minHours: 24, rows: [], containers: 1 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    await getRightSizing("prod/a", "7d");
    await getRightSizing("prod", "30d", { background: true });
    await applyRightSize({ kind: "Deployment", namespace: "prod", name: "web" }, [{ name: "app", requests: { cpu: "200m" }, limits: {} }]);

    expect(calls[0]![0]).toContain("/api/rightsizing?namespace=prod%2Fa&period=7d");
    expect(calls[1]![0]).toContain("/api/rightsizing?namespace=prod&period=30d");
    expect((calls[1]![1].headers as Record<string, string>)["X-K9w-Background"]).toBe("1");
    expect(calls[2]![0]).toContain("/api/rightsize/apps/v1/deployments/prod/web");
    expect(calls[2]![1].method).toBe("POST");
    expect(JSON.parse(String(calls[2]![1].body))).toEqual({ containers: [{ name: "app", requests: { cpu: "200m" }, limits: {} }] });
  });
});
