import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { Range } from "../stats/api";
import type { UserStatsView } from "../stats/userApi";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { noteServerTimezone, setPersonalTimezone, setUtcOverrideMode } from "../timezone";
import ProfileStatsPanel from "./ProfileStatsPanel";

const h = vi.hoisted(() => ({
  getUserStats: vi.fn(),
  charts: new Map<string, any>(),
  lists: new Map<string, any>(),
}));

vi.mock("../stats/userApi", async (orig) => ({
  ...(await orig<typeof import("../stats/userApi")>()),
  getUserStats: (...a: unknown[]) => h.getUserStats(...a),
}));

vi.mock("../components/Frame", () => ({
  Banner: (p: { children: unknown }) => p.children,
}));

vi.mock("../stats/charts", () => ({
  BarChart: (p: any) => {
    void p.times;
    void p.step;
    void p.series;
    h.charts.set(p.label, p);
    return null;
  },
  BarList: (p: any) => {
    void p.rows;
    h.lists.set(p.label, p);
    return null;
  },
}));

function makeUserStats(overrides: Partial<UserStatsView> = {}): UserStatsView {
  return {
    range: "7d",
    step: "day",
    from: 1700000000,
    to: 1700604800,
    now: 1700500000,
    points: [
      { t: 1700000000, loginsOk: 2, loginsFailed: 1, writes: 3, secretReveals: 1, execs: 2, portForwards: 1, aiQuestions: 4 },
      { t: 1700086400, loginsOk: 1, loginsFailed: 0, writes: 1, secretReveals: 0, execs: 0, portForwards: 0, aiQuestions: 1 },
    ],
    totals: { loginsOk: 3, loginsFailed: 1, writes: 4, secretReveals: 1, execs: 2, portForwards: 1, aiQuestions: 5, refused: 0 },
    writes: [
      { name: "apply", count: 3 },
      { name: "scale", count: 1 },
    ],
    source: "file",
    truncated: false,
    ...overrides,
  };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getUserStats.mockReset();
  h.charts.clear();
  h.lists.clear();
  vi.stubGlobal("document", { querySelector: () => null, activeElement: null });
});

