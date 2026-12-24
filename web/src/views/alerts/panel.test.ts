// The per-cluster Alerts panel, standalone and as a tab of Admin > Clusters > Edit: keys,
// sections, channel cards, rules, limits, the group assistant, Save and Discard, and failures.
import { createRoot } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, render, textOf, type Node } from "../../test/renderer";
import { defaultRule, KINDS, type AlertChannelView, type AlertSettings, type AlertsView, type TelegramChatsView } from "./api";
import { EnvCtx } from "../env";
import { ClusterAlertsDialog } from "./ClusterAlertsDialog";
import { ClusterAlertsPanel, type ClusterAlertsPanelHandle } from "./ClusterAlertsPanel";
import { createAlertsPanelStore, type AlertsPanelStore } from "./store";

const h = vi.hoisted(() => ({
  view: null as unknown as AlertsView,
  calls: [] as unknown[][],
  fail: {} as Record<string, unknown>,
  gate: {} as Record<string, Promise<void> | undefined>,
  ret: {} as Record<string, unknown>,
  stepUpError: null as unknown,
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
vi.mock("../../auth/stepup", () => ({
  withStepUp: async (f: () => unknown) => {
    if (h.stepUpError) throw h.stepUpError;
    return f();
  },
}));

/** One fake server call: recorded, held at its gate, refused or answered. */
async function server(name: string, args: unknown[], answer: () => unknown = () => undefined) {
  h.calls.push([name, ...args]);
  await h.gate[name];
  if (h.fail[name] !== undefined) throw h.fail[name];
  return structuredClone(name in h.ret ? h.ret[name] : answer());
}

vi.mock("../../api", async (orig) => {
  const real = await orig<typeof import("../../api")>();
  return { ...real, getNamespaces: (o: { cluster?: string }) => server("namespaces", [o.cluster], () => ["web", "api"]) };
});
vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  return {
    ...real,
    getClusterAlerts: (c: string) => server("view", [c], () => h.view),
    getTelegramChats: (_c: string, id: string, o: { chatId?: string }) => server("chats", [id, o.chatId], () => ({ tokenOk: true, receive: true, chats: [] })),
    newClusterLinkCode: (_c: string, type: string, id?: string) => server("code", [type, id], () => ({ code: "ABCD2345", expires: "2026-12-07T10:10:00Z" })),
    unlinkClusterGroup: (_c: string, type: string, id?: string) => server("unlink", [type, id]),
    sendClusterAlertTest: (_c: string, id?: string) => server("test", [id]),
    testClusterAlertToken: (_c: string, token: string, id?: string) => server("token", [token, id], () => ({ ok: true, ms: 5 })),
    testClusterMattermost: (_c: string, body: unknown) => server("mm", [body], () => ({ ok: true, botName: "b", channelName: "c" })),
    putClusterAlertChannels: (_c: string, chs: unknown) => server("putChannels", [chs]),
    setClusterAlertsEnabled: (_c: string, on: boolean) => server("putEnabled", [on]),
    putClusterAlertSettings: (_c: string, p: unknown) => server("putSettings", [p]),
    clearShadowedAlertChannel: (_c: string, id: string) => server("shadowed", [id], () => h.view),
    muteClusterAlert: (_c: string, body: unknown) => server("mute", [body]),
  };
});
vi.mock("./amApi", async (orig) => {
  const real = await orig<typeof import("./amApi")>();
  return {
    ...real,
    getAmConfig: () => server("amGet", [], () => ({ yaml: "route:\n  receiver: a\nreceivers:\n  - name: a\n", bindings: {} })),
    putAmConfig: (_c: string, body: unknown) => server("amPut", [body]),
    getAmHistory: () => server("history", [], () => ({ records: [], more: false })),
    listV2Silences: () => server("silences", [], () => []),
    getReceiverStatus: () => server("receiver", [], () => ({ enabled: true, tokens: [] })),
  };
});

const settings = (over: Partial<AlertSettings> = {}): AlertSettings => ({
  rules: Object.fromEntries(KINDS.map((k) => [k, defaultRule(k)])) as AlertSettings["rules"],
  repeatHours: 4,
  maxPerHour: 20,
  chat: true,
  identity: { role: "viewer", namespaces: [] },
  model: "",
  ...over,
});
const tg = (over: Partial<AlertChannelView> = {}): AlertChannelView => ({
  id: "tg",
  name: "Ops TG",
  type: "telegram",
  enabled: true,
  source: "web",
  storable: true,
  tokenSet: true,
  tokenSource: "web",
  linked: true,
  linkSource: "web",
  chatId: "-100111",
  chatTitle: "Ops team",
  linkedAt: "2026-12-07T09:00:00Z",
  botName: "k9w_bot",
  ...over,
});
const mm = (over: Partial<AlertChannelView> = {}): AlertChannelView => ({
  id: "mm",
  name: "Ops MM",
  type: "mattermost",
  enabled: true,
  source: "web",
  storable: true,
  configured: true,
  configSource: "web",
  channelSource: "web",
  tokenSet: true,
  apiUrl: "https://chat.example.com",
  wsUrl: "",
  channelId: "chan000000000000000alerts0",
  channelName: "ops",
  botName: "bot",
  state: "ok",
  ...over,
});
const view = (over: Partial<AlertsView> = {}): AlertsView => ({
  cluster: "prod",
  displayName: "Production",
  primary: false,
  enabled: true,
  enabledSource: "web",
  deploymentEnabled: false,
  tokenSet: true,
  tokenSource: "web",
  tokenStorable: true,
  canManageBot: true,
  linked: true,
  status: {},
  channels: [tg(), mm()],
  deliveries: [],
  open: 1,
  ai: true,
  models: ["m1"],
  publicURL: "https://k9w.example.com/",
  limits: { questionsPerHour: 20, questionsPerUserPerMinute: 5 },
  settings: settings(),
  ...over,
});

let dispose = () => {};
const tick = async () => {
  for (let i = 0; i < 30; i++) await Promise.resolve();
};
const gate = (name: string) => {
  let open!: () => void;
  h.gate[name] = new Promise<void>((r) => (open = r));
  return () => {
    delete h.gate[name];
    open();
  };
};
const walk = (n: Node, pred: (x: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => walk(k, pred))];
const byProp = (root: Node, key: string, val?: unknown) => walk(root, (n) => (val === undefined ? key in n.props : n.props[key] === val));
const one = (root: Node, key: string, val?: unknown) => {
  const got = byProp(root, key, val);
  expect(got.length, `${key}=${String(val)}`).toBeGreaterThan(0);
  return got[0]!;
};
const plain = (n: Node) => textOf(n).replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&#39;/g, "'");
const ev = (over: Record<string, unknown> = {}) => ({ preventDefault: vi.fn(), stopPropagation: vi.fn(), currentTarget: { value: "", checked: false, blur: vi.fn() }, target: { closest: () => null }, ...over });
const fire = (n: Node, name: string, e: unknown = ev()) => {
  (n.props[name] as (x: unknown) => unknown)(e);
  return e as ReturnType<typeof ev>;
};
const click = (n: Node) => fire(n, "onClick");
const type = (n: Node, value: string) => fire(n, "onInput", ev({ currentTarget: { value } }));
const pick = (n: Node, value: string) => (n.props.onChange as (v: string) => void)(value);

const flash = vi.fn();
let focused: string[] = [];
let scrolled: string[] = [];

interface MountOpts {
  embedded?: boolean;
  cluster?: { id: string; displayName?: string; label?: string; primary?: boolean };
  props?: Record<string, unknown>;
  activeTab?: boolean;
}

async function mount(o: MountOpts = {}, settle = true) {
  const root = createNode("root");
  let api!: ClusterAlertsPanelHandle;
  const dirty: boolean[] = [];
  const names: string[] = [];
  const onChanged = vi.fn();
  Object.assign(document, {
    activeElement: o.activeTab ? { closest: () => ({}) } : null,
    getElementById: (id: string) => {
      const n = walk(root, (x) => x.props.id === id)[0];
      return n ? Object.assign(n, { focus: () => focused.push(id), scrollIntoView: () => scrolled.push(id) }) : null;
    },
  });
  dispose = render(
    () =>
      createComponent(ClusterAlertsPanel as never, {
        cluster: o.cluster ?? { id: "prod" },
        embedded: o.embedded,
        onFlash: flash,
        onChanged,
        onDirtyChange: (d: boolean) => dirty.push(d),
        onDisplayName: (n: string) => names.push(n),
        ref: (a: ClusterAlertsPanelHandle) => (api = a),
        ...o.props,
      } as never),
    root,
  );
  if (settle) await tick();

  const wrap = () => walk(root, (n) => String(n.props.class ?? "").startsWith("set-wrap"))[0]!;
  const list = () => one(root, "role", "group");
  const press = (key: string, over: Record<string, unknown> = {}) => fire(wrap(), "onKeyDown", ev({ key, ctrlKey: false, metaKey: false, altKey: false, target: { tagName: "DIV", closest: () => null }, ...over }));
  const cursor = () => String(list().props["aria-activedescendant"]).replace("al-row-", "");
  const row = (id: string) => one(root, "id", `al-row-${id}`);
  const section = (id: string) => click(one(root, "data-section", id));
  const sections = () => byProp(root, "data-section").map((n) => n.props["data-section"] as string);
  const chan = (key: string) => one(root, "data-channel", key);
  const act = (within: Node, name: string) => one(within, "data-act", name);
  const has = (within: Node, name: string) => byProp(within, "data-act", name).length > 0;
  const label = (l: string) => one(root, "aria-label", l);
  const text = () => plain(root);
  const calls = (name: string) => h.calls.filter((c) => c[0] === name).map((c) => c.slice(1));
  const saveButton = () => walk(root, (n) => n.tag === "button" && /> Save$/.test(plain(n).trim()))[0]!;
  return { root, api: () => api, dirty, names, onChanged, wrap, list, press, cursor, row, section, sections, chan, act, has, label, text, calls, saveButton };
}

beforeEach(() => {
  h.view = view();
  h.calls = [];
  h.fail = {};
  h.gate = {};
  h.ret = {};
  h.stepUpError = null;
  focused = [];
  scrolled = [];
  flash.mockClear();
  vi.stubGlobal("window", { addEventListener: vi.fn(), removeEventListener: vi.fn(), innerHeight: 800, innerWidth: 1200, location: { origin: "https://ui.example.com" } });
  vi.stubGlobal("document", { activeElement: null, querySelector: () => null, querySelectorAll: () => [], getElementById: () => null, addEventListener: vi.fn(), removeEventListener: vi.fn() });
});
afterEach(() => {
  dispose();
  dispose = () => {};
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("embedded panel sections", () => {
  it("lists one section per part and channel, and shows only the chosen one", async () => {
    const p = await mount({ embedded: true });
    expect(p.sections()).toEqual(["alerts", "sources", "channels", "channel:tg", "channel:mm", "rules", "limits", "routing", "assistant", "silences", "history", "log"]);
    expect(p.text()).not.toContain("RULES (");
    const expected: Record<string, string> = {
      sources: "SOURCES",
      channels: "CHANNELS (2)",
      "channel:tg": "Several bots in one group",
      "channel:mm": "WebSocket URL",
      rules: "RULES (",
      limits: "LIMITS",
      assistant: "ASSISTANT IN THE GROUP",
      routing: "ROUTING",
      silences: "MUTED (0)",
      history: "HISTORY (",
      log: "DELIVERY LOG (0)",
      alerts: "ALERTS",
    };
    for (const [id, words] of Object.entries(expected)) {
      p.section(id);
      await tick();
      expect(p.text(), id).toContain(words);
    }
  });

  it("names channels without a name after their type, and marks unsaved and wrong ones", async () => {
    h.view = view({ channels: [tg({ name: "" }), mm({ name: undefined as never })] });
    const p = await mount({ embedded: true });
    expect(p.text()).toContain("Telegram");
    expect(p.text()).toContain("Mattermost-compatible");
    p.section("channel:tg");
    type(p.label("Telegram chat ID"), "abc");
    const item = one(p.root, "data-section", "channel:tg");
    expect((item.props.classList as Record<string, boolean>)["ce-subnav-err"]).toBe(true);
    expect((one(p.root, "data-section", "channels").props.classList as Record<string, boolean>)["ce-subnav-dirty"]).toBe(true);
    expect(p.dirty.at(-1)).toBe(true);
  });

  it("falls back to the first section when the shown one disappears", async () => {
    h.view = view({ muted: [{ kind: "crashloop", namespace: "a", name: "b", by: "x", at: "2026-12-07T09:00:00Z" }] });
    const p = await mount({ embedded: true });
    p.section("rules");
    fire(p.label("Alerts sections"), "onKeyDown", ev({ key: "Enter", ctrlKey: false, metaKey: false, altKey: false }));
    p.api().discard();
    p.section("alerts");
    click(one(p.row("enabled"), "id", "al-in-enabled"));
    await tick();
    // alerts off: only the switch, and the muted alerts stay reachable
    expect(p.sections()).toEqual(["alerts", "silences"]);
    p.section("silences");
    expect(p.text()).toContain("MUTED (1)");
  });

  it("keeps the focus on a tab that opened it", async () => {
    await mount({ embedded: true, activeTab: true });
    expect(focused).toEqual([]);
    dispose();
    await mount({ embedded: true });
  });

  it("moves the cursor over the rows of the section only", async () => {
    const p = await mount({ embedded: true });
    p.section("channels");
    expect(p.cursor()).toBe("channel:tg");
    p.press("j");
    expect(p.cursor()).toBe("channel:mm");
    p.press("j");
    expect(p.cursor()).toBe("channel:mm");
    p.section("limits");
    expect(p.cursor()).toBe("repeatHours");
    p.section("log");
    p.press("j");
    expect(p.cursor()).toBe("enabled");
  });

  it("leaves Save, Discard and the key list to the modal", async () => {
    const p = await mount({ embedded: true });
    for (const k of ["s", "d", "?"]) expect(p.press(k).preventDefault).not.toHaveBeenCalled();
    expect(p.text()).not.toContain("<Save");
  });

  it("hides the rest while alerts are off, and shows what Helm warns about", async () => {
    h.view = view({ enabled: false, helmWarning: "chart is old", muted: [], channels: [] });
    const p = await mount({ embedded: true });
    expect(p.sections()).toEqual(["alerts"]);
    expect(p.text()).toContain("chart is old");
  });
});

describe("keys", () => {
  it("moves with every movement key and stops at both ends", async () => {
    const p = await mount();
    expect(p.cursor()).toBe("enabled");
    const after = (k: string) => (p.press(k), p.cursor());
    expect(after("ArrowUp")).toBe("enabled");
    expect(after("ArrowDown")).toBe("channel:tg");
    expect(after("k")).toBe("enabled");
    expect(after("End")).toBe("model");
    expect(after("j")).toBe("model");
    expect(after("g")).toBe("enabled");
    expect(after("G")).toBe("model");
    expect(after("Home")).toBe("enabled");
    expect(after("PageDown")).toBe("rule:podfailed");
    expect(after("PageUp")).toBe("enabled");
    expect(scrolled.length).toBeGreaterThan(0);
  });

  it("leaves modified keys, unknown keys, typing and dialogs alone", async () => {
    const p = await mount();
    for (const m of ["ctrlKey", "metaKey", "altKey"]) expect(p.press("j", { [m]: true }).preventDefault).not.toHaveBeenCalled();
    expect(p.press("z").preventDefault).not.toHaveBeenCalled();
    expect(p.press("j", { target: { tagName: "INPUT", type: "text", closest: () => null } }).preventDefault).not.toHaveBeenCalled();
    expect(p.press("Escape", { target: { tagName: "INPUT", type: "text", closest: () => null } }).preventDefault).toHaveBeenCalled();
    expect(p.press("j", { target: { closest: () => ({}) } }).preventDefault).not.toHaveBeenCalled();
    expect(p.press("Enter", { target: { tagName: "DIV", closest: (s: string) => (s === "button" ? {} : null) } }).preventDefault).not.toHaveBeenCalled();
    expect(p.cursor()).toBe("enabled");
  });

  it("toggles or focuses the row under the cursor with Enter and Space", async () => {
    const p = await mount();
    const go = (id: string) => {
      p.press("g");
      for (let i = 0; i < 40 && p.cursor() !== id; i++) p.press("j");
      expect(p.cursor()).toBe(id);
      p.press("Enter");
    };
    go("channel:tg");
    expect(focused).toContain("al-ch-name-tg");
    go("rule:crashloop");
    expect(p.label("Crash loop enabled").props["aria-checked"]).toBe(false);
    for (const [id, target] of [["repeatHours", "al-in-repeat"], ["maxPerHour", "al-in-max"], ["role", "al-in-role"], ["namespaces", "al-in-ns"], ["model", "al-in-model"]]) {
      go(id!);
      expect(focused.at(-1)).toBe(target);
    }
    go("sendResolved");
    expect(p.label("Resolved messages enabled").props["aria-checked"]).toBe(true);
    go("chat");
    expect(p.label("Group questions enabled").props["aria-checked"]).toBe(false);
    // Secrets in chat need private links first
    go("secretsInChat");
    go("mmSecretsInChat");
    expect(p.label("Secrets in Telegram private chat enabled").props.checked).toBe(false);
    go("privateSecrets");
    go("secretsInChat");
    go("mmSecretsInChat");
    for (const l of ["Private Secret links enabled", "Secrets in Telegram private chat enabled", "Secrets in Mattermost DMs enabled"]) expect(p.label(l).props.checked, l).toBe(true);
    p.press("g");
    p.press(" ");
    expect(p.label("Alerts enabled").props["aria-checked"]).toBe(false);
  });

  it("refuses to toggle what Helm decides, and what only a super-admin may change", async () => {
    h.view = view({ deploymentEnabled: true, enabledSource: "deployment", deploymentSendResolved: true, canManageBot: false, settings: settings({ sendResolved: true }) });
    const p = await mount();
    p.press("Enter");
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("Alerts switch is set by the deployment"), "warn");
    const go = (id: string) => {
      p.press("g");
      for (let i = 0; i < 40 && p.cursor() !== id; i++) p.press("j");
      p.press("Enter");
    };
    go("sendResolved");
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("Resolved messages are set by the deployment"), "warn");
    for (const id of ["chat", "privateSecrets", "secretsInChat", "mmSecretsInChat"]) go(id);
    expect(p.api().isDirty()).toBe(false);
    for (const id of ["chat", "privateSecrets", "secretsInChat", "mmSecretsInChat", "role", "namespaces", "model"]) {
      p.press("g");
      for (let i = 0; i < 40 && p.cursor() !== id; i++) p.press("j");
      p.press("R");
    }
    expect(p.api().isDirty()).toBe(false);
  });

  it("shows the key list and hides it with ? or Escape", async () => {
    const p = await mount();
    p.press("?");
    expect(p.text()).toContain("Alerts keyboard shortcuts");
    expect(p.press("j").preventDefault).not.toHaveBeenCalled();
    p.press("Escape");
    expect(p.text()).not.toContain("Alerts keyboard shortcuts");
    p.press("?");
    p.press("?");
    expect(p.text()).not.toContain("Alerts keyboard shortcuts");
    p.press("?");
    const modal = walk(p.root, (n) => n.props["data-modal"] !== undefined)[0]!;
    fire(modal, "onKeyDown", ev({ key: "Escape" }));
    expect(p.text()).not.toContain("Alerts keyboard shortcuts");
  });

  it("sends the channel keys to the focused channel", async () => {
    const p = await mount();
    p.press("j");
    p.press("l");
    await tick();
    expect(p.calls("code")).toEqual([["telegram", "tg"]]);
    p.press("t");
    await tick();
    expect(p.calls("test")).toEqual([["tg"]]);
    p.press("x");
    expect(p.text()).toContain("cleared on Save");
    p.press("u");
    expect(p.text()).not.toContain("cleared on Save");
    p.press("U");
    expect(p.text()).toContain("Unlink the Telegram group");
    // the confirmation owns the keys
    expect(p.press("j").preventDefault).not.toHaveBeenCalled();
    const cancel = walk(p.root, (n) => n.tag === "button" && plain(n) === "<Cancel>")[0]!;
    click(cancel);
    expect(p.text()).not.toContain("Unlink the Telegram group");
    p.press("r");
    await tick();
    expect(flash).toHaveBeenLastCalledWith("alerts refreshed", "info");
    p.press("d");
    expect(flash).toHaveBeenLastCalledWith("no changes to discard", "warn");
    p.press("s");
    await tick();
    expect(flash).toHaveBeenLastCalledWith("nothing to save", "warn");
  });

  it("does nothing for channel keys without a saved channel", async () => {
    h.view = view({ channels: [], muted: undefined });
    const p = await mount();
    for (const k of ["l", "U", "x"]) expect(p.press(k).preventDefault).not.toHaveBeenCalled();
    p.press("t");
    await tick();
    expect(flash).toHaveBeenLastCalledWith("no enabled channel is linked/ready", "warn");
  });

  it("does nothing before the settings are read", async () => {
    const open = gate("view");
    const p = await mount({}, false);
    for (const k of ["j", "u", "R", "t", "Enter", "l", "x"]) p.press(k);
    expect(p.text()).toContain("Loading alert settings…");
    expect(await p.api().save()).toBeNull();
    open();
    await tick();
  });

  it("does not let a clear key apply while alerts are off", async () => {
    h.view = view({ enabled: false });
    const p = await mount();
    expect(p.press("x").preventDefault).not.toHaveBeenCalled();
  });
});

describe("unlink", () => {
  const confirm = (root: Node) => fire(walk(root, (n) => n.tag === "form")[0]!, "onSubmit");

  it("unlinks the group after a confirmation and empties the drafted chat ID", async () => {
    const p = await mount();
    type(one(p.chan("mm"), "aria-label", "Channel name"), "renamed");
    click(p.act(p.chan("tg"), "unlink"));
    confirm(p.root);
    await tick();
    expect(p.calls("unlink")).toEqual([["telegram", "tg"]]);
    expect(one(p.chan("tg"), "aria-label", "Telegram chat ID").props.value).toBe("");
    expect(one(p.chan("mm"), "aria-label", "Channel name").props.value).toBe("renamed");
    expect(flash).toHaveBeenLastCalledWith("unlinked Telegram group for prod", "info");
  });

  it("unlinks a Mattermost-compatible channel and reports a refusal", async () => {
    const p = await mount();
    type(one(p.chan("tg"), "aria-label", "Channel name"), "x");
    click(p.act(p.chan("mm"), "mm-unlink"));
    expect(p.text()).toContain("direct-message-only mode");
    confirm(p.root);
    await tick();
    expect(p.calls("unlink")).toEqual([["mattermost", "mm"]]);
    expect(one(p.chan("mm"), "aria-label", "Mattermost-compatible channel ID").props.value).toBe("");
    h.fail.unlink = new ApiError(500, "500", "no unlink");
    click(p.act(p.chan("mm"), "mm-unlink"));
    confirm(p.root);
    await tick();
    expect(flash).toHaveBeenLastCalledWith("500 no unlink", "err");
    expect(p.text()).toContain("500 no unlink");
  });

  it("says why there is nothing to unlink", async () => {
    h.view = view({ channels: [tg({ linked: false }), mm({ channelId: "" }), tg({ id: "f", name: "F", linkSource: "file" }), mm({ id: "mf", name: "MF", channelSource: "file" })] });
    const p = await mount();
    const ask = (channel: string) => {
      p.press("g");
      for (let i = 0; i < 9 && p.cursor() !== `channel:${channel}`; i++) p.press("j");
      p.press("U");
      return flash.mock.lastCall?.[0];
    };
    expect(ask("tg")).toBe("no group is linked");
    expect(ask("mm")).toBe("no channel is linked");
    expect(ask("f")).toContain("set in the deployment");
    expect(ask("mf")).toContain("Channel is set in the deployment");
  });

  it("labels the confirmation after the channel", async () => {
    h.view = view({ channels: [tg({ name: "" }), tg({ id: "t2", name: "", chatTitle: "" }), mm({ name: "", channelName: "" })] });
    const p = await mount();
    const ask = (channel: string) => {
      click(p.act(p.chan(channel), channel === "mm" ? "mm-unlink" : "unlink"));
      const t = p.text();
      click(walk(p.root, (n) => n.tag === "button" && plain(n) === "<Cancel>")[0]!);
      return t;
    };
    expect(ask("tg")).toContain("to Ops team");
    expect(ask("t2")).toContain("to Telegram group");
    expect(ask("mm")).toContain("#chan000000000000000alerts0");
  });

  it("needs the super-admin, also when asked by key", async () => {
    h.view = view({ canManageBot: false });
    const p = await mount();
    p.press("j");
    for (const k of ["U", "l"]) {
      p.press(k);
      expect(flash).toHaveBeenLastCalledWith("Only members of k9w:super-admin can change this.", "warn");
    }
  });
});

describe("link codes and test messages", () => {
  it("says why no code can be made", async () => {
    h.view = view({ channels: [tg({ linkSource: "file" }), tg({ id: "so", receive: false }), mm({ channelSource: "file" }), mm({ id: "new", configured: false })] });
    const p = await mount();
    const ask = (channel: string) => {
      p.press("g");
      for (let i = 0; i < 9 && p.cursor() !== `channel:${channel}`; i++) p.press("j");
      p.press("l");
      return flash.mock.lastCall?.[0];
    };
    expect(ask("tg")).toContain("Telegram group is set in the deployment");
    expect(ask("so")).toContain("send-only channel");
    expect(ask("mm")).toContain("Channel is set in the deployment");
    expect(ask("new")).toContain("save Mattermost-compatible API URL and token first");
    expect(p.calls("code")).toEqual([]);
  });

  it("needs alerts saved on first", async () => {
    h.view = view({ enabled: false });
    const p = await mount();
    click(p.label("Alerts enabled"));
    p.press("g");
    p.press("j");
    p.press("l");
    expect(flash).toHaveBeenLastCalledWith("turn alerts on and save first", "warn");
    p.press("t");
    expect(flash).toHaveBeenLastCalledWith("alerts are off for this cluster", "warn");
  });

  it("shows the Telegram code with an add-to-group link until the group links", async () => {
    vi.useFakeTimers();
    h.view = view({ channels: [tg({ linked: false, chatId: "", linkedAt: undefined })] });
    const p = await mount();
    click(p.act(p.chan("tg"), "link-code"));
    await tick();
    expect(one(p.root, "data-act", "tg-add-group").props.href).toContain("startgroup=ABCD2345");
    expect(p.text()).toContain("Or send /link ABCD2345");
    expect(p.onChanged).toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(p.text()).toContain("/link ABCD2345");
    h.view = view({ channels: [tg()] });
    await vi.advanceTimersByTimeAsync(10_000);
    expect(p.text()).not.toContain("/link ABCD2345");
  });

  it("shows a code without the link when the bot has no name", async () => {
    h.view = view({ channels: [tg({ botName: undefined })] });
    const p = await mount();
    click(p.act(p.chan("tg"), "link-code"));
    await tick();
    expect(byProp(p.root, "data-act", "tg-add-group")).toHaveLength(0);
    expect(p.text()).toContain("Send /link ABCD2345");
  });

  it("shows the Mattermost-compatible command, copies it, and clears it once linked", async () => {
    vi.useFakeTimers();
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    h.view = view({ channels: [mm({ channelId: "", botName: undefined })] });
    const p = await mount();
    click(p.act(p.chan("mm"), "mm-link-code"));
    await tick();
    expect(p.text()).toContain("@<your-bot> link ABCD2345");
    click(p.act(p.chan("mm"), "mm-copy-code"));
    await tick();
    click(p.act(p.chan("mm"), "mm-copy-code"));
    await tick();
    expect(writeText).toHaveBeenCalledWith("@<your-bot> link ABCD2345");
    expect(plain(p.act(p.chan("mm"), "mm-copy-code"))).toBe("Copied");
    await vi.advanceTimersByTimeAsync(2000);
    expect(plain(p.act(p.chan("mm"), "mm-copy-code"))).toBe("Copy");
    writeText.mockRejectedValueOnce(new Error("no"));
    click(p.act(p.chan("mm"), "mm-copy-code"));
    await tick();
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("Could not copy"), "warn");
    vi.stubGlobal("navigator", {});
    flash.mockClear();
    click(p.act(p.chan("mm"), "mm-copy-code"));
    vi.stubGlobal("navigator", undefined);
    click(p.act(p.chan("mm"), "mm-copy-code"));
    expect(flash).not.toHaveBeenCalled();
    h.view = view({ channels: [mm()] });
    await vi.advanceTimersByTimeAsync(10_000);
    expect(p.text()).not.toContain("link ABCD2345");
  });

  it("reports a refused code and a refused test message", async () => {
    const p = await mount();
    h.fail.code = new ApiError(500, "500", "no code");
    click(p.act(p.chan("tg"), "link-code"));
    await tick();
    expect(flash).toHaveBeenLastCalledWith("500 no code", "err");
    h.fail.test = new Error("no test");
    click(p.act(p.root, "test"));
    await tick();
    expect(flash).toHaveBeenLastCalledWith("no test", "err");
    delete h.fail.test;
    click(p.act(p.chan("tg"), "test-channel"));
    await tick();
    expect(flash).toHaveBeenLastCalledWith("test message sent for prod", "ok");
    expect(p.calls("test").at(-1)).toEqual(["tg"]);
    click(p.act(p.root, "refresh"));
    await tick();
    expect(flash).toHaveBeenLastCalledWith("alerts refreshed", "info");
  });

  it("does not send to a channel that is not ready", async () => {
    h.view = view({ channels: [tg({ enabled: false }), mm()] });
    const p = await mount();
    p.press("j");
    p.press("t");
    expect(flash).toHaveBeenLastCalledWith("channel is disabled or not ready", "warn");
    expect(p.calls("test")).toEqual([]);
  });
});

