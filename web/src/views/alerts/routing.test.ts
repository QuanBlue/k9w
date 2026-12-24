// Edge cases of the routing form <-> YAML conversion, the routing draft, every editor of the
// Routing section, and the calls of the Alertmanager routes.
import { createRoot } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, render, textOf, type Node } from "../../test/renderer";
import * as am from "./amApi";
import { fromV2Matcher, matcherMatches, parseMatcher, parseMatchers } from "./matchers";
import { durationError, emptyForm, emptyReceiver, formProblems, formToBindings, formToYaml, parseConfig, pruneBindings } from "./routing";
import { RoutingSection, renameReceiverIn } from "./RoutingSection";
import { createRoutingStore, sameBindings } from "./routingStore";
import { buildSilence, matchersForAlert } from "./silence";

const h = vi.hoisted(() => ({
  config: null as unknown,
  getGate: null as Promise<void> | null,
  gets: 0,
  puts: [] as { yaml: string; bindings: unknown }[],
  putResult: undefined as unknown,
  putError: null as unknown,
  putGate: null as Promise<void> | null,
  testResult: null as unknown,
  testError: null as unknown,
  testGate: null as Promise<void> | null,
  requests: [] as [string, unknown][],
}));

vi.mock("../../components/Select", async (orig) => {
  const real = await orig<typeof import("../../components/Select")>();
  const r = await import("../../test/renderer");
  return {
    ...real,
    Select: (p: Record<string, unknown>) => {
      const el = r.createElement("select");
      r.spread(el, p, true);
      return el;
    },
  };
});
vi.mock("../../auth/stepup", () => ({ withStepUp: (f: () => unknown) => f() }));
vi.mock("../../api", async (orig) => {
  const real = await orig<typeof import("../../api")>();
  return {
    ...real,
    request: async (url: string, o: { method?: string; body?: unknown }) => {
      h.requests.push([`${o.method ?? "GET"} ${url}`, o.body]);
      if (url.endsWith("/config") && !o.method) {
        h.gets++;
        if (h.getGate) await h.getGate;
        if (h.config instanceof Error) throw h.config;
        return structuredClone(h.config);
      }
      if (url.endsWith("/config")) {
        if (h.putGate) await h.putGate;
        if (h.putError) throw h.putError;
        h.puts.push(structuredClone(o.body) as { yaml: string; bindings: unknown });
        return h.putResult;
      }
      if (url.endsWith("/config/test")) {
        if (h.testGate) await h.testGate;
        if (h.testError) throw h.testError;
        return h.testResult;
      }
      return {};
    },
  };
});

const YAML = `route:
  receiver: team
  routes:
    - receiver: pager
      matchers: ['severity="critical"']
receivers:
  - name: team
  - name: pager
    webhook_configs:
      - url: https://hooks.example.com/x
inhibit_rules:
  - source_matchers: ['severity="critical"']
    target_matchers: ['severity="warning"']
    equal: [namespace]
time_intervals:
  - name: nights
    time_intervals:
      - times:
          - start_time: "22:00"
            end_time: "06:00"
`;
const config = (over: Record<string, unknown> = {}) => ({ yaml: YAML, bindings: {}, source: "stored", ...over });

let dispose = () => {};
const tick = async () => {
  for (let i = 0; i < 15; i++) await Promise.resolve();
};
const gate = () => {
  let open!: () => void;
  const p = new Promise<void>((r) => (open = r));
  return { p, open };
};
const walk = (n: Node, pred: (x: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => walk(k, pred))];
const byProp = (root: Node, key: string, val?: unknown) => walk(root, (n) => (val === undefined ? key in n.props : n.props[key] === val));
const one = (root: Node, key: string, val?: unknown) => {
  const got = byProp(root, key, val);
  expect(got.length, `${key}=${String(val)}`).toBeGreaterThan(0);
  return got[0]!;
};
const plain = (n: Node) => textOf(n).replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">");
const buttons = (root: Node, text: string) => walk(root, (n) => n.tag === "button" && plain(n).trim() === text);
const ev = (value = "", over: Record<string, unknown> = {}) => ({ preventDefault: vi.fn(), stopPropagation: vi.fn(), currentTarget: { value, checked: false, blur: vi.fn(), files: undefined as unknown }, ...over });
const fire = (n: Node, name: string, e: unknown = ev()) => (n.props[name] as (x: unknown) => unknown)(e);
const click = (n: Node) => fire(n, "onClick");
const type = (n: Node, v: string) => fire(n, "onInput", ev(v));
const check = (n: Node, checked: boolean) => fire(n, "onChange", { currentTarget: { checked } });
const pick = (n: Node, v: string) => (n.props.onChange as (x: string) => void)(v);

