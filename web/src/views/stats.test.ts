import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { StatsSection, takeStatsReturn } from "./StatsView";
import type { StatsView } from "../stats/api";
import { adminRoute } from "../admin";
import { statsRoute } from "../statsAddr";
import { auditWindow, takeAuditPreset } from "../adminAudit";
import { takeSettingFocus } from "../adminSettings";
import { profileRoute } from "../profile";
import { setPersonalTimezone, setUtcOverrideMode } from "../timezone";

const h = vi.hoisted(() => ({
  getStats: vi.fn(),
  lists: new Map<string, any>(),
}));

vi.mock("../stats/api", async (orig) => ({
  ...(await orig<typeof import("../stats/api")>()),
  getStats: (...a: unknown[]) => h.getStats(...a),
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: { title?: any; children: unknown }) => {
    void p.title?.name;
    void p.title?.scope;
    return p.children;
  },
  Banner: (p: { children: unknown }) => p.children,
}));

vi.mock("../stats/charts", () => ({
  BarChart: (p: any) => {
    void p.times;
    void p.step;
    void p.series;
    return null;
  },
  BarList: (p: any) => {
    void p.rows;
    h.lists.set(p.label, p);
    return null;
  },
  LineChart: (p: any) => {
    void p.times;
    void p.step;
    void p.lines;
    return null;
  },
  ShareBar: (p: any) => {
    void p.parts;
    return null;
  },
}));

function makeStats(overrides: Partial<StatsView> = {}): StatsView {
  return {
    range: "7d",
    step: "day",
    from: Date.parse("2026-11-28T00:00:00Z"),
    to: Date.parse("2026-12-05T00:00:00Z"),
    now: Date.parse("2026-12-05T12:00:00Z"),
    since: Date.parse("2026-11-28T00:00:00Z"),
    persisted: true,
    store: "/data/stats.db",
    stale: false,
    ai: true,
    priced: true,
    unpricedTokens: 0,
    points: [
      { t: Date.parse("2026-12-04T00:00:00Z"), tokensIn: 100, tokensOut: 50, questions: 3, turns: 4, cost: 0.12, p50: 200, p95: 500, loginsOk: 5, loginsFailed: 1, sessions: 2, outcomes: {}, toolCalls: 0, actions: 0, refused: 0 },
      { t: Date.parse("2026-12-05T00:00:00Z"), tokensIn: 0, tokensOut: 0, questions: 0, turns: 0, cost: 0, p50: 0, p95: 0, loginsOk: 0, loginsFailed: 0, sessions: 0, outcomes: {}, toolCalls: 0, actions: 0, refused: 0 },
    ],
    totals: {
      t: Date.parse("2026-12-05T00:00:00Z"),
      sessions: 2,
      questions: 3,
      turns: 4,
      tokensIn: 100,
      tokensOut: 50,
      cost: 0.12,
      p50: 200,
      p95: 500,
      errorRate: 0,
      loginsOk: 5,
      loginsFailed: 1,
      activeSessions: 2,
      actions: 0,
      refused: 0,
      toolCalls: 0,
      outcomes: { done: 3, failed: 1 },
    },
    top: {
      users: [{ name: "alice", tokensIn: 100, tokensOut: 50, questions: 3, cost: 0.12 }],
      models: [{ name: "gpt-4o", tokensIn: 100, tokensOut: 50, questions: 3, cost: 0.12 }],
      tools: [{ name: "get_pod", count: 2 }],
      proposals: [{ name: "done", count: 1 }],
      actions: [{ name: "delete", count: 1 }],
      refused: [
        { name: "forbidden", count: 2 },
        { name: "custom_reason", count: 1 },
      ],
    },
    use: {
      users: [
        { name: "alice", seconds: 4320, sessions: 2, days: 1, perSession: 2160, perDay: 4320 },
        { name: "bob", seconds: 600, sessions: 1, days: 1, perSession: 600, perDay: 600 },
      ],
      activeUsers: 2,
      seconds: 4920,
      avgPerUser: 2460,
      avgPerDay: 4920,
    },
    security: { total: 0, flagged: false, points: [], kinds: [], ips: [], users: [] },
    ...overrides,
  };
}

