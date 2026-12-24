// The Users and Refused tabs and the page of a user, against mocked answers (section 10 of
// docs/plans/user-statistics.md).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { adminRoute } from "../admin";
import { takeAuditPreset } from "../adminAudit";
import { ApiError } from "../api";
import { eventsErrorText, eventsPath, normalizeEvents, rangeStart } from "../stats/eventsApi";
import { typeOfKind } from "../stats/parts";
import { normalizeUserPage, normalizeUsers, userPagePath, usersPath } from "../stats/usersApi";
import type { Route } from "../router";
import { statsRoute, type StatsAddr } from "../statsAddr";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { StatsSection } from "./StatsView";
import { ago, filterUsers, sortUsers } from "./StatsUsers";

const h = vi.hoisted(() => ({
  getUsers: vi.fn(),
  getUserPage: vi.fn(),
  getEvents: vi.fn(),
  deleteEvents: vi.fn(),
}));

vi.mock("../stats/api", async (orig) => {
  const mod = await orig<typeof import("../stats/api")>();
  return { ...mod, getStats: () => new Promise(() => {}) };
});
vi.mock("../stats/usersApi", async (orig) => ({
  ...(await orig<typeof import("../stats/usersApi")>()),
  getUsers: (...a: unknown[]) => h.getUsers(...a),
  getUserPage: (...a: unknown[]) => h.getUserPage(...a),
}));
vi.mock("../stats/eventsApi", async (orig) => ({
  ...(await orig<typeof import("../stats/eventsApi")>()),
  getEvents: (...a: unknown[]) => h.getEvents(...a),
  deleteEvents: (...a: unknown[]) => h.deleteEvents(...a),
}));
vi.mock("../components/Frame", () => ({
  Frame: (p: { children: unknown }) => p.children,
  Banner: (p: { children: unknown }) => p.children,
}));
vi.mock("../components/Select", () => ({ Select: () => null }));
vi.mock("../components/Dialogs", () => ({
  Modal: (p: { children: unknown }) => p.children,
  ConfirmDialog: (p: any) => {
    const n = createNode("confirm");
    n.props = { typeName: p.typeName, onConfirm: p.onConfirm };
    return n;
  },
}));
vi.mock("../stats/charts", () => ({ BarChart: () => null, BarList: () => null, LineChart: () => null, ShareBar: () => null }));

const user = (over: object) => ({ name: "alice", kind: "account", lastSeen: 1000, useSeconds: 60, questions: 2, turns: 2, tokensIn: 10, tokensOut: 5, cost: 0, errorRate: 0, loginsOk: 1, loginsFailed: 0, actions: 3, refused: 0, security: 0, flags: [], ...over });
const usersAnswer = (over: object = {}) => normalizeUsers({ range: "7d", from: 100, to: 200, now: 4600, since: 0, available: true, users: [user({}), user({ name: "bob", lastSeen: 4000, refused: 14, flags: ["user_overreach"] }), user({ name: "telegram", kind: "chat", lastSeen: 0 })], ...over }, "7d");
const pageAnswer = (over: object = {}, u: object = {}) => normalizeUserPage({ range: "7d", step: "day", from: 100, to: 200, now: 4600, available: true, user: { ...user(u), role: "viewer", groups: ["devs"], disabled: false, lastIp: "10.0.0.8" }, points: [], signIns: { ok: 3 }, ...over }, "7d");
const event = (over: object) => ({ id: "1", t: 5000, user: "alice", ip: "10.0.0.8", channel: "web", type: "forbidden", reason: "role viewer", count: 1, ...over });
const eventsAnswer = (events: object[], over: object = {}) => normalizeEvents({ available: true, questionLog: "refused", retentionDays: 30, more: false, events, ...over });