describe("loading", () => {
  it("shows why the settings could not be read, and recovers on refresh", async () => {
    vi.useFakeTimers();
    h.fail.view = new ApiError(500, "500", "store down");
    h.fail.namespaces = new Error("no namespaces");
    const p = await mount();
    expect(p.text()).toContain("500 store down");
    delete h.fail.view;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(p.text()).not.toContain("store down");
  });

  it("ignores answers that arrive after the panel is gone", async () => {
    for (const fail of [false, true]) {
      if (fail) {
        h.fail.view = new ApiError(500, "500", "late");
        h.fail.namespaces = new Error("x");
      }
      const openView = gate("view");
      const openNs = gate("namespaces");
      const p = await mount({}, false);
      dispose();
      openView();
      openNs();
      await tick();
      expect(p.text()).not.toContain("late");
      expect(p.names).toEqual([]);
    }
  });

  it("asks which groups the bots see once a minute, for saved Telegram bots only", async () => {
    vi.useFakeTimers();
    h.view = view({ channels: [tg(), tg({ id: "no-token", tokenSet: false }), mm()] });
    h.fail.chats = new Error("unknown");
    const p = await mount();
    expect(p.calls("chats")).toEqual([["tg", undefined]]);
    await vi.advanceTimersByTimeAsync(50_000);
    expect(p.calls("chats")).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(p.calls("chats")).toHaveLength(2);
    const open = gate("chats");
    await vi.advanceTimersByTimeAsync(60_000);
    dispose();
    open();
    await tick();
  });

  it("reports the display name and warns when the cluster has none", async () => {
    h.view = view({ displayName: "" });
    const p = await mount();
    expect(p.text()).toContain("Give this cluster a name or label");
    expect(p.names).toEqual([]);
    dispose();
    h.view = view();
    const q = await mount({ cluster: { id: "prod", label: "Prod EU" } });
    expect(q.text()).not.toContain("Give this cluster a name or label");
    expect(q.names).toEqual(["Production"]);
    dispose();
    const r = await mount({ cluster: { id: "prod", displayName: "prod" } });
    expect(r.text()).toContain("Give this cluster a name or label");
  });
});

