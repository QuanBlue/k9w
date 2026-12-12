import { afterEach, describe, expect, it, vi } from "vitest";
import { getUserStats, isUserStatsEmpty, normalizeUserStats, userStatsNote, userStatsPath } from "./userApi";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("userApi", () => {
  it("normalizes partial, malformed and complete server payloads", () => {
    const empty = normalizeUserStats(null, "7d");
    expect(empty.range).toBe("7d");
    expect(empty.step).toBe("day");
    expect(empty.points).toEqual([]);
    expect(empty.writes).toEqual([]);
    expect(empty.truncated).toBe(false);
    expect(isUserStatsEmpty(empty)).toBe(true);

    const full = normalizeUserStats(
      {
        range: "24h",
        step: "hour",
        from: 100,
        to: 200,
        now: 150,
        points: [
          null,
          { t: 100, loginsOk: 2, loginsFailed: 1, writes: 3, secretReveals: 1, execs: 2, portForwards: 1, aiQuestions: 4 },
        ],
        totals: { loginsOk: 2, loginsFailed: 1, writes: 3, secretReveals: 1, execs: 2, portForwards: 1, aiQuestions: 4, refused: 1 },
        writes: [{ name: "apply", count: 2 }, { name: "scale", count: 1 }],
        source: "memory",
        since: "2026-06-15T00:00:00Z",
        truncated: true,
      },
      "7d",
    );
    expect(full.range).toBe("24h");
    expect(full.step).toBe("hour");
    expect(full.points).toHaveLength(1);
    expect(full.points[0]).toEqual({ t: 100, loginsOk: 2, loginsFailed: 1, writes: 3, secretReveals: 1, execs: 2, portForwards: 1, aiQuestions: 4 });
    expect(full.totals.refused).toBe(1);
    expect(full.writes).toEqual([
      { name: "apply", count: 2 },
      { name: "scale", count: 1 },
    ]);
    expect(full.source).toBe("memory");
    expect(full.since).toBe("2026-06-15T00:00:00Z");
    expect(full.truncated).toBe(true);
    expect(isUserStatsEmpty(full)).toBe(false);

    // Invalid numbers/strings fall back cleanly
    const bad = normalizeUserStats({ range: "1y", from: Number.NaN, points: [{ t: "bad" }], writes: [{ name: 42, count: "x" }], since: "" }, "30d");
    expect(bad.range).toBe("30d");
    expect(bad.from).toBe(0);
    expect(bad.points[0]!.t).toBe(0);
    expect(bad.writes[0]).toEqual({ name: "", count: 0 });
    expect(bad.since).toBeUndefined();
  });

  it("formats source and truncation notes", () => {
    expect(userStatsNote({ source: "file", truncated: false })).toBe("Counts from your own audit events on this server.");
    expect(userStatsNote({ source: "file", truncated: true })).toContain("Showing the latest 5,000 events");
    expect(userStatsNote({ source: "memory", truncated: false })).toContain("since it started");
    expect(userStatsNote({ source: "memory", since: "2026-06-15T10:00:00Z", truncated: false })).toContain("kept in memory by this k9w pod since");
  });

  it("fetches /api/auth/stats with the requested range", async () => {
    expect(userStatsPath("24h")).toBe("/api/auth/stats?range=24h");
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        calls.push(String(url));
        return {
          ok: true,
          status: 200,
          headers: new Headers({ "content-type": "application/json" }),
          text: async () => JSON.stringify({ range: "7d", step: "day", points: [], totals: {}, writes: [], source: "file" }),
        };
      }),
    );
    const res = await getUserStats("7d", { background: true });
    expect(res.range).toBe("7d");
    expect(calls).toEqual(["/api/auth/stats?range=7d"]);
  });
});
