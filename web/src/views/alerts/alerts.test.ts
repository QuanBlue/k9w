// Admin > Alerts (AlertsSection.tsx): the off state with its switch and token form, the masked
// token (set here or from a file), the link code, the rules and the group identity as saved, unlink
// behind a dialog, the test message and the delivery log.
// Mounted with the DOM-less renderer.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import type { Binding } from "../../keys";
import { EnvCtx, type Env, type ViewHandle } from "../env";
import { KINDS, parseList, type AlertsAnswer, type AlertSettings, type AlertsView } from "./api";

const h = vi.hoisted(() => ({
  answer: null as unknown,
  puts: [] as unknown[],
  codes: 0,
  unlinks: 0,
  tests: 0,
  stepUps: 0,
  switches: [] as boolean[],
  tokens: [] as string[],
  tokenClears: 0,
}));

vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  return {
    ...real,
    getAlerts: async () => structuredClone(h.answer),
    putAlertSettings: async (s: AlertSettings) => {
      h.puts.push(s);
      h.answer = { ...(h.answer as AlertsView), settings: s };
      return s;
    },
    newLinkCode: async () => {
      h.codes++;
      return { code: "ABCD2345", expires: "2026-12-07T10:10:00Z" };
    },
    unlinkGroup: async () => {
      h.unlinks++;
    },
    sendTest: async () => {
      h.tests++;
    },
    setAlertsEnabled: async (on: boolean) => {
      h.switches.push(on);
      h.answer = { ...(h.answer as AlertsView), enabled: on, enabledSource: "web" };
      return h.answer;
    },
    putAlertToken: async (t: string) => {
      h.tokens.push(t);
      h.answer = { ...(h.answer as AlertsView), tokenSet: true, tokenSource: "web", tokenProblem: undefined };
      return h.answer;
    },
    deleteAlertToken: async () => {
      h.tokenClears++;
      h.answer = { ...(h.answer as AlertsView), tokenSet: false, tokenSource: undefined, tokenProblem: "no bot token" };
      return h.answer;
    },
  };
});

vi.mock("../../auth/stepup", () => ({
  withStepUp: async <T>(fn: () => Promise<T>): Promise<T> => {
    h.stepUps++;
    return fn();
  },
}));

import AlertsSection from "./AlertsSection";

const on = (over: Partial<AlertsView> = {}): AlertsView => ({
  enabled: true,
  enabledSource: "deployment",
  deploymentEnabled: true,
  tokenStorable: true,
  tokenSource: "web",
  settings: {
    rules: Object.fromEntries(KINDS.map((k) => [k, { enabled: k !== "pvcusage", threshold: 5 }])) as AlertSettings["rules"],
    repeatHours: 4,
    maxPerHour: 20,
    chat: true,
    identity: { role: "viewer", namespaces: [] },
    model: "",
  },
  tokenSet: true,
  linked: true,
  chatTitle: "Ops team",
  linkedAt: "2026-12-07T09:00:00Z",
  status: { botName: "k9w_bot", lastPoll: "2026-12-07T09:30:00Z", ruleErrors: { certexpiry: "may not list these objects" } },
  deliveries: [{ id: "1", at: "2026-12-07T09:20:00Z", kind: "crashloop", state: "firing", count: 3, items: ["web/api-1: restarts"], result: "sent" }],
  open: 3,
  ai: true,
  models: ["p/m"],
  publicURL: "https://k9w.example.com/",
  limits: { questionsPerHour: 20, questionsPerUserPerMinute: 5 },
  ...over,
});

let view: ViewHandle | null = null;
const flash = vi.fn();
const back = vi.fn();
const env = {
  me: { groups: ["k9w:super-admin"] },
  flash,
  back,
  setView: (v: ViewHandle | null) => (view = v),
} as unknown as Env;

function mount(): Node {
  const root = createNode("root");
  render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(AlertsSection as any, {});
        },
      }) as any,
    root,
  );
  return root;
}

const all = (n: Node): Node[] => [n, ...n.kids.flatMap(all)];
const byId = (root: Node, id: string) => all(root).find((n) => n.props.id === id)!;
const byAttr = (root: Node, attr: string) => all(root).find((n) => n.props[attr] !== undefined);
const press = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);
const flush = () => vi.advanceTimersByTimeAsync(10);

