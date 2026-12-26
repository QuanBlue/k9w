// Per-cluster Alerts settings panel & dialog (ClusterAlertsPanel.tsx / ClusterAlertsDialog.tsx).
// Covers multi-channel CRUD (Telegram & Mattermost-compatible), Save/Discard with step-up,
// write-only per-channel secrets, linking, unlinking, per-channel tests, validation,
// super-admin vs cluster-admin permissions, keyboard navigation, and delivery logs.
import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import {
  defaultRule,
  KINDS,
  type AlertChannelInput,
  type AlertChannelView,
  type AlertObject,
  type AlertSettings,
  type AlertSettingsPatch,
  type AlertsView,
  type MattermostTestInput,
  type MattermostTestResult,
  type MuteDuration,
  type TelegramChatsView,
  type TokenTestResult,
} from "./api";
import { CHANNEL_TYPE_OPTIONS } from "./mattermost";
import { visibleRows } from "./shared";

const h = vi.hoisted(() => ({
  views: {} as Record<string, AlertsView | Error>,
  namespaces: ["default", "kube-system", "web", "api"],
  nsCalls: [] as string[],
  viewGate: null as Promise<void> | null,
  viewReads: [] as [string, unknown][],
  channelPuts: [] as [string, AlertChannelInput[]][],
  puts: [] as [string, AlertSettingsPatch][],
  switches: [] as [string, boolean][],
  tokenTests: [] as [string, string, string | undefined][],
  tokenTestResult: { ok: true, botName: "k9w_bot", ms: 25 } as TokenTestResult,
  tokenTestGate: null as Promise<void> | null,
  mmTests: [] as [string, MattermostTestInput][],
  mmTestResult: { ok: true, botName: "bot_k9w", channelName: "alerts" } as MattermostTestResult,
  codes: [] as [string, string | undefined, string | undefined][],
  unlinks: [] as [string, string | undefined, string | undefined][],
  tests: [] as [string, string | undefined][],
  mutes: [] as [string, AlertObject & { duration: MuteDuration }][],
  unmutes: [] as [string, AlertObject][],
  stepUps: 0,
  refuseStepUp: null as Error | null,
  refuseCall: null as { fn: string; err: Error } | null,
  tgChats: {} as Record<string, TelegramChatsView>,
  tgChatsCalls: [] as [string, string][],
}));

vi.mock("../../api", async (orig) => {
  const real = await orig<typeof import("../../api")>();
  return {
    ...real,
    getNamespaces: async (o?: { cluster?: string }) => {
      h.nsCalls.push(o?.cluster ?? "");
      if (h.refuseCall?.fn === "namespaces") throw h.refuseCall.err;
      return [...h.namespaces];
    },
  };
});

vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  return {
    ...real,
    getClusterAlerts: async (cluster: string, o: unknown) => {
      h.viewReads.push([cluster, o]);
      if (h.viewGate) await h.viewGate;
      const v = h.views[cluster];
      if (v instanceof Error) throw v;
      return structuredClone(v);
    },
    muteClusterAlert: async (cluster: string, body: AlertObject & { duration: MuteDuration }) => {
      h.mutes.push([cluster, body]);
    },
    unmuteClusterAlert: async (cluster: string, body: AlertObject) => {
      if (h.refuseCall?.fn === "unmute") throw h.refuseCall.err;
      h.unmutes.push([cluster, body]);
      const v = h.views[cluster] as AlertsView;
      v.muted = v.muted?.filter((m) => m.kind !== body.kind || m.namespace !== body.namespace || m.name !== body.name);
    },
    setClusterAlertsEnabled: async (cluster: string, on: boolean) => {
      if (h.refuseCall?.fn === "enabled") throw h.refuseCall.err;
      h.switches.push([cluster, on]);
      const cur = h.views[cluster] as AlertsView;
      const next = { ...cur, enabled: on, enabledSource: "web" as const };
      h.views[cluster] = next;
      return structuredClone(next);
    },
    putClusterAlertChannels: async (cluster: string, channels: AlertChannelInput[]) => {
      if (h.refuseCall?.fn === "putChannels") throw h.refuseCall.err;
      h.channelPuts.push([cluster, structuredClone(channels)]);
      const cur = h.views[cluster] as AlertsView;
      const prevById = new Map((cur.channels ?? []).map((c) => [c.id, c]));
      const nextChannels: AlertChannelView[] = channels.map((c, idx) => {
        const id = c.id || `ch-${idx + 1}`;
        const prev = prevById.get(id);
        if (c.type === "telegram") {
          const tokenSet = c.clearToken ? false : Boolean(c.token || prev?.tokenSet);
          let linked = prev?.linked ?? false;
          let linkSource = prev?.linkSource ?? "";
          let chatId = prev?.chatId;
          let chatTitle = prev?.chatTitle;
          let linkedAt = prev?.linkedAt;
          if (c.chatId !== undefined) {
            const trimmed = c.chatId.trim();
            if (trimmed === "") {
              linked = false;
              linkSource = "";
              chatId = undefined;
              chatTitle = undefined;
              linkedAt = undefined;
            } else {
              linked = true;
              linkSource = "web";
              chatId = trimmed;
              chatTitle = trimmed === prev?.chatId ? prev.chatTitle : trimmed;
              linkedAt = trimmed === prev?.chatId ? prev.linkedAt : "2026-12-13T10:00:00Z";
            }
          }
          return {
            id,
            name: c.name ?? "",
            type: "telegram",
            enabled: c.enabled,
            source: prev?.source ?? "web",
            storable: prev?.storable ?? true,
            tokenSet,
            tokenSource: tokenSet ? (prev?.tokenSource ?? "web") : undefined,
            linked,
            linkSource,
            chatId,
            chatTitle,
            linkedAt,
            botName: prev?.botName ?? (tokenSet ? "k9w_bot" : ""),
            receive: c.receive ?? prev?.receive,
            receiveSource: prev?.receiveSource,
          };
        }
        const tokenSet = Boolean(c.token || prev?.tokenSet);
        return {
          id,
          name: c.name ?? "",
          type: "mattermost",
          enabled: c.enabled,
          source: prev?.source ?? "web",
          storable: prev?.storable ?? true,
          configured: tokenSet && Boolean(c.apiUrl || prev?.apiUrl),
          configSource: prev?.configSource ?? "web",
          channelSource: prev?.channelSource ?? "web",
          tokenSet,
          apiUrl: c.apiUrl ?? prev?.apiUrl ?? "",
          wsUrl: c.wsUrl ?? prev?.wsUrl ?? "",
          channelId: c.channelId ?? "",
          channelName: c.channelId ? (prev?.channelName ?? "ops-alerts") : "",
          botName: prev?.botName ?? "bot_k9w",
          state: c.enabled ? "ok" : "off",
        };
      });
      const firstTG = nextChannels.find((c) => c.type === "telegram");
      const next: AlertsView = {
        ...cur,
        channels: nextChannels,
        tokenSet: Boolean(firstTG?.tokenSet),
        tokenSource: firstTG?.tokenSource,
        linked: Boolean(firstTG?.linked),
        chatTitle: firstTG?.chatTitle,
      };
      h.views[cluster] = next;
      return structuredClone(next);
    },
    testClusterAlertToken: async (cluster: string, tok: string, channelId?: string) => {
      h.tokenTests.push([cluster, tok, channelId]);
      if (h.tokenTestGate) await h.tokenTestGate;
      if (h.refuseCall?.fn === "testToken") throw h.refuseCall.err;
      return structuredClone(h.tokenTestResult);
    },
    putClusterAlertSettings: async (cluster: string, patch: AlertSettingsPatch) => {
      if (h.refuseCall?.fn === "settings") throw h.refuseCall.err;
      h.puts.push([cluster, structuredClone(patch)]);
      const cur = h.views[cluster] as AlertsView;
      const merged: AlertSettings = {
        ...cur.settings,
        ...(patch.rules ? { rules: { ...cur.settings.rules, ...patch.rules } as AlertSettings["rules"] } : {}),
        ...(patch.repeatHours !== undefined ? { repeatHours: patch.repeatHours } : {}),
        ...(patch.maxPerHour !== undefined ? { maxPerHour: patch.maxPerHour } : {}),
        ...(patch.sendResolved !== undefined ? { sendResolved: patch.sendResolved } : {}),
        ...(patch.chat !== undefined ? { chat: patch.chat } : {}),
        ...(patch.privateSecrets !== undefined ? { privateSecrets: patch.privateSecrets } : {}),
        ...(patch.secretsInChat !== undefined ? { secretsInChat: patch.secretsInChat } : {}),
        ...(patch.mmSecretsInChat !== undefined ? { mmSecretsInChat: patch.mmSecretsInChat } : {}),
        ...(patch.identity !== undefined ? { identity: patch.identity } : {}),
        ...(patch.model !== undefined ? { model: patch.model } : {}),
      };
      h.views[cluster] = { ...cur, settings: merged };
      return structuredClone(merged);
    },
    newClusterLinkCode: async (cluster: string, channel?: "telegram" | "mattermost", channelId?: string) => {
      if (h.refuseCall?.fn === "link") throw h.refuseCall.err;
      h.codes.push([cluster, channel, channelId]);
      return { code: "ABCD2345", expires: "2026-12-07T10:10:00Z" };
    },
    unlinkClusterGroup: async (cluster: string, channel?: "telegram" | "mattermost", channelId?: string) => {
      if (h.refuseCall?.fn === "unlink") throw h.refuseCall.err;
      h.unlinks.push([cluster, channel, channelId]);
      const cur = h.views[cluster] as AlertsView;
      const nextChannels = (cur.channels ?? []).map((c) => {
        if (channelId && c.id !== channelId) return c;
        if (c.type === "mattermost") return { ...c, channelId: "", channelName: "", linkedAt: "" };
        return { ...c, linked: false, chatId: "", chatTitle: "" };
      });
      h.views[cluster] = { ...cur, channels: nextChannels };
    },
    sendClusterAlertTest: async (cluster: string, channelId?: string) => {
      if (h.refuseCall?.fn === "test") throw h.refuseCall.err;
      h.tests.push([cluster, channelId]);
    },
    getTelegramChats: async (cluster: string, channelId: string) => {
      h.tgChatsCalls.push([cluster, channelId]);
      const v = h.tgChats[channelId];
      if (!v) throw new ApiError(404, "unknown_channel", "no such channel");
      return structuredClone(v);
    },
    testClusterMattermost: async (cluster: string, body: MattermostTestInput = {}) => {
      h.mmTests.push([cluster, structuredClone(body)]);
      if (h.refuseCall?.fn === "testMm") throw h.refuseCall.err;
      return structuredClone(h.mmTestResult);
    },
  };
});

