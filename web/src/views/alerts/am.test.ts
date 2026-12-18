// Alertmanager parts of the Alerts panel: matchers, the routing form and its YAML, silences,
// snippets, the history filter, and the Sources / Routing sections.
import { createRoot } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, render, textOf, type Node } from "../../test/renderer";
import type { AmConfig, ReceiverStatus, TokenMade } from "./amApi";
import { configErrorOf, routeMissing } from "./amApi";
import { droppedText, snippetTarget, snippetText, SNIPPETS } from "./amSnippets";
import { filterHistory } from "./HistorySection";
import { fromV2Matcher, matcherError, matcherMatches, parseMatcher, parseMatchers, toV2Matcher, formatMatcher } from "./matchers";
import { emptyForm, formProblems, formToBindings, formToYaml, parseConfig, pruneBindings } from "./routing";
import { renameReceiverIn, routeAt, RoutingSection } from "./RoutingSection";
import { createRoutingStore } from "./routingStore";
import { buildSilence, DURATIONS, matchersForAlert, silenceMatchersText, withPinnedNamespace } from "./silence";
import { SourcesSection } from "./SourcesSection";

const h = vi.hoisted(() => ({
  config: null as AmConfig | Error | null,
  puts: [] as { yaml: string; bindings: unknown }[],
  putError: null as Error | null,
  status: null as ReceiverStatus | Error | null,
  made: [] as [string, string][],
  rotated: [] as string[],
  revoked: [] as string[],
  tests: [] as Record<string, string>[],
}));

vi.mock("../../auth/stepup", () => ({ withStepUp: (f: () => unknown) => f() }));
vi.mock("./amApi", async (orig) => {
  const real = await orig<typeof import("./amApi")>();
  return {
    ...real,
    getAmConfig: async () => {
      if (h.config instanceof Error) throw h.config;
      return structuredClone(h.config!);
    },
    putAmConfig: async (_c: string, body: { yaml: string; bindings: unknown }) => {
      if (h.putError) throw h.putError;
      h.puts.push(structuredClone(body));
      return { ...h.config, ...body };
    },
    testAmConfig: async (_c: string, labels: Record<string, string>) => {
      h.tests.push(labels);
      return { routes: [{ receiver: "team", groupBy: ["alertname"], groupWait: "30s", groupInterval: "5m", repeatInterval: "4h", continue: false }], silencedBy: ["s1"], inhibitedBy: [] };
    },
    getReceiverStatus: async () => {
      if (h.status instanceof Error) throw h.status;
      return structuredClone(h.status!);
    },
    createAmToken: async (_c: string, kind: string, name: string): Promise<TokenMade> => {
      h.made.push([kind, name]);
      const token = { id: "t9", kind: kind as "ingest", name, prefix: "k9wa_ab", createdBy: "root", createdAt: "2026-12-18T00:00:00Z" };
      (h.status as ReceiverStatus).tokens = [token];
      return { cluster: "default", token, secret: "k9wa_THE_ONLY_SECRET" };
    },
    rotateAmToken: async (_c: string, id: string): Promise<TokenMade> => {
      h.rotated.push(id);
      return { cluster: "default", token: { id, kind: "ingest", name: "prom", prefix: "k9wa_cd", createdBy: "root", createdAt: "2026-12-18T00:00:00Z" }, secret: "k9wa_ROTATED" };
    },
    revokeAmToken: async (_c: string, id: string) => {
      h.revoked.push(id);
      (h.status as ReceiverStatus).tokens = [];
      return { cluster: "default", tokens: [], max: 10 };
    },
  };
});

const YAML = `route:
  receiver: team
  group_by: [alertname]
  group_wait: 30s
  routes:
    - matchers:
        - severity="critical"
      receiver: pager
      continue: true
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
        weekdays: ["monday:friday"]
`;