function setup(addr: StatsAddr, o: { me?: object; stack?: string[] } = {}) {
  let view: ViewHandle | null = null;
  const [route, setRoute] = createSignal<Route>(statsRoute(addr));
  const navigate = vi.fn((r: Route) => void setRoute(r));
  const back = vi.fn();
  const flash = vi.fn();
  const env = {
    back,
    flash,
    me: o.me ?? { username: "root", groups: ["k9w:super-admin"], mode: "local" },
    router: { navigate, route, loc: () => ({ route: route(), stack: o.stack ?? [] }) },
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
  const press = (action: string, key = "") => view!.act({ action } as any, { key, target: null } as any);
  return { root, navigate, back, flash, dispose, press, view: () => view!, route };
}

const tick = () => vi.advanceTimersByTimeAsync(10);
const rowsOf = (root: Node) => findAll(findAll(root, "table")[0]!, "tbody").flatMap((b) => findAll(b, "tr"));
const button = (root: Node, text: string) => findAll(root, "button").find((b) => textOf(b).includes(text))!;

beforeEach(() => {
  vi.useFakeTimers();
  for (const f of Object.values(h)) f.mockReset();
  h.getUsers.mockResolvedValue(usersAnswer());
  h.getUserPage.mockResolvedValue(pageAnswer());
  h.getEvents.mockResolvedValue(eventsAnswer([]));
  vi.stubGlobal("document", { querySelector: () => null, activeElement: null });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Users tab", () => {
  it("lists the users, newest seen first, and opens one with Enter", async () => {
    const t = setup({ tab: "users" });
    await tick();
    expect(rowsOf(t.root).map((r) => textOf(r.kids[0]!))).toEqual(["bob", "alice", "telegramchat"]);
    expect(textOf(t.root)).toContain("overreach");
    expect(t.view().ctxs).toEqual(expect.arrayContaining(["stats", "statsTabs", "statsList", "statsUsers"]));
    t.press("down");
    t.press("select");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "users", user: "alice" }), { child: true });
    t.dispose();
  });

  it("filters with / and clears with Esc before leaving, and sorts by the next column", async () => {
    const t = setup({ tab: "users" });
    await tick();
    t.view().filter!.set("over");
    expect(rowsOf(t.root)).toHaveLength(1);
    expect(textOf(t.root)).toContain("1 of 3 users");
    t.press("escape");
    expect(rowsOf(t.root)).toHaveLength(3);
    expect(t.back).not.toHaveBeenCalled();
    t.press("escape");
    expect(t.back).toHaveBeenCalledOnce();
    t.press("statsSort", "s");
    expect(t.flash).toHaveBeenLastCalledWith("sorted by use, descending");
    t.dispose();
  });

  it("says that an old chart keeps no statistics per user, and keeps the rows", async () => {
    h.getUsers.mockResolvedValue(usersAnswer({ available: false, stale: true, scoped: true }));
    const t = setup({ tab: "users" });
    await tick();
    expect(textOf(t.root)).toContain("Update the k9w chart to 0.19 or later to keep statistics per user.");
    expect(textOf(t.root)).toContain("may be out of date");
    expect(textOf(t.root)).toContain("clusters you administer");
    expect(rowsOf(t.root)).toHaveLength(3);
    t.dispose();
  });

  it("shows an error and the empty state", async () => {
    h.getUsers.mockRejectedValueOnce(new ApiError(500, "internal", "boom"));
    const t = setup({ tab: "users" });
    await tick();
    expect(textOf(t.root)).toContain("500 boom");
    h.getUsers.mockResolvedValueOnce(usersAnswer({ users: [] }));
    t.press("statsRefresh");
    await tick();
    expect(textOf(t.root)).toContain("No user in this range yet.");
    t.dispose();
  });

  it("changes the tab with [ and ]", async () => {
    const t = setup({ tab: "users" });
    await tick();
    t.press("statsTab", "]");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "refused" }), { keepStack: true });
    t.press("statsTab", "[");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "users" }), { keepStack: true });
    t.press("statsTab", "[");
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute(undefined), { keepStack: true });
    t.dispose();
  });
});

