import { describe, expect, it } from "vitest";
import { buildTrend, nearestPoint, TREND_W } from "./trafficTrend";

describe("traffic trend", () => {
  it("needs two points and a figure", () => {
    expect(buildTrend([])).toBeNull();
    expect(buildTrend([{ t: 1, rps: 1 }])).toBeNull();
    expect(buildTrend([{ t: 1 }, { t: 2 }])).toBeNull();
  });

  it("breaks the line where nothing was measured, and keeps the gap out of the values", () => {
    const t = buildTrend([{ t: 100, rps: 1 }, { t: 160, rps: 2 }, { t: 220 }, { t: 280, rps: 4 }])!;
    expect(t.metric).toBe("rps");
    expect(t.max).toBe(4);
    expect(t.line.match(/M/g)).toHaveLength(2);
    expect(t.points[2]!.value).toBeUndefined();
    expect(t.points[1]!.ms).toBe(160_000);
    expect(t.failLine).toBe("");
  });

  it("falls back to bytes, and draws failures only when there are some", () => {
    expect(buildTrend([{ t: 1, bytesPerSec: 5 }, { t: 2, bytesPerSec: 0 }])!.metric).toBe("bytes");
    expect(buildTrend([{ t: 1, rps: 5, failedRatio: 0 }, { t: 2, rps: 5, failedRatio: 0.5 }])!.failLine).not.toBe("");
  });

  it("finds the point nearest to the pointer", () => {
    const t = buildTrend([{ t: 0, rps: 1 }, { t: 60, rps: 2 }, { t: 120, rps: 3 }])!;
    expect(t.points[2]!.x).toBe(TREND_W);
    expect([0, 0.2, 0.3, 0.6, 1].map((x) => nearestPoint(t, x))).toEqual([0, 0, 1, 1, 2]);
  });
});
