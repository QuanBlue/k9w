import { afterEach, describe, expect, it, vi } from "vitest";
import { getStats, isEmpty, normalizeStats, statsPath, storeNote } from "./api";
import { setPersonalTimezone } from "../timezone";

afterEach(() => vi.unstubAllGlobals());

describe("normalizeStats", () => {
  it("fills everything from nothing", () => {
    const v = normalizeStats(null, "7d");
    expect(v.range).toBe("7d");
    expect(v.points).toEqual([]);
    expect(v.totals.errorRate).toBe(0);
    expect(v.top.users).toEqual([]);
    expect(v.persisted).toBe(false);
    expect(isEmpty(v)).toBe(true);
  });
  it("reads the shape of the server and ignores junk", () => {
    const v = normalizeStats(
      {
        range: "24h",
        step: "hour",
        from: 1,
        to: 2,
        now: 3,
        points: [{ t: 10, questions: 2, tokensIn: 5, outcomes: { done: 2, bad: "x" } }, "nope", null],
        totals: { questions: 2, turns: 3, errorRate: 0.25, activeSessions: 4, outcomes: { failed: 1 }, cost: 0.5, p95: 1200 },
        top: { users: [{ name: "ann", tokensIn: 3 }], tools: [{ name: "get", count: 4 }, { count: "x" }], models: 5 },
        use: { users: [{ name: "ann", seconds: 120, sessions: 2, days: 1, perSession: 60, perDay: 120 }], activeUsers: 1, seconds: 120, avgPerUser: 120, avgPerDay: 120 },
        persisted: true,
        priced: true,
        unpricedTokens: 7,
        ai: true,
      },
      "7d",
    );
    expect(v.range).toBe("24h");
    expect(v.step).toBe("hour");
    expect(v.points).toHaveLength(1);
    expect(v.points[0]).toMatchObject({ t: 10, questions: 2, tokensIn: 5, tokensOut: 0, outcomes: { done: 2, bad: 0 } });
    expect(v.totals).toMatchObject({ turns: 3, errorRate: 0.25, activeSessions: 4, cost: 0.5, p95: 1200 });
    expect(v.totals.outcomes).toEqual({ failed: 1 });
    expect(v.top.users[0]).toEqual({ name: "ann", questions: 0, tokensIn: 3, tokensOut: 0, cost: 0 });
    expect(v.top.tools).toEqual([
      { name: "get", count: 4 },
      { name: "", count: 0 },
    ]);
    expect(v.top.models).toEqual([]);
    expect(v.use).toEqual({
      users: [{ name: "ann", seconds: 120, sessions: 2, days: 1, perSession: 60, perDay: 120 }],
      activeUsers: 1,
      seconds: 120,
      avgPerUser: 120,
      avgPerDay: 120,
    });
    expect(v.persisted && v.priced && v.ai).toBe(true);
    expect(v.unpricedTokens).toBe(7);
    expect(isEmpty(v)).toBe(false);
  });
  it("keeps the asked range when the server sends an unknown one", () => {
    expect(normalizeStats({ range: "1y" }, "30d").range).toBe("30d");
    expect(normalizeStats({ step: "week" }, "30d").step).toBe("day");
  });
  it("says where the numbers are kept", () => {
    const note = (o: object) => storeNote(normalizeStats(o, "7d"), "29 Nov 05:00");
    expect(note({ persisted: true, store: "secret" })).toContain("one total for all of k9w");
    expect(note({ persisted: true, store: "secret" })).toContain("Secret k9w-stats (since 29 Nov 05:00)");
    expect(note({ persisted: true, store: "file" })).toContain("stats.json (since 29 Nov 05:00 on this server)");
    expect(note({ persisted: false, store: "memory" })).toContain("lost when k9w restarts");
    expect(note({ persisted: true, store: "secret", stale: true })).toContain("may be out of date");
    expect(note({ persisted: true, store: "secret" })).not.toContain("out of date");
  });
  it("builds the path", () => {
    expect(statsPath("24h")).toBe("/api/admin/stats?range=24h");
    expect(statsPath("7d", "UTC")).toBe("/api/admin/stats?range=7d");
    expect(statsPath("7d", "Asia/Ho_Chi_Minh")).toBe("/api/admin/stats?range=7d&tz=Asia%2FHo_Chi_Minh");
  });
  it("asks for the days of the timezone picked in k9w", async () => {
    const urls: string[] = [];
    vi.stubGlobal("fetch", async (url: string) => {
      urls.push(url);
      return new Response(JSON.stringify({ range: "7d" }));
    });
    setPersonalTimezone("Asia/Ho_Chi_Minh");
    try {
      await getStats("7d");
      await getStats("7d", { tz: "UTC" });
    } finally {
      setPersonalTimezone("");
    }
    await getStats("30d");
    expect(urls).toEqual(["/api/admin/stats?range=7d&tz=Asia%2FHo_Chi_Minh", "/api/admin/stats?range=7d", "/api/admin/stats?range=30d"]);
  });
  it("fetches and normalizes stats with optional background header", async () => {
    const calls: { url: string; bg?: string }[] = [];
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      calls.push({ url, bg: (init?.headers as Record<string, string> | undefined)?.["X-K9w-Background"] });
      return new Response(JSON.stringify({ range: "24h", step: "hour", totals: { turns: 2 } }));
    });
    const a = await getStats("24h");
    const b = await getStats("7d", { background: true });
    expect(a.totals.turns).toBe(2);
    expect(b.range).toBe("24h");
    expect(calls).toEqual([
      { url: "/api/admin/stats?range=24h", bg: undefined },
      { url: "/api/admin/stats?range=7d", bg: "1" },
    ]);
  });
});