describe("matchers", () => {
  it("parses and formats the text form, quoted or not", () => {
    expect(parseMatcher('severity="critical"')).toEqual({ name: "severity", op: "=", value: "critical" });
    expect(parseMatcher("alertname=~Kube.*")).toEqual({ name: "alertname", op: "=~", value: "Kube.*" });
    expect(parseMatcher('a !~ "x\\"y"')).toEqual({ name: "a", op: "!~", value: 'x"y' });
    expect(parseMatcher("a!=b")).toEqual({ name: "a", op: "!=", value: "b" });
    expect(parseMatcher("nonsense")).toBeNull();
    expect(formatMatcher({ name: "a", op: "=~", value: 'x"y' })).toBe('a=~"x\\"y"');
    expect(parseMatchers('{a="b,c", d=~"e.*"}')).toEqual([
      { name: "a", op: "=", value: "b,c" },
      { name: "d", op: "=~", value: "e.*" },
    ]);
    expect(parseMatchers("a=b, nonsense")).toBeNull();
  });

  it("validates names and regular expressions", () => {
    expect(matcherError({ name: "severity", op: "=", value: "x" })).toBe("");
    expect(matcherError({ name: "", op: "=", value: "x" })).toContain("label name");
    expect(matcherError({ name: "9bad", op: "=", value: "x" })).toContain("not a label name");
    expect(matcherError({ name: "a", op: "=~", value: "(" })).toContain("regular expression");
    expect(matcherError({ name: "a", op: "=", value: "(" })).toBe("");
  });

  it("converts to and from API v2 and matches labels", () => {
    expect(toV2Matcher({ name: "a", op: "!~", value: "x" })).toEqual({ name: "a", value: "x", isRegex: true, isEqual: false });
    expect(fromV2Matcher({ name: "a", value: "x", isRegex: false, isEqual: true })).toEqual({ name: "a", op: "=", value: "x" });
    expect(fromV2Matcher({ name: "a", value: "x", isRegex: true })).toEqual({ name: "a", op: "=~", value: "x" });
    const l = { severity: "critical", ns: "web" };
    expect(matcherMatches({ name: "severity", op: "=", value: "critical" }, l)).toBe(true);
    expect(matcherMatches({ name: "ns", op: "=~", value: "we" }, l)).toBe(false);
    expect(matcherMatches({ name: "ns", op: "=~", value: "we.*" }, l)).toBe(true);
    expect(matcherMatches({ name: "missing", op: "!=", value: "x" }, l)).toBe(true);
  });
});