describe("saving", () => {
  const setRepeat = (p: Awaited<ReturnType<typeof mount>>, v: string) => type(one(p.root, "id", "al-in-repeat"), v);

  it("sends only what changed, with the super-admin's assistant settings", async () => {
    const p = await mount();
    setRepeat(p, "6");
    type(one(p.root, "id", "al-in-max"), "30");
    click(p.label("Resolved messages enabled"));
    click(p.label("Group questions enabled"));
    pick(one(p.root, "id", "al-in-role"), "editor");
    pick(one(p.root, "id", "al-in-model"), "m1");
    pick(p.label("OOM killed severity"), "info");
    expect(p.api().isDirty()).toBe(true);
    click(p.saveButton());
    await tick();
    const patch = p.calls("putSettings")[0]![0] as Record<string, unknown>;
    expect(patch).toMatchObject({ repeatHours: 6, maxPerHour: 30, sendResolved: true, chat: false, model: "m1", identity: { role: "editor" } });
    expect(Object.keys(patch.rules as object)).toEqual(["oomkilled"]);
    expect(p.calls("token")).toEqual([["", "tg"]]);
    expect(flash).toHaveBeenLastCalledWith("alert settings saved for prod", "ok");
    expect(p.api().isDirty()).toBe(false);
  });

  it("leaves out the super-admin fields for a cluster admin", async () => {
    h.view = view({ canManageBot: false });
    const p = await mount();
    setRepeat(p, "6");
    await p.api().save();
    expect(Object.keys(p.calls("putSettings")[0]![0] as object).sort()).toEqual(["maxPerHour", "repeatHours", "rules", "sendResolved"]);
    expect(p.calls("token")).toEqual([]);
  });

  it("refuses a threshold out of range", async () => {
    const p = await mount();
    type(one(p.root, "id", "al-th-podfailed"), "-1");
    expect(await p.api().save()).toContain("Pod failed threshold");
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("threshold"), "err");
    expect(p.calls("putSettings")).toEqual([]);
    type(one(p.root, "id", "al-th-podfailed"), "abc");
    expect(one(p.root, "id", "al-th-podfailed").props.value).toBe(0);
    dispose();
    const q = await mount({ embedded: true });
    q.section("rules");
    type(one(q.root, "id", "al-th-podfailed"), "-1");
    flash.mockClear();
    expect(await q.api().save()).toContain("Pod failed threshold");
    expect(flash).not.toHaveBeenCalled();
  });

  it("opens the section of a wrong channel when the save is refused", async () => {
    const p = await mount({ embedded: true });
    p.section("channel:mm");
    type(p.label("Mattermost-compatible API URL"), "ftp://x");
    p.section("alerts");
    flash.mockClear();
    const msg = await p.api().save();
    expect(msg).toContain("Ops MM:");
    expect(flash).not.toHaveBeenCalled();
    expect(one(p.root, "data-section", "channel:mm").props["aria-selected"]).toBe(false);
    expect(one(p.root, "data-section", "channels").props["aria-selected"]).toBe(true);
    expect(p.calls("putChannels")).toEqual([]);
  });

  it("names a nameless channel after its type in the refusal", async () => {
    h.view = view({ channels: [] });
    const p = await mount();
    click(p.act(p.root, "add-channel"));
    const id = p.cursor();
    const key = id.slice(8);
    pick(one(p.root, "id", `al-ch-type-${key}`), "mattermost");
    expect(await p.api().save()).toContain("Mattermost-compatible:");
    pick(one(p.root, "id", `al-ch-type-${key}`), "telegram");
    type(one(p.chan(key), "aria-label", "Telegram chat ID"), "abc");
    expect(await p.api().save()).toContain("Telegram:");
  });

  it("tests a new bot token first and keeps the channel unsaved when it is refused", async () => {
    const p = await mount();
    click(p.act(p.chan("tg"), "token-replace"));
    await tick();
    type(p.label("Telegram bot token"), "123:abc");
    h.ret.token = { ok: false, error: "no bot token: set it in Admin > Clusters (Alerts), or in Helm", ms: 1 };
    expect(await p.api().save()).toContain("paste one above");
    expect(p.calls("putChannels")).toEqual([]);
    expect(p.text()).toContain("paste one above");
    h.ret.token = { ok: false, ms: 1 };
    expect(await p.api().save()).toBe("bot token test failed: token test failed");
    delete h.ret.token;
    h.fail.token = new Error("unreachable");
    expect(await p.api().save()).toBe("bot token test failed: unreachable");
    expect(flash).toHaveBeenLastCalledWith("bot token test failed: unreachable", "err");
    delete h.fail.token;
    h.ret.token = { ok: true, botName: "new_bot", ms: 3 };
    expect(await p.api().save()).toBeNull();
    expect((p.calls("putChannels")[0]![0] as { token?: string }[])[0]!.token).toBe("123:abc");
  });

  it("does not repeat a token test that already passed", async () => {
    const p = await mount();
    click(p.act(p.chan("tg"), "token-replace"));
    type(p.label("Telegram bot token"), "123:abc");
    click(p.act(p.chan("tg"), "test-token"));
    await tick();
    expect(p.text()).toContain("ok (5 ms) — click Save token to replace");
    await p.api().save();
    expect(p.calls("token")).toHaveLength(1);
  });

  it("keeps quiet in a tab when the token is refused", async () => {
    for (const set of [() => (h.ret.token = { ok: false, ms: 1 }), () => (h.fail.token = new Error("down"))]) {
      h.ret = {};
      const p = await mount({ embedded: true });
      p.section("channel:tg");
      click(p.act(p.chan("tg"), "token-replace"));
      type(p.label("Telegram bot token"), "123:abc");
      set();
      flash.mockClear();
      expect(await p.api().save()).toContain("bot token test failed");
      expect(flash).not.toHaveBeenCalled();
      dispose();
    }
  });

  it("checks the stored token before turning alerts on", async () => {
    for (const embedded of [false, true]) {
      h.view = view({ enabled: false });
      h.calls = [];
      h.fail = {};
      h.ret = { token: { ok: false, ms: 1 } };
      const p = await mount({ embedded });
      click(p.label("Alerts enabled"));
      expect(await p.api().save()).toBe("bot token test failed: token test failed");
      h.ret = { token: { ok: false, error: "bad", ms: 1 } };
      expect(await p.api().save()).toBe("bot token test failed: bad");
      h.ret = {};
      h.fail.token = new Error("down");
      expect(await p.api().save()).toBe("bot token test failed: down");
      expect(p.calls("putEnabled")).toEqual([]);
      delete h.fail.token;
      expect(await p.api().save()).toBeNull();
      expect(p.calls("putEnabled")).toEqual([[true]]);
      dispose();
    }
  });

  it("stops when the panel closes during a token test", async () => {
    for (const replace of [true, false]) {
      h.calls = [];
      const p = await mount();
      if (replace) {
        click(p.act(p.chan("tg"), "token-replace"));
        type(p.label("Telegram bot token"), "123:abc");
      } else setRepeat(p, "6");
      const open = gate("token");
      const saving = p.api().save();
      dispose();
      open();
      expect(await saving).toBeNull();
      expect(p.calls("putChannels")).toEqual([]);
      expect(p.calls("putSettings")).toEqual([]);
    }
  });

  it("keeps a newer test result when an older save test answers late", async () => {
    for (const answer of ["ok", "bad", "throw"]) {
      h.ret = {};
      h.fail = {};
      const p = await mount();
      click(p.act(p.chan("tg"), "token-replace"));
      type(p.label("Telegram bot token"), "123:abc");
      if (answer === "bad") h.ret.token = { ok: false, ms: 1 };
      if (answer === "throw") h.fail.token = new Error("late");
      const open = gate("token");
      const saving = p.api().save();
      // the draft is edited while the test runs
      type(p.label("Telegram bot token"), "456:def");
      open();
      await saving;
      expect(byProp(p.root, "data-token-test-state")).toHaveLength(0);
      dispose();
    }
  });

  it("reports a refused write, and reads again when something was already written", async () => {
    const p = await mount();
    setRepeat(p, "6");
    h.fail.putSettings = new ApiError(403, "forbidden", "not allowed");
    expect(await p.api().save()).toBe("403 not allowed");
    expect(p.text()).toContain("403 not allowed");
    expect(p.calls("view")).toHaveLength(1);
    h.fail.putSettings = new ApiError(409, "config_from_file", "from file");
    expect(await p.api().save()).toBe("409 from file");
    expect(p.calls("view")).toHaveLength(2);
    type(one(p.chan("tg"), "aria-label", "Channel name"), "new name");
    expect(await p.api().save()).toBe("409 from file");
    expect(p.calls("putChannels")).toHaveLength(1);
    expect(p.calls("view")).toHaveLength(3);
  });

  it("says in a tab that the two-factor step was cancelled", async () => {
    const p = await mount({ embedded: true });
    p.section("limits");
    setRepeat(p, "6");
    h.stepUpError = new ApiError(403, "stepup_required", "x");
    flash.mockClear();
    expect(await p.api().save()).toBe("cancelled: saving needs a two-factor verification");
    h.stepUpError = null;
    expect(await p.api().save()).toBeNull();
    expect(flash).not.toHaveBeenCalled();
  });

  it("saves the routing draft of a tab, and opens its section when it is refused", async () => {
    const p = await mount({ embedded: true });
    p.section("routing");
    await tick();
    type(p.label("root route group_wait"), "9s");
    expect(p.api().isDirty()).toBe(true);
    p.section("alerts");
    h.fail.amPut = new ApiError(400, "400", "bad route");
    expect(await p.api().save()).toBe("routing: bad route");
    expect(one(p.root, "data-section", "routing").props["aria-selected"]).toBe(true);
    delete h.fail.amPut;
    expect(await p.api().save()).toBeNull();
    expect(flash).toHaveBeenLastCalledWith("routing configuration saved", "ok");
    expect(p.calls("amPut")).toHaveLength(2);
    expect(p.calls("putSettings")).toEqual([]);
  });

  it("ignores a second Save while one runs", async () => {
    const p = await mount();
    setRepeat(p, "6");
    const open = gate("putSettings");
    const first = p.api().save();
    await tick();
    expect(await p.api().save()).toBeNull();
    expect(p.text()).toContain("saving…");
    open();
    expect(await first).toBeNull();
    expect(p.calls("putSettings")).toHaveLength(1);
  });

  it("discards from the save bar and counts changes", async () => {
    const p = await mount();
    setRepeat(p, "6");
    expect(p.text()).toContain("1 change");
    type(one(p.root, "id", "al-in-max"), "");
    expect(p.text()).toContain("2 changes");
    click(walk(p.root, (n) => n.tag === "button" && /> Discard$/.test(plain(n).trim()))[0]!);
    expect(flash).toHaveBeenLastCalledWith("changes discarded", "info");
    expect(p.text()).toContain("no changes");
  });
});