describe("Refused tab", () => {
  it("asks with the filters of the address and the range, and leaves ordinary questions out", async () => {
    h.getEvents.mockResolvedValue(eventsAnswer([event({}), event({ id: "2", type: "ai_question", question: "hello there" })]));
    const t = setup({ tab: "refused", user: "alice", channel: "web" });
    await tick();
    expect(h.getEvents).toHaveBeenLastCalledWith(expect.objectContaining({ user: "alice", channel: "web", after: rangeStart("7d", Date.now() - 10) }));
    expect(textOf(t.root)).toContain("role viewer");
    expect(textOf(t.root)).not.toContain("hello there");
    expect(textOf(t.root)).toContain("Question log: refused only");
    t.press("statsMonth");
    await tick();
    expect(h.getEvents.mock.lastCall![0].after).toBeLessThan(Date.now() - 29 * 86_400_000);
    t.dispose();
  });

  it("loads older records with the cursor of the last one", async () => {
    h.getEvents.mockResolvedValueOnce(eventsAnswer(Array.from({ length: 12 }, (_, i) => event({ id: String(i), t: 900 - i })), { more: true }));
    const t = setup({ tab: "refused" });
    await tick();
    h.getEvents.mockResolvedValueOnce(eventsAnswer([event({ id: "old", reason: "older one", t: 1 })]));
    t.press("statsOlder");
    await tick();
    expect(h.getEvents).toHaveBeenLastCalledWith(expect.objectContaining({ before: 889 }));
    expect(findAll(findAll(t.root, "table")[0]!, "tbody")).toHaveLength(13);
    expect(textOf(t.root)).toContain("older one");
    expect(button(t.root, "Load more")).toBeUndefined();
    t.dispose();
  });

  it("shows question text as plain text only", async () => {
    const attack = '<script>alert(1)</script>\n<img src=x onerror="alert(2)"> **bold** ' + "w".repeat(300);
    h.getEvents.mockResolvedValue(eventsAnswer([event({ type: "ai_blocked", question: attack })]));
    const t = setup({ tab: "refused" });
    await tick();
    const check = () => {
      expect(findAll(t.root, "script")).toEqual([]);
      expect(findAll(t.root, "img")).toEqual([]);
      const boxes = findAll(t.root, "div").filter((d) => textOf(d) === attack);
      expect(boxes.length).toBeGreaterThan(0);
      // One text node, never markup: no innerHTML anywhere.
      for (const b of boxes) expect(b.kids.every((k) => k.tag === "#text")).toBe(true);
      const all = (n: Node): Node[] => [n, ...n.kids.flatMap(all)];
      expect(all(t.root).some((n) => "innerHTML" in n.props)).toBe(false);
    };
    check();
    t.press("select");
    await tick();
    expect(findAll(t.root, "dl")).toHaveLength(1);
    check();
    t.dispose();
  });

  it("tells a cluster admin that only a super admin reads the question", async () => {
    h.getEvents.mockResolvedValue(eventsAnswer([event({ type: "ai_blocked", questionHidden: true, earlier: true })]));
    const t = setup({ tab: "refused" }, { me: { username: "ca", groups: [], mode: "local" } });
    await tick();
    expect(textOf(t.root)).toContain("Only a super admin can read the question");
    expect(textOf(t.root)).toContain("deleted account");
    expect(button(t.root, "Change it in Admin")).toBeUndefined();
    t.dispose();
  });

  it("names the search limit, the empty state and the old chart", async () => {
    h.getEvents.mockRejectedValueOnce(new ApiError(429, "busy", "busy"));
    const t = setup({ tab: "refused" });
    await tick();
    expect(textOf(t.root)).toContain("Two searches are already running");
    t.press("statsRefresh");
    await tick();
    expect(textOf(t.root)).toContain("Nothing was refused in this range.");
    h.getEvents.mockResolvedValueOnce(eventsAnswer([], { available: false }));
    t.press("statsRefresh");
    await tick();
    expect(textOf(t.root)).toContain("Update the k9w chart to 0.19");
    t.dispose();
  });
});

describe("page of a user", () => {
  it("shows the facts and the timeline, questions included, and links to the audit log", async () => {
    h.getEvents.mockResolvedValue(eventsAnswer([event({ type: "ai_question", question: "why is my pod pending" })]));
    const t = setup({ tab: "users", user: "alice" });
    await tick();
    expect(h.getUserPage).toHaveBeenLastCalledWith("alice", "7d", { background: false });
    expect(textOf(t.root)).toContain("viewer");
    expect(textOf(t.root)).toContain("10.0.0.8");
    expect(textOf(t.root)).toContain("why is my pod pending");
    button(t.root, "Audit log").props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith(adminRoute("audit"));
    expect(takeAuditPreset()).toMatchObject({ user: "alice" });
    t.dispose();
  });

  it("goes back to where it was opened from, else to the list", async () => {
    const t = setup({ tab: "users", user: "alice" }, { stack: ["/ns/_/admin/stats?tab=users"] });
    await tick();
    t.press("escape");
    expect(t.back).toHaveBeenCalledOnce();
    t.dispose();
    const deep = setup({ tab: "users", user: "alice" });
    await tick();
    deep.press("escape");
    expect(deep.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "users" }), { replace: true });
    deep.dispose();
  });

  it("says when the user has no statistic", async () => {
    h.getUserPage.mockRejectedValue(new ApiError(404, "not_found", "no such user"));
    const t = setup({ tab: "users", user: "nobody" });
    await tick();
    expect(textOf(t.root)).toContain("There is no statistic for this user in this range.");
    t.dispose();
  });

  it("lets a super-admin delete the records, after a confirmation", async () => {
    h.deleteEvents.mockResolvedValue(undefined);
    const t = setup({ tab: "users", user: "alice" });
    await tick();
    expect(findAll(t.root, "confirm")).toHaveLength(0);
    t.press("statsDelete");
    const dlg = findAll(t.root, "confirm")[0]!;
    expect(dlg.props.typeName).toBe("alice");
    expect(h.deleteEvents).not.toHaveBeenCalled();
    dlg.props.onConfirm();
    await tick();
    expect(h.deleteEvents).toHaveBeenCalledWith("alice");
    expect(t.flash).toHaveBeenCalledWith("deleted the records of alice", "ok");
    expect(h.getEvents).toHaveBeenCalledTimes(2);
    t.dispose();
  });

  it("gives a cluster admin no delete", async () => {
    const t = setup({ tab: "users", user: "alice" }, { me: { username: "ca", groups: [], mode: "local" } });
    await tick();
    expect(button(t.root, "Delete records")).toBeUndefined();
    expect(t.view().ctxs).not.toContain("statsUser");
    t.dispose();
  });
});