function storeOf() {
  const flash = vi.fn();
  let store!: ReturnType<typeof createRoutingStore>;
  const d = createRoot((x) => {
    store = createRoutingStore(() => "prod", flash);
    return x;
  });
  dispose = d;
  return { store, flash };
}

async function mountSection(cfg: unknown = config(), channels: unknown[] = []) {
  h.config = cfg;
  const s = storeOfSection(channels);
  await tick();
  return s;
}
function storeOfSection(channels: unknown[]) {
  const flash = vi.fn();
  const root = createNode("root");
  let store!: ReturnType<typeof createRoutingStore>;
  dispose = render(() => {
    store = createRoutingStore(() => "prod", flash);
    return createComponent(RoutingSection as never, { cluster: "prod", store: { flash, savedChannels: () => channels }, routing: store } as never);
  }, root);
  const at = (label: string) => one(root, "aria-label", label);
  const press = (text: string, i = 0) => click(buttons(root, text)[i]!);
  return { root, store, flash, at, press };
}

beforeEach(() => {
  h.config = config();
  h.getGate = h.putGate = h.testGate = null;
  h.gets = 0;
  h.puts.length = 0;
  h.requests.length = 0;
  h.putResult = undefined;
  h.putError = null;
  h.testResult = { routes: [], silencedBy: [], inhibitedBy: [] };
  h.testError = null;
  vi.stubGlobal("window", { addEventListener: vi.fn(), removeEventListener: vi.fn(), innerHeight: 800, innerWidth: 1200 });
  vi.stubGlobal("document", { activeElement: null, querySelector: () => null, querySelectorAll: () => [], getElementById: () => null, addEventListener: vi.fn(), removeEventListener: vi.fn() });
});
afterEach(() => {
  dispose();
  dispose = () => {};
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Alertmanager routes", () => {
  it("builds the URL, method and body of each call, with the names encoded", async () => {
    await am.getReceiverStatus("a b");
    await am.listAmTokens("c");
    await am.createAmToken("c", "read", "n");
    await am.rotateAmToken("c", "t1");
    await am.revokeAmToken("c", "t/1");
    await am.getAmHistory("c", { limit: 5, before: "x y" });
    await am.getAmHistory("c");
    await am.listV2Alerts("c");
    await am.listV2AlertGroups("c");
    await am.listV2Silences("c");
    await am.expireV2Silence("c", "s/1");
    await am.postV2Silence("c", { matchers: [], startsAt: "", endsAt: "", createdBy: "", comment: "" });
    await am.testAmConfig("c", { a: "1" });
    expect(h.requests.map((r) => r[0])).toEqual([
      "GET /api/admin/clusters/a%20b/alerts/receiver",
      "GET /api/admin/clusters/c/alerts/tokens",
      "POST /api/admin/clusters/c/alerts/tokens",
      "POST /api/admin/clusters/c/alerts/tokens",
      "DELETE /api/admin/clusters/c/alerts/tokens/t%2F1",
      "GET /api/admin/clusters/c/alerts/history?limit=5&before=x+y",
      "GET /api/admin/clusters/c/alerts/history",
      "GET /alertmanager/c/api/v2/alerts",
      "GET /alertmanager/c/api/v2/alerts/groups",
      "GET /alertmanager/c/api/v2/silences",
      "DELETE /alertmanager/c/api/v2/silence/s%2F1",
      "POST /alertmanager/c/api/v2/silences",
      "POST /api/admin/clusters/c/alerts/config/test",
    ]);
    expect(h.requests[2]![1]).toEqual({ kind: "read", name: "n" });
    expect(h.requests[3]![1]).toEqual({ rotate: "t1" });
    expect(h.requests.at(-1)![1]).toEqual({ labels: { a: "1" } });
  });

  it("reads the line of a config error from either shape and ignores a line that is none", () => {
    const err = (detail: unknown) => new ApiError(400, "400", "bad", undefined, detail as never);
    expect(am.configErrorOf(err({ error: { line: 3 } }))).toEqual({ code: "400", message: "bad", line: 3 });
    expect(am.configErrorOf(err(undefined))).toEqual({ code: "400", message: "bad" });
    expect(am.configErrorOf(err({ line: 0 }))).toEqual({ code: "400", message: "bad" });
    expect(am.configErrorOf("plain")).toEqual({ message: "plain" });
  });
});