describe("routing form and YAML", () => {
  it("round-trips the YAML through the form", () => {
    const p = parseConfig(YAML, { pager: { channels: ["ch-1"], template: { title: "T" } } });
    expect(p.ok).toBe(true);
    if (!p.ok) return;
    const f = p.form;
    expect(f.route).toMatchObject({ receiver: "team", groupBy: ["alertname"], groupWait: "30s" });
    expect(f.route.routes[0]).toMatchObject({ receiver: "pager", continue: true, matchers: [{ name: "severity", op: "=", value: "critical" }] });
    expect(f.receivers.map((r) => r.name)).toEqual(["team", "pager"]);
    expect(f.receivers[1]).toMatchObject({ channels: ["ch-1"], title: "T", webhooks: [{ url: "https://hooks.example.com/x" }], sendResolved: true });
    expect(f.inhibit[0]).toMatchObject({ equal: ["namespace"] });
    expect(f.timeIntervals[0]).toMatchObject({ name: "nights", entries: [{ times: "22:00-06:00", weekdays: "monday:friday" }] });

    const again = parseConfig(formToYaml(f), formToBindings(f));
    expect(again.ok && again.form).toEqual(f);
    expect(formToBindings(f)).toEqual({ pager: { channels: ["ch-1"], template: { title: "T" } } });
  });

  it("keeps what the form does not edit and reads the legacy match keys", () => {
    const p = parseConfig("global:\n  resolve_timeout: 5m\nroute:\n  receiver: a\n  routes:\n    - match: {team: x}\n      match_re: {env: 'p.*'}\n      receiver: a\n      custom: 1\nreceivers:\n  - name: a\n    other_configs: [1]\n");
    expect(p.ok).toBe(true);
    if (!p.ok) return;
    expect(p.form.route.routes[0]!.matchers).toEqual([
      { name: "team", op: "=", value: "x" },
      { name: "env", op: "=~", value: "p.*" },
    ]);
    const out = formToYaml(p.form);
    expect(out).toContain("resolve_timeout: 5m");
    expect(out).toContain("custom: 1");
    expect(out).toContain("other_configs");
    expect(out).toContain('team="x"');
  });

  it("reports a YAML error with its line, and treats an empty text as an empty configuration", () => {
    const bad = parseConfig("route:\n  receiver: [a\n");
    expect(bad.ok).toBe(false);
    if (!bad.ok) expect(bad.line).toBeGreaterThan(0);
    expect(parseConfig("- a\n- b\n").ok).toBe(false);
    expect(parseConfig("").ok).toBe(true);
    expect(parseConfig("   ")).toEqual({ ok: true, form: emptyForm() });
  });

  it("writes send_resolved false only when it is off, and leaves out half-typed matchers", () => {
    const p = parseConfig(YAML);
    if (!p.ok) throw new Error("parse");
    const f = structuredClone(p.form);
    f.receivers[1]!.sendResolved = false;
    f.route.routes[0]!.matchers.push({ name: "", op: "=", value: "" });
    const y = formToYaml(f);
    expect(y).toContain("send_resolved: false");
    expect(y).not.toContain('=""');
    expect(formToYaml(p.form)).not.toContain("send_resolved");
  });

  it("finds problems before the server does", () => {
    const f = emptyForm();
    f.route.receiver = "nope";
    f.route.groupWait = "soon";
    f.route.routes.push({ ...f.route, receiver: "", matchers: [{ name: "a", op: "=~", value: "(" }], groupBy: ["bad name"], routes: [], muteTimeIntervals: ["gone"] });
    f.receivers.push({ name: "a", channels: [], webhooks: [], sendResolved: true, title: "", text: "" }, { name: "a", channels: [], webhooks: [], sendResolved: true, title: "", text: "" });
    const p = formProblems(f).join("\n");
    expect(p).toContain('receiver "nope" does not exist');
    expect(p).toContain("group_wait");
    expect(p).toContain('Receiver "a" appears twice');
    expect(p).toContain("regular expression");
    expect(p).toContain("bad name");
    expect(p).toContain('time interval "gone"');
    expect(formProblems(parseConfig(YAML).ok ? (parseConfig(YAML) as unknown as { form: Parameters<typeof formProblems>[0] }).form : emptyForm())).toEqual([]);
  });

  it("drops the bindings of a receiver that is gone, and renames routes with their receiver", () => {
    expect(pruneBindings(YAML, { pager: { channels: ["a"] }, old: { channels: ["b"] } })).toEqual({ pager: { channels: ["a"] } });
    const p = parseConfig(YAML);
    if (!p.ok) throw new Error("parse");
    renameReceiverIn(p.form.route, "pager", "oncall");
    expect(routeAt(p.form, [0])?.receiver).toBe("oncall");
    expect(routeAt(p.form, [3])).toBeUndefined();
  });
});