type Panel = Awaited<ReturnType<typeof mount>>;
const openNs = (p: Panel, id: string, option: string) => {
  click(one(p.root, "id", id));
  click(walk(p.root, (n) => n.props.role === "option" && plain(n).trim().endsWith(option))[0]!);
  click(one(p.root, "id", id));
};
describe("rows: change, undo and reset to default", () => {
  const custom = settings({
    repeatHours: 9,
    maxPerHour: 99,
    sendResolved: true,
    chat: false,
    privateSecrets: true,
    secretsInChat: true,
    mmSecretsInChat: true,
    identity: { role: "admin", namespaces: ["web"] },
    model: "m1",
  });
  custom.rules.crashloop = { ...custom.rules.crashloop, enabled: false, include: ["web"] };
  const resets = [
    "Reset Crash loop to default",
    "Reset repeat interval to default",
    "Reset max messages per hour to default",
    "Reset resolved messages to default",
    "Reset group questions to default",
    "Reset Secrets in Telegram private chat to default",
    "Reset Secrets in Mattermost DMs to default",
    "Reset private Secret links to default",
    "Reset reads-as role to default",
    "Reset allowed namespaces to default",
    "Reset model to default",
    "Reset alerts switch to default",
  ];
  const undos = [
    "Undo Crash loop change",
    "Undo repeat interval change",
    "Undo max messages per hour change",
    "Undo resolved messages change",
    "Undo group questions change",
    "Undo private Secret links change",
    "Undo Secrets in Telegram private chat change",
    "Undo Secrets in Mattermost DMs change",
    "Undo reads-as role change",
    "Undo allowed namespaces change",
    "Undo model change",
  ];

  it("resets every row to its default and undoes each back to the saved value", async () => {
    h.view = view({ settings: custom, enabled: true, deploymentEnabled: false });
    const p = await mount();
    for (const l of resets.slice(0, -1)) click(p.label(l));
    expect(p.text()).toContain("was 9");
    expect(p.text()).toContain("was 99");
    await p.api().save();
    const patch = p.calls("putSettings")[0]![0] as Record<string, unknown>;
    expect(patch).toMatchObject({ repeatHours: 4, maxPerHour: 20, sendResolved: false, chat: true, privateSecrets: false, secretsInChat: false, mmSecretsInChat: false, identity: { role: "viewer", namespaces: [] }, model: "" });
    for (const l of resets.slice(0, -1)) click(p.label(l));
    for (const l of undos) click(p.label(l));
    expect(p.api().isDirty()).toBe(false);
    click(p.label("Reset alerts switch to default"));
    expect(p.text()).toContain("was on");
    click(p.label("Undo alerts switch change"));
    expect(p.api().isDirty()).toBe(false);
  });

  it("undoes and resets with u and R on the focused row", async () => {
    h.view = view({ settings: custom });
    const p = await mount();
    const rows = ["enabled", "rule:crashloop", "repeatHours", "maxPerHour", "sendResolved", "chat", "privateSecrets", "secretsInChat", "mmSecretsInChat", "role", "namespaces", "model"];
    const seek = (id: string) => {
      p.press("g");
      for (let i = 0; i < 40 && p.cursor() !== id; i++) p.press("j");
    };
    for (const id of rows) {
      seek(id);
      p.press("R");
    }
    expect(p.api().isDirty()).toBe(true);
    for (const id of rows) {
      seek(id);
      p.press("u");
    }
    expect(p.api().isDirty()).toBe(false);
  });

  it("moves the cursor to a clicked row without stealing focus from its control", async () => {
    const p = await mount();
    for (const id of ["enabled", "repeatHours", "maxPerHour", "sendResolved", "rule:oomkilled", "chat", "privateSecrets", "secretsInChat", "mmSecretsInChat", "role", "namespaces", "model", "channel:mm"]) {
      fire(p.row(id), "onClick", ev({ target: { closest: () => null } }));
      expect(p.cursor()).toBe(id);
    }
    fire(p.row("enabled"), "onClick", ev({ target: { closest: () => ({}) } }));
    fire(p.row("enabled"), "onClick", ev({ target: {} }));
  });

  it("toggles each switch by its own control", async () => {
    const p = await mount();
    click(p.label("Alerts enabled"));
    click(p.label("Alerts enabled"));
    click(p.label("Crash loop enabled"));
    expect(p.label("Crash loop enabled").props["aria-checked"]).toBe(false);
    click(p.label("Group questions enabled"));
    click(p.label("Resolved messages enabled"));
    fire(p.label("Private Secret links enabled"), "onChange", ev({ currentTarget: { checked: true } }));
    fire(p.label("Secrets in Telegram private chat enabled"), "onChange", ev({ currentTarget: { checked: true } }));
    fire(p.label("Secrets in Mattermost DMs enabled"), "onChange", ev({ currentTarget: { checked: true } }));
    openNs(p, "al-in-ns", "api");
    pick(one(p.root, "id", "al-in-role"), "admin");
    pick(one(p.root, "id", "al-in-model"), "m1");
    await p.api().save();
    expect(p.calls("putSettings")[0]![0]).toMatchObject({ chat: false, sendResolved: true, privateSecrets: true, secretsInChat: true, mmSecretsInChat: true, identity: { role: "admin", namespaces: ["api"] }, model: "m1" });
    for (const l of ["Alerts enabled", "Crash loop enabled", "Group questions enabled", "Resolved messages enabled"]) fire(p.label(l), "onMouseDown");
  });

  it("leaves the number fields with Enter or Escape and follows their focus", async () => {
    const p = await mount();
    for (const [id, row] of [["al-in-repeat", "repeatHours"], ["al-in-max", "maxPerHour"], ["al-th-podfailed", "rule:podfailed"]]) {
      const input = one(p.root, "id", id!);
      fire(input, "onFocus");
      expect(p.cursor()).toBe(row);
      expect(fire(input, "onKeyDown", ev({ key: "Enter" })).preventDefault).toHaveBeenCalled();
      expect(fire(input, "onKeyDown", ev({ key: "Escape" })).preventDefault).toHaveBeenCalled();
      expect(fire(input, "onKeyDown", ev({ key: "1" })).preventDefault).not.toHaveBeenCalled();
    }
    type(one(p.root, "id", "al-in-repeat"), "");
    expect(one(p.root, "id", "al-in-repeat").props.value).toBe(0);
  });

  it("edits a rule's severity and namespaces", async () => {
    h.view = view({ open: 2, status: { ruleErrors: { crashloop: "may not list pods" } } as never });
    const p = await mount();
    expect(p.text()).toContain("2 ALERTS OPEN");
    expect(p.text()).toContain("may not list pods");
    const sev = p.label("Crash loop severity");
    fire(sev, "onFocus");
    expect(p.cursor()).toBe("rule:crashloop");
    const was = String(sev.props.value);
    pick(sev, was === "info" ? "warning" : "info");
    expect(p.api().isDirty()).toBe(true);
    pick(sev, was);
    expect(p.api().isDirty()).toBe(false);
    click(p.label("Edit Crash loop namespaces"));
    openNs(p, "al-inc-crashloop", "web");
    openNs(p, "al-exc-crashloop", "api");
    fire(one(p.root, "id", "al-inc-crashloop"), "onFocus");
    fire(one(p.root, "id", "al-exc-crashloop"), "onFocus");
    click(p.label("Done editing Crash loop namespaces"));
    expect(p.text()).toContain("only: web · except: api");
  });

  it("shows the assistant read-only to a cluster admin, with a way to the AI switch", async () => {
    const onOpenSetting = vi.fn();
    h.view = view({ ai: false, canManageBot: false, settings: settings({ chat: false, model: "", identity: { role: "editor", namespaces: ["a", "b"] } }) });
    const p = await mount({ props: { onOpenSetting } });
    const t = p.text();
    expect(t).toContain("AI assistant is off");
    expect(t).toContain("a, b");
    expect(t).toContain("first usable model");
    click(walk(p.root, (n) => n.tag === "button" && plain(n).includes("Open Server"))[0]!);
    expect(onOpenSetting).toHaveBeenCalledWith("feature-ai");
    dispose();
    h.view = view({ ai: false, canManageBot: false, settings: settings({ model: "m1", privateSecrets: true, secretsInChat: true, mmSecretsInChat: true }) });
    const q = await mount();
    expect(q.text()).toContain("all");
    expect(byProp(q.root, "class", "btn banner-jump")).toHaveLength(0);
  });
});

