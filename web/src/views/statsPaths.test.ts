// Keys, filters and failures of Statistics > Users, Refused and the page of a user (the main paths
// are in statsUsers.test.ts).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { adminRoute } from "../admin";
import { ApiError } from "../api";
import { normalizeEvents } from "../stats/eventsApi";
import { normalizeUserPage, normalizeUsers } from "../stats/usersApi";
import type { Route } from "../router";
import { statsRoute, type StatsAddr } from "../statsAddr";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { StatsSection } from "./StatsView";

const h = vi.hoisted(() => ({
  getUsers: vi.fn(),
  getUserPage: vi.fn(),
  getEvents: vi.fn(),
  deleteEvents: vi.fn(),
  selects: new Map<string, any>(),
  charts: new Map<string, any>(),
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
vi.mock("../components/Select", () => ({
  Select: (p: any) => {
    h.selects.set(p["aria-label"], p);
    return null;
  },
}));
vi.mock("../components/Dialogs", () => ({
  Modal: (p: any) => [createNode("modal"), Object.assign(createNode("cancel"), { props: { run: p.onCancel } }), p.children],
  ConfirmDialog: (p: any) => {
    const n = createNode("confirm");
    n.props = { typeName: p.typeName, onConfirm: p.onConfirm, onCancel: p.onCancel };
    return n;
  },
}));
// Records what each chart is given.
vi.mock("../stats/charts", () => {
  const chart = (p: any) => {
    const seen: any = {};
    for (const k of Object.keys(p)) seen[k] = p[k];
    h.charts.set(p.label, seen);
    return null;
  };
  return { BarChart: chart, BarList: chart, LineChart: chart, ShareBar: chart };
});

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
const names = (root: Node) => rowsOf(root).map((r) => textOf(r.kids[0]!));
const current = (root: Node) => textOf(findAll(root, "tr").find((r) => r.props["aria-current"] === "true")?.kids[0] ?? createNode("none"));
const rowsOf = (root: Node) => findAll(findAll(root, "table")[0]!, "tbody").flatMap((b) => findAll(b, "tr"));
const button = (root: Node, text: string) => findAll(root, "button").find((b) => textOf(b).includes(text))!;

beforeEach(() => {
  vi.useFakeTimers();
  for (const f of [h.getUsers, h.getUserPage, h.getEvents, h.deleteEvents]) f.mockReset();
  h.selects.clear();
  h.charts.clear();
  h.getUsers.mockResolvedValue(usersAnswer());
  h.getUserPage.mockResolvedValue(pageAnswer());
  h.getEvents.mockResolvedValue(eventsAnswer([]));
  vi.stubGlobal("document", { querySelector: () => null, activeElement: null });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Users tab: keys and controls", () => {
  it("moves the cursor with the keys and opens the row clicked", async () => {
    const t = setup({ tab: "users" });
    await tick();
    const scrollIntoView = vi.fn();
    const root = findAll(t.root, "div").find((d) => d.props.id === "stats-root") as any;
    root.querySelector = () => ({ scrollIntoView });
    t.press("top");
    await tick();
    expect(current(t.root)).toBe(names(t.root)[0]);
    expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    for (const [key, at] of [["down", 1], ["bottom", 2], ["up", 1], ["pageDown", 2], ["pageUp", 0]] as const) {
      t.press(key);
      expect(current(t.root)).toBe(names(t.root)[at]);
    }
    const second = names(t.root)[1]!.replace(/chat$/, "");
    rowsOf(t.root)[1]!.props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "users", user: second }), { child: true });
    t.dispose();
  });

  it("leaves Enter to a focused button, and does nothing with no row", async () => {
    const t = setup({ tab: "users" });
    await tick();
    t.view().act({ action: "select" } as any, { key: "Enter", target: { closest: () => ({}) } } as any);
    expect(t.navigate).not.toHaveBeenCalled();
    t.view().filter!.set("zzz");
    t.press("select");
    t.press("down");
    expect(textOf(t.root)).toContain("No user matches the filter.");
    expect(t.navigate).not.toHaveBeenCalled();
    button(t.root, "filter: zzz").props.onClick();
    expect(names(t.root)).toHaveLength(3);
    t.dispose();
  });

  it("sorts by the column headers, the list on a phone and the keys, and keeps the order for the next visit", async () => {
    let t = setup({ tab: "users" });
    await tick();
    const head = (title: string) => findAll(t.root, "th").map((th) => findAll(th, "button")[0]!).find((b) => textOf(b).startsWith(title))!;
    const sorted = () => findAll(t.root, "th").filter((th) => th.props["aria-sort"] !== "none").map((th) => [textOf(th).replace(/ [▲▼]$/, ""), th.props["aria-sort"]]);
    const e = { preventDefault: vi.fn() };
    head("User").props.onMouseDown(e);
    expect(e.preventDefault).toHaveBeenCalled();
    head("User").props.onClick();
    expect(sorted()).toEqual([["User", "ascending"]]);
    t.dispose();
    t = setup({ tab: "users" });
    await tick();
    expect(names(t.root)).toEqual(["alice", "bob", "telegramchat"]);
    head("User").props.onClick();
    expect(sorted()).toEqual([["User", "descending"]]);
    t.press("statsSort", "S");
    expect(t.flash).toHaveBeenLastCalledWith("sorted by user, ascending");
    h.selects.get("Sort by").onChange("refused");
    expect(sorted()).toEqual([["Refused", "descending"]]);
    button(t.root, "▼").props.onClick();
    expect(sorted()).toEqual([["Refused", "ascending"]]);
    expect(h.selects.get("Sort by").options.map((o: any) => o.label)).toContain("Cost");
    for (const { value } of h.selects.get("Sort by").options) {
      h.selects.get("Sort by").onChange(value);
      expect(h.selects.get("Sort by").value).toBe(value);
    }
    h.selects.get("Sort by").onChange("lastSeen");
    t.dispose();
  });

  it("reads again on the timer and when the range changes, keeping only the latest answer", async () => {
    const t = setup({ tab: "users" });
    await tick();
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.getUsers).toHaveBeenLastCalledWith("7d", { background: true });
    let late!: (e: unknown) => void;
    h.getUsers.mockImplementationOnce(() => new Promise((_, r) => (late = r)));
    t.press("statsMonth");
    t.press("statsRefresh");
    await tick();
    late(new ApiError(500, "internal", "late failure"));
    await tick();
    expect(h.getUsers).toHaveBeenLastCalledWith("30d", { background: false });
    expect(textOf(t.root)).not.toContain("late failure");
    let lateOk!: (v: unknown) => void;
    h.getUsers.mockImplementationOnce(() => new Promise((r) => (lateOk = r)));
    t.press("statsWeek");
    t.dispose();
    lateOk(usersAnswer());
  });

  it("tags the kinds of account and notes when counting started", async () => {
    h.getUsers.mockResolvedValue(usersAnswer({ since: 150, users: [user({ name: "gone", kind: "deleted" }), user({ name: "x", kind: "other", cost: 1.5, turns: 0 })] }));
    const t = setup({ tab: "users" });
    await tick();
    expect(textOf(t.root)).toContain("deleted account");
    expect(textOf(t.root)).toContain("other");
    expect(textOf(t.root)).toContain("Counting per user started");
    expect(textOf(t.root)).toContain("2 users");
    t.dispose();
  });
});