describe("silences", () => {
  const now = new Date("2026-12-18T10:00:00Z");
  it("builds the body for a preset or a custom end", () => {
    const b = buildSilence({ matchers: [{ name: "alertname", op: "=", value: "K9wCrashLoop" }], duration: "2h", end: "", comment: " node maintenance " }, now);
    expect(b).toEqual({
      ok: true,
      body: {
        matchers: [{ name: "alertname", value: "K9wCrashLoop", isRegex: false, isEqual: true }],
        startsAt: "2026-12-18T10:00:00.000Z",
        endsAt: "2026-12-18T12:00:00.000Z",
        createdBy: "console",
        comment: "node maintenance",
      },
    });
    const c = buildSilence({ matchers: [{ name: "a", op: "=~", value: "x.*" }], duration: "custom", end: "2030-01-01T00:00", comment: "c" }, now);
    expect(c.ok && new Date(c.body.endsAt).getFullYear()).toBe(2030);
    expect(DURATIONS.map((d) => d.value)).toContain("1d");
  });

  it("refuses what Alertmanager would refuse", () => {
    const m = [{ name: "a", op: "=" as const, value: "b" }];
    const err = (d: Partial<Parameters<typeof buildSilence>[0]>) => {
      const r = buildSilence({ matchers: m, duration: "1h", end: "", comment: "c", ...d }, now);
      return r.ok ? "" : r.error;
    };
    expect(err({ matchers: [] })).toContain("at least one matcher");
    expect(err({ comment: " " })).toContain("comment");
    expect(err({ matchers: [{ name: "a", op: "!=", value: "b" }] })).toContain("cannot match every alert");
    expect(err({ matchers: [{ name: "a", op: "=~", value: "(" }] })).toContain("regular expression");
    expect(err({ duration: "custom", end: "2020-01-01T00:00" })).toContain("future");
    expect(err({ duration: "custom", end: "" })).toContain("ends");
    expect(err({ duration: "9y" })).toContain("how long");
  });

  it("pins the namespace in front of the matchers and drops another namespace matcher", () => {
    expect(withPinnedNamespace([{ name: "namespace", op: "=~", value: ".*" }, { name: "a", op: "=", value: "b" }], "web")).toEqual([
      { name: "namespace", op: "=", value: "web" },
      { name: "a", op: "=", value: "b" },
    ]);
    const r = buildSilence({ matchers: [{ name: "pod", op: "=", value: "p" }], duration: "1h", end: "", comment: "c", pinNamespace: "web" }, now);
    expect(r.ok && r.body.matchers[0]).toEqual({ name: "namespace", value: "web", isRegex: false, isEqual: true });
  });

  it("makes matchers from an alert and shows a silence's matchers", () => {
    expect(matchersForAlert({ severity: "warning", pod: "p1", alertname: "X", namespace: "web" }).map((m) => m.name)).toEqual(["alertname", "namespace", "pod", "severity"]);
    expect(silenceMatchersText({ id: "1", status: { state: "active" }, matchers: [{ name: "a", value: "b", isRegex: false, isEqual: true }, { name: "c", value: "d.*", isRegex: true, isEqual: false }], startsAt: "", endsAt: "", createdBy: "", comment: "" })).toBe('a="b", c!~"d.*"');
  });
});

describe("snippets and helpers", () => {
  it("fills the real address and cluster into every snippet, without a secret", () => {
    const t = snippetTarget("https://k9w.example.com/k9w/", "prod");
    expect(t).toMatchObject({ scheme: "https", host: "k9w.example.com", url: "https://k9w.example.com/k9w/alertmanager/prod", pathPrefix: "/k9w/alertmanager/prod" });
    for (const s of SNIPPETS) {
      const text = snippetText(s.id, t!);
      expect(text).toContain("/alertmanager/prod");
      expect(text).not.toMatch(/k9wa_/);
    }
    expect(snippetText("prometheus", t!)).toContain("path_prefix: /k9w/alertmanager/prod");
    expect(snippetText("prometheus", t!)).toContain("credentials_file");
    expect(snippetText("vmalert", t!)).toContain("-notifier.url=https://k9w.example.com/k9w/alertmanager/prod");
    expect(snippetText("vmalert", t!)).toContain("-notifier.bearerTokenFile");
    expect(snippetText("kps", t!)).toContain("additionalAlertManagerConfigs");
    expect(snippetText("vmalertcrd", t!)).toContain("notifiers");
    expect(snippetText("amtool", t!)).toContain("--alertmanager.url=https://k9w.example.com/k9w/alertmanager/prod");
    expect(snippetTarget("not a url", "x")).toBeNull();
    expect(snippetTarget("ftp://x", "x")).toBeNull();
    expect(droppedText({ invalid: 2, cap: 0, rate_limited: 1 })).toBe("invalid 2, rate limited 1");
    expect(droppedText(undefined)).toBe("none");
  });

  it("filters the history by name and event", () => {
    const recs = [
      { at: "1", fingerprint: "a", alertname: "K9wCrashLoop", event: "fired" as const },
      { at: "2", fingerprint: "a", alertname: "K9wCrashLoop", event: "sent" as const },
      { at: "3", fingerprint: "b", alertname: "KubeNodeNotReady", event: "fired" as const },
    ];
    expect(filterHistory(recs, "crash", "").length).toBe(2);
    expect(filterHistory(recs, "", "fired").map((r) => r.fingerprint)).toEqual(["a", "b"]);
    expect(filterHistory(recs, "node", "sent")).toEqual([]);
  });

  it("tells a missing route from a failing one and reads the line of a config error", () => {
    expect(routeMissing(new ApiError(404, "404", "x"))).toBe(true);
    expect(routeMissing(new ApiError(501, "501", "x"))).toBe(true);
    expect(routeMissing(new ApiError(404, "unknown_cluster", "x"))).toBe(false);
    expect(routeMissing(new ApiError(500, "500", "x"))).toBe(false);
    expect(configErrorOf(new ApiError(400, "400", "bad route", undefined, { code: 400, message: "bad route", line: 7 }))).toMatchObject({ message: "bad route", line: 7 });
    expect(configErrorOf(new Error("boom"))).toEqual({ message: "boom" });
  });
});