describe("channel cards", () => {
  it("adds, renames, switches off, retypes and removes a channel", async () => {
    vi.stubGlobal("document", { activeElement: null, querySelector: () => null, querySelectorAll: () => [], getElementById: () => null, addEventListener: vi.fn(), removeEventListener: vi.fn() });
    h.view = view({ channels: [] });
    const p = await mount({ embedded: true });
    p.section("channels");
    expect(p.text()).toContain("No alert channels configured");
    click(p.act(p.root, "add-channel"));
    await tick();
    const key = p.sections().find((s) => s.startsWith("channel:"))!.slice(8);
    expect(focused).toContain(`al-ch-name-${key}`);
    expect(p.text()).toContain("● new");
    const card = () => p.chan(key);
    const name = () => one(card(), "aria-label", "Channel name");
    type(name(), "New one");
    fire(name(), "onFocus");
    fire(name(), "onKeyDown", ev({ key: "Escape" }));
    click(p.act(card(), "toggle-channel"));
    expect(p.act(card(), "toggle-channel").props["aria-checked"]).toBe(false);
    expect((card().props.classList as Record<string, boolean>)["al-chan-off"]).toBe(true);
    pick(one(card(), "aria-label", "Channel type"), "mattermost");
    expect(card().props["data-channel-type"]).toBe("mattermost");
    click(p.act(card(), "test-channel"));
    expect(p.calls("test")).toEqual([]);
    click(p.act(card(), "remove-channel"));
    expect(p.sections().filter((s) => s.startsWith("channel:"))).toEqual([]);
    expect(p.api().isDirty()).toBe(false);
  });

  it("removes a saved channel and counts it as one change, and undo restores edited ones", async () => {
    const p = await mount();
    click(p.act(p.chan("tg"), "remove-channel"));
    expect(p.text()).toContain("1 change");
    click(p.act(p.root, "add-channel"));
    expect(p.text()).toContain("2 changes");
    const added = p.cursor().slice(8);
    p.press("u");
    expect(byProp(p.root, "data-channel", added)).toHaveLength(0);
    type(one(p.chan("mm"), "aria-label", "Channel name"), "zzz");
    fire(p.row("channel:mm"), "onClick", ev({ target: { closest: () => null } }));
    p.press("u");
    expect(one(p.chan("mm"), "aria-label", "Channel name").props.value).toBe("Ops MM");
    await p.api().save();
    expect((p.calls("putChannels")[0]![0] as { id?: string }[]).map((c) => c.id)).toEqual(["mm"]);
  });

  it("counts a reordering-free type change and restores a Telegram card with its defaults", async () => {
    h.view = view({ channels: [tg({ name: undefined as never, chatId: undefined }), mm({ name: "", apiUrl: undefined, channelId: undefined })] });
    const p = await mount();
    for (const id of ["tg", "mm"]) {
      type(one(p.chan(id), "aria-label", "Channel name"), "x");
      fire(p.row(`channel:${id}`), "onClick", ev({ target: { closest: () => null } }));
      p.press("u");
    }
    expect(p.api().isDirty()).toBe(false);
  });

  it("locks what the deployment file sets", async () => {
    h.view = view({
      channels: [
        tg({ source: "file", tokenSource: "file", linkSource: "file", nameSource: "file", receiveSource: "file", sendResolved: true }),
        mm({ source: "file", configSource: "file", channelSource: "file", tokenSource: "file", nameSource: "file", sendResolved: false }),
      ],
    });
    const p = await mount();
    for (const id of ["tg", "mm"]) {
      const card = p.chan(id);
      expect(one(card, "aria-label", "Channel name").props.disabled).toBe(true);
      expect(one(card, "aria-label", "Channel type").props.disabled).toBe(true);
      expect(p.act(card, "remove-channel").props.disabled).toBe(true);
      click(p.act(card, "remove-channel"));
      expect(flash).toHaveBeenLastCalledWith("Configured from deployment file; change or remove it there", "warn");
      pick(one(card, "aria-label", "Channel type"), "telegram");
      expect(flash).toHaveBeenLastCalledWith("Configured from deployment file; change or remove it there", "warn");
      expect(plain(one(card, "data-row", "sendResolved"))).toContain(id === "tg" ? "on" : "off");
    }
    click(p.act(p.chan("tg"), "toggle-receive"));
    expect(flash).toHaveBeenLastCalledWith("Configured from deployment file; change it there", "warn");
    expect(p.has(p.chan("tg"), "link-code")).toBe(false);
    expect(p.has(p.chan("mm"), "mm-link-code")).toBe(false);
    click(p.act(p.chan("tg"), "test-token"));
    click(p.act(p.chan("mm"), "mm-test"));
    await tick();
    expect(p.calls("token")).toEqual([["", "tg"]]);
    expect(p.calls("mm")).toEqual([[{ alertChannelId: "mm" }]]);
    expect(p.text()).toContain("ok · ");
  });

  it("shows a cluster admin the cards without the controls", async () => {
    h.view = view({ canManageBot: false, channels: [tg({ shadowedFields: ["token"] }), mm({ tokenSource: "file" }), mm({ id: "m2" })] });
    const p = await mount();
    for (const id of ["tg", "mm"]) expect(one(p.chan(id), "aria-label", "Channel name").props.disabled).toBe(true);
    expect(p.has(p.chan("tg"), "test-token")).toBe(false);
    expect(p.has(p.chan("mm"), "mm-test")).toBe(false);
    expect(p.has(p.chan("m2"), "mm-test")).toBe(false);
    expect(p.text()).toContain("saved (cannot edit)");
    expect(walk(p.chan("tg"), (n) => n.tag === "button" && plain(n) === "<Clear>")).toHaveLength(0);
    // the keys and buttons are refused too
    for (const [card, act] of [["tg", "toggle-channel"], ["tg", "remove-channel"], ["tg", "toggle-receive"]]) {
      click(p.act(p.chan(card!), act!));
      expect(flash).toHaveBeenLastCalledWith("Only members of k9w:super-admin can change this.", "warn");
    }
    pick(one(p.chan("tg"), "aria-label", "Channel type"), "mattermost");
    click(p.act(p.root, "add-channel"));
    expect(flash).toHaveBeenLastCalledWith("Only members of k9w:super-admin can change this.", "warn");
  });

  it("warns about values Helm hides and clears them", async () => {
    h.view = view({ channels: [tg({ shadowedFields: ["token", "chatId"] })] });
    const p = await mount();
    expect(plain(one(p.root, "data-shadowed-channel", "tg"))).toContain("Helm locks token, chatId");
    const clear = () => click(walk(p.chan("tg"), (n) => n.tag === "button" && plain(n) === "<Clear>")[0]!);
    const open = gate("shadowed");
    clear();
    clear();
    open();
    await tick();
    expect(p.calls("shadowed")).toEqual([["tg"]]);
    expect(flash).toHaveBeenLastCalledWith("cleared shadowed console alert fields", "ok");
    h.fail.shadowed = new Error("nope");
    clear();
    await tick();
    expect(flash).toHaveBeenLastCalledWith("clear shadowed fields: nope", "err");
    h.fail.shadowed = "text";
    clear();
    await tick();
    expect(flash).toHaveBeenLastCalledWith("clear shadowed fields: text", "err");
    delete h.fail.shadowed;
    const late = gate("shadowed");
    clear();
    dispose();
    late();
    await tick();
  });

  it("gives an overview row per channel that opens its section", async () => {
    h.view = view({
      channels: [
        tg({ id: "a", name: "", chatTitle: "Team" }),
        tg({ id: "b", chatTitle: "", chatId: "-5", enabled: false }),
        tg({ id: "c", chatTitle: "", chatId: "" }),
        mm({ id: "d" }),
        mm({ id: "e", apiUrl: "", channelId: "" }),
        mm({ id: "f", apiUrl: "https://only.example.com", channelId: "" }),
        mm({ id: "g", apiUrl: "", channelId: "cid" }),
      ],
    });
    const p = await mount({ embedded: true });
    p.section("channels");
    const rowText = (id: string) => plain(one(p.root, "data-channel-overview", id));
    expect(rowText("a")).toContain("aTelegramonTeam");
    expect(rowText("b")).toContain("off-5");
    expect(rowText("c")).toContain("not linked");
    expect(rowText("d")).toContain("https://chat.example.com · chan");
    expect(rowText("e")).toContain("not configured");
    expect(rowText("f")).toContain("https://only.example.com");
    expect(rowText("g")).toContain("cid");
    const btn = walk(one(p.root, "data-channel-overview", "d"), (n) => n.tag === "button")[0]!;
    fire(btn, "onMouseDown");
    click(btn);
    expect(p.cursor()).toBe("channel:d");
    p.section("channels");
    click(one(p.root, "data-channel-overview", "b"));
    expect(p.cursor()).toBe("channel:b");
  });

  it("switches Receive messages off, which needs a chat ID", async () => {
    h.view = view({ channels: [tg({ linked: false, chatId: "", canReadAllGroupMessages: false, botName: undefined })] });
    const p = await mount();
    const card = () => p.chan("tg");
    expect(p.text()).toContain("Privacy mode is on for this bot");
    click(p.act(card(), "toggle-receive"));
    expect(p.text()).toContain("send-only: needs a Chat ID");
    expect(p.text()).not.toContain("Privacy mode is on");
    expect(p.has(card(), "link-code")).toBe(false);
    expect(await p.api().save()).toContain("Ops TG:");
    type(one(card(), "aria-label", "Telegram chat ID"), "-100222");
    expect(await p.api().save()).toBeNull();
    expect((p.calls("putChannels")[0]![0] as object[])[0]).toMatchObject({ receive: false, chatId: "-100222" });
  });

  it("says what a chat is waiting for", async () => {
    h.view = view({ enabled: true, channels: [tg({ linked: false, chatId: "", botName: "b", canReadAllGroupMessages: false }), tg({ id: "t2", linked: true, chatTitle: "", chatId: "", linkedAt: undefined }), tg({ id: "t3", chatTitle: "", tokenSet: false, linked: false, tokenSource: undefined, lastError: "bad token", lastPoll: "2026-12-07T09:00:00Z", botName: "", tokenProblem: "token is unreadable" })] });
    const p = await mount();
    expect(plain(p.chan("tg"))).toContain("not linked to a group");
    expect(plain(p.chan("tg"))).toContain("Privacy mode is on for @b");
    expect(plain(p.chan("t2"))).toContain("linked to group");
    expect(plain(p.chan("t3"))).toContain("error: bad token");
    expect(plain(p.chan("t3"))).toContain("token is unreadable");
    expect(plain(p.chan("t3"))).toContain("paste a token from @BotFather");
    click(p.act(p.root, "add-channel"));
    const key = p.cursor().slice(8);
    expect(plain(p.chan(key))).toContain("save first to generate a link code");
    dispose();
    h.view = view({ enabled: false, channels: [tg({ linked: false, chatId: "" }), tg({ id: "env", tokenSource: "file", botName: "" })] });
    const q = await mount();
    click(q.label("Alerts enabled"));
    expect(plain(q.chan("tg"))).toContain("enable and save cluster Alerts for a link code");
    expect(plain(q.chan("env"))).toContain("set in deployment Secret");
  });

  it("replaces, clears, keeps and tests the bot token", async () => {
    const p = await mount();
    const card = () => p.chan("tg");
    click(p.act(card(), "token-clear"));
    expect(p.text()).toContain("cleared on Save");
    click(p.act(card(), "token-keep"));
    expect(p.text()).not.toContain("cleared on Save");
    click(p.act(card(), "token-replace"));
    await tick();
    expect(focused).toContain("al-ch-mm-tok-tg");
    const input = () => one(card(), "aria-label", "Telegram bot token");
    fire(input(), "onFocus");
    fire(input(), "onKeyDown", ev({ key: "Enter" }));
    expect(p.act(card(), "test-token").props.disabled).toBe(true);
    click(p.act(card(), "token-cancel"));
    expect(p.has(card(), "token-replace")).toBe(true);
    h.ret.token = { ok: false, ms: 1 };
    click(p.act(card(), "test-token"));
    expect(p.text()).toContain("testing bot token…");
    expect(plain(p.act(card(), "test-token"))).toBe("Testing…");
    await tick();
    expect(p.text()).toContain("token test failed");
    delete h.ret.token;
    h.fail.token = new Error("offline");
    click(p.act(card(), "token-replace"));
    type(input(), "1:a");
    click(p.act(card(), "test-token"));
    await tick();
    expect(p.text()).toContain("offline (current token unchanged)");
  });

  it("drops a token test answer that is out of date", async () => {
    for (const fail of [false, true]) {
      h.fail = fail ? { token: new Error("late") } : {};
      const p = await mount();
      const open = gate("token");
      click(p.act(p.chan("tg"), "test-token"));
      click(p.act(p.chan("tg"), "token-replace"));
      open();
      await tick();
      expect(byProp(p.root, "data-token-test-state")).toHaveLength(0);
      dispose();
    }
  });

  it("shows a token field when there is none yet, and says when keys cannot be stored", async () => {
    h.view = view({ tokenStorable: false, channels: [tg({ tokenSet: false, tokenSource: undefined }), mm({ tokenSet: false, tokenSource: undefined })] });
    const p = await mount();
    expect(p.text()).toContain("Unavailable without encryption key");
    click(p.act(p.root, "add-channel"));
    const key = p.cursor().slice(8);
    expect(plain(p.chan(key))).toContain("Unavailable without encryption key");
    dispose();
    h.view = view({ channels: [] });
    const q = await mount();
    click(q.act(q.root, "add-channel"));
    const k2 = q.cursor().slice(8);
    const input = one(q.chan(k2), "aria-label", "Telegram bot token");
    type(input, "1:a");
    expect(q.act(q.chan(k2), "test-token").props.disabled).toBe(false);
    click(q.act(q.chan(k2), "test-token"));
    await tick();
    expect(q.calls("token")).toEqual([["1:a", undefined]]);
    h.ret.token = { ok: true, botName: "n", ms: 2 };
    click(q.act(q.chan(k2), "test-token"));
    await tick();
    expect(q.text()).toContain("ok · @n (2 ms)");
  });

  it("copies the Helm line of a group that moved", async () => {
    vi.useFakeTimers();
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    h.view = view({ channels: [tg({ migratedTo: "-100999" })] });
    const p = await mount();
    const btn = () => p.act(p.chan("tg"), "copy-helm-chat-id");
    click(btn());
    await tick();
    click(btn());
    await tick();
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining("alerts.telegram.clusters.prod.chatId=-100999"));
    expect(plain(btn())).toBe("Copied");
    await vi.advanceTimersByTimeAsync(2000);
    expect(plain(btn())).toBe("Copy");
    writeText.mockRejectedValueOnce(new Error("no"));
    click(btn());
    await tick();
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("Could not copy"), "warn");
    flash.mockClear();
    vi.stubGlobal("navigator", {});
    click(btn());
    vi.stubGlobal("navigator", undefined);
    click(btn());
    expect(flash).not.toHaveBeenCalled();
  });
});

