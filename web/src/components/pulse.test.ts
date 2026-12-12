import { afterEach, describe, expect, it, vi } from "vitest";
import { readFileSync } from "node:fs";
import { dots, fromServer, levelOf, loadHistory, usageAlert, metricsMissing, NO_METRICS_REASON, push, PULSE_MIN_WIDTH, PULSE_RESERVE_FROM, pulseFits, sampleAge, saveHistory, shown, summary, yRange } from "./pulse";

describe("header charts", () => {
  it("draws the charts from the minimum width up", () => {
    expect(pulseFits(0)).toBe(false);
    expect(pulseFits(PULSE_MIN_WIDTH - 1)).toBe(false);
    expect(pulseFits(PULSE_MIN_WIDTH)).toBe(true);
  });

  it("styles.css reserves that width for the charts on desktop windows", () => {
    const css = readFileSync(new URL("../styles.css", import.meta.url), "utf8");
    const m = css.match(/@media \(min-width: (\d+)px\) \{\s*\.pulse \{\s*min-width: (\d+)px;/);
    expect(m).not.toBeNull();
    expect(Number(m![1])).toBe(PULSE_RESERVE_FROM);
    expect(PULSE_RESERVE_FROM).toBeLessThanOrEqual(1280);
    expect(Number(m![2])).toBe(PULSE_MIN_WIDTH);
  });
});

describe("pulse chart", () => {
  it("scales the y axis to the data, at least 10 points", () => {
    expect(yRange([12, 13])).toEqual({ lo: 7, hi: 18 });
    expect(yRange([0, 1])).toEqual({ lo: 0, hi: 10 });
    expect(yRange([20, 80])).toEqual({ lo: 14, hi: 86 });
    expect(yRange([99, 100])).toEqual({ lo: 90, hi: 100 });
    expect(yRange([null])).toEqual({ lo: 0, hi: 100 });
  });

  it("lights dots from the bottom, the newest sample in the right column", () => {
    // y axis 0..100 for [0, 100]; 4 rows: 0 -> 1 dot, 100 -> 4 dots.
    expect(dots([0, 100], 3, 4)).toEqual({ cols: [{ n: 0, v: null }, { n: 1, v: 0 }, { n: 4, v: 100 }], lo: 0, hi: 100 });
  });

  it("leaves gaps dark and keeps only what fits", () => {
    expect(dots([5, null, 7], 3, 4).cols.map((c) => c.n)).toEqual([2, 0, 3]); // axis 1..11
    expect(dots([100, 0, 0], 2, 4).cols.map((c) => c.v)).toEqual([0, 0]);
    expect(dots([], 2, 4).cols).toEqual([{ n: 0, v: null }, { n: 0, v: null }]);
  });

  it("says what the visible columns cover: their time, lowest and highest sample", () => {
    // 72 columns of 15 s are 18 minutes; the older 50% sample has scrolled off.
    expect(shown([50, ...Array<number>(72).fill(8)], 72)).toEqual({ minutes: 18, min: 8, max: 8 });
    expect(shown([12, null, 18], 72)).toEqual({ minutes: 1, min: 12, max: 18 });
    expect(shown([null], 72)).toBeNull();
    expect(shown([], 72)).toBeNull();
  });
});

describe("pulse summary and history", () => {
  it("summarises the known samples", () => {
    expect(summary([10, null, 30])).toEqual({ now: 30, avg: 20, max: 30 });
    expect(summary([10, null])).toEqual({ now: null, avg: 10, max: 10 });
    expect(summary([null, null])).toEqual({ now: null, avg: null, max: null });
  });

  it("keeps a capped history", () => {
    expect(push([1, 2, 3], 4, 3)).toEqual([2, 3, 4]);
    expect(push([], 1)).toEqual([1]);
  });

  it("formats sample ages across seconds, whole minutes, mixed minutes/seconds, and hours", () => {
    expect(sampleAge(9, 10)).toBe("now");
    expect(sampleAge(8, 10)).toBe("15s ago");
    expect(sampleAge(5, 10)).toBe("1m ago");
    expect(sampleAge(4, 10)).toBe("1m 15s ago");
    expect(sampleAge(0, 3, 1800)).toBe("1h ago");
    expect(sampleAge(0, 4, 1800)).toBe("1h 30m ago");
  });

  it("colours by k9s-like thresholds", () => {
    expect(levelOf(69)).toBe("ok");
    expect(levelOf(70)).toBe("warn");
    expect(levelOf(90)).toBe("hot");
  });

  it("draws the server's history unless the tab saw more", () => {
    const s = (n: number) => Array.from({ length: n }, (_, i) => ({ cpu: i, mem: i }));
    const none = { cpu: null, mem: null };
    expect(fromServer(s(3), s(2))).toEqual(s(3));
    expect(fromServer([none, none, none], s(2))).toEqual(s(2));
    expect(fromServer(s(300), [])).toHaveLength(240);
  });

  it("round-trips the tab's history and drops stale or broken data", () => {
    const m = new Map<string, string>();
    const store = { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) };
    saveHistory([{ cpu: 1, mem: 2 }], 1000, store);
    expect(loadHistory(2000, store)).toEqual([{ cpu: 1, mem: 2 }]);
    expect(loadHistory(1000 + 240 * 15_000 + 1, store)).toEqual([]);
    m.set("k9w.pulse", "{not json");
    expect(loadHistory(2000, store)).toEqual([]);
    expect(loadHistory(2000, undefined)).toEqual([]);

    // Default tabStore() uses sessionStorage when available, and saveHistory swallows storage errors
    vi.stubGlobal("sessionStorage", {
      getItem: (k: string) => m.get(k) ?? null,
      setItem: (k: string, v: string) => {
        if (v.includes("throw")) throw new Error("quota");
        m.set(k, v);
      },
    });
    saveHistory([{ cpu: 5, mem: 6 }], 1000);
    expect(loadHistory(2000)).toEqual([{ cpu: 5, mem: 6 }]);
    expect(() => saveHistory([{ cpu: "throw" }], 1000)).not.toThrow();
    vi.unstubAllGlobals();
  });
});

describe("no metrics", () => {
  it("is missing when the newest sample has neither value", () => {
    expect(metricsMissing([])).toBe(false); // nothing read yet: still waiting, not missing
    expect(metricsMissing([{ cpu: null, mem: null }])).toBe(true);
    expect(metricsMissing([{ cpu: null, mem: null }, { cpu: null, mem: 40 }])).toBe(false);
    expect(metricsMissing([{ cpu: 12, mem: null }])).toBe(false);
    // Switched to a cluster without metrics: the older samples (another cluster's) do not count.
    expect(metricsMissing([{ cpu: 12, mem: 30 }, { cpu: null, mem: null }])).toBe(true);
  });
  it("names both causes: no metrics-server, or no RBAC to read node metrics", () => {
    expect(NO_METRICS_REASON).toMatch(/metrics-server/);
    expect(NO_METRICS_REASON).toMatch(/RBAC/);
    expect(NO_METRICS_REASON).toMatch(/metrics\.k8s\.io/);
  });
  it("keeps the charts drawn: no notice text inside the chart area", () => {
    const src = readFileSync(new URL("./Pulse.tsx", import.meta.url), "utf8");
    expect(src).not.toMatch(/pulse-na/);
    expect(src).not.toMatch(/cluster usage n\/a/);
  });
});

describe("usageAlert", () => {
  it("says nothing while both are under 70% or unknown", () => {
    expect(usageAlert(undefined)).toBeNull();
    expect(usageAlert({ cpu: 69, mem: null })).toBeNull();
    expect(usageAlert({ cpu: null, mem: null })).toBeNull();
  });
  it("warns from 70% and is critical from 90%, as k9s", () => {
    expect(usageAlert({ cpu: 20, mem: 70 })).toEqual({ level: "warn", text: "Warning Memory level!" });
    expect(usageAlert({ cpu: 95, mem: 75 })).toEqual({ level: "hot", text: "Critical CPU level!" });
    expect(usageAlert({ cpu: 80, mem: 85 })).toEqual({ level: "warn", text: "Warning CPU and Memory level!" });
    expect(usageAlert({ cpu: 91, mem: 99 })).toEqual({ level: "hot", text: "Critical CPU and Memory level!" });
  });
});

afterEach(() => vi.unstubAllGlobals());