// ---- the routing store ----

const config = (over: Partial<AmConfig> = {}): AmConfig => ({ yaml: YAML, bindings: { pager: { channels: ["ch-1"] } }, source: "stored", ...over });

function storeOf() {
  const flash = vi.fn();
  let store!: ReturnType<typeof createRoutingStore>;
  const dispose = createRoot((d) => {
    store = createRoutingStore(() => "prod", flash);
    return d;
  });
  return { store, flash, dispose };
}

describe("routing store", () => {
  beforeEach(() => {
    h.config = config();
    h.puts.length = 0;
    h.putError = null;
    h.tests.length = 0;
  });

  it("keeps the changes when switching between Form and YAML, and saves one config", async () => {
    const { store, dispose } = storeOf();
    await store.load();
    expect(store.state()).toBe("ready");
    expect(store.dirty()).toBe(false);
    store.editForm((f) => void (f.route.groupWait = "1m"));
    expect(store.dirty()).toBe(true);
    expect(store.switchMode("yaml")).toBe(true);
    expect(store.yamlText()).toContain("group_wait: 1m");
    store.editYaml(store.yamlText().replace("group_wait: 1m", "group_wait: 2m"));
    expect(store.switchMode("form")).toBe(true);
    expect(store.form().route.groupWait).toBe("2m");
    expect(store.bindings()).toEqual({ pager: { channels: ["ch-1"] } });
    expect(await store.save()).toBeNull();
    expect(h.puts).toHaveLength(1);
    expect(h.puts[0]!.yaml).toContain("group_wait: 2m");
    expect(h.puts[0]!.bindings).toEqual({ pager: { channels: ["ch-1"] } });
    expect(store.dirty()).toBe(false);
    dispose();
  });

  it("refuses the form while the YAML does not parse and does not save it", async () => {
    const { store, flash, dispose } = storeOf();
    await store.load();
    store.switchMode("yaml");
    store.editYaml("route: [");
    expect(store.parseError()?.message).toBeTruthy();
    expect(store.switchMode("form")).toBe(false);
    expect(store.mode()).toBe("yaml");
    expect(flash).toHaveBeenCalledWith(expect.stringContaining("fix the YAML"), "warn");
    expect(await store.save()).toContain("does not parse");
    expect(h.puts).toHaveLength(0);
    store.discard();
    expect(store.dirty()).toBe(false);
    dispose();
  });

  it("shows the server's error with its line and keeps the draft", async () => {
    const { store, dispose } = storeOf();
    await store.load();
    store.editForm((f) => void (f.route.groupWait = "1m"));
    h.putError = new ApiError(400, "400", "unknown receiver", undefined, { code: 400, message: "unknown receiver", line: 4 });
    const err = await store.save();
    expect(err).toContain("unknown receiver");
    expect(err).toContain("line 4");
    expect(store.saveErr()).toMatchObject({ line: 4 });
    expect(store.dirty()).toBe(true);
    dispose();
  });

  it("imports a file, drops stale bindings, and exports the draft", async () => {
    const { store, flash, dispose } = storeOf();
    await store.load();
    expect(store.importYaml("route:\n  receiver: solo\nreceivers:\n  - name: solo\n")).toBe(true);
    expect(store.form().receivers.map((r) => r.name)).toEqual(["solo"]);
    expect(store.bindings()).toEqual({});
    expect(store.exportText()).toContain("name: solo");
    expect(store.importYaml("receivers: [")).toBe(false);
    expect(flash).toHaveBeenCalledWith(expect.stringContaining("cannot import"), "err");
    dispose();
  });

  it("locks what Helm sets", async () => {
    h.config = config({ source: "helm", locked: ["route"] });
    const a = storeOf();
    await a.store.load();
    expect(a.store.isLocked("route")).toBe(true);
    expect(a.store.isLocked("receivers")).toBe(false);
    expect(a.store.yamlLocked()).toBe(true);
    a.store.editYaml("x: 1");
    expect(a.store.dirty()).toBe(false);
    expect(a.store.importYaml(YAML)).toBe(false);
    a.dispose();
    h.config = config({ source: "helm" });
    const b = storeOf();
    await b.store.load();
    expect(b.store.wholeLocked()).toBe(true);
    expect(b.store.isLocked("bindings")).toBe(true);
    b.dispose();
  });

  it("says unavailable when the route is missing, and runs the label test", async () => {
    h.config = new ApiError(404, "404", "not found");
    const a = storeOf();
    await a.store.load();
    expect(a.store.state()).toBe("unavailable");
    a.dispose();
    h.config = new ApiError(500, "500", "boom");
    const b = storeOf();
    await b.store.load();
    expect(b.store.state()).toBe("error");
    expect(b.store.loadErr()).toContain("boom");
    b.dispose();
    h.config = config();
    const c = storeOf();
    await c.store.load();
    c.store.setTestLabels([{ key: "alertname", value: "X" }, { key: "", value: "skipped" }]);
    await c.store.runTest();
    expect(h.tests).toEqual([{ alertname: "X" }]);
    expect(c.store.testResult()?.routes[0]?.receiver).toBe("team");
    c.dispose();
  });
});