describe("groups the bot sees", () => {
  const chats: TelegramChatsView = {
    tokenOk: true,
    receive: true,
    linked: { member: "administrator", seen: true },
    chats: [
      { id: "-100111", title: "Ops", member: "member", lastSeen: "2026-12-07T09:00:00Z" },
      { id: "-100222", title: "", member: "kicked" },
      { id: "-100333", title: "Old", migratedTo: "-100444" },
    ],
  } as TelegramChatsView;

  it("lists them with the bot's status and fills the chat ID from one", async () => {
    h.ret.chats = chats;
    const p = await mount();
    const seen = () => one(p.root, "data-tg-seen", "tg");
    expect(plain(seen())).toContain("Ops -100111 · bot is member · ");
    expect(plain(seen())).toContain("(no title)");
    expect(plain(seen())).toContain("moved to -100444");
    expect(plain(one(p.root, "data-tg-checklist", "tg"))).toContain("✓");
    const use = (id: string) => walk(one(p.root, "data-seen-chat", id), (n) => n.props["data-act"] === "use-chat")[0]!;
    expect(use("-100111").props.disabled).toBe(true);
    expect(byProp(one(p.root, "data-seen-chat", "-100333"), "data-act", "use-chat")).toHaveLength(0);
    click(use("-100222"));
    expect(one(p.chan("tg"), "aria-label", "Telegram chat ID").props.value).toBe("-100222");
    expect(flash).toHaveBeenLastCalledWith("chat ID -100222 filled in; Save to apply", "info");
  });

  it("says when the list is empty", async () => {
    h.ret.chats = { tokenOk: true, receive: true, chats: [] };
    const p = await mount();
    expect(p.text()).toContain("none yet: add the bot to the group");
    dispose();
    h.ret.chats = { tokenOk: true, receive: false, chats: [] };
    const q = await mount();
    expect(q.text()).toContain("none: a send-only channel never reads its bot");
  });

  it("tests a typed chat ID before Save", async () => {
    h.ret.chats = chats;
    const p = await mount();
    const input = () => one(p.chan("tg"), "aria-label", "Telegram chat ID");
    expect(p.has(p.chan("tg"), "test-chat")).toBe(false);
    type(input(), "-100222");
    expect(byProp(p.root, "data-tg-checklist", "tg")).toHaveLength(0);
    delete h.ret.chats;
    const open = gate("chats");
    click(p.act(p.chan("tg"), "test-chat"));
    expect(plain(one(p.root, "data-tg-chat-test", "tg"))).toContain("testing chat -100222…");
    open();
    await tick();
    expect(p.calls("chats").at(-1)).toEqual(["tg", "-100222"]);
    expect(byProp(p.root, "data-tg-checklist", "tg")).toHaveLength(1);
    h.fail.chats = new Error("chat not found");
    type(input(), "-100555");
    click(p.act(p.chan("tg"), "test-chat"));
    await tick();
    expect(plain(one(p.root, "data-tg-chat-test", "tg"))).toContain("chat not found");
    h.fail.chats = "plain failure";
    click(p.act(p.chan("tg"), "test-chat"));
    await tick();
    expect(p.text()).toContain("plain failure");
  });

  it("drops the answer for a chat ID that was changed meanwhile", async () => {
    for (const fail of [false, true]) {
      h.fail = {};
      const p = await mount();
      if (fail) h.fail.chats = new Error("late");
      const input = () => one(p.chan("tg"), "aria-label", "Telegram chat ID");
      type(input(), "-100222");
      const open = gate("chats");
      click(p.act(p.chan("tg"), "test-chat"));
      type(input(), "-100333");
      open();
      await tick();
      expect(byProp(p.root, "data-tg-chat-test", "tg")).toHaveLength(0);
      dispose();
    }
  });
});