describe("matchers and silences", () => {
  it("handles escapes, newlines and bad regular expressions", () => {
    expect(parseMatcher('a="x\\ny\\\\z"')).toEqual({ name: "a", op: "=", value: "x\ny\\z" });
    expect(parseMatchers('a="1\\",2"\n\nb=2,')).toEqual([
      { name: "a", op: "=", value: '1",2' },
      { name: "b", op: "=", value: "2" },
    ]);
    expect(parseMatchers('a="x\\')).not.toBeNull();
    expect(matcherMatches({ name: "a", op: "=~", value: "(" }, { a: "(" })).toBe(false);
    expect(matcherMatches({ name: "a", op: "!~", value: "(" }, {})).toBe(true);
    expect(matcherMatches({ name: "a", op: "!~", value: "x" }, { a: "x" })).toBe(false);
    expect(matcherMatches({ name: "a", op: "!~", value: "x" }, {})).toBe(true);
  });

  it("makes a matcher for every label, empty values included", () => {
    expect(matchersForAlert({ b: undefined as never })).toEqual([{ name: "b", op: "=", value: "" }]);
  });
});

describe("routing form conversion", () => {
  it("tolerates entries of the wrong type and keeps what it does not know", () => {
    const p = parseConfig(
      [
        "route:",
        "  receiver: null",
        "  matchers: ['not a matcher']",
        "  routes: [3]",
        "receivers:",
        "  - 5",
        "  - name: h",
        "    webhook_configs: [7, {url: u, max_alerts: 2, send_resolved: false}]",
        "inhibit_rules:",
        "  - 1",
        "  - {source_match: {a: b}, target_match_re: {c: null}, custom: 1}",
        "time_intervals:",
        "  - 2",
        "  - name: x",
        "    time_intervals: [4, {times: ['1-2'], location: Asia/Tokyo}]",
        "mute_time_intervals:",
        "  - name: old",
      ].join("\n"),
      { h: { channels: ["c"] } },
    );
    if (!p.ok) throw new Error(p.error);
    const f = p.form;
    expect(f.route.receiver).toBe("");
    expect(f.route.matchers).toEqual([{ name: "not a matcher", op: "=", value: "" }]);
    expect(f.route.routes).toHaveLength(1);
    expect(f.receivers[1]!.webhooks).toEqual([{ url: "" }, { url: "u", extra: { max_alerts: 2 } }]);
    expect(f.receivers[1]!.sendResolved).toBe(false);
    expect(f.inhibit[1]).toMatchObject({ sourceMatchers: [{ name: "a", op: "=", value: "b" }], targetMatchers: [{ name: "c", op: "=~", value: "" }], extra: { custom: 1 } });
    expect(f.timeIntervals.map((t) => t.name)).toEqual(["", "x", "old"]);
    expect(f.timeIntervals[1]!.entries[1]).toMatchObject({ times: "1-2", location: "Asia/Tokyo" });
    const y = formToYaml(f);
    expect(y).toContain("max_alerts: 2");
    expect(y).toContain("custom: 1");
    expect(y).toContain("location: Asia/Tokyo");
  });

  it("writes every timer, interval field and flag of a route", () => {
    const f = emptyForm();
    f.route = { ...f.route, receiver: "a", groupWait: "1s", groupInterval: "2s", repeatInterval: "3s", continue: true, muteTimeIntervals: ["n"], activeTimeIntervals: ["n"], extra: { note: 1 } };
    f.route.routes.push({ ...emptyForm().route, continue: true });
    f.receivers.push(emptyReceiver("a"));
    f.inhibit.push({ sourceMatchers: [], targetMatchers: [], equal: [] });
    f.timeIntervals.push({ name: "n", entries: [{ times: "09:00, 10:00-11:00", weekdays: "monday", daysOfMonth: "1", months: "may", years: "2026", location: " UTC " }] });
    const y = formToYaml(f);
    for (const s of ["group_interval: 2s", "repeat_interval: 3s", "mute_time_intervals", "active_time_intervals", "days_of_month", "months:", "years:", "location: UTC", 'end_time: ""', "note: 1"]) expect(y).toContain(s);
    expect(y.match(/continue: true/g)).toHaveLength(1);
  });

  it("reports parse errors with what YAML says", () => {
    const bad = parseConfig("a: 1\na: 2");
    expect(bad.ok).toBe(false);
    expect(parseConfig("~")).toMatchObject({ ok: true });
    expect(pruneBindings("x: [", { a: { channels: [] } })).toEqual({ a: { channels: [] } });
  });

  it("binds only receivers with a name and something of their own", () => {
    const f = emptyForm();
    f.receivers.push({ ...emptyReceiver(""), channels: ["x"] }, emptyReceiver("plain"), { ...emptyReceiver("t"), text: "body" }, { ...emptyReceiver("u"), title: "head" });
    expect(formToBindings(f)).toEqual({ t: { channels: [], template: { text: "body" } }, u: { channels: [], template: { title: "head" } } });
  });

  it("finds every kind of problem", () => {
    const f = emptyForm();
    f.receivers.push(emptyReceiver(" "));
    f.route.groupBy = ["...", "bad-name"];
    f.route.repeatInterval = "often";
    f.inhibit.push({ sourceMatchers: [{ name: "", op: "=", value: "" }], targetMatchers: [], equal: [] });
    f.timeIntervals.push({ name: " ", entries: [] });
    const p = formProblems(f).join("\n");
    for (const s of ["A receiver has no name.", "needs a receiver", "bad-name", "repeat_interval", "inhibit rule 1", "A time interval has no name."]) expect(p).toContain(s);
    expect(durationError("", "x")).toBe("");
    expect(durationError("1h30m", "x")).toBe("");
  });

  it("compares bindings regardless of key order and renames nested routes", () => {
    expect(sameBindings({ a: { channels: [] }, b: { channels: ["1"] } }, { b: { channels: ["1"] }, a: { channels: [] } })).toBe(true);
    const f = emptyForm();
    f.route.routes.push({ ...emptyForm().route, receiver: "x", routes: [{ ...emptyForm().route, receiver: "x" }] });
    renameReceiverIn(f.route, "x", "y");
    expect([f.route.routes[0]!.receiver, f.route.routes[0]!.routes[0]!.receiver]).toEqual(["y", "y"]);
  });
});

