import { describe, expect, it } from "vitest";
import { crumbsFor } from "./crumbs";
import { createRouter, formatRoute, parseRoute, type HistoryLike } from "./router";
import { parseStatsAddr, statsRoute } from "./statsAddr";

describe("addresses of the Statistics tabs", () => {
  it.each([
    [undefined, "/ns/_/admin/stats"],
    [{ tab: "users" } as const, "/ns/_/admin/stats?tab=users"],
    [{ tab: "users", user: "ann o'brien&x=1@corp/#?" } as const, "/ns/_/admin/stats?tab=users&user=ann+o%27brien%26x%3D1%40corp%2F%23%3F"],
    [{ tab: "refused", user: "bob", type: "ai_blocked", cluster: "prod", channel: "web", q: "cluster admin" } as const, "/ns/_/admin/stats?tab=refused&user=bob&type=ai_blocked&cluster=prod&channel=web&q=cluster+admin"],
  ])("round-trips %j", (addr, path) => {
    const r = statsRoute(addr);
    expect(formatRoute(r)).toBe(path);
    const [p, q] = path.split("?") as [string, string?];
    const back = parseRoute(p, q ? `?${q}` : "")!;
    expect(back).toEqual(r);
    expect(parseStatsAddr(back.stats ?? "")).toEqual(addr);
  });

  it("keeps the cluster of the address and drops what it cannot mean", () => {
    expect(parseRoute("/c/staging/ns/_/admin/stats", "?tab=users")).toEqual({ cluster: "staging", ...statsRoute({ tab: "users" }) });
    expect(parseStatsAddr("?tab=nope&user=a")).toBeUndefined();
    expect(parseStatsAddr("?tab=refused&type=<b>&user=%00&channel=a b&q=" + "x".repeat(201))).toEqual({ tab: "refused" });
    // The filters of Refused mean nothing on Users.
    expect(parseStatsAddr("?tab=users&q=a&type=forbidden")).toEqual({ tab: "users" });
    // Only the Statistics section has tabs.
    expect(parseRoute("/ns/_/admin/audit", "?tab=users")?.stats).toBeUndefined();
  });

  it("moves between tabs on one level and down to a user", () => {
    const entries: { state: unknown; url: string }[] = [{ state: null, url: "" }];
    const history: HistoryLike = {
      state: null,
      pushState: (state, _, url) => void entries.push({ state, url }),
      replaceState: (state, _, url) => void (entries[entries.length - 1] = { state, url }),
      back: () => {},
      go: () => {},
    };
    const router = createRouter(history, "/ns/_/admin/stats");
    const before = router.loc().stack;
    router.navigate(statsRoute({ tab: "users" }), { keepStack: true });
    expect(entries).toHaveLength(2);
    expect(router.loc().stack).toEqual(before);
    router.navigate(statsRoute({ tab: "users", user: "alice" }), { child: true });
    expect(router.loc().stack).toEqual([...before, "/ns/_/admin/stats?tab=users"]);
    expect(crumbsFor(router.loc()).map((c) => c.label)).toEqual(["admin", "stats", "users", "alice"]);
  });
});