function setup(me?: Env["me"]) {
  let view: ViewHandle | null = null;
  const back = vi.fn();
  const navigate = vi.fn();
  const env = {
    back,
    me,
    router: { navigate },
    setView: (v: ViewHandle | null) => (view = v),
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(StatsSection as any, {});
        },
      }) as any,
    root,
  );
  return { root, back, navigate, dispose, view: () => view! };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getStats.mockReset();
  vi.stubGlobal("document", { querySelector: () => null, activeElement: null });
});
afterEach(() => {
  setUtcOverrideMode(false);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("StatsSection", () => {
  it("loads stats, renders all panels/tones/notes, switches ranges, refreshes, scrolls, and polls", async () => {
    h.getStats.mockResolvedValueOnce(makeStats());
    const t = setup();
    expect(textOf(t.root)).toContain("Loading the statistics");

    await vi.advanceTimersByTimeAsync(10);
    expect(h.getStats).toHaveBeenCalledWith("7d", { background: false });
    expect(textOf(t.root)).toContain("AI usage");
    expect(textOf(t.root)).toContain("estimate");
    expect(textOf(t.root)).toContain("Avg use / user");
    expect(textOf(t.root)).toContain("41m");
    expect(textOf(t.root)).toContain("per active day 1h 22m");
    expect(textOf(t.root)).toContain("Time of use by user");
    expect(h.lists.get("Time of use by user").rows.map((r: any) => r.sub)).toEqual(["1h 12m · 2 sessions", "10m · 1 session"]);

    expect(textOf(t.root)).not.toContain("? keys");
    expect(textOf(t.root)).not.toContain("d 24h");
    expect(textOf(t.root)).toContain("times are UTC");
    const rangeBtns = findAll(t.root, "button").filter((b) => b.props.class === "tool st-range");
    expect(rangeBtns.map(textOf)).toEqual(["24h (d)", "7d (w)", "30d (m)"]);
    const refreshBtn = findAll(t.root, "button").find((b) => b.props.class === "tool st-refresh")!;
    expect(textOf(refreshBtn)).toBe("refresh (r)");
    const pd = vi.fn();
    rangeBtns[0]!.props.onMouseDown({ preventDefault: pd });
    refreshBtn.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(2);

    // Clicking the active range is a no-op
    rangeBtns[1]!.props.onClick(); // 7d again
    expect(h.getStats).toHaveBeenCalledTimes(1);

    // Switch to 24h via button, with unpriced tokens + warn errorRate + warn logins + clusters note
    h.getStats.mockResolvedValueOnce(
      makeStats({
        range: "24h",
        step: "hour",
        priced: true,
        unpricedTokens: 500,
        clusters: ["prod", "staging"],
        totals: { ...makeStats().totals, errorRate: 0.05, loginsOk: 1, loginsFailed: 5 },
      }),
    );
    rangeBtns[0]!.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getStats).toHaveBeenLastCalledWith("24h", { background: false });
    expect(textOf(t.root)).toContain("500 tokens without a price left out");
    expect(textOf(t.root)).toContain("prod, staging");
    // A cluster admin has no time of use: it is not counted from the audit log.
    expect(textOf(t.root)).not.toContain("Avg use / user");

    // Clicking refresh reloads the active range
    h.getStats.mockResolvedValueOnce(makeStats({ range: "24h", step: "hour" }));
    refreshBtn.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getStats).toHaveBeenLastCalledWith("24h", { background: false });

    // Switch to 30d via keyboard act, with priced=false, ai=false, empty, errorRate >= 0.1
    h.getStats.mockResolvedValueOnce(
      makeStats({
        range: "30d",
        priced: false,
        ai: false,
        points: [],
        totals: { ...makeStats().totals, questions: 0, turns: 0, tokensIn: 0, tokensOut: 0, loginsOk: 0, loginsFailed: 0, activeSessions: 0, errorRate: 0.2, outcomes: {} },
        top: { users: [{ name: "bob", tokensIn: 10, tokensOut: 5, questions: 1, cost: 0 }], models: [{ name: "m", tokensIn: 10, tokensOut: 5, questions: 1, cost: 0 }], tools: [], proposals: [], actions: [], refused: [] },
        use: { users: [], activeUsers: 0, seconds: 0, avgPerUser: 0, avgPerDay: 0 },
      }),
    );
    t.view().act({ action: "statsMonth", key: "m", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getStats).toHaveBeenLastCalledWith("30d", { background: false });
    expect(textOf(t.root)).toContain("No price set");
    expect(textOf(t.root)).toContain("Admin &gt; AI &gt; Models");
    expect(textOf(t.root)).toContain("The assistant is off on this server");
    expect(textOf(t.root)).toContain("No data yet");
    expect(textOf(t.root)).toContain("no use yet");

    // Keyboard range keys: statsDay, statsWeek, statsRefresh, escape, scroll keys
    h.getStats.mockResolvedValue(makeStats());
    t.view().act({ action: "statsDay", key: "d", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "statsWeek", key: "w", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "statsRefresh", key: "r", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);

    // Attach scroll methods to stats-root ref node
    const statsRoot = findAll(t.root, "div").find((d) => d.props.id === "stats-root") as any;
    statsRoot.clientHeight = 500;
    statsRoot.scrollHeight = 2000;
    statsRoot.scrollBy = vi.fn();
    statsRoot.scrollTo = vi.fn();

    t.view().act({ action: "down", key: "j", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    t.view().act({ action: "up", key: "k", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    t.view().act({ action: "pageDown", key: "C-f", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    t.view().act({ action: "pageUp", key: "C-b", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    t.view().act({ action: "top", key: "g", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    t.view().act({ action: "bottom", key: "G", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    expect(statsRoot.scrollBy).toHaveBeenCalledTimes(4);
    expect(statsRoot.scrollTo).toHaveBeenCalledTimes(2);

    t.view().act({ action: "escape", key: "Escape", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalled();

    // Background poll fires after 30s
    const before = h.getStats.mock.calls.length;
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.getStats.mock.calls.length).toBe(before + 1);
    expect(h.getStats).toHaveBeenLastCalledWith("7d", { background: true });

    t.dispose();
  });

  it("shows the security events, flags in red, and opens the audit log from a row", async () => {
    const security = {
      total: 12,
      flagged: true,
      points: [{ t: 1, kinds: { failed_login: 12 } }],
      kinds: [
        { name: "failed_login", count: 11 },
        { name: "new_kind", count: 1 },
      ],
      ips: [{ name: "203.0.113.9", count: 11, flagged: true }],
      users: [{ name: "ann", count: 1, flagged: false }],
    };
    h.getStats.mockResolvedValueOnce(makeStats({ security }));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).toContain("Security events");
    expect(textOf(t.root)).toContain("1 flagged");
    const tile = findAll(t.root, "div").find((d) => d.props.id === "st-security")!;
    expect(textOf(tile)).toContain("12");
    expect(h.lists.get("Security events by kind").rows.map((r: any) => r.name)).toEqual(["failed login", "new_kind"]);
    expect(h.lists.get("Top suspicious IPs").rows).toEqual([{ name: "203.0.113.9", value: 11, text: "11", flagged: true, sub: "flagged" }]);
    expect(h.lists.get("Top suspicious users").rows[0].flagged).toBe(false);

    // The audit log opens on the name and on the window the card counted.
    const win = auditWindow(makeStats().from, makeStats().to);
    expect(win.after).toBeTruthy();
    h.lists.get("Top suspicious IPs").onPick("203.0.113.9");
    expect(takeAuditPreset()).toEqual({ ip: "203.0.113.9", ...win });
    // A user, from any of the lists, opens the page of that user.
    h.lists.get("Top suspicious users").onPick("ann");
    expect(takeAuditPreset()).toEqual({});
    expect(t.navigate).toHaveBeenCalledTimes(2);
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "users", user: "ann" }), { child: true });
    h.lists.get("Top users").onPick("alice");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "users", user: "alice" }), { child: true });
    // A kind of refusal or of security event opens Refused filtered on the type of its records.
    h.lists.get("Refused requests").onPick("forbidden");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "refused", type: "forbidden" }), { child: true });
    // A refusal kind this build has no words for is followed by its own code.
    h.lists.get("Refused requests").onPick("custom_reason");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "refused", type: "custom_reason" }), { child: true });
    h.lists.get("Security events by kind").onPick("failed login");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "refused", type: "failed_login" }), { child: true });
    h.lists.get("Top suspicious users").onPick("ann");
    expect(h.lists.get("Top suspicious users").picked).toBe("ann");
    expect(h.lists.get("Top suspicious IPs").picked).toBeUndefined();
    t.dispose();
    // The place is kept once, and not for long.
    expect(takeStatsReturn(Date.now() + 31 * 60_000)).toBeNull();
    h.lists.get("Top suspicious IPs").onPick("203.0.113.9");
    takeAuditPreset();
    expect(takeStatsReturn()).not.toBeNull();
    expect(takeStatsReturn()).toBeNull();
  });

  it("comes back from the audit log to the same range, numbers, scroll position and row", async () => {
    const security = { total: 3, flagged: false, points: [], kinds: [], ips: [{ name: "172.22.2.0", count: 3, flagged: false }], users: [] };
    h.getStats.mockResolvedValue(makeStats({ range: "30d", security }));
    const raf: (() => void)[] = [];
    vi.stubGlobal("requestAnimationFrame", (f: () => void) => raf.push(f));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "statsMonth" } as any, {} as any);
    await vi.advanceTimersByTimeAsync(10);
    const root1 = findAll(t.root, "div").find((d) => d.props.id === "stats-root")!;
    expect(root1).toBeTruthy();
    h.lists.get("Top suspicious IPs").onPick("172.22.2.0");
    t.dispose();

    // Back: the numbers show at once (no "Loading"), are read again in the background, and the
    // page scrolls to where it was with the focus on the row clicked.
    h.getStats.mockClear();
    let release!: (v: StatsView) => void;
    h.getStats.mockReturnValueOnce(new Promise<StatsView>((r) => (release = r)));
    const t2 = setup();
    expect(textOf(t2.root)).not.toContain("Loading the statistics");
    expect(textOf(t2.root)).toContain("Security events");
    expect(h.getStats).toHaveBeenCalledWith("30d", { background: true });
    expect(h.lists.get("Top suspicious IPs").picked).toBe("172.22.2.0");
    expect(raf).toHaveLength(1);
    const focus = vi.fn();
    (findAll(t2.root, "div").find((d) => d.props.id === "stats-root") as any).querySelector = (sel: string) => (sel === "[data-picked]" ? { focus } : null);
    raf[0]!();
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
    release(makeStats({ range: "30d", security }));
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t2.root)).toContain("Security events");
    t2.dispose();

    // Opening the page again later starts fresh.
    h.getStats.mockClear();
    const t3 = setup();
    expect(textOf(t3.root)).toContain("Loading the statistics");
    expect(h.getStats).toHaveBeenCalledWith("7d", { background: false });
    t3.dispose();
  });

  it("reads again when the timezone of the days changes", async () => {
    h.getStats.mockResolvedValue(makeStats());
    setPersonalTimezone("Asia/Ho_Chi_Minh");
    try {
      const t = setup();
      await vi.advanceTimersByTimeAsync(10);
      expect(h.getStats).toHaveBeenCalledTimes(1);
      setUtcOverrideMode(true);
      await vi.advanceTimersByTimeAsync(10);
      expect(h.getStats).toHaveBeenCalledTimes(2);
      setUtcOverrideMode(true);
      await vi.advanceTimersByTimeAsync(10);
      expect(h.getStats).toHaveBeenCalledTimes(2);
      t.dispose();
    } finally {
      setPersonalTimezone("");
    }
  });

  it("has no security events for a cluster admin", async () => {
    h.getStats.mockResolvedValueOnce(makeStats({ clusters: ["prod"] }));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).not.toContain("Security events");
    t.dispose();
  });

  it("handles load errors and ignores stale responses", async () => {
    let resolveFirst!: (v: StatsView) => void;
    let rejectSecond!: (e: Error) => void;
    let rejectThird!: (e: Error) => void;
    let resolveFourth!: (v: StatsView) => void;
    h.getStats
      .mockImplementationOnce(() => new Promise((r) => (resolveFirst = r)))
      .mockImplementationOnce(() => new Promise((_r, j) => (rejectSecond = j)))
      .mockImplementationOnce(() => new Promise((_r, j) => (rejectThird = j)))
      .mockImplementationOnce(() => new Promise((r) => (resolveFourth = r)));

    const t = setup();
    // Trigger a second load before first resolves -> first becomes stale
    t.view().act({ action: "statsDay", key: "d", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    resolveFirst(makeStats());
    await vi.advanceTimersByTimeAsync(10);
    // Still loading because first was stale
    expect(textOf(t.root)).toContain("Loading the statistics");

    // Second rejects -> shows error
    rejectSecond(new Error("stats unavailable"));
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).toContain("stats unavailable");

    // Third starts, then fourth supersedes it; stale rejection from third is ignored
    t.view().act({ action: "statsWeek", key: "w", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    t.view().act({ action: "statsMonth", key: "m", desc: "", ctx: "stats" } as any, {} as KeyboardEvent);
    rejectThird(new Error("stale failure"));
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).not.toContain("stale failure");
    resolveFourth(makeStats({ range: "30d" }));
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).toContain("AI usage");

    t.dispose();
  });

  it("toggles UTC override and lets super-admins jump to timezone and feature-ai settings", async () => {
    h.getStats.mockResolvedValueOnce(makeStats({ ai: false }));
    const t = setup({ username: "admin", mode: "local", groups: ["k9w:super-admin"], features: {}, csrfToken: "" } as Env["me"]);
    await vi.advanceTimersByTimeAsync(10);

    const tzToggle = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("st-tz-toggle"))!;
    const pd1 = vi.fn();
    tzToggle.props.onMouseDown({ preventDefault: pd1 });
    expect(pd1).toHaveBeenCalledTimes(1);
    tzToggle.props.onClick();
    expect(tzToggle.props["aria-pressed"]).toBe(true);
    tzToggle.props.onClick();

    const tzJump = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("st-utc"))!;
    expect(tzJump.props.title).toContain("Profile → Preferences");
    const pd2 = vi.fn();
    tzJump.props.onMouseDown({ preventDefault: pd2 });
    expect(pd2).toHaveBeenCalledTimes(1);
    tzJump.props.onClick();
    expect(t.navigate).toHaveBeenCalledWith(profileRoute("preferences"));

    const aiJump = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("banner-jump"))!;
    aiJump.props.onClick();
    expect(takeSettingFocus()).toBe("feature-ai");
    expect(t.navigate).toHaveBeenLastCalledWith(adminRoute("server"));

    t.dispose();
  });

  it("lets non-super-admins jump to Profile → Preferences from the timezone note", async () => {
    h.getStats.mockResolvedValueOnce(makeStats({ clusters: ["prod"] }));
    const t = setup({ username: "cadm", mode: "local", groups: [], adminClusters: ["prod"], features: {}, csrfToken: "" } as unknown as Env["me"]);
    await vi.advanceTimersByTimeAsync(10);
    const tzJump = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("st-utc"))!;
    expect(tzJump.props.title).toContain("Profile → Preferences");
    tzJump.props.onClick();
    expect(t.navigate).toHaveBeenCalledWith(profileRoute("preferences"));
    t.dispose();
  });
});

