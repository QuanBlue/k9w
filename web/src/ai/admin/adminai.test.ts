// Mounts AdminAI (src/test/renderer.ts) and exercises providers, models, keys, add-row checks,
// groups, guardrails, Prometheus metrics, limits, usage, keyboard actions, and dialogs.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRoot } from "solid-js";
import { ApiError, type Me, type SettingInfo, type SettingsState } from "../../api";
import type { Binding } from "../../keys";
import { createComponent, createNode, render, textOf, type Node } from "../../test/renderer";
import { EnvCtx, type Env } from "../../views/env";
import { SettingsOverlays } from "../../views/SettingsView";
import { createSettingsStore, type SettingsApi, type SettingsStore } from "../../views/settingsStore";
import { adminRoute } from "../../admin";
import * as adminApi from "../adminApi";
import AdminAI from "./AdminAI";
import type { AdminAIView } from "./form";
import type { AiKeep } from "./keep";
import { createAiAdminStore, type AiAdminApi } from "./store";

const stepUp = vi.hoisted(() => ({
  calls: 0,
  err: null as Error | null,
}));

vi.mock("../../auth/stepup", () => ({
  withStepUp: async <T>(fn: () => Promise<T>): Promise<T> => {
    stepUp.calls++;
    if (stepUp.err) throw stepUp.err;
    return fn();
  },
}));

const find = (n: Node, pred: (n: Node) => boolean): Node | undefined => (pred(n) ? n : n.kids.map((k) => find(k, pred)).find(Boolean));
const all = (n: Node, pred: (n: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => all(k, pred))];
const classesOf = (n: Node): string[] => [
  ...String(n.props.class ?? "").split(/\s+/).filter(Boolean),
  ...Object.entries(n.props.classList ?? {}).filter(([, v]) => Boolean(v)).map(([k]) => k),
];
const hasClass = (n: Node, cls: string) => classesOf(n).includes(cls);

const flush = async () => {
  for (let i = 0; i < 12; i++) await Promise.resolve();
};

function selectOption(sel: Node, root: Node, index: number) {
  const mk = (key: string) => ({ key, preventDefault: vi.fn(), stopPropagation: vi.fn() });
  sel.props["on:keydown"](mk("Enter"));
  sel.props["on:keydown"](mk("Home"));
  for (let i = 0; i < index; i++) sel.props["on:keydown"](mk("ArrowDown"));
  sel.props["on:keydown"](mk("Enter"));
  void root;
}

const sampleView = (over: Partial<AdminAIView> = {}): AdminAIView => ({
  enabled: true,
  writable: true,
  source: "web",
  file: "/etc/k9w/ai.yaml",
  config: {
    providers: [
      {
        id: "claude",
        label: "Claude",
        type: "anthropic",
        baseURL: "",
        allowInsecure: false,
        redact: true,
        allowUserKeys: true,
        models: [{ id: "claude-sonnet", label: "Sonnet", effort: "medium", maxTokens: 4096 }],
      },
    ],
    allowedGroups: ["devs"],
    limits: { requestsPerMinute: 10, tokensPerDay: 100000, toolCallsPerTurn: 12 },
    ownKeyLimits: { requestsPerMinute: 20, tokensPerDay: 0 },
    groupLimits: { devs: { requestsPerMinute: 15, tokensPerDay: 50000 } },
    userLimits: { alice: { requestsPerMinute: 5, tokensPerDay: 10000 } },
    guard: "standard",
  },
  keys: { claude: "web" },
  userKeys: { claude: 2 },
  metricsSecret: "web",
  groups: ["devs", "ops"],
  usage: [{ user: "alice", requestsLastMinute: 2, tokensToday: 1500, ownKeyTokensToday: 300 }],
  usageSince: "2026-01-01T00:00:00Z",
  usageStore: "memory" as const,
  ...over,
} as AdminAIView);

function makeApi(view: AdminAIView = sampleView(), over: Partial<AiAdminApi> = {}): AiAdminApi {
  return {
    get: vi.fn(async () => view),
    put: vi.fn(async () => view),
    reset: vi.fn(async () => ({ ...view, source: "file" as const })),
    setKey: vi.fn(async () => ({})),
    deleteKey: vi.fn(async () => ({})),
    check: vi.fn(async () => ({ ok: true as const, ms: 42 })),
    models: vi.fn(async () => [
      { id: "claude-sonnet", label: "Sonnet" },
      { id: "claude-opus", label: "Opus" },
    ]),
    checkDraft: vi.fn(async () => ({ ok: true as const, latencyMs: 33 })),
    setMetricsSecret: vi.fn(async () => ({})),
    deleteMetricsSecret: vi.fn(async () => ({})),
    checkMetrics: vi.fn(async () => ({ ok: true as const, ms: 18, version: "2.50.0" })),
    ...over,
  };
}

let activeEl: any = null;
const bodyNode = createNode("body");
const winListeners = new Map<string, Set<(e: any) => void>>();

function decorateNode(n: Node): any {
  const a = n as any;
  if (!a.__patched) {
    a.__patched = true;
    a.focus = vi.fn(() => {
      activeEl = a;
    });
    a.select = vi.fn();
    a.scrollIntoView = vi.fn();
    a.getBoundingClientRect = () => ({ left: 0, top: 100, bottom: 130, width: 200 });
    if (a.value === undefined) a.value = String(n.props.value ?? "");
    Object.defineProperty(a, "id", { get: () => n.props.id ?? "", configurable: true });
    Object.defineProperty(a, "type", { get: () => n.props.type ?? "", configurable: true });
    Object.defineProperty(a, "parentElement", { get: () => (n.parent ? decorateNode(n.parent) : null), configurable: true });
    a.classList = { contains: (c: string) => hasClass(n, c) };
    a.dataset = new Proxy({}, { get: (_, k) => (typeof k === "string" ? n.props[`data-${k}`] : undefined) });
    a.querySelector = (sel: string) => {
      const match = (x: Node) => {
        if (sel.startsWith(".")) return hasClass(x, sel.slice(1));
        if (sel === "input") return x.tag === "input";
        return false;
      };
      const found = find(n, (x) => x !== n && match(x));
      return found ? decorateNode(found) : null;
    };
    a.closest = (sel: string) => {
      let cur: Node | undefined = n;
      while (cur) {
        if (sel.startsWith(".") ? hasClass(cur, sel.slice(1)) : cur.tag === sel) return decorateNode(cur);
        cur = cur.parent;
      }
      return null;
    };
  }
  return a;
}

class FakeHTMLInputElement {
  static [Symbol.hasInstance](x: any) {
    return x?.tag === "input";
  }
}

beforeEach(() => {
  activeEl = bodyNode;
  winListeners.clear();
  stepUp.calls = 0;
  stepUp.err = null;
  vi.spyOn(adminApi, "getStoredConversations").mockResolvedValue({ store: "memory", users: [] });
  vi.stubGlobal("HTMLInputElement", FakeHTMLInputElement);
  vi.stubGlobal("window", {
    innerWidth: 1000,
    innerHeight: 800,
    addEventListener: (t: string, f: (e: any) => void) => {
      if (!winListeners.has(t)) winListeners.set(t, new Set());
      winListeners.get(t)!.add(f);
    },
    removeEventListener: (t: string, f: (e: any) => void) => {
      winListeners.get(t)?.delete(f);
    },
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const defaultMe = (over: Partial<Me> = {}): Me =>
  ({
    username: "root",
    mode: "local",
    groups: ["k9w:super-admin"],
    superAdmin: true,
    readOnly: false,
    features: { exec: true, secretReveal: false, portForward: false, ai: true, debug: false },
    ...over,
  }) as Me;

const sampleFeatureRow = (over: Partial<SettingInfo> = {}): SettingInfo => ({
  key: "feature-ai",
  group: "features",
  value: "true",
  default: "false",
  source: "flag",
  confirm: false,
  kind: "bool",
  help: "enable the AI assistant (env K9W_FEATURE_AI)",
  ...over,
});

const sampleSettingsState = (over: Partial<SettingsState> = {}, featureOver: Partial<SettingInfo> = {}): SettingsState => ({
  settings: [sampleFeatureRow(featureOver)],
  pending: null,
  file: "/etc/k9w/settings.json",
  restartedAt: "2026-01-01T00:00:00Z",
  ...over,
});

function mountAdmin(
  opts: {
    api?: AiAdminApi;
    keep?: AiKeep;
    navigate?: (r: unknown) => void;
    me?: Partial<Me>;
    settingsStore?: SettingsStore;
    settingsApi?: SettingsApi;
    ownSettings?: boolean;
    withOverlays?: boolean;
    initialEnabled?: boolean;
  } = {},
) {
  const root = createNode("root");
  vi.stubGlobal("document", {
    body: bodyNode,
    get activeElement() {
      return activeEl;
    },
    getElementById: (id: string) => {
      const found = find(root, (n) => n.props.id === id);
      return found ? decorateNode(found) : null;
    },
    querySelector: (sel: string) => {
      if (sel === "[data-modal]") {
        const found = find(root, (n) => n.props["data-modal"] !== undefined);
        return found ? decorateNode(found) : null;
      }
      return null;
    },
    querySelectorAll: (sel: string) => {
      if (sel === ".aia-key-input") return all(root, (n) => hasClass(n, "aia-key-input")).map(decorateNode);
      return [];
    },
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });

  const flash = vi.fn();
  const back = vi.fn();
  const navigate = vi.fn();
  let viewHandle: any = null;
  let guardFn: ((to: string, go: () => void) => boolean) | null = null;
  const setGuard = vi.fn((fn: (to: string, go: () => void) => boolean) => {
    guardFn = fn;
    return () => {
      guardFn = null;
    };
  });
  const env = {
    me: defaultMe(opts.me),
    flash,
    back,
    setView: vi.fn((v) => (viewHandle = v)),
    router: { setGuard, navigate: opts.navigate ?? navigate },
  } as unknown as Env;

  let storeDispose: (() => void) | undefined;
  const aiApi = opts.api ?? makeApi();
  const keep: AiKeep =
    opts.keep ??
    (() => {
      const k: AiKeep = {};
      createRoot((d) => {
        storeDispose = d;
        k.store = createAiAdminStore(aiApi);
      });
      return k;
    })();

  let sstDispose: (() => void) | undefined;
  let sst: SettingsStore | undefined = opts.settingsStore;
  if (!sst && !opts.ownSettings) {
    const defaultSettingsApi: SettingsApi = opts.settingsApi ?? {
      get: vi.fn(async () => {
        const v = keep.store?.view();
        const on = opts.initialEnabled ?? (v ? v.enabled : true);
        return sampleSettingsState({}, { value: on ? "true" : "false", source: on ? "flag" : "default" });
      }),
      put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
      managedText: "In a cluster the settings come from the Helm chart values.",
    };
    createRoot((d) => {
      sstDispose = d;
      sst = createSettingsStore(env, defaultSettingsApi);
    });
    if (isSuperAdminCheck(env.me)) void sst!.reload();
  }

  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return [
            createComponent(AdminAI as any, { keep, settingsStore: sst }) as any,
            opts.withOverlays && sst ? createComponent(SettingsOverlays as any, { store: sst }) : null,
          ];
        },
      }) as any,
    root,
  );

  const act = (action: string) => viewHandle.act({ action } as Binding);
  const cleanup = () => {
    dispose();
    sstDispose?.();
    storeDispose?.();
    keep.dispose?.();
  };

  return {
    root,
    keep,
    sst,
    flash,
    back,
    navigate,
    act,
    getGuard: () => guardFn,
    cleanup,
  };
}

function isSuperAdminCheck(me: Me | undefined): boolean {
  return !!me && me.mode === "local" && (me.superAdmin ?? me.groups.includes("k9w:super-admin"));
}