describe("Refused tab: filters and records", () => {
  const input = (root: Node, label: string) => findAll(root, "input").find((i) => i.props["aria-label"] === label)!;

  it("applies a typed filter on change or Enter and puts the old value back on Escape", async () => {
    const t = setup({ tab: "refused" });
    await tick();
    expect(textOf(t.root)).toContain("Nothing was refused in this range.");
    input(t.root, "Filter by user").props.onChange({ currentTarget: { value: " bob " } });
    await tick();
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "refused", user: "bob" }), { replace: true });
    expect(textOf(t.root)).toContain("No record matches the filters in this range.");
    const key = (label: string, k: string, value: string) => {
      const e = { key: k, currentTarget: { value, blur: vi.fn() }, preventDefault: vi.fn(), stopPropagation: vi.fn() };
      input(t.root, label).props.onKeyDown(e);
      return e;
    };
    expect(key("Filter by cluster", "Enter", "prod").preventDefault).toHaveBeenCalled();
    const esc = key("Filter by user", "Escape", "typed");
    expect(esc.currentTarget.value).toBe("bob");
    expect(esc.currentTarget.blur).toHaveBeenCalled();
    expect(esc.stopPropagation).toHaveBeenCalled();
    expect(key("Filter by user", "a", "x").preventDefault).not.toHaveBeenCalled();
    input(t.root, "Filter by text").props.onChange({ currentTarget: { value: "pods" } });
    h.selects.get("Filter by type").onChange("lockout");
    h.selects.get("Filter by channel").onChange("web");
    await tick();
    expect(h.getEvents).toHaveBeenLastCalledWith(expect.objectContaining({ user: "bob", cluster: "prod", q: "pods", type: "lockout", channel: "web" }));
    expect(h.selects.get("Filter by type").value).toBe("lockout");
    expect(h.selects.get("Filter by type").options.map((o: any) => o.value)).not.toContain("ai_question");
    expect(h.selects.get("Filter by channel").value).toBe("web");
    const before = t.navigate.mock.calls.length;
    h.selects.get("Filter by channel").onChange("web");
    expect(t.navigate.mock.calls.length).toBe(before);
    h.selects.get("Filter by channel").onChange("");
    button(t.root, "clear filters").props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "refused" }), { replace: true });
    t.dispose();
  });

  it("searches once the typing stops and clears the search with Escape", async () => {
    const t = setup({ tab: "refused" });
    await tick();
    t.view().filter!.set("ro");
    t.view().filter!.set("role");
    expect(t.navigate).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(400);
    expect(t.navigate).toHaveBeenCalledTimes(1);
    expect(t.view().filter!.value()).toBe("role");
    t.press("escape");
    expect(t.back).not.toHaveBeenCalled();
    await tick();
    expect(h.getEvents.mock.lastCall![0].q).toBe("");
    t.dispose();
  });

  it("walks the records with the keys, opens one with all its fields and closes it", async () => {
    const full = event({ id: "0", sender: "@a", cluster: "c", namespace: "ns", resource: "pods", name: "p", verb: "get", count: 3, model: "m", tokensIn: 5, tokensOut: 6, ms: 1500, outcome: "ok", hash: "abc", earlier: true });
    h.getEvents.mockResolvedValueOnce(eventsAnswer([full, ...Array.from({ length: 11 }, (_, i) => event({ id: String(i + 1), t: 900 - i, channel: "", ip: "", reason: "" }))], { more: true }));
    const t = setup({ tab: "refused" });
    await tick();
    const bodies = () => findAll(findAll(t.root, "table")[0]!, "tbody");
    const at = () => bodies().findIndex((b) => b.props["aria-current"] === "true");
    const root = findAll(t.root, "div").find((d) => d.props.id === "stats-root") as any;
    root.querySelector = () => null;
    root.focus = vi.fn();
    for (const [key, i] of [["down", 1], ["up", 0], ["pageDown", 10], ["pageUp", 0]] as const) {
      t.press(key);
      expect(at()).toBe(i);
    }
    expect(textOf(t.root)).toContain("x3");
    expect(textOf(t.root)).toContain("c/ns get pods/p");
    bodies()[0]!.props.onClick();
    const dl = textOf(findAll(t.root, "dl")[0]!);
    for (const part of ["a deleted account of this name", "chat sender@a", "tokens in / out5 / 6", "count3", "hashabc"]) expect(dl).toContain(part);
    button(t.root, "&lt;Close&gt;").props.onClick();
    await tick();
    expect(findAll(t.root, "dl")).toHaveLength(0);
    expect(root.focus).toHaveBeenCalled();
    bodies()[1]!.props.onClick();
    findAll(t.root, "cancel")[0]!.props.run();
    expect(findAll(t.root, "dl")).toHaveLength(0);
    t.view().act({ action: "select" } as any, { key: "Enter", target: { closest: () => ({}) } } as any);
    expect(findAll(t.root, "dl")).toHaveLength(0);
    h.getEvents.mockResolvedValue(eventsAnswer([event({ id: "old", t: 1 })]));
    t.press("bottom");
    t.press("down");
    await tick();
    expect(bodies().length).toBe(13);
    t.press("top");
    expect(at()).toBe(0);
    t.press("statsNothing");
    t.dispose();
  });

  it("reads up to five pages when most records are questions, and keeps the rows when a later page fails", async () => {
    let n = 100;
    h.getEvents.mockImplementation(async () => eventsAnswer([event({ id: String(n), t: n--, type: "ai_question" })], { more: true }));
    const t = setup({ tab: "refused" });
    await tick();
    expect(h.getEvents).toHaveBeenCalledTimes(5);
    expect(button(t.root, "Load more").props.disabled).toBe(false);
    h.getEvents.mockReset();
    h.getEvents.mockRejectedValue(new ApiError(500, "internal", "page failed"));
    button(t.root, "Load more").props.onClick();
    await tick();
    expect(textOf(t.root)).toContain("page failed");
    expect(button(t.root, "Load more")).toBeDefined();
    let late!: (v: unknown) => void;
    let lateFail!: (e: unknown) => void;
    h.getEvents.mockImplementationOnce(() => new Promise((r) => (late = r))).mockImplementationOnce(() => new Promise((_, r) => (lateFail = r))).mockResolvedValue(eventsAnswer([]));
    t.press("statsRefresh");
    t.press("statsRefresh");
    t.press("statsRefresh");
    await tick();
    late(eventsAnswer([event({ reason: "stale page" })]));
    lateFail(new Error("stale failure"));
    await tick();
    expect(textOf(t.root)).not.toContain("stale");
    t.dispose();
  });
});