describe("Mattermost-compatible card", () => {
  it("edits its fields, with a hint for the WebSocket URL and errors under the wrong field", async () => {
    h.view = view({ channels: [mm({ apiUrl: "", channelId: "", tokenSet: false, configured: false, state: undefined, channelName: undefined, wsUrl: "" })] });
    const p = await mount();
    const field = (l: string) => one(p.chan("mm"), "aria-label", `Mattermost-compatible ${l}`);
    expect(field("WebSocket URL").props.placeholder).toBe("wss://chat.example.com/api/v4/websocket");
    for (const l of ["API URL", "WebSocket URL", "channel ID", "bot token"]) {
      fire(field(l), "onFocus");
      expect(p.cursor()).toBe("channel:mm");
      fire(field(l), "onKeyDown", ev({ key: "Enter" }));
    }
    type(field("API URL"), "http://remote.example.com");
    type(field("WebSocket URL"), "http://x");
    type(field("channel ID"), "short");
    expect(field("API URL").props["aria-invalid"]).toBe(true);
    expect(field("WebSocket URL").props["aria-invalid"]).toBe(true);
    expect(field("channel ID").props["aria-invalid"]).toBe(true);
    click(p.act(p.chan("mm"), "mm-test"));
    await tick();
    expect(p.calls("mm")).toEqual([]);
    expect(plain(one(p.root, "data-mm-test-state", "err"))).not.toBe("");
  });

  it("tests the typed connection and shows the result", async () => {
    const p = await mount();
    const card = () => p.chan("mm");
    type(one(card(), "aria-label", "Mattermost-compatible WebSocket URL"), "wss://ws.example.com");
    click(p.act(card(), "mm-token-replace"));
    await tick();
    type(one(card(), "aria-label", "Mattermost-compatible bot token"), "tok");
    const open = gate("mm");
    click(p.act(card(), "mm-test"));
    expect(plain(one(p.root, "data-mm-test-state", "running"))).toContain("testing Mattermost-compatible connection…");
    expect(plain(p.act(card(), "mm-test"))).toBe("Testing…");
    open();
    await tick();
    expect(p.calls("mm")[0]![0]).toEqual({ apiUrl: "https://chat.example.com", wsUrl: "wss://ws.example.com", channelId: "chan000000000000000alerts0", token: "tok", alertChannelId: "mm" });
    expect(byProp(p.root, "data-mm-test-state", "ok")).toHaveLength(1);
    h.fail.mm = new Error("tls");
    click(p.act(card(), "mm-test"));
    await tick();
    expect(plain(one(p.root, "data-mm-test-state", "err"))).toBe("tls");
    click(p.act(card(), "mm-token-cancel"));
    delete h.fail.mm;
    click(p.act(card(), "mm-test"));
    await tick();
    expect(p.calls("mm").at(-1)![0]).not.toHaveProperty("token");
  });

  it("tests a new channel without an id, token and optional fields", async () => {
    h.view = view({ channels: [] });
    const p = await mount();
    click(p.act(p.root, "add-channel"));
    const key = p.cursor().slice(8);
    pick(one(p.chan(key), "aria-label", "Channel type"), "mattermost");
    type(one(p.chan(key), "aria-label", "Mattermost-compatible API URL"), "https://c.example.com");
    type(one(p.chan(key), "aria-label", "Mattermost-compatible bot token"), "tok");
    click(p.act(p.chan(key), "mm-test"));
    await tick();
    expect(p.calls("mm")).toEqual([[{ apiUrl: "https://c.example.com", token: "tok" }]]);
  });

  it("drops late answers of a connection test", async () => {
    for (const file of [false, true]) {
      for (const fail of [false, true]) {
        h.view = view({ channels: [mm(file ? { configSource: "file", tokenSource: "file" } : {})] });
        h.fail = fail ? { mm: new Error("late") } : {};
        const p = await mount();
        const open = gate("mm");
        click(p.act(p.chan("mm"), "mm-test"));
        dispose();
        open();
        await tick();
        expect(p.text()).not.toContain("late");
      }
    }
  });

  it("reports a failing test of a channel set in the file", async () => {
    h.view = view({ channels: [mm({ configSource: "file", tokenSource: "file" })] });
    h.fail.mm = new Error("no route");
    const p = await mount();
    click(p.act(p.chan("mm"), "mm-test"));
    await tick();
    expect(plain(one(p.root, "data-mm-test-state", "err"))).toBe("no route");
  });

  it("shows the connection state", async () => {
    h.view = view({ channels: [mm({ state: "error" as never, lastError: "401" }), mm({ id: "m2", configured: false, state: "off" as never, channelName: "", channelId: "cid" })] });
    const p = await mount();
    expect(one(p.chan("mm"), "data-mm-state")).toBeTruthy();
    expect(plain(p.chan("m2"))).toContain("channel #cid");
  });
});

describe("standalone dialog", () => {
  it("closes at once when clean and asks before it throws away changes", async () => {
    const onCancel = vi.fn();
    const root = createNode("root");
    Object.assign(document, { querySelectorAll: () => [] });
    dispose = render(() => createComponent(ClusterAlertsDialog as never, { cluster: { id: "prod", displayName: "prod" }, onCancel, onFlash: flash } as never), root);
    await tick();
    const escape = () => fire(walk(root, (n) => n.props["data-modal"] !== undefined)[0]!, "onKeyDown", ev({ key: "Escape" }));
    escape();
    expect(onCancel).toHaveBeenCalledTimes(1);
    type(one(root, "id", "al-in-max"), "30");
    escape();
    expect(onCancel).toHaveBeenCalledTimes(1);
    expect(plain(root)).toMatch(/discard/i);
  });
});

describe("switch section", () => {
  const show = async (over: Partial<AlertsView>, inCluster: boolean) => {
    h.view = view(over);
    const root = createNode("root");
    dispose = render(
      () =>
        createComponent(EnvCtx.Provider as never, {
          value: { me: { inCluster } },
          get children() {
            return createComponent(ClusterAlertsPanel as never, { cluster: { id: "prod" } } as never);
          },
        } as never),
      root,
    );
    await tick();
    return { root, text: () => plain(root) };
  };

  it("names Helm as the source of the default for an in-cluster install", async () => {
    const s = await show({ primary: true, enabledSource: "deployment", deploymentEnabled: true }, true);
    expect(s.text()).toContain("Helm default on");
    expect(byProp(s.root, "data-helm-rbac-warn")).toHaveLength(0);
    dispose();
    const local = await show({ primary: true, enabledSource: "deployment", deploymentEnabled: true }, false);
    expect(local.text()).toContain("deployment default on");
  });

  it("warns that the chart may lack RBAC when alerts are on over a Helm default of off", async () => {
    const s = await show({ primary: true, enabledSource: "web", deploymentEnabled: false }, true);
    expect(s.text()).toContain("Helm default off");
    expect(byProp(s.root, "data-helm-rbac-warn", "alerts")).toHaveLength(1);
    dispose();
    const d = await show({ primary: false, enabledSource: "default", deploymentEnabled: false, channels: [tg({ tokenSet: false, tokenSource: undefined }), mm({ tokenSet: false, tokenSource: undefined })] }, true);
    expect(d.text()).toContain("default off");
    expect(d.text()).not.toContain("alerts.enabled=false");
  });

  it("shows empty thresholds and namespace lists as such", async () => {
    const s = settings();
    s.rules.podfailed = { enabled: true } as never;
    const p = await show({ settings: s }, false);
    expect(one(p.root, "id", "al-th-podfailed").props.value).toBe("");
    click(one(p.root, "aria-label", "Edit Pod failed namespaces"));
    expect(plain(one(p.root, "id", "al-inc-podfailed"))).toContain("only ns (all)");
    expect(plain(one(p.root, "id", "al-exc-podfailed"))).toContain("not ns (none)");
  });
});