afterEach(() => {
  setUtcOverrideMode(false);
  setPersonalTimezone("");
  noteServerTimezone("");
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("ProfileStatsPanel", () => {
  it("renders tiles, charts, writes breakdown, range switcher, refresh, timezone note, and background poll", async () => {
    h.getUserStats.mockResolvedValueOnce(makeUserStats());
    const [range, setRange] = createSignal<Range>("7d");
    const onOpenPreferences = vi.fn();
    let refreshFn: (() => void) | undefined;
    let getRoot: (() => HTMLElement | undefined) | undefined;

    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ProfileStatsPanel as any, {
          range,
          onRange: setRange,
          onOpenPreferences,
          refreshRef: (fn: () => void) => (refreshFn = fn),
          rootRef: (fn: () => HTMLElement | undefined) => (getRoot = fn),
        }) as any,
      root,
    );

    expect(textOf(root)).toContain("Loading your statistics");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getUserStats).toHaveBeenCalledWith("7d", { background: false });
    expect(getRoot?.()).toBeTruthy();

    const txt = textOf(root);
    expect(txt).toContain("3 ok");
    expect(txt).toContain("1 failed");
    expect(txt).toContain("2 kinds");
    expect(txt).toContain("Secret reveals");
    expect(txt).toContain("Shells / exec");
    expect(txt).toContain("Port forwards");
    expect(txt).toContain("AI questions");
    expect(txt).toContain("times are UTC (daily buckets)");
    expect(h.lists.get("Writes by kind").rows).toEqual([
      { name: "apply", value: 3, text: "3" },
      { name: "scale", value: 1, text: "1" },
    ]);
    expect(h.charts.get("Activity over time").series).toHaveLength(5);
    expect(h.charts.get("Sign-ins").series).toHaveLength(2);

    // PreventDefault on toolbar buttons
    const rangeBtns = findAll(root, "button").filter((b) => String(b.props.class ?? "").includes("st-range"));
    const refreshBtn = findAll(root, "button").find((b) => String(b.props.class ?? "").includes("st-refresh"))!;
    const tzLink = findAll(root, "button").find((b) => String(b.props.class ?? "").includes("st-utc"))!;
    const pd = vi.fn();
    rangeBtns[0]!.props.onMouseDown({ preventDefault: pd });
    refreshBtn.props.onMouseDown({ preventDefault: pd });
    tzLink.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(3);

    // Switch to 24h (hourly step, warn login ratio, single write kind, refused tile)
    h.getUserStats.mockResolvedValueOnce(
      makeUserStats({
        range: "24h",
        step: "hour",
        totals: { loginsOk: 1, loginsFailed: 3, writes: 1, secretReveals: 0, execs: 0, portForwards: 0, aiQuestions: 0, refused: 2 },
        writes: [{ name: "delete", count: 1 }],
      }),
    );
    rangeBtns[0]!.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getUserStats).toHaveBeenLastCalledWith("24h", { background: false });
    expect(textOf(root)).toContain("1 kind");
    expect(textOf(root)).toContain("Refused");
    expect(textOf(root)).toContain("times are UTC");

    // Timezone override and configured timezone note
    setPersonalTimezone("Asia/Tokyo");
    expect(textOf(root)).toContain("Asia/Tokyo");
    // No UTC toggle here: the timezone is set in Profile > Preferences.
    expect(findAll(root, "button").some((b) => String(b.props.class ?? "").includes("st-tz-toggle"))).toBe(false);
    tzLink.props.onClick();
    expect(onOpenPreferences).toHaveBeenCalledTimes(1);

    // Explicit refresh button & refreshRef
    h.getUserStats.mockResolvedValueOnce(makeUserStats({ range: "24h", step: "hour" }));
    refreshBtn.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    h.getUserStats.mockResolvedValueOnce(
      makeUserStats({
        range: "24h",
        step: "hour",
        totals: { loginsOk: 0, loginsFailed: 0, writes: 0, secretReveals: 0, execs: 0, portForwards: 0, aiQuestions: 0, refused: 0 },
        writes: [],
      }),
    );
    refreshFn?.();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("no activity recorded in this period.");

    // Background polling fires after 30s
    const before = h.getUserStats.mock.calls.length;
    h.getUserStats.mockResolvedValueOnce(makeUserStats({ range: "24h", step: "hour" }));
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.getUserStats.mock.calls.length).toBe(before + 1);
    expect(h.getUserStats).toHaveBeenLastCalledWith("24h", { background: true });

    dispose();
  });

  it("handles 501 audit_unavailable, generic errors, and ignores stale responses", async () => {
    let resolveStale!: (v: UserStatsView) => void;
    let rejectStale!: (e: Error) => void;
    h.getUserStats
      .mockImplementationOnce(() => new Promise((r) => (resolveStale = r)))
      .mockImplementationOnce(() => new Promise((_r, j) => (rejectStale = j)))
      .mockRejectedValueOnce(new Error("network down"))
      .mockRejectedValueOnce(new ApiError(501, "audit_unavailable", "not kept"));

    const [range, setRange] = createSignal<Range>("7d");
    const root = createNode("root");
    const dispose = render(
      () => createComponent(ProfileStatsPanel as any, { range, onRange: setRange }) as any,
      root,
    );

    // Supersede first and second loads before they finish
    setRange("24h");
    setRange("30d");
    resolveStale(makeUserStats());
    rejectStale(new Error("stale err"));
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("network down");
    expect(textOf(root)).not.toContain("stale err");

    // 501 shows unavailable message and background poll skips while unavailable
    setRange("7d");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("Activity statistics are not kept on this server.");
    const callsBeforePoll = h.getUserStats.mock.calls.length;
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.getUserStats.mock.calls.length).toBe(callsBeforePoll);

    dispose();
  });
});

describe("ProfileStatsPanel: how the server says it keeps none", () => {
  it("takes the audit_unavailable code too, and says when the times are forced to UTC", async () => {
    setUtcOverrideMode(true);
    h.getUserStats.mockResolvedValueOnce(makeUserStats());
    const [range, setRange] = createSignal<Range>("7d");
    const root = createNode("root");
    const dispose = render(() => createComponent(ProfileStatsPanel as any, { range, onRange: setRange, onOpenPreferences: () => {} }) as any, root);
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("times are UTC (override)");
    h.getUserStats.mockRejectedValueOnce(new ApiError(503, "audit_unavailable", "off"));
    setRange("24h");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("Activity statistics are not kept on this server.");
    dispose();
  });
});