describe("Refused and the timeline: notes, older records and one record", () => {
  it("links a super admin to the question log setting and notes missing records", async () => {
    h.getEvents.mockResolvedValue(eventsAnswer([event({})], { stale: true }));
    const t = setup({ tab: "refused" });
    await tick();
    button(t.root, "Change it in Admin").props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith(adminRoute("ai"));
    expect(textOf(t.root)).toMatch(/could not be written|missing/i);
    t.dispose();
  });

  it("marks records of a deleted account in a timeline, loads older ones and opens one", async () => {
    h.getEvents.mockResolvedValueOnce(eventsAnswer(Array.from({ length: 10 }, (_, i) => event({ id: String(i), t: 900 - i, earlier: i === 0 })), { more: true }));
    const t = setup({ tab: "users", user: "alice" });
    await tick();
    expect(textOf(t.root)).toContain("deleted account");
    h.getEvents.mockResolvedValueOnce(eventsAnswer([event({ id: "old", t: 1, reason: "an old one" })]));
    button(t.root, "Load more").props.onClick();
    await tick();
    expect(textOf(t.root)).toContain("an old one");
    expect(button(t.root, "Load more")).toBeUndefined();
    const bodies = findAll(t.root, "tbody");
    bodies.at(-1)!.props.onClick();
    expect(textOf(findAll(t.root, "dl").at(-1)!)).toContain("an old one");
    findAll(t.root, "cancel")[0]!.props.run();
    expect(findAll(t.root, "cancel")).toHaveLength(0);
    t.dispose();
  });
});