describe("remaining panel actions", () => {
  it("saves nothing quietly in a tab without changes", async () => {
    const p = await mount({ embedded: true });
    expect(await p.api().save()).toBeNull();
    expect(flash).not.toHaveBeenCalled();
  });

  it("passes on a passing token test without a bot name", async () => {
    const p = await mount();
    click(p.act(p.chan("tg"), "token-replace"));
    type(p.label("Telegram bot token"), "1:a");
    const open = gate("putChannels");
    const saving = p.api().save();
    await tick();
    expect(plain(one(p.root, "data-token-test-state", "ok"))).toContain("ok (5 ms)");
    open();
    await saving;
  });

  it("saves a new channel that has no token yet without testing one", async () => {
    h.view = view({ channels: [] });
    const p = await mount();
    click(p.act(p.root, "add-channel"));
    expect(await p.api().save()).toBeNull();
    expect(p.calls("token")).toEqual([]);
    expect(p.calls("putChannels")).toHaveLength(1);
  });

  it("asks to unlink a nameless channel with U, and tests the chat field's focus", async () => {
    h.view = view({ channels: [tg({ name: "" })] });
    const p = await mount();
    fire(one(p.chan("tg"), "aria-label", "Telegram chat ID"), "onFocus");
    expect(p.cursor()).toBe("channel:tg");
    p.press("U");
    expect(p.text()).toContain("to Ops team");
  });

  it("mutes from the silences section of a tab", async () => {
    h.view = view({ openObjects: [{ kind: "crashloop", namespace: "a", name: "b" }] });
    h.ret = {};
    const p = await mount({ embedded: true });
    p.section("silences");
    pick(p.label("Alert to mute"), "crashloop|a/b");
    h.fail.mute = new Error("refused");
    click(walk(p.root, (n) => n.tag === "button" && plain(n).trim() === "<Mute>")[0]!);
    await tick();
    expect(flash).toHaveBeenLastCalledWith("refused", "err");
  });
});

describe("panel state", () => {
  const storeOf = async (props: Record<string, unknown> = {}) => {
    let store!: AlertsPanelStore;
    createRoot((d) => {
      dispose = d;
      store = createAlertsPanelStore({ cluster: { id: "prod" }, onFlash: flash, ...props } as never);
    });
    await tick();
    return store;
  };

  it("ignores actions on a channel that does not exist", async () => {
    const s = await storeOf();
    s.removeChannel("nope");
    s.setChannelTypeForRow("nope", "mattermost");
    s.toggleChannelEnabled("nope");
    s.toggleChannelReceive("nope");
    s.toggleChannelReceive("mm");
    s.toggleClearChannelToken("nope");
    await s.runChannelTokenTest("nope");
    await s.runChannelTokenTest("mm");
    await s.runChannelMmTest("nope");
    await s.runChannelMmTest("tg");
    await s.doUnlink();
    expect(s.changeCount()).toBe(0);
    expect(h.calls.map((c) => c[0]).filter((c) => c === "token" || c === "mm" || c === "unlink")).toEqual([]);
    expect(s.canSendTest("nope")).toBe(false);
  });

  it("ignores actions while the settings are not read yet", async () => {
    gate("view");
    const s = await storeOf();
    await s.doLinkCode("telegram");
    s.askUnlink("telegram");
    await s.doTest();
    s.undoRow("enabled");
    s.resetRowToDefault("enabled");
    expect(s.canSendTest()).toBe(false);
    expect(s.settings()).toBeNull();
    expect(s.changeCount()).toBe(0);
    expect(h.calls.map((c) => c[0])).toEqual(["namespaces", "view"]);
  });

  it("judges a link code and an unlink by the cluster's settings when no channel is named", async () => {
    h.view = view({ linkSource: "file" });
    const s = await storeOf();
    await s.doLinkCode();
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("set in the deployment"), "warn");
    s.askUnlink();
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("set in the deployment"), "warn");
    dispose();
    h.view = view({ linkSource: "web", linked: false });
    const t = await storeOf();
    t.askUnlink();
    expect(flash).toHaveBeenLastCalledWith("no group is linked", "warn");
    await t.doLinkCode();
    expect(h.calls.filter((c) => c[0] === "code")).toEqual([["code", "telegram", undefined]]);
    dispose();
    h.view = view({ linked: true });
    const u = await storeOf();
    u.askUnlink();
    expect(u.unlinking()).toEqual({ channel: "telegram", channelId: undefined, label: "Telegram group" });
    await u.doUnlink();
    expect(h.calls.filter((c) => c[0] === "unlink")).toEqual([["unlink", "telegram", undefined]]);
  });

  it("clears the code of an unnamed channel once it links, and unlinks all drafts of a type", async () => {
    vi.useFakeTimers();
    h.view = view({ channels: [tg({ linked: false })] });
    const s = await storeOf();
    await s.doLinkCode("telegram");
    expect(s.code()?.code).toBe("ABCD2345");
    h.view = view({ channels: [tg()] });
    await s.load();
    expect(s.code()).toBeNull();
    s.updateChannel("tg", { name: "x" });
    s.askUnlink("telegram");
    await s.doUnlink();
    expect(s.channels()[0]!.chatId).toBe("");
  });

  it("keeps the code while the channel has not changed, also when there is no channel", async () => {
    h.view = view({ channels: [] });
    const s = await storeOf();
    await s.doLinkCode("telegram");
    await s.load();
    expect(s.code()?.code).toBe("ABCD2345");
  });

  it("marks a relinked Mattermost-compatible channel as done", async () => {
    h.view = view({ channels: [mm({ linkedAt: "a" })] });
    const s = await storeOf();
    await s.doLinkCode("mattermost", "mm");
    expect(s.code()).not.toBeNull();
    h.view = view({ channels: [mm({ linkedAt: "b" })] });
    await s.load();
    expect(s.code()).toBeNull();
  });

  it("warns about a default name by the cluster id of the answer", async () => {
    h.view = view({ cluster: "prod", displayName: "prod" });
    const s = await storeOf({ cluster: { id: "" } });
    expect(s.defaultNameWarn()).toBe(true);
  });

  it("validates a send-only or unknown draft only where it applies", async () => {
    const s = await storeOf();
    const draft = s.channels()[1]!;
    expect(s.channelErrors({ ...draft, type: "other" as never })).toEqual({});
    expect(s.isChannelDirty({ ...draft, type: "other" as never, id: "mm" })).toBe(true);
  });

  it("puts the model back on undo and reset", async () => {
    const s = await storeOf();
    s.editSettings((x) => void (x.model = "m1"));
    s.undoRow("model");
    expect(s.settings()!.model).toBe("");
    s.editSettings((x) => void (x.model = "m1"));
    s.resetRowToDefault("model");
    expect(s.settings()!.model).toBe("");
    s.undoRow("channel:tg");
    s.undoRow("nothing" as never);
    s.resetRowToDefault("nothing" as never);
  });

  it("says a routing save failed with a toast in the dialog", async () => {
    const s = await storeOf();
    await s.routing.load();
    s.routing.editForm((f) => void (f.route.groupWait = "1m"));
    h.fail.amPut = new ApiError(400, "400", "bad route");
    expect(await s.save()).toBe("routing: bad route");
    expect(flash).toHaveBeenLastCalledWith("routing: bad route", "err");
    delete h.fail.amPut;
    expect(await s.save()).toBeNull();
    expect(flash).toHaveBeenLastCalledWith("routing configuration saved", "ok");
    expect(h.calls.filter((c) => c[0] === "putSettings")).toHaveLength(0);
  });
});

describe("corner cases of the channel drafts", () => {
  const storeOf = async () => {
    let store!: AlertsPanelStore;
    createRoot((d) => {
      dispose = d;
      store = createAlertsPanelStore({ cluster: { id: "prod" }, onFlash: flash });
    });
    await tick();
    return store;
  };

  it("counts a draft of a channel the server no longer has, or of a type it does not know", async () => {
    h.view = view({ channels: [tg({ type: "other" as never })] });
    const s = await storeOf();
    const d = s.channels()[0]!;
    expect(s.isChannelDirty(d)).toBe(false);
    expect(s.isChannelDirty({ ...d, id: "gone" })).toBe(true);
  });

  it("adds a channel and edits tokens without a DOM to focus", async () => {
    const s = await storeOf();
    vi.stubGlobal("document", undefined);
    s.addChannel();
    s.cancelEditChannelToken("tg");
    s.startEditChannelToken("mm");
    await tick();
    expect(s.channels()).toHaveLength(3);
    expect(s.chEditingToken()).toEqual({ tg: false, mm: true });
  });

  it("shows the errors of a file-configured channel only where it can be changed", async () => {
    h.view = view({ channels: [mm({ configSource: "file", apiUrl: undefined, channelId: "", tokenSet: false })] });
    const p = await mount();
    type(one(p.chan("mm"), "aria-label", "Mattermost-compatible channel ID"), "short");
    expect(await p.api().save()).toContain("Ops MM:");
    expect(one(p.chan("mm"), "aria-label", "Mattermost-compatible channel ID").props["aria-invalid"]).toBe(true);
    expect(one(p.chan("mm"), "aria-label", "Mattermost-compatible API URL").props["aria-invalid"]).toBe(false);
    expect(one(p.chan("mm"), "aria-label", "Mattermost-compatible bot token").props["aria-invalid"]).toBe(true);
    type(one(p.chan("mm"), "aria-label", "Mattermost-compatible channel ID"), "");
    type(one(p.chan("mm"), "aria-label", "Mattermost-compatible bot token"), "tok");
    expect(one(p.chan("mm"), "aria-label", "Mattermost-compatible bot token").props["aria-invalid"]).toBe(false);
  });

  it("offers the console's on/off as an override of a deployment that says on", async () => {
    h.view = view({ enabledSource: "web", deploymentEnabled: true });
    const p = await mount();
    expect(plain(p.root)).toContain("shadows flag: on");
  });
});

describe("Mattermost test where no token may be stored", () => {
  it("sends the connection without the typed token", async () => {
    h.view = view({ tokenStorable: false, channels: [mm({ storable: false })] });
    const p = await mount();
    click(p.act(p.chan("mm"), "mm-test"));
    await tick();
    expect(p.calls("mm")[0]![0]).toMatchObject({ alertChannelId: "mm" });
    expect(p.calls("mm")[0]![0]).not.toHaveProperty("token");
  });
});
