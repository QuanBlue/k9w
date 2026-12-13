// Per-cluster Alerts settings panel & dialog (ClusterAlertsPanel.tsx / ClusterAlertsDialog.tsx).
// Verifies the Settings-page rule, super-admin vs cluster-admin permissions, write-only bot token
// applied on Save with step-up, non-setting row actions, keyboard shortcuts, and error paths.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import {
  defaultRule,
  KINDS,
  type AlertSettings,
  type AlertSettingsPatch,
  type AlertsView,
  type MattermostConfigInput,
  type MattermostTestInput,
  type MattermostTestResult,
  type MattermostView,
  type TokenTestResult,
} from "./api";
import { visibleRows } from "./shared";

const h = vi.hoisted(() => ({
  views: {} as Record<string, AlertsView | Error>,
  namespaces: ["default", "kube-system", "web", "api"],
  nsCalls: [] as string[],
  viewGate: null as Promise<void> | null,
  viewReads: [] as [string, unknown][],
  puts: [] as [string, AlertSettingsPatch][],
  switches: [] as [string, boolean][],
  tokens: [] as [string, string][],
  tokenTests: [] as [string, string][],
  tokenTestResult: { ok: true, botName: "k9w_bot", ms: 25 } as TokenTestResult,
  tokenTestGate: null as Promise<void> | null,
  tokenClears: [] as string[],
  mmPuts: [] as [string, MattermostConfigInput][],
  mmDeletes: [] as string[],
  mmTests: [] as [string, MattermostTestInput][],
  mmTestResult: { ok: true, botName: "bot_k9w", channelName: "alerts" } as MattermostTestResult,
  mmTestGate: null as Promise<void> | null,
  codes: [] as string[],
  codeChannels: [] as (string | undefined)[],
  unlinks: [] as string[],
  unlinkChannels: [] as (string | undefined)[],
  tests: [] as string[],
  stepUps: 0,
  refuseStepUp: null as Error | null,
  refuseCall: null as { fn: string; err: Error } | null,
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
    setClusterAlertsEnabled: async (cluster: string, on: boolean) => {
      if (h.refuseCall?.fn === "enabled") throw h.refuseCall.err;
      h.switches.push([cluster, on]);
      const cur = h.views[cluster] as AlertsView;
      const next = { ...cur, enabled: on, enabledSource: "web" as const };
      h.views[cluster] = next;
      return structuredClone(next);
    },
    putClusterAlertToken: async (cluster: string, tok: string) => {
      if (h.refuseCall?.fn === "putToken") throw h.refuseCall.err;
      h.tokens.push([cluster, tok]);
      const cur = h.views[cluster] as AlertsView;
      const next = { ...cur, tokenSet: true, tokenSource: "web" as const, tokenProblem: undefined };
      h.views[cluster] = next;
      return structuredClone(next);
    },
    testClusterAlertToken: async (cluster: string, tok: string) => {
      h.tokenTests.push([cluster, tok]);
      if (h.tokenTestGate) await h.tokenTestGate;
      if (h.refuseCall?.fn === "testToken") throw h.refuseCall.err;
      return structuredClone(h.tokenTestResult);
    },
    deleteClusterAlertToken: async (cluster: string) => {
      if (h.refuseCall?.fn === "deleteToken") throw h.refuseCall.err;
      h.tokenClears.push(cluster);
      const cur = h.views[cluster] as AlertsView;
      const next = { ...cur, tokenSet: false, tokenSource: undefined, tokenProblem: "no bot token" };
      h.views[cluster] = next;
      return structuredClone(next);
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
        ...(patch.delivery !== undefined ? { delivery: patch.delivery } : {}),
        ...(patch.chat !== undefined ? { chat: patch.chat } : {}),
        ...(patch.identity !== undefined ? { identity: patch.identity } : {}),
        ...(patch.model !== undefined ? { model: patch.model } : {}),
      };
      h.views[cluster] = { ...cur, settings: merged };
      return structuredClone(merged);
    },
    newClusterLinkCode: async (cluster: string, channel?: "telegram" | "mattermost") => {
      if (h.refuseCall?.fn === "link") throw h.refuseCall.err;
      h.codes.push(cluster);
      h.codeChannels.push(channel);
      return { code: "ABCD2345", expires: "2026-12-07T10:10:00Z" };
    },
    unlinkClusterGroup: async (cluster: string, channel?: "telegram" | "mattermost") => {
      if (h.refuseCall?.fn === "unlink") throw h.refuseCall.err;
      h.unlinks.push(cluster);
      h.unlinkChannels.push(channel);
      const cur = h.views[cluster] as AlertsView;
      if (channel === "mattermost") {
        h.views[cluster] = {
          ...cur,
          mattermost: cur.mattermost ? { ...cur.mattermost, channelId: "", channelName: "", channelSource: "", linkedAt: "" } : undefined,
        };
      } else {
        h.views[cluster] = { ...cur, linked: false, chatTitle: undefined };
      }
    },
    sendClusterAlertTest: async (cluster: string) => {
      if (h.refuseCall?.fn === "test") throw h.refuseCall.err;
      h.tests.push(cluster);
    },
    putClusterMattermost: async (cluster: string, body: MattermostConfigInput) => {
      if (h.refuseCall?.fn === "putMm") throw h.refuseCall.err;
      h.mmPuts.push([cluster, structuredClone(body)]);
      const cur = h.views[cluster] as AlertsView;
      const next: AlertsView = {
        ...cur,
        mattermost: {
          configured: true,
          source: cur.mattermost?.source === "file" ? "file" : "web",
          storable: cur.mattermost?.source === "file" ? false : true,
          apiUrl: body.apiUrl,
          wsUrl: body.wsUrl,
          channelId: body.channelId,
          botName: "bot_k9w",
          state: "ok",
          lastConnect: "2026-12-12T12:00:00Z",
          lastError: "",
          lastErrorAt: "",
          suspendedUntil: "",
        },
      };
      h.views[cluster] = next;
      return structuredClone(next);
    },
    deleteClusterMattermost: async (cluster: string) => {
      if (h.refuseCall?.fn === "deleteMm") throw h.refuseCall.err;
      h.mmDeletes.push(cluster);
      const cur = h.views[cluster] as AlertsView;
      const next: AlertsView = {
        ...cur,
        mattermost: {
          configured: false,
          source: "",
          storable: true,
          apiUrl: "",
          wsUrl: "",
          channelId: "",
          botName: "",
          state: "off",
          lastConnect: "",
          lastError: "",
          lastErrorAt: "",
          suspendedUntil: "",
        },
      };
      h.views[cluster] = next;
      return structuredClone(next);
    },
    testClusterMattermost: async (cluster: string, body: MattermostTestInput = {}) => {
      h.mmTests.push([cluster, structuredClone(body)]);
      if (h.mmTestGate) await h.mmTestGate;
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
  deliveries: [
    { id: "1", at: "2026-12-07T09:20:00Z", kind: "crashloop", state: "firing", count: 3, items: ["web/api-1: restarts"], result: "sent" },
    { id: "2", at: "2026-12-07T09:25:00Z", kind: "test", state: "test", count: 1, items: ["test"], result: "failed", error: "chat gone" },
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
  cluster: { id: string; displayName?: string; primary?: boolean } = { id: "prod", displayName: "Production", primary: false },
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
  h.puts.length = 0;
  h.switches.length = 0;
  h.tokens.length = 0;
  h.tokenTests.length = 0;
  h.tokenTestResult = { ok: true, botName: "k9w_bot", ms: 25 };
  h.tokenTestGate = null;
  h.tokenClears.length = 0;
  h.mmPuts.length = 0;
  h.mmDeletes.length = 0;
  h.mmTests.length = 0;
  h.mmTestResult = { ok: true, botName: "bot_k9w", channelName: "alerts" };
  h.mmTestGate = null;
  h.codes.length = 0;
  h.unlinks.length = 0;
  h.tests.length = 0;
  h.stepUps = 0;
  h.refuseStepUp = null;
  h.refuseCall = null;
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
  it("strictly follows the Settings-page rule: uppercase sections, no ? keys or info icons, single SaveBar with only Save and Discard, no top bar", async () => {
    const { root } = mountDialog();
    await tick();
    const txt = plain(root);
    for (const hTitle of ["ALERTS", "TELEGRAM", "RULES (2 OPEN)", "LIMITS", "ASSISTANT IN THE GROUP", "DELIVERY LOG (2)"]) {
      expect(txt).toContain(hTitle);
    }
    expect(txt).not.toContain("MATTERMOST-COMPATIBLE");
    expect(txt).not.toContain("? keys");
    const alertsTip = one(root, "data-alerts-summary");
    expect(alertsTip.props.role).toBe("tooltip");
    expect(one(root, "id", "al-in-enabled").props["aria-describedby"]).toBe(alertsTip.props.id);
    expect(byProp(root, "data-act", "keys")).toHaveLength(0);
    expect(byProp(root, "class", "al-bar")).toHaveLength(0);
    expect(byProp(root, "class", "al-keys")).toHaveLength(0);
    const saveBar = one(root, "aria-label", "Save actions");
    const btns = findAll(saveBar, "button");
    expect(btns.map((b) => plain(b))).toEqual(["<s> Save", "<d> Discard"]);
    expect(txt).toContain("may not list these objects");
    expect(txt).toContain("chat gone");

    // Toggle shortcuts modal via ? key in standalone dialog and close via ? / Esc.
    const wrap = one(root, "class", "set-wrap al-dlg-wrap");
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("?"));
    expect(byProp(root, "data-keys-panel")).toHaveLength(1);
    expect(textOf(one(root, "data-keys-panel"))).toContain("Generate Telegram group link code");
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Escape"));
    expect(byProp(root, "data-keys-panel")).toHaveLength(0);
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("?"));
    expect(byProp(root, "data-keys-panel")).toHaveLength(1);
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("?"));
    expect(byProp(root, "data-keys-panel")).toHaveLength(0);
  });

  it("applies bot token, switch, rules, limits, and assistant edits in one step-up on Save, and supports clearing token with ×", async () => {
    const { root, onChanged } = mountDialog();
    await tick();

    // Existing token starts masked; click <Edit>, type replacement token, click <Test>, edit rules, then toggle switch off.
    expect(textOf(one(root, "class", "al-token-masked"))).toBe("••••••••••••");
    expect(byProp(root, "id", "al-in-token")).toHaveLength(0);
    click(one(root, "class", "btn al-token-edit"));
    const tokIn = one(root, "id", "al-in-token");
    (tokIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:NEW-SECRET-TOKEN" } });
    click(one(root, "class", "btn al-token-test"));
    await tick();
    expect(h.tokenTests).toEqual([["prod", "123456:NEW-SECRET-TOKEN"]]);
    click(one(root, "id", "al-on-crashloop"));
    const thPod = one(root, "id", "al-th-podfailed");
    (thPod.props.onInput as (e: unknown) => void)({ currentTarget: { value: "15" } });
    expect(textOf(root)).toContain("all namespaces");
    expect(byProp(root, "id", "al-inc-podfailed")).toHaveLength(0);
    click(one(root, "aria-label", "Edit Pod failed namespaces"));
    // Open "only ns" multi-select dropdown and toggle "web" & "api"
    const incBtn = one(root, "id", "al-inc-podfailed");
    expect(incBtn.props.class).toContain("k-select");
    click(incBtn);
    const incPop = one(root, "class", "k-pop al-ns-pop");
    const incOpts = walk(incPop, (n) => n.props.role === "option");
    expect(incOpts.map((o) => textOf(o).trim())).toEqual(["api", "default", "kube-system", "web"]);
    click(incOpts.find((o) => textOf(o).includes("web"))!);
    click(incOpts.find((o) => textOf(o).includes("api"))!);
    click(incBtn); // close dropdown

    // Open "not ns" multi-select dropdown and select "kube-system" (and exercise filter + Enter custom add/remove)
    const excBtn = one(root, "id", "al-exc-podfailed");
    click(excBtn);
    const excPop = one(root, "class", "k-pop al-ns-pop");
    const excOpts = walk(excPop, (n) => n.props.role === "option");
    click(excOpts.find((o) => textOf(o).includes("kube-system"))!);
    click(excBtn);

    click(one(root, "aria-label", "Done editing Pod failed namespaces"));
    expect(textOf(root)).toContain("only: web, api · except: kube-system");
    const repIn = one(root, "id", "al-in-repeat");
    (repIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "8" } });
    const maxIn = one(root, "id", "al-in-max");
    (maxIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "30" } });
    click(one(root, "id", "al-in-chat"));
    // Toggle privateSecrets via Check onChange, undo, re-enable via keyboard Space, reset, and re-enable for Save
    const psIn = one(root, "id", "al-in-privateSecrets");
    (psIn.props.onChange as (e: unknown) => void)({ currentTarget: { checked: true } });
    expect(textOf(one(root, "data-setting", "privateSecrets"))).toContain("edited");
    click(one(root, "aria-label", "Undo private Secret links change"));
    expect(textOf(one(root, "data-setting", "privateSecrets"))).not.toContain("edited");
    click(one(root, "id", "al-row-privateSecrets"));
    const wrapEl = one(root, "class", "set-wrap al-dlg-wrap");
    (wrapEl.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent(" "));
    expect(textOf(one(root, "data-setting", "privateSecrets"))).toContain("edited");
    click(one(root, "aria-label", "Reset private Secret links to default"));
    expect(textOf(one(root, "data-setting", "privateSecrets"))).not.toContain("edited");
    (psIn.props.onChange as (e: unknown) => void)({ currentTarget: { checked: true } });
    const scIn = one(root, "id", "al-in-secretsInChat");
    (scIn.props.onChange as (e: unknown) => void)({ currentTarget: { checked: true } });
    expect(textOf(one(root, "data-setting", "secretsInChat"))).toContain("edited");
    click(one(root, "aria-label", "Undo Secrets in private chat change"));
    expect(textOf(one(root, "data-setting", "secretsInChat"))).not.toContain("edited");
    click(one(root, "id", "al-row-secretsInChat"));
    (wrapEl.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent(" "));
    click(one(root, "aria-label", "Reset Secrets in private chat to default"));
    expect(textOf(one(root, "data-setting", "secretsInChat"))).not.toContain("edited");
    (scIn.props.onChange as (e: unknown) => void)({ currentTarget: { checked: true } });
    // Open chat Allowed namespaces multi-select dropdown and select "web"
    const nsBtn = one(root, "id", "al-in-ns");
    click(nsBtn);
    const nsPop = one(root, "class", "k-pop al-ns-pop");
    const nsOpts = walk(nsPop, (n) => n.props.role === "option");
    click(nsOpts.find((o) => textOf(o).includes("web"))!);
    click(nsBtn);
    click(one(root, "id", "al-in-enabled"));

    expect(textOf(one(root, "aria-label", "Save actions"))).toContain("changes");

    // Save via SaveBar button (single step-up).
    const saveBtn = findAll(one(root, "aria-label", "Save actions"), "button")[0]!;
    click(saveBtn);
    await tick();

    expect(h.stepUps).toBe(1);
    expect(h.tokens).toEqual([["prod", "123456:NEW-SECRET-TOKEN"]]);
    expect(h.switches).toEqual([["prod", false]]);
    expect(h.puts).toHaveLength(1);
    expect(h.puts[0]![0]).toBe("prod");
    expect(h.puts[0]![1].repeatHours).toBe(8);
    expect(h.puts[0]![1].maxPerHour).toBe(30);
    expect(h.puts[0]![1].chat).toBe(false);
    expect(h.puts[0]![1].privateSecrets).toBe(true);
    expect(h.puts[0]![1].secretsInChat).toBe(true);
    expect(h.puts[0]![1].identity?.namespaces).toEqual(["web"]);
    expect(h.puts[0]![1].rules?.crashloop?.enabled).toBe(false);
    expect(h.puts[0]![1].rules?.podfailed?.threshold).toBe(15);
    expect(onChanged).toHaveBeenCalled();
    // Token input cleared and never shown in DOM.
    expect(textOf(root)).not.toContain("NEW-SECRET-TOKEN");

    // Turn alerts back on, mark bot token for clear with × icon, then Save.
    click(one(root, "id", "al-in-enabled"));
    click(one(root, "data-act", "token-clear"));
    expect(textOf(one(root, "data-setting", "token"))).toContain("clearing");
    click(saveBtn);
    await tick();
    expect(h.tokenClears).toEqual(["prod"]);
  });

  it("enforces cluster-admin read-only fields (bot token, link/unlink, assistant) while letting cluster-admin save switch, rules, limits, and send test", async () => {
    h.views.prod = makeView("prod", { canManageBot: false });
    const { root } = mountDialog();
    await tick();

    // Bot token has no password input and shows read-only text.
    expect(byProp(root, "id", "al-in-token")).toHaveLength(0);
    expect(byProp(root, "data-token-readonly")).toHaveLength(1);
    // Link & unlink icons are disabled; test icon is enabled!
    expect(one(root, "data-act", "link").props.disabled).toBe(true);
    expect(one(root, "data-act", "unlink").props.disabled).toBe(true);
    expect(one(root, "data-act", "test").props.disabled).toBe(false);

    // Pressing l or u warns super-admin only.
    const wrap = one(root, "class", "set-wrap al-dlg-wrap");
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("l"));
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("u"));
    expect(h.codes).toHaveLength(0);
    expect(h.unlinks).toHaveLength(0);

    // Pressing t sends test WITHOUT step-up!
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("t"));
    await tick();
    expect(h.tests).toEqual(["prod"]);
    expect(h.stepUps).toBe(0);

    // Cluster-admin edits rules + repeatHours + switch and presses s to save -> patch omits chat/identity/model!
    click(one(root, "id", "al-on-crashloop"));
    (one(root, "id", "al-in-repeat").props.onInput as (e: unknown) => void)({ currentTarget: { value: "6" } });
    click(one(root, "id", "al-in-enabled"));
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("s"));
    await tick();
    expect(h.switches).toEqual([["prod", false]]);
    expect(h.puts).toHaveLength(1);
    expect(h.puts[0]![1].chat).toBeUndefined();
    expect(h.puts[0]![1].identity).toBeUndefined();
    expect(h.puts[0]![1].model).toBeUndefined();
    expect(h.puts[0]![1].repeatHours).toBe(6);
  });

  it("handles row-level link code, unlink confirm dialog, test message, refresh, undo/reset, discard, keyboard cursor, and error states", async () => {
    const { root, onCancel } = mountDialog();
    await tick();
    const wrap = one(root, "class", "set-wrap al-dlg-wrap");
    const fire = (k: string, target?: unknown) => (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent(k, target));

    // Clean Escape closes immediately via discard guard; clicking Keep/dirty Escape opens discard dialog.
    const modal = one(root, "data-modal");
    (modal.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Escape"));
    expect(onCancel).toHaveBeenCalledTimes(1);
    onCancel.mockClear();

    // Link code via icon + inline callout.
    click(one(root, "data-act", "link"));
    await tick();
    expect(h.codes).toEqual(["prod"]);
    expect(textOf(one(root, "data-link-code"))).toContain("/link ABCD2345");

    // Unlink via icon -> confirm dialog -> confirm.
    click(one(root, "data-act", "unlink"));
    await tick();
    expect(textOf(root)).toContain("Unlink the Telegram group");
    const form = findAll(root, "form")[0]!;
    (form.props.onSubmit as (e: unknown) => void)({ preventDefault() {} });
    await tick();
    expect(h.unlinks).toEqual(["prod"]);

    // Cursor movement j/k/g/G/PageDown/PageUp, Enter toggle, U undo, R reset, d discard.
    fire("g");
    fire("Enter"); // toggles Alerts switch
    expect(textOf(one(root, "aria-label", "Save actions"))).toContain("1 change");
    fire("U"); // undo row
    expect(textOf(one(root, "aria-label", "Save actions"))).toContain("no changes");
    fire("j"); // delivery row
    fire("j"); // token row
    fire("j"); // group row
    fire("j"); // crashloop rule
    fire(" "); // toggles crashloop off
    expect(textOf(one(root, "aria-label", "Save actions"))).toContain("1 change");
    fire("R"); // resets crashloop back to default (on)
    expect(textOf(one(root, "aria-label", "Save actions"))).toContain("no changes");
    fire("PageDown");
    fire("PageUp");
    fire("G");
    fire("k");
    fire("r"); // refresh
    await tick();

    // Discard with nothing changed warns; editing then d discards.
    fire("d");
    expect(flash).toHaveBeenCalledWith("no changes to discard", "warn");
    click(one(root, "id", "al-on-crashloop"));
    // Requesting close while dirty triggers discard guard dialog rather than closing immediately.
    (modal.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Escape"));
    expect(onCancel).not.toHaveBeenCalled();
    fire("d");
    expect(textOf(one(root, "aria-label", "Save actions"))).toContain("no changes");

    // Save with nothing changed warns.
    fire("s");
    expect(flash).toHaveBeenCalledWith("nothing to save", "warn");

    // Error on save keeps dialog open and flashes error; partial save reloads.
    h.refuseCall = { fn: "settings", err: new Error("400 bad rule") };
    click(one(root, "id", "al-on-crashloop"));
    click(one(root, "id", "al-in-enabled"));
    fire("s");
    await tick();
    expect(textOf(root)).toContain("bad rule");

    // Non-storable file token display (primary and remote clusters) and load error.
    dispose();
    h.views.default = makeView("default", { tokenStorable: false, tokenSource: "file", ai: false, deliveries: [], linked: false, codeExpires: "2026-12-07T10:10:00Z" });
    const dFile = mountDialog({ id: "default", displayName: "Primary", primary: true });
    await tick();
    expect(textOf(dFile.root)).toContain("Managed by the deployment (alerts.telegram.*).");
    expect(textOf(dFile.root)).toContain("AI assistant is off");
    expect(textOf(dFile.root)).toContain("Nothing sent yet.");
    dispose();

    h.views.prod = makeView("prod", { tokenStorable: false, tokenSource: "file", tokenSet: true });
    const dRemoteFile = mountDialog({ id: "prod", displayName: "Prod", primary: false });
    await tick();
    expect(textOf(dRemoteFile.root)).toContain("Managed by the deployment (alerts.telegram.*).");
    expect(textOf(one(dRemoteFile.root, "data-token-badge"))).toBe("set · file");
    expect(textOf(one(dRemoteFile.root, "data-token-readonly"))).toBe("set (deployment Secret)");
    expect(findAll(dRemoteFile.root, "input").some((el) => el.props.id === "al-in-token")).toBe(false);
    expect(one(dRemoteFile.root, "data-act", "token-clear").props.disabled).toBe(true);
    dispose();

    h.views.broken = new Error("503 store down");
    const dErr = mountDialog({ id: "broken" });
    await tick();
    expect(textOf(dErr.root)).toContain("store down");
  });

  it("covers all row icons, undo/reset/activate across every row, Select changes, input blur keys, action error branches, and timer poll", async () => {
    const focused = vi.fn();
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
      getElementById: () => ({ focus: focused, scrollIntoView: vi.fn() }),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    vi.useFakeTimers();

    // Cluster with non-default values so every reset-to-default & undo icon is enabled.
    h.views.prod = makeView("prod", {
      enabled: true,
      deploymentEnabled: false,
      settings: makeSettings({
        repeatHours: 12,
        maxPerHour: 50,
        chat: false,
        identity: { role: "admin", namespaces: ["web"] },
        model: "openai/gpt-4o",
      }),
    });
    const { root } = mountDialog();
    await tick();
    const wrap = one(root, "class", "set-wrap al-dlg-wrap");
    const fire = (k: string, target?: unknown) => (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent(k, target));

    // Advance timer once to exercise background poll inside dialog.
    await vi.advanceTimersByTimeAsync(10_000);
    expect(h.viewReads.some(([, o]) => (o as { background?: boolean })?.background === true)).toBe(true);

    // Trigger focus, token key handling (Enter & Escape), typing-target Escape, row click, and Select onChange.
    click(one(root, "class", "btn al-token-edit"));
    const tokIn = one(root, "id", "al-in-token");
    (tokIn.props.onFocus as () => void)();
    (tokIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter", { tagName: "INPUT" }));
    (tokIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Escape", { tagName: "INPUT" }));
    fire("Escape", { tagName: "INPUT", type: "text" });
    fire("a", { tagName: "INPUT", type: "text" });
    fire("x"); // toggle clear token via keyboard
    fire("U"); // undo token clear

    // Click every setting row and its reset/undo buttons.
    for (const setting of ["enabled", "token", "group", "repeatHours", "maxPerHour", "chat", "role", "namespaces", "model"]) {
      click(one(root, "data-setting", setting));
    }
    for (const k of KINDS) {
      click(one(root, "data-rule", k));
    }
    // Exercise Select dropdowns (role & model) and numeric/ns focus handlers.
    const roleBtn = one(root, "id", "al-in-role");
    click(roleBtn);
    const roleOpts = walk(root, (n) => n.props.role === "option");
    if (roleOpts[1]) click(roleOpts[1]);
    const modelBtn = one(root, "id", "al-in-model");
    click(modelBtn);
    const modelOpts = walk(root, (n) => n.props.role === "option");
    if (modelOpts[0]) click(modelOpts[0]);

    click(one(root, "aria-label", "Edit Pod failed namespaces"));
    for (const id of ["al-th-podfailed", "al-inc-podfailed", "al-exc-podfailed", "al-in-repeat", "al-in-max", "al-in-ns"]) {
      (one(root, "id", id).props.onFocus as () => void)();
    }
    click(one(root, "aria-label", "Done editing Pod failed namespaces"));

    // Exercise Reset (↺) and Undo (↶) icons across all rows.
    const resets = walk(root, (n) => n.tag === "button" && n.props.title?.startsWith("Reset"));
    for (const b of resets) click(b);
    const undos = walk(root, (n) => n.tag === "button" && n.props.title === "Undo change (U)");
    for (const b of undos) click(b);
    click(one(root, "aria-label", "Undo bot token change"));

    // Exercise keyboard activateRow (Enter) on every single visible row from top to bottom + U/R.
    fire("g");
    const vis = visibleRows(true, "telegram");
    for (let i = 0; i < vis.length; i++) {
      fire("Enter");
      if (vis[i] !== "enabled") {
        fire("R");
        fire("U");
      }
      fire("j");
    }

    // Exercise ConfirmDialog cancel on unlink.
    fire("u");
    await tick();
    const cancelBtn = walk(root, (n) => n.tag === "button" && plain(n).includes("Cancel"))[0];
    if (cancelBtn) click(cancelBtn);

    // Exercise error paths of link, unlink, test, and disabled guards.
    h.refuseCall = { fn: "link", err: new Error("link boom") };
    fire("l");
    await tick();
    expect(textOf(root)).toContain("link boom");

    h.refuseCall = { fn: "test", err: new Error("test boom") };
    fire("t");
    await tick();
    expect(textOf(root)).toContain("test boom");

    h.refuseCall = { fn: "unlink", err: new Error("unlink boom") };
    fire("u");
    await tick();
    const form = findAll(root, "form")[0]!;
    (form.props.onSubmit as (e: unknown) => void)({ preventDefault() {} });
    await tick();
    expect(textOf(root)).toContain("unlink boom");

    // Exercise refresh icon + toggle shortcuts modal open & closed (?, Esc, and Close button).
    fire("?");
    expect(byProp(root, "data-keys-panel")).toHaveLength(1);
    fire("a"); // ignored while shortcuts open
    expect(byProp(root, "data-keys-panel")).toHaveLength(1);
    fire("?");
    expect(byProp(root, "data-keys-panel")).toHaveLength(0);
    fire("?");
    fire("Escape");
    expect(byProp(root, "data-keys-panel")).toHaveLength(0);
    fire("?");
    click(one(root, "aria-label", "Close keyboard shortcuts"));
    click(one(root, "data-act", "refresh"));
    await tick();
    dispose();

    // Alerts off hides channel fields & shows only switch + one-line explanation; toggling on reveals non-storable note.
    h.refuseCall = null;
    h.views.prod = makeView("prod", { enabled: false, linked: false, tokenSet: false, tokenStorable: false, tokenSource: undefined, tokenProblem: "missing key" });
    const dOff = mountDialog();
    await tick();
    const wrapOff = one(dOff.root, "class", "set-wrap al-dlg-wrap");
    (wrapOff.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("l"));
    (wrapOff.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("u"));
    (wrapOff.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("t"));
    expect(byProp(dOff.root, "id", "al-row-token")).toHaveLength(0);
    expect(byProp(dOff.root, "id", "al-row-delivery")).toHaveLength(0);
    expect(textOf(one(dOff.root, "data-alerts-summary"))).toContain("Alerts are off for this cluster");
    click(one(dOff.root, "id", "al-in-enabled"));
    expect(textOf(dOff.root)).toContain("No sealing key");
    expect(textOf(one(dOff.root, "data-token-problem"))).toBe("missing key");
    dispose();

    // Cluster-admin activateRow on group (triggers test, empty chatTitle/publicURL) and chat (read-only no-op), plus resetRowToDefault no-op.
    h.views.prod = makeView("prod", { canManageBot: false, enabled: true, linked: true, chatTitle: "", publicURL: "" });
    const dCA = mountDialog();
    await tick();
    const wrapCA = one(dCA.root, "class", "set-wrap al-dlg-wrap");
    const fireCA = (k: string) => (wrapCA.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent(k));
    fireCA("g");
    fireCA("j"); // delivery
    fireCA("j"); // token (no-op)
    fireCA("Enter");
    fireCA("j"); // group -> triggers test!
    fireCA("Enter");
    await tick();
    expect(h.tests).toContain("prod");
    fireCA("G"); // model -> resetRowToDefault no-op for !canManageBot
    fireCA("R");
    fireCA("k"); // namespaces
    fireCA("k"); // role
    fireCA("k"); // chat -> Enter no-op for !canManageBot
    fireCA("Enter");
    dispose();
  });

  it("mounts ClusterAlertsPanel standalone as a tab with ref handle, onDirtyChange and onDisplayName", async () => {
    h.views.prod = makeView("prod", { displayName: "Production" });
    let api: ClusterAlertsPanelHandle | undefined;
    const dirtyEvents: boolean[] = [];
    const names: string[] = [];
    const root = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod" },
          onDirtyChange: (d: boolean) => dirtyEvents.push(d),
          onDisplayName: (n: string) => names.push(n),
          ref: (a: ClusterAlertsPanelHandle) => (api = a),
        }),
      root,
    );
    await tick();
    expect(api).toBeDefined();
    expect(api!.isDirty()).toBe(false);
    expect(names).toContain("Production");
    // No Modal wrapper when mounted directly as a tab.
    expect(findAll(root, "div").filter((n) => n.props["data-modal"] !== undefined)).toHaveLength(0);
    // Editing marks dirty via callback & handle, discard() resets cleanly.
    click(one(root, "id", "al-in-enabled"));
    expect(api!.isDirty()).toBe(true);
    expect(dirtyEvents[dirtyEvents.length - 1]).toBe(true);
    api!.discard();
    expect(api!.isDirty()).toBe(false);
    expect(dirtyEvents[dirtyEvents.length - 1]).toBe(false);
    api!.focus();
    dispose();

    // Embedded mode (mounted as ClusterEditModal's "Alerts" tab): hides SaveBar, lets s/d bubble,
    // returns null on save success and error string (including step-up cancel) on save failure.
    h.views.prod = makeView("prod", { displayName: "Production", enabled: false });
    let emb: ClusterAlertsPanelHandle | undefined;
    const embRoot = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod" },
          embedded: true,
          onFlash: flash,
          ref: (a: ClusterAlertsPanelHandle) => (emb = a),
        }),
      embRoot,
    );
    await tick();
    expect(findAll(embRoot, "div").filter((n) => n.props.role === "toolbar")).toHaveLength(0);
    // Clean save returns null without flashing.
    flash.mockClear();
    expect(await emb!.save()).toBeNull();
    expect(flash).not.toHaveBeenCalled();
    // s and d keys do not call preventDefault when embedded (bubble to modal footer).
    const wrap = one(embRoot, "class", "set-wrap al-dlg-wrap");
    const evS = keyEvent("s");
    const evD = keyEvent("d");
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(evS);
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(evD);
    expect(evS.preventDefault).not.toHaveBeenCalled();
    expect(evD.preventDefault).not.toHaveBeenCalled();
    // Embedded mode renders no ? keys link and lets ? bubble up to ClusterEditModal.
    expect(byProp(embRoot, "data-act", "keys")).toHaveLength(0);
    const evQ = keyEvent("?");
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(evQ);
    expect(evQ.preventDefault).not.toHaveBeenCalled();
    expect(byProp(embRoot, "data-keys-panel")).toHaveLength(0);
    // Embedded save success returns null without flashing.
    click(one(embRoot, "id", "al-in-enabled"));
    expect(await emb!.save()).toBeNull();
    expect(flash).not.toHaveBeenCalled();
    // Embedded save failure returns error string (including step-up cancellation).
    click(one(embRoot, "id", "al-in-enabled"));
    const { ApiError } = await import("../../api");
    h.refuseCall = { fn: "enabled", err: new ApiError(401, "stepup_required", "step up") };
    expect(await emb!.save()).toContain("two-factor verification");
    h.refuseCall = { fn: "enabled", err: new Error("500 boom") };
    expect(await emb!.save()).toContain("boom");
    h.refuseCall = null;
  });

  it("covers unmount guards, pre-load keys, and status error banner", async () => {
    let openGate!: () => void;

    // ClusterAlertsPanel: unmount while getClusterAlerts resolves/rejects is ignored; keys before load are no-ops.
    h.viewGate = new Promise((r) => (openGate = r));
    h.views.prod = makeView("prod");
    const pre = mountDialog();
    const preWrap = one(pre.root, "class", "set-wrap al-dlg-wrap");
    const firePre = (k: string, extra: Record<string, unknown> = {}) =>
      (preWrap.props.onKeyDown as (e: KeyboardEvent) => void)({ ...keyEvent(k), ...extra } as KeyboardEvent);
    firePre("U");
    firePre("R");
    firePre("s");
    firePre("l");
    firePre("u");
    firePre("t");
    firePre("x");
    dispose();
    openGate();
    await tick();

    h.viewGate = new Promise((r) => (openGate = r));
    h.views.prod = new Error("view boom");
    mountDialog();
    dispose();
    openGate();
    await tick();
    h.viewGate = null;

    // ClusterAlertsPanel: status.lastError banner, test button click, noMouseFocus, ctrlKey, button Enter, unlinking guard, unlinked test flash.
    h.views.prod = makeView("prod", {
      enabled: true,
      linked: true,
      status: { botName: "k9w_bot", lastPoll: "2026-12-07T09:30:00Z", lastError: "telegram timeout", lastErrorAt: "2026-12-07T09:29:00Z" },
    });
    const d = mountDialog();
    await tick();
    expect(textOf(one(d.root, "data-last-error", true))).toContain("telegram timeout");
    const testBtn = one(d.root, "data-act", "test");
    const mdTest = { preventDefault: vi.fn() };
    (testBtn.props.onMouseDown as (e: unknown) => void)(mdTest);
    expect(mdTest.preventDefault).toHaveBeenCalledTimes(1);
    click(testBtn);
    await tick();
    expect(h.tests).toContain("prod");

    const wrap = one(d.root, "class", "set-wrap al-dlg-wrap");
    const fireD = (e: Partial<KeyboardEvent>) => (wrap.props.onKeyDown as (ev: KeyboardEvent) => void)({ ...keyEvent(e.key ?? "j"), ...e } as KeyboardEvent);
    const ctrlEv = { ...keyEvent("j"), ctrlKey: true };
    fireD(ctrlEv);
    expect(ctrlEv.preventDefault).not.toHaveBeenCalled();
    const btnEv = keyEvent("Enter", { closest: (s: string) => (s === "button" ? {} : null) });
    fireD(btnEv);
    expect(btnEv.preventDefault).not.toHaveBeenCalled();

    // While unlink confirmation is open, panel keydown returns early.
    fireD(keyEvent("u"));
    await tick();
    const whileUnlink = keyEvent("j");
    fireD(whileUnlink);
    expect(whileUnlink.preventDefault).not.toHaveBeenCalled();
    dispose();

    // Enabled + unlinked: pressing t flashes "no group is linked".
    h.views.prod = makeView("prod", { enabled: true, linked: false, tokenSet: false });
    const dUn = mountDialog();
    await tick();
    flash.mockClear();
    const wrapUn = one(dUn.root, "class", "set-wrap al-dlg-wrap");
    (wrapUn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("t"));
    expect(flash).toHaveBeenCalledWith("no group is linked", "warn");
    dispose();
  });

  it("masks configured bot tokens and requires Edit → Test → Save token (or Cancel to keep current token)", async () => {
    // 1) Configured file token and cluster-admin views show masked indicator beside readonly label and no Edit button.
    h.views.default = makeView("default", { tokenSet: true, tokenSource: "file", tokenStorable: false });
    const dFile = mountDialog({ id: "default", displayName: "Primary", primary: true });
    await tick();
    expect(textOf(one(dFile.root, "class", "al-token-masked"))).toBe("••••••••••••");
    expect(textOf(one(dFile.root, "data-token-readonly"))).toBe("set (deployment Secret)");
    expect(byProp(dFile.root, "class", "btn al-token-edit")).toHaveLength(0);
    dispose();

    h.views.prod = makeView("prod", { canManageBot: false, tokenSet: true });
    const dCA = mountDialog();
    await tick();
    expect(textOf(one(dCA.root, "class", "al-token-masked"))).toBe("••••••••••••");
    expect(textOf(one(dCA.root, "data-token-readonly"))).toBe("set (stored)");
    expect(byProp(dCA.root, "class", "btn al-token-edit")).toHaveLength(0);
    dispose();

    // 2) Super-admin web token: starts masked with <Edit>, no #al-in-token.
    h.views.prod = makeView("prod", { tokenSet: true, tokenSource: "web", tokenStorable: true });
    const { root, onChanged } = mountDialog();
    await tick();
    expect(textOf(one(root, "class", "al-token-masked"))).toBe("••••••••••••");
    expect(byProp(root, "id", "al-in-token")).toHaveLength(0);

    // Clicking <Edit> opens password input, <Test>, disabled <Save token>, and <Cancel>.
    click(one(root, "class", "btn al-token-edit"));
    expect(byProp(root, "id", "al-in-token")).toHaveLength(1);
    expect(one(root, "class", "btn al-token-save").props.disabled).toBe(true);
    expect(textOf(one(root, "data-setting", "token"))).toContain("Test the new token before saving");

    // Test failure keeps <Save token> disabled and explains old token is kept.
    h.tokenTestResult = { ok: false, error: "telegram: 401 Unauthorized" };
    (one(root, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:BAD-TOK" } });
    click(one(root, "class", "btn al-token-test"));
    await tick();
    expect(textOf(one(root, "class", "al-token-test-state"))).toBe("telegram: 401 Unauthorized (current token unchanged)");
    expect(one(root, "class", "btn al-token-save").props.disabled).toBe(true);

    // Thrown error & empty error string paths also keep <Save token> disabled.
    h.tokenTestResult = { ok: false, error: "" };
    click(one(root, "class", "btn al-token-test"));
    await tick();
    expect(textOf(one(root, "class", "al-token-test-state"))).toBe("token test failed (current token unchanged)");

    h.refuseCall = { fn: "testToken", err: new Error("502 proxy timeout") };
    click(one(root, "class", "btn al-token-test"));
    await tick();
    expect(textOf(one(root, "class", "al-token-test-state"))).toContain("proxy timeout (current token unchanged)");
    h.refuseCall = null;

    // Cancel returns cleanly to masked view without calling putClusterAlertToken.
    click(one(root, "class", "btn al-token-cancel"));
    expect(byProp(root, "id", "al-in-token")).toHaveLength(0);
    expect(textOf(one(root, "class", "al-token-masked"))).toBe("••••••••••••");
    expect(h.tokens).toHaveLength(0);

    // Keyboard g -> j -> j -> Enter on token row opens edit; Enter inside input tests candidate token.
    const wrap = one(root, "class", "set-wrap al-dlg-wrap");
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("g"));
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("j"));
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("j"));
    (wrap.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter"));
    expect(byProp(root, "id", "al-in-token")).toHaveLength(1);
    h.tokenTestResult = { ok: true, botName: "new_k9w_bot", ms: 42 };
    (one(root, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:GOOD-TOK" } });
    (one(root, "id", "al-in-token").props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter"));
    await tick();
    expect(textOf(one(root, "class", "al-token-test-state"))).toBe("ok · @new_k9w_bot (42 ms) — click Save token to replace");
    expect(one(root, "class", "btn al-token-save").props.disabled).toBe(false);

    // Editing input after a successful test clears verification and disables <Save token>.
    (one(root, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:GOOD-TOK-2" } });
    expect(one(root, "class", "btn al-token-save").props.disabled).toBe(true);

    // Stale in-flight test resolving after Cancel is ignored.
    let resolveGate!: () => void;
    h.tokenTestGate = new Promise<void>((r) => (resolveGate = r));
    click(one(root, "class", "btn al-token-test"));
    expect(textOf(one(root, "class", "al-token-test-state"))).toBe("testing bot token…");
    click(one(root, "class", "btn al-token-cancel"));
    resolveGate();
    await tick();
    expect(byProp(root, "class", "al-token-test-state")).toHaveLength(0);
    h.tokenTestGate = null;

    // Test ok without botName renders "ok (10 ms) — click Save token to replace"; save failure keeps edit open.
    click(one(root, "class", "btn al-token-edit"));
    h.tokenTestResult = { ok: true, ms: 10 };
    (one(root, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:VERIFIED-TOK" } });
    click(one(root, "class", "btn al-token-test"));
    await tick();
    expect(textOf(one(root, "class", "al-token-test-state"))).toBe("ok (10 ms) — click Save token to replace");

    h.refuseCall = { fn: "putToken", err: new Error("403 forbidden") };
    click(one(root, "class", "btn al-token-save"));
    await tick();
    expect(textOf(root)).toContain("forbidden");
    expect(byProp(root, "id", "al-in-token")).toHaveLength(1);
    h.refuseCall = null;

    // Pressing Enter inside verified input triggers <Save token>, saves via step-up, and returns to masked view.
    h.tokens.length = 0;
    onChanged.mockClear();
    (one(root, "id", "al-in-token").props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter"));
    await tick();
    expect(h.tokens).toEqual([["prod", "123456:VERIFIED-TOK"]]);
    expect(onChanged).toHaveBeenCalled();
    expect(flash).toHaveBeenCalledWith("bot token saved for prod", "info");
    expect(byProp(root, "id", "al-in-token")).toHaveLength(0);
    expect(textOf(one(root, "class", "al-token-masked"))).toBe("••••••••••••");
    dispose();

    // Unmount during in-flight test (both resolve and reject paths) is safely ignored.
    let g2!: () => void;
    h.tokenTestGate = new Promise<void>((r) => (g2 = r));
    const dUnm = mountDialog();
    await tick();
    click(one(dUnm.root, "class", "btn al-token-edit"));
    (one(dUnm.root, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:RACE-1" } });
    click(one(dUnm.root, "class", "btn al-token-test"));
    dispose();
    g2();
    await tick();

    h.tokenTestGate = new Promise<void>((r) => (g2 = r));
    h.refuseCall = { fn: "testToken", err: new Error("boom") };
    const dUnm2 = mountDialog();
    await tick();
    click(one(dUnm2.root, "class", "btn al-token-edit"));
    (one(dUnm2.root, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:RACE-2" } });
    click(one(dUnm2.root, "class", "btn al-token-test"));
    dispose();
    g2();
    await tick();
    h.tokenTestGate = null;
    h.refuseCall = null;
  });

  it("auto-tests candidate and stored bot tokens on Save, blocks Save if test fails, and handles clear/undo/embedded step-up", async () => {
    // 1) Embedded mode: failed token test blocks Save completely (including other changes); passing test allows Save.
    h.views.prod = makeView("prod", { tokenSet: true, enabled: false });
    let emb: ClusterAlertsPanelHandle | undefined;
    const embRoot = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod" },
          embedded: true,
          onFlash: flash,
          ref: (a: ClusterAlertsPanelHandle) => (emb = a),
        }),
      embRoot,
    );
    await tick();
    click(one(embRoot, "id", "al-in-enabled"));
    click(one(embRoot, "class", "btn al-token-edit"));
    (one(embRoot, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:BAD-TOK" } });
    h.tokenTestResult = { ok: false, error: "telegram 401 unauthorized" };
    expect(await emb!.save()).toContain("telegram 401 unauthorized");
    expect(h.tokens).toHaveLength(0);

    // Passing token test on Save saves both token and switch.
    h.tokenTestResult = { ok: true, botName: "k9w_bot", ms: 20 };
    (one(embRoot, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:AUTO-OK" } });
    expect(await emb!.save()).toBeNull();
    expect(h.tokens).toEqual([["prod", "123456:AUTO-OK"]]);
    expect(h.switches).toEqual([["prod", true]]);

    // Step-up cancellation on <Save token> inside embedded mode shows friendly cancelled message.
    const { ApiError } = await import("../../api");
    click(one(embRoot, "class", "btn al-token-edit"));
    (one(embRoot, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:STEPUP" } });
    click(one(embRoot, "class", "btn al-token-test"));
    await tick();
    h.refuseStepUp = new ApiError(401, "stepup_required", "step up");
    click(one(embRoot, "class", "btn al-token-save"));
    await tick();
    expect(textOf(embRoot)).toContain("cancelled: saving needs a two-factor verification");
    h.refuseStepUp = null;
    dispose();

    // 2) Standalone Save bar auto-tests enabling alerts with stored token, blocks on failure, succeeds when ok.
    h.switches.length = 0;
    h.tokens.length = 0;
    h.tokenTests.length = 0;
    h.views.prod = makeView("prod", { tokenSet: true, enabled: false });
    const dStand = mountDialog();
    await tick();
    const saveBtn = findAll(one(dStand.root, "aria-label", "Save actions"), "button")[0]!;
    click(one(dStand.root, "id", "al-in-enabled"));
    h.tokenTestResult = { ok: false, error: "stored token revoked" };
    click(saveBtn);
    await tick();
    expect(h.tokenTests).toEqual([["prod", ""]]);
    expect(flash).toHaveBeenCalledWith("bot token test failed: stored token revoked", "err");
    expect(h.switches).toHaveLength(0);

    h.tokenTestResult = { ok: true, botName: "k9w_bot", ms: 25 };
    click(saveBtn);
    await tick();
    expect(h.switches).toEqual([["prod", true]]);

    // Clicking clear (×) while editing exits edit mode and undo (↶) returns to masked view.
    click(one(dStand.root, "data-act", "token-clear"));
    expect(byProp(dStand.root, "id", "al-in-token")).toHaveLength(0);
    expect(textOf(one(dStand.root, "data-setting", "token"))).toContain("will clear on save");
    click(one(dStand.root, "aria-label", "Undo bot token change"));
    expect(textOf(one(dStand.root, "class", "al-token-masked"))).toBe("••••••••••••");
    dispose();

    // 3) First-time setup (tokenSet: false): direct input + auto-test on Save (blocks on error, saves when ok).
    h.tokens.length = 0;
    h.tokenTests.length = 0;
    h.views.prod = makeView("prod", { tokenSet: false, tokenSource: undefined, linked: false });
    const dFirst = mountDialog();
    await tick();
    const firstIn = one(dFirst.root, "id", "al-in-token");
    expect(byProp(dFirst.root, "class", "btn al-token-edit")).toHaveLength(0);
    expect(byProp(dFirst.root, "class", "btn al-token-save")).toHaveLength(0);
    expect(byProp(dFirst.root, "class", "btn al-token-cancel")).toHaveLength(0);
    expect(byProp(dFirst.root, "class", "btn al-token-test")).toHaveLength(1);

    (firstIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:FIRST-TOK" } });
    (firstIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter")); // blurs back to list without testing
    click(one(dFirst.root, "class", "btn al-token-test"));
    await tick();
    expect(textOf(one(dFirst.root, "class", "al-token-test-state"))).toBe("ok · @k9w_bot (25 ms)");

    // Editing again clears prior test; Save auto-tests and only saves once test passes.
    (firstIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:FIRST-AUTO" } });
    click(findAll(one(dFirst.root, "aria-label", "Save actions"), "button")[0]!);
    await tick();
    expect(h.tokenTests.at(-1)).toEqual(["prod", "123456:FIRST-AUTO"]);
    expect(h.tokens).toEqual([["prod", "123456:FIRST-AUTO"]]);
    expect(textOf(one(dFirst.root, "class", "al-token-masked"))).toBe("••••••••••••");
    dispose();
  });

  it("covers NsMultiSelect keyboard/filter/custom-add/focusout/popup-close, namespaces error, inputBlurKeys, onOpenSetting, and save token error/unmount paths", async () => {
    const downs = new Set<(e: unknown) => void>();
    const focused = vi.fn();
    vi.stubGlobal("window", {
      addEventListener: (t: string, f: (e: unknown) => void) => t === "mousedown" && downs.add(f),
      removeEventListener: (t: string, f: (e: unknown) => void) => t === "mousedown" && downs.delete(f),
      innerHeight: 800,
      innerWidth: 1200,
    });
    vi.stubGlobal("document", {
      activeElement: null,
      querySelector: () => null,
      querySelectorAll: () => [],
      getElementById: () => ({ focus: focused, scrollIntoView: vi.fn() }),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    const contains = (a: Node, b: Node): boolean => a === b || a.kids.some((k) => contains(k, b));
    const patchContains = (root: Node) => walk(root, () => true).forEach((n) => ((n as any).contains = (o: Node) => contains(n, o)));

    // 1) getNamespaces failure -> empty list ("no namespaces loaded") & empty ArrowUp/ArrowDown + "press Enter to add"
    h.refuseCall = { fn: "namespaces", err: new Error("ns unavailable") };
    h.views.prod = makeView("prod", { ai: false });
    const onOpenSetting = vi.fn();
    const emptyNsRoot = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod" },
          onFlash: flash,
          onOpenSetting,
        }),
      emptyNsRoot,
    );
    await tick();
    h.refuseCall = null;

    // Open Server -> feature-ai button when ai is false and onOpenSetting is provided
    click(one(emptyNsRoot, "class", "btn banner-jump"));
    expect(onOpenSetting).toHaveBeenCalledWith("feature-ai");

    // inputBlurKeys on repeatHours & maxPerHour & podfailed threshold
    const repIn = one(emptyNsRoot, "id", "al-in-repeat");
    (repIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("a"));
    (repIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter"));
    (one(emptyNsRoot, "id", "al-in-max").props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Escape"));

    const nsBtnEmpty = one(emptyNsRoot, "id", "al-in-ns");
    (nsBtnEmpty.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("a")); // ignored when closed
    (nsBtnEmpty.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("ArrowDown"));
    expect(textOf(one(emptyNsRoot, "class", "k-pop al-ns-pop"))).toContain("no namespaces loaded");
    const emptyFilter = one(emptyNsRoot, "class", "k-pop-filter");
    (emptyFilter.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("ArrowDown"));
    (emptyFilter.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("ArrowUp"));
    (emptyFilter.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter"));
    (emptyFilter.props.onInput as (e: unknown) => void)({ currentTarget: { value: "ghost-ns" } });
    expect(textOf(one(emptyNsRoot, "class", "k-pop al-ns-pop"))).toContain("press Enter to add");
    (nsBtnEmpty.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Escape"));
    expect(byProp(emptyNsRoot, "class", "k-pop al-ns-pop")).toHaveLength(0);
    dispose();

    // 2) Full NsMultiSelect interaction with loaded namespaces: keyboard, filter, custom add, remove chip, mousemove, focusout, outside mousedown
    const dNs = mountDialog();
    await tick();
    const nsBtn = one(dNs.root, "id", "al-in-ns");
    (nsBtn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter"));
    const pop = one(dNs.root, "class", "k-pop al-ns-pop");
    const filterIn = one(pop, "class", "k-pop-filter");
    const opts = walk(pop, (n) => n.props.role === "option");
    (opts[1]!.props.onMouseMove as () => void)();
    (filterIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("ArrowDown"));
    (filterIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("ArrowUp"));
    (filterIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter")); // raw === "" -> toggles active ("api")
    (filterIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "we" } });
    expect(walk(one(dNs.root, "class", "k-pop al-ns-pop"), (n) => n.props.role === "option")).toHaveLength(1);
    (filterIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "web" } });
    (filterIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter")); // single matching option
    (filterIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "custom-ns, web, custom-two" } });
    (filterIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter")); // multi/custom add (triggers allOptions selected branch)
    (filterIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: ",,," } });
    (filterIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter")); // items.length === 0 fallback
    (filterIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "" } });
    (filterIn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Escape"));
    expect(byProp(dNs.root, "class", "k-pop al-ns-pop")).toHaveLength(0);

    // Chip × remove mousedown + click
    const rmChip = one(dNs.root, "aria-label", "Remove custom-ns");
    const mdChip = { preventDefault: vi.fn() };
    (rmChip.props.onMouseDown as (e: unknown) => void)(mdChip);
    expect(mdChip.preventDefault).toHaveBeenCalled();
    click(rmChip);
    expect(byProp(dNs.root, "aria-label", "Remove custom-ns")).toHaveLength(0);

    // focusOut inside stays open, focusOut outside closes; usePopup outside mousedown closes
    (nsBtn.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent(" "));
    patchContains(dNs.root);
    const wrapMulti = one(dNs.root, "class", "set-multi al-ns-multi");
    (wrapMulti.props.onFocusOut as (e: { relatedTarget: unknown }) => void)({ relatedTarget: nsBtn });
    expect(byProp(dNs.root, "class", "k-pop al-ns-pop")).toHaveLength(1);
    (wrapMulti.props.onFocusOut as (e: { relatedTarget: unknown }) => void)({ relatedTarget: null });
    expect(byProp(dNs.root, "class", "k-pop al-ns-pop")).toHaveLength(0);

    click(nsBtn);
    patchContains(dNs.root);
    const outsideNode = createNode("outside");
    downs.forEach((f) => f({ target: outsideNode, stopPropagation: vi.fn(), preventDefault: vi.fn() }));
    expect(byProp(dNs.root, "class", "k-pop al-ns-pop")).toHaveLength(0);
    dispose();

    // 3) First-time setup (tokenSet: false): Enter on token row focuses #al-in-token (L912); standalone save token fail + throw
    h.views.prod = makeView("prod", { tokenSet: false, tokenSource: undefined, linked: false });
    const dTok = mountDialog();
    await tick();
    const wrapTok = one(dTok.root, "class", "set-wrap al-dlg-wrap");
    (wrapTok.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("g"));
    (wrapTok.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("j"));
    (wrapTok.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("j"));
    focused.mockClear();
    (wrapTok.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter"));
    expect(focused).toHaveBeenCalled();

    (one(dTok.root, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:BAD-DRAFT" } });
    const saveBtn = findAll(one(dTok.root, "aria-label", "Save actions"), "button")[0]!;
    h.tokenTestResult = { ok: false, error: "bad draft" };
    click(saveBtn);
    await tick();
    expect(flash).toHaveBeenLastCalledWith("bot token test failed: bad draft", "err");

    h.refuseCall = { fn: "testToken", err: new Error("draft network") };
    click(saveBtn);
    await tick();
    expect(flash).toHaveBeenLastCalledWith("bot token test failed: draft network", "err");
    h.refuseCall = null;
    dispose();

    // 4) Standalone stored-token test throw + Embedded draft & stored-token test throw
    h.views.prod = makeView("prod", { tokenSet: true, enabled: false });
    const dStored = mountDialog();
    await tick();
    click(one(dStored.root, "id", "al-in-enabled"));
    h.refuseCall = { fn: "testToken", err: new Error("stored network") };
    click(findAll(one(dStored.root, "aria-label", "Save actions"), "button")[0]!);
    await tick();
    expect(flash).toHaveBeenLastCalledWith("bot token test failed: stored network", "err");
    h.refuseCall = null;
    dispose();

    let emb: ClusterAlertsPanelHandle | undefined;
    const embRoot = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod" },
          embedded: true,
          onFlash: flash,
          ref: (a: ClusterAlertsPanelHandle) => (emb = a),
        }),
      embRoot,
    );
    await tick();
    click(one(embRoot, "id", "al-in-enabled"));
    h.refuseCall = { fn: "testToken", err: new Error("stored emb err") };
    expect(await emb!.save()).toBe("bot token test failed: stored emb err");
    click(one(embRoot, "class", "btn al-token-edit"));
    (one(embRoot, "id", "al-in-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "123456:EMB-ERR" } });
    h.refuseCall = { fn: "testToken", err: new Error("draft emb err") };
    expect(await emb!.save()).toBe("bot token test failed: draft emb err");
    h.refuseCall = null;

    // 5) Unmount while save() draft token test or stored token test is in-flight
    let gate!: () => void;
    h.tokenTestGate = new Promise<void>((r) => (gate = r));
    const pDraftUnm = emb!.save();
    dispose();
    gate();
    expect(await pDraftUnm).toBeNull();
    h.tokenTestGate = null;

    let emb2: ClusterAlertsPanelHandle | undefined;
    const emb2Root = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod" },
          embedded: true,
          onFlash: flash,
          ref: (a: ClusterAlertsPanelHandle) => (emb2 = a),
        }),
      emb2Root,
    );
    await tick();
    click(one(emb2Root, "id", "al-in-enabled"));
    h.tokenTestGate = new Promise<void>((r) => (gate = r));
    const pStoredUnm = emb2!.save();
    dispose();
    gate();
    expect(await pStoredUnm).toBeNull();
    h.tokenTestGate = null;
  });

  it("configures, validates, tests, updates, replaces token, removes Mattermost-compatible channel and switches delivery", async () => {
    const ch1 = "chan000000000000000alerts0";
    const ch2 = "chan000000000000000alerts1";
    const focused = vi.fn();
    vi.stubGlobal("document", {
      activeElement: null,
      querySelector: () => null,
      querySelectorAll: () => [],
      getElementById: () => ({ focus: focused, scrollIntoView: vi.fn() }),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });

    // 1) Unconfigured cluster: switch channel type to Mattermost-compatible; client-side validation blocks Test and Save; valid draft tests and saves.
    h.views.prod = makeView("prod", { tokenSet: false, tokenSource: undefined, linked: false });
    const d1 = mountDialog();
    await tick();
    expect(plain(d1.root)).not.toContain("MATTERMOST-COMPATIBLE");
    const delBtn = one(d1.root, "id", "al-in-delivery");
    click(delBtn);
    const delOpts = walk(d1.root, (n) => n.props.role === "option");
    click(delOpts.find((o) => textOf(o).includes("Mattermost-compatible"))!);
    expect(textOf(one(d1.root, "data-setting", "delivery"))).toContain("was Telegram");
    const txt1 = plain(d1.root);
    expect(txt1).toContain("MATTERMOST-COMPATIBLE");
    expect(txt1).not.toContain("TELEGRAM");
    expect(txt1).toContain("REST base URL. Some platforms built on the Mattermost API route bots through a separate gateway URL; use it here.");
    expect(txt1).toContain("Chat server WebSocket, e.g. wss://chat.example.com/api/v4/websocket. Empty: derived from the API URL (most deployments only need API URL).");
    expect(txt1).toContain("channel menu > View Info");
    expect(textOf(one(d1.root, "data-mm-token-badge"))).toBe("not set");

    // Clicking Test with empty fields fails client-side validation without calling backend (channelId is optional).
    click(one(d1.root, "data-act", "mm-remove")); // unconfigured guard no-op
    click(one(d1.root, "class", "btn al-mm-test"));
    expect(h.mmTests).toHaveLength(0);
    expect(textOf(one(d1.root, "data-mm-test-state"))).toContain("API URL is required");
    expect(textOf(one(d1.root, "data-mm-err", "apiUrl"))).toContain("API URL is required");
    expect(byProp(d1.root, "data-mm-err", "channelId")).toHaveLength(0);
    expect(textOf(one(d1.root, "data-mm-err", "token"))).toContain("Bot token is required");

    // Enter invalid values and verify Save blocks cleanly.
    const apiIn = one(d1.root, "id", "al-in-mm-api");
    const wsIn = one(d1.root, "id", "al-in-mm-ws");
    const chIn = one(d1.root, "id", "al-in-mm-channel");
    const mmTokIn = one(d1.root, "id", "al-in-mm-token");
    (apiIn.props.onFocus as () => void)();
    (wsIn.props.onFocus as () => void)();
    (chIn.props.onFocus as () => void)();
    (mmTokIn.props.onFocus as () => void)();
    (apiIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "ftp://bad.example.com" } });
    (wsIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "https://wrong-scheme.example.com" } });
    (chIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "BAD_ID" } });
    const saveBtn = findAll(one(d1.root, "aria-label", "Save actions"), "button")[0]!;
    click(saveBtn);
    await tick();
    expect(h.mmPuts).toHaveLength(0);
    expect(textOf(one(d1.root, "data-mm-err", "wsUrl"))).toContain("wss://");

    // Undo icons on API URL, WS URL, Channel ID
    click(one(d1.root, "aria-label", "Undo API URL change"));
    click(one(d1.root, "aria-label", "Undo WebSocket URL change"));
    click(one(d1.root, "aria-label", "Undo Channel ID change"));

    // Fill valid config: empty WS URL shows derived preview; Test returns botName + channelName; Test error handled.
    (apiIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "https://bot-gateway.example.com" } });
    expect(textOf(d1.root)).toContain("Derived: wss://bot-gateway.example.com/api/v4/websocket");
    (wsIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "wss://chat.example.com/api/v4/websocket" } });
    (chIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: ch1 } });
    (mmTokIn.props.onInput as (e: unknown) => void)({ currentTarget: { value: "mm-write-only-tok" } });

    h.mmTestResult = { ok: false, error: "403 missing capability" };
    click(one(d1.root, "class", "btn al-mm-test"));
    await tick();
    expect(textOf(one(d1.root, "data-mm-test-state"))).toBe("403 missing capability");

    h.refuseCall = { fn: "testMm", err: new Error("502 gateway down") };
    click(one(d1.root, "class", "btn al-mm-test"));
    await tick();
    expect(textOf(one(d1.root, "data-mm-test-state"))).toContain("gateway down");
    h.refuseCall = null;

    h.mmTestResult = { ok: true, botName: "bot_k9w", channelName: "ops-alerts" };
    click(one(d1.root, "class", "btn al-mm-test"));
    await tick();
    expect(h.mmTests.at(-1)).toEqual([
      "prod",
      { apiUrl: "https://bot-gateway.example.com", wsUrl: "wss://chat.example.com/api/v4/websocket", channelId: ch1, token: "mm-write-only-tok" },
    ]);
    expect(textOf(one(d1.root, "data-mm-test-state"))).toBe("ok · @bot_k9w · #ops-alerts");

    // Save both Mattermost-compatible config and delivery in one step-up.
    click(saveBtn);
    await tick();
    expect(h.mmPuts).toEqual([
      [
        "prod",
        {
          apiUrl: "https://bot-gateway.example.com",
          wsUrl: "wss://chat.example.com/api/v4/websocket",
          channelId: ch1,
          token: "mm-write-only-tok",
        },
      ],
    ]);
    expect(h.puts.at(-1)![1].delivery).toBe("mattermost");
    // Token is write-only: cleared after Save and never shown in DOM.
    expect(textOf(d1.root)).not.toContain("mm-write-only-tok");
    expect(textOf(one(d1.root, "data-mm-token-badge"))).toBe("Configured");
    expect(byProp(d1.root, "id", "al-in-mm-token")).toHaveLength(0);

    // Test delivery (`t` key) works when delivery === "mattermost" even if Telegram is unlinked!
    const wrap1 = one(d1.root, "class", "set-wrap al-dlg-wrap");
    (wrap1.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("t"));
    await tick();
    expect(h.tests).toContain("prod");

    // 2) Already configured: update Channel ID without typing token -> sends empty token (keeps stored one);
    // Test with stored token omits token field; Replace / Cancel / Remove / Keep / Undo flows.
    click(one(d1.root, "class", "btn al-mm-test"));
    await tick();
    expect(h.mmTests.at(-1)).toEqual(["prod", { apiUrl: "https://bot-gateway.example.com", wsUrl: "wss://chat.example.com/api/v4/websocket", channelId: ch1 }]);

    (one(d1.root, "id", "al-in-mm-channel").props.onInput as (e: unknown) => void)({ currentTarget: { value: ch2 } });
    click(saveBtn);
    await tick();
    expect(h.mmPuts.at(-1)).toEqual([
      "prod",
      {
        apiUrl: "https://bot-gateway.example.com",
        wsUrl: "wss://chat.example.com/api/v4/websocket",
        channelId: ch2,
        token: "",
      },
    ]);

    // Direct <Remove> from masked view -> <Keep>, then keyboard Enter on mmToken opens Replace,
    // then Replace -> type -> Undo -> Replace -> Cancel -> Replace -> Remove -> Keep -> × icon -> Save (DELETE)
    click(one(d1.root, "class", "btn al-mm-remove"));
    expect(textOf(one(d1.root, "data-setting", "mmToken"))).toContain("will remove on save");
    click(one(d1.root, "class", "btn al-mm-keep"));
    click(one(d1.root, "id", "al-row-mmToken"));
    (wrap1.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("Enter"));
    expect(byProp(d1.root, "id", "al-in-mm-token")).toHaveLength(1);
    (one(d1.root, "id", "al-in-mm-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "new-tok" } });
    click(one(d1.root, "aria-label", "Undo Mattermost-compatible token change"));
    expect(byProp(d1.root, "id", "al-in-mm-token")).toHaveLength(0);

    click(one(d1.root, "class", "btn al-mm-replace"));
    click(one(d1.root, "class", "btn al-mm-cancel"));
    expect(byProp(d1.root, "id", "al-in-mm-token")).toHaveLength(0);

    click(one(d1.root, "class", "btn al-mm-replace"));
    click(one(d1.root, "class", "btn al-mm-remove"));
    expect(textOf(one(d1.root, "data-setting", "mmToken"))).toContain("will remove on save");
    click(one(d1.root, "class", "btn al-mm-keep"));
    expect(textOf(one(d1.root, "data-setting", "mmToken"))).not.toContain("will remove on save");

    click(one(d1.root, "data-act", "mm-remove"));
    expect(textOf(one(d1.root, "data-setting", "mmToken"))).toContain("removing");
    click(saveBtn);
    await tick();
    expect(h.mmDeletes).toEqual(["prod"]);
    expect(textOf(one(d1.root, "data-mm-token-badge"))).toBe("not set");

    // Delivery undo / reset icons and unconfigured mattermost/both test warnings
    click(one(d1.root, "aria-label", "Reset deliver alerts to default"));
    click(one(d1.root, "aria-label", "Undo deliver alerts change"));
    flash.mockClear();
    (wrap1.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("t"));
    expect(flash).toHaveBeenCalledWith("Mattermost-compatible channel is not configured", "warn");
    dispose();

    // 3) Embedded mode validation failure returns error string; stale/unmounted mmTest ignored; "both" unconfigured warning.
    h.views.prod = makeView("prod", {
      tokenSet: true,
      linked: false,
      settings: makeSettings({ delivery: "both" }),
    });
    let emb: ClusterAlertsPanelHandle | undefined;
    const embRoot = createNode("root");
    dispose = render(
      () =>
        createComponent(ClusterAlertsPanel as any, {
          cluster: { id: "prod" },
          embedded: true,
          onFlash: flash,
          ref: (a: ClusterAlertsPanelHandle) => (emb = a),
        }),
      embRoot,
    );
    await tick();
    flash.mockClear();
    (one(embRoot, "class", "set-wrap al-dlg-wrap").props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("t"));
    expect(flash).toHaveBeenCalledWith("no alert channel is configured", "warn");
    (one(embRoot, "id", "al-in-mm-api").props.onInput as (e: unknown) => void)({ currentTarget: { value: "bad-url" } });
    expect(await emb!.save()).toContain("Mattermost-compatible:");

    // Unmount during in-flight Mattermost test (both resolve & reject)
    let releaseMm!: () => void;
    h.mmTestGate = new Promise<void>((r) => (releaseMm = r));
    (one(embRoot, "id", "al-in-mm-api").props.onInput as (e: unknown) => void)({ currentTarget: { value: "https://chat.example.com" } });
    (one(embRoot, "id", "al-in-mm-channel").props.onInput as (e: unknown) => void)({ currentTarget: { value: ch1 } });
    (one(embRoot, "id", "al-in-mm-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "tok" } });
    click(one(embRoot, "class", "btn al-mm-test"));
    expect(textOf(one(embRoot, "data-mm-test-state"))).toBe("testing connection…");
    dispose();
    releaseMm();
    await tick();

    h.mmTestGate = new Promise<void>((r) => (releaseMm = r));
    h.refuseCall = { fn: "testMm", err: new Error("late fail") };
    const dRace = mountDialog();
    await tick();
    (one(dRace.root, "id", "al-in-mm-api").props.onInput as (e: unknown) => void)({ currentTarget: { value: "https://chat.example.com" } });
    (one(dRace.root, "id", "al-in-mm-channel").props.onInput as (e: unknown) => void)({ currentTarget: { value: ch1 } });
    (one(dRace.root, "id", "al-in-mm-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "tok" } });
    click(one(dRace.root, "class", "btn al-mm-test"));
    dispose();
    releaseMm();
    await tick();
    h.mmTestGate = null;
    h.refuseCall = null;
  });

  it("renders Mattermost-compatible runtime states (ok, suspended, unauthorized, forbidden, error) and file/read-only views", async () => {
    const baseMm: MattermostView = {
      configured: true,
      source: "web",
      storable: true,
      apiUrl: "https://chat.example.com",
      wsUrl: "",
      channelId: "chan000000000000000alerts0",
      botName: "bot_k9w",
      state: "ok",
      lastConnect: "2026-12-12T12:00:00Z",
      lastError: "",
      lastErrorAt: "",
      suspendedUntil: "",
    };

    const cases: { over: Partial<MattermostView>; wantText: string; wantErr?: string; wantLastConnect?: boolean }[] = [
      { over: { state: "ok" }, wantText: "Connected · @bot_k9w · last connect" },
      { over: { state: "suspended", suspendedUntil: "2026-12-12T12:15:00Z", lastError: "3x 429" }, wantText: "Suspended until", wantErr: "3x 429", wantLastConnect: true },
      { over: { state: "unauthorized", lastError: "401 invalid token", lastErrorAt: "2026-12-12T12:00:00Z" }, wantText: "token rejected or bot disabled", wantErr: "401 invalid token" },
      { over: { state: "forbidden", lastError: "endpoint_not_allowed" }, wantText: "missing capability", wantErr: "endpoint_not_allowed" },
      { over: { state: "error", lastError: "ws dial failed", lastErrorAt: "2026-12-12T12:01:00Z" }, wantText: "Error: ws dial failed" },
    ];
    for (const tc of cases) {
      h.views.prod = makeView("prod", { mattermost: { ...baseMm, ...tc.over } });
      const d = mountDialog();
      await tick();
      expect(textOf(one(d.root, "data-mm-status-text"))).toContain(tc.wantText);
      if (tc.wantErr) expect(textOf(one(d.root, "data-mm-last-error"))).toContain(tc.wantErr);
      if (tc.wantLastConnect) expect(textOf(one(d.root, "data-mm-last-connect"))).toContain("Last connect:");
      dispose();
    }

    // File-configured Mattermost token: token is "set in deployment" (Replace/Remove disabled),
    // but super-admin can still edit API URL/Channel ID, Test, and Save with empty token!
    const chFile = "chan000000000000000alerts2";
    h.views.prod = makeView("prod", { mattermost: { ...baseMm, configured: false, source: "file", storable: false, apiUrl: "", channelId: "" } });
    const dFile = mountDialog();
    await tick();
    expect(textOf(one(dFile.root, "data-mm-token-badge"))).toBe("set in deployment");
    expect(textOf(one(dFile.root, "data-mm-token-readonly"))).toBe("set in deployment");
    expect(textOf(dFile.root)).toContain("Managed by the deployment (alerts.mattermost.*).");
    expect(byProp(dFile.root, "class", "btn al-mm-replace")).toHaveLength(0);
    expect(byProp(dFile.root, "class", "btn al-mm-remove")).toHaveLength(0);
    expect(one(dFile.root, "data-act", "mm-remove").props.disabled).toBe(true);
    (one(dFile.root, "id", "al-in-mm-api").props.onInput as (e: unknown) => void)({ currentTarget: { value: "https://chat.example.com" } });
    (one(dFile.root, "id", "al-in-mm-channel").props.onInput as (e: unknown) => void)({ currentTarget: { value: chFile } });
    click(one(dFile.root, "class", "btn al-mm-test"));
    await tick();
    expect(textOf(one(dFile.root, "data-mm-test-state"))).toBe("ok · @bot_k9w · #alerts");
    click(findAll(one(dFile.root, "aria-label", "Save actions"), "button")[0]!);
    await tick();
    expect(h.mmPuts.at(-1)).toEqual(["prod", { apiUrl: "https://chat.example.com", wsUrl: "", channelId: chFile, token: "" }]);
    expect(one(dFile.root, "data-act", "mm-remove").props.disabled).toBe(true);
    dispose();

    // Cluster-admin read-only view: Mattermost AND Delivery are read-only; saving a rule omits delivery!
    h.views.prod = makeView("prod", { canManageBot: false, settings: makeSettings({ delivery: "mattermost" }), mattermost: baseMm });
    const dCA = mountDialog();
    await tick();
    expect(textOf(one(dCA.root, "data-mm-token-readonly"))).toBe("Configured");
    expect(byProp(dCA.root, "class", "btn al-mm-test")).toHaveLength(0);
    expect(byProp(dCA.root, "id", "al-in-delivery")).toHaveLength(0);
    expect(textOf(one(dCA.root, "data-delivery-readonly"))).toBe("Mattermost-compatible");
    expect(textOf(one(dCA.root, "data-setting", "delivery"))).toContain("k9w:super-admin");
    expect(one(dCA.root, "aria-label", "Reset deliver alerts to default").props.disabled).toBe(true);
    // Keyboard R on delivery row is a no-op for cluster-admin
    click(one(dCA.root, "id", "al-row-delivery"));
    (one(dCA.root, "class", "set-wrap al-dlg-wrap").props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("R"));
    expect(textOf(one(dCA.root, "data-delivery-readonly"))).toBe("Mattermost-compatible");
    // Toggle a rule and Save -> delivery must NOT be sent in AlertSettingsPatch
    const putsBefore = h.puts.length;
    click(one(dCA.root, "aria-label", "Crash loop enabled"));
    click(findAll(one(dCA.root, "aria-label", "Save actions"), "button")[0]!);
    await tick();
    expect(h.puts.length).toBe(putsBefore + 1);
    expect(h.puts.at(-1)![1].delivery).toBeUndefined();
    dispose();

    // storable: false (no TokenKey) view: all Mattermost rows read-only
    h.views.prod = makeView("prod", { tokenStorable: true, settings: makeSettings({ delivery: "mattermost" }), mattermost: { ...baseMm, configured: false, source: "", storable: false, apiUrl: "", channelId: "" } });
    const dNoKey = mountDialog();
    await tick();
    expect(textOf(dNoKey.root)).toContain("no key to store a token");
    expect(textOf(one(dNoKey.root, "data-mm-token-readonly"))).toBe("not set");
    expect(byProp(dNoKey.root, "id", "al-in-mm-api")).toHaveLength(0);
    dispose();

    // 409 token_from_file, config_from_file and 501 token_unavailable errors on Save clear MM drafts and reload view
    for (const apiErr of [
      new ApiError(409, "token_from_file", "the bot token comes from the deployment (alerts.mattermost.*); change it there"),
      new ApiError(409, "config_from_file", "the Mattermost-compatible configuration comes from the deployment (alerts.mattermost.*); change it there"),
      new ApiError(501, "token_unavailable", "this installation has no key to store a bot token with"),
    ]) {
      h.views.prod = makeView("prod", { settings: makeSettings({ delivery: "mattermost" }), mattermost: { ...baseMm, configured: false, source: "", storable: true, apiUrl: "", channelId: "" } });
      h.refuseCall = { fn: "putMm", err: apiErr };
      const dErr = mountDialog();
      await tick();
      (one(dErr.root, "id", "al-in-mm-api").props.onInput as (e: unknown) => void)({ currentTarget: { value: "https://chat.example.com" } });
      (one(dErr.root, "id", "al-in-mm-channel").props.onInput as (e: unknown) => void)({ currentTarget: { value: chFile } });
      (one(dErr.root, "id", "al-in-mm-token").props.onInput as (e: unknown) => void)({ currentTarget: { value: "tok" } });
      click(findAll(one(dErr.root, "aria-label", "Save actions"), "button")[0]!);
      await tick();
      expect(textOf(dErr.root)).toContain(apiErr.message);
      h.refuseCall = null;
      dispose();
    }
  });

  it("supports DM-only Mattermost mode, channel link-code & unlink, and deployment read-only targets for both channels", async () => {
    const ch1 = "chan000000000000000alerts0";
    const baseMm: MattermostView = {
      configured: true,
      source: "web",
      configSource: "web",
      channelSource: "",
      storable: true,
      apiUrl: "https://chat.example.com",
      wsUrl: "",
      channelId: "",
      channelName: "",
      linkedAt: "",
      botName: "bot_k9w",
      state: "ok",
      lastConnect: "2026-12-12T12:00:00Z",
      lastError: "",
      lastErrorAt: "",
      suspendedUntil: "",
    };

    // 1) DM-only mode (configured without channelId): shows "No alert channel: direct messages only",
    //    Test omits channelId, link-code generates @bot_k9w link CODE, unlink works after linking!
    h.views.prod = makeView("prod", { linked: false, mattermost: baseMm });
    const dDM = mountDialog();
    await tick();
    expect(textOf(one(dDM.root, "data-mm-dm-only"))).toBe("No alert channel: direct messages only");
    expect(textOf(one(dDM.root, "data-mm-channel-badge"))).toBe("direct messages only");
    expect(one(dDM.root, "data-act", "test").props.disabled).toBe(true);
    expect(one(dDM.root, "data-act", "mm-unlink").props.disabled).toBe(true);

    h.mmTestResult = { ok: true, botName: "bot_k9w" };
    click(one(dDM.root, "class", "btn al-mm-test"));
    await tick();
    expect(h.mmTests.at(-1)).toEqual(["prod", { apiUrl: "https://chat.example.com" }]);
    expect(textOf(one(dDM.root, "data-mm-test-state"))).toBe("ok · @bot_k9w");

    // Generate Mattermost link code via `#` button on Alert channel row.
    h.codeChannels.length = 0;
    click(one(dDM.root, "data-act", "mm-link"));
    await tick();
    expect(h.codeChannels).toEqual(["mattermost"]);
    expect(textOf(one(dDM.root, "data-mm-link-code"))).toContain("@bot_k9w link ABCD2345");
    expect(byProp(dDM.root, "data-link-code")).toHaveLength(0);
    dispose();

    // 2) Linked Mattermost channel (via code): shows #Ops Alerts (id), Unlink opens confirm dialog and calls DELETE .../link?channel=mattermost!
    h.views.prod = makeView("prod", {
      linked: false,
      mattermost: {
        ...baseMm,
        channelId: ch1,
        channelName: "Ops Alerts",
        channelSource: "web",
        linkedAt: "2026-12-12T12:05:00Z",
      },
    });
    const dLinked = mountDialog();
    await tick();
    expect(byProp(dLinked.root, "data-mm-dm-only")).toHaveLength(0);
    expect(textOf(one(dLinked.root, "data-mm-channel-badge"))).toBe("linked");
    expect(textOf(one(dLinked.root, "data-mm-channel-help"))).toContain(`#Ops Alerts (${ch1})`);
    expect(one(dLinked.root, "data-act", "test").props.disabled).toBe(false);

    h.unlinkChannels.length = 0;
    click(one(dLinked.root, "data-act", "mm-unlink"));
    expect(textOf(dLinked.root)).toContain("Unlink the Mattermost-compatible channel");
    const form = findAll(dLinked.root, "form")[0]!;
    (form.props.onSubmit as (e: unknown) => void)({ preventDefault() {} });
    await tick();
    expect(h.unlinkChannels).toEqual(["mattermost"]);
    expect(textOf(one(dLinked.root, "data-mm-dm-only"))).toBe("No alert channel: direct messages only");
    dispose();

    // 3) Full deployment (Helm) config for BOTH Telegram chatId (linkSource="file") AND Mattermost (configSource="file", channelSource="file"):
    //    read-only "Set in the deployment (Helm)", link/unlink/remove disabled, Test still works with empty body {}!
    h.views.prod = makeView("prod", {
      linked: true,
      linkSource: "file",
      chatTitle: "Helm Prod Group",
      mattermost: {
        ...baseMm,
        source: "file",
        configSource: "file",
        channelSource: "file",
        storable: false,
        channelId: ch1,
      },
    });
    const dHelm = mountDialog();
    await tick();
    expect(textOf(one(dHelm.root, "data-group-badge"))).toBe("Set in the deployment (Helm)");
    expect(one(dHelm.root, "data-act", "link").props.disabled).toBe(true);
    expect(one(dHelm.root, "data-act", "unlink").props.disabled).toBe(true);
    expect(textOf(one(dHelm.root, "data-mm-configured-badge"))).toBe("Set in the deployment (Helm)");
    expect(textOf(one(dHelm.root, "data-mm-channel-badge"))).toBe("Set in the deployment (Helm)");
    expect(byProp(dHelm.root, "id", "al-in-mm-api")).toHaveLength(0);
    expect(byProp(dHelm.root, "id", "al-in-mm-ws")).toHaveLength(0);
    expect(byProp(dHelm.root, "id", "al-in-mm-channel")).toHaveLength(0);
    expect(one(dHelm.root, "data-act", "mm-link").props.disabled).toBe(true);
    expect(one(dHelm.root, "data-act", "mm-unlink").props.disabled).toBe(true);
    expect(one(dHelm.root, "data-act", "mm-remove").props.disabled).toBe(true);

    // Keyboard l / u on deployment-locked Telegram group warn cleanly without calling API.
    flash.mockClear();
    const wrapHelm = one(dHelm.root, "class", "set-wrap al-dlg-wrap");
    (wrapHelm.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("l"));
    expect(flash).toHaveBeenCalledWith("Telegram group is set in the deployment (Helm)", "warn");
    flash.mockClear();
    (wrapHelm.props.onKeyDown as (e: KeyboardEvent) => void)(keyEvent("u"));
    expect(flash).toHaveBeenCalledWith("Telegram group is set in the deployment (Helm)", "warn");

    // Test button calls testClusterMattermost(id, {}) using file values + token.
    h.mmTestResult = { ok: true, botName: "bot_k9w", channelName: "Ops" };
    click(one(dHelm.root, "class", "btn al-mm-test"));
    await tick();
    expect(h.mmTests.at(-1)).toEqual(["prod", {}]);
    expect(textOf(one(dHelm.root, "data-mm-test-state"))).toBe("ok · @bot_k9w · #Ops");
    dispose();

    // 4) Deployment Mattermost URL without channelId: URLs are read-only, while link-code (`#`) still works!
    h.views.prod = makeView("prod", {
      linked: false,
      mattermost: {
        ...baseMm,
        source: "file",
        configSource: "file",
        channelSource: "",
        storable: false,
        channelId: "",
      },
    });
    const dHelmDM = mountDialog();
    await tick();
    expect(byProp(dHelmDM.root, "id", "al-in-mm-api")).toHaveLength(0);
    expect(textOf(one(dHelmDM.root, "data-mm-channel-readonly"))).toBe("direct messages only");
    expect(one(dHelmDM.root, "data-act", "mm-link").props.disabled).toBe(false);
    dispose();
  });

  it("re-layouts by switch & channel type: off hides all channel fields, each type shows only its fields, suppresses premature errNoToken, and preserves save payloads", async () => {
    const baseMm: MattermostView = {
      configured: true,
      source: "file",
      configSource: "file",
      channelSource: "file",
      storable: false,
      apiUrl: "https://chat.example.com",
      wsUrl: "",
      channelId: "chan000000000000000alerts0",
      botName: "bot_k9w",
      state: "ok",
      lastConnect: "",
      lastError: "",
      lastErrorAt: "",
      suspendedUntil: "",
    };

    // 1) Switch off: shows ONLY the switch and a one-line explanation; no channel type, bot, rules, assistant, or deliveries.
    h.views.prod = makeView("prod", {
      enabled: false,
      tokenSet: false,
      tokenProblem: "no bot token: set it in Admin > Clusters (Alerts), or in alerts.telegram.*",
      linked: false,
    });
    const dOff = mountDialog();
    await tick();
    expect(byProp(dOff.root, "id", "al-row-enabled")).toHaveLength(1);
    expect(byProp(dOff.root, "id", "al-row-delivery")).toHaveLength(0);
    expect(byProp(dOff.root, "id", "al-row-token")).toHaveLength(0);
    expect(byProp(dOff.root, "id", "al-row-mmApiUrl")).toHaveLength(0);
    expect(byProp(dOff.root, "id", "al-row-repeatHours")).toHaveLength(0);
    expect(byProp(dOff.root, "id", "al-row-chat")).toHaveLength(0);
    expect(textOf(dOff.root)).not.toContain("DELIVERY LOG");
    expect(textOf(one(dOff.root, "data-alerts-summary"))).toContain("Alerts are off for this cluster");
    expect(textOf(dOff.root)).not.toContain("Admin > Clusters");
    expect(byProp(dOff.root, "data-token-problem")).toHaveLength(0);

    // 2) Turn switch on: Telegram selected by default, no premature tokenProblem error shown; Mattermost hidden.
    click(one(dOff.root, "id", "al-in-enabled"));
    expect(byProp(dOff.root, "id", "al-row-delivery")).toHaveLength(1);
    expect(byProp(dOff.root, "id", "al-row-token")).toHaveLength(1);
    expect(byProp(dOff.root, "id", "al-row-group")).toHaveLength(1);
    expect(byProp(dOff.root, "id", "al-row-mmApiUrl")).toHaveLength(0);
    expect(byProp(dOff.root, "id", "al-row-mmToken")).toHaveLength(0);
    expect(byProp(dOff.root, "data-token-problem")).toHaveLength(0);
    expect(textOf(dOff.root)).not.toContain("Admin > Clusters");
    expect(textOf(dOff.root)).not.toContain("? keys");

    // Switch type -> Mattermost-compatible: Telegram hides, Mattermost appears in natural order (API URL -> Bot token -> Alert channel -> WebSocket URL).
    const pickType = (label: string) => {
      click(one(dOff.root, "id", "al-in-delivery"));
      const opts = walk(dOff.root, (n) => n.props.role === "option");
      click(opts.find((o) => textOf(o).includes(label))!);
    };
    pickType("Mattermost-compatible");
    expect(byProp(dOff.root, "id", "al-row-token")).toHaveLength(0);
    expect(byProp(dOff.root, "id", "al-row-group")).toHaveLength(0);
    const mmIds = walk(dOff.root, (n) => typeof n.props.id === "string" && n.props.id.startsWith("al-row-mm")).map((n) => n.props.id);
    expect(mmIds).toEqual(["al-row-mmApiUrl", "al-row-mmToken", "al-row-mmChannelId", "al-row-mmWsUrl"]);
    // No premature Mattermost validation errors before the user touches anything or tests/saves.
    expect(byProp(dOff.root, "data-mm-err")).toHaveLength(0);

    // Switch type -> Both: both Telegram and Mattermost-compatible sections appear.
    pickType("Both");
    expect(byProp(dOff.root, "id", "al-row-token")).toHaveLength(1);
    expect(byProp(dOff.root, "id", "al-row-group")).toHaveLength(1);
    expect(byProp(dOff.root, "id", "al-row-mmApiUrl")).toHaveLength(1);
    expect(byProp(dOff.root, "id", "al-row-mmToken")).toHaveLength(1);
    dispose();

    // 3) Deployment-sourced state (Helm): values read-only with source badges; stored Telegram token <Test> works.
    h.views.default = makeView("default", {
      enabled: true,
      enabledSource: "deployment",
      deploymentEnabled: true,
      tokenSet: true,
      tokenSource: "file",
      tokenStorable: false,
      linked: true,
      linkSource: "file",
      mattermost: baseMm,
    });
    const dDep = mountDialog({ id: "default", displayName: "Primary", primary: true });
    await tick();
    expect(textOf(one(dDep.root, "data-switch-source"))).toBe("deployment");
    expect(textOf(one(dDep.root, "data-token-badge"))).toBe("set · file");
    expect(textOf(one(dDep.root, "data-token-readonly"))).toBe("set (deployment Secret)");
    expect(textOf(one(dDep.root, "data-group-badge"))).toBe("Set in the deployment (Helm)");
    expect(textOf(one(dDep.root, "data-mm-configured-badge"))).toBe("Set in the deployment (Helm)");
    expect(byProp(dDep.root, "id", "al-in-token")).toHaveLength(0);
    expect(byProp(dDep.root, "id", "al-in-mm-api")).toHaveLength(0);
    // Stored Telegram token can be tested directly via <Test> button.
    h.tokenTests.length = 0;
    h.tokenTestResult = { ok: true, botName: "helm_bot", ms: 12 };
    click(one(dDep.root, "class", "btn al-token-test"));
    await tick();
    expect(h.tokenTests).toEqual([["default", ""]]);
    expect(textOf(one(dDep.root, "class", "al-token-test-state"))).toBe("ok · @helm_bot (12 ms)");
    dispose();

    // 4) Save payloads unchanged for the same inputs (e.g. rule + repeatHours edit without touching channel type omits delivery).
    h.puts.length = 0;
    h.views.prod = makeView("prod", { enabled: true, tokenSet: true, settings: makeSettings({ delivery: "" }) });
    const dSave = mountDialog();
    await tick();
    (one(dSave.root, "id", "al-in-repeat").props.onInput as (e: unknown) => void)({ currentTarget: { value: "9" } });
    click(findAll(one(dSave.root, "aria-label", "Save actions"), "button")[0]!);
    await tick();
    expect(h.puts).toHaveLength(1);
    expect(h.puts[0]![1]).toEqual({
      rules: h.views.prod.settings.rules,
      repeatHours: 9,
      maxPerHour: 20,
      chat: true,
      privateSecrets: false,
      secretsInChat: false,
      identity: { role: "viewer", namespaces: [] },
      model: "",
    });
    expect(h.puts[0]![1].delivery).toBeUndefined();
    dispose();
  });
});
