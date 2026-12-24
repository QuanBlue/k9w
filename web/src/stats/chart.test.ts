import { describe, expect, it } from "vitest";
import { chartZone, fmtCost, fmtCount, fmtDuration, fmtMs, fmtPct, fmtTick, fmtWhen, labelIndices, linePath, niceTicks, shares, stackColumns, type Box } from "./chart";
import { setPersonalTimezone, setUtcOverrideMode } from "../timezone";

const box: Box = { w: 100, h: 60, l: 10, r: 0, t: 0, b: 10 }; // plot 90 x 50

describe("niceTicks", () => {
  it("rounds the top up to 1, 2, 2.5, 5 times a power of ten", () => {
    expect(niceTicks(4)).toEqual({ max: 4, ticks: [0, 1, 2, 3, 4] });
    expect(niceTicks(7)).toEqual({ max: 8, ticks: [0, 2, 4, 6, 8] });
    expect(niceTicks(100)).toEqual({ max: 100, ticks: [0, 25, 50, 75, 100] });
    expect(niceTicks(16)).toEqual({ max: 20, ticks: [0, 5, 10, 15, 20] });
    expect(niceTicks(28)).toEqual({ max: 30, ticks: [0, 10, 20, 30] });
    expect(niceTicks(9500)).toEqual({ max: 10000, ticks: [0, 2500, 5000, 7500, 10000] });
    expect(niceTicks(0.0042).max).toBeGreaterThanOrEqual(0.0042);
  });
  it("covers the maximum and is monotonic", () => {
    for (const m of [1, 3, 13, 99, 101, 1234, 56789, 3.3e6]) {
      const t = niceTicks(m);
      expect(t.max).toBeGreaterThanOrEqual(m);
      expect(t.ticks[0]).toBe(0);
      expect(t.ticks.at(-1)).toBe(t.max);
      expect(t.ticks.length).toBeLessThanOrEqual(8);
      for (let i = 1; i < t.ticks.length; i++) expect(t.ticks[i]!).toBeGreaterThan(t.ticks[i - 1]!);
    }
  });
  it("has a scale for no data", () => {
    for (const m of [0, -3, NaN, Infinity]) expect(niceTicks(m)).toEqual({ max: 1, ticks: [0, 1] });
  });
  it("enforces minStep so integer count axes do not produce fractional duplicate ticks", () => {
    expect(niceTicks(1, 4, 1)).toEqual({ max: 1, ticks: [0, 1] });
    expect(niceTicks(3, 4, 1)).toEqual({ max: 3, ticks: [0, 1, 2, 3] });
    expect(niceTicks(0, 4, 1)).toEqual({ max: 1, ticks: [0, 1] });
  });
});

describe("formats", () => {
  it("counts", () => {
    expect([0, 950, 1234, 15_400, 150_400, 3_400_000, 2.5e9].map(fmtCount)).toEqual(["0", "950", "1.2k", "15.4k", "150k", "3.4M", "2.5G"]);
    expect(fmtCount(NaN)).toBe("0");
  });
  it("cost", () => {
    expect([0, -1, 0.0042, 0.5, 12.3456, 1234.5].map(fmtCost)).toEqual(["$0", "$0", "$0.0042", "$0.50", "$12.35", "$1.2k"]);
  });
  it("durations", () => {
    expect([0, 850, 2400, 75_000].map(fmtMs)).toEqual(["-", "850ms", "2.4s", "1m15s"]);
  });

  it("formats a time of use", () => {
    expect([0, -5, NaN, 45, 59.6, 60, 720, 3599, 3600, 4320, 86_340, 86_400, 183_600, 172_800].map(fmtDuration)).toEqual(["-", "-", "-", "45s", "1m", "1m", "12m", "1h", "1h", "1h 12m", "23h 59m", "1d", "2d 3h", "2d"]);
  });
  it("percentages", () => {
    expect([0, 0.0001, 0.0312, 0.5, 1].map(fmtPct)).toEqual(["0%", "<0.1%", "3.1%", "50%", "100%"]);
  });
  it("times are UTC by default and honour configured timezone", () => {
    const t = Date.UTC(2026, 10, 30, 14, 0) / 1000;
    expect(fmtTick(t, "hour")).toBe("14:00");
    expect(fmtTick(t, "day")).toBe("11-30");
    expect(fmtWhen(t, "hour")).toBe("2026-11-30 14:00 UTC");
    expect(fmtWhen(t, "day")).toBe("2026-11-30 (UTC day)");
    expect(fmtTick(t, "hour", "Asia/Ho_Chi_Minh")).toBe("21:00");
    expect(fmtWhen(t, "hour", "Asia/Ho_Chi_Minh")).toBe("2026-11-30 21:00 GMT+7");
  });
  it("days are the days of the configured timezone", () => {
    // Midnight in Ho Chi Minh City is 17:00 UTC the day before: the server's point of the 1st.
    const t = Date.UTC(2026, 10, 30, 17, 0) / 1000;
    expect(fmtTick(t, "day", "Asia/Ho_Chi_Minh")).toBe("12-01");
    expect(fmtWhen(t, "day", "Asia/Ho_Chi_Minh")).toBe("2026-12-01 (day in Asia/Ho_Chi_Minh, GMT+7)");
    expect(fmtWhen(t, "day", "UTC")).toBe("2026-11-30 (UTC day)");
    setPersonalTimezone("Asia/Ho_Chi_Minh");
    try {
      expect(chartZone()).toBe("Asia/Ho_Chi_Minh");
      expect(fmtTick(t, "day")).toBe("12-01");
      setUtcOverrideMode(true);
      expect(chartZone()).toBe("UTC");
      expect(fmtTick(t, "day")).toBe("11-30");
    } finally {
      setUtcOverrideMode(false);
      setPersonalTimezone("");
    }
    expect(chartZone()).toBe("UTC");
    // The alias the server does not cut days in is asked as UTC.
    setPersonalTimezone("Etc/UTC");
    expect(chartZone()).toBe("UTC");
    setPersonalTimezone("");
  });
});