describe("helpers", () => {
  it("builds the paths of the contract, with the user encoded", () => {
    expect(usersPath("7d", "UTC")).toBe("/api/admin/stats/users?range=7d");
    expect(userPagePath("a/b c", "24h", "Asia/Ho_Chi_Minh")).toBe("/api/admin/stats/users/a%2Fb%20c?range=24h&tz=Asia%2FHo_Chi_Minh");
    expect(eventsPath({ user: "a&b", q: "x y", after: 5, before: 9 })).toBe("/api/admin/stats/events?user=a%26b&q=x+y&after=5&before=9&limit=50");
  });

  it("reads missing fields as empty", () => {
    expect(normalizeUsers(null, "30d")).toMatchObject({ range: "30d", available: true, users: [] });
    expect(normalizeUsers({ users: [{ name: "x", kind: "weird" }] }, "7d").users[0]).toMatchObject({ kind: "account", flags: [], questions: 0 });
    expect(normalizeUserPage({}, "7d")).toMatchObject({ points: [], models: [], signIns: { ok: 0 } });
    expect(normalizeEvents({ events: [{}] })).toMatchObject({ questionLog: "refused", events: [{ count: 1, question: "" }] });
    expect(eventsErrorText(new ApiError(404, "not_found", "no"))).toBe("404 no");
  });

  it("sorts, filters and names times", () => {
    const rows = usersAnswer().users;
    expect(sortUsers(rows, { id: "name", desc: false }).map((u) => u.name)).toEqual(["alice", "bob", "telegram"]);
    expect(sortUsers(rows, { id: "refused", desc: true })[0]!.name).toBe("bob");
    expect(filterUsers(rows, "CHAT").map((u) => u.name)).toEqual(["telegram"]);
    expect([ago(0, 100), ago(90, 100), ago(100, 400), ago(100, 7300), ago(100, 200_000)]).toEqual(["-", "now", "5m ago", "2h ago", "2d ago"]);
  });

  it("maps a counted kind to the type of its records", () => {
    expect(["forbidden", "feature_disabled", "csrf", "ai_misuse", "lockout"].map(typeOfKind)).toEqual(["forbidden", "feature_denied", "abnormal", "ai_blocked", "lockout"]);
  });
});

describe("users list and refused log: sparse answers", () => {
  it("sorts by the first column for an unknown one", () => {
    const rows = usersAnswer().users;
    expect(sortUsers(rows, { id: "nope" as never, desc: false })).toEqual(sortUsers(rows, { id: "name", desc: false }));
  });

  it("counts one user as one, and says 30 days when the server names no retention", async () => {
    h.getUsers.mockResolvedValue(usersAnswer({ users: [user({})] }));
    const one = setup({ tab: "users" });
    await tick();
    expect(textOf(findAll(one.root, "span").find((s) => s.props.id === "stats-users-count")!)).toBe("1 user");
    one.dispose();
    h.getEvents.mockResolvedValue(eventsAnswer([], { retentionDays: 0 }));
    const log = setup({ tab: "refused" });
    await tick();
    expect(textOf(log.root)).toContain("Records are kept for 30 days.");
    log.dispose();
  });
});

describe("refused log with nothing in it", () => {
  it("opens no record on Enter", async () => {
    h.getEvents.mockResolvedValue(eventsAnswer([]));
    const t = setup({ tab: "refused" });
    await tick();
    t.press("select");
    expect(findAll(t.root, "div").some((d) => d.props["data-modal"] !== undefined)).toBe(false);
    t.dispose();
  });
});