describe("AdminAI", () => {
  it("shows loading then loadError, handles empty keep, and renders read-only banners", async () => {
    // 1. Load error path.
    let rejectGet!: (e: Error) => void;
    const failApi = makeApi(sampleView(), { get: vi.fn(() => new Promise<AdminAIView>((_, r) => (rejectGet = r))) });
    const m1 = mountAdmin({ api: failApi });
    expect(textOf(m1.root)).toContain("Loading the AI settings");
    rejectGet(new Error("server down"));
    await flush();
    expect(textOf(m1.root)).toContain("server down");
    m1.cleanup();

    // 2. Empty keep creates its own store (mock fetch so realApi.get and settings resolve).
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (String(url).includes("/api/admin/settings")) {
          return new Response(JSON.stringify(sampleSettingsState({}, { value: "false", source: "default" })), { status: 200, headers: { "content-type": "application/json" } });
        }
        return new Response(JSON.stringify(sampleView({ enabled: false, config: { ...sampleView().config, providers: [] }, usage: [] })), { status: 200, headers: { "content-type": "application/json" } });
      }),
    );
    const emptyKeep: AiKeep = {};
    const m2 = mountAdmin({ keep: emptyKeep, ownSettings: true });
    await vi.waitFor(() => expect(emptyKeep.store?.view()).not.toBeNull());
    await flush();
    expect(emptyKeep.store).toBeDefined();
    expect(textOf(m2.root)).toContain("AI assistant is off.");
    expect(textOf(m2.root)).not.toContain("No provider yet.");
    expect(textOf(m2.root)).not.toContain("Nobody has used the assistant today.");
    expect(find(m2.root, (n) => hasClass(n, "banner-jump"))).toBeUndefined();
    // Editable actions flash OFF warning when disabled.
    m2.act("aiaAdd");
    expect(m2.flash).toHaveBeenCalledWith(expect.stringContaining("feature-ai"), "warn");
    m2.cleanup();

    // 3. Enabled but unwritable shows read-only banner and flashes storeProblem (and fallback).
    const m3 = mountAdmin({ api: makeApi(sampleView({ enabled: true, writable: false, storeProblem: "read-only fs" })) });
    await flush();
    expect(textOf(m3.root)).toContain("read-only fs");
    m3.act("aiaAdd");
    expect(m3.flash).toHaveBeenCalledWith("read-only: read-only fs", "warn");
    m3.cleanup();

    const m4 = mountAdmin({ api: makeApi(sampleView({ enabled: true, writable: false, storeProblem: "" })) });
    await flush();
    m4.act("aiaSave");
    expect(m4.flash).toHaveBeenCalledWith("read-only: changes cannot be saved", "warn");
    m4.cleanup();
  });

  it("handles keyboard navigation, editing, checking, saving, discarding, resetting, and deleting", async () => {
    const api = makeApi();
    const m = mountAdmin({ api });
    await flush();

    // Navigation keys.
    m.act("down"); // provider 0
    m.act("up"); // enabled switch
    m.act("bottom");
    m.act("top"); // enabled switch
    m.act("pageDown");
    m.act("pageUp");
    m.act("down"); // provider 0
    m.act("aiaEdit");
    await flush();

    // Escape calls env.back().
    m.act("escape");
    expect(m.back).toHaveBeenCalledTimes(1);

    // Save/Discard when clean flash warnings.
    m.act("aiaSave");
    expect(m.flash).toHaveBeenCalledWith("nothing to save: no edits", "warn");
    m.act("aiaDiscard");
    expect(m.flash).toHaveBeenCalledWith("no edits to discard", "warn");

    // Check saved model from provider row (mi = 0) and from model row.
    m.act("top");
    m.act("down"); // provider 0
    m.act("aiaCheck");
    await flush();
    expect(api.check).toHaveBeenCalledWith("claude", "claude-sonnet");
    expect(textOf(m.root)).toContain("ok, 42 ms");

    // Key focus & key delete confirmation.
    m.act("aiaKey");
    m.act("aiaKeyDelete");
    expect(textOf(m.root)).toContain("Delete the shared key");
    find(m.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(api.deleteKey).toHaveBeenCalledWith("claude");
    expect(m.flash).toHaveBeenCalledWith("shared key of claude deleted", "ok");

    // Load models & addAll via act().
    m.act("aiaLoad");
    await flush();
    expect(api.models).toHaveBeenCalled();
    m.act("aiaAddAll");
    expect(m.flash).toHaveBeenCalledWith("1 model added");
    // Adding all again warns all are already in list.
    m.act("aiaAddAll");
    expect(m.flash).toHaveBeenCalledWith(expect.stringContaining("already"), "warn");

    // Focus add model row via aiaModel.
    m.act("aiaModel");

    // Save edits and verify flash & saved state.
    m.act("aiaSave");
    await flush();
    expect(api.put).toHaveBeenCalled();
    expect(m.flash).toHaveBeenCalledWith("AI configuration saved: it applies now, no restart", "ok");

    // Edit and discard.
    m.act("aiaAdd");
    expect(m.keep.store!.dirty()).toBe(true);
    m.act("aiaDiscard");
    expect(m.keep.store!.dirty()).toBe(false);
    expect(m.flash).toHaveBeenCalledWith("edits discarded");

    // Reset to file via confirm dialog (cancel first, then confirm).
    m.act("aiaReset");
    expect(textOf(m.root)).toContain("Reset to file config");
    all(m.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    m.act("aiaReset");
    find(m.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(api.reset).toHaveBeenCalled();
    expect(m.flash).toHaveBeenCalledWith("Reverted to file configuration");

    // Reset again when source is now "file" warns.
    m.act("aiaReset");
    expect(m.flash).toHaveBeenCalledWith("the configuration is the file already", "warn");

    // Delete model row, delete limit row, and delete provider via confirm dialog.
    m.act("top");
    m.act("down"); // provider 0
    m.act("down"); // model 0
    m.act("aiaDelete");
    // Now provider 0 has no models -> aiaCheck warns.
    m.act("top");
    m.act("down"); // provider 0
    m.act("aiaCheck");
    expect(m.flash).toHaveBeenCalledWith("this provider has no model to check", "warn");

    // Move to groups row (not a provider, not deletable) and test warnings for provider-only actions.
    find(m.root, (n) => n.props.id === "aia-row-groups")!.props.onClick();
    m.act("aiaModel");
    m.act("aiaKey");
    m.act("aiaKeyDelete");
    m.act("aiaCheck");
    m.act("aiaLoad");
    m.act("aiaAddAll");
    m.act("aiaDelete");
    expect(m.flash).toHaveBeenCalledWith("this row cannot be deleted", "warn");

    // Focus group/user add rows.
    m.act("aiaGroupRow");
    m.act("aiaUserRow");

    // Delete a limit row via aiaDelete.
    find(m.root, (n) => n.props.id === "aia-row-lg0")!.props.onClick();
    m.act("aiaDelete");

    // Delete provider 0 via confirm dialog.
    m.act("top");
    m.act("down"); // provider 0
    m.act("aiaDelete");
    expect(textOf(m.root)).toContain("2 people have one");
    find(m.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(m.keep.store!.form().providers).toHaveLength(0);

    m.cleanup();
  });

  it("exercises provider inputs, model inputs, add-model checkDraft flow, and onFieldKey", async () => {
    const api = makeApi(sampleView({ keys: { claude: "file" }, userKeys: { claude: 1 } }));
    const m = mountAdmin({ api });
    await flush();

    // File key starts masked (SourceBadge "file") and add-model row is collapsed when models exist.
    expect(find(m.root, (n) => hasClass(n, "aia-key-masked"))).toBeDefined();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-status"))!)).toContain("file");
    expect(find(m.root, (n) => hasClass(n, "aia-key-edit"))).toBeDefined();
    expect(find(m.root, (n) => hasClass(n, "aia-key-input"))).toBeUndefined();
    expect(find(m.root, (n) => hasClass(n, "aia-addmrow"))).toBeUndefined();
    expect(find(m.root, (n) => hasClass(n, "aia-show-add-model"))).toBeDefined();
    expect(textOf(m.root)).toContain("1 personal key");

    // Provider row inputs: id, label, type, baseURL, checkboxes.
    const idInp = find(m.root, (n) => n.props["aria-label"] === "Provider id")!;
    idInp.props.onInput({ currentTarget: { value: "claude" } });
    const lblInp = find(m.root, (n) => n.props["aria-label"] === "Provider label")!;
    lblInp.props.onInput({ currentTarget: { value: "Anthropic" } });

    // Switch type to openai-compatible and edit baseURL -> triggers endpointChanged note.
    const typeSel = find(m.root, (n) => hasClass(n, "aia-type"))!;
    selectOption(typeSel, m.root, 2);
    expect(textOf(m.root)).toContain("moves this provider to another server");

    const urlInp = find(m.root, (n) => hasClass(n, "aia-url"))!;
    urlInp.props.onInput({ currentTarget: { value: "http://localhost:11434/v1" } });

    // Checkboxes: allow http, secret filter, personal keys.
    const provCard = find(m.root, (n) => hasClass(n, "aia-prov"))!;
    const checkboxes = all(provCard, (n) => n.tag === "input" && n.props.type === "checkbox");
    checkboxes[0]!.props.onChange({ currentTarget: { checked: true } });
    checkboxes[1]!.props.onChange({ currentTarget: { checked: false } });
    checkboxes[2]!.props.onChange({ currentTarget: { checked: false } });

    // Unsaved/changed model check runs live checkDraft (via check button).
    const checkBtn = find(provCard, (n) => hasClass(n, "aia-check-btn"))!;
    checkBtn.props.onClick();
    await flush();
    expect(api.checkDraft).toHaveBeenCalled();

    // Shared key input & set button.
    const keyInp = decorateNode(find(provCard, (n) => hasClass(n, "aia-key-input"))!);
    keyInp.value = "sk-ant-test-123456";
    keyInp.props.onInput({ currentTarget: keyInp });
    const keySetBtn = find(provCard, (n) => hasClass(n, "aia-key-set"))!;
    keySetBtn.props.onClick({ currentTarget: decorateNode(keySetBtn) });
    await flush();
    expect(api.setKey).toHaveBeenCalledWith("claude", "sk-ant-test-123456");

    // Load models via button and exercise ModelCombo onPick/onInput/onOpen on existing model row.
    find(provCard, (n) => hasClass(n, "aia-load-models"))!.props.onClick();
    await flush();
    const mrow = find(provCard, (n) => hasClass(n, "aia-mrow"))!;
    mrow.props.onClick();
    const mComboInp = decorateNode(find(mrow, (n) => n.props.role === "combobox")!);
    mComboInp.props.onFocus();
    const mUl = find(mrow, (n) => n.tag === "ul") as any;
    if (mUl) {
      mUl.style = {};
      mUl.offsetHeight = 80;
    }
    mComboInp.props.onInput({ currentTarget: { value: "claude-opus" } });
    const mOpts = all(mrow, (n) => n.props.role === "option");
    if (mOpts[0]) mOpts[0].props.onMouseDown({ preventDefault: vi.fn() });
    await flush();

    // Edit model label, effort, maxTokens, contextTokens, priceIn, priceOut.
    find(mrow, (n) => n.props["aria-label"] === "Model label")!.props.onInput({ currentTarget: { value: "" } });
    find(mrow, (n) => n.props["aria-label"] === "Max tokens")!.props.onInput({ currentTarget: { value: "8192" } });
    find(mrow, (n) => n.props["aria-label"] === "Context tokens")!.props.onInput({ currentTarget: { value: "128000" } });
    find(mrow, (n) => n.props["aria-label"] === "Price per million input tokens (USD)")!.props.onInput({ currentTarget: { value: "3" } });
    find(mrow, (n) => n.props["aria-label"] === "Price per million output tokens (USD)")!.props.onInput({ currentTarget: { value: "15" } });
    const effSel = find(mrow, (n) => hasClass(n, "aia-effort"))!;
    selectOption(effSel, mrow, 1);

    // Open the collapsed add-model row via <Add model>, then test validation error, checkDraft fail, checkDraft throw, and checkDraft success.
    find(provCard, (n) => hasClass(n, "aia-show-add-model"))!.props.onClick();
    const addRow = find(provCard, (n) => hasClass(n, "aia-addmrow"))!;
    const addBtn = find(addRow, (n) => hasClass(n, "aia-add-model"))!;
    // Empty model id -> validation problem.
    addBtn.props.onClick();
    expect(textOf(addRow)).toContain("model id");

    // Fill draft fields.
    const addCombo = decorateNode(find(addRow, (n) => n.props.role === "combobox")!);
    addCombo.props.onFocus();
    const addUl = find(addRow, (n) => n.tag === "ul") as any;
    if (addUl) {
      addUl.style = {};
      addUl.offsetHeight = 80;
    }
    addCombo.props.onInput({ currentTarget: { value: "new-model" } });
    addCombo.props.onBlur();
    await flush();
    find(addRow, (n) => n.props["aria-label"] === "New model label")!.props.onInput({ currentTarget: { value: "New" } });
    find(addRow, (n) => n.props["aria-label"] === "New model max tokens")!.props.onInput({ currentTarget: { value: "2048" } });
    find(addRow, (n) => n.props["aria-label"] === "New model context tokens")!.props.onInput({ currentTarget: { value: "32000" } });
    const addEff = find(addRow, (n) => hasClass(n, "aia-effort"))!;
    selectOption(addEff, addRow, 2);

    // checkDraft ok:false
    (api.checkDraft as any).mockResolvedValueOnce({ ok: false, error: "bad model" });
    addBtn.props.onClick();
    await flush();
    expect(textOf(addRow)).toContain("check failed: bad model");

    // checkDraft throws
    (api.checkDraft as any).mockRejectedValueOnce(new Error("timeout"));
    addBtn.props.onClick();
    await flush();
    expect(textOf(addRow)).toContain("timeout");

    // checkDraft succeeds -> appends model, collapses add row, and flashes.
    (api.checkDraft as any).mockResolvedValueOnce({ ok: true, latencyMs: 25 });
    addBtn.props.onClick();
    await flush();
    expect(m.flash).toHaveBeenCalledWith("new-model checked (25 ms) and added", "ok");
    expect(find(provCard, (n) => hasClass(n, "aia-addmrow"))).toBeUndefined();

    // on:mousedown and on:keydown on #aiadmin-list.
    const listEl = decorateNode(find(m.root, (n) => n.props.id === "aiadmin-list")!);
    const mdBtn = { target: decorateNode(addBtn), preventDefault: vi.fn() };
    listEl.props["on:mousedown"](mdBtn);
    expect(mdBtn.preventDefault).toHaveBeenCalled();
    const mdDiv = { target: listEl, preventDefault: vi.fn() };
    listEl.props["on:mousedown"](mdDiv);
    expect(mdDiv.preventDefault).not.toHaveBeenCalled();

    // L and A on listEl itself.
    m.act("top");
    listEl.props["on:keydown"]({ target: listEl, key: "L", ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    listEl.props["on:keydown"]({ target: listEl, key: "A", ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    // L on non-provider row warns.
    find(m.root, (n) => n.props.id === "aia-row-groups")!.props.onClick();
    listEl.props["on:keydown"]({ target: listEl, key: "L", ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });

    // Escape in an input returns focus to list; Enter on checkbox is ignored; Enter on regular input focuses list.
    const escEv = { target: decorateNode(lblInp), key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() };
    listEl.props["on:keydown"](escEv);
    expect(escEv.preventDefault).toHaveBeenCalled();
    listEl.props["on:keydown"]({ target: decorateNode(checkboxes[0]!), key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    listEl.props["on:keydown"]({ target: decorateNode(lblInp), key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    // Enter on key input, add-row input, and add-user input.
    listEl.props["on:keydown"]({ target: keyInp, key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    listEl.props["on:keydown"]({ target: decorateNode(addCombo), key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    const addUserInp = decorateNode(find(m.root, (n) => n.props.id === "aia-add-user")!);
    addUserInp.value = "bob";
    listEl.props["on:keydown"]({ target: addUserInp, key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(m.keep.store!.form().userLimits.some((r) => r.name === "bob")).toBe(true);

    // Remove model via button & delete provider via button.
    find(mrow, (n) => hasClass(n, "aia-mdel"))!.props.onClick();
    find(provCard, (n) => hasClass(n, "aia-del"))!.props.onClick();
    expect(textOf(m.root)).toContain("Delete provider");

    m.cleanup();
  });

  it("exercises groups, guardrails, per-cluster metrics link, limits, conflict reload, LeaveDialog, and beforeunload", async () => {
    const api = makeApi();
    const m = mountAdmin({ api });
    await flush();

    // Groups checkbox toggle.
    const groupRow = find(m.root, (n) => n.props.id === "aia-row-groups")!;
    const groupCb = find(groupRow, (n) => n.tag === "input")!;
    groupCb.props.onChange({ currentTarget: { checked: false } });

    // Guardrails radio -> "off" shows warning.
    const guardRow = find(m.root, (n) => n.props.id === "aia-row-guard")!;
    guardRow.props.onClick();
    const offRadio = all(guardRow, (n) => n.tag === "input").find((i) => i.props.value === "off")!;
    offRadio.props.onChange();
    expect(textOf(m.root)).toContain("Guardrails are off");

    // Metrics section: read-only per-cluster notice + button navigating to Admin > Clusters.
    find(m.root, (n) => n.props.id === "aia-row-metrics")!.props.onClick();
    expect(textOf(m.root)).toContain("Metrics (per cluster)");
    expect(find(m.root, (n) => n.props.id === "aia-prom-url")).toBeUndefined();
    find(m.root, (n) => n.props.id === "aia-open-clusters")!.props.onClick({ stopPropagation: vi.fn() });
    expect(m.navigate).toHaveBeenCalledWith(adminRoute("clusters"));

    // Global, own-key, group, and user limits.
    const globRow = find(m.root, (n) => n.props.id === "aia-row-lim-global")!;
    globRow.props.onClick();
    const globInputs = all(globRow, (n) => n.tag === "input");
    const globVals = ["5", "10000", "10", "80", "5"];
    globInputs.forEach((inp, idx) => inp.props.onInput({ currentTarget: { value: globVals[idx] ?? "5" } }));

    const ownRow = find(m.root, (n) => n.props.id === "aia-row-lim-own")!;
    ownRow.props.onClick();
    all(ownRow, (n) => n.tag === "input")[0]!.props.onInput({ currentTarget: { value: "30" } });

    // Add group limit, edit it, remove it; add again when no free groups left warns.
    const addGrpBtn = all(m.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Add group limit"))!;
    addGrpBtn.props.onClick(); // adds "ops"
    addGrpBtn.props.onClick(); // no free groups left -> warns
    const lg0 = find(m.root, (n) => n.props.id === "aia-row-lg0")!;
    all(lg0, (n) => n.tag === "input")[0]!.props.onInput({ currentTarget: { value: "9" } });
    find(lg0, (n) => n.tag === "button")!.props.onClick(); // remove button

    // Add user limit button (invalid empty -> warns, valid -> adds).
    const addUserBtn = all(m.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Add user limit"))!;
    const addUserInp = decorateNode(find(m.root, (n) => n.props.id === "aia-add-user")!);
    addUserInp.value = "";
    addUserBtn.props.onClick({ currentTarget: decorateNode(addUserBtn) });
    addUserInp.value = "carol";
    addUserBtn.props.onClick({ currentTarget: decorateNode(addUserBtn) });
    expect(m.keep.store!.form().userLimits.some((r) => r.name === "carol")).toBe(true);

    // SaveBar save -> conflict error shows reload button.
    (api.put as any).mockRejectedValueOnce(new ApiError(409, "store_conflict", "conflict"));
    find(m.root, (n) => hasClass(n, "aia-save"))!.props.onClick();
    await flush();
    expect(m.keep.store!.conflict()).toBe(true);
    const reloadBtn = all(find(m.root, (n) => hasClass(n, "aia-error"))!, (n) => n.tag === "button")[0]!;
    reloadBtn.props.onClick();
    await flush();

    // Make dirty again for beforeunload and LeaveDialog (cancel, save fail, save ok, discard).
    const grpCb2 = find(find(m.root, (n) => n.props.id === "aia-row-groups")!, (n) => n.tag === "input")!;
    grpCb2.props.onChange({ currentTarget: { checked: false } });
    expect(m.keep.store!.dirty()).toBe(true);

    const buEv = { preventDefault: vi.fn(), returnValue: "x" };
    winListeners.get("beforeunload")?.forEach((f) => f(buEv));
    expect(buEv.preventDefault).toHaveBeenCalled();
    expect(buEv.returnValue).toBe("");

    const go = vi.fn();
    expect(m.getGuard()!("/other", go)).toBe(false);
    // Cancel LeaveDialog.
    const modalBtn = (label: string) => all(m.root, (n) => n.tag === "button").findLast((b) => textOf(b).includes(label))!;
    modalBtn("Cancel").props.onClick();
    // Reopen and Save (fails).
    expect(m.getGuard()!("/other", go)).toBe(false);
    (api.put as any).mockRejectedValueOnce(new Error("save boom"));
    modalBtn("Save").props.onClick();
    await flush();
    expect(m.flash).toHaveBeenCalledWith("not saved, so you stay here: the form shows why", "err");
    expect(go).not.toHaveBeenCalled();

    // Reopen and Save (succeeds).
    expect(m.getGuard()!("/other", go)).toBe(false);
    modalBtn("Save").props.onClick();
    await flush();
    expect(go).toHaveBeenCalledTimes(1);

    // Clean state: guard returns true and beforeunload does nothing.
    expect(m.getGuard()!("/other", go)).toBe(true);
    const buClean = { preventDefault: vi.fn(), returnValue: "x" };
    winListeners.get("beforeunload")?.forEach((f) => f(buClean));
    expect(buClean.preventDefault).not.toHaveBeenCalled();

    // Dirty again -> LeaveDialog Discard.
    grpCb2.props.onChange({ currentTarget: { checked: false } });
    expect(m.getGuard()!("/other", go)).toBe(false);
    modalBtn("Discard").props.onClick();
    expect(go).toHaveBeenCalledTimes(2);
    expect(m.keep.store!.dirty()).toBe(false);

    // SaveBar discard button.
    find(m.root, (n) => hasClass(n, "aia-discard"))!.props.onClick();

    m.cleanup();
  });

  it("covers read-only action guards, 16-provider cap, checkPlan errors, row/button clicks, add-row pick, and focus guard", async () => {
    // Return a stored conversation user so StoredConvs evaluates `disabled={ro()}`.
    vi.spyOn(adminApi, "getStoredConversations").mockResolvedValue({
      store: "memory",
      users: [{ user: "alice", count: 1, bytes: 100 }],
    });

    // 1. Read-only view with 1 provider (enabled: true, writable: false): every editable action warns and returns early.
    const roView = sampleView({ enabled: true, writable: false, storeProblem: "no store" });
    const mRo = mountAdmin({ api: makeApi(roView) });
    await flush();
    mRo.act("top");
    mRo.act("down"); // provider 0
    for (const a of ["aiaModel", "aiaDelete", "aiaKey", "aiaKeyDelete", "aiaGroupRow", "aiaUserRow", "aiaReset", "aiaLoad", "aiaAddAll"]) {
      mRo.act(a);
    }
    find(mRo.root, (n) => hasClass(n, "aia-show-add-model"))!.props.onClick();
    find(mRo.root, (n) => hasClass(n, "aia-key-edit"))!.props.onClick();
    expect(mRo.flash).toHaveBeenCalledWith(expect.stringContaining("read-only"), "warn");
    mRo.cleanup();

    // 1b. Toggling switch on while server AI is still off shows crisp inline notice instead of expanding a disabled form.
    const roEmpty = sampleView({
      enabled: false,
      keys: { claude: "none" },
      config: { ...sampleView().config, providers: [{ ...sampleView().config.providers[0]!, models: [] }] },
    });
    const mRoEmpty = mountAdmin({ api: makeApi(roEmpty), initialEnabled: false });
    await flush();
    find(mRoEmpty.root, (n) => n.props.id === "aia-in-enabled")!.props.onClick();
    await flush();
    expect(find(mRoEmpty.root, (n) => hasClass(n, "aia-prov"))).toBeUndefined();
    expect(textOf(mRoEmpty.root)).toContain("Save this change (s) to enable the assistant");
    mRoEmpty.cleanup();

    // 2. Active element outside .admin-main prevents list ref from stealing focus.
    const outside = createNode("button") as any;
    outside.closest = () => null;
    activeEl = outside;

    let resolveDraft!: (v: { ok: true; latencyMs: number }) => void;
    const api = makeApi(sampleView({ keys: { claude: "web" } }), {
      checkDraft: vi.fn(() => new Promise<{ ok: true; latencyMs: number }>((r) => (resolveDraft = r))),
    });
    const m = mountAdmin({ api });
    await flush();

    // Click provider row, trigger reset via keyboard action (button removed from DOM), and delete-key button directly.
    find(m.root, (n) => n.props.id === "aia-row-p0")!.props.onClick();
    expect(find(m.root, (n) => hasClass(n, "aia-reset"))).toBeUndefined();
    expect(find(m.root, (n) => hasClass(n, "aia-to-helm"))).toBeDefined(); // only while the page hides a file
    m.act("aiaReset");
    expect(textOf(m.root)).toContain("Reset to file config");
    all(m.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();

    find(m.root, (n) => hasClass(n, "aia-key-del"))!.props.onClick();
    expect(textOf(m.root)).toContain("Delete the shared key");
    all(m.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();

    // Load models, then pick an option from add-row ModelCombo (covers add-row onPick).
    m.act("aiaLoad");
    await flush();
    const provCard = find(m.root, (n) => hasClass(n, "aia-prov"))!;
    find(provCard, (n) => hasClass(n, "aia-show-add-model"))!.props.onClick();
    const addRow = find(provCard, (n) => hasClass(n, "aia-addmrow"))!;
    const addCombo = decorateNode(find(addRow, (n) => n.props.role === "combobox")!);
    addCombo.props.onFocus();
    const addUl = find(addRow, (n) => n.tag === "ul") as any;
    if (addUl) {
      addUl.style = {};
      addUl.offsetHeight = 80;
    }
    const addOpts = all(addRow, (n) => n.props.role === "option");
    expect(addOpts.length).toBeGreaterThan(1);
    addOpts[1]!.props.onMouseDown({ preventDefault: vi.fn() }); // picks claude-opus
    await flush();

    // Trigger submitAdd -> while checkDraft is in flight, add the same model via aiaAddAll so post-check addModelProblem fails.
    const addBtn = find(addRow, (n) => hasClass(n, "aia-add-model"))!;
    addBtn.props.onClick();
    m.act("aiaAddAll");
    resolveDraft({ ok: true, latencyMs: 11 });
    await flush();
    expect(textOf(addRow)).toContain("already");

    // Provider with openai-compatible and empty baseURL: runCheck and submitAdd hit !cp.req.
    m.act("aiaAdd"); // adds provider 1 (default anthropic, no key)
    // aiaKeyDelete on provider without web key warns.
    m.act("aiaKeyDelete");
    expect(m.flash).toHaveBeenCalledWith(expect.stringContaining("no key stored on the web"), "warn");

    const prov1 = all(m.root, (n) => hasClass(n, "aia-prov"))[1]!;
    const addRow1 = find(prov1, (n) => hasClass(n, "aia-addmrow"))!;
    find(addRow1, (n) => n.props.role === "combobox")!.props.onInput({ currentTarget: { value: "m-new" } });
    find(addRow1, (n) => hasClass(n, "aia-add-model"))!.props.onClick();
    expect(textOf(addRow1)).toContain("enter the shared key");

    // Add a model directly to provider 1 and run check -> !cp.req flashes problem.
    m.keep.store!.edit((f) => ({
      ...f,
      providers: f.providers.map((p, idx) => (idx === 1 ? { ...p, models: [{ id: "m1", label: "", effort: "", maxTokens: "" }] } : p)),
    }));
    m.act("aiaCheck");
    expect(m.flash).toHaveBeenCalledWith(expect.stringContaining("enter the shared key"), "warn");

    // Adding providers up to 16 and one more flashes "at most 16 providers".
    for (let k = 0; k < 16; k++) m.act("aiaAdd");
    expect(m.flash).toHaveBeenCalledWith("at most 16 providers", "warn");

    m.cleanup();
  });

  it("covers remaining UI branches: pre-dirty keep, reset/delete failures, metrics web secret, singular/plural labels, and addAll edge cases", async () => {
    // 1) Pre-populated dirty store skips initial reload() on mount.
    const api1 = makeApi(
      sampleView({
        source: "none",
        keys: { claude: "web", oai: "none" },
        userKeys: { claude: 1, oai: 2 },
        groups: ["devs"],
        metricsSecret: "web",
        config: {
          providers: [
            {
              id: "claude",
              label: "Claude",
              type: "anthropic",
              baseURL: "",
              allowInsecure: false,
              redact: true,
              allowUserKeys: false,
              models: [{ id: "claude-sonnet", label: "Sonnet", effort: "", maxTokens: 4096 }],
            },
            {
              id: "oai",
              label: "OpenAI",
              type: "openai",
              baseURL: "",
              allowInsecure: false,
              redact: true,
              allowUserKeys: false,
              models: [{ id: "gpt-4o", label: "", effort: "", maxTokens: 4096 }],
            },
          ],
          allowedGroups: [],
          limits: { requestsPerMinute: 0, tokensPerDay: 0, toolCallsPerTurn: 0 },
          ownKeyLimits: { requestsPerMinute: 0, tokensPerDay: 0 },
          groupLimits: { devs: { requestsPerMinute: 5, tokensPerDay: 0 } },
          userLimits: {},
          guard: "standard",
          metrics: { prometheus: { url: "https://prom.local", authType: "bearer", username: "", insecureSkipTLSVerify: false, timeout: "", caPEM: "", allowRawPromQL: false } },
        },
      }),
      {
        setKey: vi.fn(async () => {
          throw new Error("key err");
        }),
        deleteKey: vi.fn(async () => {
          throw new Error("del key err");
        }),
        reset: vi.fn(async () => {
          throw new Error("reset err");
        }),
        setMetricsSecret: vi.fn(async () => {
          throw new Error("msec err");
        }),
        deleteMetricsSecret: vi.fn(async () => {
          throw new Error("del msec err");
        }),
        checkMetrics: vi.fn(async () => ({ ok: true as const, ms: 7 })),
      },
    );

    const m = mountAdmin({ api: api1 });
    await flush();

    // Verify openai placeholder, freeGroups empty (devs already in groupLimits), web key Delete key button
    expect(all(m.root, (n) => hasClass(n, "aia-url")).some((n) => String(n.props.placeholder).includes("api.openai.com"))).toBe(true);
    expect(textOf(m.root)).toContain("Delete key");
    expect(textOf(m.root)).toContain("Metrics (per cluster)");

    // aiaReset when source === "none" warns "no configuration was saved on the web"
    m.act("down"); // provider 0
    m.act("aiaReset");
    expect(m.flash).toHaveBeenCalledWith(expect.stringContaining("no configuration was saved on the web"), "warn");

    // aiaAddAll before models are loaded warns "load models first"
    m.act("aiaAddAll");
    expect(m.flash).toHaveBeenCalledWith(expect.stringContaining("no model is listed yet"), "warn");

    // aiaCheck when cursor is on provider row (not model row) checks model 0
    m.act("aiaCheck");
    await flush();

    // onFieldKey with ctrlKey on list is ignored
    const listEl = find(m.root, (n) => n.props["aria-label"] === "AI settings")!;
    listEl.props["on:keydown"]({ key: "L", ctrlKey: true, metaKey: false, altKey: false, target: listEl, preventDefault: vi.fn(), stopPropagation: vi.fn() });

    // aiaAddModel when getElementById returns null is a no-op
    const origGetById = document.getElementById;
    (document as any).getElementById = () => null;
    m.act("aiaAddModel");
    (document as any).getElementById = origGetById;

    // submitKey failure (setKey throws -> returns false, no flash)
    const keyInput = decorateNode(find(m.root, (n) => hasClass(n, "aia-key-input"))!);
    keyInput.value = "sk-fail";
    const keySetBtn = find(m.root, (n) => hasClass(n, "aia-key-set"))! as any;
    keySetBtn.parentElement = { querySelector: () => keyInput };
    keySetBtn.props.onClick({ currentTarget: keySetBtn });
    await flush();

    // deleteKey failure via confirm dialog
    find(m.root, (n) => hasClass(n, "aia-key-del"))!.props.onClick();
    find(m.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();

    // Delete provider confirm text: singular (1 person has), plural (2 people have), and "(new)" for empty id
    const delProvBtns = () => all(m.root, (n) => hasClass(n, "aia-prov")).map((p) => find(p, (n) => hasClass(n, "aia-del"))!);
    delProvBtns()[0]!.props.onClick();
    expect(textOf(m.root)).toContain("1 person has");
    all(m.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();

    delProvBtns()[1]!.props.onClick();
    expect(textOf(m.root)).toContain("2 people have");
    all(m.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();

    m.act("aiaAdd"); // adds blank provider with id === ""
    delProvBtns()[2]!.props.onClick();
    expect(textOf(m.root)).toContain("(new)");
    all(m.root, (n) => n.tag === "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();

    // LeaveDialog with exactly 1 change ("1 change" singular)
    const m2 = mountAdmin({ api: makeApi(sampleView({ source: "web" }), { reset: vi.fn(async () => { throw new Error("reset err"); }) }) });
    await flush();
    // reset failure via confirm dialog (triggered via key action; button is intentionally hidden)
    m2.act("aiaReset");
    find(m2.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();

    // Make 1 change and trigger leave guard ("1 change" singular), then 2 changes ("2 changes" plural)
    m2.keep.store!.edit((f) => ({ ...f, limits: { ...f.limits, requestsPerMinute: "99" } }));
    const go = vi.fn();
    expect(m2.getGuard()!("/other", go)).toBe(false);
    expect(textOf(m2.root)).toContain("1 change");
    all(m2.root, (n) => n.tag === "button").findLast((b) => textOf(b).includes("Cancel"))!.props.onClick();
    m2.keep.store!.edit((f) => ({ ...f, ownKeyLimits: { ...f.ownKeyLimits, requestsPerMinute: "50" } }));
    expect(m2.getGuard()!("/other", go)).toBe(false);
    expect(textOf(m2.root)).toContain("2 changes");

    // Mount a second AdminAI sharing the same dirty keep store -> skips reload()
    const reloadSpy = vi.spyOn(m2.keep.store!, "reload");
    const m3 = mountAdmin({ keep: m2.keep });
    await flush();
    expect(reloadSpy).not.toHaveBeenCalled();

    m3.cleanup();
    m2.cleanup();
    m.cleanup();
  });

  it("covers model row check err, addAll when already present, combo pick label fill/keep, metricsSecret empty, groupPick, and null DOM refs", async () => {
    const api = makeApi(
      sampleView({
        keys: { claude: "web" },
        metricsSecret: undefined as any,
        groups: ["devs", "ops"],
        config: {
          providers: [
            {
              id: "claude",
              label: "Claude",
              type: "anthropic",
              baseURL: "",
              allowInsecure: false,
              redact: true,
              allowUserKeys: false,
              models: [{ id: "claude-sonnet", label: "", effort: "", maxTokens: 4096 }],
            },
            {
              id: "local",
              label: "Local",
              type: "openai-compatible",
              baseURL: "",
              allowInsecure: false,
              redact: true,
              allowUserKeys: false,
              models: [],
            },
          ],
          allowedGroups: [],
          limits: { requestsPerMinute: 0, tokensPerDay: 0, toolCallsPerTurn: 0 },
          ownKeyLimits: { requestsPerMinute: 0, tokensPerDay: 0 },
          groupLimits: {},
          userLimits: {},
          guard: "standard",
          metrics: undefined as any,
        },
      }),
      {
        check: vi.fn(async () => ({ ok: false as const, error: "bad key" })),
        models: vi.fn(async () => [
          { id: "claude-sonnet", label: "Sonnet" },
          { id: "claude-haiku", label: "Haiku" },
          { id: "claude-opus", label: "Opus" },
        ]),
      },
    );
    const m = mountAdmin({ api });
    await flush();

    // 1) Read-only Metrics (per cluster) section renders even when legacy view omits metrics/metricsSecret
    expect(find(m.root, (n) => n.props.id === "aia-open-clusters")).toBeDefined();

    // 2) Move to model row (p0m0) and run aiaCheck -> err state renders "failed: bad key"
    find(m.root, (n) => n.props.id === "aia-row-p0m0")!.props.onClick();
    m.act("aiaCheck");
    await flush();
    expect(textOf(m.root)).toContain("failed: bad key");

    // 3) Load models, then aiaAddAll until all listed models are already in the list
    m.act("aiaLoad");
    await flush();
    m.act("aiaAddAll");
    m.act("aiaAddAll");
    expect(m.flash).toHaveBeenCalledWith(expect.stringContaining("already"), "warn");

    // 4) Pick from existing model row ModelCombo when label is empty -> fills label
    const mrow = find(m.root, (n) => n.props.id === "aia-row-p0m0")!;
    const mCombo = decorateNode(find(mrow, (n) => n.props.role === "combobox")!);
    mCombo.props.onFocus();
    const mUl = find(mrow, (n) => n.tag === "ul") as any;
    if (mUl) {
      mUl.style = {};
      mUl.offsetHeight = 80;
    }
    const mOpt = all(mrow, (n) => n.props.role === "option")[0]!;
    mOpt.props.onMouseDown({ preventDefault: vi.fn() });
    await flush();
    expect(m.keep.store!.form().providers[0]!.models[0]!.label).toBe("Sonnet");

    // 5) Pick from add-row ModelCombo when draft.label is already non-empty -> keeps draft label
    const provCard = find(m.root, (n) => hasClass(n, "aia-prov"))!;
    find(provCard, (n) => hasClass(n, "aia-show-add-model"))!.props.onClick();
    const addRow = find(provCard, (n) => hasClass(n, "aia-addmrow"))!;
    const addLabelInput = all(addRow, (n) => n.tag === "input")[1]!;
    addLabelInput.props.onInput({ currentTarget: { value: "Custom" } });
    const addCombo = decorateNode(find(addRow, (n) => n.props.role === "combobox")!);
    addCombo.props.onFocus();
    const addUl = find(addRow, (n) => n.tag === "ul") as any;
    if (addUl) {
      addUl.style = {};
      addUl.offsetHeight = 80;
    }
    all(addRow, (n) => n.props.role === "option")[0]!.props.onMouseDown({ preventDefault: vi.fn() });
    await flush();

    // 6) Group dropdown: open Select and pick "ops" so freeGroups().includes(groupPick()) is true
    const groupBtn = decorateNode(find(m.root, (n) => n.props.id === "aia-add-group")!);
    groupBtn.props.onClick({ detail: 1 });
    await flush();
    const opsOpt = all(m.root, (n) => n.props.role === "option").find((o) => textOf(o).trim() === "ops");
    opsOpt?.props.onMouseDown?.({ preventDefault: vi.fn() });
    opsOpt?.props.onClick?.({ preventDefault: vi.fn() });
    await flush();

    // 7) Null getElementById during aiaModel (addModelRow !el), submitAdd (keyEl null), runCheck (keyEl null), and keyBusy effect
    const origGetById = document.getElementById;
    (document as any).getElementById = () => null;
    m.act("aiaModel");
    // Trigger draft check with null keyEl on provider 1 (openai-compatible, empty baseURL -> !cp.req)
    const prov1 = all(m.root, (n) => hasClass(n, "aia-prov"))[1]!;
    const addRow1 = find(prov1, (n) => hasClass(n, "aia-addmrow"))!;
    find(addRow1, (n) => n.props.role === "combobox")!.props.onInput({ currentTarget: { value: "m-local" } });
    find(addRow1, (n) => hasClass(n, "aia-add-model"))!.props.onClick();
    // Run check on an unsaved model of provider 0 with null keyEl
    m.keep.store!.edit((f) => ({
      ...f,
      providers: f.providers.map((p, idx) => (idx === 0 ? { ...p, models: [...p.models, { id: "unsaved-m", label: "", effort: "", maxTokens: "" }] } : p)),
    }));
    find(m.root, (n) => n.props.id === "aia-row-p0m1")!.props.onClick();
    m.act("aiaCheck");
    await flush();
    // Trigger keyBusy change while keyEl() is null
    const keyInput = decorateNode(find(m.root, (n) => hasClass(n, "aia-key-input"))!);
    keyInput.value = "sk-ok";
    const keySetBtn = find(m.root, (n) => hasClass(n, "aia-key-set"))! as any;
    keySetBtn.parentElement = { querySelector: () => keyInput };
    keySetBtn.props.onClick({ currentTarget: keySetBtn });
    await flush();
    (document as any).getElementById = origGetById;

    m.cleanup();
  });
});

describe("AdminAI: before the settings load, odd providers, repeated confirms", () => {
  it("the list keys do nothing while the settings load", async () => {
    const api = makeApi(sampleView(), { get: vi.fn(() => new Promise<AdminAIView>(() => {})) });
    const m = mountAdmin({ api });
    for (const a of ["down", "up", "top", "bottom", "pageDown", "aiaEdit"]) expect(() => m.act(a)).not.toThrow();
    expect(textOf(m.root)).toContain("Loading the AI settings");
    m.cleanup();
  });

  it("a provider of a type this page does not know has nothing to load models with", async () => {
    const view = sampleView();
    const odd = { ...view.config.providers[0]!, id: "odd", type: "future-llm" as never };
    const m = mountAdmin({ api: makeApi(sampleView({ config: { ...view.config, providers: [odd] } })) });
    await flush();
    const load = find(m.root, (n) => hasClass(n, "aia-load-models"))!;
    expect(load.props.title).toBe("Enter the base URL first");
    expect(load.props.disabled).toBe(true);
    m.cleanup();
  });

  it("a confirm given twice acts once", async () => {
    const m = mountAdmin();
    await flush();
    m.act("top");
    m.act("down"); // provider 0
    m.act("aiaDelete");
    const submit = find(m.root, (n) => n.tag === "form")!.props.onSubmit;
    submit({ preventDefault: vi.fn() });
    await flush();
    expect(m.keep.store!.form().providers).toHaveLength(0);
    m.keep.store!.discard();
    expect(m.keep.store!.form().providers).toHaveLength(1);
    submit({ preventDefault: vi.fn() });
    await flush();
    expect(m.keep.store!.form().providers).toHaveLength(1);
    m.cleanup();
  });

  it("saves pending typed provider keys alongside config edits or on their own", async () => {
    const api = makeApi(sampleView({ keys: { claude: "none" } }));
    const m = mountAdmin({ api });
    await flush();

    // 1. Typed key only (config not dirty) on a keyless provider: submits the pending key without calling put.
    const keyInp = decorateNode(find(m.root, (n) => hasClass(n, "aia-key-input"))!);
    keyInp.value = "sk-only-key-123";
    m.act("aiaSave");
    await flush();
    expect(api.put).not.toHaveBeenCalled();
    expect(api.setKey).toHaveBeenCalledWith("claude", "sk-only-key-123");

    // 2. Config dirty + typed key: saves config first, then submits the pending key.
    const lblInp = find(m.root, (n) => n.props["aria-label"] === "Provider label")!;
    lblInp.props.onInput({ currentTarget: { value: "Anthropic 2" } });
    keyInp.value = "sk-with-dirty-456";
    m.act("aiaSave");
    await flush();
    expect(api.put).toHaveBeenCalledTimes(1);
    expect(api.setKey).toHaveBeenCalledWith("claude", "sk-with-dirty-456");

    // 3. Pending key whose field disappears before submitKey runs (el is null -> skipped safely).
    keyInp.value = "sk-vanishing-789";
    const origGet = document.getElementById;
    (document as any).getElementById = (id: string) => (id === "aia-key-p0" ? null : origGet(id));
    m.act("aiaSave");
    await flush();
    (document as any).getElementById = origGet;
    expect(api.setKey).toHaveBeenCalledTimes(2);

    m.cleanup();
  });

  it("masks configured shared keys, requires Edit -> Test -> Save to replace, and preserves the old key on cancel or failure", async () => {
    let resolveDraft!: (v: { ok: true; latencyMs: number }) => void;
    const api = makeApi(sampleView({ keys: { claude: "web" } }), {
      checkDraft: vi.fn(() => new Promise<{ ok: true; latencyMs: number }>((r) => (resolveDraft = r))),
    });
    const m = mountAdmin({ api });
    await flush();

    // 1. Masked state for web key: shows mask, SourceBadge ("web"), <Edit>, <Delete key>; no input.
    expect(find(m.root, (n) => hasClass(n, "aia-key-masked"))).toBeDefined();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-status"))!)).toContain("web");
    expect(find(m.root, (n) => hasClass(n, "aia-key-del"))).toBeDefined();
    expect(find(m.root, (n) => hasClass(n, "aia-key-input"))).toBeUndefined();

    // 2. Clicking <Edit> enters edit mode with <Save key> disabled and <Cancel> shown.
    find(m.root, (n) => hasClass(n, "aia-key-edit"))!.props.onClick();
    const keyInp = decorateNode(find(m.root, (n) => hasClass(n, "aia-key-input"))!);
    const testBtn = () => find(m.root, (n) => hasClass(n, "aia-key-test"))!;
    const saveBtn = () => find(m.root, (n) => hasClass(n, "aia-key-set"))!;
    expect(saveBtn().props.disabled).toBe(true);
    expect(testBtn().props.disabled).toBe(true);
    expect(find(m.root, (n) => hasClass(n, "aia-key-cancel"))).toBeDefined();

    // Attempting <Save key> directly warns until tested; global aiaSave auto-tests and blocks on failure.
    keyInp.value = "sk-new-key";
    keyInp.props.onInput({ currentTarget: keyInp });
    expect(testBtn().props.disabled).toBe(false);
    expect(saveBtn().props.disabled).toBe(true);
    saveBtn().props.onClick();
    expect(m.flash).toHaveBeenCalledWith("test the new key before saving it", "warn");
    (api.checkDraft as any).mockResolvedValueOnce({ ok: false, error: "unauthorized" });
    m.act("aiaSave");
    await flush();
    expect(m.flash).toHaveBeenCalledWith("shared key test failed — fix the key before saving", "err");
    expect(api.setKey).not.toHaveBeenCalled();
    (api.checkDraft as any).mockClear();

    // 3. Invalid key syntax and invalid endpoint fail locally without calling checkDraft.
    keyInp.value = "bad\u0001key";
    keyInp.props.onInput({ currentTarget: keyInp });
    testBtn().props.onClick();
    await flush();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-test-state"))!)).toContain("printable ASCII");
    expect(api.checkDraft).not.toHaveBeenCalled();

    keyInp.value = "sk-new-key";
    keyInp.props.onInput({ currentTarget: keyInp });
    const urlInp = find(m.root, (n) => hasClass(n, "aia-url"))!;
    urlInp.props.onInput({ currentTarget: { value: "not a url" } });
    testBtn().props.onClick();
    await flush();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-test-state"))!)).toContain("not a valid URL");
    expect(api.checkDraft).not.toHaveBeenCalled();
    m.act("aiaDiscard");
    find(m.root, (n) => hasClass(n, "aia-key-edit"))!.props.onClick();
    const keyInp2 = decorateNode(find(m.root, (n) => hasClass(n, "aia-key-input"))!);
    keyInp2.value = "sk-stale";
    keyInp2.props.onInput({ currentTarget: keyInp2 });
    testBtn().props.onClick();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-test-state"))!)).toBe("testing…");
    // User edits key while test is in flight -> stale result is ignored.
    keyInp2.value = "sk-next";
    keyInp2.props.onInput({ currentTarget: keyInp2 });
    resolveDraft({ ok: true, latencyMs: 9 });
    await flush();
    expect(find(m.root, (n) => hasClass(n, "aia-key-test-state"))).toBeUndefined();
    expect(saveBtn().props.disabled).toBe(true);

    // 4. Failed checkDraft keeps <Save key> disabled and notes keeping current key; thrown error also handled.
    (api.checkDraft as any).mockResolvedValueOnce({ ok: false, error: "auth (HTTP 401): refused" });
    testBtn().props.onClick();
    await flush();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-test-state"))!)).toContain("keeping current key");
    expect(saveBtn().props.disabled).toBe(true);

    (api.checkDraft as any).mockRejectedValueOnce(new Error("network down"));
    testBtn().props.onClick();
    await flush();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-test-state"))!)).toContain("network down");
    expect(saveBtn().props.disabled).toBe(true);

    // 5. Successful test via Enter in key input enables <Save key>; Cancel discards input and returns to masked view.
    const listEl = decorateNode(find(m.root, (n) => n.props.id === "aiadmin-list")!);
    (api.checkDraft as any).mockResolvedValueOnce({ ok: true, latencyMs: 21 });
    listEl.props["on:keydown"]({ target: keyInp2, key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-test-state"))!)).toBe("ok, 21 ms");
    expect(saveBtn().props.disabled).toBe(false);

    // Typing after a passing test invalidates the test result.
    keyInp2.value = "sk-edited-again";
    keyInp2.props.onInput({ currentTarget: keyInp2 });
    expect(saveBtn().props.disabled).toBe(true);

    // Cancel wipes input and restores masked view without saving.
    find(m.root, (n) => hasClass(n, "aia-key-cancel"))!.props.onClick();
    expect(keyInp2.value).toBe("");
    expect(find(m.root, (n) => hasClass(n, "aia-key-masked"))).toBeDefined();
    expect(api.setKey).not.toHaveBeenCalled();

    // 6. Re-open with w (aiaKey), test ok, and save via Enter -> calls setKey and returns to masked view.
    m.act("down"); // provider 0
    m.act("aiaKey");
    const keyInp3 = decorateNode(find(m.root, (n) => hasClass(n, "aia-key-input"))!);
    keyInp3.value = "sk-verified-new";
    keyInp3.props.onInput({ currentTarget: keyInp3 });
    (api.checkDraft as any).mockResolvedValueOnce({ ok: true, latencyMs: 17 });
    testBtn().props.onClick();
    await flush();
    expect(saveBtn().props.disabled).toBe(false);
    listEl.props["on:keydown"]({ target: keyInp3, key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    expect(api.setKey).toHaveBeenCalledWith("claude", "sk-verified-new");
    expect(find(m.root, (n) => hasClass(n, "aia-key-masked"))).toBeDefined();

    // 7. Dirty config + untested edited key via aiaSave: auto-tests first; failure blocks put & setKey, pass saves both.
    find(m.root, (n) => hasClass(n, "aia-key-edit"))!.props.onClick();
    const keyInp4 = decorateNode(find(m.root, (n) => hasClass(n, "aia-key-input"))!);
    keyInp4.value = "sk-untested";
    keyInp4.props.onInput({ currentTarget: keyInp4 });
    find(m.root, (n) => n.props["aria-label"] === "Provider label")!.props.onInput({ currentTarget: { value: "Claude Renamed" } });
    (api.checkDraft as any).mockResolvedValueOnce({ ok: false, error: "bad key" });
    m.act("aiaSave");
    await flush();
    expect(api.put).not.toHaveBeenCalled();
    expect(api.setKey).toHaveBeenCalledTimes(1);
    expect(m.flash).toHaveBeenCalledWith("shared key test failed — fix the key before saving", "err");

    // 8. Retry aiaSave with valid key auto-tests, saves config AND new key in one click!
    (api.checkDraft as any).mockResolvedValueOnce({ ok: true, latencyMs: 14 });
    m.act("aiaSave");
    await flush();
    expect(api.put).toHaveBeenCalledTimes(1);
    expect(api.setKey).toHaveBeenCalledWith("claude", "sk-untested");
    expect(find(m.root, (n) => hasClass(n, "aia-key-masked"))).toBeDefined();

    m.cleanup();
  });

  it("handles file-key masking, 0-model key test via listModels, and collapsible add-a-model cancel", async () => {
    const view0 = sampleView({
      keys: { claude: "file" },
      config: {
        ...sampleView().config,
        providers: [{ ...sampleView().config.providers[0]!, models: [] }],
      },
    });
    const api = makeApi(view0);
    const m = mountAdmin({ api });
    await flush();

    // 1. File key has no <Delete key> button, shows SourceBadge "file".
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-status"))!)).toContain("file");
    expect(find(m.root, (n) => hasClass(n, "aia-key-del"))).toBeUndefined();

    // 2. Provider with 0 models shows add-model row automatically without <Cancel>, and tests key via listModels.
    expect(find(m.root, (n) => hasClass(n, "aia-addmrow"))).toBeDefined();
    expect(find(m.root, (n) => hasClass(n, "aia-add-cancel"))).toBeUndefined();

    find(m.root, (n) => hasClass(n, "aia-key-edit"))!.props.onClick();
    const keyInp = decorateNode(find(m.root, (n) => hasClass(n, "aia-key-input"))!);
    keyInp.value = "sk-file-replace";
    keyInp.props.onInput({ currentTarget: keyInp });
    find(m.root, (n) => hasClass(n, "aia-key-test"))!.props.onClick();
    await flush();
    expect(api.models).toHaveBeenCalled();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-test-state"))!)).toBe("ok, 2 models");

    // Empty model list -> "ok"; failed listModels -> error.
    (api.models as any).mockResolvedValueOnce([]);
    find(m.root, (n) => hasClass(n, "aia-key-test"))!.props.onClick();
    await flush();
    expect(textOf(find(m.root, (n) => hasClass(n, "aia-key-test-state"))!)).toBe("ok");

    // 3. Add a model -> collapses add-model row; re-open with <Add model>, type draft & error, click <Cancel> -> clears & collapses.
    const addRow = find(m.root, (n) => hasClass(n, "aia-addmrow"))!;
    find(addRow, (n) => n.props.role === "combobox")!.props.onInput({ currentTarget: { value: "claude-opus" } });
    find(addRow, (n) => hasClass(n, "aia-add-model"))!.props.onClick();
    await flush();
    expect(find(m.root, (n) => hasClass(n, "aia-addmrow"))).toBeUndefined();

    find(m.root, (n) => hasClass(n, "aia-show-add-model"))!.props.onClick();
    const addRow2 = find(m.root, (n) => hasClass(n, "aia-addmrow"))!;
    find(addRow2, (n) => hasClass(n, "aia-add-model"))!.props.onClick();
    expect(textOf(addRow2)).toContain("enter the model id");
    find(addRow2, (n) => hasClass(n, "aia-add-cancel"))!.props.onClick();
    expect(find(m.root, (n) => hasClass(n, "aia-addmrow"))).toBeUndefined();

    m.cleanup();
  });

  it("handles stale listModels/rejected key tests, missing key element, and AI assistant switch", async () => {
    // Stale listModels resolve & stale rejection + missing key element during testKey
    let resolveModels!: (m: { id: string; label: string }[]) => void;
    let rejectModels!: (e: unknown) => void;
    let modelCall = 0;
    const view0 = sampleView({
      keys: { claude: "web" },
      config: { ...sampleView().config, providers: [{ ...sampleView().config.providers[0]!, models: [] }] },
    });
    const api2 = makeApi(view0, {
      models: vi.fn(() => {
        modelCall++;
        if (modelCall === 1) return new Promise<{ id: string; label: string }[]>((r) => (resolveModels = r));
        return new Promise<{ id: string; label: string }[]>((_, rej) => (rejectModels = rej));
      }),
    });
    const m2 = mountAdmin({ api: api2 });
    await flush();
    find(m2.root, (n) => hasClass(n, "aia-key-edit"))!.props.onClick();
    const keyInp = decorateNode(find(m2.root, (n) => hasClass(n, "aia-key-input"))!);
    const testBtn = () => find(m2.root, (n) => hasClass(n, "aia-key-test"))!;

    // Stale listModels resolution
    keyInp.value = "sk-stale-models";
    keyInp.props.onInput({ currentTarget: keyInp });
    testBtn().props.onClick();
    keyInp.value = "sk-newer-1";
    keyInp.props.onInput({ currentTarget: keyInp });
    resolveModels([{ id: "m1", label: "M1" }]);
    await flush();
    expect(find(m2.root, (n) => hasClass(n, "aia-key-test-state"))).toBeUndefined();

    // Stale rejection in catch block
    testBtn().props.onClick();
    keyInp.value = "sk-newer-2";
    keyInp.props.onInput({ currentTarget: keyInp });
    rejectModels(new Error("late failure"));
    await flush();
    expect(find(m2.root, (n) => hasClass(n, "aia-key-test-state"))).toBeUndefined();

    // Missing DOM key input element -> testKey returns false cleanly
    const origGetById = document.getElementById;
    (document as any).getElementById = () => null;
    testBtn().props.onClick();
    await flush();
    (document as any).getElementById = origGetById;
    m2.cleanup();

    // 3) AI assistant switch: off hides the rest; on shows it; toggling marks dirty and saves with step-up; read-only for deployment & non-permitted roles.
    let currentEnabled = false;
    let restartSeq = 0;
    const putCalls: Record<string, string | null>[] = [];
    const settingsApi: SettingsApi = {
      get: vi.fn(async () =>
        sampleSettingsState(
          { restartedAt: `2026-01-01T00:00:0${restartSeq}Z` },
          { value: currentEnabled ? "true" : "false", source: currentEnabled ? "web" : "default" },
        ),
      ),
      put: vi.fn(async (values) => {
        putCalls.push(values);
        currentEnabled = values["feature-ai"] === "true";
        restartSeq++;
        return { restarting: false, confirmBy: null, url: "" };
      }),
      managedText: "In a cluster the settings come from the Helm chart values.",
    };
    const aiApi = makeApi(sampleView({ enabled: false }));
    (aiApi.get as any).mockImplementation(async () => sampleView({ enabled: currentEnabled }));

    const mSw = mountAdmin({ api: aiApi, settingsApi, withOverlays: true });
    await flush();

    // Switch off: only switch + one-line explanation shown; providers, models, limits, usage, stored convs hidden.
    expect(find(mSw.root, (n) => n.props.id === "aia-row-enabled")).toBeDefined();
    expect(find(mSw.root, (n) => n.props.id === "aia-in-enabled")).toBeDefined();
    expect(textOf(find(mSw.root, (n) => "data-ai-summary" in n.props)!)).toContain("AI assistant is off");
    expect(find(mSw.root, (n) => hasClass(n, "aia-prov"))).toBeUndefined();
    expect(find(mSw.root, (n) => hasClass(n, "aia-groups"))).toBeUndefined();
    expect(find(mSw.root, (n) => hasClass(n, "aia-guard"))).toBeUndefined();
    expect(find(mSw.root, (n) => hasClass(n, "aia-limits"))).toBeUndefined();
    expect(find(mSw.root, (n) => hasClass(n, "aia-usage-sec"))).toBeUndefined();
    expect(find(mSw.root, (n) => hasClass(n, "aia-convs-sec"))).toBeUndefined();
    expect(textOf(mSw.root)).not.toContain("? keys");
    const aiTip = find(mSw.root, (n) => "data-ai-summary" in n.props)!;
    expect(aiTip.props.role).toBe("tooltip");
    expect(find(mSw.root, (n) => n.props.id === "aia-in-enabled")!.props["aria-describedby"]).toBe(aiTip.props.id);

    // Toggle switch on: inline save-to-enable notice appears (disabled form stays collapsed until saved), row is dirty, SaveBar enabled.
    find(mSw.root, (n) => n.props.id === "aia-in-enabled")!.props.onClick();
    await flush();
    expect(find(mSw.root, (n) => "data-ai-save-to-enable" in n.props)).toBeDefined();
    expect(find(mSw.root, (n) => hasClass(n, "aia-prov"))).toBeUndefined();
    expect(textOf(find(mSw.root, (n) => n.props.id === "aia-row-enabled")!)).toContain("● edited");
    expect(textOf(find(mSw.root, (n) => hasClass(n, "aia-save-state"))!)).toContain("1 change");
    expect(find(mSw.root, (n) => hasClass(n, "aia-save"))!.props.disabled).toBe(false);

    // Discard reverts switch and hides the notice again.
    find(mSw.root, (n) => hasClass(n, "aia-discard"))!.props.onClick();
    await flush();
    expect(find(mSw.root, (n) => "data-ai-save-to-enable" in n.props)).toBeUndefined();
    expect(textOf(find(mSw.root, (n) => hasClass(n, "aia-save-state"))!)).toContain("no changes");

    // Toggle on via keyboard Space on #aiadmin-list, then Save -> summary dialog -> step-up -> putSettings({ "feature-ai": "true" }).
    const listNode = find(mSw.root, (n) => n.props.id === "aiadmin-list")!;
    listNode.props["on:keydown"]({ key: " ", ctrlKey: false, metaKey: false, altKey: false, target: listNode, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    expect(find(mSw.root, (n) => "data-ai-save-to-enable" in n.props)).toBeDefined();
    find(mSw.root, (n) => hasClass(n, "aia-save"))!.props.onClick();
    await flush();
    expect(textOf(mSw.root)).toContain("Save the settings");
    expect(textOf(mSw.root)).toContain("feature-ai");
    // Confirm summary dialog (<Save and restart>).
    find(mSw.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(stepUp.calls).toBe(1);
    expect(putCalls).toEqual([{ "feature-ai": "true" }]);
    expect(currentEnabled).toBe(true);
    expect(mSw.keep.store!.view()?.enabled).toBe(true);
    expect(find(mSw.root, (n) => hasClass(n, "aia-prov"))).toBeDefined();

    // Toggle back off and save -> hides rest, saves { "feature-ai": "false" } with step-up.
    find(mSw.root, (n) => n.props.id === "aia-in-enabled")!.props.onClick();
    await flush();
    expect(find(mSw.root, (n) => hasClass(n, "aia-prov"))).toBeUndefined();
    find(mSw.root, (n) => hasClass(n, "aia-save"))!.props.onClick();
    await flush();
    find(mSw.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(stepUp.calls).toBe(2);
    expect(putCalls).toEqual([{ "feature-ai": "true" }, { "feature-ai": "false" }]);
    expect(currentEnabled).toBe(false);
    mSw.cleanup();

    // 4) Deployment-sourced read-only state (Helm/cluster managed mode).
    const mDep = mountAdmin({
      api: makeApi(sampleView({ enabled: false })),
      settingsApi: {
        get: vi.fn(async () => sampleSettingsState({ readOnly: true }, { value: "false", source: "helm" })),
        put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
        managedText: "Managed by Helm",
      },
    });
    await flush();
    expect(find(mDep.root, (n) => n.props.id === "aia-in-enabled")).toBeUndefined();
    expect(textOf(find(mDep.root, (n) => "data-switch-readonly" in n.props)!)).toBe("off");
    expect(textOf(find(mDep.root, (n) => "data-switch-source" in n.props)!)).toBe("🔒 file");
    expect(textOf(find(mDep.root, (n) => "data-switch-meta" in n.props)!)).toContain("helm upgrade");
    mDep.act("aiaEdit");
    expect(mDep.flash).toHaveBeenCalledWith(expect.stringContaining("helm upgrade"), "warn");
    mDep.cleanup();

    // 5) --ignore-settings (501 settings_unavailable) read-only state.
    const mIgn = mountAdmin({
      api: makeApi(sampleView({ enabled: true })),
      settingsApi: {
        get: vi.fn(async () => {
          throw new ApiError(501, "settings_unavailable", "settings are not editable here (server started with --ignore-settings, or without the supervisor)");
        }),
        put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
        managedText: "Unavailable",
      },
    });
    await flush();
    expect(find(mIgn.root, (n) => n.props.id === "aia-in-enabled")).toBeUndefined();
    expect(textOf(find(mIgn.root, (n) => "data-switch-readonly" in n.props)!)).toBe("on");
    expect(textOf(find(mIgn.root, (n) => "data-switch-source" in n.props)!)).toBe("🔒 flag");
    expect(textOf(find(mIgn.root, (n) => "data-switch-meta" in n.props)!)).toContain("--ignore-settings");
    mIgn.cleanup();

    // 6) Non-permitted role (not k9w:super-admin): switch is read-only and refuses edit.
    const mNonSuper = mountAdmin({
      api: makeApi(sampleView({ enabled: false })),
      me: { username: "cadmin", groups: ["k9w:cluster-admin"], superAdmin: false },
    });
    await flush();
    expect(find(mNonSuper.root, (n) => n.props.id === "aia-in-enabled")).toBeUndefined();
    expect(textOf(find(mNonSuper.root, (n) => "data-switch-readonly" in n.props)!)).toBe("off");
    expect(textOf(find(mNonSuper.root, (n) => "data-switch-meta" in n.props)!)).toContain("k9w:super-admin");
    mNonSuper.act("aiaEdit");
    expect(mNonSuper.flash).toHaveBeenCalledWith(expect.stringContaining("k9w:super-admin"), "warn");
    mNonSuper.cleanup();

    // 7) Live cluster mode with feature-ai row readOnly: true (ai.enabled=false in Helm values) + step-up failure + LeaveDialog.
    const mLiveRo = mountAdmin({
      api: makeApi(sampleView({ enabled: false })),
      settingsApi: {
        get: vi.fn(async () =>
          sampleSettingsState(
            { live: true, readOnly: false },
            { value: "false", source: "helm", readOnly: true, readOnlyReason: "enable ai.enabled in Helm values and run helm upgrade to initialize the assistant" },
          ),
        ),
        put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
        managedText: "Managed by Helm",
      },
    });
    await flush();
    expect(find(mLiveRo.root, (n) => n.props.id === "aia-in-enabled")).toBeUndefined();
    expect(textOf(find(mLiveRo.root, (n) => "data-switch-source" in n.props)!)).toBe("🔒 Helm");
    expect(textOf(find(mLiveRo.root, (n) => "data-switch-meta" in n.props)!)).toContain("enable ai.enabled in Helm values");
    mLiveRo.cleanup();

    // 8) Step-up failure surfaces sst.error() and keeps switch dirty; LeaveDialog Save waits for settings save.
    const mErr = mountAdmin({
      api: makeApi(sampleView({ enabled: false })),
      settingsApi: {
        get: vi.fn(async () => sampleSettingsState({}, { value: "false", source: "default" })),
        put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
        managedText: "Managed",
      },
      withOverlays: true,
    });
    await flush();
    find(mErr.root, (n) => n.props.id === "aia-in-enabled")!.props.onClick();
    await flush();
    stepUp.err = new ApiError(401, "stepup_required", "step-up required");
    find(mErr.root, (n) => hasClass(n, "aia-save"))!.props.onClick();
    await flush();
    find(mErr.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(find(mErr.root, (n) => hasClass(n, "aia-error"))!)).toContain("two-factor verification");

    // LeaveDialog when switchDirty is true: Discard clears feature-ai edit and navigates.
    const go = vi.fn();
    expect(mErr.getGuard()!("/other", go)).toBe(false);
    expect(textOf(mErr.root)).toContain("feature-ai");
    const modal = find(mErr.root, (n) => "data-modal" in n.props)!;
    all(modal, (n) => n.tag === "button").find((b) => textOf(b).includes("Discard"))!.props.onClick();
    expect(go).toHaveBeenCalledTimes(1);
    expect(mErr.sst!.changes()).toEqual([]);
    mErr.cleanup();
  });

  it("B-8/B-16: enables Save/Discard when only a shared API key is typed, shows pre-save shadow notice, jump pills, and detailed Reset blast radius", async () => {
    const api = makeApi(
      sampleView({
        source: "file",
        file: "/etc/k9w/ai.yaml",
        keys: { claude: "none" },
        userKeys: { claude: 3 },
      }),
    );
    const m = mountAdmin({ api });
    await flush();

    const saveBtn = () => find(m.root, (n) => hasClass(n, "aia-save"))!;
    const discardBtn = () => find(m.root, (n) => hasClass(n, "aia-discard"))!;
    expect(saveBtn().props.disabled).toBe(true);
    expect(discardBtn().props.disabled).toBe(true);

    // Typing only a shared API key enables both Save and Discard, shows a jump pill and pre-save override warning.
    const keyInput = find(m.root, (n) => hasClass(n, "aia-key-input"))!;
    keyInput.props.onInput({ currentTarget: { value: "sk-new-secret-key" } });
    await flush();
    expect(saveBtn().props.disabled).toBe(false);
    expect(discardBtn().props.disabled).toBe(false);
    expect(textOf(m.root)).toContain("shared key (claude)");
    expect(textOf(m.root)).not.toContain("Saving creates a console override");
    expect(all(m.root, (n) => hasClass(n, "ce-dirty-pill")).length).toBeGreaterThan(0);

    // Discard clears the typed key state.
    discardBtn().props.onClick();
    await flush();
    expect(saveBtn().props.disabled).toBe(true);
    m.cleanup();

    // Reset confirmation enumerates providers, shared keys, personal user keys, and states immediate effect.
    const mWeb = mountAdmin({
      api: makeApi(
        sampleView({
          source: "web",
          file: "/etc/k9w/ai.yaml",
          keys: { claude: "web" },
          userKeys: { claude: 2 },
        }),
      ),
    });
    await flush();
    mWeb.act("aiaReset");
    expect(textOf(mWeb.root)).toContain("1 provider");
    expect(textOf(mWeb.root)).toContain("1 shared key");
    expect(textOf(mWeb.root)).toContain("2 personal keys");
    expect(textOf(mWeb.root)).toContain("This takes effect immediately");
    mWeb.cleanup();
  });
});

describe("AdminAI: fields the deployment sets are disabled, the others edit directly", () => {
  it("disables the fields ai.config sets, says why, and keeps the others editable without an unlock step", async () => {
    const m = mountAdmin({ api: makeApi(sampleView({ source: "file", fileFields: ["providers", "limits.requestsPerMinute"] })) });
    await flush();
    const inputs = () => all(m.root, (n) => n.tag === "input");
    // No Override button anywhere.
    expect(textOf(m.root)).not.toContain("Override in console");
    // Providers: disabled, with the Helm/file badge.
    const provId = find(m.root, (n) => n.props["aria-label"] === "Provider id")!;
    expect(provId.props.disabled).toBe(true);
    expect(find(m.root, (n) => n.props["data-file-field"] === "providers")).toBeTruthy();
    expect(find(m.root, (n) => hasClass(n, "aia-add-provider"))!.props.disabled).toBe(true);
    m.act("top");
    m.act("down"); // provider 0
    m.act("aiaDelete");
    expect(m.flash).toHaveBeenLastCalledWith(expect.stringContaining("providers is set by the file"), "warn");
    m.act("aiaAdd");
    expect(m.keep.store!.dirty()).toBe(false);
    // Limits: requests/min disabled (set by the file), tokens/day editable.
    const limits = inputs().filter((n) => n.props.placeholder === "unlimited");
    expect(limits[0]!.props.disabled).toBe(true);
    expect(limits[1]!.props.disabled).toBe(false);
    expect(find(m.root, (n) => n.props["data-file-field"] === "limits.requestsPerMinute")).toBeTruthy();
    expect(find(m.root, (n) => n.props["data-file-field"] === "limits.tokensPerDay")).toBeUndefined();
    limits[1]!.props.onInput({ currentTarget: { value: "5000" } });
    expect(m.keep.store!.dirty()).toBe(true);
    expect(textOf(find(m.root, (n) => "data-ai-file-fields" in n.props)!)).toContain("providers, limits.requestsPerMinute");
    m.cleanup();
  });

  it("disables the feature-ai switch the deployment sets; a switch it does not set edits directly", async () => {
    const helmSet = mountAdmin({
      settingsApi: {
        get: vi.fn(async () => sampleSettingsState({}, { value: "true", source: "flag", deploymentSet: true })),
        put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
        managedText: "",
      },
    });
    await flush();
    const sw = (m: ReturnType<typeof mountAdmin>) => find(m.root, (n) => n.props.id === "aia-in-enabled")!;
    expect(sw(helmSet).props.disabled).toBe(true);
    helmSet.act("top");
    helmSet.act("aiaEdit");
    expect(helmSet.flash).toHaveBeenLastCalledWith(expect.stringContaining("feature-ai is set by a flag or the environment"), "warn");
    expect(helmSet.sst!.changes()).toHaveLength(0);
    helmSet.cleanup();

    const free = mountAdmin(); // source flag, not set by the deployment
    await flush();
    expect(sw(free).props.disabled).toBe(false);
    free.act("top");
    free.act("aiaEdit");
    expect(free.sst!.changes()).toHaveLength(1);
    free.cleanup();
  });
});

describe("AdminAI: the switch, the change pills and the notices", () => {
  const button = (m: ReturnType<typeof mountAdmin>, label: string) => find(m.root, (n) => n.tag === "button" && n.props["aria-label"] === label)!;
  const click = (n: Node) => {
    const e = { preventDefault: vi.fn(), stopPropagation: vi.fn() };
    n.props.onMouseDown?.(e);
    n.props.onClick(e);
    return e;
  };
  const jump = (m: ReturnType<typeof mountAdmin>, label: string) =>
    click(find(m.root, (n) => n.tag === "a" && textOf(n) === label)!);
  const scrolled = (id: string) => (document.getElementById(id) as any).scrollIntoView as ReturnType<typeof vi.fn>;
  const feature = (over: Partial<SettingInfo>, state: Partial<SettingsState> = {}): SettingsApi => ({
    get: vi.fn(async () => sampleSettingsState(state, over)),
    put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
    managedText: "managed",
  });

  it("outside a cluster resets, undoes and removes the web value of the switch with its buttons", async () => {
    const m = mountAdmin({ settingsApi: feature({ value: "true", default: "false", source: "web" }) });
    await flush();
    click(button(m, "Reset AI assistant switch to default"));
    expect(textOf(m.root)).toContain("was on");
    expect(textOf(m.root)).toContain("● edited");
    jump(m, "feature-ai");
    expect(scrolled("aia-row-enabled")).toHaveBeenCalled();
    click(button(m, "Undo AI assistant switch change"));
    expect(textOf(m.root)).not.toContain("● edited");
    click(button(m, "Remove the web value of feature-ai"));
    expect(textOf(m.root)).toContain("falls back to the flag, environment or default");
    expect(m.sst!.edits()["feature-ai"]).toBeNull();
    click(button(m, "Remove the web value of feature-ai"));
    expect(m.sst!.edits()["feature-ai"]).toBeUndefined();
    click(find(m.root, (n) => n.props.id === "aia-row-enabled")!);
    m.cleanup();
  });

  it("in a cluster reverts the switch to Helm and undoes that", async () => {
    const m = mountAdmin({ me: { inCluster: true }, settingsApi: feature({ value: "true", default: "false", source: "web" }) });
    await flush();
    click(button(m, "Revert feature-ai to Helm"));
    expect(textOf(m.root)).toContain("will revert to Helm on Save");
    click(button(m, "Undo AI assistant switch change"));
    expect(m.sst!.edits()["feature-ai"]).toBeUndefined();
    m.cleanup();
  });

  it("says why the switch cannot be changed when the settings cannot be read", async () => {
    const api: SettingsApi = { ...feature({}), get: vi.fn(async () => Promise.reject(new Error("settings broke"))) };
    const m = mountAdmin({ settingsApi: api });
    await flush();
    m.act("aiaEdit");
    expect(m.flash).toHaveBeenCalledWith("cannot read the settings: settings broke", "warn");
    m.cleanup();
  });

  it("jumps from a change pill to the provider, the typed key or the section it names", async () => {
    const m = mountAdmin();
    await flush();
    m.keep.store!.edit((f) => ({ ...f, providers: [{ ...f.providers[0]!, label: "Renamed" }], allowedGroups: ["ops"], limits: { ...f.limits, requestsPerMinute: "3" }, guard: "off" }));
    await flush();
    const list = find(m.root, (n) => n.props.id === "aiadmin-list")! as any;
    const section = { scrollIntoView: vi.fn() };
    list.querySelector = vi.fn(() => section);
    const labels = m.keep.store!.changes();
    for (const label of labels) jump(m, label);
    expect(scrolled("aia-row-p0")).toHaveBeenCalled();
    expect(list.querySelector.mock.calls.map((c: string[]) => c[0])).toEqual(
      expect.arrayContaining(['[aria-label="Access"]', '[aria-label="Limits"]', '[aria-label="Guardrails"]']),
    );
    expect(section.scrollIntoView).toHaveBeenCalled();

    click(find(m.root, (n) => hasClass(n, "aia-key-edit"))!);
    const input = find(m.root, (n) => hasClass(n, "aia-key-input"))!;
    const el = decorateNode(input);
    el.value = "sk-typed";
    input.props.onInput({ currentTarget: el });
    await flush();
    jump(m, "shared key (claude)");
    expect(el.scrollIntoView).toHaveBeenCalled();
    expect(el.focus).toHaveBeenCalled();
    m.cleanup();
  });

  it("acts on L and A from the list only where there is a provider", async () => {
    const api = makeApi();
    const m = mountAdmin({ api });
    await flush();
    const list = decorateNode(find(m.root, (n) => n.props.id === "aiadmin-list")!);
    const key = (k: string) => {
      const e = { key: k, target: list, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() };
      list.props["on:keydown"](e);
      return e;
    };
    expect(key("L").preventDefault).not.toHaveBeenCalled();
    expect(m.flash).toHaveBeenCalledWith("move to a provider first", "warn");
    m.act("down");
    expect(key("L").preventDefault).toHaveBeenCalled();
    await flush();
    expect(api.models).toHaveBeenCalled();
    key("A");
    expect(m.flash).toHaveBeenCalledWith("1 model added");
    m.cleanup();
  });

  it("warns of a stored configuration that fails validation or names unknown groups", async () => {
    const m = mountAdmin({ api: makeApi(sampleView({ file: "", configWarning: "bad limit", staleGroups: ["gone", "old"] })) });
    await flush();
    expect(textOf(m.root)).toContain("assistant access is disabled until fixed or reset: bad limit");
    expect(textOf(m.root)).toContain("groups no longer in auth.groups (ignored): gone, old");
    expect(textOf(m.root)).toContain("AI configuration is stored in the console.");
    const clear = find(m.root, (n) => n.tag === "button" && hasClass(n, "aia-to-helm"))!;
    click(clear);
    expect(textOf(m.root)).toContain("Clear console AI configuration");
    const box = find(m.root, (n) => n.props["aria-label"] === "Also delete API keys entered in the console")!;
    box.props.onChange({ currentTarget: { checked: true } });
    find(m.root, (n) => n.tag === "form")!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(m.flash).toHaveBeenCalledWith("Cleared console AI configuration (console API keys deleted)");
    m.cleanup();
  });

  it("changes the question log level", async () => {
    const m = mountAdmin();
    await flush();
    const row = find(m.root, (n) => n.props.id === "aia-row-qlog")!;
    click(row);
    const before = m.keep.store!.form().questionLog;
    selectOption(find(row, (n) => hasClass(n, "aia-qlog-select"))!, row, before === "off" ? 0 : 2);
    expect(m.keep.store!.form().questionLog).not.toBe(before);
    m.cleanup();
  });
});

describe("AdminAI: handlers of controls that are off, and the enable-then-add path", () => {
  const form = (m: ReturnType<typeof mountAdmin>) => find(m.root, (n) => n.tag === "form")!;
  const tools = (m: ReturnType<typeof mountAdmin>, label: string) => find(m.root, (n) => n.tag === "button" && n.props["aria-label"] === label)!;
  const api = (over: Partial<SettingInfo>, state: Partial<SettingsState> = {}): SettingsApi => ({
    get: vi.fn(async () => sampleSettingsState(state, over)),
    put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
    managedText: "managed",
  });

  it("leaves the switch alone when the deployment or the right forbids a change", async () => {
    for (const opts of [{ settingsApi: api({ deploymentSet: true, source: "web" }) }, { settingsApi: api({ readOnly: true, readOnlyReason: "locked" }) }]) {
      const m = mountAdmin(opts);
      await flush();
      const reset = tools(m, "Reset AI assistant switch to default");
      if (reset) reset.props.onClick();
      const undo = tools(m, "Undo AI assistant switch change");
      if (undo) undo.props.onClick();
      const remove = tools(m, "Remove the web value of feature-ai");
      if (remove && !opts.settingsApi) remove.props.onClick();
      expect(m.sst!.edits()).toEqual({});
      m.cleanup();
    }
  });

  it("refuses to save a switch edit that may no longer be changed", async () => {
    let locked = false;
    const settings: SettingsApi = { ...api({}), get: vi.fn(async () => sampleSettingsState({}, { readOnly: locked, readOnlyReason: "locked now" })) };
    const m = mountAdmin({ settingsApi: settings });
    await flush();
    m.act("aiaEdit");
    expect(m.sst!.edits()["feature-ai"]).toBe("false");
    locked = true;
    await m.sst!.reload();
    await flush();
    m.act("aiaSave");
    if (m.sst!.edits()["feature-ai"] !== undefined) expect(m.flash).toHaveBeenCalledWith("locked now", "warn");
    expect(settings.put).not.toHaveBeenCalled();
    m.cleanup();
  });

  it("saves the pending switch before adding a provider", async () => {
    const view = sampleView({ enabled: false, config: { ...sampleView().config, providers: [] } });
    const settings = api({ value: "false" });
    const m = mountAdmin({ api: makeApi(view), settingsApi: settings, initialEnabled: false, withOverlays: true });
    await flush();
    m.act("aiaEdit");
    await flush();
    m.act("aiaAdd");
    await flush();
    expect(textOf(m.root)).toContain("feature-ai");
    expect(m.keep.store!.form().providers).toHaveLength(0);
    m.cleanup();
  });

  it("edits nothing by metrics or check keys while the assistant is off or read-only", async () => {
    const off = mountAdmin({ initialEnabled: false });
    await flush();
    off.act("aiaCheck");
    expect(off.flash).toHaveBeenCalledWith(expect.stringContaining("feature-ai"), "warn");
    off.cleanup();

    const ro = mountAdmin({ api: makeApi(sampleView({ writable: false, storeProblem: "full" })) });
    await flush();
    find(ro.root, (n) => n.props.id === "aia-row-metrics")!.props.onClick();
    ro.act("aiaEdit");
    expect(ro.flash).toHaveBeenCalledWith("read-only: full", "warn");
    for (const n of all(ro.root, (x) => hasClass(x, "aia-key-set") || hasClass(x, "aia-add-model") || hasClass(x, "aia-show-add-model") || hasClass(x, "aia-key-test") || hasClass(x, "aia-key-edit"))) {
      n.props.onClick?.({ currentTarget: decorateNode(n), preventDefault() {}, stopPropagation() {} });
    }
    await flush();
    expect(ro.keep.store!.dirty()).toBe(false);
    ro.cleanup();
  });

  it("resets console overrides of a Helm configuration from the notice", async () => {
    const m = mountAdmin({ me: { inCluster: true }, api: makeApi(sampleView({ overriddenFields: ["limits"] })) });
    await flush();
    const btn = find(m.root, (n) => n.tag === "button" && hasClass(n, "aia-to-helm"))!;
    expect(textOf(btn)).toBe("<Reset to Helm>");
    btn.props.onClick();
    expect(textOf(m.root)).toContain("Reset to Helm values");
    form(m).props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(m.flash).toHaveBeenCalledWith("Reverted to Helm values");
    m.cleanup();
  });

  it("says nobody used the assistant when there is no usage", async () => {
    const m = mountAdmin({ api: makeApi(sampleView({ usage: [] })) });
    await flush();
    expect(textOf(m.root)).toContain("Nobody has used the assistant today.");
    m.cleanup();
  });

  it("leaving with a switch edit saves it first, then goes", async () => {
    const settings = api({});
    const m = mountAdmin({ settingsApi: settings, withOverlays: true });
    await flush();
    m.act("aiaEdit");
    const go = vi.fn();
    expect(m.getGuard()!("x", go)).toBe(false);
    const save = all(m.root, (n) => n.tag === "button").filter((b) => textOf(b).includes("Save")).at(-1)!;
    save.props.onClick?.({ preventDefault() {} });
    all(m.root, (n) => n.tag === "form").at(-1)!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    for (const f of all(m.root, (n) => n.tag === "form")) f.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    await vi.waitFor(() => expect(settings.put).toHaveBeenCalled());
    await flush();
    await vi.waitFor(() => expect(go).toHaveBeenCalled());
    m.cleanup();
  });
});

describe("AdminAI: handlers that fire after their control went off", () => {
  const byClass = (m: ReturnType<typeof mountAdmin>, cls: string) => find(m.root, (n) => hasClass(n, cls))!;
  const click = (n: Node) => n.props.onClick({ preventDefault: vi.fn(), stopPropagation: vi.fn() });

  it("turns the switch off with a click, and ignores a late remove once the settings are locked", async () => {
    let locked = false;
    const settings: SettingsApi = {
      get: vi.fn(async () => sampleSettingsState({}, { value: "true", source: "web", readOnly: locked, readOnlyReason: "locked now" })),
      put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
      managedText: "",
    };
    const m = mountAdmin({ settingsApi: settings });
    await flush();
    const sw = find(m.root, (n) => n.props.id === "aia-in-enabled")!;
    const preventDefault = vi.fn();
    sw.props.onMouseDown({ preventDefault }); // keeps the focus on the list
    expect(preventDefault).toHaveBeenCalled();
    click(sw);
    expect(m.sst!.edits()["feature-ai"]).toBe("false");
    click(find(m.root, (n) => n.props["aria-label"] === "Undo AI assistant switch change")!);
    const remove = find(m.root, (n) => n.props["aria-label"] === "Remove the web value of feature-ai")!.props.onClick;
    locked = true;
    await m.sst!.reload();
    await flush();
    remove({ preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(m.sst!.edits()).toEqual({});
    m.cleanup();
  });

  it("runs one key test at a time and saves no key once the file became read-only", async () => {
    let done!: (v: { ok: true; latencyMs: number }) => void;
    let writable = true;
    const api = makeApi(sampleView(), {
      get: vi.fn(async () => sampleView({ writable })),
      checkDraft: vi.fn(() => new Promise<{ ok: true; latencyMs: number }>((r) => (done = r))),
    });
    const m = mountAdmin({ api });
    await flush();
    click(byClass(m, "aia-key-edit"));
    const input = byClass(m, "aia-key-input");
    const el = decorateNode(input);
    el.value = "sk-new";
    input.props.onInput({ currentTarget: el });
    const test = byClass(m, "aia-key-test");
    click(test);
    click(test);
    expect(api.checkDraft).toHaveBeenCalledTimes(1);
    done({ ok: true, latencyMs: 5 });
    await flush();
    const save = byClass(m, "aia-key-set").props.onClick;
    writable = false;
    await m.keep.store!.reload();
    await flush();
    save({ preventDefault: vi.fn() });
    await flush();
    expect(api.setKey).not.toHaveBeenCalled();
    m.cleanup();
  });

  it("adds a model once when Add is pressed again during its check", async () => {
    let done!: (v: { ok: true; latencyMs: number }) => void;
    const api = makeApi(sampleView({ config: { ...sampleView().config, providers: [{ ...sampleView().config.providers[0]!, models: [] }] } }), {
      checkDraft: vi.fn(() => new Promise<{ ok: true; latencyMs: number }>((r) => (done = r))),
    });
    const m = mountAdmin({ api });
    await flush();
    const row = byClass(m, "aia-addmrow");
    find(row, (n) => n.props.role === "combobox")!.props.onInput({ currentTarget: { value: "claude-opus" } });
    const add = find(row, (n) => hasClass(n, "aia-add-model"))!;
    click(add);
    click(add);
    expect(api.checkDraft).toHaveBeenCalledTimes(1);
    done({ ok: true, latencyMs: 7 });
    await flush();
    expect(m.keep.store!.form().providers[0]!.models.map((x) => x.id)).toEqual(["claude-opus"]);
    m.cleanup();
  });

  it("adds no listed model to providers the file sets", async () => {
    const m = mountAdmin({ api: makeApi(sampleView({ source: "file", fileFields: ["providers"] })) });
    await flush();
    m.act("top");
    m.act("down"); // provider 0
    m.act("aiaLoad");
    await flush();
    click(byClass(m, "aia-add-all"));
    expect(m.flash).toHaveBeenLastCalledWith(expect.stringContaining("providers is set by the file"), "warn");
    expect(m.keep.store!.dirty()).toBe(false);
    m.cleanup();
  });
});

describe("AdminAI: wording by deployment, counts and late answers", () => {
  const settingsOf = (over: Partial<SettingInfo>, state: Partial<SettingsState> = {}): SettingsApi => ({
    get: vi.fn(async () => sampleSettingsState(state, over)),
    put: vi.fn(async () => ({ restarting: false, confirmBy: null, url: "" })),
    managedText: "managed",
  });
  const byClass = (m: ReturnType<typeof mountAdmin>, cls: string) => find(m.root, (n) => hasClass(n, cls))!;
  const byLabel = (m: ReturnType<typeof mountAdmin>, label: string) => find(m.root, (n) => n.props["aria-label"] === label)!;
  const click = (n: Node) => n.props.onClick({ preventDefault: vi.fn(), stopPropagation: vi.fn(), currentTarget: decorateNode(n) });
  const type = (n: Node, value: string) => {
    const el = decorateNode(n);
    el.value = value;
    n.props.onInput({ currentTarget: el });
    return el;
  };
  const provider = () => sampleView().config.providers[0]!;
  const config = (over: Partial<AdminAIView["config"]>) => ({ ...sampleView().config, ...over });
  const pill = (m: ReturnType<typeof mountAdmin>, label: string) => find(m.root, (n) => n.tag === "a" && textOf(n) === label)!;
  const submitDialog = async (m: ReturnType<typeof mountAdmin>) => {
    all(m.root, (n) => n.tag === "form").at(-1)!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
  };

  it("names Helm or the config file for a field the file sets, and adds nothing with A", async () => {
    for (const [inCluster, hint] of [
      [false, "providers is set by the file of --ai-config: change it there"],
      [true, "providers is set by Helm (ai.config.providers): change it with helm upgrade"],
    ] as const) {
      const m = mountAdmin({ me: { inCluster }, api: makeApi(sampleView({ source: "file", file: "", fileFields: ["providers"] })) });
      await flush();
      m.act("down"); // provider 0
      const list = decorateNode(find(m.root, (n) => n.props.id === "aiadmin-list")!);
      find(m.root, (n) => n.props.id === "aiadmin-list")!.props["on:keydown"]({ key: "A", target: list, preventDefault: vi.fn(), stopPropagation: vi.fn() });
      expect(m.flash).toHaveBeenLastCalledWith(hint, "warn");
      expect(m.keep.store!.dirty()).toBe(false);
      m.cleanup();
    }
  });

  it("says in a cluster that Helm sets fields and that the console only stores the changed ones", async () => {
    const m = mountAdmin({ me: { inCluster: true }, api: makeApi(sampleView({ source: "file", fileFields: ["guard"] })) });
    await flush();
    expect(textOf(m.root)).toContain("Set by ai.config in Helm values and disabled here: guard.");
    m.keep.store!.edit((f) => ({ ...f, allowedGroups: ["ops"] }));
    await flush();
    expect(textOf(m.root)).toContain("Saving stores only the fields you change, in Secret k9w-ai; the fields ai.config sets stay as Helm has them.");
    m.cleanup();

    const stored = mountAdmin({ me: { inCluster: true }, api: makeApi(sampleView({ file: "" })) });
    await flush();
    expect(textOf(stored.root)).toContain("AI configuration is stored in the console (Secret k9w-ai).");
    stored.cleanup();
  });

  it("names the config file for console overrides outside a cluster", async () => {
    const m = mountAdmin({ api: makeApi(sampleView({ overriddenFields: ["limits"] })) });
    await flush();
    expect(textOf(m.root)).toContain("Console overrides active over the config file (limits); unchanged fields still follow the file.");
    m.cleanup();
  });

  it("counts providers and keys in the singular or plural in the reset dialog", async () => {
    const two = config({ providers: [provider(), { ...provider(), id: "other" }] });
    const cases = [
      { keys: { claude: "web" } as Record<string, "web">, userKeys: { claude: 1 }, text: "(1 shared key, 1 personal key)" },
      { keys: { claude: "web", other: "web" } as Record<string, "web">, userKeys: { claude: 2 }, text: "(2 shared keys, 2 personal keys)" },
    ];
    for (const c of cases) {
      const m = mountAdmin({ api: makeApi(sampleView({ config: two, keys: c.keys, userKeys: c.userKeys })) });
      await flush();
      m.act("aiaReset");
      expect(textOf(m.root)).toContain("overrides saved on this page (2 providers)");
      expect(textOf(m.root)).toContain(c.text);
      m.cleanup();
    }
  });

  it("changes nothing when the provider to delete was already dropped by a reload", async () => {
    let empty = false;
    const api = makeApi(sampleView(), { get: vi.fn(async () => sampleView(empty ? { config: config({ providers: [] }) } : {})) });
    const m = mountAdmin({ api });
    await flush();
    m.act("down");
    m.act("aiaDelete");
    empty = true;
    await m.keep.store!.reload();
    await flush();
    await submitDialog(m);
    expect(m.keep.store!.form().providers).toHaveLength(0);
    expect(m.keep.store!.dirty()).toBe(false);
    m.cleanup();
  });

  it("shows a default of on for the switch: baseline, reset and revert labels", async () => {
    const out = mountAdmin({ settingsApi: settingsOf({ value: "false", default: "true", source: "web" }) });
    await flush();
    expect(byLabel(out, "Reset AI assistant switch to default").props.title).toBe("Reset to default (on)");
    expect(textOf(out.root)).toContain("default on");
    const badge = find(out.root, (n) => n.props["data-switch-source"] !== undefined)!;
    expect(badge.props.title).toContain(": on)");
    out.cleanup();

    const inside = mountAdmin({ me: { inCluster: true }, settingsApi: settingsOf({ value: "false", default: "true", source: "web" }) });
    await flush();
    expect(byLabel(inside, "Revert feature-ai to Helm").props.title).toBe("Revert to Helm (on) — removes console override");
    expect(textOf(inside.root)).toContain("Helm on");
    inside.cleanup();
  });

  it("shows the server's own switch state while the settings are still loading", async () => {
    const m = mountAdmin({ settingsApi: { ...settingsOf({}), get: vi.fn(() => new Promise<SettingsState>(() => {})) } });
    await flush();
    expect(textOf(find(m.root, (n) => n.props["data-switch-readonly"] !== undefined)!)).toBe("on");
    m.act("aiaEdit");
    expect(m.flash).toHaveBeenCalledWith("Loading settings…", "warn");
    m.cleanup();
  });

  it("marks the switch as the default when web settings are disabled and the assistant is off", async () => {
    const api: SettingsApi = { ...settingsOf({}), get: vi.fn(async () => Promise.reject(new Error("started with --ignore-settings"))) };
    const m = mountAdmin({ api: makeApi(sampleView({ enabled: false })), settingsApi: api });
    await flush();
    expect(find(m.root, (n) => n.props["data-switch-source"] !== undefined)!.props["data-source-state"]).toBe("default");
    m.cleanup();
  });

  it("tells a cluster admin that ai.enabled is set by Helm", async () => {
    const m = mountAdmin({ me: { inCluster: true }, settingsApi: settingsOf({ deploymentSet: true }) });
    await flush();
    m.act("aiaEdit");
    expect(m.flash).toHaveBeenCalledWith("feature-ai is set by Helm (ai.enabled): change it with helm upgrade --set ai.enabled=…", "warn");
    expect(m.sst!.edits()).toEqual({});
    m.cleanup();
  });

  it("ignores a late remove of the web value once the setting is no longer from the web", async () => {
    let source: "web" | "flag" = "web";
    const api: SettingsApi = { ...settingsOf({}), get: vi.fn(async () => sampleSettingsState({}, { value: "true", source })) };
    const m = mountAdmin({ settingsApi: api });
    await flush();
    const remove = byLabel(m, "Remove the web value of feature-ai").props.onClick;
    source = "flag";
    await m.sst!.reload();
    await flush();
    remove({ preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(m.sst!.edits()).toEqual({});
    m.cleanup();
  });

  it("asks to save the switch before limits can be added to an assistant that is not on yet", async () => {
    const m = mountAdmin({ api: makeApi(sampleView({ enabled: false })), settingsApi: settingsOf({ value: "false", source: "default" }) });
    await flush();
    m.act("aiaEdit");
    m.act("aiaGroupRow");
    expect(m.flash).toHaveBeenLastCalledWith("save the AI assistant switch first to enable editing (feature-ai)", "warn");
    m.cleanup();
  });

  it("offers to save the switch from Add provider when the pending switch would turn it on", async () => {
    const m = mountAdmin({ api: makeApi(sampleView({ writable: false })), settingsApi: settingsOf({ value: "false", source: "default" }) });
    await flush();
    m.act("aiaEdit");
    await flush();
    const add = byClass(m, "aia-add-provider");
    expect(add.props.title).toBe("Save the AI assistant switch, then add a provider (a)");
    expect(add.props.disabled).toBe(false);
    m.cleanup();
  });

  it("jumps from the pills of a new and of a since-removed provider", async () => {
    const m = mountAdmin();
    await flush();
    m.act("aiaAdd");
    await flush();
    const row = document.getElementById("aia-row-p1") as any;
    row.scrollIntoView = vi.fn();
    click(pill(m, "add provider (new)"));
    expect(row.scrollIntoView).toHaveBeenCalled();

    const key = find(m.root, (n) => n.props.id === "aia-key-p1")!;
    type(key, "sk-new");
    await flush();
    expect(pill(m, "shared key (#2)")).toBeDefined();

    const stale = pill(m, "add provider (new)").props.onClick;
    const list = find(m.root, (n) => n.props.id === "aiadmin-list") as any;
    const section = { scrollIntoView: vi.fn() };
    list.querySelector = vi.fn(() => section);
    m.keep.store!.discard();
    await flush();
    stale({ preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(list.querySelector).toHaveBeenCalledWith('[aria-label="Providers"]');
    expect(section.scrollIntoView).toHaveBeenCalled();
    m.cleanup();
  });

  it("keeps the cursor when a change pill names a row the switched-off page no longer lists", async () => {
    const m = mountAdmin();
    await flush();
    m.keep.store!.edit((f) => ({ ...f, providers: [{ ...f.providers[0]!, label: "Renamed" }] }));
    await flush();
    const jump = pill(m, "change provider claude").props.onClick;
    m.act("aiaEdit"); // switch off
    await flush();
    jump({ preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(hasClass(find(m.root, (n) => n.props.id === "aia-row-enabled")!, "set-sel")).toBe(true);
    m.cleanup();
  });

  it("saves a key that was tested already, and reports a key the server refuses", async () => {
    const api = makeApi(sampleView(), { setKey: vi.fn(async () => Promise.reject(new Error("key refused"))) });
    const m = mountAdmin({ api });
    await flush();
    click(byClass(m, "aia-key-edit"));
    type(byClass(m, "aia-key-input"), "sk-new");
    click(byClass(m, "aia-key-test"));
    await flush();
    m.act("aiaSave");
    await flush();
    expect(api.checkDraft).toHaveBeenCalledTimes(1);
    expect(api.setKey).toHaveBeenCalledWith("claude", "sk-new");
    expect(m.flash).not.toHaveBeenCalledWith(expect.stringContaining("saved: it is never shown again"), "ok");
    m.cleanup();
  });

  it("tests a key with one listed model and with an unknown effort", async () => {
    const one = makeApi(sampleView({ config: config({ providers: [{ ...provider(), models: [] }] }) }), {
      models: vi.fn(async () => [{ id: "m1", label: "M1" }]),
    });
    const m = mountAdmin({ api: one });
    await flush();
    click(byClass(m, "aia-key-edit"));
    type(byClass(m, "aia-key-input"), "sk-new");
    click(byClass(m, "aia-key-test"));
    await flush();
    expect(textOf(byClass(m, "aia-key-test-state"))).toBe("ok, 1 model");
    m.cleanup();

    const bogus = makeApi(sampleView({ config: config({ providers: [{ ...provider(), models: [{ id: "x", label: "X", effort: "bogus" as never, maxTokens: 0 }] }] }) }));
    const n = mountAdmin({ api: bogus });
    await flush();
    click(byClass(n, "aia-key-edit"));
    type(byClass(n, "aia-key-input"), "sk-new");
    click(byClass(n, "aia-key-test"));
    await flush();
    expect(vi.mocked(bogus.checkDraft).mock.calls[0]![0]).not.toHaveProperty("effort");
    n.cleanup();
  });

  it("puts the focus in the empty key field with w when no key is configured", async () => {
    const m = mountAdmin({ api: makeApi(sampleView({ keys: {} })) });
    await flush();
    m.act("down");
    const el = decorateNode(byClass(m, "aia-key-input"));
    m.act("aiaKey");
    expect(el.focus).toHaveBeenCalled();
    m.cleanup();
  });

  it("works on an empty configuration: a new provider is checked live", async () => {
    const api = makeApi(sampleView({ config: {} as AdminAIView["config"], keys: {}, userKeys: {} }));
    const m = mountAdmin({ api });
    await flush();
    m.act("aiaAdd");
    await flush();
    type(byLabel(m, "Provider id"), "claude");
    type(byClass(m, "aia-key-input"), "sk-live");
    await flush();
    const row = byClass(m, "aia-addmrow");
    find(row, (n) => n.props.role === "combobox")!.props.onInput({ currentTarget: { value: "claude-opus" } });
    click(find(row, (n) => hasClass(n, "aia-add-model"))!);
    await flush();
    expect(m.keep.store!.form().providers[0]!.models.map((x) => x.id)).toEqual(["claude-opus"]);
    m.act("bottom");
    m.act("top");
    m.act("down");
    m.act("down"); // the model
    type(byClass(m, "aia-key-input"), "sk-live");
    m.act("aiaCheck");
    await flush();
    expect(api.check).not.toHaveBeenCalled();
    expect(api.checkDraft).toHaveBeenCalledTimes(2);
    m.cleanup();
  });
});