describe("Admin statistics: links, notes and the way back", () => {
  const superAdmin = { username: "root", groups: ["k9w:super-admin"], mode: "local", inCluster: true } as unknown as Env["me"];
  beforeEach(() => vi.stubGlobal("document", { querySelector: () => null, activeElement: null }));
  afterEach(() => {
    takeStatsReturn();
    vi.unstubAllGlobals();
  });
  const mounted = async (t: ReturnType<typeof setup>) => vi.waitFor(() => expect(textOf(t.root)).toContain("AI usage"));

  it("tells a super admin in a cluster how to turn the assistant on, and where prices are set", async () => {
    h.getStats.mockResolvedValue(makeStats({ ai: false, priced: false }));
    const t = setup(superAdmin);
    await mounted(t);
    expect(textOf(t.root)).toContain("in Helm values if not yet initialized");
    findAll(t.root, "button").find((b) => textOf(b).includes("Open AI"))!.props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith(adminRoute("ai"));
    const tabs = findAll(t.root, "button").filter((b) => b.props.role === "tab");
    const e = { preventDefault: vi.fn() };
    tabs[0]!.props.onMouseDown(e);
    tabs[0]!.props.onClick();
    expect(t.navigate).toHaveBeenCalledTimes(1);
    tabs[1]!.props.onClick();
    expect(t.navigate).toHaveBeenCalledTimes(2);
    t.dispose();
  });

  it("opens a user from the time-of-use list and marks the row on the way back, without a frame clock", async () => {
    h.getStats.mockResolvedValue(makeStats());
    const t = setup(superAdmin);
    await mounted(t);
    for (const name of ["Top users", "Time of use by user", "Refused requests", "Security events by kind", "Top suspicious IPs", "Top suspicious users"]) {
      expect(h.lists.get(name).picked).toBeUndefined();
    }
    h.lists.get("Time of use by user").onPick("bob");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "users", user: "bob" }), { child: true });
    expect(h.lists.get("Time of use by user").picked).toBe("bob");
    t.dispose();
  });

  it("restores the scroll place through a microtask where there is no animation frame", async () => {
    const security = { total: 1, flagged: false, points: [], kinds: [], ips: [{ name: "172.22.2.0", count: 1, flagged: false }], users: [] };
    h.getStats.mockResolvedValue(makeStats({ security }));
    const t = setup(superAdmin);
    await mounted(t);
    (findAll(t.root, "div").find((d) => d.props.id === "stats-root") as unknown as HTMLElement).scrollTop = 240;
    h.lists.get("Top suspicious IPs").onPick("172.22.2.0");
    t.dispose();

    vi.stubGlobal("requestAnimationFrame", undefined);
    const back = setup(superAdmin);
    const scroller = findAll(back.root, "div").find((d) => d.props.id === "stats-root") as unknown as HTMLElement;
    await vi.waitFor(() => expect(scroller.scrollTop).toBe(240));
    back.dispose();
  });
});
