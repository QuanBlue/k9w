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
  refuse: null as Error | null,
  reads: [] as unknown[],
  switches: [] as boolean[],
  tokens: [] as string[],
  tokenClears: 0,
}));

vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  return {
    ...real,
    getAlerts: async (o: unknown) => {
      h.reads.push(o);
      if (h.answer instanceof Error) throw h.answer;
      return structuredClone(h.answer);
    },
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
    if (h.refuse) throw h.refuse;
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

let dispose = () => {};
function mount(): Node {
  const root = createNode("root");
  dispose = render(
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
  Object.assign(h, { answer: on() satisfies AlertsAnswer, codes: 0, unlinks: 0, tests: 0, stepUps: 0, refuse: null, reads: [], tokenClears: 0 });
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
    expect(textOf(byAttr(root, "data-switch-source")!)).toContain("set here; the deployment default is off");
    // Turning them back off flashes "alerts are off".
    byId(root, "al-enabled").props.onChange({ currentTarget: { checked: false } });
    await flush();
    expect(h.switches).toEqual([true, false]);
    expect(flash).toHaveBeenLastCalledWith("alerts are off");
  });

  it("shows web-override text when deployment default is on and rejects blank token submit", async () => {
    h.answer = on({ enabled: true, enabledSource: "web", deploymentEnabled: true, tokenSet: false, tokenSource: undefined });
    const root = mount();
    await flush();
    expect(textOf(byAttr(root, "data-switch-source")!)).toContain("set here; the deployment default is on");
    byId(root, "al-token").props.onInput({ currentTarget: { value: "   " } });
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await flush();
    expect(h.tokens).toEqual([]);
    expect(flash).toHaveBeenCalledWith("type the bot token first", "warn");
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

describe("Admin > Alerts: the rest", () => {
  const press2 = (action: string, e: unknown = {}) => view!.act({ action } as Binding, e as KeyboardEvent);
  afterEach(() => dispose());

  it("says what is missing: no token, no bot, an untitled group, no poll, an error, a waiting code", async () => {
    h.answer = on({
      tokenSet: false,
      tokenProblem: "the Secret has no key token",
      chatTitle: "",
      linkedAt: undefined,
      codeExpires: "2026-12-07T10:00:00Z",
      publicURL: "",
      ai: false,
      status: { replica: "k9w-1", lastError: "409 Conflict", lastErrorAt: "2026-12-07T09:10:00Z" },
      deliveries: [],
    });
    const root = mount();
    await flush();
    const text = textOf(root);
    expect(text).toContain("Not usable: the Secret has no key token");
    expect(textOf(byAttr(root, "data-token")!)).toBe("not set");
    expect(textOf(byAttr(root, "data-group")!)).toBe("(no title), linked never");
    expect(text).toContain("Bot-");
    expect(text).toContain("Last pollnever by k9w-1");
    expect(text).toContain("409 Conflict (");
    expect(text).toContain("Links point to-");
    expect(text).toContain("A link code is waiting until");
    expect(text).toContain("The AI assistant is off");
    expect(text).toContain("Nothing sent yet.");
    expect(all(root).find((n) => n.props.classList?.["al-bad"] === true && textOf(n).includes("409"))).toBeDefined();
  });

  it("the delivery log: a test message, a repeat, a resolved alert, a failure, a message without items", async () => {
    h.answer = on({
      deliveries: [
        { id: "1", at: "2026-12-07T09:20:00Z", kind: "test", state: "test", count: 1, result: "sent" },
        { id: "2", at: "2026-12-07T09:21:00Z", kind: "crashloop", state: "repeat", count: 1, items: ["a"], result: "failed", error: "403" },
        { id: "3", at: "2026-12-07T09:22:00Z", kind: "podfailed", state: "resolved", count: 2, items: ["b", "c"], result: "held" },
      ],
    });
    const root = mount();
    await flush();
    const rows = all(root).filter((n) => n.props["data-delivery"] !== undefined);
    const cells = rows.map((r) => findAll(r, "td").slice(1).map(textOf));
    expect(cells).toEqual([
      ["Test message", "", "sent"],
      ["Crash loop (still open)", "a", "failed: 403"],
      ["Pod failed (resolved)", "b and 1 more", "held"],
    ]);
    expect(findAll(rows[2]!, "td")[2]!.props.title).toBe("b\nc");
    expect(findAll(rows[0]!, "td")[2]!.props.title).toBe("");
    expect(findAll(rows[0]!, "td")[3]!.props.classList).toEqual({ "al-bad": false });
  });

  it("shows a read error, reads again every 10 s in the background, and stops when closed", async () => {
    h.answer = new Error("forbidden");
    const root = mount();
    await flush();
    expect(textOf(root)).toContain("forbidden");
    expect(textOf(root)).not.toContain("Loading");
    h.answer = on();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(h.reads.at(-1)).toEqual({ background: true });
    expect(textOf(root)).not.toContain("forbidden");
    dispose();
    const n = h.reads.length;
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.reads.length).toBe(n);
  });

  it("a refused step-up is flashed; the test message needs a linked group", async () => {
    h.answer = on({ linked: false });
    mount();
    await flush();
    press("alertsTest");
    expect(flash).toHaveBeenCalledWith("no group is linked", "warn");
    h.refuse = new Error("step-up cancelled");
    press("alertsLink");
    await flush();
    expect(flash).toHaveBeenCalledWith("step-up cancelled", "err");
  });

  it("edits every field; the namespaces, thresholds and selects are kept in the draft; d discards", async () => {
    const root = mount();
    await flush();
    byId(root, "al-inc-crashloop").props.onChange({ currentTarget: { value: "web api" } });
    byId(root, "al-th-podfailed").props.onInput({ currentTarget: { value: "x" } }); // not a number: 0
    byId(root, "al-max").props.onInput({ currentTarget: { value: "30" } });
    byId(root, "al-repeat").props.onInput({ currentTarget: { value: "" } });
    byId(root, "al-max").props.onInput({ currentTarget: { value: "" } });
    byId(root, "al-max").props.onInput({ currentTarget: { value: "40" } });
    const pick = (id: string, downs: number) => {
      const sel = byId(root, id);
      const k = (key: string) => sel.props["on:keydown"]({ key, preventDefault() {}, stopPropagation() {} });
      k("Enter");
      for (let i = 0; i < downs; i++) k("ArrowDown");
      k("Enter");
    };
    pick("al-role", 2);
    pick("al-model", 1);
    expect(byId(root, "al-inc-crashloop").props.value).toBe("web, api");
    expect(byId(root, "al-th-podfailed").props.value).toBe(0);
    expect(byId(root, "al-repeat").props.value).toBe(0);
    expect(byId(root, "al-role").props["data-value"]).toBe("admin");
    expect(byId(root, "al-model").props["data-value"]).toBe("p/m");
    // The rules without a threshold or a scope show a dash.
    const security = all(root).find((n) => n.props["data-rule"] === "security")!;
    expect(findAll(security, "td").map(textOf)).toEqual(["-", "-", "-"]);
    expect(findAll(all(root).find((n) => n.props["data-rule"] === "crashloop")!, "td").map(textOf)[0]).toBe("-");
    press("alertsSave");
    await flush();
    expect(h.puts[0]).toMatchObject({ maxPerHour: 40, repeatHours: 0, model: "p/m", identity: { role: "admin" } });
    // d with a draft: discarded.
    byId(root, "al-chat").props.onChange({ currentTarget: { checked: false } });
    press("alertsDiscard");
    expect(flash).toHaveBeenLastCalledWith("changes discarded");
    expect(byId(root, "al-chat").props.checked).toBe(true);
  });

  it("a threshold left empty in the saved rule shows an empty field", async () => {
    const a = on();
    delete a.settings.rules.pvcusage.threshold;
    h.answer = a;
    const root = mount();
    await flush();
    expect(byId(root, "al-th-pvcusage").props.value).toBe("");
  });

  it("an edit that lands after the alerts were turned off changes nothing", async () => {
    const root = mount();
    await flush();
    const chat = byId(root, "al-chat");
    h.answer = { enabled: false };
    press("alertsRefresh");
    await flush();
    chat.props.onChange({ currentTarget: { checked: false } });
    expect(view).not.toBeNull();
    press("alertsSave"); // off: the keys of the settings do nothing
    expect(flash).not.toHaveBeenCalled();
    expect(textOf(root)).toContain("Alerts are off");
  });

  it("scrolls with the move keys, Enter clicks the focused button, and the keys wait while the dialog is open", async () => {
    const root = mount();
    await flush();
    const region = byId(root, "alerts-root") as any;
    Object.assign(region, { clientHeight: 400, scrollHeight: 2000, scrollBy: vi.fn(), scrollTo: vi.fn() });
    for (const a of ["down", "up", "pageDown", "pageUp", "top", "bottom", "nope"]) press(a);
    expect(region.scrollBy.mock.calls).toEqual([[{ top: 48 }], [{ top: -48 }], [{ top: 352 }], [{ top: -352 }]]);
    expect(region.scrollTo.mock.calls).toEqual([[{ top: 0 }], [{ top: 2000 }]]);
    // Enter: the button the focus is in is clicked; elsewhere, nothing.
    const click = vi.fn();
    press2("select", { target: { closest: (s: string) => (s === "button" ? { click } : null) } });
    expect(click).toHaveBeenCalled();
    press2("select", { target: { closest: () => null } });
    press2("select", { target: {} });
    press2("select");
    expect(click).toHaveBeenCalledTimes(1);
    // The dialog: the keys wait; its Cancel and its backdrop close it.
    h.answer = on({ chatTitle: "" });
    press("alertsRefresh");
    await flush();
    press("alertsUnlink");
    expect(textOf(byAttr(root, "data-modal")!)).toContain("k9w stops sending to the group");
    press("escape");
    expect(back).not.toHaveBeenCalled();
    findAll(byAttr(root, "data-modal")!, "button").find((b) => textOf(b) === "&lt;Cancel&gt;")!.props.onClick();
    expect(byAttr(root, "data-modal")).toBeUndefined();
    press("alertsUnlink");
    const modal = byAttr(root, "data-modal")!;
    modal.props.onMouseDown({ target: modal, preventDefault() {} });
    expect(byAttr(root, "data-modal")).toBeUndefined();
    expect(h.unlinks).toBe(0);
  });
});