describe("labelIndices", () => {
  it("labels every point when few, a spread otherwise, and always the last", () => {
    expect(labelIndices(5, 8)).toEqual([0, 1, 2, 3, 4]);
    expect(labelIndices(0, 8)).toEqual([]);
    const l = labelIndices(30, 10);
    expect(l.length).toBeLessThanOrEqual(10);
    expect(l.at(-1)).toBe(29);
    expect(labelIndices(24, 8)).toEqual([2, 5, 8, 11, 14, 17, 20, 23]);
  });
});

describe("stackColumns", () => {
  it("stacks the series from the bottom and scales to the axis", () => {
    const cols = stackColumns(
      [
        [10, 0],
        [10, 20],
      ],
      2,
      40,
      box,
    );
    expect(cols).toHaveLength(2);
    expect(cols[0]!.total).toBe(20);
    expect(cols[1]!.total).toBe(20);
    const [a, b] = cols[0]!.segs;
    expect(a!.h).toBeCloseTo(12.5);
    expect(a!.y + a!.h).toBeCloseTo(50); // the bottom of the plot
    expect(b!.y + b!.h).toBeCloseTo(a!.y);
    expect(cols[1]!.segs.map((s) => s.s)).toEqual([1]);
    expect(cols[1]!.x).toBeGreaterThan(cols[0]!.x);
    expect(cols[0]!.x).toBeGreaterThanOrEqual(box.l);
    expect(cols[1]!.x + cols[1]!.w).toBeLessThanOrEqual(box.w);
  });
  it("keeps a tiny value visible, skips zeros, and treats missing entries as zero", () => {
    const [c0, c1] = stackColumns([[0.0001], [0]], 2, 1000, box);
    expect(c0!.segs).toHaveLength(1);
    expect(c0!.segs[0]!.h).toBe(1);
    expect(c1!.segs).toEqual([]);
    expect(c1!.total).toBe(0);
  });
});

describe("linePath", () => {
  it("breaks at missing values", () => {
    const d = linePath([10, null, 20, 20], 20, box);
    expect(d.match(/M/g)).toHaveLength(2);
    expect(d.match(/L/g)).toHaveLength(1);
    expect(linePath([null, null], 10, box)).toBe("");
  });
  it("puts the maximum on the top edge and zero on the bottom", () => {
    expect(linePath([20], 20, box)).toMatch(/ 0$/);
    expect(linePath([0], 20, box)).toMatch(/ 50$/);
  });
});

describe("shares", () => {
  it("sums to 1, or is all zero", () => {
    expect(shares([1, 1, 2])).toEqual([0.25, 0.25, 0.5]);
    expect(shares([0, 0])).toEqual([0, 0]);
  });
});