vi.mock("../../auth/stepup", () => ({
  withStepUp: async <T>(fn: () => Promise<T>): Promise<T> => {
    h.stepUps++;
    if (h.refuseStepUp) throw h.refuseStepUp;
    return fn();
  },
}));

import { ClusterAlertsDialog, ClusterAlertsPanel, type ClusterAlertsPanelHandle } from "./ClusterAlertsDialog";

const makeSettings = (over: Partial<AlertSettings> = {}): AlertSettings => ({
  rules: Object.fromEntries(KINDS.map((k) => [k, defaultRule(k)])) as AlertSettings["rules"],
  repeatHours: 4,
  maxPerHour: 20,
  chat: true,
  identity: { role: "viewer", namespaces: [] },
  model: "",
  ...over,
});

const defaultTGChannel = (over: Partial<AlertChannelView> = {}): AlertChannelView => ({
  id: "telegram",
  name: "Ops TG",
  type: "telegram",
  enabled: true,
  source: "web",
  storable: true,
  tokenSet: true,
  tokenSource: "web",
  linked: true,
  linkSource: "web",
  chatId: "-1001234567890",
  chatTitle: "Ops team",
  linkedAt: "2026-12-07T09:00:00Z",
  botName: "k9w_bot",
  lastPoll: "2026-12-07T09:30:00Z",
  ...over,
});

const defaultMMChannel = (over: Partial<AlertChannelView> = {}): AlertChannelView => ({
  id: "mattermost",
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
  wsUrl: "wss://chat.example.com/api/v4/websocket",
  channelId: "chan000000000000000alerts0",
  channelName: "ops-alerts",
  linkedAt: "2026-12-12T09:00:00Z",
  botName: "bot_k9w",
  state: "ok",
  lastConnect: "2026-12-12T12:00:00Z",
  ...over,
});

const makeView = (cluster = "default", over: Partial<AlertsView> = {}): AlertsView => ({
  cluster,
  displayName: cluster === "default" ? "Primary" : "Prod Cluster",
  primary: cluster === "default",
  enabled: true,
  enabledSource: cluster === "default" ? "deployment" : "web",
  deploymentEnabled: cluster === "default",
  tokenSet: true,
  tokenSource: "web",
  tokenStorable: true,
  canManageBot: true,
  linked: true,
  chatTitle: "Ops team",
  linkedAt: "2026-12-07T09:00:00Z",
  status: { botName: "k9w_bot", replica: "k9w-0", lastPoll: "2026-12-07T09:30:00Z", ruleErrors: { certexpiry: "may not list these objects" } },
  channels: [defaultTGChannel()],
  deliveries: [
    {
      id: "1",
      at: "2026-12-07T09:20:00Z",
      kind: "crashloop",
      state: "firing",
      count: 3,
      items: ["web/api-1: restarts"],
      result: "sent",
      channelId: "telegram",
      channelName: "Ops TG",
      channelType: "telegram",
    },
    {
      id: "2",
      at: "2026-12-07T09:25:00Z",
      kind: "test",
      state: "test",
      count: 1,
      items: ["test"],
      result: "failed",
      error: "chat gone",
      channelId: "mattermost",
      channelName: "Ops MM",
      channelType: "mattermost",
    },
  ],
  open: 2,
  ai: true,
  models: ["openai/gpt-4o"],
  publicURL: "https://k9w.example.com/",
  limits: { questionsPerHour: 20, questionsPerUserPerMinute: 5 },
  settings: makeSettings(),
  ...over,
});

let dispose = () => {};
const tick = async () => {
  for (let i = 0; i < 10; i++) await Promise.resolve();
};

function mountDialog(
  cluster: { id: string; displayName?: string; label?: string; primary?: boolean } = { id: "prod", displayName: "Production", primary: false },
  onCancel = vi.fn(),
  onChanged = vi.fn(),
): { root: Node; onCancel: ReturnType<typeof vi.fn>; onChanged: ReturnType<typeof vi.fn> } {
  const root = createNode("root");
  dispose = render(
    () =>
      createComponent(ClusterAlertsDialog as any, {
        cluster,
        onCancel,
        onChanged,
        onFlash: flash,
      }),
    root,
  );
  return { root, onCancel, onChanged };
}

const walk = (n: Node, pred: (x: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => walk(k, pred))];
const byProp = (root: Node, key: string, val?: unknown) =>
  walk(root, (n) => (val === undefined ? key in n.props : n.props[key] === val));
const one = (root: Node, key: string, val?: unknown) => {
  const got = byProp(root, key, val);
  expect(got.length, `${key}=${String(val)}`).toBeGreaterThan(0);
  return got[0]!;
};
const plain = (n: Node) => textOf(n).replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">");
const click = (n: Node) => (n.props.onClick as (e?: unknown) => void)?.({ stopPropagation() {}, preventDefault() {}, target: { closest: () => null } });
const inputVal = (n: Node, value: string) => (n.props.onInput as (e: unknown) => void)?.({ currentTarget: { value } });

function keyEvent(key: string, target?: unknown, extra: Partial<KeyboardEvent> = {}): KeyboardEvent {
  return {
    key,
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    target: (target ?? { tagName: "DIV", closest: () => null }) as EventTarget,
    preventDefault: vi.fn(),
    stopPropagation: vi.fn(),
    ...extra,
  } as unknown as KeyboardEvent;
}

const flash = vi.fn();