describe("routing draft", () => {
  it("is empty and clean before anything is read, and ignores edits of a broken YAML", () => {
    const { store } = storeOf();
    expect(store.dirty()).toBe(false);
    expect(store.yamlText()).toBe("");
    expect(store.bindings()).toEqual({});
    expect(store.form()).toEqual(emptyForm());
    expect(store.wholeLocked()).toBe(false);
    store.editYaml("x: [");
    store.editForm((f) => void (f.route.receiver = "a"));
    expect(store.parseError()).not.toBeNull();
    expect(store.form()).toEqual(emptyForm());
  });

  it("reads once, again on demand, and tolerates a server answer without yaml or bindings", async () => {
    h.config = { source: "default" };
    const { store } = storeOf();
    const g = gate();
    h.getGate = g.p;
    const a = store.load();
    void store.load();
    g.open();
    await a;
    await store.load();
    expect(h.gets).toBe(1);
    expect(store.saved()).toMatchObject({ yaml: "", bindings: {} });
    await store.load(true);
    expect(h.gets).toBe(2);
    expect(store.switchMode("form")).toBe(true);
    expect(store.switchMode("yaml")).toBe(true);
    expect(store.switchMode("yaml")).toBe(true);
  });

  it("drops the answer of a read that arrives after it is disposed", async () => {
    for (const answer of [config(), new ApiError(500, "500", "late")]) {
      h.config = answer;
      const { store } = storeOf();
      const p = store.load();
      store.dispose();
      await p;
      expect(store.state()).toBe("loading");
      expect(store.saved()).toBeNull();
    }
  });

  it("saves only a dirty draft, one at a time, and takes the server's answer", async () => {
    const { store } = storeOf();
    await store.load();
    expect(await store.save()).toBeNull();
    expect(h.puts).toHaveLength(0);
    store.editForm((f) => void (f.route.groupWait = "1m"));
    h.putResult = { yaml: "route:\n  receiver: team\nreceivers:\n  - name: team\n", source: "stored" };
    const g = gate();
    h.putGate = g.p;
    const first = store.save();
    await tick();
    expect(store.saving()).toBe(true);
    expect(await store.save()).toBeNull();
    g.open();
    expect(await first).toBeNull();
    expect(h.puts).toHaveLength(1);
    expect(store.saved()!.yaml).toBe("route:\n  receiver: team\nreceivers:\n  - name: team\n");
  });

  it("is dirty when only the bindings of the YAML draft differ", async () => {
    h.config = config({ bindings: { gone: { channels: ["c"] } } });
    const { store } = storeOf();
    await store.load();
    store.switchMode("yaml");
    store.editYaml(YAML);
    expect(store.dirty()).toBe(false);
    store.importYaml(YAML);
    expect(store.dirty()).toBe(true);
  });

  it("keeps a draft that was saved when the dialog closed meanwhile, and reports errors without a line", async () => {
    const { store } = storeOf();
    await store.load();
    store.editForm((f) => void (f.route.groupWait = "1m"));
    h.putError = new Error("no line here");
    expect(await store.save()).toBe("routing: no line here");
    h.putError = null;
    const g = gate();
    h.putGate = g.p;
    const p = store.save();
    store.dispose();
    g.open();
    expect(await p).toBeNull();
    expect(store.saved()!.yaml).toBe(YAML);
  });

  it("wants a label to test, and says why a test failed", async () => {
    const { store, flash } = storeOf();
    store.setTestLabels([{ key: " ", value: "x" }]);
    await store.runTest();
    expect(flash).toHaveBeenLastCalledWith("add at least one label to test", "warn");
    store.setTestLabels([{ key: " a ", value: "1" }]);
    h.testError = new ApiError(404, "404", "x");
    await store.runTest();
    expect(flash).toHaveBeenLastCalledWith("testing labels is not available on this server", "err");
    h.testError = new ApiError(500, "500", "boom");
    await store.runTest();
    expect(flash).toHaveBeenLastCalledWith("test failed: 500 boom", "err");
    expect(store.testResult()).toBeNull();
    expect(store.testing()).toBe(false);
    h.testError = null;
    const g = gate();
    h.testGate = g.p;
    const p = store.runTest();
    store.dispose();
    g.open();
    await p;
    expect(store.testing()).toBe(true);
  });
});