describe("page of a user: numbers and failures", () => {
  it("draws each chart from the points and rows of the answer", async () => {
    const point = { t: 100, questions: 4, turns: 4, tokensIn: 7, tokensOut: 8, useSeconds: 120 };
    h.getUserPage.mockResolvedValue(
      pageAnswer(
        {
          points: [point],
          outcomes: { done: 2 },
          proposals: { done: 1 },
          models: [{ name: "m1", tokensIn: 1, tokensOut: 2, questions: 1, cost: 0.5 }, { name: "m2" }],
          tools: [{ name: "get_pods", count: 3 }],
          actions: [{ name: "scale", count: 1 }],
          refused: [{ name: "forbidden", count: 2 }, { name: "nope", count: 1 }],
          security: [{ name: "lockout", count: 1 }],
          signIns: { ok: 0, failed: 2 },
        },
        { kind: "deleted", errorRate: 0.5, cost: 2, refused: 1, lastIp: "", groups: [], flags: ["user_overreach"] },
      ),
    );
    const t = setup({ tab: "users", user: "alice" });
    await tick();
    expect(h.charts.get("Tokens").series.map((s: any) => s.values)).toEqual([[7], [8]]);
    expect(h.charts.get("Tokens").times).toEqual([100]);
    expect(h.charts.get("Questions").series[0].values).toEqual([4]);
    expect(h.charts.get("Use").series[0].values).toEqual([2]);
    expect([h.charts.get("Use").fmt(0), h.charts.get("Use").fmt(2)]).toEqual(["0", expect.stringContaining("2")]);
    expect(h.charts.get("Models").rows.map((r: any) => r.sub)).toEqual([expect.stringContaining("1 q · "), "0 q"]);
    expect(h.charts.get("Tool calls").rows).toEqual([{ name: "get_pods", value: 3, text: "3" }]);
    expect(h.charts.get("Refusals").rows.map((r: any) => r.name)).toContain("nope");
    expect(h.charts.get("Security events").rows).toHaveLength(1);
    expect(h.charts.get("Outcomes").parts.some((p: any) => p.value === 2)).toBe(true);
    expect(h.charts.get("Proposals").parts.some((p: any) => p.value === 1)).toBe(true);
    expect(textOf(t.root)).toContain("deleted account");
    t.dispose();
  });

  it("keeps the confirmation closed on cancel and says when deleting fails", async () => {
    h.deleteEvents.mockRejectedValue(new ApiError(403, "forbidden", "not yours"));
    const t = setup({ tab: "users", user: "alice" });
    await tick();
    button(t.root, "Delete records").props.onClick();
    findAll(t.root, "confirm")[0]!.props.onCancel();
    expect(findAll(t.root, "confirm")).toHaveLength(0);
    button(t.root, "Delete records").props.onClick();
    findAll(t.root, "confirm")[0]!.props.onConfirm();
    await tick();
    expect(t.flash).toHaveBeenLastCalledWith("cannot delete the records: 403 not yours", "err");
    button(t.root, "← Users").props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith(statsRoute({ tab: "users" }), { replace: true });
    t.dispose();
  });

  it("shows why the page or the timeline cannot be read, and ignores answers that come too late", async () => {
    h.getUserPage.mockRejectedValue(new ApiError(500, "internal", "no page"));
    h.getEvents.mockRejectedValue(new ApiError(500, "internal", "no records"));
    const t = setup({ tab: "users", user: "alice" });
    await tick();
    expect(textOf(t.root)).toContain("500 no page");
    expect(textOf(t.root)).toContain("500 no records");
    let late!: (v: unknown) => void;
    let lateFail!: (e: unknown) => void;
    h.getUserPage.mockReset();
    h.getUserPage.mockImplementationOnce(() => new Promise((r) => (late = r))).mockImplementationOnce(() => new Promise((_, r) => (lateFail = r))).mockResolvedValue(pageAnswer());
    h.getEvents.mockResolvedValue(eventsAnswer([], { available: false }));
    t.press("statsMonth");
    t.press("statsWeek");
    t.press("statsRefresh");
    await tick();
    late(pageAnswer({}, { role: "stale" }));
    lateFail(new ApiError(500, "internal", "stale failure"));
    await tick();
    expect(textOf(t.root)).not.toContain("stale");
    expect(textOf(t.root)).toContain("The records need a newer k9w chart");
    expect(textOf(t.root)).toContain("No record about this user in this range.");
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.getUserPage).toHaveBeenLastCalledWith("alice", "7d", { background: true });
    t.dispose();
  });
});