beforeEach(() => {
  vi.useFakeTimers();
  Object.assign(h, { answer: on() satisfies AlertsAnswer, codes: 0, unlinks: 0, tests: 0, stepUps: 0, tokenClears: 0 });
  h.puts.length = 0;
  h.switches.length = 0;
  h.tokens.length = 0;
  view = null;
  flash.mockClear();
  back.mockClear();
  vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal("window", { addEventListener() {}, removeEventListener() {} });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Admin > Alerts", () => {
  it("with the alerts off shows the switch and the token form, not the rules", async () => {
    h.answer = on({ enabled: false, deploymentEnabled: false, tokenSet: false, tokenProblem: "no bot token: set it in Admin > Alerts", tokenSource: undefined });
    const root = mount();
    await flush();
    expect(textOf(root)).toContain("Alerts are off");
    expect(textOf(root)).toContain("Switch and bot token");
    expect(textOf(byAttr(root, "data-token")!)).toBe("not set");
    expect(textOf(byAttr(root, "data-token-problem")!)).toContain("no bot token");
    expect(byId(root, "al-token")).toBeDefined();
    expect(byId(root, "al-on-crashloop")).toBeUndefined();
    press("alertsLink");
    await flush();
    expect(h.codes).toBe(0);
    // Turning them on is one step-up away, and then the rest shows.
    byId(root, "al-enabled").props.onChange({ currentTarget: { checked: true } });
    await flush();
    expect(h.stepUps).toBe(1);
    expect(h.switches).toEqual([true]);
    expect(flash).toHaveBeenCalledWith("alerts are on");
    expect(byId(root, "al-on-crashloop")).toBeDefined();
    expect(textOf(byAttr(root, "data-switch-source")!)).toContain("set here");
  });

  it("sets and clears the bot token with a step-up, and forgets what was typed", async () => {
    h.answer = on({ tokenSet: false, tokenSource: undefined, tokenProblem: "no bot token" });
    const root = mount();
    await flush();
    const save = () => findAll(root, "button").find((b) => b.props["data-act"] === "token-save")!;
    expect(save().props.disabled).toBe(true);
    byId(root, "al-token").props.onInput({ currentTarget: { value: " 123456:ABC-secret-value " } });
    expect(byId(root, "al-token").props.type).toBe("password");
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await flush();
    expect(h.stepUps).toBe(1);
    expect(h.tokens).toEqual(["123456:ABC-secret-value"]);
    expect(byId(root, "al-token").props.value).toBe("");
    const shown = textOf(root);
    expect(shown).toContain("set here; never shown");
    expect(shown).not.toContain("ABC-secret-value");
    findAll(root, "button")
      .find((b) => b.props["data-act"] === "token-clear")!
      .props.onClick();
    await flush();
    expect(h.tokenClears).toBe(1);
    expect(textOf(byAttr(root, "data-token")!)).toBe("not set");
  });

  it("disables the token field when a file of the deployment gives the token", async () => {
    h.answer = on({ tokenSource: "file", tokenStorable: false });
    const root = mount();
    await flush();
    expect(textOf(byAttr(root, "data-token")!)).toContain("from a Secret of the deployment");
    expect(textOf(byAttr(root, "data-token-locked")!)).toContain("wins over a token set here");
    expect(byId(root, "al-token")).toBeUndefined();
  });

  it("shows the group, a masked token, rule errors and the delivery log", async () => {
    const root = mount();
    await flush();
    expect(view!.ctxs).toContain("alerts");
    expect(textOf(byAttr(root, "data-token")!)).toContain("••••••••");
    expect(textOf(byAttr(root, "data-group")!)).toContain("Ops team");
    expect(textOf(root)).toContain("@k9w_bot");
    expect(textOf(root)).toContain("may not list these objects");
    expect(textOf(byAttr(root, "data-delivery")!)).toContain("and 2 more");
    expect(textOf(root)).toContain("Everyone in the group can ask");
  });

  it("saves the rules and the identity of the group after a step-up", async () => {
    const root = mount();
    await flush();
    press("alertsSave");
    expect(flash).toHaveBeenCalledWith("nothing to save", "warn");
    byId(root, "al-on-pvcusage").props.onChange({ currentTarget: { checked: true } });
    byId(root, "al-th-pvcusage").props.onInput({ currentTarget: { value: "80" } });
    byId(root, "al-exc-crashloop").props.onChange({ currentTarget: { value: "a, b  a" } });
    byId(root, "al-ns").props.onChange({ currentTarget: { value: "web" } });
    byId(root, "al-repeat").props.onInput({ currentTarget: { value: "12" } });
    press("alertsSave");
    await flush();
    expect(h.stepUps).toBe(1);
    const sent = h.puts[0] as AlertSettings;
    expect(sent.rules.pvcusage).toMatchObject({ enabled: true, threshold: 80 });
    expect(sent.rules.crashloop.exclude).toEqual(["a", "b"]);
    expect(sent.identity.namespaces).toEqual(["web"]);
    expect(sent.repeatHours).toBe(12);
    expect(flash).toHaveBeenCalledWith("alert settings saved");
  });

  it("Esc discards edits first, then goes back", async () => {
    const root = mount();
    await flush();
    byId(root, "al-chat").props.onChange({ currentTarget: { checked: false } });
    press("escape");
    expect(back).not.toHaveBeenCalled();
    press("escape");
    expect(back).toHaveBeenCalledTimes(1);
  });

  it("makes a link code, sends a test and unlinks only after the dialog", async () => {
    const root = mount();
    await flush();
    press("alertsTest");
    await flush();
    expect(h.tests).toBe(1);
    h.answer = on({ linked: false, chatTitle: undefined });
    press("alertsRefresh");
    await flush();
    press("alertsLink");
    await flush();
    expect(textOf(byAttr(root, "data-link-code")!)).toContain("/link ABCD2345");
    press("alertsUnlink");
    expect(flash).toHaveBeenCalledWith("no group is linked", "warn");

    h.answer = on();
    press("alertsRefresh");
    await flush();
    expect(byAttr(root, "data-link-code")).toBeUndefined();
    press("alertsUnlink");
    await flush();
    expect(h.unlinks).toBe(0);
    const dialog = byAttr(root, "data-modal")!;
    findAll(dialog, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await flush();
    expect(h.unlinks).toBe(1);
  });

  it("splits namespace lists", () => {
    expect(parseList(" a,b  c,, a ")).toEqual(["a", "b", "c"]);
    expect(parseList("")).toEqual([]);
  });
});