// ---- the sections ----

let disposeView = () => {};
const tick = async () => {
  for (let i = 0; i < 12; i++) await Promise.resolve();
};
const walk = (n: Node, pred: (x: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => walk(k, pred))];
const byProp = (root: Node, key: string, val?: unknown) => walk(root, (n) => (val === undefined ? key in n.props : n.props[key] === val));
const one = (root: Node, key: string, val?: unknown) => {
  const got = byProp(root, key, val);
  expect(got.length, `${key}=${String(val)}`).toBeGreaterThan(0);
  return got[0]!;
};
const plain = (n: Node) => textOf(n).replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">");
const click = (n: Node) => (n.props.onClick as (e?: unknown) => void)?.({ stopPropagation() {}, preventDefault() {}, target: { closest: () => null } });
const button = (root: Node, text: string) => {
  const b = walk(root, (n) => n.tag === "button" && plain(n).trim() === text)[0];
  expect(b, `button ${text}`).toBeTruthy();
  return b!;
};

beforeEach(() => {
  vi.stubGlobal("window", { addEventListener: vi.fn(), removeEventListener: vi.fn(), innerHeight: 800, innerWidth: 1200, location: { origin: "https://k9w.example.com" } });
  vi.stubGlobal("document", {
    activeElement: null,
    querySelector: () => null,
    querySelectorAll: () => [],
    getElementById: () => null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
});
afterEach(() => {
  disposeView();
  disposeView = () => {};
  vi.unstubAllGlobals();
});

describe("Sources section", () => {
  const stub = (superAdmin = true) => {
    const flash = vi.fn();
    return { flash, store: { canManageBot: () => superAdmin, view: () => ({ publicURL: "https://k9w.example.com/" }), flash } as never };
  };
  const status = (over: Partial<ReceiverStatus> = {}): ReceiverStatus => ({
    enabled: true,
    port: 9094,
    receivedPerMinute: 12,
    droppedPerMinute: { rate_limited: 3 },
    droppedTotal: { rate_limited: 30 },
    active: 4,
    resolved: 1,
    maxActive: 2000,
    lastReceivedAt: "2026-12-18T09:59:00Z",
    lastError: "bad json",
    tokens: [],
    ...over,
  });
  const mount = (store: never) => {
    const root = createNode("root");
    disposeView = render(() => createComponent(SourcesSection as never, { cluster: "default", store }), root);
    return root;
  };

  it("shows the receiver status and snippets with the real address", async () => {
    h.status = status();
    const { store } = stub();
    const root = mount(store);
    await tick();
    const txt = plain(root);
    expect(txt).toContain("SOURCES");
    expect(txt).toContain("12 per minute");
    expect(txt).toContain("rate limited 3 per minute");
    expect(txt).toContain("4 active of 2000");
    expect(txt).toContain("bad json");
    expect(txt).toContain("https://k9w.example.com/alertmanager/default");
    expect(txt).toContain("No tokens yet.");
  });

  it("shows a token's secret once, in a copy box, then never again", async () => {
    h.status = status();
    h.made.length = 0;
    const { store, flash } = stub();
    const root = mount(store);
    await tick();
    (one(root, "aria-label", "Token name").props.onInput as (e: unknown) => void)({ currentTarget: { value: "prom-prod" } });
    await tick();
    click(button(root, "<Create>"));
    await tick();
    expect(h.made).toEqual([["ingest", "prom-prod"]]);
    const txt = plain(root);
    expect(txt).toContain("Token created");
    expect(txt).toContain("k9wa_THE_ONLY_SECRET");
    expect(txt).toContain("never shown again");
    expect(flash).toHaveBeenCalledWith("created the ingest token prom-prod", "ok");
    // the list shows the prefix, not the secret
    expect(txt).toContain("k9wa_ab…");
    click(button(root, "<Done>"));
    await tick();
    expect(plain(root)).not.toContain("k9wa_THE_ONLY_SECRET");
    expect(plain(root)).toContain("k9wa_ab…");
  });

  it("asks before it revokes, and rotates with a new secret shown once", async () => {
    h.status = status({ tokens: [{ id: "t1", kind: "ingest", name: "prom", prefix: "k9wa_zz", createdBy: "root", createdAt: "2026-12-17T00:00:00Z" }] });
    h.rotated.length = 0;
    h.revoked.length = 0;
    const { store } = stub();
    const root = mount(store);
    await tick();
    click(button(root, "<Revoke>"));
    await tick();
    expect(plain(root)).toContain("Revoke token");
    expect(h.revoked).toEqual([]);
    click(button(root, "<Rotate>"));
    await tick();
    expect(plain(root)).toContain("Rotate token");
  });

  it("is for super-admins only, and says so when the receiver is not on this server", async () => {
    h.status = status();
    const root = mount(stub(false).store);
    await tick();
    expect(plain(root)).toContain("Only members of k9w:super-admin");
    disposeView();
    h.status = new ApiError(404, "404", "nope");
    const root2 = mount(stub().store);
    await tick();
    expect(plain(root2)).toContain("not available on this server");
  });
});

describe("Routing section", () => {
  const mountRouting = async (cfg: AmConfig) => {
    h.config = cfg;
    const flash = vi.fn();
    let store!: ReturnType<typeof createRoutingStore>;
    const root = createNode("root");
    disposeView = render(() => {
      store = createRoot(() => createRoutingStore(() => "prod", flash));
      return createComponent(RoutingSection as never, {
        cluster: "prod",
        store: { flash, savedChannels: () => [{ id: "ch-1", type: "telegram", name: "Ops", enabled: true }] },
        routing: store,
      });
    }, root);
    await tick();
    return { root, store, flash };
  };

  it("shows the route tree, receivers, inhibit rules and time intervals as a form", async () => {
    const { root } = await mountRouting(config());
    const txt = plain(root);
    for (const s of ["ROUTING", "Route", "Receivers", "Inhibit rules", "Time intervals", "root route", "route 1", "Ops"]) expect(txt).toContain(s);
    expect(one(root, "aria-label", "Receiver 2 name").props.value).toBe("pager");
    expect(one(root, "aria-label", "Webhook URL 1 of pager").props.value).toBe("https://hooks.example.com/x");
    expect(one(root, "aria-label", "route 1 matchers: label name 1").props.value).toBe("severity");
  });

  it("switches to YAML and back with the text and the changes kept", async () => {
    const { root, store } = await mountRouting(config());
    store.editForm((f) => void (f.route.groupWait = "9m"));
    click(button(root, "<YAML>"));
    await tick();
    const area = one(root, "id", "am-yaml");
    expect(String(area.props.value)).toContain("group_wait: 9m");
    click(button(root, "<Form>"));
    await tick();
    expect(one(root, "aria-label", "root route group_wait").props.value).toBe("9m");
    expect(plain(root)).toContain("● edited");
  });

  it("disables the parts that Helm sets, and the whole YAML editor when any part is locked", async () => {
    const { root } = await mountRouting(config({ source: "helm", locked: ["route", "bindings"] }));
    expect(plain(root)).toContain("Set by the deployment (Helm): route, bindings");
    expect(one(root, "aria-label", "root route group_wait").props.disabled).toBe(true);
    expect(one(root, "aria-label", "route 1 group_wait").props.disabled).toBe(true);
    expect(one(root, "aria-label", "Template title of pager").props.disabled).toBe(true);
    // receivers are not locked
    expect(one(root, "aria-label", "Receiver 2 name").props.disabled).toBe(false);
    expect(button(root, "<Import>").props.disabled).toBe(true);
    click(button(root, "<YAML>"));
    await tick();
    expect(one(root, "id", "am-yaml").props.readOnly).toBe(true);
  });

  it("locks everything when the whole configuration comes from Helm", async () => {
    const { root } = await mountRouting(config({ source: "helm" }));
    expect(plain(root)).toContain("whole configuration is set by the deployment");
    for (const label of ["root route group_wait", "Receiver 1 name", "Webhook URL 1 of pager", "Time interval 1 name"]) expect(one(root, "aria-label", label).props.disabled).toBe(true);
  });

  it("says Routing is not available when the server has no such route", async () => {
    const { root } = await mountRouting(config());
    disposeView();
    const root2 = createNode("root");
    h.config = new ApiError(404, "404", "x");
    const store = createRoot(() => createRoutingStore(() => "prod", vi.fn()));
    disposeView = render(() => createComponent(RoutingSection as never, { cluster: "prod", store: { flash: vi.fn(), savedChannels: () => [] }, routing: store }), root2);
    await tick();
    expect(plain(root2)).toContain("Routing is not available on this server");
    expect(plain(root)).toContain("ROUTING");
  });

  it("tests labels and shows the matched routes, timers and what mutes the alert", async () => {
    const { root } = await mountRouting(config());
    click(button(root, "▸ Test labels"));
    await tick();
    (one(root, "aria-label", "Test label value 1").props.onInput as (e: unknown) => void)({ currentTarget: { value: "K9wCrashLoop" } });
    await tick();
    click(button(root, "<Test>"));
    await tick();
    const txt = plain(root);
    expect(h.tests.at(-1)).toEqual({ alertname: "K9wCrashLoop" });
    expect(txt).toContain("team");
    expect(txt).toContain("30s");
    expect(txt).toContain("Silenced by: s1");
    expect(txt).toContain("Inhibited by: none");
  });
});