describe("routing editors", () => {
  const channels = [
    { id: "c1", type: "mattermost", name: "", enabled: false },
    { id: "c2", type: "telegram", name: "", enabled: true },
    { id: "", type: "telegram", name: "unsaved", enabled: true },
  ];

  it("offers the saved channels with their state", async () => {
    const s = await mountSection(config(), channels);
    const boxes = one(s.root, "aria-label", "Channels of team");
    expect(plain(boxes)).toBe("Mattermost-compatible (off)Telegram");
    check(byProp(boxes, "type", "checkbox")[1]!, true);
    expect(s.store.bindings()).toEqual({ team: { channels: ["c2"] } });
  });

  it("renames a receiver together with the routes that name it, and edits its webhooks and template", async () => {
    const s = await mountSection();
    type(s.at("Receiver 2 name"), "oncall");
    expect(s.store.form().route.routes[0]!.receiver).toBe("oncall");
    check(walk(one(s.root, "data-receiver", "oncall"), (n) => n.props.type === "checkbox")[0]!, false);
    type(s.at("Webhook URL 1 of oncall"), "https://b.example.com");
    type(s.at("Template title of oncall"), "T");
    type(s.at("Template text of oncall"), "B");
    fire(s.at("Template text of oncall"), "onKeyDown", ev("", { key: "a" }));
    const esc = ev("", { key: "Escape" });
    fire(s.at("Template text of oncall"), "onKeyDown", esc);
    expect(esc.currentTarget.blur).toHaveBeenCalled();
    expect(s.store.yamlText()).toContain("send_resolved: false");
    expect(s.store.bindings().oncall).toEqual({ channels: [], template: { title: "T", text: "B" } });
    s.press("<Add webhook>", 1);
    expect(s.store.form().receivers[1]!.webhooks).toHaveLength(2);
    click(s.at("Remove webhook 2"));
    expect(s.store.form().receivers[1]!.webhooks).toHaveLength(1);
    click(s.at("Remove receiver oncall"));
    expect(s.store.form().receivers.map((r) => r.name)).toEqual(["team"]);
    expect(plain(s.root)).toContain('receiver "oncall" does not exist');
    const options = (s.at("root route").kids.length, walk(s.at("route 1"), (n) => n.tag === "select" && String(n.props.id).startsWith("am-rcv"))[0]!.props.options) as { label: string }[];
    expect(options.map((o) => o.label)).toContain("oncall (missing)");
  });

  it("starts with a receiver called default, and labels a nameless one", async () => {
    const s = await mountSection(config({ yaml: "" }));
    s.press("<Add receiver>");
    s.press("<Add receiver>");
    expect(s.store.form().receivers.map((r) => r.name)).toEqual(["default", ""]);
    s.press("<Add webhook>", 1);
    expect(s.at("Webhook URL 1 of receiver")).toBeTruthy();
    expect(s.at("Channels of receiver")).toBeTruthy();
    expect(s.at("Template title of receiver")).toBeTruthy();
    expect(s.at("Template text of receiver")).toBeTruthy();
    click(s.at("Remove receiver 2"));
    expect(s.store.form().receivers).toHaveLength(1);
  });

  it("edits the route tree: matchers, receiver, continue, grouping, timers and intervals", async () => {
    const s = await mountSection();
    const route = () => s.store.form().route.routes[0]!;
    const node = () => s.at("route 1");
    type(s.at("route 1 matchers: value 1"), "info");
    const selectIn = () => walk(node(), (n) => n.tag === "select" && String(n.props.id).startsWith("am-rcv"))[0]!;
    pick(selectIn(), "team");
    check(walk(node(), (n) => n.props.type === "checkbox")[0]!, true);
    const add = walk(node(), (n) => n.props["aria-label"] === "Add to route 1 group by")[0]!;
    type(add, "pod");
    fire(add, "onBlur");
    type(s.at("route 1 group_wait"), " 10s ");
    type(s.at("route 1 group_interval"), "1m");
    type(s.at("route 1 repeat_interval"), "1h");
    const mute = () => byProp(one(s.root, "aria-label", "route 1 mute time intervals"), "type", "checkbox")[0]!;
    check(mute(), true);
    check(byProp(s.at("route 1 active time intervals"), "type", "checkbox")[0]!, true);
    expect(route()).toMatchObject({ receiver: "team", continue: true, groupBy: ["pod"], groupWait: "10s", groupInterval: "1m", repeatInterval: "1h", muteTimeIntervals: ["nights"], activeTimeIntervals: ["nights"] });
    expect(route().matchers[0]!.value).toBe("info");

    // a nested sub-route, then removing both
    s.press("<Add sub-route>", 0);
    expect(s.at("route 1.1")).toBeTruthy();
    click(s.at("Remove route 1.1"));
    expect(route().routes).toHaveLength(0);
    s.press("<Add sub-route>", 1);
    expect(s.store.form().route.routes).toHaveLength(2);

    // renaming the interval follows into every route
    type(s.at("Time interval 1 name"), "evenings");
    expect(route()).toMatchObject({ muteTimeIntervals: ["evenings"], activeTimeIntervals: ["evenings"] });
    click(s.at("Remove route 2"));
    click(s.at("Remove route 1"));
    expect(s.store.form().route.routes).toHaveLength(0);
  });

  it("edits inhibit rules", async () => {
    const s = await mountSection();
    type(s.at("Inhibit rule 1 source: value 1"), "page");
    type(s.at("Inhibit rule 1 target: value 1"), "info");
    const equal = s.at("Add to Inhibit rule 1 equal");
    type(equal, "pod");
    fire(equal, "onBlur");
    expect(s.store.form().inhibit[0]).toMatchObject({ equal: ["namespace", "pod"], sourceMatchers: [{ value: "page" }], targetMatchers: [{ value: "info" }] });
    s.press("<Add inhibit rule>");
    expect(s.store.form().inhibit).toHaveLength(2);
    s.press("<Remove rule>", 0);
    expect(s.store.form().inhibit).toHaveLength(1);
  });

  it("edits time intervals and their entries", async () => {
    const s = await mountSection();
    s.press("<Add times>");
    type(s.at("nights entry 2 weekdays"), "friday");
    type(s.at("nights entry 2 location"), "UTC");
    expect(s.store.form().timeIntervals[0]!.entries[1]).toMatchObject({ weekdays: "friday", location: "UTC" });
    click(s.at("Remove entry 2"));
    expect(s.store.form().timeIntervals[0]!.entries).toHaveLength(1);
    s.press("<Add time interval>");
    expect(s.at("interval entry 1 times")).toBeTruthy();
    expect(plain(s.root)).toContain("A time interval has no name.");
    click(s.at("Remove time interval 2"));
    click(s.at("Remove time interval nights"));
    expect(s.store.form().timeIntervals).toHaveLength(0);
  });

  it("imports a chosen file, and refuses one that is too large", async () => {
    const s = await mountSection();
    const input = s.at("Import alertmanager.yml");
    const open = vi.fn();
    Object.assign(input, { click: open });
    s.press("<Import>");
    expect(open).toHaveBeenCalled();
    const choose = async (files: unknown[]) => {
      const e = { currentTarget: { files, value: "x" } };
      fire(input, "onChange", e);
      await tick();
      expect(e.currentTarget.value).toBe("");
    };
    await choose([]);
    await choose([{ size: 300_000, text: async () => "" }]);
    expect(s.flash).toHaveBeenLastCalledWith(expect.stringContaining("too large"), "err");
    expect(s.store.dirty()).toBe(false);
    await choose([{ size: 10, text: async () => "route:\n  receiver: solo\nreceivers:\n  - name: solo\n" }]);
    expect(s.store.form().receivers.map((r) => r.name)).toEqual(["solo"]);
  });

  it("downloads the draft as alertmanager.yml", async () => {
    const s = await mountSection();
    const a = { href: "", download: "", click: vi.fn(), remove: vi.fn() };
    const appendChild = vi.fn();
    Object.assign(document as never, { createElement: () => a, body: { appendChild } });
    const revoke = vi.fn();
    let blob!: Blob;
    vi.stubGlobal("URL", { createObjectURL: (b: Blob) => ((blob = b), "blob:x"), revokeObjectURL: revoke });
    vi.useFakeTimers();
    s.press("<Export>");
    expect(a).toMatchObject({ href: "blob:x", download: "alertmanager.yml" });
    expect(a.click).toHaveBeenCalled();
    expect(a.remove).toHaveBeenCalled();
    expect(await blob.text()).toBe(YAML);
    vi.advanceTimersByTime(1000);
    expect(revoke).toHaveBeenCalledWith("blob:x");
  });

  it("shows a save error and a YAML parse error with their line", async () => {
    const s = await mountSection();
    s.store.editForm((f) => void (f.route.groupWait = "1m"));
    h.putError = new ApiError(400, "400", "bad route", undefined, { line: 7 } as never);
    await s.store.save();
    expect(plain(one(s.root, "data-routing-error", ""))).toContain("bad route (line 7)");
    h.putError = new ApiError(400, "400", "no line");
    await s.store.save();
    expect(plain(one(s.root, "data-routing-error", ""))).toBe("no line");
    s.press("<YAML>");
    const area = () => one(s.root, "id", "am-yaml");
    type(area(), "route: [");
    expect(plain(s.root)).toContain("The YAML does not parse:");
    expect(plain(s.root)).toContain("(line ");
    type(area(), "- a");
    expect(plain(s.root)).toContain("The YAML does not parse: The configuration must be a YAML mapping");
    fire(area(), "onKeyDown", ev("", { key: "a" }));
    const esc = ev("", { key: "Escape" });
    fire(area(), "onKeyDown", esc);
    expect(esc.currentTarget.blur).toHaveBeenCalled();
  });

  it("shows why the configuration could not be read", async () => {
    const s = await mountSection(new ApiError(500, "500", "store down"));
    expect(plain(s.root)).toContain("store down");
  });

  it("tests typed labels and lists the matched routes", async () => {
    h.testResult = { routes: [{ receiver: "r", groupBy: null, groupWait: "1s", groupInterval: "2s", repeatInterval: "3s", continue: true }], silencedBy: null, inhibitedBy: ["i1"] };
    const s = await mountSection();
    click(walk(s.root, (n) => n.tag === "button" && plain(n).includes("Test labels"))[0]!);
    type(s.at("Test label name 1"), "severity");
    type(s.at("Test label value 1"), "critical");
    s.press("<Add label>");
    type(s.at("Test label name 2"), "x");
    click(s.at("Remove test label 2"));
    expect(s.store.testLabels()).toEqual([{ key: "severity", value: "critical" }]);
    fire(s.at("Test label value 1"), "onKeyDown", ev("", { key: "a" }));
    expect(s.store.testResult()).toBeNull();
    fire(s.at("Test label value 1"), "onKeyDown", ev("", { key: "Enter" }));
    await tick();
    const out = plain(one(s.root, "data-test-result", ""));
    expect(out).toContain("yes");
    expect(out).toContain("Silenced by: none. Inhibited by: i1.");
    h.testResult = { routes: null, silencedBy: [], inhibitedBy: null };
    s.press("<Test>");
    await tick();
    expect(plain(s.root)).toContain("No route matches these labels.");
    expect(plain(s.root)).toContain("Inhibited by: none.");
    h.testResult = { routes: [{ receiver: "r", groupBy: ["a", "b"], groupWait: "", groupInterval: "", repeatInterval: "", continue: false }], silencedBy: [], inhibitedBy: [] };
    s.press("<Test>");
    await tick();
    expect(plain(s.root)).toContain("a, b");
    click(walk(s.root, (n) => n.tag === "button" && plain(n).includes("Test labels"))[0]!);
    expect(byProp(s.root, "data-test-result", "")).toHaveLength(0);
  });
});