describe("statistics answers from an unexpected server", () => {
  it("read as an empty, refused-only log", () => {
    for (const raw of [null, "nope"]) expect(normalizeEvents(raw)).toMatchObject({ available: true, questionLog: "refused", events: [], more: false });
    expect(normalizeEvents({ questionLog: "all" }).questionLog).toBe("all");
    expect(normalizeEvents({ questionLog: "off" }).questionLog).toBe("off");
  });

  it("keeps the hourly step of a short range", () => {
    expect(pageAnswer({ step: "hour" }).step).toBe("hour");
  });
});

describe("a user page with little to say", () => {
  const facts = (root: Node) => textOf(findAll(root, "dl").find((d) => d.props.id === "stats-facts")!);
  const load = async (over: object, u: object) => {
    h.getUserPage.mockResolvedValue({ ...pageAnswer(), user: { ...pageAnswer().user, ...u }, ...over });
    const t = setup({ tab: "users", user: "alice" });
    await tick();
    return t;
  };

  it("marks chat and other users, shows dashes for what is unknown", async () => {
    const chat = await load({}, { kind: "chat", role: "", groups: [], lastIp: "", turns: 0 });
    expect(textOf(chat.root)).toContain("chat");
    expect(facts(chat.root)).toContain("Role-Groups-State-");
    expect(facts(chat.root)).toContain("Last IP-");
    chat.dispose();
    const other = await load({}, { kind: "other" });
    expect(textOf(findAll(other.root, "span").find((s) => s.props.class === "st-tag")!)).toBe("other");
    other.dispose();
  });

  it("says a disabled account is disabled", async () => {
    const t = await load({}, { disabled: true, turns: 100, errorRate: 0.05 });
    expect(facts(t.root)).toContain("Statedisabled");
    expect(textOf(t.root)).toContain("5%");
    t.dispose();
  });

  it("opens the audit log for the user before the page has loaded, and works without a history stack", () => {
    h.getUserPage.mockImplementation(() => new Promise(() => {}));
    const t = setup({ tab: "users", user: "alice" });
    button(t.root, "Audit log").props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ name: "audit" }));
    t.dispose();
  });
});