beforeEach(() => {
  h.views = { default: makeView("default"), prod: makeView("prod") };
  h.namespaces = ["default", "kube-system", "web", "api"];
  h.nsCalls.length = 0;
  h.viewReads.length = 0;
  h.channelPuts.length = 0;
  h.puts.length = 0;
  h.switches.length = 0;
  h.tokenTests.length = 0;
  h.tokenTestResult = { ok: true, botName: "k9w_bot", ms: 25 };
  h.tokenTestGate = null;
  h.mmTests.length = 0;
  h.mmTestResult = { ok: true, botName: "bot_k9w", channelName: "alerts" };
  h.codes.length = 0;
  h.unlinks.length = 0;
  h.tests.length = 0;
  h.mutes.length = 0;
  h.unmutes.length = 0;
  h.stepUps = 0;
  h.refuseStepUp = null;
  h.refuseCall = null;
  h.tgChats = {};
  h.tgChatsCalls.length = 0;
  flash.mockClear();
  vi.stubGlobal("window", {
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    innerHeight: 800,
    innerWidth: 1200,
  });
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
  dispose();
  dispose = () => {};
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("Per-cluster Alerts dialog (ClusterAlertsDialog)", () => {
  it("renders uppercase sections, InfoTips, Channel column in delivery log, no ? keys hints, and single SaveBar", async () => {
    const { root } = mountDialog();
    await tick();
    const txt = plain(root);
    for (const hTitle of ["ALERTS", "CHANNELS (1)", "RULES (14 ON · 2 ALERTS OPEN)", "LIMITS", "ASSISTANT IN THE GROUP", "DELIVERY LOG (2)", "MUTED (0)"]) {
      expect(txt).toContain(hTitle);
    }
    expect(txt).not.toContain("? keys");
    expect(txt).toContain("Ops TG");
    expect(txt).toContain("Ops MM");
    expect(CHANNEL_TYPE_OPTIONS.map((o) => o.value)).toEqual(["telegram", "mattermost"]);

    const alertsTip = one(root, "data-alerts-summary");
    expect(alertsTip.props.role).toBe("tooltip");
    expect(one(root, "id", "al-in-enabled").props["aria-describedby"]).toBe(alertsTip.props.id);
    expect(byProp(root, "data-act", "keys")).toHaveLength(0);
    expect(byProp(root, "class", "al-bar")).toHaveLength(0);
    expect(byProp(root, "class", "al-keys")).toHaveLength(0);

    const saveBtns = findAll(one(root, "aria-label", "Save actions"), "button");
    expect(saveBtns.map((b) => plain(b))).toEqual(["<s> Save", "<d> Discard"]);
  });

  it("renders the new rules with default states, thresholds, help and namespace controls", async () => {
    h.views.prod = makeView("prod", {
      status: { ruleErrors: {
        "job-failed": "k9w's ServiceAccount may not list these objects",
        "disk-fill-forecast": "needs a metrics source",
      } },
    });
    const { root } = mountDialog();
    await tick();
    expect(byProp(root, "data-rule").map((row) => row.props["data-rule"])).toEqual([
      "crashloop", "oomkilled", "podfailed", "image-pull", "pod-pending",
      "workload-unavailable", "hpa-maxed", "job-failed", "cronjob-missed",
      "nodenotready", "node-pressure", "pvcusage", "pvc-pending", "certexpiry", "security", "security-finding",
      "rollout-stuck", "service-no-endpoints", "disk-fill-forecast", "alert-source-silent",
    ]);
    for (const [kind, title, enabled, threshold] of [
      ["image-pull", "Image pull failing", true, 5],
      ["pod-pending", "Pod pending", true, 15],
      ["workload-unavailable", "Workload unavailable", true, 10],
      ["hpa-maxed", "Autoscaler at maximum", false, 30],
      ["job-failed", "Job failed", true, undefined],
      ["cronjob-missed", "CronJob not running", false, 30],
      ["node-pressure", "Node under pressure", true, undefined],
      ["pvc-pending", "Volume claim pending", true, 10],
      ["rollout-stuck", "Rollout stuck", true, undefined],
      ["service-no-endpoints", "Service has no endpoints", true, 5],
      ["disk-fill-forecast", "Volume filling up", false, 24],
    ] as const) {
      const row = one(root, "data-rule", kind);
      const toggle = one(row, "aria-label", `${title} enabled`);
      expect(toggle.props["aria-checked"]).toBe(enabled);
      expect(plain(one(row, "id", toggle.props["aria-describedby"]))).not.toBe("");
      expect(byProp(row, "aria-label", `Edit ${title} namespaces`)).toHaveLength(kind === "node-pressure" ? 0 : 1);
      const inputs = byProp(row, "id", `al-th-${kind}`);
      expect(inputs).toHaveLength(threshold === undefined ? 0 : 1);
      if (threshold !== undefined) {
        const hours = kind === "disk-fill-forecast";
        expect(inputs[0]!.props).toMatchObject({
          min: 1, max: hours ? 168 : 1440, value: threshold, "aria-label": `${title} threshold in ${hours ? "hours" : "minutes"}`,
        });
      }
    }
    expect(plain(one(root, "data-rule", "job-failed"))).toContain("may not list these objects");
    expect(plain(one(root, "data-rule", "disk-fill-forecast"))).toContain("needs a metrics source");
  });

  it("resets the forecast rule to on when the cluster has a metrics source", async () => {
    h.views.prod = makeView("prod", { forecastMetricsConfigured: true });
    const { root } = mountDialog();
    await tick();
    const row = one(root, "data-rule", "disk-fill-forecast");
    expect(plain(row)).toContain("default on");
    click(one(row, "aria-label", "Reset Volume filling up to default"));
    expect(one(row, "aria-label", "Volume filling up enabled").props["aria-checked"]).toBe(true);
    inputVal(one(row, "id", "al-th-disk-fill-forecast"), "169");
    expect(one(row, "id", "al-th-disk-fill-forecast").props["aria-invalid"]).toBe(true);
  });

  it("validates a new threshold before saving rule changes", async () => {
    const { root } = mountDialog();
    await tick();
    const threshold = () => one(root, "id", "al-th-image-pull");
    const save = findAll(one(root, "aria-label", "Save actions"), "button")[0]!;
    for (const invalid of ["0", "1.5", "1441"]) {
      inputVal(threshold(), invalid);
      expect(threshold().props["aria-invalid"]).toBe(true);
      click(save);
      await tick();
      expect(h.puts).toHaveLength(0);
      expect(flash).toHaveBeenCalledWith("Image pull failing threshold must be a whole number from 1 to 1440 minutes.", "err");
    }
    inputVal(threshold(), "7");
    expect(threshold().props["aria-invalid"]).toBe(false);
    click(save);
    await tick();
    expect(h.puts[0]?.[1].rules?.["image-pull"]).toMatchObject({ enabled: true, threshold: 7 });
  });

  it("lists mutes while alerts are off and reports unmute results in the toast", async () => {
    h.views.prod = makeView("prod", {
      enabled: false,
      canManageBot: false,
      muted: [
        { kind: "crashloop", namespace: "web", name: "api", by: "alice", at: "2026-12-07T09:25:00Z" },
        { kind: "nodenotready", name: "worker", by: "bob", at: "2026-12-07T09:25:00Z", until: "2026-12-08T09:25:00Z" },
      ],
    });
    const { root } = mountDialog();
    await tick();
    const section = one(root, "aria-label", "Muted alerts");
    for (const label of ["MUTED (2)", "web/api", "Crash loop", "Until resolved", "alice", "worker", "Node not ready", "bob"]) {
      expect(plain(section)).toContain(label);
    }
    const unmute = findAll(section, "button")[0]!;
    h.refuseCall = { fn: "unmute", err: new Error("Could not unmute") };
    click(unmute);
    await tick();
    expect(flash).toHaveBeenLastCalledWith("Could not unmute", "err");
    expect(plain(section)).toContain("MUTED (2)");
    h.refuseCall = null;
    click(unmute);
    await tick();
    expect(h.unmutes).toEqual([["prod", { kind: "crashloop", namespace: "web", name: "api" }]]);
    expect(plain(section)).toContain("MUTED (1)");
    expect(plain(section)).not.toContain("web/api");
    expect(flash).toHaveBeenLastCalledWith("Unmuted web/api", "ok");
  });

  it("mutes a selected open alert for the chosen duration", async () => {
    h.views.prod = makeView("prod", { openObjects: [{ kind: "crashloop", namespace: "web", name: "api" }] });
    const { root } = mountDialog();
    await tick();
    const pick = (label: string, value: string) => {
      click(one(root, "aria-label", label));
      click(one(root, "data-value", value));
    };
    pick("Alert to mute", "crashloop|web/api");
    pick("Mute duration", "resolved");
    const muteBtn = findAll(one(root, "aria-label", "Muted alerts"), "button").find((b) => plain(b).includes("Mute"))!;
    click(muteBtn);
    await tick();
    expect(h.mutes).toEqual([["prod", { kind: "crashloop", namespace: "web", name: "api", duration: "resolved" }]]);
    expect(flash).toHaveBeenLastCalledWith("Muted web/api", "ok");
  });

  it("hides Channels and settings when Alerts is off, reveals them when toggled on", async () => {
    h.views.prod = makeView("prod", { enabled: false, channels: [] });
    const { root } = mountDialog();
    await tick();
    expect(plain(root)).not.toContain("CHANNELS");
    expect(byProp(root, "data-act", "add-channel")).toHaveLength(0);

    click(one(root, "id", "al-in-enabled"));
    expect(plain(root)).toContain("CHANNELS (0)");
    expect(byProp(root, "data-act", "add-channel")).toHaveLength(1);
    expect(plain(root)).toContain("1 change");

    click(findAll(one(root, "aria-label", "Save actions"), "button")[1]!); // Discard
    expect(plain(root)).not.toContain("CHANNELS");
  });

  it("supports multiple Telegram channels and Mattermost-compatible channels, per-channel on/off, remove, and Save", async () => {
    h.views.prod = makeView("prod", { channels: [] });
    const { root, onChanged } = mountDialog();
    await tick();

    // Add channel #1 (Telegram) + channel #2 (Telegram) + channel #3 (Mattermost-compatible)
    click(one(root, "data-act", "add-channel"));
    click(one(root, "data-act", "add-channel"));
    click(one(root, "data-act", "add-channel"));

    const cards = byProp(root, "data-channel");
    expect(cards).toHaveLength(3);

    // Card 0: Telegram
    inputVal(one(cards[0]!, "aria-label", "Channel name"), "Primary TG");
    inputVal(one(cards[0]!, "aria-label", "Telegram bot token"), "111:AAA-token");

    // Card 1: Second Telegram, toggled off
    inputVal(one(cards[1]!, "aria-label", "Channel name"), "Security TG");
    inputVal(one(cards[1]!, "aria-label", "Telegram bot token"), "222:BBB-token");
    click(one(cards[1]!, "data-act", "toggle-channel"));

    // Card 2: Switch to Mattermost-compatible
    click(one(cards[2]!, "aria-label", "Channel type"));
    click(one(root, "data-value", "mattermost"));
    inputVal(one(cards[2]!, "aria-label", "Channel name"), "Ops MM");
    inputVal(one(cards[2]!, "aria-label", "Mattermost-compatible API URL"), "https://chat.example.com");
    inputVal(one(cards[2]!, "aria-label", "Mattermost-compatible bot token"), "mm-secret-tok");
    inputVal(one(cards[2]!, "aria-label", "Mattermost-compatible channel ID"), "chan000000000000000alerts0");

    // Remove card #1 and verify 2 channels remain before adding back.
    click(one(cards[1]!, "data-act", "remove-channel"));
    expect(byProp(root, "data-channel")).toHaveLength(2);

    // Save: auto-tests Telegram draft token and submits putClusterAlertChannels in one step-up
    const saveBtn = findAll(one(root, "aria-label", "Save actions"), "button")[0]!;
    click(saveBtn);
    await tick();

    expect(h.stepUps).toBe(1);
    expect(h.tokenTests).toEqual([["prod", "111:AAA-token", undefined]]);
    expect(h.channelPuts).toHaveLength(1);
    expect(h.channelPuts[0]![1]).toEqual([
      { name: "Primary TG", type: "telegram", enabled: true, token: "111:AAA-token" },
      {
        name: "Ops MM",
        type: "mattermost",
        enabled: true,
        token: "mm-secret-tok",
        apiUrl: "https://chat.example.com",
        channelId: "chan000000000000000alerts0",
      },
    ]);
    expect(onChanged).toHaveBeenCalled();
  });

  it("masks configured TG & MM tokens (••••••), supports Replace / Clear / Test, and blocks Save on bad token", async () => {
    h.views.prod = makeView("prod", {
      channels: [defaultTGChannel(), defaultMMChannel()],
    });
    const { root } = mountDialog();
    await tick();

    const masks = byProp(root, "class", "al-token-masked");
    expect(masks).toHaveLength(2);
    expect(plain(masks[0]!)).toBe("••••••");
    expect(plain(masks[1]!)).toBe("••••••");

    const cards = byProp(root, "data-channel");
    // Test existing TG saved token without typing plaintext
    click(one(cards[0]!, "data-act", "test-token"));
    await tick();
    expect(h.tokenTests).toEqual([["prod", "", "telegram"]]);
    expect(plain(one(cards[0]!, "data-token-test-state", "ok"))).toContain("ok · @k9w_bot");

    // Replace TG token -> failing token blocks Save
    click(one(cards[0]!, "data-act", "token-replace"));
    inputVal(one(cards[0]!, "aria-label", "Telegram bot token"), "999:BAD");
    h.tokenTestResult = { ok: false, error: "unauthorized bot" };
    const saveBtn = findAll(one(root, "aria-label", "Save actions"), "button")[0]!;
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(0);
    expect(flash).toHaveBeenLastCalledWith("bot token test failed: unauthorized bot", "err");

    // Clear token and Save instead
    click(one(cards[0]!, "data-act", "token-cancel"));
    click(one(cards[0]!, "data-act", "token-clear"));
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(1);
    expect(h.channelPuts[0]![1][0]).toMatchObject({ id: "telegram", clearToken: true });
  });

  it("handles per-channel link-code, unlink ConfirmDialog, per-channel test alert, and Test all", async () => {
    h.views.prod = makeView("prod", {
      channels: [defaultTGChannel({ id: "tg-1", name: "Ops TG" }), defaultMMChannel({ id: "mm-1", name: "Ops MM" })],
    });
    const { root } = mountDialog();
    await tick();

    const cards = byProp(root, "data-channel");

    // Link code for TG channel
    click(one(cards[0]!, "data-act", "link-code"));
    await tick();
    expect(h.codes[0]).toEqual(["prod", "telegram", "tg-1"]);
    expect(plain(one(root, "data-link-code-box", "tg-1"))).toContain("/link ABCD2345");

    // Per-channel test send on MM channel
    click(one(cards[1]!, "data-act", "test-channel"));
    await tick();
    expect(h.tests[0]).toEqual(["prod", "mm-1"]);

    // Test all button
    click(one(root, "data-act", "test"));
    await tick();
    expect(h.tests[1]).toEqual(["prod", undefined]);

    // Unlink MM channel opens ConfirmDialog and sends channel=mattermost & channelId=mm-1
    click(one(cards[1]!, "data-act", "mm-unlink"));
    const confirmDialog = byProp(root, "role", "dialog").at(-1)!;
    (one(confirmDialog, "class", "auth-form").props.onSubmit as (e: unknown) => void)({ preventDefault() {} });
    await tick();
    expect(h.unlinks[0]).toEqual(["prod", "mattermost", "mm-1"]);
  });

  it("offers Add to Telegram group with the code, lists the groups the bot sees with Use, and shows the status checklist", async () => {
    h.views.prod = makeView("prod", {
      channels: [defaultTGChannel({ id: "tg-1", name: "Ops TG", botName: "k9w_bot", chatId: "-1001234567890", canReadAllGroupMessages: false })],
    });
    h.tgChats["tg-1"] = {
      botName: "k9w_bot",
      tokenOk: true,
      canReadAllGroupMessages: false,
      receive: true,
      chats: [
        { id: "-1001234567890", title: "Ops team", type: "supergroup", lastSeen: "2026-12-16T10:00:00Z", member: "administrator" },
        { id: "-1009999", title: "Dev team", type: "supergroup", lastSeen: "2026-12-16T09:00:00Z", member: "member" },
        { id: "-5533", title: "Old group", type: "group", lastSeen: "2026-12-16T08:00:00Z", migratedTo: "-1009999" },
      ],
      linked: { chatId: "-1001234567890", member: "administrator", seen: true, lastSeen: "2026-12-16T10:00:00Z" },
    };
    const { root } = mountDialog();
    await tick();
    expect(h.tgChatsCalls).toEqual([["prod", "tg-1"]]);
    const row = () => one(root, "id", "al-row-channel:tg-1");

    // Status checklist, terminal style.
    const check = one(row(), "data-tg-checklist", "tg-1");
    expect(byProp(check, "data-check").map((n) => [n.props["data-check"], n.props["data-check-state"]])).toEqual([
      ["token", "ok"],
      ["member", "ok"],
      ["admin", "ok"],
      ["seen", "ok"],
      ["last", "ok"],
    ]);
    expect(plain(check)).toContain("✓ token valid · ✓ bot in group · ✓ bot is admin · ✓ chat ID seen · ✓ last message");

    // Groups this bot sees: help behind ⓘ, Use fills the chat ID (Save still needed); the moved group has no Use.
    const seen = one(row(), "data-tg-seen", "tg-1");
    expect(plain(one(seen, "id", "al-help-tgseen-tg-1"))).toContain("Only super-admins see this list");
    expect(plain(one(seen, "data-seen-chat", "-1009999"))).toContain("Dev team");
    expect(plain(one(seen, "data-seen-chat", "-1009999"))).toContain("bot is member");
    expect(plain(one(seen, "data-seen-chat", "-5533"))).toContain("moved to -1009999");
    expect(byProp(one(seen, "data-seen-chat", "-5533"), "data-act", "use-chat")).toHaveLength(0);
    expect(one(one(seen, "data-seen-chat", "-1001234567890"), "data-act", "use-chat").props.disabled).toBe(true);
    click(one(one(seen, "data-seen-chat", "-1009999"), "data-act", "use-chat"));
    expect(one(row(), "id", "al-ch-tg-chat-tg-1").props.value).toBe("-1009999");
    expect(plain(root)).toContain("1 change");
    expect(h.channelPuts).toHaveLength(0);

    // Link code: the box offers the one-tap link with the code as start payload, and keeps /link as fallback.
    click(one(row(), "data-act", "link-code"));
    await tick();
    const box = one(root, "data-link-code-box", "tg-1");
    const add = one(box, "data-act", "tg-add-group");
    expect(add.props.href).toBe("https://t.me/k9w_bot?startgroup=ABCD2345&admin=delete_messages");
    expect(add.props.target).toBe("_blank");
    expect(plain(add)).toContain("Add to Telegram group");
    expect(plain(box)).toContain("Or send /link ABCD2345 in the Telegram group");
  });

  it("warns when a Helm chat ID's group moved to a supergroup, with a copyable helm line, and hides bot groups from cluster admins", async () => {
    h.views.default = makeView("default", {
      channels: [defaultTGChannel({ id: "telegram", linkSource: "file", chatId: "-5533424406", migratedTo: "-1005533424406" })],
    });
    h.tgChats.telegram = { botName: "k9w_bot", tokenOk: true, receive: true, chats: [{ id: "-1005533424406", title: "Ops", migratedFrom: "-5533424406", member: "administrator" }] };
    const writes: string[] = [];
    vi.stubGlobal("navigator", { clipboard: { writeText: async (t: string) => void writes.push(t) } });
    const { root } = mountDialog({ id: "default", displayName: "Primary", primary: true });
    await tick();
    const warn = one(root, "data-tg-moved", "telegram");
    expect(warn.props.role).toBe("alert");
    expect(plain(warn)).toContain("The group moved to a supergroup; new chat ID -1005533424406. Update Helm alerts.telegram.clusters.default.chatId");
    const cmd = "helm upgrade <release> <chart> -n <namespace> --reuse-values --set alerts.telegram.clusters.default.chatId=-1005533424406";
    expect(plain(warn)).toContain(cmd);
    click(one(warn, "data-act", "copy-helm-chat-id"));
    await tick();
    expect(writes).toEqual([cmd]);
    expect(flash).toHaveBeenCalledWith("Copied helm upgrade command.", "ok");
    // A Helm chat ID: no Add to group / Link code, and no Use buttons in the seen list.
    expect(byProp(root, "data-act", "link-code")).toHaveLength(0);
    expect(byProp(one(root, "data-tg-seen", "telegram"), "data-act", "use-chat")).toHaveLength(0);
    dispose();

    // Cluster admins (no bot management) see the warning but never the bot's groups or the checklist, and never ask for them.
    h.tgChatsCalls.length = 0;
    h.views.default = makeView("default", {
      canManageBot: false,
      channels: [defaultTGChannel({ id: "telegram", linkSource: "file", chatId: "-5533424406", migratedTo: "-1005533424406" })],
    });
    const r2 = mountDialog({ id: "default", displayName: "Primary", primary: true });
    await tick();
    expect(byProp(r2.root, "data-tg-moved")).toHaveLength(1);
    expect(byProp(r2.root, "data-tg-seen")).toHaveLength(0);
    expect(byProp(r2.root, "data-tg-checklist")).toHaveLength(0);
    expect(h.tgChatsCalls).toEqual([]);
  });

  it("validates Mattermost-compatible fields before Test/Save and renders all runtime states + deployment file read-only", async () => {
    h.views.prod = makeView("prod", { channels: [] });
    const { root } = mountDialog();
    await tick();

    click(one(root, "data-act", "add-channel"));
    const card = one(root, "data-channel");
    click(one(card, "aria-label", "Channel type"));
    click(one(root, "data-value", "mattermost"));
    inputVal(one(card, "aria-label", "Mattermost-compatible API URL"), "http://remote.example.com");
    inputVal(one(card, "aria-label", "Mattermost-compatible channel ID"), "bad");

    const saveBtn = findAll(one(root, "aria-label", "Save actions"), "button")[0]!;
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(0);
    expect(plain(card)).toContain("http:// is allowed only for loopback hosts");
    dispose();

    // Runtime state badges + file-managed read-only channel cannot be edited/removed
    for (const st of ["ok", "suspended", "unauthorized", "forbidden", "error"] as const) {
      h.views.default = makeView("default", {
        channels: [
          defaultMMChannel({
            id: "mattermost",
            source: "file",
            configSource: "file",
            channelSource: "file",
            storable: false,
            state: st,
            lastError: st === "error" ? "dial refused" : "",
            suspendedUntil: st === "suspended" ? "2026-12-12T13:00:00Z" : "",
          }),
        ],
      });
      const r2 = mountDialog({ id: "default", displayName: "Primary", primary: true });
      await tick();
      expect(one(r2.root, "data-mm-state", st)).toBeDefined();
      expect(one(r2.root, "data-act", "remove-channel").props.disabled).toBe(true);
      dispose();
    }
  });

  it("enforces cluster-admin permissions while allowing rules/limits saves", async () => {
    h.views.prod = makeView("prod", { canManageBot: false });
    const { root } = mountDialog();
    await tick();
    expect(one(root, "data-act", "add-channel").props.disabled).toBe(true);
    expect(one(root, "data-act", "remove-channel").props.disabled).toBe(true);
    expect(one(root, "data-act", "toggle-channel").props.disabled).toBe(true);

    // Edit repeatHours as cluster-admin -> Save succeeds with putClusterAlertSettings only
    inputVal(one(root, "id", "al-in-repeat"), "6");
    click(findAll(one(root, "aria-label", "Save actions"), "button")[0]!);
    await tick();
    expect(h.channelPuts).toHaveLength(0);
    expect(h.puts).toHaveLength(1);
    expect(h.puts[0]![1].repeatHours).toBe(6);
  });

  it("has a Resolved messages switch, off by default, that a cluster-admin can save, undo and reset", async () => {
    h.views.prod = makeView("prod", { canManageBot: false });
    const { root } = mountDialog();
    await tick();
    const box = () => one(root, "id", "al-in-sendResolved");
    expect(box().props["aria-checked"]).toBe(false);
    click(box());
    expect(box().props["aria-checked"]).toBe(true);
    click(one(root, "aria-label", "Undo resolved messages change"));
    expect(box().props["aria-checked"]).toBe(false);
    click(box());
    click(one(root, "aria-label", "Reset resolved messages to default"));
    expect(box().props["aria-checked"]).toBe(false);
    click(box());
    click(findAll(one(root, "aria-label", "Save actions"), "button")[0]!);
    await tick();
    expect(h.puts).toHaveLength(1);
    expect(h.puts[0]![1].sendResolved).toBe(true);
  });

  it("locks the Resolved messages switch while the deployment turns it on", async () => {
    h.views.prod = makeView("prod", { deploymentSendResolved: true, settings: { ...makeView("prod").settings, sendResolved: true } });
    const { root } = mountDialog();
    await tick();
    const box = one(root, "id", "al-in-sendResolved");
    expect(box.props["aria-checked"]).toBe(true);
    expect(box.props.disabled).toBe(true);
  });

  it("has a separate Mattermost DM Secrets switch that saves as mmSecretsInChat", async () => {
    h.views.prod = makeView("prod", { settings: { ...makeView("prod").settings, privateSecrets: true } });
    const { root } = mountDialog();
    await tick();
    const txt = plain(root);
    expect(txt).toContain("Secrets in Telegram private chat");
    expect(txt).toContain("Secrets in Mattermost DMs");
    const box = one(root, "id", "al-in-mmSecretsInChat");
    (box.props.onChange as (e: unknown) => void)({ currentTarget: { checked: true } });
    await tick();
    click(findAll(one(root, "aria-label", "Save actions"), "button")[0]!);
    await tick();
    expect(h.puts).toHaveLength(1);
    expect(h.puts[0]![1].mmSecretsInChat).toBe(true);
    expect(h.puts[0]![1].secretsInChat).toBe(false);
  });

  it("supports keyboard navigation over dynamic channel rows and undo/reset", async () => {
    const vis = visibleRows(true, ["telegram", "mattermost"]);
    expect(vis.slice(0, 4)).toEqual(["enabled", "channel:telegram", "channel:mattermost", "rule:crashloop"]);
    expect(visibleRows(false, ["telegram"])).toEqual(["enabled"]);

    const { root } = mountDialog();
    await tick();
    const wrap = one(root, "class", "set-wrap al-dlg-wrap");
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("j"));
    expect(one(root, "id", "al-row-channel:telegram").props.classList?.["set-sel"]).toBe(true);

    // Reset enabled switch on primary/non-primary and undo with 'u'
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("g"));
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("R"));
    expect(one(root, "id", "al-in-enabled").props["aria-checked"]).toBe(false);
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("u"));
    expect(one(root, "id", "al-in-enabled").props["aria-checked"]).toBe(true);
  });

  it("mounts ClusterAlertsPanel standalone as an embedded tab with ref handle and handles stepup_required", async () => {
    const onDirtyChange = vi.fn();
    const onDisplayName = vi.fn();
    let handle: ClusterAlertsPanelHandle | undefined;
    const root = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod" },
          embedded: true,
          onDirtyChange,
          onDisplayName,
          ref: (a: ClusterAlertsPanelHandle) => (handle = a),
        }),
      root,
    );
    await tick();
    expect(onDisplayName).toHaveBeenCalledWith("Prod Cluster");
    expect(handle!.isDirty()).toBe(false);

    // Embedded (a tab of Admin > Clusters > Edit): one section at a time, picked in the sub-sidebar.
    const entries = () => findAll(root, "li").filter((li) => li.props["data-section"] !== undefined);
    const ids = () => entries().map((li) => String(li.props["data-section"]));
    expect(ids()[0]).toBe("alerts");
    expect(ids()).toContain("channels");
    expect(ids()).toContain("rules");
    click(one(root, "data-section", "channels"));
    expect(entries().find((li) => li.props["aria-selected"])?.props["data-section"]).toBe("channels");
    const before = ids().length;
    click(one(root, "data-act", "add-channel"));
    expect(handle!.isDirty()).toBe(true);
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);
    // The new channel gets its own entry under Channels, selected and marked unsaved.
    expect(ids().length).toBe(before + 1);
    const sel = entries().find((li) => li.props["aria-selected"])!;
    expect(sel.props.classList?.["ce-subnav-sub"]).toBe(true);
    expect(plain(sel)).toContain("*");

    h.refuseStepUp = new ApiError(403, "stepup_required", "2fa required");
    const msg = await handle!.save();
    expect(msg).toContain("two-factor verification");

    handle!.discard();
    expect(handle!.isDirty()).toBe(false);
  });

  it("shows error banner when initial load fails and handles unmount safely", async () => {
    h.views.prod = new ApiError(500, "boom", "alert store unavailable");
    const { root } = mountDialog();
    await tick();
    expect(plain(root)).toContain("alert store unavailable");
  });

  it("treats linkSource=file channels as file-managed, guards 'x' hotkey, and allows MM web token with file apiUrl", async () => {
    h.views.prod = makeView("prod", {
      channels: [
        defaultTGChannel({ id: "tg-filelink", tokenSource: "web", linkSource: "file", storable: true, tokenSet: true }),
        defaultTGChannel({ id: "tg-notok", tokenSet: false, linked: false, storable: true, tokenSource: undefined }),
        defaultTGChannel({ id: "tg-ro", tokenSet: true, storable: false, tokenSource: "web" }),
        defaultMMChannel({ id: "mm-fileurl", configSource: "file", source: "web", tokenSource: undefined, storable: true, tokenSet: false }),
      ],
    });
    const { root } = mountDialog();
    await tick();

    // 10(a): tg-filelink (linkSource === "file") cannot be removed and its remove button is disabled.
    const rowFile = one(root, "id", "al-row-channel:tg-filelink");
    const removeBtn = one(rowFile, "data-act", "remove-channel");
    expect(removeBtn.props.disabled).toBe(true);

    // 10(c): mm-fileurl (configSource=file, storable=true) renders editable token input instead of "saved (cannot edit)".
    const rowMM = one(root, "id", "al-row-channel:mm-fileurl");
    expect(byProp(rowMM, "aria-label", "Mattermost-compatible bot token")).toHaveLength(1);

    // 10(b): 'x' hotkey must not set clearToken on tokenless/non-storable rows or MM rows, only on editable tokenSet TG rows.
    const wrap = one(root, "class", "set-wrap al-dlg-wrap");
    const keyDown = wrap.props.onKeyDown as (e: KeyboardEvent) => void;
    // Move to tg-notok and press x -> no cleared on Save
    one(root, "id", "al-row-channel:tg-notok").props.onClick?.({ stopPropagation() {}, target: { closest: () => null } });
    await tick();
    keyDown(keyEvent("x"));
    expect(plain(one(root, "id", "al-row-channel:tg-notok"))).not.toContain("cleared on Save");

    // Move to tg-ro (storable: false) and press x -> no cleared on Save
    one(root, "id", "al-row-channel:tg-ro").props.onClick?.({ stopPropagation() {}, target: { closest: () => null } });
    await tick();
    keyDown(keyEvent("x"));
    expect(plain(one(root, "id", "al-row-channel:tg-ro"))).not.toContain("cleared on Save");

    // Move to mm-fileurl and press x -> ignored
    one(root, "id", "al-row-channel:mm-fileurl").props.onClick?.({ stopPropagation() {}, target: { closest: () => null } });
    await tick();
    keyDown(keyEvent("x"));
    expect(plain(one(root, "id", "al-row-channel:mm-fileurl"))).not.toContain("cleared on Save");

    // Move to tg-filelink (tokenSet: true, storable: true, tokenSource: "web") and press x -> toggles clearToken
    one(root, "id", "al-row-channel:tg-filelink").props.onClick?.({ stopPropagation() {}, target: { closest: () => null } });
    await tick();
    keyDown(keyEvent("x"));
    expect(plain(one(root, "id", "al-row-channel:tg-filelink"))).toContain("cleared on Save");
  });

  it("renders Telegram chat ID input with InfoTip, validates, tracks dirty/Save/clear payload, and enforces read-only states", async () => {
    h.views.prod = makeView("prod", {
      channels: [
        defaultTGChannel({ id: "tg-web", name: "Web TG", chatId: "-1001234567890", chatTitle: "Ops team" }),
        defaultTGChannel({ id: "telegram", name: "File TG", linkSource: "file", chatId: "-100555666777", chatTitle: "Helm group" }),
      ],
    });
    const { root } = mountDialog();
    await tick();

    const rowWeb = one(root, "id", "al-row-channel:tg-web");
    const rowFile = one(root, "id", "al-row-channel:telegram");

    // Input attributes + InfoTip text on Telegram "Group / chat" row.
    const webInput = one(rowWeb, "id", "al-ch-tg-chat-tg-web");
    expect(webInput.props["aria-label"]).toBe("Telegram chat ID");
    expect(webInput.props.placeholder).toBe("-1001234567890 (optional)");
    expect(webInput.props.value).toBe("-1001234567890");
    expect(webInput.props.disabled).toBe(false);
    const tip = one(rowWeb, "id", "al-help-tggroup-tg-web");
    expect(plain(tip)).toContain(
      "Optional numeric chat ID (a group or supergroup is negative, e.g. -1001234567890; Telegram Web addresses leave out the -100 of a supergroup, so pick it under Groups this bot sees). Empty: link the group with a one-time code or Add to Telegram group instead. The bot must be a member of that chat.",
    );

    // File-managed linkSource === "file" renders read-only chat ID input without Link code/Unlink buttons.
    const fileInput = one(rowFile, "id", "al-ch-tg-chat-telegram");
    expect(fileInput.props.disabled).toBe(true);
    expect(fileInput.props.value).toBe("-100555666777");
    expect(byProp(rowFile, "data-act", "link-code")).toHaveLength(0);

    // Invalid chat ID shows validation message under input and blocks Save.
    inputVal(webInput, "0");
    expect(plain(rowWeb)).toContain("Chat ID must not be 0");
    expect(one(rowWeb, "id", "al-ch-tg-chat-tg-web").props["aria-invalid"]).toBe(true);
    const saveBtn = findAll(one(root, "aria-label", "Save actions"), "button")[0]!;
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(0);

    // Positive private chat ID is accepted; renaming file-managed channel omits chatId on the file row.
    inputVal(webInput, "123456789");
    expect(one(rowWeb, "id", "al-ch-tg-chat-tg-web").props["aria-invalid"]).toBe(false);
    inputVal(one(rowFile, "aria-label", "Channel name"), "File TG Renamed");
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(1);
    expect(h.channelPuts[0]![1][0]).toMatchObject({ id: "tg-web", chatId: "123456789" });
    expect(h.channelPuts[0]![1][1]).toMatchObject({ id: "telegram", name: "File TG Renamed" });
    expect(h.channelPuts[0]![1][1]).not.toHaveProperty("chatId");

    // Clearing the web-linked channel's chat ID sends chatId: "" on Save to unlink it.
    inputVal(one(root, "id", "al-ch-tg-chat-tg-web"), "");
    expect(plain(root)).toContain("1 change");
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(2);
    expect(h.channelPuts[1]![1][0]).toMatchObject({ id: "tg-web", chatId: "" });
    expect(plain(one(root, "id", "al-row-channel:tg-web"))).toContain("not linked");
    dispose();

    // Cluster-admin (canManageBot: false) sees Telegram chat ID input disabled.
    h.views.prod = makeView("prod", { canManageBot: false, channels: [defaultTGChannel({ id: "tg-ro" })] });
    const r2 = mountDialog();
    await tick();
    expect(one(r2.root, "id", "al-ch-tg-chat-tg-ro").props.disabled).toBe(true);
  });

  it("renders deployment-sourced channel names as disabled with a deployment badge and omits name on Save", async () => {
    h.views.prod = makeView("prod", {
      channels: [
        defaultTGChannel({ id: "telegram", name: "Helm Ops TG", nameSource: "file", linkSource: "file", chatId: "-100555666777" }),
        defaultMMChannel({ id: "mattermost", name: "Helm Ops MM", nameSource: "file", configSource: "file", channelSource: "file" }),
        defaultTGChannel({ id: "tg-web", name: "Console TG" }),
      ],
    });
    const { root } = mountDialog();
    await tick();

    const rowTg = one(root, "id", "al-row-channel:telegram");
    const rowMm = one(root, "id", "al-row-channel:mattermost");
    const rowWeb = one(root, "id", "al-row-channel:tg-web");

    // Deployment-named Telegram & Mattermost channels: Name input is disabled with value and locked SourceBadge in label.
    const tgName = one(rowTg, "id", "al-ch-name-telegram");
    expect(tgName.props.disabled).toBe(true);
    expect(tgName.props.value).toBe("Helm Ops TG");
    expect(byProp(byProp(rowTg, "class", "al-ch-fld-label")[0]!, "data-source-state", "locked")).toHaveLength(1);

    const mmName = one(rowMm, "id", "al-ch-name-mattermost");
    expect(mmName.props.disabled).toBe(true);
    expect(mmName.props.value).toBe("Helm Ops MM");
    expect(byProp(byProp(rowMm, "class", "al-ch-fld-label")[0]!, "data-source-state", "locked")).toHaveLength(1);

    // Web-named channel: Name input stays editable and label has no locked badge.
    const webName = one(rowWeb, "id", "al-ch-name-tg-web");
    expect(webName.props.disabled).toBe(false);
    expect(webName.props.value).toBe("Console TG");
    expect(byProp(byProp(rowWeb, "class", "al-ch-fld-label")[0]!, "data-source-state", "locked")).toHaveLength(0);

    // Toggling enabled on a deployment-named channel saves cleanly and omits name for file-named rows.
    click(one(rowTg, "data-act", "toggle-channel"));
    const saveBtn = findAll(one(root, "aria-label", "Save actions"), "button")[0]!;
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(1);
    expect(h.channelPuts[0]![1][0]).toMatchObject({ id: "telegram", enabled: false });
    expect(h.channelPuts[0]![1][0]).not.toHaveProperty("name");
    expect(h.channelPuts[0]![1][1]).toMatchObject({ id: "mattermost", enabled: true });
    expect(h.channelPuts[0]![1][1]).not.toHaveProperty("name");
    expect(h.channelPuts[0]![1][2]).toMatchObject({ id: "tg-web", name: "Console TG", enabled: true });
  });

  it("shows the resolved messages of a channel only when the deployment sets them", async () => {
    h.views.prod = makeView("prod", {
      channels: [defaultTGChannel({ id: "tg-a" }), defaultTGChannel({ id: "telegram", linkSource: "file", sendResolved: false })],
    });
    const { root } = mountDialog();
    await tick();
    expect(byProp(one(root, "id", "al-row-channel:tg-a"), "data-row", "sendResolved")).toHaveLength(0);
    const row = one(one(root, "id", "al-row-channel:telegram"), "data-row", "sendResolved");
    expect(plain(row)).toContain("Resolved messages");
    expect(plain(row)).toContain("off");
  });

  it("toggles Telegram Receive messages (send-only), hides Link code, requires a Chat ID, and saves receive", async () => {
    h.views.prod = makeView("prod", {
      channels: [
        defaultTGChannel({ id: "tg-a", name: "Shared bot" }),
        defaultTGChannel({ id: "tg-b", name: "Unlinked", linked: false, linkSource: "", chatId: undefined, chatTitle: undefined }),
        defaultTGChannel({ id: "telegram", name: "Helm TG", linkSource: "file", receive: false, receiveSource: "file" }),
      ],
    });
    const { root } = mountDialog();
    await tick();
    const rowA = () => one(root, "id", "al-row-channel:tg-a");
    const rowB = () => one(root, "id", "al-row-channel:tg-b");
    const saveBtn = findAll(one(root, "aria-label", "Save actions"), "button")[0]!;

    // Default on, with an InfoTip, and Link code available.
    const recvA = one(rowA(), "id", "al-ch-tg-recv-tg-a");
    expect(recvA.props["aria-checked"]).toBe(true);
    expect(plain(recvA)).toContain("[x] on");
    expect(plain(one(rowA(), "id", "al-help-tgrecv-tg-a"))).toContain("Telegram lets only one program read a bot");
    expect(byProp(rowA(), "data-act", "link-code")).toHaveLength(1);
    expect(byProp(rowA(), "data-send-only-note")).toHaveLength(0);

    // Off: send-only note, no Link code, dirty; Save sends receive: false only for that row.
    click(recvA);
    expect(one(rowA(), "id", "al-ch-tg-recv-tg-a").props["aria-checked"]).toBe(false);
    expect(byProp(rowA(), "data-send-only-note")).toHaveLength(1);
    expect(byProp(rowA(), "data-act", "link-code")).toHaveLength(0);
    expect(plain(root)).toContain("1 change");
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(1);
    expect(h.channelPuts[0]![1][0]).toMatchObject({ id: "tg-a", receive: false });
    expect(h.channelPuts[0]![1][1]).not.toHaveProperty("receive");
    expect(h.channelPuts[0]![1][2]).not.toHaveProperty("receive");

    // Send-only without a Chat ID: validation message, the chat placeholder says required, and Save is blocked.
    click(one(rowB(), "id", "al-ch-tg-recv-tg-b"));
    expect(plain(rowB())).toContain("send-only: needs a Chat ID");
    expect(one(rowB(), "id", "al-ch-tg-chat-tg-b").props.placeholder).toBe("-1001234567890 (required)");
    expect(plain(rowB())).toContain("Receive messages is off: a send-only channel needs a Chat ID");
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(1);
    inputVal(one(rowB(), "id", "al-ch-tg-chat-tg-b"), "-100777");
    click(saveBtn);
    await tick();
    expect(h.channelPuts).toHaveLength(2);
    expect(h.channelPuts[1]![1][1]).toMatchObject({ id: "tg-b", receive: false, chatId: "-100777" });

    // Deployment-set switch is read-only with a locked SourceBadge.
    const rowF = one(root, "id", "al-row-channel:telegram");
    const recvF = one(rowF, "id", "al-ch-tg-recv-telegram");
    expect(recvF.props.disabled).toBe(true);
    expect(recvF.props["aria-checked"]).toBe(false);
    expect(byProp(rowF, "data-source-state", "locked").length).toBeGreaterThan(0);
  });

  it("shows permanent multi-bot InfoTip on Telegram channels and visible non-error info hint only when privacy mode is on", async () => {
    h.views.prod = makeView("prod", {
      channels: [
        defaultTGChannel({ id: "tg-priv-on", name: "Privacy On", botName: "prod_a_bot", canReadAllGroupMessages: false }),
        defaultTGChannel({ id: "tg-priv-off", name: "Privacy Off", botName: "prod_b_bot", canReadAllGroupMessages: true }),
        defaultTGChannel({ id: "tg-unknown", name: "Unknown", botName: "prod_c_bot", canReadAllGroupMessages: undefined }),
        defaultTGChannel({ id: "tg-sendonly", name: "Send Only", botName: "prod_d_bot", receive: false, canReadAllGroupMessages: false }),
      ],
    });
    const { root } = mountDialog();
    await tick();

    for (const id of ["tg-priv-on", "tg-priv-off", "tg-unknown", "tg-sendonly"]) {
      const row = one(root, "id", `al-row-channel:${id}`);
      const tip = one(row, "id", `al-help-tgmulti-${id}`);
      expect(tip.props.role).toBe("tooltip");
      expect(plain(tip)).toContain("group admin");
      expect(plain(tip)).toContain("talked to last");
      expect(plain(tip)).toContain("/ask@bot");
    }

    // Privacy mode ON + receiving: visible non-error info hint shown.
    const privOnRow = one(root, "id", "al-row-channel:tg-priv-on");
    const hint = one(privOnRow, "data-privacy-hint", "tg-priv-on");
    expect(hint.props.role).toBe("note");
    expect(String(hint.props.class)).toContain("set-note");
    expect(String(hint.props.class)).not.toContain("set-note-warn");
    expect(String(hint.props.class)).not.toContain("al-bad");
    expect(plain(hint)).toContain("@prod_a_bot");
    expect(plain(hint)).toContain("group admin");
    expect(plain(hint)).toContain("no space");
    expect(plain(hint)).toContain("/ask@prod_a_bot");

    // Privacy mode OFF, unknown, or send-only: no visible privacy hint.
    expect(byProp(one(root, "id", "al-row-channel:tg-priv-off"), "data-privacy-hint")).toHaveLength(0);
    expect(byProp(one(root, "id", "al-row-channel:tg-unknown"), "data-privacy-hint")).toHaveLength(0);
    expect(byProp(one(root, "id", "al-row-channel:tg-sendonly"), "data-privacy-hint")).toHaveLength(0);
  });

  it("shows a warn note when alerts are on and the cluster still has a default display name", async () => {
    const warnText =
      "Give this cluster a name or label (General tab) so alert messages say which cluster they come from; the footer also shows this k9w's address.";

    for (const [cid, dn] of [
      ["default", "in-cluster"],
      ["prod", ""],
      ["prod", undefined],
      ["prod", "prod"],
    ] as const) {
      h.views[cid] = makeView(cid, { displayName: dn, enabled: true });
      const { root } = mountDialog({ id: cid, displayName: dn, primary: cid === "default" });
      await tick();
      const notes = byProp(root, "class", "set-note set-note-warn").map(plain);
      expect(notes.some((n) => n.includes(warnText))).toBe(true);

      // Toggling alerts off hides the warning; toggling back on shows it again.
      click(one(root, "id", "al-in-enabled"));
      expect(plain(root)).not.toContain(warnText);
      click(one(root, "id", "al-in-enabled"));
      expect(plain(root)).toContain(warnText);
    }

    // The primary cluster's name cannot be edited: a label clears the warning.
    h.views.default = makeView("default", { displayName: "in-cluster", enabled: true });
    const { root: labelled } = mountDialog({ id: "default", displayName: "in-cluster", label: "DMS4 VN", primary: true });
    await tick();
    expect(plain(labelled)).not.toContain(warnText);

    // A distinct display name does not show the warning.
    h.views.prod = makeView("prod", { displayName: "Production EU", enabled: true });
    const { root: namedRoot } = mountDialog({ id: "prod", displayName: "Production EU", primary: false });
    await tick();
    expect(plain(namedRoot)).not.toContain(warnText);

    // Renaming the cluster on the General tab while ClusterAlertsPanel stays mounted clears the warning immediately.
    dispose();
    h.views.prod = makeView("prod", { displayName: "prod", enabled: true });
    const [liveCluster, setLiveCluster] = createSignal({ id: "prod", displayName: "prod", primary: false });
    const liveRoot = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          get cluster() {
            return liveCluster();
          },
          embedded: true,
          onFlash: flash,
        }),
      liveRoot,
    );
    await tick();
    expect(plain(liveRoot)).toContain(warnText);
    setLiveCluster({ id: "prod", displayName: "Production EU", primary: false });
    expect(plain(liveRoot)).not.toContain(warnText);
  });

  it("shows k9w self-alert rules (cluster-unreachable, backup-failed) only on the primary cluster", async () => {
    // Non-primary cluster ("prod"): hidden from Rules list and visibleRows.
    const sec = mountDialog({ id: "prod", displayName: "Production", primary: false });
    await tick();
    expect(byProp(sec.root, "data-rule", "cluster-unreachable")).toHaveLength(0);
    expect(byProp(sec.root, "data-rule", "backup-failed")).toHaveLength(0);
    expect(visibleRows(true, [], false)).not.toContain("rule:cluster-unreachable");
    expect(visibleRows(true, [], false)).not.toContain("rule:backup-failed");
    dispose();

    // Primary cluster ("default"): both rules appear with their defaults, thresholds, and rule errors.
    h.views.default = makeView("default", {
      status: { ruleErrors: { "backup-failed": "backups are not configured" } },
    });
    const pri = mountDialog({ id: "default", displayName: "Primary", primary: true });
    await tick();
    expect(plain(pri.root)).toContain("RULES (16 ON · 2 ALERTS OPEN)");
    expect(byProp(pri.root, "data-rule").map((row) => row.props["data-rule"])).toEqual(KINDS);
    expect(visibleRows(true, [], true)).toContain("rule:cluster-unreachable");
    expect(visibleRows(true, [], true)).toContain("rule:backup-failed");

    const unreachRow = one(pri.root, "data-rule", "cluster-unreachable");
    expect(one(unreachRow, "aria-label", "Cluster unreachable enabled").props["aria-checked"]).toBe(true);
    expect(byProp(unreachRow, "aria-label", "Edit Cluster unreachable namespaces")).toHaveLength(0);
    expect(one(unreachRow, "id", "al-th-cluster-unreachable").props).toMatchObject({
      min: 1,
      max: 1440,
      value: 5,
      "aria-label": "Cluster unreachable threshold in minutes",
    });

    const backupRow = one(pri.root, "data-rule", "backup-failed");
    expect(one(backupRow, "aria-label", "k9w backup failed enabled").props["aria-checked"]).toBe(true);
    expect(byProp(backupRow, "aria-label", "Edit k9w backup failed namespaces")).toHaveLength(0);
    expect(one(backupRow, "id", "al-th-backup-failed").props).toMatchObject({
      min: 1,
      max: 8760,
      value: 26,
      "aria-label": "k9w backup failed threshold in hours",
    });
    expect(plain(backupRow)).toContain("backups are not configured");

    // Threshold validation for hours unit on backup-failed.
    const backupTh = one(pri.root, "id", "al-th-backup-failed");
    const saveBtn = findAll(one(pri.root, "aria-label", "Save actions"), "button")[0]!;
    inputVal(backupTh, "9000");
    expect(backupTh.props["aria-invalid"]).toBe(true);
    click(saveBtn);
    await tick();
    expect(h.puts).toHaveLength(0);
    expect(flash).toHaveBeenCalledWith("k9w backup failed threshold must be a whole number from 1 to 8760 hours.", "err");
  });

  it("B-1/B-6/B-25: shows @bot link code with Copy, renders locked SourceBadge on Mattermost Helm fields with matching label/id, and disables child Secret switches when parent is off", async () => {
    h.views.prod = makeView("prod", {
      channels: [
        {
          id: "mattermost",
          type: "mattermost",
          name: "Ops MM",
          nameSource: "file",
          enabled: true,
          source: "file",
          configured: true,
          apiUrl: "https://chat.example.com",
          wsUrl: "wss://chat.example.com/api/v4/websocket",
          configSource: "file",
          channelId: "",
          channelSource: "",
          tokenSet: true,
          tokenSource: "file",
          storable: true,
          botName: "k9w_ops_bot",
          state: "ok",
        },
        {
          id: "mm-web",
          type: "mattermost",
          name: "Web MM",
          enabled: true,
          source: "web",
          configured: true,
          apiUrl: "https://chat2.example.com",
          channelId: "",
          tokenSet: false,
          storable: true,
        },
      ],
      settings: { ...makeView("prod").settings, privateSecrets: false },
    });
    const { root } = mountDialog();
    await tick();

    // B-6: Mattermost Helm-locked fields render SourceBadge state="locked"
    const mmRow = one(root, "id", "al-row-channel:mattermost");
    expect(byProp(mmRow, "data-source-state", "locked").length).toBeGreaterThanOrEqual(4);

    // B-6: Mattermost Bot token label[for] matches input[id]
    const mmWebRow = one(root, "id", "al-row-channel:mm-web");
    const tokInput = one(mmWebRow, "aria-label", "Mattermost-compatible bot token");
    const tokLabel = findAll(mmWebRow, "label").find((l) => plain(l).includes("Bot token"))!;
    expect(tokLabel.props.for).toBe(tokInput.props.id);

    // B-1: Mattermost link code displays @<botname> link <CODE> and Copy button
    click(one(mmRow, "data-act", "mm-link-code"));
    await tick();
    const box = one(mmRow, "data-link-code-box", "mattermost");
    expect(plain(box)).toContain("@k9w_ops_bot link ");
    expect(plain(box)).toContain("Make sure the bot is a member of the channel");
    expect(byProp(box, "data-act", "mm-copy-code")).toHaveLength(1);

    // B-25: child Secret toggles disabled & annotated when Private Secret links is off
    expect(one(root, "id", "al-in-secretsInChat").props.disabled).toBe(true);
    expect(one(root, "id", "al-in-mmSecretsInChat").props.disabled).toBe(true);
    expect(plain(one(root, "id", "al-row-secretsInChat"))).toContain("Requires Private Secret links");
    expect(plain(one(root, "id", "al-row-mmSecretsInChat"))).toContain("Requires Private Secret links");
  });
});