describe("routing corner cases", () => {
  it("names an error without a line: an unknown alias, or a document that is not a mapping", () => {
    const bad = parseConfig("a: *missing");
    expect(bad).toMatchObject({ ok: false, error: expect.stringContaining("alias") });
    expect("line" in bad).toBe(false);
  });

  it("keeps != from API v2 and refuses a matcher that has a value but no name", () => {
    expect(fromV2Matcher({ name: "a", value: "b", isRegex: false, isEqual: false }).op).toBe("!=");
    const r = buildSilence({ matchers: [{ name: "", op: "=", value: "v" }], duration: "1h", end: "", comment: "c" }, new Date());
    expect(r).toMatchObject({ ok: false, error: expect.stringContaining("label name") });
  });

  it("does not import or save a text that is not a mapping", async () => {
    const { store, flash } = storeOf();
    await store.load();
    expect(store.importYaml("- a")).toBe(false);
    expect(flash).toHaveBeenLastCalledWith("cannot import: The configuration must be a YAML mapping (route, receivers, …).", "err");
    store.switchMode("yaml");
    store.editYaml("- a");
    expect(await store.save()).toBe("the routing YAML does not parse: The configuration must be a YAML mapping (route, receivers, …).");
    expect(h.puts).toHaveLength(0);
  });

  it("takes the bindings the server stored, and keeps a form edit made in YAML mode", async () => {
    const { store } = storeOf();
    await store.load();
    store.switchMode("yaml");
    store.editForm((f) => void (f.route.groupWait = "1m"));
    expect(store.switchMode("form")).toBe(true);
    expect(store.form().route.groupWait).toBe("1m");
    h.putResult = { yaml: store.yamlText(), bindings: { team: { channels: ["server"] } } };
    await store.save();
    expect(store.bindings()).toEqual({ team: { channels: ["server"] } });
  });

  it("is dirty against a saved configuration that does not parse", async () => {
    h.config = config({ yaml: "route: [" });
    const { store } = storeOf();
    await store.load();
    store.importYaml("route:\n  receiver: a\nreceivers:\n  - name: a\n");
    expect(store.dirty()).toBe(true);
  });

  it("renames only the renamed time interval in the routes", async () => {
    const s = await mountSection(config({ yaml: "route:\n  receiver: a\n  mute_time_intervals: [x, y]\n  active_time_intervals: [y, x]\nreceivers: [{name: a}]\ntime_intervals: [{name: x, time_intervals: []}, {name: y, time_intervals: []}]\n" }));
    type(s.at("Time interval 1 name"), "z");
    expect(s.store.form().route).toMatchObject({ muteTimeIntervals: ["z", "y"], activeTimeIntervals: ["y", "z"] });
  });
});

describe("routing save without an answer body", () => {
  it("keeps what was sent as the saved configuration", async () => {
    const { store } = storeOf();
    await store.load();
    store.editForm((f) => void (f.route.groupWait = "1m"));
    expect(await store.save()).toBeNull();
    expect(store.saved()!.yaml).toBe(h.puts[0]!.yaml);
    expect(store.dirty()).toBe(false);
  });
});

describe("routing draft: from YAML to the form", () => {
  it("keeps what was typed in YAML, as the form", async () => {
    const { store } = await mountSection();
    store.switchMode("yaml");
    store.editYaml("route:\n  receiver: typed\nreceivers:\n  - name: typed\n");
    expect(store.switchMode("form")).toBe(true);
    expect(store.form().route.receiver).toBe("typed");
    expect(store.dirty()).toBe(true);
    expect(store.yamlText()).toContain("receiver: typed");
  });
});

describe("routing draft: a look at the YAML", () => {
  it("changes nothing when nothing was typed", async () => {
    const { store } = await mountSection();
    expect(store.switchMode("yaml")).toBe(true);
    expect(store.switchMode("form")).toBe(true);
    expect(store.dirty()).toBe(false);
  });
});
